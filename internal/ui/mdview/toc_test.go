package mdview

import (
	"testing"

	"gioui.org/f32"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestOutline: the header's outline button lists the headings down to
// level 3, and a click on one scrolls to it and closes the list.
func TestOutline(t *testing.T) {
	src := "# One\n\n" + longTail() + "## Two\n\n" + longTail() + "#### Deep\n\ntext\n"
	rd := newReader(t, src, 400)
	pad := rd.gtx.Dp(theme.SpaceS)
	click(&rd.r, f32.Pt(float32(pad+14), 22))
	rd.frame()
	rd.frame() // the invalidate the click asked for
	if !rd.v.toc.on || len(rd.v.toc.heads) != 2 {
		t.Fatalf("outline on %v, heads %v", rd.v.toc.on, rd.v.toc.heads)
	}
	// the second row, under the header
	y := rd.gtx.Dp(44) + 1 + pad + pad + rd.gtx.Dp(30) + rd.gtx.Dp(15)
	click(&rd.r, f32.Pt(float32(pad+40), float32(y)))
	rd.frame()
	rd.frame()
	if rd.v.toc.on {
		t.Errorf("the outline stayed open")
	}
	two := rd.v.toc.heads[1]
	if got := rd.top(two).Y; got < 0 || int(got) > rd.gtx.Dp(44)+rd.gtx.Dp(theme.SpaceXL)+2 {
		t.Errorf("Two's top at %v after the click (scroll %d)", got, rd.v.scroll)
	}
}
