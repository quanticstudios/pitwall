package kit

import (
	"image"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TooltipDelay is how long the pointer rests on a widget before its
// tooltip shows.
const TooltipDelay = 500 * time.Millisecond

// Tooltip shows a short line of text over a widget once the pointer has
// rested on it for TooltipDelay. It fades in over anim.Fade on a Floating
// Surface centred above the widget, below it when there is no room above,
// and goes as soon as the pointer leaves or presses. The zero value is
// ready; keep one per widget so its timer survives between frames.
//
//	var tip kit.Tooltip
//	tip.Bounds = image.Rectangle{Max: windowSize} // optional, in Layout's coordinates
//	tip.Layout(gtx, th, "Close tab", func(gtx layout.Context) layout.Dimensions { ... })
type Tooltip struct {
	// Bounds, when not empty, is the area the tip stays inside, in
	// Layout's coordinates, such as the window. Empty never flips or
	// clamps it.
	Bounds image.Rectangle

	in    bool      // the pointer is over the widget
	since time.Time // when it came over
	shown bool      // the tip drew on the last Layout
}

// Layout draws w and, when due, tip over everything else (deferred). An
// empty tip draws only w.
func (t *Tooltip) Layout(gtx layout.Context, th *theme.Theme, tip string, w layout.Widget) layout.Dimensions {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: t, Kinds: pointer.Enter | pointer.Leave | pointer.Press | pointer.Cancel})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Enter:
			if !t.in {
				t.in, t.since = true, gtx.Now
			}
		case pointer.Press:
			t.since = gtx.Now.Add(time.Hour) // pressed: no tip until it comes back
		default:
			t.in = false
		}
	}
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	area := clip.Rect{Max: d.Size}.Push(gtx.Ops)
	event.Op(gtx.Ops, t) // an ancestor of w's own areas, so both get the pointer
	call.Add(gtx.Ops)
	area.Pop()

	t.shown = false
	if !t.in || tip == "" {
		return d
	}
	due := t.since.Add(TooltipDelay)
	if gtx.Now.Before(due) {
		if due.Sub(gtx.Now) < time.Minute {
			gtx.Execute(op.InvalidateCmd{At: due})
		}
		return d
	}
	t.shown = true
	rec := op.Record(gtx.Ops)
	t.draw(gtx, th, tip, image.Rectangle{Max: d.Size}, due)
	op.Defer(gtx.Ops, rec.Stop())
	return d
}

func (t *Tooltip) draw(gtx layout.Context, th *theme.Theme, tip string, anchor image.Rectangle, due time.Time) {
	padX, padY := gtx.Dp(theme.SpaceS), gtx.Dp(theme.SpaceXS)
	lg := gtx
	lg.Constraints = layout.Constraints{Max: image.Pt(gtx.Dp(320), 1<<14)}
	m := op.Record(gtx.Ops)
	td := widget.Label{}.Layout(lg, th.Shaper, th.UIFont, th.Sp(theme.Small), tip, colorOp(gtx, th.Fg))
	call := m.Stop()
	box := td.Size.Add(image.Pt(2*padX, 2*padY))
	bounds := t.Bounds
	if bounds.Empty() {
		bounds = image.Rect(-1<<14, -1<<14, 1<<14, 1<<14)
	}
	at := Place(anchor, box, bounds, Above, gtx.Dp(theme.SpaceXS), gtx.Dp(theme.SpaceXS))
	rect := image.Rectangle{Min: at, Max: at.Add(box)}
	defer paint.PushOpacity(gtx.Ops, anim.At(gtx, due, anim.Fade)).Pop()
	Surface(gtx, rect, gtx.Dp(theme.RadiusControl), Floating, th.BorderStrong, th.SurfaceElevated)
	o := op.Offset(at.Add(image.Pt(padX, padY))).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
}
