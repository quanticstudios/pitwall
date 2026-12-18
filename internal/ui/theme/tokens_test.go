package theme

import (
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"

	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
)

// TestTokenContrast checks every built-in theme's text tokens on the
// surfaces they are drawn on, and the status chips at their size.
func TestTokenContrast(t *testing.T) {
	for _, name := range config.Themes {
		c, _ := config.Builtin(name)
		th, _ := New(c, config.Font{})
		surfaces := map[string]color.NRGBA{"bg": th.Bg, "sidebar": th.Sidebar, "surface": th.Surface, "surface_secondary": th.SurfaceSecondary}
		check := func(what string, fg, bg color.NRGBA) {
			t.Helper()
			if r := Contrast(fg, bg); r < MinContrast {
				t.Errorf("%s: %s is %.2f:1", name, what, r)
			}
		}
		for sn, bg := range surfaces {
			check("fg on "+sn, th.Fg, bg)
			check("muted on "+sn, th.Muted, bg)
			check("text_quiet on "+sn, th.TextQuiet, bg)
		}
		check("on_primary on primary", th.OnPrimary, th.Primary)
		check("on_danger on red", th.OnDanger, th.Red)
		for _, acc := range []color.NRGBA{th.Red, th.Yellow, th.Green, th.Blue, th.Purple} {
			for sn, base := range surfaces {
				bg, fg := th.Chip(acc, base)
				check("chip text on "+sn, fg, bg)
			}
		}
	}
}

func TestReadable(t *testing.T) {
	bg := Hex("#08090c")
	if got := Readable(Hex("#f2f3f5"), Hex("#8e939c"), bg); got != Hex("#8e939c") {
		t.Errorf("a readable color moved: %v", got)
	}
	dim := Hex("#3a3c40")
	got := Readable(Hex("#f2f3f5"), dim, bg)
	if Contrast(got, bg) < MinContrast || got == Hex("#f2f3f5") {
		t.Errorf("Readable(%v) = %v at %.2f:1", dim, got, Contrast(got, bg))
	}
	if r := Contrast(Hex("#000000"), Hex("#ffffff")); r < 20.9 || r > 21.1 {
		t.Errorf("black on white = %.2f", r)
	}
}

// TestImportedThemeContrast verifies that themes derived from imported Ghostty
// and iTerm2 schemes — including low-contrast edge cases — meet pitwall's
// WCAG AA contrast floors across every surface, button and status chip.
func TestImportedThemeContrast(t *testing.T) {
	fixtures := []struct {
		name string
		data []byte
	}{
		{
			"low-contrast-dark.ghostty",
			[]byte(`
background = #000000
foreground = #555555
palette = 1=#441111
palette = 2=#113311
palette = 3=#443300
palette = 4=#112244
palette = 5=#331144
palette = 8=#222222
`),
		},
		{
			"low-contrast-light.ghostty",
			[]byte(`
background = #ffffff
foreground = #999999
palette = 1=#ffbbbb
palette = 2=#bbffbb
palette = 3=#ffeeaa
palette = 4=#aaccff
palette = 5=#ddbbff
palette = 8=#dddddd
`),
		},
	}
	for _, fn := range []string{"ocean-dusk.ghostty", "Paper Warm.itermcolors"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "config", "testdata", "themes", fn))
		if err != nil {
			t.Fatal(err)
		}
		fixtures = append(fixtures, struct {
			name string
			data []byte
		}{fn, b})
	}
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			scheme, err := config.ParseTerminalTheme(tc.name, tc.data)
			if err != nil {
				t.Fatal(err)
			}
			c := config.MapTerminalScheme(scheme)
			th, _ := New(c, config.Font{})
			surfaces := map[string]color.NRGBA{
				"bg":                th.Bg,
				"sidebar":           th.Sidebar,
				"surface":           th.Surface,
				"surface_secondary": th.SurfaceSecondary,
			}
			check := func(what string, fg, bg color.NRGBA, floor float64) {
				t.Helper()
				if r := Contrast(fg, bg); r < floor {
					t.Errorf("%s is %.2f:1 (want >= %.1f:1)", what, r, floor)
				}
			}
			for sn, bg := range surfaces {
				check("fg on "+sn, th.Fg, bg, MinContrast)
				check("muted on "+sn, th.Muted, bg, MinContrast)
				check("text_quiet on "+sn, th.TextQuiet, bg, MinContrast)
			}
			check("on_primary on primary", th.OnPrimary, th.Primary, MinContrast)
			check("on_danger on red", th.OnDanger, th.Red, MinContrast)
			for _, acc := range []color.NRGBA{th.Red, th.Yellow, th.Green, th.Blue, th.Purple} {
				for sn, base := range surfaces {
					check("accent on "+sn, acc, base, 3.0)
					bg, fg := th.Chip(acc, base)
					check("chip text on "+sn, fg, bg, MinContrast)
				}
			}
		})
	}
}

func TestHoverElevated(t *testing.T) {
	for _, name := range config.Themes {
		c, _ := config.Builtin(name)
		th, _ := New(c, config.Font{})
		want := Mix(th.SurfaceElevated, th.Fg, 0.08)
		if th.HoverElevated != want {
			t.Errorf("%s: HoverElevated = %v, want %v", name, th.HoverElevated, want)
		}
		if th.HoverElevated == th.SurfaceElevated {
			t.Errorf("%s: HoverElevated equals SurfaceElevated (%v)", name, th.SurfaceElevated)
		}
	}
}

func TestPaneVeil(t *testing.T) {
	for _, name := range config.Themes {
		c, _ := config.Builtin(name)
		th, _ := New(c, config.Font{})
		if th.PaneVeil.A == 0 || th.PaneVeil.A >= ScrimAlpha {
			t.Errorf("%s: PaneVeil alpha = %d, want 1..%d", name, th.PaneVeil.A, ScrimAlpha-1)
		}
		base := th.Bg
		if luminance(th.Bg) >= 0.5 {
			base = th.SurfaceSecondary
		}
		if th.PaneVeil.R != base.R || th.PaneVeil.G != base.G || th.PaneVeil.B != base.B {
			t.Errorf("%s: PaneVeil RGB = (%d,%d,%d), want theme base (%d,%d,%d)", name, th.PaneVeil.R, th.PaneVeil.G, th.PaneVeil.B, base.R, base.G, base.B)
		}
	}
}

// TestChipRows: an inline chip and its icon centre on the capitals'
// middle and hold them with room, at the sizes chats use.
func TestChipRows(t *testing.T) {
	for _, em := range []int{13, 14, 16, 20, 28} {
		base := 100
		capTop := base - em*70/100
		mid := (capTop + base) / 2
		top, bottom, iconY := ChipRows(base, em, 2)
		if c := (top + bottom) / 2; c < mid-1 || c > mid+1 {
			t.Errorf("em %d: box centre %d, capitals' middle %d", em, c, mid)
		}
		if c := iconY + em/2; c < mid-1 || c > mid+1 {
			t.Errorf("em %d: icon centre %d, capitals' middle %d", em, c, mid)
		}
		if top > capTop-2 || bottom < base+2 {
			t.Errorf("em %d: box %d..%d does not hold the capitals %d..%d with room", em, top, bottom, capTop, base)
		}
	}
}

func TestStateTokenContrast(t *testing.T) {
	for _, name := range config.Themes {
		c, _ := config.Builtin(name)
		th, _ := New(c, config.Font{})
		for _, s := range []struct {
			name string
			col  color.NRGBA
		}{
			{"working", th.StateWorking},
			{"pr-open", th.StatePROpen},
			{"needs-you", th.StateNeedsYou},
			{"failed", th.StateFailed},
			{"done", th.StateDone},
			{"merged", th.StateMerged},
			{"idle", th.StateIdle},
			{"stalled", th.StateStalled},
		} {
			if r := Contrast(s.col, th.Bg); r < 3.0 {
				t.Errorf("%s: state %s (%v) on bg (%v) is %.2f:1, want >= 3.0:1", name, s.name, s.col, th.Bg, r)
			}
		}
		rgbDist := func(a, b color.NRGBA) float64 {
			dr := float64(a.R) - float64(b.R)
			dg := float64(a.G) - float64(b.G)
			db := float64(a.B) - float64(b.B)
			return math.Sqrt(dr*dr + dg*dg + db*db)
		}
		if d := rgbDist(th.StateDone, th.StateMerged); d < 50 {
			t.Errorf("%s: StateDone (%v) too close to StateMerged (%v): RGB dist %.1f, want >= 50", name, th.StateDone, th.StateMerged, d)
		}
		if d := rgbDist(th.StateDone, th.StatePROpen); d < 40 {
			t.Errorf("%s: StateDone (%v) too close to StatePROpen (%v): RGB dist %.1f, want >= 40", name, th.StateDone, th.StatePROpen, d)
		}
		if d := rgbDist(th.StateDone, th.StateIdle); d < 25 {
			t.Errorf("%s: StateDone (%v) too close to StateIdle (%v): RGB dist %.1f, want >= 25", name, th.StateDone, th.StateIdle, d)
		}
		if (name == "aide-dark" || name == "aide-light" || name == "catppuccin-latte") && (th.StateDone.G <= th.StateDone.R || th.StateDone.G <= th.StateDone.B) {
			t.Errorf("%s: StateDone (%v) should stay green", name, th.StateDone)
		}
	}
}

// BenchmarkReadable is a chip's text on its own tint: the worst case walks
// most of the 21 steps toward Fg.
func BenchmarkReadable(b *testing.B) {
	th := Dark()
	bg := Mix(th.Bg, th.Primary, 0.14)
	for b.Loop() {
		_ = th.Readable(th.Primary, bg)
		_ = Readable(th.Fg, th.Muted, bg, th.Bg, th.SurfaceSecondary)
	}
}

// TestPressedPastHover: on every built-in theme a held control reads a step
// past a hovered one on an elevated surface, and a light theme's floating
// surface is lighter than its background while hover darkens it.
func TestPressedPastHover(t *testing.T) {
	for _, name := range config.Themes {
		c, _ := config.Builtin(name)
		th, err := New(c, config.Font{})
		if err != nil {
			t.Fatal(name, err)
		}
		if Contrast(th.Pressed, th.SurfaceElevated) <= Contrast(th.HoverElevated, th.SurfaceElevated) {
			t.Errorf("%s: pressed %v is no further from the elevated surface than hover %v", name, th.Pressed, th.HoverElevated)
		}
		if !th.IsLight() {
			continue
		}
		if luminance(th.Hover) >= luminance(th.Bg) {
			t.Errorf("%s: hover %v does not darken the background %v", name, th.Hover, th.Bg)
		}
		if name == "aide-light" && luminance(th.SurfaceElevated) <= luminance(th.Bg) {
			t.Errorf("aide-light: the elevated surface %v is darker than the background %v", th.SurfaceElevated, th.Bg)
		}
	}
	if Dark().IsLight() {
		t.Error("aide-dark is light")
	}
}

// TestDpScales: Dp is plain dp at the default UI size and grows with it.
func TestDpScales(t *testing.T) {
	m := unit.Metric{PxPerDp: 2, PxPerSp: 2}
	th := Dark()
	th.TextSize = 13
	if got := th.Dp(m, 24); got != 48 {
		t.Errorf("24dp at 13sp: %dpx, want 48", got)
	}
	th.TextSize = 16
	if got := th.Dp(m, 26); got != 64 {
		t.Errorf("26dp at 16sp: %dpx, want 64", got)
	}
}
