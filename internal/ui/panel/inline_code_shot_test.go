package panel

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestInlineCodeContrast checks that inline code and links meet 4.5:1
// contrast on reply and prompt chips across every built-in and Omarchy
// fixture theme, and that code stays tinted apart from prose and links.
func TestInlineCodeContrast(t *testing.T) {
	check := func(t *testing.T, ct config.Theme) {
		t.Helper()
		th, err := theme.New(ct, config.Font{})
		if err != nil {
			t.Fatalf("theme.New: %v", err)
		}
		d := cdraw{th: th}
		for _, bg := range []color.NRGBA{th.Bg, th.SurfaceSecondary, th.Surface} {
			link := d.linkColor(bg)
			if r := theme.Contrast(link, bg); r < theme.MinContrast {
				t.Errorf("link %+v on %+v: %.2f:1, want >= %.1f", link, bg, r, theme.MinContrast)
			}
		}
		for _, own := range []bool{false, true} {
			d.own = own
			pill := d.codePill()
			code := d.codeColor(pill)
			codeLink := d.linkColor(pill)
			if r := theme.Contrast(code, pill); r < theme.MinContrast {
				t.Errorf("own=%v code %+v on pill %+v: %.2f:1, want >= %.1f", own, code, pill, r, theme.MinContrast)
			}
			if code == th.Fg {
				t.Errorf("own=%v code color equals plain Fg %+v", own, th.Fg)
			}
			if code == codeLink {
				t.Errorf("own=%v code color equals link color %+v", own, codeLink)
			}
		}
	}
	for _, name := range config.Themes {
		t.Run(name, func(t *testing.T) {
			ct, ok := config.Builtin(name)
			if !ok {
				t.Fatalf("missing builtin theme %q", name)
			}
			check(t, ct)
		})
	}
	for _, fixture := range []string{"tokyo-night", "flexoki-light", "hackerman"} {
		t.Run("omarchy-"+fixture, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("../../config/testdata/omarchy", fixture, "colors.toml"))
			if err != nil {
				t.Fatal(err)
			}
			cur := filepath.Join(t.TempDir(), "current")
			if err := os.MkdirAll(filepath.Join(cur, "theme"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cur, "theme", "colors.toml"), data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cur, "theme.name"), []byte(fixture+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv(config.OmarchyDirEnv, cur)
			ct, _, err := config.LoadOmarchy()
			if err != nil {
				t.Fatal(err)
			}
			check(t, ct)
		})
	}
}

// hasNearColor reports whether img has at least minPx pixels within tol per
// channel of want inside box.
func hasNearColor(img *image.RGBA, box image.Rectangle, want color.NRGBA, tol, minPx int) bool {
	box = box.Intersect(img.Bounds())
	diff := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
	n := 0
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if diff(c.R, want.R) <= tol && diff(c.G, want.G) <= tol && diff(c.B, want.B) <= tol {
				n++
				if n >= minPx {
					return true
				}
			}
		}
	}
	return false
}

// TestInlineCodeShot draws a reply with inline code, a code path link and a
// normal link (plus a prompt with inline code) in dark and light themes,
// checks that each span paints in its own readable color, and writes PNGs
// when PITWALL_INLINE_CODE_SHOTS is set.
func TestInlineCodeShot(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	turn := "t1"
	at := func(m int) string { return time.Date(2026, 11, 29, 14, m, 0, 0, time.UTC).Format(time.RFC3339Nano) }
	snap := &session.Snapshot{
		SessionID:    "s1",
		Provider:     model.ProviderClaude,
		SessionState: session.StateReady,
		Turns:        []session.TurnSummary{{ID: turn, State: session.TurnCompleted}},
		Content: []session.Item{
			{ID: "p1", Kind: session.KindUserPrompt, Text: "Open `xdg-open /home/u/page.html` please.", TurnID: &turn, CreatedAt: at(1), UpdatedAt: at(1)},
			{ID: "r1", Kind: session.KindAssistantText, Text: "Run `xdg-open /home/u/page.html` to view it.\n\nSee `page.html` or [the docs](https://example.com/docs) for details.", TurnID: &turn, CreatedAt: at(2), UpdatedAt: at(2)},
		},
	}

	lightCfg, _ := config.Builtin("aide-light")
	lightTheme, _ := theme.New(lightCfg, config.Font{})
	cases := []struct {
		name string
		th   *theme.Theme
	}{
		{"dark", theme.Dark()},
		{"light", lightTheme},
	}
	shotDir := os.Getenv("PITWALL_INLINE_CODE_SHOTS")
	if shotDir != "" {
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const w, h = 760, 280
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			win, err := headless.NewWindow(w, h)
			if err != nil {
				t.Skip(err)
			}
			defer win.Release()

			tr := &Transcript{Dir: dir, ChatLayout: LayoutColumn, ToolCalls: ToolsAll, Width: 720}
			var ops op.Ops
			now := time.Date(2026, 11, 29, 14, 3, 0, 0, time.UTC)
			for range 3 {
				ops.Reset()
				now = now.Add(16 * time.Millisecond)
				gtx := layout.Context{
					Ops:         &ops,
					Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(w, h)),
					Now:         now,
				}
				tr.Layout(gtx, tc.th, snap, false)
				if err := win.Frame(&ops); err != nil {
					t.Fatal(err)
				}
			}
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			if shotDir != "" {
				f, err := os.Create(filepath.Join(shotDir, "inline-code-"+tc.name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, img); err != nil {
					f.Close()
					t.Fatal(err)
				}
				f.Close()
			}

			d := cdraw{th: tc.th}
			codeCol := d.codeColor(tc.th.SurfaceSecondary)
			linkCol := d.linkColor(tc.th.Bg)
			codeLinkCol := d.linkColor(tc.th.SurfaceSecondary)
			full := img.Bounds()

			if !hasNearColor(img, full, codeCol, 18, 25) {
				t.Errorf("rendered image lacks tinted inline code pixels near %+v", codeCol)
			}
			if !hasNearColor(img, full, linkCol, 18, 25) {
				t.Errorf("rendered image lacks link pixels near %+v", linkCol)
			}
			if !hasNearColor(img, full, codeLinkCol, 18, 25) {
				t.Errorf("rendered image lacks code path link pixels near %+v", codeLinkCol)
			}
			// Verify prompt inline code, reply inline code, and reply links got distinct TextColors
			// and that inline mono scales to the UI font's x-height.
			promptCodeCol := d.codeColor(tc.th.Surface)
			slp := tr.sels["p1/0"]
			if slp == nil || len(slp.Colors) != 1 || slp.Colors[0].Color != promptCodeCol {
				t.Fatalf("p1/0 colors = %+v, want one %+v", slp.Colors, promptCodeCol)
			}
			sl0 := tr.sels["r1/0"]
			if sl0 == nil || len(sl0.Colors) != 1 || sl0.Colors[0].Color != codeCol {
				t.Fatalf("r1/0 colors = %+v, want one %+v", sl0.Colors, codeCol)
			}
			wantScale := mdview.MonoScale(tc.th)
			if len(sl0.Styles) != 1 || sl0.Styles[0].Scale != wantScale {
				t.Errorf("r1/0 styles = %+v, want mono scale %v", sl0.Styles, wantScale)
			}
			sl1 := tr.sels["r1/1"]
			if sl1 == nil || len(sl1.Colors) < 3 {
				t.Fatalf("r1/1 colors = %+v, want path link, normal link, and code", sl1.Colors)
			}
			if sl1.Colors[0].Color != codeLinkCol || sl1.Colors[1].Color != linkCol {
				t.Errorf("r1/1 link colors = %+v, want [%+v %+v]", sl1.Colors[:2], codeLinkCol, linkCol)
			}
			if sl1.Colors[2].Color != codeCol {
				t.Errorf("r1/1 code color = %+v, want %+v", sl1.Colors[2], codeCol)
			}
		})
	}
}
