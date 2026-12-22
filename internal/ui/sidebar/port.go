package sidebar

import (
	"image"
	"image/color"
	"strconv"

	"gioui.org/layout"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// PortChip draws a tab's first listening port on base, ":3010" as quiet as
// the time, with no fill; Fg while hovered.
func PortChip(gtx layout.Context, th *theme.Theme, port int, base color.NRGBA, hovered bool) layout.Dimensions {
	col := th.Readable(th.TextQuiet, base)
	if hovered {
		col = th.Fg
	}
	h := th.Dp(gtx.Metric, 16.5) // PRChip's height
	gtx.Constraints.Min = image.Point{}
	gtx.Constraints.Max.Y = h
	return hrowFit(gtx, h, 0, item{w: func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), col, ":"+strconv.Itoa(port))
	}})
}
