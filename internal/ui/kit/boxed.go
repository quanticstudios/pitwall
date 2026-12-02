package kit

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// Boxed draws w on a rounded fill with a 1px border, as wide as the
// constraints allow: the review view's and the plan card's comments.
func Boxed(gtx layout.Context, fill, border color.NRGBA, w layout.Widget) layout.Dimensions {
	pad := image.Pt(gtx.Dp(12), gtx.Dp(8))
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(gtx.Constraints.Max.X-2*pad.X, 0), Max: gtx.Constraints.Max.Sub(pad.Mul(2))}
	d := w(g)
	call := m.Stop()
	sz := image.Pt(gtx.Constraints.Max.X, d.Size.Y+2*pad.Y)
	r := gtx.Dp(6)
	paint.FillShape(gtx.Ops, border, clip.UniformRRect(image.Rectangle{Max: sz}, r).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rect(1, 1, sz.X-1, sz.Y-1), r-1).Op(gtx.Ops))
	o := op.Offset(pad).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return layout.Dimensions{Size: sz}
}
