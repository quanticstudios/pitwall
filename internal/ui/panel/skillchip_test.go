package panel

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestSlashParts checks how a leading /command or /skill splits from its
// arguments: bare commands stay command chips, commands with single- or
// multi-line arguments wrap as prompts, and paths or mid-text slashes do
// not match.
func TestSlashParts(t *testing.T) {
	for _, tc := range []struct {
		in        string
		cmd, args string
		ok, bare  bool
	}{
		{"/usage", "/usage", "", true, true},
		{"  /fleet  ", "/fleet", "", true, true},
		{"/demo:skill", "/demo:skill", "", true, true},
		{"/fleet lets work on all of these", "/fleet", "lets work on all of these", true, false},
		{"/model claude-opus-5-5", "/model", "claude-opus-5-5", true, false},
		{"/fleet line one\nline two", "/fleet", "line one\nline two", true, false},
		{"/fleet\nline one\nline two", "/fleet", "line one\nline two", true, false},
		{"/tmp/x is a path", "", "", false, false},
		{"/tmp/x is a path\nwith lines", "", "", false, false},
		{"fix /model", "", "", false, false},
		{"/123 arg", "", "", false, false},
		{"/", "", "", false, false},
		{"", "", "", false, false},
	} {
		cmd, args, ok := slashParts(tc.in)
		if cmd != tc.cmd || args != tc.args || ok != tc.ok {
			t.Errorf("slashParts(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.in, cmd, args, ok, tc.cmd, tc.args, tc.ok)
		}
		if got := slashCommand(tc.in); got != tc.bare {
			t.Errorf("slashCommand(%q) = %v, want %v", tc.in, got, tc.bare)
		}
	}
}

// TestSkillChipText checks that a leading /skill widens into a skill chip
// alongside [Image #N] tokens and multi-line text, copies back verbatim,
// and ignores non-skill markdown spans.
func TestSkillChipText(t *testing.T) {
	src := "/fleet fix [Image #1] and [Image #2] here\nand keep the second line"
	ct := chipText(src, 3, 1)
	if len(ct.chips) != 3 {
		t.Fatalf("chips = %+v, want 3", ct.chips)
	}
	if !ct.chips[0].skill || ct.chips[0].name != "/fleet" {
		t.Errorf("chip 0 = %+v, want skill /fleet", ct.chips[0])
	}
	if ct.chips[1].skill || ct.chips[1].name != "Image #1" {
		t.Errorf("chip 1 = %+v, want Image #1", ct.chips[1])
	}
	if ct.chips[2].skill || ct.chips[2].name != "Image #2" {
		t.Errorf("chip 2 = %+v, want Image #2", ct.chips[2])
	}
	if !strings.Contains(ct.text, "\nand keep the second line") {
		t.Errorf("multi-line text lost: %q", ct.text)
	}
	n := len([]rune(ct.text))
	if got := ct.typed(0, n); got != src {
		t.Errorf("typed all = %q, want %q", got, src)
	}
	if got := ct.typed(1, 3); got != "/fleet" {
		t.Errorf("typed inside skill chip = %q, want /fleet", got)
	}

	// Markdown edge cases: bolded /fleet or /fleet glued to emphasis stays text.
	if p := spansChipsAt([]mdview.Span{{Text: "/fleet", Bold: true}, {Text: " go"}}, nil, [2]int{2, 1}, true); len(p.ct.chips) != 0 {
		t.Errorf("bolded /fleet chipped: %+v", p.ct.chips)
	}
	if p := spansChipsAt([]mdview.Span{{Text: "/fleet"}, {Text: "bold", Italic: true}}, nil, [2]int{2, 1}, true); len(p.ct.chips) != 0 {
		t.Errorf("glued /fleet*bold* chipped: %+v", p.ct.chips)
	}
	if p := spansChipsAt([]mdview.Span{{Text: "/fleet "}, {Text: "bold", Bold: true}}, nil, [2]int{2, 1}, true); len(p.ct.chips) != 1 || !p.ct.chips[0].skill {
		t.Errorf("/fleet **bold** chips = %+v, want 1 skill chip", p.ct.chips)
	}
}

// TestSkillTokenizer checks that every skill/slash command in a sent
// message becomes a skill chip wherever it sits (leading, mid-sentence,
// adjacent, across newlines, with trailing punctuation), while slashes
// inside words, paths, URLs, and styled markdown spans stay plain text,
// and copying any result gives back the verbatim input.
func TestSkillTokenizer(t *testing.T) {
	skillNames := func(ct ctext) []string {
		var out []string
		for _, c := range ct.chips {
			if c.skill {
				out = append(out, c.name)
			}
		}
		return out
	}

	for _, tc := range []struct {
		name string
		in   string
		want []string
	}{
		{"leading", "/fleet go", []string{"/fleet"}},
		{"mid-sentence", "ok, /ux-ui:ux-ui lets go", []string{"/ux-ui:ux-ui"}},
		{"bug report prompt", "/ux-ui:ux-ui ok, /ux-ui:ux-ui /generate-html lets create view", []string{"/ux-ui:ux-ui", "/ux-ui:ux-ui", "/generate-html"}},
		{"adjacent three", "/ux-ui:ux-ui /generate-html /tdd", []string{"/ux-ui:ux-ui", "/generate-html", "/tdd"}},
		{"mid adjacent", "run /ux-ui:ux-ui /generate-html now", []string{"/ux-ui:ux-ui", "/generate-html"}},
		{"trailing punctuation", "try /ux-ui:ux-ui, then /generate-html. also /tdd! and /caveman?", []string{"/ux-ui:ux-ui", "/generate-html", "/tdd", "/caveman"}},
		{"trailing colon and parens", "see (use /ux-ui:ux-ui) and /generate-html: go;", []string{"/ux-ui:ux-ui", "/generate-html"}},
		{"multiline", "/fleet\n/ship\nand /tdd", []string{"/fleet", "/ship", "/tdd"}},
		{"slash in word", "choose a/b or yes/no", nil},
		{"relative path", "read docs/usage.md and internal/ui/panel/chatdraw.go", nil},
		{"url https", "open https://x/y and http://localhost:8080/api/v1", nil},
		{"absolute path", "check /tmp/x and /etc/hosts and /usr/local/bin/go", nil},
		{"digits and bare slash", "/ /123 // comment", nil},
		{"mixed paths urls and skills", "check a/b, docs/usage.md, /tmp/x, https://x/y then /ux-ui:ux-ui /generate-html", []string{"/ux-ui:ux-ui", "/generate-html"}},
		{"mixed with image tokens", "use /ux-ui:ux-ui on [Image #1] and /generate-html with [Image #2]", []string{"/ux-ui:ux-ui", "/generate-html"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct := chipText(tc.in, 3, 1)
			got := skillNames(ct)
			if !slices.Equal(got, tc.want) {
				t.Errorf("chipText(%q) skills = %q, want %q", tc.in, got, tc.want)
			}
			if back := ct.typed(0, len([]rune(ct.text))); back != tc.in {
				t.Errorf("chipText(%q) copied back %q", tc.in, back)
			}
		})
	}

	// Markdown span boundaries: plain span after bold gets chipped only with
	// intervening whitespace; styled spans stay plain text.
	if p := spansChipsAt([]mdview.Span{{Text: "bold", Bold: true}, {Text: "/fleet"}}, nil, [2]int{2, 1}, true); len(p.ct.chips) != 0 {
		t.Errorf("glued **bold**/fleet chipped: %+v", p.ct.chips)
	}
	if p := spansChipsAt([]mdview.Span{{Text: "bold", Bold: true}, {Text: " /fleet and /ship"}}, nil, [2]int{2, 1}, true); !slices.Equal(skillNames(p.ct), []string{"/fleet", "/ship"}) {
		t.Errorf("**bold** /fleet and /ship skills = %q, want [/fleet /ship]", skillNames(p.ct))
	}
	if p := spansChipsAt([]mdview.Span{{Text: "run "}, {Text: "/fleet", Mono: true}, {Text: " and /ship"}}, nil, [2]int{2, 1}, true); !slices.Equal(skillNames(p.ct), []string{"/ship"}) {
		t.Errorf("inline code `/fleet` and /ship skills = %q, want [/ship]", skillNames(p.ct))
	}

	// Multi-paragraph markdown user prompt chips skills in later paragraphs and list items too.
	tr := Transcript{docs: map[string]*reply{}}
	mdPrompt := "First paragraph with /ux-ui:ux-ui.\n\n- bullet with /generate-html\n- keep docs/usage.md and `/tdd` plain"
	r := tr.promptDoc("mp1", mdPrompt, [2]int{2, 1})
	if r.flat {
		t.Fatal("expected markdown prompt")
	}
	var allSkills []string
	for i := range r.blocks {
		if p, ok := r.paras[i]; ok {
			allSkills = append(allSkills, skillNames(p.ct)...)
		}
	}
	if want := []string{"/ux-ui:ux-ui", "/generate-html"}; !slices.Equal(allSkills, want) {
		t.Errorf("markdown prompt skills = %q, want %q", allSkills, want)
	}
}

// TestSkillChipLineBreakWrap sweeps narrow-to-wide widths so hyphenated and
// namespaced skills (/ux-ui:ux-ui, /generate-html) land mid-line and right
// at a line break. Each chip's slot must stay on a single line (1 region)
// so it never splits across a wrap boundary or disappears, and copying
// gives back the exact original text.
func TestSkillChipLineBreakWrap(t *testing.T) {
	th := theme.Dark()
	src := "/ux-ui:ux-ui ok, /ux-ui:ux-ui /generate-html lets create a clean view"
	snap := &session.Snapshot{
		SessionID:    "wrap-1",
		Provider:     model.ProviderClaude,
		SessionState: session.StateReady,
		Content: []session.Item{
			{ID: "p1", Kind: session.KindUserPrompt, Text: src},
		},
	}

	for _, lay := range []string{LayoutColumn, LayoutLedger} {
		for w := 240; w <= 520; w += 12 {
			tr := Transcript{ChatLayout: lay, Width: unit.Dp(w)}
			var r input.Router
			var ops op.Ops
			gtx := layout.Context{
				Ops:         &ops,
				Source:      r.Source(),
				Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(image.Pt(w+120, 600)),
				Now:         time.Now(),
			}
			tr.Layout(gtx, th, snap, false)
			r.Frame(&ops)

			sl := tr.sels["p1"]
			if sl == nil {
				t.Fatalf("%s w=%d: missing selectable p1", lay, w)
			}
			ct, ok := tr.span.typed["p1"]
			if !ok {
				t.Fatalf("%s w=%d: missing ctext for p1", lay, w)
			}
			if len(ct.chips) != 3 {
				t.Fatalf("%s w=%d: chips = %d, want 3", lay, w, len(ct.chips))
			}
			for ci, c := range ct.chips {
				rg := sl.Regions(c.slot[0], c.slot[1], nil)
				if len(rg) != 1 {
					t.Errorf("%s w=%d chip %d (%s): split into %d regions (slot %v), want 1 (unbroken chip)", lay, w, ci, c.name, len(rg), c.slot)
					continue
				}
				lrg := sl.Regions(c.label[0], c.label[1], nil)
				if len(lrg) != 1 {
					t.Errorf("%s w=%d chip %d (%s): label split into %d regions", lay, w, ci, c.name, len(lrg))
					continue
				}
				// Verify Word Joiners add no visible width (no tofu boxes).
				var mops op.Ops
				mg := layout.Context{Ops: &mops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(1<<20, 100)}}
				wantW := widget.Label{MaxLines: 1}.Layout(mg, th.Shaper, th.UIFont, th.Sp(theme.Large), c.name, op.CallOp{}).Size.X
				if diff := lrg[0].Bounds.Dx() - wantW; diff < -2 || diff > 2 {
					t.Errorf("%s w=%d chip %d (%s): label region width %d, want %d±2", lay, w, ci, c.name, lrg[0].Bounds.Dx(), wantW)
				}
			}
			if back := ct.typed(0, len([]rune(ct.text))); back != src {
				t.Errorf("%s w=%d: copied = %q, want %q", lay, w, back, src)
			}
		}
	}
}

// skillChipSnap holds the /skill shapes that used to clip: a long
// single-line skill prompt, a plain multi-line skill prompt, a markdown
// multi-line skill prompt, a PhaseCommand with long arguments, and a bare
// /usage command.
func skillChipSnap() *session.Snapshot {
	at := func(min int) string { return time.Date(2026, 11, 29, 14, min, 0, 0, time.UTC).Format(time.RFC3339Nano) }
	t1, t2, t3 := "t1", "t2", "t3"
	return &session.Snapshot{
		SessionID:    "skill-1",
		Provider:     model.ProviderClaude,
		SessionState: session.StateReady,
		Content: []session.Item{
			{ID: "p1", Kind: session.KindUserPrompt, Text: "/fleet lets work on all of these. spin up adang with neon agent to tackle this right now and make sure every ticket lands cleanly", TurnID: &t1, CreatedAt: at(1), UpdatedAt: at(1)},
			{ID: "a1", Kind: session.KindAssistantText, Text: "On it.", TurnID: &t1, CreatedAt: at(2), UpdatedAt: at(2)},
			{ID: "p2", Kind: session.KindUserPrompt, Text: "/fleet tackle these:\n- ENG-3441 wrap skill chips\n- ENG-3442 verify mobile too", TurnID: &t2, CreatedAt: at(3), UpdatedAt: at(3)},
			{ID: "a2", Kind: session.KindAssistantText, Text: "Will do.", TurnID: &t2, CreatedAt: at(4), UpdatedAt: at(4)},
			{ID: "p3", Kind: session.KindUserPrompt, Text: "/fleet first line of args\nsecond line of args\nthird line of args", TurnID: &t3, CreatedAt: at(5), UpdatedAt: at(5)},
			{ID: "c1", Kind: session.KindSystem, Phase: session.PhaseCommand, Text: "/fleet run the full test suite across every package in the repo and report every single failure back here without truncating anything", CreatedAt: at(6), UpdatedAt: at(6)},
			{ID: "c2", Kind: session.KindSystem, Phase: session.PhaseCommand, Text: "/usage", CreatedAt: at(7), UpdatedAt: at(7)},
		},
	}
}

// TestSkillChipWrap renders long and multi-line /skill messages offscreen
// in Column and Ledger: the skill name draws as a purple chip, the full
// message wraps across multiple lines instead of clipping to one line,
// and copying gives back the original text.
func TestSkillChipWrap(t *testing.T) {
	th := theme.Dark()
	snap := skillChipSnap()
	chipBg, _ := th.Chip(th.Purple, th.SurfaceSecondary)

	for _, lay := range []string{LayoutColumn, LayoutLedger} {
		// Screenshot check: purple skill chips paint for p1, p2, p3, c1.
		img, _ := ledgerFrame(t, th, snap, lay, 680, 740)
		purpleBands := 0
		inBand := false
		for y := 0; y < img.Bounds().Dy(); y++ {
			hit := false
			for x := 0; x < img.Bounds().Dx(); x++ {
				if near(img.RGBAAt(x, y), chipBg) {
					hit = true
					break
				}
			}
			if hit && !inBand {
				purpleBands++
				inBand = true
			} else if !hit {
				inBand = false
			}
		}
		if purpleBands < 4 {
			t.Errorf("%s: saw %d purple skill chip bands, want at least 4 (p1, p2, p3, c1)", lay, purpleBands)
		}

		// Layout and copy check: p1, p3 and c1 span multiple lines, p2
		// keeps all its blocks, and Ctrl+C copies p1 verbatim.
		tr := Transcript{ChatLayout: lay, Width: 520}
		var r input.Router
		var ops op.Ops
		frame := func() {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(640, 1400)), Now: time.Now()}
			tr.CopyKey(gtx)
			tr.Layout(gtx, th, snap, false)
			r.Frame(&ops)
		}
		frame()

		for _, id := range []string{"p1", "p3", "c1"} {
			sl := tr.sels[id]
			if sl == nil {
				t.Fatalf("%s: %s did not render as selectable wrapping text", lay, id)
			}
			sz := tr.span.size[sl]
			// A single line at 14sp*1.45 is ~20px; wrapping or multi-line must be >= 36px.
			if sz.Y < 36 {
				t.Errorf("%s: %s height = %d px, want >= 36 (wrapped across multiple lines)", lay, id, sz.Y)
			}
		}
		if tr.sels["p2/0"] == nil || tr.sels["p2/1"] == nil || tr.sels["p2/2"] == nil {
			t.Errorf("%s: multi-line markdown skill prompt missing blocks: p2/0=%v p2/1=%v p2/2=%v", lay, tr.sels["p2/0"] != nil, tr.sels["p2/1"] != nil, tr.sels["p2/2"] != nil)
		}

		p1 := tr.sels["p1"]
		tr.span.a, tr.span.b = selPos{"p1", 0}, selPos{"p1", len([]rune(p1.Text()))}
		frame()
		r.Queue(key.Event{Name: "C", Modifiers: key.ModShortcut, State: key.Press})
		frame()
		frame()
		if _, got, ok := r.WriteClipboard(); !ok || string(got) != snap.Content[0].Text {
			t.Errorf("%s: copied p1 = %q (%v), want %q", lay, got, ok, snap.Content[0].Text)
		}
	}
}

// TestSkillChipShots writes PNGs of long and multi-line /skill messages
// in Column and Ledger (dark and light) to $PITWALL_RENDER_DIR; skips
// when unset.
func TestSkillChipShots(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	lc, _ := config.Builtin("aide-light")
	lt, err := theme.New(lc, config.Font{UISize: 13})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, layout string
		th           *theme.Theme
	}{
		{"skill-chip-column-dark.png", LayoutColumn, theme.Dark()},
		{"skill-chip-ledger-dark.png", LayoutLedger, theme.Dark()},
		{"skill-chip-column-light.png", LayoutColumn, lt},
	} {
		img, _ := ledgerFrame(t, c.th, skillChipSnap(), c.layout, 680, 740)
		f, err := os.Create(filepath.Join(dir, c.name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}

// multiSkillChipSnap holds sent messages exercising leading, mid-sentence,
// adjacent, and wrapping skill chips alongside paths and URLs that must stay
// plain text.
func multiSkillChipSnap() *session.Snapshot {
	at := func(min int) string { return time.Date(2026, 12, 8, 21, min, 0, 0, time.UTC).Format(time.RFC3339Nano) }
	t1, t2, t3 := "m1", "m2", "m3"
	return &session.Snapshot{
		SessionID:    "multi-skill-1",
		Provider:     model.ProviderClaude,
		SessionState: session.StateReady,
		Content: []session.Item{
			{ID: "p1", Kind: session.KindUserPrompt, Text: "/ux-ui:ux-ui ok, /ux-ui:ux-ui /generate-html lets create a clean view and polish every spacing detail", TurnID: &t1, CreatedAt: at(1), UpdatedAt: at(1)},
			{ID: "a1", Kind: session.KindAssistantText, Text: "On it.", TurnID: &t1, CreatedAt: at(2), UpdatedAt: at(2)},
			{ID: "p2", Kind: session.KindUserPrompt, Text: "Please check a/b, docs/usage.md, /tmp/x and https://x/y then run /ux-ui:ux-ui and /generate-html.", TurnID: &t2, CreatedAt: at(3), UpdatedAt: at(3)},
			{ID: "a2", Kind: session.KindAssistantText, Text: "Checked.", TurnID: &t2, CreatedAt: at(4), UpdatedAt: at(4)},
			{ID: "p3", Kind: session.KindUserPrompt, Text: "/pitwall /tdd /caveman wrap these chips cleanly:\n- first use /ux-ui:ux-ui on the card\n- keep docs/usage.md and `/tdd` plain", TurnID: &t3, CreatedAt: at(5), UpdatedAt: at(5)},
		},
	}
}

// countChipRects counts distinct horizontal purple chip segments in img
// (connected runs of chipBg pixels at least 20px wide, grouped by row band).
func countChipRects(img *image.RGBA, chipBg color.NRGBA) int {
	b := img.Bounds()
	type band struct{ y0, y1 int }
	var bands []band
	in := false
	for y := b.Min.Y; y < b.Max.Y; y++ {
		hit := false
		for x := b.Min.X; x < b.Max.X; x++ {
			if near(img.RGBAAt(x, y), chipBg) {
				hit = true
				break
			}
		}
		if hit && !in {
			bands = append(bands, band{y0: y, y1: y})
			in = true
		} else if hit {
			bands[len(bands)-1].y1 = y
		} else {
			in = false
		}
	}
	total := 0
	for _, bd := range bands {
		// Check whether column x contains chipBg anywhere in the band's vertical
		// span (avoiding glyph/icon pixels cutting the horizontal run at ymid).
		run := 0
		for x := b.Min.X; x < b.Max.X; x++ {
			colHit := false
			for y := bd.y0; y <= bd.y1; y++ {
				if near(img.RGBAAt(x, y), chipBg) {
					colHit = true
					break
				}
			}
			if colHit {
				run++
			} else {
				if run >= 20 {
					total++
				}
				run = 0
			}
		}
		if run >= 20 {
			total++
		}
	}
	return total
}

// TestMultiSkillChipRender renders multi-skill prompts in dark and light
// themes (Column and Ledger) and checks that all 9 skill chips paint as
// distinct purple chips (not just the first per message) and writes PNGs
// when PITWALL_RENDER_DIR is set.
func TestMultiSkillChipRender(t *testing.T) {
	lc, _ := config.Builtin("aide-light")
	lt, err := theme.New(lc, config.Font{UISize: 13})
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("PITWALL_RENDER_DIR")
	snap := multiSkillChipSnap()

	for _, c := range []struct {
		name, layout string
		th           *theme.Theme
	}{
		{"multi-skill-column-dark.png", LayoutColumn, theme.Dark()},
		{"multi-skill-column-light.png", LayoutColumn, lt},
		{"multi-skill-ledger-dark.png", LayoutLedger, theme.Dark()},
		{"multi-skill-ledger-light.png", LayoutLedger, lt},
	} {
		img, _ := ledgerFrame(t, c.th, snap, c.layout, 620, 620)
		chipBg, _ := c.th.Chip(c.th.Purple, c.th.SurfaceSecondary)
		// p1 has 3 chips, p2 has 2 chips, p3 has 4 chips = 9 total.
		if got := countChipRects(img, chipBg); got != 9 {
			t.Errorf("%s: saw %d distinct purple skill chips, want 9", c.name, got)
		}
		if dir != "" {
			f, err := os.Create(filepath.Join(dir, c.name))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
	}
}

// TestSkillChipKeepsPathLinks checks that a /skill chip in a span leaves the
// span's path links in place, on the right runes after the chip's padding.
func TestSkillChipKeepsPathLinks(t *testing.T) {
	href := func(link string, code bool) string { return "file:" + link }
	for _, tc := range []struct{ src, path string }{
		{"run /tdd on /home/dev/acme-api/main.go", "/home/dev/acme-api/main.go"},
		{"run /tdd on ~/acme-api/main.go.", "~/acme-api/main.go"},
		{"see ~/acme-api/main.go then /tdd", "~/acme-api/main.go"},
	} {
		p := spansChipsAt([]mdview.Span{{Text: tc.src}}, href, [2]int{2, 1}, true)
		if len(p.ct.chips) != 1 || !p.ct.chips[0].skill || p.ct.chips[0].name != "/tdd" {
			t.Errorf("%q: chips = %+v, want /tdd", tc.src, p.ct.chips)
		}
		r := []rune(p.text)
		var got []string
		for i, l := range p.links {
			got = append(got, string(r[l[0]:l[1]])+" -> "+p.hrefs[i])
		}
		if want := []string{tc.path + " -> file:" + tc.path}; !slices.Equal(got, want) {
			t.Errorf("%q: links = %q, want %q", tc.src, got, want)
		}
	}
}
