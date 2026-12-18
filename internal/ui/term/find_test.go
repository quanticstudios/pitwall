package term

import (
	"image"
	"image/color"
	"testing"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
	"github.com/quanticstudios/pitwall/internal/vt"
)

func TestFindHighlight(t *testing.T) {
	v := &View{}
	th := testTheme()
	th.Yellow = color.NRGBA{R: 0xee, G: 0xcc, A: 0xff}
	g := grid("error here", "no match", "Error error")
	draw := func() { v.Layout(testContext(image.Pt(400, 300)), th, g, vt.Modes{}, true) }
	// row is row y's image as drawn with the current match at column cur.
	row := func(y, cur int) *image.RGBA {
		t.Helper()
		cells := g.Cells[y*g.Cols : (y+1)*g.Cols]
		if c := v.finds(g, y); c != cur && !(cur < 0 && c == noCur) {
			t.Fatalf("row %d: current match at %d, want %d", y, c, cur)
		}
		r := v.prev[v.hashRow(cells, -1, -1, nil, v.finds(g, y))] // drawRows swaps the frame's rows into prev
		if r == nil {
			t.Fatalf("row %d with the current match at %d was not drawn", y, cur)
		}
		return r.img
	}
	bg := func(img *image.RGBA, col int) color.NRGBA {
		c := img.RGBAAt(col*v.cell.X+1, 1)
		return color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A}
	}
	soft := theme.Mix(th.TermBg, th.Yellow, 0.3)

	v.SetFind("error", image.Pt(6, 2))
	draw()
	if c := bg(row(0, -1), 0); c != soft {
		t.Errorf("a match: %v, want %v", c, soft)
	}
	if c := bg(row(0, -1), 6); c != th.TermBg {
		t.Errorf("after a match: %v", c)
	}
	if c := bg(row(2, 6), 0); c != soft {
		t.Errorf("lower case matches Error: %v", c)
	}
	if c := bg(row(2, 6), 6); c != th.Yellow {
		t.Errorf("the current match: %v, want %v", c, th.Yellow)
	}

	v.SetFind("Error", image.Pt(0, -1))
	draw()
	if c := bg(row(2, -1), 6); c != th.TermBg {
		t.Errorf("a capital turns case on: %v", c)
	}

	v.SetFind("", image.Pt(0, -1))
	draw()
	if c := bg(row(0, -1), 0); c != th.TermBg {
		t.Errorf("closed: %v", c)
	}
}

// TestFindHighlightAcrossWrap: a match a soft wrap splits lights on both
// rows, and the current one is solid on both.
func TestFindHighlightAcrossWrap(t *testing.T) {
	v := &View{}
	th := testTheme()
	th.Yellow = color.NRGBA{R: 0xee, G: 0xcc, A: 0xff}
	g := grid("see exam", "ple.com!", "example")
	g.Wrapped = []bool{true, false, false}
	soft := theme.Mix(th.TermBg, th.Yellow, 0.3)
	for _, tc := range []struct {
		cur  image.Point
		want color.NRGBA
	}{{image.Pt(4, 0), th.Yellow}, {image.Pt(0, 2), soft}} {
		v.SetFind("example", tc.cur)
		v.Layout(testContext(image.Pt(400, 300)), th, g, vt.Modes{}, true)
		bg := func(y, col int) color.NRGBA {
			t.Helper()
			r := v.prev[v.hashRow(g.Cells[y*g.Cols:(y+1)*g.Cols], -1, -1, nil, v.finds(g, y))]
			if r == nil {
				t.Fatalf("row %d not drawn", y)
			}
			c := r.img.RGBAAt(col*v.cell.X+1, 1)
			return color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A}
		}
		if c := bg(0, 4); c != tc.want {
			t.Errorf("cur %v: the match's start: %v, want %v", tc.cur, c, tc.want)
		}
		if c := bg(1, 2); c != tc.want {
			t.Errorf("cur %v: its end past the wrap: %v, want %v", tc.cur, c, tc.want)
		}
		if c := bg(1, 3); c != th.TermBg {
			t.Errorf("cur %v: after the match: %v", tc.cur, c)
		}
	}
}

// TestFindMatchReadable: text in a match that is not the current one stays
// readable over the tint, even when the program printed it in dim yellow.
func TestFindMatchReadable(t *testing.T) {
	v := &View{}
	th := testTheme()
	th.Yellow = color.NRGBA{R: 0xee, G: 0xcc, A: 0xff}
	g := grid("error")
	for i := range g.Cells {
		g.Cells[i].FG = vt.RGBFlag | 0x8a7a20 // dim yellow, near the tint
	}
	v.SetFind("error", image.Pt(0, -1))
	v.Layout(testContext(image.Pt(400, 300)), th, g, vt.Modes{}, true)
	j := &rowJob{cells: g.Cells}
	v.prepare(j, g, -1, -1, 0, v.finds(g, 0))
	if c := theme.Contrast(j.st[0].fg, j.st[0].bg); c < theme.MinContrast {
		t.Errorf("contrast %.2f of %v on %v, want at least %.1f", c, j.st[0].fg, j.st[0].bg, theme.MinContrast)
	}
}
