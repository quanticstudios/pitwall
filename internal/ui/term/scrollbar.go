package term

import (
	"fmt"
	"image"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// toBottom and toTop are scroll distances past either end of any
// scrollback, which the daemon clamps.
const (
	toBottom = -1 << 30
	toTop    = 1 << 30
)

// scrollBar is the overlay scrollbar's geometry as last drawn, which the
// pointer events of the next frame hit, and its drag.
type scrollBar struct {
	hit   image.Rectangle // the strip that takes clicks; empty while hidden
	track image.Rectangle // where the thumb moves
	thumb image.Rectangle
	most  int // scrMax as drawn

	hover bool
	drag  bool
	held  bool // the pill took the press: its drag and release go nowhere
	grab  int  // the pointer's distance below the thumb's top as the drag began
	want  int  // the offset the drag has asked for so far

	pill      image.Rectangle // the jump-to-bottom pill; empty while hidden
	pillN     int             // the line count its image shows
	pillLabel string          // and its text
	labels    [2]string       // the long and short labels for labelsN lines
	labelsN   int
	pillImg   *image.RGBA
	pillOp    paint.ImageOp
}

// barGeom is the scrollbar for a view of size scrolled off lines back of
// at most most, rows tall: the thumb on a track 2dp in from the right
// edge. in, w and minThumb are 2dp, 6dp and 24dp in pixels.
func barGeom(size image.Point, off, most, rows, in, w, minThumb int) (track, thumb image.Rectangle) {
	track = image.Rect(size.X-in-w, in, size.X-in, size.Y-in)
	h := min(track.Dy(), max(minThumb, track.Dy()*rows/(most+rows)))
	top := track.Min.Y + (track.Dy()-h)*(most-min(off, most))/most
	return track, image.Rect(track.Min.X, top, track.Max.X, top+h)
}

// offsetAt is the scroll offset that puts the thumb's top grab pixels
// above y.
func (b *scrollBar) offsetAt(y int) int {
	span := b.track.Dy() - b.thumb.Dy()
	if span <= 0 {
		return 0
	}
	top := min(max(y-b.grab-b.track.Min.Y, 0), span)
	return b.most - (top*b.most+span/2)/span
}

// barPointer runs a pointer event on the scrollbar or the pill and reports
// whether it took it. A press on the thumb grabs it; one on the track
// jumps there, the thumb centred on the pointer; the pill jumps to the
// live screen.
func (v *View) barPointer(e pointer.Event) bool {
	b := &v.bar
	p := image.Pt(int(e.Position.X), int(e.Position.Y))
	switch e.Kind {
	case pointer.Move:
		b.hover = p.In(b.hit)
		return false
	case pointer.Press:
		if e.Buttons != pointer.ButtonPrimary {
			return false
		}
		if p.In(b.pill) {
			v.scrollLines += toBottom
			b.held = true
			return true
		}
		if !p.In(b.hit) {
			return false
		}
		b.drag, b.want, b.grab = true, v.scrollOff, b.thumb.Dy()/2
		if p.Y >= b.thumb.Min.Y && p.Y < b.thumb.Max.Y {
			b.grab = p.Y - b.thumb.Min.Y
		}
	case pointer.Drag:
		if !b.drag {
			return b.held
		}
	case pointer.Release, pointer.Cancel:
		if !b.drag && !b.held {
			return false
		}
		b.drag, b.held = false, false
		return true
	default:
		return false
	}
	if to := b.offsetAt(p.Y); to != b.want {
		v.scrollLines += to - b.want
		b.want = to
	}
	return true
}

// scrollbar draws aide's overlay thumb on the right edge while the view is
// scrolled back: 6dp wide, 2dp from the edge, white at 14%, at 30% and
// 8dp under the pointer or a drag. Below it sits the pill that says how
// far back the view is and jumps to the live screen.
func (v *View) scrollbar(gtx layout.Context, size image.Point, rows int) {
	b := &v.bar
	if v.scrollOff <= 0 || v.scrMax <= 0 {
		b.hit, b.pill, b.hover = image.Rectangle{}, image.Rectangle{}, false
		return
	}
	b.most = v.scrMax
	b.track, b.thumb = barGeom(size, v.scrollOff, v.scrMax, rows, gtx.Dp(2), gtx.Dp(6), gtx.Dp(24))
	b.hit = image.Rect(b.track.Min.X-gtx.Dp(6), 0, size.X, size.Y)
	r, mix := b.thumb, float32(0.14)
	if b.hover || b.drag {
		r.Min.X, mix = r.Max.X-gtx.Dp(8), 0.3
	}
	c := theme.Mix(v.th.TermBg, v.th.TermFg, mix)
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(r, r.Dx()/2).Op(gtx.Ops))
	v.drawPill(gtx, size)
}

// drawPill draws "N lines up · Jump to bottom ↓" at the bottom right, left
// of the scrollbar, in the terminal's own font; "N up ↓" where that does
// not fit. Its image is drawn again only when N changes.
func (v *View) drawPill(gtx layout.Context, size image.Point) {
	b := &v.bar
	cw, ch := v.cell.X, v.cell.Y
	if b.labels[0] == "" || b.labelsN != v.scrollOff {
		lines := "lines"
		if v.scrollOff == 1 {
			lines = "line"
		}
		b.labels = [2]string{fmt.Sprintf("%d %s up · Jump to bottom ↓", v.scrollOff, lines), fmt.Sprintf("%d up ↓", v.scrollOff)}
		b.labelsN = v.scrollOff
	}
	padX, padY, in, right := cw, ch/4, gtx.Dp(12), gtx.Dp(16)
	h := ch + 2*padY
	var label string
	var n, w int
	for _, l := range b.labels {
		label, n = l, len([]rune(l))
		if w = n*cw + 2*padX; w+in+right <= size.X {
			break
		}
	}
	if w+in+right > size.X || h+2*in > size.Y {
		b.pill = image.Rectangle{}
		return // no room
	}
	b.pill = image.Rect(size.X-right-w, size.Y-in-h, size.X-right, size.Y-in)
	bg := theme.Mix(v.th.TermBg, v.th.TermFg, 0.12)
	if b.pillN != v.scrollOff || b.pillLabel != label || b.pillImg == nil || b.pillImg.Rect.Dx() != w || b.pillImg.Rect.Dy() != h {
		if b.pillImg == nil || b.pillImg.Rect.Dx() != w || b.pillImg.Rect.Dy() != h {
			b.pillImg = image.NewRGBA(image.Rect(0, 0, w, h))
		}
		fillRect(b.pillImg, b.pillImg.Rect, bg)
		fg := theme.Mix(bg, v.th.TermFg, 0.8)
		for i, r := range []rune(label) {
			blit(b.pillImg, padX+i*cw, padY, v.glyph(0, string(r), 1), fg)
		}
		b.pillN, b.pillLabel, b.pillOp = v.scrollOff, label, paint.NewImageOp(b.pillImg)
		b.pillOp.Filter = paint.FilterNearest
	}
	t := op.Offset(b.pill.Min).Push(gtx.Ops)
	rc := clip.UniformRRect(image.Rectangle{Max: b.pill.Size()}, h/2).Push(gtx.Ops)
	b.pillOp.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	rc.Pop()
	t.Pop()
}
