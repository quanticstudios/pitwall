// Package fleet draws the fleet map: every worker of the session's
// orchestrators as a transit line from Claimed to its repo's base rail,
// with group and stacked pull request rings, queued lanes and, when asked
// for, the messages between agents as arrows.
package fleet

import (
	"image"
	"slices"
	"strings"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Frame is what the map draws.
type Frame struct {
	Graph         graph.Graph
	Orchestrators []graph.Orchestrator // all scope choices, even when the graph shows one
	Messages      []graph.Message
	Last          *Post // the latest message, for the ticker; nil for none
	Now           time.Time
	Paths         map[string]string         // lane id to its worktree, for the hover card
	Crew          map[string][]crew.Item    // lane id to its own crew, for the hover card
	Agents        map[string]model.Provider // a crew tab's agent, by tab id
	// Inspect is the selected worker's question, messages and presets
	// for the inspector.
	Inspect Inspect
	// Covered is set while something over the view, a peek, holds the
	// keys: the view takes none, Esc included.
	Covered bool
}

// Post is a message as the ticker shows it, From and To by name.
type Post struct {
	At             time.Time
	From, To, Text string
}

// Result is what happened in a frame.
type Result struct {
	Hover          graph.Hit // what is under the pointer
	Picked         string    // the lane a click or Up/Down selected this frame, "" for none
	Act            Act       // what the inspector, Enter or Space asked of the selected worker
	Close          bool      // Esc, F or the Close button
	AnswersVisible bool      // the inspector's question and options are in view
}

// Sizes in dp.
const (
	barH     unit.Dp = 52   // the top bar
	tickerH  unit.Dp = 38   // the ticker line
	mapMaxW          = 1200 // past this the map centers instead of stretching
	cardW    unit.Dp = 300
	ddW      unit.Dp = 150
	scrollPx         = 40 // dp a wheel notch moves without precise deltas
)

// MessageLabels name the Messages dropdown's choices in graph.Messages order.
var MessageLabels = [...]string{"Off", "Live, last 15 min", "Today"}

// View is the fleet map's state between frames.
type View struct {
	Messages graph.Messages
	Selected string // the selected lane's id
	Scope    string // the orchestrator's id, or "" for all

	scroll  float32 // dp
	panX    float32 // dp scrolled right when the map is wider than the view
	reveal  bool    // scroll the selected lane into view on the next frame
	focused bool    // the view has asked for the keyboard once
	down    string  // the lane a primary press started on, for its click
	px      float32 // the last frame's px per dp
	d       graph.Diagram
	origin  image.Point // the diagram's origin in the view, px, scroll included
	mapRect image.Rectangle
	pointer image.Point
	inside  bool
	hover   sidebar.HoverTimer

	ddOpen    bool
	close     widget.Clickable
	insp      inspector
	ddBtn     widget.Clickable
	ddRect    image.Rectangle // the trigger, for tests
	ddRows    [len(MessageLabels)]widget.Clickable
	dd        kit.Dropdown
	scopeOpen bool
	scopeBtn  widget.Clickable
	scopeRows []*widget.Clickable
	scopeMenu kit.Dropdown

	// widths holds this frame's label measurements and oldWidths the last
	// frame's, so the cache keeps only the labels on the map.
	widths, oldWidths map[string]float32
	widthKey          [2]float32
}

// Focus has the view take the keyboard again on its next frame, as when
// it opens: after a peek over it closes, say.
func (v *View) Focus() { v.focused = false }

// Toggle flips Messages between Off and Live, as the M key does.
func (v *View) Toggle() {
	if v.Messages == graph.MessagesOff {
		v.Messages = graph.MessagesLive
	} else {
		v.Messages = graph.MessagesOff
	}
}

// Layout draws f in gtx's constraints.
func (v *View) Layout(gtx layout.Context, th *theme.Theme, f Frame) Result {
	var res Result
	size := gtx.Constraints.Max
	px := gtx.Metric.PxPerDp
	v.px = px
	bar, tick := gtx.Dp(barH), gtx.Dp(tickerH)
	sel, base, inspecting := v.selected(f.Graph)
	mapW := size.X
	if inspecting {
		mapW = max(0, size.X-InspectorWidth(gtx, size.X))
	}
	v.mapRect = image.Rect(0, bar, mapW, max(bar, size.Y-tick))

	res.Picked, res.Act.Kind, res.Close = v.input(gtx, f)
	for v.close.Clicked(gtx) {
		res.Close = true
	}
	if res.Act.Kind != ActNone {
		res.Act.Lane = v.Selected
	}

	viewW, viewH := float32(mapW)/px, float32(v.mapRect.Dy())/px
	o := graph.Options{
		Width:    min(viewW, mapMaxW),
		Messages: v.Messages != graph.MessagesOff,
		Measure:  v.measure(gtx, th),
	}
	full := graph.Layout(f.Graph, o)
	if v.reveal {
		v.reveal = false
		for _, lb := range full.Lanes {
			if lb.Lane.ID == v.Selected {
				// The label sits above the line, the train's text below it.
				v.scroll = max(min(v.scroll, lb.Y-graph.Pitch), lb.Y+graph.Pitch-viewH)
				// Pan back to the label when neither it nor the train shows.
				// The map only pans when it is wider than the view, so it
				// starts at x 0.
				x0, x1 := v.panX, v.panX+viewW
				train := solidX(&full, lb)
				if (lb.Label.Box.Max.X <= x0 || lb.Label.Box.Min.X >= x1) && (train < x0 || train > x1) {
					v.panX = lb.Label.Box.Min.X - 20
				}
			}
		}
	}
	v.scroll = max(0, min(v.scroll, full.Height-viewH))
	v.panX = max(0, min(v.panX, full.Width-viewW))
	o.Top, o.Bottom = v.scroll, v.scroll+viewH
	if o.Bottom == 0 {
		o.Bottom = 1 // a zero-height view still culls
	}
	v.d = graph.Layout(f.Graph, o)
	ox := max(0, (viewW-v.d.Width)/2) - v.panX
	v.origin = image.Pt(int(ox*px), v.mapRect.Min.Y-int(v.scroll*px))
	if v.Messages != graph.MessagesOff {
		if d := nextChange(f.Messages, v.Messages, f.Now); d > 0 {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(d)})
		}
	}

	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: size}.Op())
	// The view takes the keyboard on a press anywhere in it.
	a := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, v)
	a.Pop()

	if v.inside {
		res.Hover = v.d.Hit(v.at(v.pointer))
	}
	over := ""
	if res.Hover.Kind == graph.HitLane {
		over = res.Hover.Lane.ID
	}
	if wake := v.hover.Step(gtx.Now, over); !wake.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: wake})
	}

	cl := clip.Rect(v.mapRect).Push(gtx.Ops)
	a = clip.Rect(v.mapRect).Push(gtx.Ops)
	event.Op(gtx.Ops, &v.mapRect)
	if res.Hover.Kind == graph.HitLane && !res.Hover.Lane.Queued {
		pointer.CursorPointer.Add(gtx.Ops)
	}
	a.Pop()
	off := op.Offset(v.origin).Push(gtx.Ops)
	v.drawMap(gtx, th, f)
	off.Pop()
	cl.Pop()

	v.drawTicker(gtx, th, f, image.Rect(0, size.Y-tick, mapW, size.Y))
	if inspecting {
		a, visible := v.drawInspector(gtx, th, f, sel, base, image.Rect(mapW, bar, size.X, size.Y))
		res.AnswersVisible = visible
		if a.Kind != ActNone {
			res.Act = a
		}
	}
	v.drawBar(gtx, th, f, image.Rect(0, 0, size.X, bar))
	if id := v.hover.Shown(); id != "" {
		v.drawCard(gtx, th, f, id)
	}
	return res
}

// at is the diagram point under view pixel p.
func (v *View) at(p image.Point) graph.Point {
	return graph.Point{X: float32(p.X-v.origin.X) / v.px, Y: float32(p.Y-v.origin.Y) / v.px}
}

// nextChange is how long until an arrow of msgs changes at now: it turns
// grey 10 minutes after its last message, and Live drops it after
// LiveWindow. Zero means none will.
func nextChange(msgs []graph.Message, mode graph.Messages, now time.Time) time.Duration {
	var next time.Duration
	for _, m := range msgs {
		if !m.Delivered {
			continue
		}
		for _, d := range []time.Duration{10 * time.Minute, graph.LiveWindow} {
			if d == graph.LiveWindow && mode != graph.MessagesLive {
				continue
			}
			if left := m.At.Add(d).Sub(now); left > 0 && (next == 0 || left < next) {
				next = left
			}
		}
	}
	return next
}

// Step moves the selection to the next worker in map order (dir 1) or the
// one before (dir -1), skipping queued lanes, scrolls it into view on the
// next frame and returns it; "" when the map has no worker.
func (v *View) Step(g graph.Graph, dir int) string {
	var ids []string
	for _, l := range g.Lanes() {
		if !l.Queued {
			ids = append(ids, l.ID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	i := slices.Index(ids, v.Selected)
	switch {
	case i < 0 && dir < 0:
		i = len(ids) - 1
	case i < 0:
		i = 0
	default:
		i = max(0, min(len(ids)-1, i+dir))
	}
	v.Selected, v.reveal = ids[i], true
	return ids[i]
}

// input reads the frame's pointer and key events and returns the lane a
// click or Up/Down selected, what Enter or Space asked of the selected
// worker, and whether Esc or F closes the view.
func (v *View) input(gtx layout.Context, f Frame) (picked string, act ActKind, closing bool) {
	g := f.Graph
	if f.Covered {
		v.focused = false // take the keyboard back once the cover goes
	} else if !v.focused {
		// Fleet takes the keyboard when it opens, so its first M is its own.
		v.focused = true
		gtx.Execute(key.FocusCmd{Tag: v})
	}
	px := gtx.Metric.PxPerDp
	maxScroll := int(max(0, v.d.Height*px-float32(v.mapRect.Dy())))
	cur := int(v.scroll * px)
	maxPan := int(max(0, v.d.Width*px-float32(v.mapRect.Dx())))
	curX := int(v.panX * px)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &v.mapRect,
			Kinds:   pointer.Move | pointer.Press | pointer.Release | pointer.Cancel | pointer.Leave | pointer.Enter | pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -curX, Max: maxPan - curX},
			ScrollY: pointer.ScrollRange{Min: -cur, Max: maxScroll - cur}})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		p := e.Position.Round()
		switch e.Kind {
		case pointer.Leave:
			v.inside = false
		case pointer.Move, pointer.Enter:
			v.inside, v.pointer = true, p
		case pointer.Scroll:
			// The platform turns Shift+wheel into X.
			v.scroll += e.Scroll.Y / px
			v.panX += e.Scroll.X / px
			v.hover.Dismiss()
		case pointer.Press:
			v.inside, v.pointer, v.down = true, p, ""
			gtx.Execute(key.FocusCmd{Tag: v})
			if e.Buttons == pointer.ButtonPrimary || e.Source == pointer.Touch {
				v.down = v.workerAt(p)
			}
		case pointer.Release:
			// The map keeps a press's release outside it, over the bar or ticker.
			if id := v.workerAt(p); id != "" && id == v.down && p.In(v.mapRect) {
				v.Selected, picked = id, id
			}
			v.down = ""
		case pointer.Cancel:
			v.down = ""
		}
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: v, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok && !gtx.Focused(v) {
			gtx.Execute(key.FocusCmd{Tag: v})
		}
	}
	filters := []event.Filter{key.FocusFilter{Target: v}, key.Filter{Focus: v, Name: "M"}, key.Filter{Focus: v, Name: "F"},
		key.Filter{Focus: v, Name: key.NameUpArrow}, key.Filter{Focus: v, Name: key.NameDownArrow},
		key.Filter{Focus: v, Name: key.NameReturn}, key.Filter{Focus: v, Name: key.NameEnter}, key.Filter{Focus: v, Name: key.NameSpace}}
	if f.Covered {
		filters = filters[:1]
	} else {
		// Esc reaches the view wherever the keyboard is, as the board's.
		filters = append(filters, key.Filter{Name: key.NameEscape})
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press || e.Modifiers != 0 {
			continue
		}
		switch e.Name {
		case "M":
			v.Toggle()
		case "F":
			closing = true
		case key.NameEscape:
			// The open menu first, then the confirm row, then the view.
			switch {
			case v.scopeOpen:
				v.scopeOpen = false
				v.scopeMenu.Close(gtx)
			case v.ddOpen:
				v.ddOpen = false
				v.dd.Close(gtx)
			case v.insp.open:
				v.insp.open = false
				v.insp.dd.Close(gtx)
			case v.insp.pick != "":
				v.insp.pick = ""
			default:
				closing = true
			}
		case key.NameUpArrow:
			picked = v.Step(g, -1)
		case key.NameDownArrow:
			picked = v.Step(g, 1)
		case key.NameReturn, key.NameEnter:
			if _, _, ok := v.selected(g); ok {
				act = ActShow
			}
		case key.NameSpace:
			if _, _, ok := v.selected(g); ok {
				act = ActPeek
			}
		}
	}
	for v.ddBtn.Clicked(gtx) {
		v.ddOpen = !v.ddOpen
		if v.ddOpen {
			v.scopeOpen = false
			v.scopeMenu.Close(gtx)
			v.dd.Open(gtx.Now)
		} else {
			v.dd.Close(gtx)
		}
	}
	return picked, act, closing
}

// selected is the selected lane, a worker on the map, with its repo's
// base; false when none is.
func (v *View) selected(g graph.Graph) (*graph.Lane, string, bool) {
	if v.Selected == "" {
		return nil, "", false
	}
	for _, r := range g.Repos {
		for _, gr := range r.Groups {
			for _, l := range gr.Lanes {
				if l.ID == v.Selected && !l.Queued {
					return l, r.Base, true
				}
			}
		}
	}
	return nil, "", false
}

// workerAt is the worker lane under view pixel p, "" for none or a queued
// lane.
func (v *View) workerAt(p image.Point) string {
	if h := v.d.Hit(v.at(p)); h.Kind == graph.HitLane && !h.Lane.Queued {
		return h.Lane.ID
	}
	return ""
}

// measure returns the width in dp of a label's part as drawn at Large: a
// part with no space (a ticket, a branch) in the mono face, which is the
// wider, the rest in the UI face. Widths are kept until the scale or the
// text size changes, and dropped a frame after the map stops showing them.
func (v *View) measure(gtx layout.Context, th *theme.Theme) func(string) float32 {
	key := [2]float32{gtx.Metric.PxPerDp, float32(th.TextSize)}
	if v.widths == nil || v.widthKey != key {
		v.widths, v.oldWidths, v.widthKey = map[string]float32{}, map[string]float32{}, key
	}
	v.widths, v.oldWidths = v.oldWidths, v.widths
	clear(v.widths)
	return func(s string) float32 {
		if w, ok := v.widths[s]; ok {
			return w
		}
		if w, ok := v.oldWidths[s]; ok {
			v.widths[s] = w
			return w
		}
		f := th.UIFont
		if !strings.ContainsRune(s, ' ') {
			f = th.MonoFont
		}
		var ops op.Ops
		g := gtx
		g.Ops = &ops
		g.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
		d := widget.Label{MaxLines: 1}.Layout(g, th.Shaper, f, th.Sp(theme.Large), s, op.CallOp{})
		w := float32(d.Size.X) / gtx.Metric.PxPerDp
		v.widths[s] = w
		return w
	}
}
