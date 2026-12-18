package kit

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// IconButton draws a square button of size s in c, filled and pressed as
// Button is, with icon drawing its glyph in a 14dp box in the color given.
// Ghost suits a toolbar of them.
func IconButton(gtx layout.Context, th *theme.Theme, c *widget.Clickable, k Kind, s Size, icon func(gtx layout.Context, col color.NRGBA, size int)) layout.Dimensions {
	return iconButton(gtx, th, c, k, s, "", icon)
}

// IconButtonTip is IconButton with a label: screen readers read it, and a
// Tooltip shows it once the pointer rests on the button.
func IconButtonTip(gtx layout.Context, th *theme.Theme, c *widget.Clickable, k Kind, s Size, label string, icon func(gtx layout.Context, col color.NRGBA, size int)) layout.Dimensions {
	if label == "" {
		return IconButton(gtx, th, c, k, s, icon)
	}
	fades.Lock()
	tip := &fadeOf(gtx, c).tip
	fades.Unlock()
	return tip.Layout(gtx, th, label, func(gtx layout.Context) layout.Dimensions {
		return iconButton(gtx, th, c, k, s, label, icon)
	})
}

func iconButton(gtx layout.Context, th *theme.Theme, c *widget.Clickable, k Kind, s Size, label string, icon func(gtx layout.Context, col color.NRGBA, size int)) layout.Dimensions {
	h, _, _ := s.metrics(th)
	l := lookOf(gtx, th, c, k)
	if l.live {
		l = eased(gtx, c, l)
	}
	side := gtx.Dp(h)
	size := image.Pt(side, side)
	draw := func(gtx layout.Context) layout.Dimensions {
		describe(gtx, label, l.live)
		r := gtx.Dp(theme.RadiusControl)
		rect := image.Rectangle{Max: size}
		if l.focus {
			FocusRing(gtx, th, rect, r)
		}
		if l.ring.A > 0 {
			paint.FillShape(gtx.Ops, l.ring, clip.UniformRRect(rect, r).Op(gtx.Ops))
			paint.FillShape(gtx.Ops, l.fill, clip.UniformRRect(rect.Inset(1), r-1).Op(gtx.Ops))
		}
		is := gtx.Dp(14)
		o := op.Offset(image.Pt((side-is)/2, (side-is)/2+l.dy)).Push(gtx.Ops)
		icon(gtx, l.fg, is)
		o.Pop()
		return layout.Dimensions{Size: size}
	}
	gtx.Constraints.Min = image.Point{}
	if !l.live {
		defer paint.PushOpacity(gtx.Ops, 0.5).Pop()
		defer clip.Rect{Max: size}.Push(gtx.Ops).Pop() // the area describe labels
		return draw(gtx)
	}
	return Clickable(gtx, c, draw)
}
