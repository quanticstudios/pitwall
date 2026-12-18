package fleet

import (
	"image"
	"strconv"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// segLabels are the switch's two halves, left to right.
var segLabels = [2]string{"Triage", "Timeline"}

// segMode is the Mode each half of the switch picks.
var segMode = [2]Mode{ModeTriage, ModeTimeline}

// drawHeader is the fleet view's top bar in both views: Fleet, the scope,
// the Triage | Timeline switch, the count chips, Messages and Close.
func (v *View) drawHeader(gtx layout.Context, th *theme.Theme, f Frame, r image.Rectangle) {
	for i := range v.tri.seg {
		for v.tri.seg[i].Clicked(gtx) {
			v.SetMode(segMode[i])
		}
	}
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect(r).Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(r.Min.X, r.Max.Y-max(1, gtx.Dp(1)), r.Max.X, r.Max.Y)).Op())
	o := op.Offset(r.Min).Push(gtx.Ops)
	defer o.Pop()
	h := float32(r.Dy()) / p.px
	mid := h / 2
	x := float32(18)
	x += p.text(graph.Point{X: x, Y: mid - 10}, semi(th.UIFont), theme.Large, th.Fg, "Fleet") + 14
	right := float32(r.Dx())/p.px - 18
	{
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(r.Dx(), r.Dy())}
		d := kit.ButtonHint(g, th, &v.close, kit.Secondary, kit.Small, "Close", "Esc")
		call := m.Stop()
		right -= float32(d.Size.X) / p.px
		co := op.Offset(image.Pt(int(right*p.px), (r.Dy()-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		co.Pop()
		right -= 12
	}
	ddX := right - float32(ddW)
	if room := min(float32(180), ddX-110-x-170); room >= 80 {
		tr := image.Rectangle{Min: p.pt(graph.Point{X: x, Y: mid - 14}).Round(), Max: p.pt(graph.Point{X: x + room, Y: mid + 14}).Round()}
		v.drawScope(gtx, th, f, tr)
		x += room + 10
	}
	x += v.drawSwitch(p, x, mid) + 12
	for _, c := range chips(th, f.Graph, v.clock) {
		txt := strconv.Itoa(c.n) + " " + c.word
		m := op.Record(gtx.Ops)
		w := p.text(graph.Point{}, th.UIFont, theme.Small, th.Fg, txt)
		call := m.Stop()
		cw := w + 30
		if x+cw > ddX-130 {
			break
		}
		box := image.Rectangle{Min: p.pt(graph.Point{X: x, Y: mid - 12}).Round(), Max: p.pt(graph.Point{X: x + cw, Y: mid + 12}).Round()}
		paint.FillShape(gtx.Ops, th.Border, clip.UniformRRect(box, box.Dy()/2).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(box.Inset(1), box.Dy()/2-1).Op(gtx.Ops))
		if c.word == "stalled" {
			p.ring(graph.Point{X: x + 12, Y: mid}, 3, 1.5, c.col, th.Surface)
		} else {
			p.disc(graph.Point{X: x + 12, Y: mid}, 3, c.col)
		}
		to := op.Offset(p.pt(graph.Point{X: x + 20, Y: mid - 8}).Round()).Push(gtx.Ops)
		call.Add(gtx.Ops)
		to.Pop()
		x += cw + 6
	}
	// The label gives way to the switch on a narrow view; the dropdown stays.
	if x <= ddX-98 {
		lw := p.text(graph.Point{X: ddX - 98, Y: mid - 9}, th.UIFont, theme.Body, th.Muted, "Messages")
		keycap(p, ddX-98+lw+8, mid, "M", false)
	}
	tr := image.Rectangle{Min: p.pt(graph.Point{X: ddX, Y: mid - 14}).Round(), Max: p.pt(graph.Point{X: right, Y: mid + 14}).Round()}
	v.ddRect = tr.Add(r.Min)
	drawDropdownTrigger(gtx, th, tr, &v.ddBtn, MessageLabels[v.Messages], v.ddOpen)
	if v.ddOpen {
		items := make([]kit.DropdownItem, len(MessageLabels))
		for i := range items {
			items[i] = kit.DropdownItem{Btn: &v.ddRows[i], Label: MessageLabels[i]}
		}
		at := image.Pt(tr.Min.X, tr.Max.Y+gtx.Dp(4))
		picked, done := v.dd.Layout(gtx, th, at, tr.Dx(), items, int(v.Messages), dropdownStyle(th))
		if picked >= 0 {
			v.Messages = graph.Messages(picked)
		}
		if done {
			v.ddOpen = false
		}
	}
}

// drawSwitch is the segmented Triage | Timeline control with its left edge
// at x, centered on mid: both labels show, the active one filled. It
// returns its width in dp.
func (v *View) drawSwitch(p pen, x, mid float32) float32 {
	th, gtx := p.th, p.gtx
	const padX, inner = 12, 3
	var ws [2]float32
	var calls [2]op.CallOp
	for i, s := range segLabels {
		f, c := th.UIFont, th.Muted
		if segMode[i] == v.Mode {
			f, c = semi(th.UIFont), th.Fg
		}
		m := op.Record(gtx.Ops)
		ws[i] = p.text(graph.Point{}, f, theme.Small, c, s) + 2*padX
		calls[i] = m.Stop()
	}
	w := ws[0] + ws[1] + 2*inner
	box := image.Rectangle{Min: p.pt(graph.Point{X: x, Y: mid - 14}).Round(), Max: p.pt(graph.Point{X: x + w, Y: mid + 14}).Round()}
	rr := gtx.Dp(theme.RadiusControl)
	paint.FillShape(gtx.Ops, th.Border, clip.UniformRRect(box, rr).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(box.Inset(1), rr-1).Op(gtx.Ops))
	sx := x + inner
	for i := range segLabels {
		seg := image.Rectangle{Min: p.pt(graph.Point{X: sx, Y: mid - 11}).Round(), Max: p.pt(graph.Point{X: sx + ws[i], Y: mid + 11}).Round()}
		switch {
		case segMode[i] == v.Mode:
			paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(seg, max(0, rr-2)).Op(gtx.Ops))
		case v.tri.seg[i].Hovered():
			paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(seg, max(0, rr-2)).Op(gtx.Ops))
		}
		to := op.Offset(p.pt(graph.Point{X: sx + padX, Y: mid - 8}).Round()).Push(gtx.Ops)
		calls[i].Add(gtx.Ops)
		to.Pop()
		so := op.Offset(seg.Min).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Exact(seg.Size())
		v.tri.seg[i].Layout(g, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			return layout.Dimensions{Size: seg.Size()}
		})
		so.Pop()
		sx += ws[i]
	}
	return w
}

// SetMode shows mode m, keeping the selection and scrolling it into view.
func (v *View) SetMode(m Mode) {
	if v.Mode == m {
		return
	}
	v.Mode = m
	v.reveal, v.tri.reveal = true, true
	v.motion.reset()
}
