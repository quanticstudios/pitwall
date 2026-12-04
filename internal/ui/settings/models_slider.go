package settings

import (
	"fmt"
	"image"
	"math"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// modelSlider holds pointer/drag/focus state for one score or weight slider.
type modelSlider struct {
	tag      int
	resetBtn widget.Clickable
	dragging bool
	hovered  bool
	width    int // last laid-out track width in px
}

type sliderSpec struct {
	label   string
	min     float64
	max     float64
	step    float64
	value   float64
	base    float64
	noBoard bool
	isScore bool // score sliders say "boards X"; weight sliders say "default X"
}

// snapToStep snaps raw onto [lo, hi] in multiples of step.
func snapToStep(raw, lo, hi, step float64) float64 {
	if step <= 0 {
		return min(hi, max(lo, raw))
	}
	n := math.Round((raw - lo) / step)
	v := lo + n*step
	// Keep 0.5 increments exact.
	v = math.Round(v*100) / 100
	return min(hi, max(lo, v))
}

func sliderWasText(sp sliderSpec) string {
	mine := sp.value != sp.base
	if !sp.isScore {
		if mine {
			return fmt.Sprintf("default %s", fmtScore(sp.base))
		}
		return ""
	}
	if mine {
		if sp.noBoard {
			return fmt.Sprintf("default %s, no board", fmtScore(sp.base))
		}
		return fmt.Sprintf("boards %s", fmtScore(sp.base))
	}
	if sp.noBoard {
		return fmt.Sprintf("no board, default %s", fmtScore(sp.base))
	}
	return ""
}

func fmtSignedDelta(d float64) string {
	if d > 0 {
		return "+" + fmtScore(d)
	}
	return "\u2212" + fmtScore(-d)
}

// layout draws one slider (label + value/delta/reset, track with board tick and
// thumb, and optional "boards X" / "no board, default 5" line). It returns the
// new value and true when the user moved or reset it this frame.
func (s *modelSlider) layout(p *Page, gtx gl.Context, sp sliderSpec) (gl.Dimensions, float64, bool) {
	th := p.th
	w := gtx.Constraints.Max.X
	r := gtx.Dp(7)
	trackW := max(w, 2*r+1)
	if s.width == 0 {
		s.width = trackW
	}

	nextVal := sp.value
	changed := false

	// Reset button clicks.
	for s.resetBtn.Clicked(gtx) {
		if sp.value != sp.base {
			nextVal, changed = sp.base, true
			gtx.Execute(key.FocusCmd{Tag: &s.tag})
		}
	}

	// Pointer press and drag along the track.
	posToVal := func(px float32) float64 {
		span := float32(max(1, s.width-2*r))
		t := float64((px - float32(r)) / span)
		t = min(1, max(0, t))
		return snapToStep(sp.min+t*(sp.max-sp.min), sp.min, sp.max, sp.step)
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &s.tag,
			Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Enter | pointer.Leave,
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Enter:
			s.hovered = true
		case pointer.Leave:
			s.hovered = false
		case pointer.Press:
			if e.Buttons.Contain(pointer.ButtonPrimary) {
				s.dragging = true
				gtx.Execute(key.FocusCmd{Tag: &s.tag})
				if v := posToVal(e.Position.X); v != nextVal {
					nextVal, changed = v, true
				}
			}
		case pointer.Drag:
			if s.dragging {
				if v := posToVal(e.Position.X); v != nextVal {
					nextVal, changed = v, true
				}
			}
		case pointer.Release, pointer.Cancel:
			s.dragging = false
		}
	}

	// Keyboard stepping when focused.
	for {
		ev, ok := gtx.Event(
			key.FocusFilter{Target: &s.tag},
			key.Filter{Focus: &s.tag, Name: key.NameLeftArrow},
			key.Filter{Focus: &s.tag, Name: key.NameRightArrow},
			key.Filter{Focus: &s.tag, Name: key.NameUpArrow},
			key.Filter{Focus: &s.tag, Name: key.NameDownArrow},
			key.Filter{Focus: &s.tag, Name: key.NameHome},
			key.Filter{Focus: &s.tag, Name: key.NameEnd},
		)
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		var cand float64
		switch e.Name {
		case key.NameLeftArrow, key.NameDownArrow:
			cand = snapToStep(nextVal-sp.step, sp.min, sp.max, sp.step)
		case key.NameRightArrow, key.NameUpArrow:
			cand = snapToStep(nextVal+sp.step, sp.min, sp.max, sp.step)
		case key.NameHome:
			cand = sp.min
		case key.NameEnd:
			cand = sp.max
		default:
			continue
		}
		if cand != nextVal {
			nextVal, changed = cand, true
		}
	}

	sp.value = nextVal
	mine := sp.value != sp.base
	s.width = w

	// Top row: axis label on left, value (+ delta + reset icon when moved) on right.
	valCol := th.Fg
	if mine {
		valCol = th.Primary
	}
	rm := op.Record(gtx.Ops)
	rg := gtx
	rg.Constraints.Min = image.Point{}
	var rightParts []gl.Widget
	rightParts = append(rightParts, func(gtx gl.Context) gl.Dimensions {
		return p.text(gtx, th.MonoFont, th.Sp(theme.Body), valCol, fmtScore(sp.value))
	})
	if mine {
		delta := fmtSignedDelta(sp.value - sp.base)
		deltaCol := th.Readable(th.Yellow, th.SurfaceSecondary)
		rightParts = append(rightParts, func(gtx gl.Context) gl.Dimensions {
			return p.text(gtx, th.UIFont, th.Sp(theme.Small), deltaCol, delta)
		})
		rightParts = append(rightParts, func(gtx gl.Context) gl.Dimensions {
			return kit.Clickable(gtx, &s.resetBtn, func(gtx gl.Context) gl.Dimensions {
				sz := gtx.Dp(16)
				fg := th.Muted
				if s.resetBtn.Hovered() {
					rrect(gtx, th.SurfaceElevated, image.Rect(0, 0, sz, sz), gtx.Dp(4))
					fg = th.Fg
				}
				if gtx.Focused(&s.resetBtn) {
					kit.FocusRing(gtx, th, image.Rect(0, 0, sz, sz), gtx.Dp(4))
				}
				is := gtx.Dp(10)
				o := op.Offset(image.Pt((sz-is)/2, (sz-is)/2)).Push(gtx.Ops)
				icon(gtx, fg, is, crossGlyph)
				o.Pop()
				return gl.Dimensions{Size: image.Pt(sz, sz)}
			})
		})
	}
	rightD := hstack(rg, 2, rightParts...)
	rightCall := rm.Stop()

	availLeft := max(0, w-rightD.Size.X-gtx.Dp(4))
	lm := op.Record(gtx.Ops)
	lg := gtx
	lg.Constraints = gl.Constraints{Max: image.Pt(availLeft, gtx.Constraints.Max.Y)}
	leftD := p.text(lg, th.UIFont, th.Sp(theme.Small), th.Muted, sp.label)
	leftCall := lm.Stop()
	// If the axis label gets clipped beside a moved value+delta+reset, step down to Caption so it stays readable on one line.
	if mine {
		fullG := gtx
		fullG.Constraints = gl.Constraints{Max: image.Pt(w, gtx.Constraints.Max.Y)}
		fm := op.Record(gtx.Ops)
		fullD := p.text(fullG, th.UIFont, th.Sp(theme.Small), th.Muted, sp.label)
		_ = fm.Stop()
		if fullD.Size.X > availLeft {
			lm2 := op.Record(gtx.Ops)
			leftD = p.text(lg, th.UIFont, th.Sp(theme.Caption), th.Muted, sp.label)
			leftCall = lm2.Stop()
		}
	}

	topH := max(gtx.Dp(20), max(leftD.Size.Y, rightD.Size.Y))
	lo := op.Offset(image.Pt(0, (topH-leftD.Size.Y)/2)).Push(gtx.Ops)
	leftCall.Add(gtx.Ops)
	lo.Pop()
	ro := op.Offset(image.Pt(max(0, w-rightD.Size.X), (topH-rightD.Size.Y)/2)).Push(gtx.Ops)
	rightCall.Add(gtx.Ops)
	ro.Pop()

	// Track row (height 24dp): track at y=6..10, thumb centered at y=8,
	// board default tick at y=15..24.
	y := topH + gtx.Dp(2)
	trackH := gtx.Dp(24)
	to := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
	{
		frac := func(v float64) float64 {
			if sp.max <= sp.min {
				return 0
			}
			return min(1, max(0, (v-sp.min)/(sp.max-sp.min)))
		}
		cx := func(v float64) int {
			return r + int(math.Round(float64(max(0, w-2*r))*frac(v)))
		}
		barH := max(2, gtx.Dp(4))
		cy := gtx.Dp(8)
		barY := cy - barH/2
		barR := barH / 2
		thumbX := cx(sp.value)

		trackBg := theme.Mix(th.SurfaceSecondary, th.Fg, 0.14)
		fillCol := theme.Mix(th.Muted, th.Fg, 0.65)
		if mine {
			fillCol = th.Primary
		}

		// Full background track.
		rrect(gtx, trackBg, image.Rect(0, barY, w, barY+barH), barR)
		// Active fill up to thumb center.
		if thumbX > 0 {
			rrect(gtx, fillCol, image.Rect(0, barY, min(w, thumbX), barY+barH), barR)
		}

		// Board default tick under the track when moved from base.
		if mine {
			bx := cx(sp.base)
			tw := max(2, gtx.Dp(2))
			tickRect := image.Rect(bx-tw/2, gtx.Dp(15), bx-tw/2+tw, gtx.Dp(24))
			rrect(gtx, theme.Mix(th.Muted, th.Fg, 0.65), tickRect, max(1, gtx.Dp(1)))
		}

		// Thumb with surface halo and optional focus ring.
		haloR := r + gtx.Dp(2)
		if gtx.Focused(&s.tag) {
			fr := haloR + gtx.Dp(2)
			rrect(gtx, th.Primary, image.Rect(thumbX-fr, cy-fr, thumbX+fr, cy+fr), fr)
		}
		rrect(gtx, th.SurfaceSecondary, image.Rect(thumbX-haloR, cy-haloR, thumbX+haloR, cy+haloR), haloR)
		thumbCol := th.Fg
		if s.dragging {
			thumbCol = th.Primary
		}
		rrect(gtx, thumbCol, image.Rect(thumbX-r, cy-r, thumbX+r, cy+r), r)
		if s.dragging {
			ir := max(2, r-gtx.Dp(3))
			rrect(gtx, th.OnPrimary, image.Rect(thumbX-ir, cy-ir, thumbX+ir, cy+ir), ir)
		}

		// Hit area with pointer cursor.
		area := clip.Rect{Max: image.Pt(w, trackH)}.Push(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		event.Op(gtx.Ops, &s.tag)
		area.Pop()
	}
	to.Pop()
	y += trackH

	// Optional "boards X" / "no board, default 5" / "default X" caption under track.
	if was := sliderWasText(sp); was != "" {
		y += gtx.Dp(2)
		wo := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		wg := gtx
		wg.Constraints = gl.Constraints{Max: image.Pt(w, gtx.Constraints.Max.Y)}
		wd := p.para(wg, th.UIFont, th.Sp(theme.Small), th.Muted, was)
		wo.Pop()
		y += wd.Size.Y
	}

	return gl.Dimensions{Size: image.Pt(w, y)}, nextVal, changed
}

// rightChevronGlyph draws a right-pointing disclosure arrow (>).
func rightChevronGlyph(p *clip.Path, s float32) {
	p.MoveTo(f32.Pt(6*s, 4*s))
	p.LineTo(f32.Pt(10*s, 8*s))
	p.LineTo(f32.Pt(6*s, 12*s))
}
