// Package fleet draws the fleet map: every worker of the session's
// orchestrators as a transit line from Claimed to its repo's base rail,
// with group and stacked pull request rings, queued lanes and, when asked
// for, the messages between agents as arrows.
package fleet

import (
	"image"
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
	Graph    graph.Graph
	Messages []graph.Message
	Last     *Post // the latest message, for the ticker; nil for none
	Now      time.Time
	Paths    map[string]string         // lane id to its worktree, for the hover card
	Crew     map[string][]crew.Item    // lane id to its own crew, for the hover card
	Agents   map[string]model.Provider // a crew tab's agent, by tab id
}

// Post is a message as the ticker shows it, From and To by name.
type Post struct {
	At             time.Time
	From, To, Text string
}

// Result is what happened in a frame.
type Result struct {
	Hover  graph.Hit // what is under the pointer
	Picked string    // the lane a click selected this frame, "" for none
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

	scroll  float32 // dp
	px      float32 // the last frame's px per dp
	d       graph.Diagram
	origin  image.Point // the diagram's origin in the view, px, scroll included
	mapRect image.Rectangle
	pointer image.Point
	inside  bool
	hover   sidebar.HoverTimer

	ddOpen bool
	ddBtn  widget.Clickable
	ddRows [len(MessageLabels)]widget.Clickable
	dd     kit.Dropdown

	widths   map[string]float32
	widthKey [2]float32
}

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
	v.mapRect = image.Rect(0, bar, size.X, max(bar, size.Y-tick))

	res.Picked = v.input(gtx)

	viewH := float32(v.mapRect.Dy()) / px
	o := graph.Options{
		Width:    min(float32(size.X)/px, mapMaxW),
		Messages: v.Messages != graph.MessagesOff,
		Measure:  v.measure(gtx, th),
	}
	full := graph.Layout(f.Graph, o)
	v.scroll = max(0, min(v.scroll, full.Height-viewH))
	o.Top, o.Bottom = v.scroll, v.scroll+viewH
	v.d = graph.Layout(f.Graph, o)
	if o.Bottom == 0 {
		o.Bottom = 1 // a zero-height view still culls
	}
	ox := max(0, (float32(size.X)/px-v.d.Width)/2)
	v.origin = image.Pt(int(ox*px), v.mapRect.Min.Y-int(v.scroll*px))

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

	v.drawTicker(gtx, th, f, image.Rect(0, size.Y-tick, size.X, size.Y))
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

// input reads the frame's pointer and key events and returns the lane a
// click selected.
func (v *View) input(gtx layout.Context) string {
	picked := ""
	maxScroll := int(max(0, v.d.Height*gtx.Metric.PxPerDp-float32(v.mapRect.Dy())))
	cur := int(v.scroll * gtx.Metric.PxPerDp)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &v.mapRect, Kinds: pointer.Move | pointer.Press | pointer.Leave | pointer.Enter | pointer.Scroll,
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
			v.scroll += e.Scroll.Y / gtx.Metric.PxPerDp
			v.hover.Dismiss()
		case pointer.Press:
			v.inside, v.pointer = true, p
			gtx.Execute(key.FocusCmd{Tag: v})
			if h := v.d.Hit(v.at(p)); h.Kind == graph.HitLane && !h.Lane.Queued {
				v.Selected, picked = h.Lane.ID, h.Lane.ID
			}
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
	for {
		ev, ok := gtx.Event(key.FocusFilter{Target: v}, key.Filter{Focus: v, Name: "M"})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press && e.Modifiers == 0 {
			v.Toggle()
		}
	}
	for v.ddBtn.Clicked(gtx) {
		v.ddOpen = !v.ddOpen
		if v.ddOpen {
			v.dd.Open(gtx.Now)
		} else {
			v.dd.Close(gtx)
		}
	}
	return picked
}

// measure returns the width in dp of a label's part as drawn at Large: a
// part with no space (a ticket, a branch) in the mono face, which is the
// wider, the rest in the UI face. Widths are kept until the scale or the
// text size changes.
func (v *View) measure(gtx layout.Context, th *theme.Theme) func(string) float32 {
	key := [2]float32{gtx.Metric.PxPerDp, float32(th.TextSize)}
	if v.widths == nil || v.widthKey != key {
		v.widths, v.widthKey = map[string]float32{}, key
	}
	return func(s string) float32 {
		if w, ok := v.widths[s]; ok {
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
