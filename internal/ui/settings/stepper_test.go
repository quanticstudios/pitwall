package settings

import (
	"image"
	"os"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestStepLineHeight: + on a line height of 1.1 saves 1.15, not the
// float sum 1.1500000000000001, and - from there saves 1.1 again.
func TestStepLineHeight(t *testing.T) {
	d := newPage(t, 1000, 2000)
	d.s.Font.LineHeight = 1.1
	d.frame()
	d.press(t, "font.line_height+")
	b, _ := os.ReadFile(d.p.path())
	if !strings.Contains(string(b), "line_height = 1.15\n") {
		t.Fatalf("+ from 1.1 saved:\n%s\nwant line_height = 1.15", b)
	}
	d.s.Font.LineHeight = 1.15
	d.frame()
	d.press(t, "font.line_height-")
	b, _ = os.ReadFile(d.p.path())
	if !strings.Contains(string(b), "line_height = 1.1\n") {
		t.Fatalf("- from 1.15 saved:\n%s\nwant line_height = 1.1", b)
	}
}

// TestWholeStepperKeepsFraction: ui_size = 14.5 in the file shows as
// 14.5 on its whole-number stepper, + saves 15 and - saves 14.
func TestWholeStepperKeepsFraction(t *testing.T) {
	d := newPage(t, 1000, 2000)
	d.s.Font.UISize = 14.5
	d.frame()
	if got := d.p.fl.nums["font.ui_size"].e.Text(); got != "14.5" {
		t.Fatalf("ui_size 14.5 shows %q", got)
	}
	d.press(t, "font.ui_size+")
	if b, _ := os.ReadFile(d.p.path()); !strings.Contains(string(b), "ui_size = 15\n") {
		t.Fatalf("+ from 14.5 saved:\n%s\nwant ui_size = 15", b)
	}
	d.frame()
	d.press(t, "font.ui_size-")
	if b, _ := os.ReadFile(d.p.path()); !strings.Contains(string(b), "ui_size = 14\n") {
		t.Fatalf("- from 14.5 saved:\n%s\nwant ui_size = 14", b)
	}
}

// TestStepperRangeErrorNamesRow: a number out of range names the row as
// the page shows it, not the config key.
func TestStepperRangeErrorNamesRow(t *testing.T) {
	d := newPage(t, 1000, 2000)
	f := d.p.fl.nums["font.ui_size"]
	d.r.Source().Execute(key.FocusCmd{Tag: &f.e})
	d.frame()
	f.e.SetText("99")
	d.key(key.NameReturn)
	if !strings.HasPrefix(d.p.err, "Interface text size takes") {
		t.Fatalf("error %q, want it to start with the row's label", d.p.err)
	}
}

// TestStepperFieldFitsTop: with a 20sp interface font the scrollback
// stepper is wide enough for its top value between the two buttons.
func TestStepperFieldFitsTop(t *testing.T) {
	var ops op.Ops
	var p Page
	p.th = theme.Dark()
	p.th.TextSize = 20
	gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Constraints{Max: image.Pt(1000, 200)}}
	top := p.text(gtx, p.th.UIFont, p.th.Sp(theme.Body), p.th.Fg, config.Number(config.MaxScrollback))
	d := p.stepper("Scrollback", "terminal", "scrollback", 10000, 1000, config.MaxScrollback, 10000, config.DefaultScrollback)(gtx)
	buttons := 3 * p.ctl(gtx, 28) // reset, - and +
	if d.Size.X < buttons+top.Size.X+gtx.Dp(8) {
		t.Fatalf("stepper %dpx wide, want at least %d for the buttons and %dpx of text", d.Size.X, buttons+top.Size.X+8, top.Size.X)
	}
}

// TestCatMenuStripPassesRows: in the short narrow menu the wheel over
// the scrollbar's strip scrolls the list, rows end before the strip so
// it takes no click meant for them, and a click at a row's right edge
// opens that category.
func TestCatMenuStripPassesRows(t *testing.T) {
	d := newPage(t, 640, 360)
	d.p.dd = catMenu
	d.frame()
	d.frame()
	// The panel is 220dp wide at x 16 and y 48, rows 32dp apart from y 52.
	d.wheel(f32.Pt(232, 200), 2000)
	if d.p.catList.Position.First == 0 {
		t.Fatal("the wheel over the scrollbar's strip did not scroll the menu")
	}
	d.wheel(f32.Pt(80, 200), -2000)
	var ops op.Ops
	gtx := narrowCtx(&ops, 640)
	pad := gtx.Dp(theme.SpaceXS)
	if right, strip := 16+pad+catRowWidth(gtx, 220, pad, true), 16+220-kit.ScrollbarStrip; right > strip {
		t.Fatalf("rows end at x %d, under the strip from x %d", right, strip)
	}
	if w := catRowWidth(gtx, 220, pad, false); w != 220-2*pad {
		t.Fatalf("rows of a menu that fits are %d wide, want the panel's inside, %d", w, 220-2*pad)
	}
	d.click(f32.Pt(float32(16+pad+catRowWidth(gtx, 220, pad, true)-1), 52+32+16))
	if d.p.cat != 1 || d.p.dd != "" {
		t.Fatalf("a click at the second row's right edge picked %q with the menu %q", categories[d.p.cat].name, d.p.dd)
	}
}
