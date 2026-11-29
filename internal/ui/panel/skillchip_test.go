package panel

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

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
