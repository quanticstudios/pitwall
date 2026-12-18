package theme

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"image/color"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"gioui.org/font"
	"gioui.org/text"
	fontapi "github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/fontscan"
	"golang.org/x/image/math/fixed"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/vt"
)

func TestProjectColor(t *testing.T) {
	th := &Theme{Blue: Hex("#57c1ff"), Muted: Hex("#8e939c"), Yellow: Hex("#ffc533"), Green: Hex("#59d499")}
	for id, want := range map[string]color.NRGBA{
		"blue":    th.Blue,
		"amber":   th.Yellow,
		"sky":     Hex("#00a6f4"),
		"rose":    Hex("#ff2056"),
		"neutral": th.Muted,
		"":        th.Muted,
	} {
		if got := th.ProjectColor(id); got != want {
			t.Errorf("ProjectColor(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestHexAndMix(t *testing.T) {
	if got := Hex("#2997ff80"); got != (color.NRGBA{0x29, 0x97, 0xff, 0x80}) {
		t.Errorf("Hex = %v", got)
	}
	// rgba(255,255,255,.07) over #08090c, as a browser composites it.
	if got := Mix(Hex("#08090c"), Hex("#ffffff"), 0.07); got != Hex("#191a1d") {
		t.Errorf("Mix = %v", got)
	}
}

func TestDarkFillsFonts(t *testing.T) {
	th := Dark()
	if th.Shaper == nil || th.UIFont.Typeface == "" || th.MonoFont.Typeface == "" {
		t.Fatalf("fonts not loaded: %+v %+v", th.UIFont, th.MonoFont)
	}
	if th.ANSI[15] != Hex("#ffffff") || th.TermBg != th.Bg {
		t.Error("terminal colors not filled")
	}
	for i, c := range vt.DefaultPalette.ANSI {
		if th.ANSI[i] != rgb(c) {
			t.Errorf("ANSI[%d] = %v, want palette %06x", i, th.ANSI[i], c)
		}
	}
	if _, err := os.Stat(emojiFile); err == nil && !strings.HasSuffix(string(th.MonoFont.Typeface), ", "+emojiFamily) {
		t.Errorf("mono typeface %q lacks the emoji fallback", th.MonoFont.Typeface)
	}
}

func TestUIFontFallsBackForMissingGlyphs(t *testing.T) {
	th := Dark()
	// omp titles its tab "π > dir", Geist has no Greek, and row titles are
	// Medium or SemiBold.
	for _, w := range []font.Weight{font.Normal, font.Medium, font.SemiBold, font.Bold} {
		f := th.UIFont
		f.Weight = w
		th.Shaper.LayoutString(text.Parameters{Font: f, PxPerEm: fixed.I(16), MaxWidth: 1000}, "π")
		if g, ok := th.Shaper.NextGlyph(); !ok || g.ID&(1<<32-1) == 0 {
			t.Errorf("π shapes to .notdef at weight %v", w)
		}
	}
}

// A space after an emoji is the UI font's space, not the emoji font's,
// which is 1.25 em wide.
func TestSpaceAfterEmoji(t *testing.T) {
	if _, err := os.Stat(emojiFile); err != nil {
		t.Skip("no emoji font")
	}
	th := Dark()
	adv := func(s string) []fixed.Int26_6 {
		th.Shaper.LayoutString(text.Parameters{Font: th.UIFont, PxPerEm: fixed.I(14), MaxWidth: 1000}, s)
		var out []fixed.Int26_6
		for g, ok := th.Shaper.NextGlyph(); ok; g, ok = th.Shaper.NextGlyph() {
			out = append(out, g.Advance)
		}
		return out
	}
	plain, emoji := adv("a b"), adv("🚀 b")
	if len(plain) != 3 || len(emoji) != 3 || emoji[1] != plain[1] {
		t.Errorf("space after an emoji %v, after a letter %v", emoji, plain)
	}
}

// Upstream Geist v1.9.2 covers 117 of the 128 Latin Extended-A codepoints;
// these 11 archaic/rare codepoints are not designed in Geist upstream.
var geistOmittedLatinExtA = map[rune]bool{
	0x0114: true, 0x0115: true, // Ĕ ĕ
	0x012C: true, 0x012D: true, // Ĭ ĭ
	0x0138: true,               // ĸ
	0x013F: true, 0x0140: true, // Ŀ ŀ
	0x0149: true,               // ŉ
	0x014E: true, 0x014F: true, // Ŏ ŏ
	0x017F: true, // ſ
}

func TestGeistLatinExtendedACoverage(t *testing.T) {
	ld, err := ot.NewLoader(bytes.NewReader(geistTTF))
	if err != nil {
		t.Fatalf("ot.NewLoader(geistTTF): %v", err)
	}
	f, err := fontapi.NewFont(ld)
	if err != nil {
		t.Fatalf("fontapi.NewFont(geistTTF): %v", err)
	}
	var missing []rune
	for r := rune(0x0100); r <= 0x017F; r++ {
		if geistOmittedLatinExtA[r] {
			continue
		}
		if gid, ok := f.NominalGlyph(r); !ok || gid == 0 {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		t.Errorf("embedded Geist is missing %d Latin Extended-A runes (first: %q U+%04X): %q", len(missing), missing[0], missing[0], string(missing))
	}

	// Verify all four UI weights shape Latin Extended-A without .notdef and
	// that Bold actually widens glyphs relative to Regular.
	weights := []font.Weight{font.Normal, font.Medium, font.SemiBold, font.Bold}
	var faces []font.FontFace
	for _, w := range weights {
		wld, err := ot.NewLoader(bytes.NewReader(geistTTF))
		if err != nil {
			t.Fatal(err)
		}
		wf, err := fontapi.NewFont(wld)
		if err != nil {
			t.Fatal(err)
		}
		faces = append(faces, font.FontFace{
			Font: font.Font{Typeface: uiFamily, Weight: w},
			Face: varFace{f: wf, wght: float32(400 + w)},
		})
	}
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces), text.WithTabularFigures())
	const sample = "Preskočite, šanse, sadržaj, plaćenog, prođete ČŠŽĆĐ"
	advances := map[font.Weight]fixed.Int26_6{}
	for _, w := range weights {
		shaper.LayoutString(text.Parameters{
			Font:     font.Font{Typeface: uiFamily, Weight: w},
			PxPerEm:  fixed.I(24),
			MaxWidth: 10000,
		}, sample)
		var total fixed.Int26_6
		for g, ok := shaper.NextGlyph(); ok; g, ok = shaper.NextGlyph() {
			if g.ID&(1<<32-1) == 0 {
				t.Errorf("weight %v shaped a .notdef glyph in %q", w, sample)
			}
			total += g.Advance
		}
		advances[w] = total
	}
	if advances[font.Bold] <= advances[font.Normal] {
		t.Errorf("expected Bold advance (%v) > Normal advance (%v) for %q", advances[font.Bold], advances[font.Normal], sample)
	}
}

func TestEmbeddedUISymbolCoverage(t *testing.T) {
	// Build a shaper using ONLY embedded UI faces (no system fonts, no
	// JetBrains Mono, no emoji), matching the phone where no fallback exists.
	faces := append(embeddedGeistFaces(), embeddedSymbolFaces()...)
	ui := font.Font{Typeface: uiFamily + ", " + symbolFamily}
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces), text.WithTabularFigures())

	// Baseline UI symbols plus every non-ASCII rune found in non-test Go
	// source strings under internal/ui, internal/model and internal/remote.
	need := map[rune]string{}
	for _, r := range []rune{
		'\u00a0', '·', '×', '–', '—', '“', '”', '•', '…',
		'‹', '›', '«', '»', '←', '↑', '→', '↓', '−', '●',
		'✓', '□', '■', '▾', '❯',
	} {
		need[r] = "baseline"
	}

	// Non-UI files: terminal fixtures and terminal output parsers.
	skipFiles := map[string]bool{
		filepath.FromSlash("ui/app/fakecrew.go"):        true,
		filepath.FromSlash("ui/mobile/demo.go"):         true,
		filepath.FromSlash("ui/panel/cmdcard_parse.go"): true,
		filepath.FromSlash("ui/term/events.go"):         true,
	}
	internalDir := filepath.Join("..", "..")
	fset := token.NewFileSet()
	for _, sub := range []string{"ui", "model", "remote"} {
		root := filepath.Join(internalDir, sub)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(internalDir, path)
			if err != nil {
				return err
			}
			if skipFiles[rel] {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || (lit.Kind != token.STRING && lit.Kind != token.CHAR) {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil || !utf8.ValidString(s) {
					return true
				}
				for _, r := range s {
					if r > 0x7f {
						if _, exists := need[r]; !exists {
							need[r] = rel
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}

	for _, w := range []font.Weight{font.Normal, font.Medium, font.SemiBold, font.Bold} {
		f := ui
		f.Weight = w
		for r, src := range need {
			shaper.LayoutString(text.Parameters{Font: f, PxPerEm: fixed.I(16), MaxWidth: 1000}, string(r))
			g, ok := shaper.NextGlyph()
			if !ok || g.ID&(1<<32-1) == 0 {
				t.Errorf("rune %q (U+%04X, from %s) shapes to .notdef at weight %v with embedded UI fonts only", r, r, src, w)
			}
		}
	}
}

// Each UI weight draws at its own weight: Gio tells faces apart by their
// parsed font's pointer, so weights sharing one would all draw the first.
func TestDarkUIWeightsDiffer(t *testing.T) {
	th := Dark()
	width := func(w font.Weight) fixed.Int26_6 {
		f := th.UIFont
		f.Weight = w
		th.Shaper.LayoutString(text.Parameters{Font: f, PxPerEm: fixed.I(16), MaxWidth: 10000}, "Weight wide words")
		var x fixed.Int26_6
		for g, ok := th.Shaper.NextGlyph(); ok; g, ok = th.Shaper.NextGlyph() {
			x += g.Advance
		}
		return x
	}
	prev := width(font.Normal)
	for _, w := range []font.Weight{font.Medium, font.SemiBold, font.Bold} {
		got := width(w)
		if got <= prev {
			t.Errorf("weight %v is %v wide, not wider than the weight below's %v", w, got, prev)
		}
		prev = got
	}
}

// TestMonoFromSystemIndex: with JetBrains Mono missing at Arch's path,
// the default config asks the system font index for it before Go Mono.
func TestMonoFromSystemIndex(t *testing.T) {
	base, _ := config.Builtin("aide-dark")
	origScan, origFonts, origAt := scanSystemFonts, sysFonts, monoAtDir
	fontMu.Lock()
	origCache := fontCache
	fontMu.Unlock()
	t.Cleanup(func() {
		scanSystemFonts, sysOnce, sysFonts, monoAtDir = origScan, sync.Once{}, origFonts, origAt
		fontMu.Lock()
		fontCache = origCache
		fontMu.Unlock()
	})
	for _, at := range []bool{true, false} {
		monoAtDir = func() bool { return at }
		var scans int
		sysOnce, sysFonts = sync.Once{}, nil
		scanSystemFonts = func(*fontscan.FontMap) { scans++ }
		fontMu.Lock()
		fontCache = map[string]fontSet{}
		fontMu.Unlock()
		_, _ = New(base, config.Font{})
		if (scans > 0) == at || UsesSystemFonts(config.Font{}) == at {
			t.Errorf("mono at Arch's path %v: scanned %d times, UsesSystemFonts %v", at, scans, UsesSystemFonts(config.Font{}))
		}
	}
}

func TestUsesSystemFontsMatchesNew(t *testing.T) {
	base, ok := config.Builtin("aide-dark")
	if !ok {
		t.Fatal("missing builtin aide-dark theme")
	}
	origScan := scanSystemFonts
	origFonts := sysFonts
	fontMu.Lock()
	origCache := fontCache
	fontMu.Unlock()
	t.Cleanup(func() {
		scanSystemFonts = origScan
		sysOnce = sync.Once{}
		sysFonts = origFonts
		fontMu.Lock()
		fontCache = origCache
		fontMu.Unlock()
	})

	cases := []struct {
		name string
		font config.Font
		want bool
	}{
		{"zero", config.Font{}, false},
		{"explicit_defaults", config.Font{UIFamily: config.DefaultUIFamily, MonoFamily: config.DefaultMonoFamily}, false},
		{"case_folded_defaults", config.Font{UIFamily: "geist", MonoFamily: "jetbrainsmono nerd font"}, false},
		{"empty_fallback_slice", config.Font{UIFamily: config.DefaultUIFamily, MonoFamily: config.DefaultMonoFamily, MonoFallback: []string{}}, false},
		{"custom_ui_family", config.Font{UIFamily: "Inter"}, true},
		{"custom_mono_family", config.Font{MonoFamily: "Fira Code"}, true},
		{"mono_fallback", config.Font{MonoFallback: []string{"Noto Sans"}}, true},
		{"empty_fallback_entry", config.Font{MonoFallback: []string{""}}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A machine without JetBrains Mono at Arch's path looks it up
			// in the system font index.
			tc.want = tc.want || !monoAtDir()
			if got := UsesSystemFonts(tc.font); got != tc.want {
				t.Fatalf("UsesSystemFonts(%+v) = %v, want %v", tc.font, got, tc.want)
			}
			var scans int
			sysOnce = sync.Once{}
			sysFonts = nil
			scanSystemFonts = func(*fontscan.FontMap) { scans++ }
			fontMu.Lock()
			fontCache = map[string]fontSet{}
			fontMu.Unlock()

			_, _ = New(base, tc.font)
			if got := scans > 0; got != tc.want {
				t.Errorf("New(%+v) system font scans = %d (scanned=%v), want scanned=%v", tc.font, scans, got, tc.want)
			}
		})
	}
}
