package kit

import (
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Scrollbar is a thin overlay scrollbar: a 6dp thumb inside the right
// edge of a scrolled area that shows which part is in view, and scrolls
// it when pressed or dragged. It draws nothing when everything fits. The
// zero value is ready; keep one per scrolled area.
//
//	off = bar.Layout(gtx, th, area, contentHeight, off) // a view that scrolls by pixels
//	bar.List(gtx, th, area, &list, n)                   // after list.Layout of n items
type Scrollbar struct {
	hot, held bool
	grab      int // where in the thumb the drag holds it
}

// ScrollbarStrip is how wide, in dp, the area along the right edge that
// takes presses is. Keep clickable rows out of it.
const ScrollbarStrip = 12

// Layout draws the thumb in area for content total px tall, of which the
// area shows area.Dy() px from off down, and returns off after a press or
// drag on the bar this frame, kept in 0 to total-area.Dy().
func (s *Scrollbar) Layout(gtx layout.Context, th *theme.Theme, area image.Rectangle, total, off int) int {
	maxOff := total - area.Dy()
	if maxOff <= 0 || area.Dy() <= 0 {
		s.hot, s.held = false, false
		return off
	}
	w, in := gtx.Dp(6), gtx.Dp(2)
	track := area.Dy() - 2*in
	thumb := min(track, max(gtx.Dp(24), track*area.Dy()/total))
	free := max(track-thumb, 1)
	top := func(off int) int { return in + free*min(max(off, 0), maxOff)/maxOff }
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: s, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Enter | pointer.Leave | pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -off, Max: maxOff - off}})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		y := int(e.Position.Y) - area.Min.Y
		switch e.Kind {
		case pointer.Enter:
			s.hot = true
		case pointer.Leave:
			s.hot = false
		case pointer.Release, pointer.Cancel:
			s.held = false
		case pointer.Scroll: // the strip covers what it scrolls, so it takes the wheel too
			off += int(e.Scroll.Y)
		case pointer.Press:
			s.held, s.grab = true, thumb/2
			if t := top(off); y >= t && y < t+thumb {
				s.grab = y - t // keep the thumb where it was grabbed
			}
			fallthrough
		case pointer.Drag:
			if s.held {
				off = (y - s.grab - in) * maxOff / free
			}
		}
	}
	off = min(max(off, 0), maxOff)
	t := area.Min.Y + top(off)
	r := image.Rect(area.Max.X-in-w, t, area.Max.X-in, t+thumb)
	a := float32(0.22)
	if s.hot || s.held {
		a = 0.36
	}
	paint.FillShape(gtx.Ops, theme.Mix(th.Bg, th.Fg, a), clip.UniformRRect(r, w/2).Op(gtx.Ops))
	strip := clip.Rect(image.Rect(area.Max.X-gtx.Dp(ScrollbarStrip), area.Min.Y, area.Max.X, area.Max.Y)).Push(gtx.Ops)
	event.Op(gtx.Ops, s)
	pointer.CursorDefault.Add(gtx.Ops)
	strip.Pop()
	return off
}

// List draws the bar for l in area, where l laid out n items this
// frame, and scrolls l when the bar is dragged. Rows of different heights
// make the thumb an estimate, as l's own Position.Length is.
func (s *Scrollbar) List(gtx layout.Context, th *theme.Theme, area image.Rectangle, l *layout.List, n int) {
	p := l.Position
	if p.Count == 0 || p.Length <= 0 || n <= 0 {
		return
	}
	per := float32(p.Length) / float32(n)
	off := int(float32(p.First)*per) + p.Offset
	if !p.BeforeEnd && p.First+p.Count >= n { // at the end: pin the thumb there
		off = p.Length - area.Dy()
	}
	if to := s.Layout(gtx, th, area, p.Length, off); to != off {
		l.ScrollBy(float32(to-off) / per)
	}
}

// OverflowFade fades the top and bottom 16dp of area into bg on each side
// where content continues past it, so a cut-off row reads as more to
// scroll to.
func OverflowFade(gtx layout.Context, area image.Rectangle, bg color.NRGBA, above, below bool) {
	h := min(gtx.Dp(16), area.Dy()/2)
	clear := bg
	clear.A = 0
	band := func(r image.Rectangle, from, to color.NRGBA) {
		defer clip.Rect(r).Push(gtx.Ops).Pop()
		paint.LinearGradientOp{
			Stop1: f32.Pt(0, float32(r.Min.Y)), Color1: from,
			Stop2: f32.Pt(0, float32(r.Max.Y)), Color2: to,
		}.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
	}
	if above {
		band(image.Rect(area.Min.X, area.Min.Y, area.Max.X, area.Min.Y+h), bg, clear)
	}
	if below {
		band(image.Rect(area.Min.X, area.Max.Y-h, area.Max.X, area.Max.Y), clear, bg)
	}
}
