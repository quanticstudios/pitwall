package text

import (
	"testing"

	giofont "gioui.org/font"
	"gioui.org/font/gofont"
	"golang.org/x/image/math/fixed"
)

// pitwall: Parameters.Styles set each range's size and slant, across
// paragraphs, and leave the rest of the text alone.
func TestStyles(t *testing.T) {
	sh := NewShaper(NoSystemFonts(), WithCollection(gofont.Collection()))
	base := giofont.Font{Typeface: "Go"}
	italic := base
	italic.Style = giofont.Italic
	params := Parameters{Font: base, PxPerEm: fixed.I(20), MaxWidth: 1000, Styles: []Style{
		{Start: 2, End: 4, Font: base, Scale: 0.5},
		{Start: 6, End: 8, Font: italic},
	}}
	sh.LayoutString(params, "aabb\nccdd")
	var ppem []fixed.Int26_6
	var faces []int
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		if g.Flags&FlagParagraphBreak != 0 {
			continue
		}
		p, f, _ := splitGlyphID(g.ID)
		ppem, faces = append(ppem, p), append(faces, f)
	}
	if len(ppem) != 8 {
		t.Fatalf("got %d glyphs, want 8", len(ppem))
	}
	for i, want := range []fixed.Int26_6{20, 20, 10, 10, 20, 20, 20, 20} {
		if ppem[i] != fixed.I(int(want)) {
			t.Errorf("glyph %d: ppem %v, want %d", i, ppem[i], want)
		}
	}
	// Go has an italic face: dd uses it, not a slanted copy.
	if faces[6] == faces[4] || sh.shaper.slanted[faces[6]] {
		t.Errorf("dd: face %d (slanted %v), cc face %d", faces[6], sh.shaper.slanted[faces[6]], faces[4])
	}

	// A family with no italic face draws a slanted copy of the upright one.
	sh = NewShaper(NoSystemFonts(), WithCollection(gofont.Regular()))
	sh.LayoutString(Parameters{Font: base, PxPerEm: fixed.I(20), MaxWidth: 1000, Styles: []Style{{Start: 1, End: 2, Font: italic}}}, "ab")
	var got []int
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		_, f, _ := splitGlyphID(g.ID)
		got = append(got, f)
	}
	if len(got) < 2 || got[0] == got[1] {
		t.Fatalf("faces %v: b should differ from a", got)
	}
	if !sh.shaper.slanted[got[1]] {
		t.Errorf("b's face %d is not slanted", got[1])
	}
}

// pitwall: the layout cache tells paragraphs apart by their styles: the
// same text with another scale, or none, is shaped again.
func TestStylesCacheKey(t *testing.T) {
	sh := NewShaper(NoSystemFonts(), WithCollection(gofont.Collection()))
	base := giofont.Font{Typeface: "Go"}
	ppemOf := func(styles ...Style) fixed.Int26_6 {
		sh.LayoutString(Parameters{Font: base, PxPerEm: fixed.I(20), MaxWidth: 1000, Styles: styles}, "x\naabb")
		var last fixed.Int26_6
		for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
			last, _, _ = splitGlyphID(g.ID)
		}
		return last
	}
	half := Style{Start: 4, End: 6, Font: base, Scale: 0.5}
	quarter := half
	quarter.Scale = 0.25
	for i, tc := range []struct {
		styles []Style
		want   int
	}{{[]Style{half}, 10}, {[]Style{quarter}, 5}, {nil, 20}, {[]Style{half}, 10}} {
		if got := ppemOf(tc.styles...); got != fixed.I(tc.want) {
			t.Errorf("layout %d: ppem %v, want %d", i, got, tc.want)
		}
	}
}

// pitwall: a styled text laid out again, every paragraph from the cache,
// as a frame redraws it.
func BenchmarkStyledLayout(b *testing.B) {
	sh := NewShaper(NoSystemFonts(), WithCollection(gofont.Collection()))
	base := giofont.Font{Typeface: "Go"}
	bold := base
	bold.Weight = giofont.Bold
	text := "the **quick** brown fox\njumps over\nthe `lazy` dog\nagain and again"
	var styles []Style
	for i := 0; i < len(text); i += 6 {
		styles = append(styles, Style{Start: i, End: i + 3, Font: bold, Scale: 1.2})
	}
	params := Parameters{Font: base, PxPerEm: fixed.I(16), MaxWidth: 400, Styles: styles}
	sh.LayoutString(params, text)
	b.ReportAllocs()
	for b.Loop() {
		sh.LayoutString(params, text)
	}
}
