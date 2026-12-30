package mobile

import (
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

const (
	edgeWidth unit.Dp = 48 // a drag that starts this near the left edge goes back; Android keeps the outer 24 or so for its own Back
	edgeSlop  unit.Dp = 8  // how far it goes before it is a drag, not a tap
	underPush unit.Dp = 90 // how far the screen underneath moves aside
	underDim          = 0.55
	// flingWindow is how much of a drag's end its speed comes from.
	flingWindow = 80 * time.Millisecond
)

// place is a screen's level: 0 the list and the other base screens, 1 a
// chat, 2 a file or a terminal over it. id tells the screens of a level
// apart; the base screens change without a move, so they have none.
type place struct {
	depth int
	id    string
}

func (a *App) place() place {
	switch {
	case a.fleet == nil || a.adding || a.machines || a.form.on:
		return place{}
	case a.reader.v != nil:
		return place{2, "file"}
	case a.chat == nil || a.links[a.chatM] == nil:
		return place{}
	case a.chat.scr.open:
		return place{2, "screen"}
	}
	return place{1, a.chatM + "/" + a.chat.pane}
}

// recording is a screen's ops as it was last laid out.
type recording struct {
	ops  op.Ops
	call op.CallOp
	ok   bool
}

func (r *recording) record(gtx C, w func(C)) {
	r.ops.Reset()
	gtx.Ops = &r.ops
	m := op.Record(gtx.Ops)
	w(gtx)
	r.call, r.ok = m.Stop(), true
}

func (r *recording) drop() {
	r.ops.Reset()
	r.call, r.ok = op.CallOp{}, false
}

// nav moves between the screens. The App's state changes at once, and nav
// follows it: it lays out only the screen the state shows, and replays the
// other one's last recording until the move ends.
type nav struct {
	at, otherAt        place
	live, other, spare *recording
	x                  anim.Spring // 0 shows the lower screen, 1 the upper one
	edge               edgeDrag
}

// edgeDrag is a finger that went down on the left edge.
type edgeDrag struct {
	down, on bool // on once it is a drag
	pid      pointer.ID
	start    f32.Point
	base     float32 // where the screen would be with the finger at 0
	at       place   // the screen it drags
	trail    []edgePoint
}

type edgePoint struct {
	t time.Duration
	x float32
}

// speed is the finger's as it lets go at t, in pixels per second.
func (e *edgeDrag) speed(t time.Duration) float32 {
	for len(e.trail) > 0 && t-e.trail[0].t > flingWindow {
		e.trail = e.trail[1:]
	}
	if len(e.trail) < 2 {
		return 0
	}
	first, last := e.trail[0], e.trail[len(e.trail)-1]
	if last.t <= first.t {
		return 0
	}
	return (last.x - first.x) / float32((last.t - first.t).Seconds())
}

// navLayout lays out the screen the state shows, and moves it in from the
// one before.
func (a *App) navLayout(gtx C) {
	n := &a.nav
	if n.live == nil {
		n.at = a.place()
		n.live, n.other, n.spare = new(recording), new(recording), new(recording)
	}
	a.dragEdge(gtx)
	if at := a.place(); at != n.at {
		n.turn(gtx.Now, at)
	}
	if _, moving := n.x.Eval(gtx.Now); !moving && !n.edge.on && n.other.ok {
		n.other.drop()
	}
	n.spare.record(gtx, a.layout)
	call := n.spare.call
	// why: the layout that closes a screen can stop before it draws; the move needs the frame before it.
	if a.place() == n.at || !n.live.ok {
		n.live, n.spare = n.spare, n.live
	}
	if !n.other.ok {
		call.Add(gtx.Ops)
	} else if n.at.depth > n.otherAt.depth {
		n.draw(gtx, n.other.call, call, false)
	} else {
		n.draw(gtx, call, n.other.call, true)
	}
	if a.canDragBack() {
		// why: it passes, so Back and the rows under the edge still get their taps.
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
		defer clip.Rect{Max: image.Pt(realDp(gtx).Dp(edgeWidth), gtx.Constraints.Max.Y)}.Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, &n.edge)
	}
}

// turn starts the move to the screen at to. The same two screens the other
// way round go on from where they are.
func (n *nav) turn(now time.Time, to place) {
	from := n.at
	n.at = to
	if to.depth == from.depth {
		n.live.ok = false
		n.other.drop()
		return
	}
	var end float32
	if to.depth > from.depth {
		end = 1
	}
	if !n.other.ok || n.otherAt != to {
		n.x.Rest(1 - end)
	}
	n.live, n.other, n.otherAt = n.other, n.live, from
	n.live.ok = false
	n.x.Go(now, end, anim.Move)
}

// draw puts over on under. passed lets taps through over, the screen on its
// way out; a replayed screen itself takes no input, as nothing reads its events.
func (n *nav) draw(gtx C, under, over op.CallOp, passed bool) {
	x := min(max(n.x.Get(gtx), 0), 1) // why: a hard throw goes past the end, and no screen may
	size := gtx.Constraints.Max
	o := op.Offset(image.Pt(-round(x*float32(realDp(gtx).Dp(underPush))), 0)).Push(gtx.Ops)
	under.Add(gtx.Ops)
	o.Pop()
	paint.FillShape(gtx.Ops, color.NRGBA{A: uint8(underDim * 255 * x)}, clip.Rect{Max: size}.Op())
	if passed {
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	}
	defer op.Offset(image.Pt(round((1-x)*float32(size.X)), 0)).Push(gtx.Ops).Pop()
	over.Add(gtx.Ops)
}

func round(x float32) int { return int(math.Round(float64(x))) }

// canDragBack reports whether the edge drags the screen away: not while a
// menu or sheet is open over it, which Back would close first.
func (a *App) canDragBack() bool {
	switch at := a.place(); at.depth {
	case 0:
		return false
	case 1:
		c := a.chat
		return !c.sheet.open && !c.menu.open && c.cmp.menu == ""
	}
	return true
}

// dragEdge follows a finger from the left edge. It reads events before the
// screen does, so a sideways drag wins over the chat's own scroll.
func (a *App) dragEdge(gtx C) {
	n, e := &a.nav, &a.nav.edge
	if at := a.place(); !a.canDragBack() || e.down && at != e.at {
		if e.on {
			n.x.Go(gtx.Now, 1, anim.Move)
		}
		*e = edgeDrag{}
		return
	}
	width := float32(max(gtx.Constraints.Max.X, 1))
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: e, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel})
		if !ok {
			return
		}
		p, ok := ev.(pointer.Event)
		if !ok || p.Kind != pointer.Press && p.Kind != pointer.Cancel && (!e.down || p.PointerID != e.pid) {
			continue
		}
		switch p.Kind {
		case pointer.Press:
			if e.down || p.Source != pointer.Touch && p.Buttons != pointer.ButtonPrimary {
				continue
			}
			*e = edgeDrag{down: true, pid: p.PointerID, start: p.Position, at: a.place()}
		case pointer.Drag:
			if !e.on {
				d := p.Position.Sub(e.start)
				if d.X < float32(realDp(gtx).Dp(edgeSlop)) || d.X < 2*float32(math.Abs(float64(d.Y))) {
					continue
				}
				gtx.Execute(pointer.GrabCmd{Tag: e, ID: p.PointerID})
				a.layoutUnder(gtx)
				x, _ := n.x.Eval(gtx.Now)
				e.on, e.base = true, (1-x)*width-p.Position.X
			}
			e.trail = append(e.trail, edgePoint{p.Time, p.Position.X})
			n.x.Rest(1 - min(max((e.base+p.Position.X)/width, 0), 1))
		case pointer.Release:
			if e.on {
				v := e.speed(p.Time)
				x, _ := n.x.Eval(gtx.Now)
				back := (1-x)*width+anim.Project(v) > width/2
				var end float32 = 1
				if back {
					end = 0
				}
				n.x.Throw(gtx.Now, end, -v/width, anim.Move, anim.Firm)
				*e = edgeDrag{}
				if back {
					a.closeTop()
					return
				}
			}
			*e = edgeDrag{}
		case pointer.Cancel:
			if e.on {
				n.x.Go(gtx.Now, 1, anim.Move)
			}
			*e = edgeDrag{}
		}
	}
}

// layoutUnder lays out the screen under the one being dragged, once, with
// no input. A move that already shows it has its recording.
func (a *App) layoutUnder(gtx C) {
	n := &a.nav
	if n.other.ok && n.otherAt.depth < n.at.depth {
		return
	}
	gtx.Source = gtx.Source.Disabled()
	dock := a.dockH
	if n.at.depth == 1 || a.chat == nil || a.links[a.chatM] == nil {
		n.otherAt = place{}
		n.other.record(gtx, a.listLayout)
	} else {
		n.otherAt = place{1, a.chatM + "/" + a.chat.pane}
		scr := a.chat.scr.open
		a.chat.scr.open = false
		n.other.record(gtx, a.chatLayout)
		if a.chat != nil {
			a.chat.scr.open = scr
		}
	}
	a.dockH = dock
	n.x.Rest(1)
}

// closeTop closes the screen the edge dragged away: a file goes to the
// chat it came over, whatever files its links opened before it.
func (a *App) closeTop() {
	switch {
	case a.reader.v != nil:
		a.closeReader()
	case a.chat.scr.open:
		a.chat.scr.open = false
	default:
		a.closeChat()
	}
}
