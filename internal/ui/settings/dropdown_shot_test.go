package settings

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/font"
	"gioui.org/gpu/headless"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestDropdownShot draws the Machine load dropdown open into
// $PITWALL_RENDER_DIR; it skips without it.
func TestDropdownShot(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	var p Page
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	p.th = theme.Dark()
	p.dd = "pick:sidebar.machine_load"
	w := p.dropdown("sidebar", "machine_load", []string{config.MachineLoadOff, config.MachineLoadWarn, config.MachineLoadAlways},
		[]string{"Off", "When busy", "Always"}, config.MachineLoadWarn)
	size := image.Pt(320, 220)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var ops op.Ops
	for range 2 {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(size), Now: time.Unix(1e9, 0)}
		paint.Fill(gtx.Ops, p.th.Surface)
		o := op.Offset(image.Pt(40, 30)).Push(gtx.Ops)
		w(gtx)
		o.Pop()
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "settings-dropdown.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestDocsCostShot draws the Settings > Usage Cost and Totals sections into
// $PITWALL_RENDER_DIR/docs-cost.png; it skips without PITWALL_RENDER_DIR.
func TestDocsCostShot(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.Local)
	days := make([]time.Time, 30)
	for i := range days {
		days[i] = now.AddDate(0, 0, -(29 - i))
	}
	claudeDaily := []float64{
		0.85, 1.45, 1.50, 2.05, 2.25, 1.80, 1.15, 1.40, 1.95, 1.55,
		1.40, 1.85, 1.85, 1.80, 1.25, 2.38, 2.05, 1.25, 1.15, 1.82,
		1.85, 0.90, 1.32, 0.96, 1.32, 0.96, 1.28, 1.38, 1.72, 1.12,
	}
	codexDaily := []float64{
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0, 2.95, 5.18, 2.58, 2.28, 3.22, 1.92, 4.10, 3.11,
	}
	var claudeCost, codexCost float64
	daily := make([]flow.DayUse, 30)
	for i := range 30 {
		claudeCost += claudeDaily[i]
		codexCost += codexDaily[i]
		daily[i] = flow.DayUse{Cost: claudeDaily[i] + codexDaily[i]}
	}
	claudeTok := flow.Tokens{Input: 7_400_000, CacheRead: 66_300_000, Output: 1_200_000}
	codexTok := flow.Tokens{Input: 3_300_000, CacheRead: 27_800_000, Output: 580_000}
	rep := &flow.Report{
		Days:     days,
		Cost:     claudeCost + codexCost,
		Sessions: 38,
		Tokens:   flow.Tokens{Input: claudeTok.Input + codexTok.Input, CacheRead: claudeTok.CacheRead + codexTok.CacheRead, Output: claudeTok.Output + codexTok.Output},
		Savings:  285.96,
		Daily:    daily,
		Providers: []flow.ProviderUse{
			{Provider: model.ProviderClaude, Sessions: 30, Cost: claudeCost, Tokens: claudeTok, Daily: claudeDaily},
			{Provider: model.ProviderCodex, Sessions: 8, Cost: codexCost, Tokens: codexTok, Daily: codexDaily},
		},
	}

	var p Page
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	p.th = theme.Dark()
	p.cat = catUsage
	p.us.days = 30
	p.us.report = rep
	p.us.of = [2]int{p.us.gen, 30}

	secs := p.usage()
	// secs[0] is Limits; secs[1] is Cost; secs[2] is Totals.
	wantSecs := secs[1:3]

	size := image.Pt(735, 505)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var ops op.Ops
	for range 2 {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(size), Now: now}
		paint.Fill(gtx.Ops, p.th.Bg)
		pad := gtx.Dp(16)
		inner := size.X - 2*pad
		y := gtx.Dp(12)
		for si, s := range wantSecs {
			if si > 0 {
				y += gtx.Dp(24)
			}
			if s.title != "" {
				o := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
				g := gtx
				g.Constraints = gl.Constraints{Min: image.Pt(inner, 0), Max: image.Pt(inner, size.Y)}
				d := p.text(g, weight(p.th.UIFont, font.Medium), p.th.Sp(theme.Body), p.th.Fg, s.title)
				o.Pop()
				y += d.Size.Y + gtx.Dp(10)
			}
			for ri, r := range s.rows {
				o := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
				g := gtx
				g.Constraints = gl.Constraints{Min: image.Pt(inner, 0), Max: image.Pt(inner, size.Y)}
				d := p.card(g, r, ri == 0, ri == len(s.rows)-1)
				o.Pop()
				y += d.Size.Y
			}
		}
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "docs-cost.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
