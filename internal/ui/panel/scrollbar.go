package panel

import (
	"image"

	gioevent "gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The transcript's scrollbar: a thin thumb at the right edge, as the
// markdown reader draws its own; a press or a drag on its strip moves the
// view there. The list measures only the rows it lays out, so the thumb
// follows its estimate of the whole.
const (
	barStrip unit.Dp = 10 // the strip that takes presses, at the right edge
	barW     unit.Dp = 4  // the thumb's width
	barIn    unit.Dp = 3  // the thumb's inset from the edges
	barMin   unit.Dp = 32 // the thumb's shortest
)

// barState is the scrollbar's: its tag, and whether it holds a drag.
type barState struct {
	tag  struct{}
	held bool
}

// scrollGeom is where the view is in a list of n children: its top in
// px from the list's top, and how far the top can go.
func scrollGeom(p layout.Position, n, viewH int) (top, maxTop int) {
	maxTop = p.Length - viewH
	if n == 0 || maxTop <= 0 {
		return 0, 0
	}
	if !p.BeforeEnd {
		return maxTop, maxTop
	}
	top = p.First*p.Length/n + p.Offset
	return min(max(top, 0), maxTop), maxTop
}

// seekTo moves p's view top to px in a list of n children, the end
// following it again.
func seekTo(p *layout.Position, n, px, maxTop int) {
	if px >= maxTop || n == 0 || p.Length <= 0 {
		p.BeforeEnd = false
		return
	}
	px = max(px, 0)
	avg := max(1, p.Length/n)
	p.First, p.Offset, p.BeforeEnd = px/avg, px%avg, true
}

// drawScrollbar draws the transcript's scrollbar over a view of size and
// takes its presses and drags.
func (t *Transcript) drawScrollbar(gtx layout.Context, th *theme.Theme, size image.Point) {
	b := &t.bar
	n := len(t.rows) + 2
	top, maxTop := scrollGeom(t.list.Position, n, size.Y)
	if maxTop <= 0 {
		b.held = false
		return
	}
	in := gtx.Dp(barIn)
	track := size.Y - 2*in
	thumb := min(track, max(gtx.Dp(barMin), track*size.Y/t.list.Position.Length))
	free := max(track-thumb, 1)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &b.tag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Release, pointer.Cancel:
			b.held = false
			continue
		case pointer.Press:
			if e.Buttons != pointer.ButtonPrimary {
				continue
			}
			gtx.Execute(pointer.GrabCmd{Tag: &b.tag, ID: e.PointerID}) // no text selection under it
			b.held = true
		case pointer.Drag:
			if !b.held {
				continue
			}
		}
		px := (int(e.Position.Y) - in - thumb/2) * maxTop / free
		seekTo(&t.list.Position, n, px, maxTop)
		top, _ = scrollGeom(t.list.Position, n, size.Y)
		gtx.Execute(op.InvalidateCmd{})
	}
	y := in + free*top/maxTop
	w := gtx.Dp(barW)
	c := theme.Mix(th.Bg, th.Fg, 0.18)
	if b.held {
		c = theme.Mix(th.Bg, th.Fg, 0.35)
	}
	r := image.Rect(size.X-in-w, y, size.X-in, y+thumb)
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(r, w/2).Op(gtx.Ops))
	// The wheel passes through to the list; a press grabs the pointer.
	pass := pointer.PassOp{}.Push(gtx.Ops)
	cl := clip.Rect(image.Rect(size.X-gtx.Dp(barStrip), 0, size.X, size.Y)).Push(gtx.Ops)
	gioevent.Op(gtx.Ops, &b.tag)
	pointer.CursorDefault.Add(gtx.Ops)
	cl.Pop()
	pass.Pop()
}
