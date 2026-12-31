package chatin

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

func TestMention(t *testing.T) {
	for _, c := range []struct {
		text  string
		caret int
		start int
		query string
		ok    bool
	}{
		{"@", 1, 0, "", true},
		{"see @int", 8, 4, "int", true},
		{"see @internal/ui x", 9, 4, "inte", true}, // the query stops at the caret
		{"mail me@example.com", 19, 0, "", false},  // an @ inside a word is no mention
		{"see @x done", 11, 0, "", false},          // the caret is past it
		{"@ ", 2, 0, "", false},
		{"", 0, 0, "", false},
		{"x", 5, 0, "", false},
	} {
		start, query, ok := Mention(c.text, c.caret)
		if ok != c.ok || ok && (start != c.start || query != c.query) {
			t.Errorf("Mention(%q, %d) = %d %q %v, want %d %q %v", c.text, c.caret, start, query, ok, c.start, c.query, c.ok)
		}
	}
	for p, want := range map[string]string{"a.go": "@a.go ", "internal/": "@internal/", "my file.txt": `@"my file.txt" `} {
		if got := MentionText(p); got != want {
			t.Errorf("MentionText(%q) = %q, want %q", p, got, want)
		}
	}
}

// Typing @ opens the popover; Down and Enter pick a file into the draft
// as @path, Tab a folder, which keeps it open inside; Esc closes it and
// Enter then sends; Backspace takes a picked mention whole; a slash
// command's word opens nothing.
func TestMentionPopover(t *testing.T) {
	h := newHarness(t)
	h.paths = []string{"main.go", "internal/", "internal/ui/app.go"}
	h.typ("look at @ma")
	if !h.c.mention.open() || h.c.mention.rows[0] != "main.go" {
		t.Fatalf("rows %q", h.c.mention.rows)
	}
	if m := h.press(key.NameReturn, 0); len(m) != 0 {
		t.Fatalf("Enter on the popover sent %+v", m)
	}
	if h.c.Text() != "look at @main.go " || h.c.mention.open() {
		t.Fatalf("picked %q, open %v", h.c.Text(), h.c.mention.open())
	}
	h.press(key.NameDeleteBackward, 0) // the space
	h.press(key.NameDeleteBackward, 0) // the whole mention
	if h.c.Text() != "look at " {
		t.Fatalf("Backspace left %q", h.c.Text())
	}
	h.typ("@int")
	h.press(key.NameDownArrow, 0)
	if h.c.mention.sel != 1 {
		t.Fatalf("Down: sel %d", h.c.mention.sel)
	}
	h.press(key.NameUpArrow, 0)
	h.press(key.NameTab, 0)
	if h.c.Text() != "look at @internal/" || !h.c.mention.open() {
		t.Fatalf("a folder: %q, open %v", h.c.Text(), h.c.mention.open())
	}
	h.press(key.NameEscape, 0)
	if h.c.mention.open() {
		t.Fatal("Esc left the popover open")
	}
	h.frame()
	if h.c.mention.open() {
		t.Fatal("the popover came back on the text Esc closed it on")
	}
	m := h.press(key.NameReturn, 0)
	if len(m) != 1 || m[0].(proto.ChatSend).Text != "look at @internal/" {
		t.Fatalf("Enter after Esc sent %+v", m)
	}
	h.c.SetText("/@ma")
	h.frame()
	if h.c.mention.open() {
		t.Fatal("a slash command opened the mention popover")
	}
}

// The branch chip copies the branch and shows its check for 1.5 s.
// Ctrl+Backspace and Alt+Backspace right after a picked mention take the
// whole chip, a quoted path with a space included, as Backspace does.
func TestMentionWordDelete(t *testing.T) {
	for _, mods := range []key.Modifiers{key.ModCtrl, key.ModAlt} {
		for _, p := range []string{"main.go", "my file.txt"} {
			h := newHarness(t)
			h.paths = []string{p}
			h.typ("look at @" + p[:2])
			h.press(key.NameReturn, 0)
			if h.press(key.NameDeleteBackward, mods); h.c.Text() != "look at " {
				t.Errorf("%v+Backspace after @%s left %q", mods, p, h.c.Text())
			}
		}
	}
}

// TestMentionLeft: Left after a picked mention moves one character at a
// time back into and past it; only draft tokens step whole.
func TestMentionLeft(t *testing.T) {
	h := newHarness(t)
	h.paths = []string{"main.go"}
	h.typ("look at @ma")
	h.press(key.NameReturn, 0)
	if h.c.Text() != "look at @main.go " {
		t.Fatalf("picked %q", h.c.Text())
	}
	for _, want := range []int{16, 15, 14} {
		h.press(key.NameLeftArrow, 0)
		if s, e := h.c.ed.Selection(); s != want || e != want {
			t.Fatalf("Left: caret %d-%d, want %d", s, e, want)
		}
	}
}

func TestBranchChip(t *testing.T) {
	h := newHarness(t)
	h.branch = "v030-composer"
	h.frame()
	h.c.modelBtn.Click()
	h.frame()
	h.c.branch.b.Click()
	h.frame()
	if len(h.copied) != 1 || h.copied[0] != "v030-composer" {
		t.Fatalf("copied %q", h.copied)
	}
	if !Copied(h.c.branch.copied, h.now) || Copied(h.c.branch.copied, h.now.Add(copiedFor)) || Copied(time.Time{}, h.now) {
		t.Fatal("the check does not hold for copiedFor")
	}
	h.branch = ""
	h.c.branch.b.Click()
	h.frame()
	if len(h.copied) != 1 {
		t.Fatal("a menu outside a repo copied")
	}
}

func TestMentionSpansAndZeroAllocs(t *testing.T) {
	type span [2]int
	collect := func(txt, tok string) []span {
		var out []span
		mentionSpans(txt, tok, func(s, e int) { out = append(out, span{s, e}) })
		return out
	}
	if got, want := collect("@a.go and 界 @a.go x@a.go @a.gox @a.go", "@a.go"), []span{{0, 5}, {12, 17}, {32, 37}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("spans = %v, want %v", got, want)
	}
	if got, want := collect(`see @"my file.txt" ok`, `@"my file.txt"`), []span{{4, 18}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("quoted spans = %v, want %v", got, want)
	}
	long := strings.Repeat("hello world 界 ", 100) + "@main.go " + strings.Repeat("tail ", 100)
	allocs := testing.AllocsPerRun(100, func() {
		count := 0
		mentionSpans(long, "@main.go", func(s, e int) { count += e - s })
		if count != 8 {
			t.Fatalf("count = %d", count)
		}
	})
	if allocs != 0 {
		t.Fatalf("mentionSpans allocated %.1f times per run, want 0", allocs)
	}
}

// TestKnownSlash checks which leading words get the command chip: a known
// name or alias with its slash, in any case, and nothing else.
func TestKnownSlash(t *testing.T) {
	cmds := []session.Command{{Name: "fleet"}, {Name: "usage", Aliases: []string{"cost"}}}
	for word, want := range map[string]bool{"/fleet": true, "/FLEET": true, "/cost": true, "fleet": false, "/": false, "/flee": false, "/tmp/x": false, "": false} {
		if got := KnownSlash(word, cmds); got != want {
			t.Errorf("KnownSlash(%q) = %v, want %v", word, got, want)
		}
	}
}

// TestSlashChipSpans checks that composer chips match what the agent
// will run: leading /commands, Codex $skills (never /skill), and
// explicitly picked mid-text /skills (capped to one on Claude -p), never
// free-text /words.
func TestSlashChipSpans(t *testing.T) {
	cmds := []session.Command{
		{Name: "review"},
		{Name: "fleet", Source: "user"},
		{Name: "ship", Source: "project"},
	}
	for _, tc := range []struct {
		name  string
		snap  session.Snapshot
		picks []string
		text  string
		want  []chipSpan
	}{
		{
			"agy free text gets no chip",
			session.Snapshot{Provider: "antigravity", PaneID: "p", Commands: cmds},
			nil,
			"don't run /fleet yet",
			nil,
		},
		{
			"agy picked mid-text skill gets chip",
			session.Snapshot{Provider: "antigravity", PaneID: "p", Commands: cmds},
			[]string{"fleet"},
			"fix it using /fleet.",
			[]chipSpan{{13, 19, "/fleet"}},
		},
		{
			"claude TUI stacks two picked skills",
			session.Snapshot{Provider: "claude", PaneID: "p", Commands: cmds},
			[]string{"fleet", "ship"},
			"use /fleet and /ship ",
			[]chipSpan{{4, 10, "/fleet"}, {15, 20, "/ship"}},
		},
		{
			"claude -p chips all picked skills",
			session.Snapshot{Provider: "claude", PaneID: "c", Managed: true, Commands: cmds},
			[]string{"fleet", "ship"},
			"use /fleet and /ship ",
			[]chipSpan{{4, 10, "/fleet"}, {15, 20, "/ship"}},
		},
		{
			"leading skill plus picked mid-text skills chips all",
			session.Snapshot{Provider: "claude", PaneID: "p", Commands: cmds},
			[]string{"fleet", "ship"},
			"/fleet ok, /fleet /ship go",
			[]chipSpan{{0, 6, "/fleet"}, {11, 17, "/fleet"}, {18, 23, "/ship"}},
		},
		{
			"claude -p leading stacked skills chips only first",
			session.Snapshot{Provider: "claude", Managed: true, Commands: cmds},
			nil,
			"/fleet /ship fix it",
			[]chipSpan{{0, 6, "/fleet"}},
		},
		{
			"agy leading stacked skills chips both",
			session.Snapshot{Provider: "antigravity", PaneID: "p", Commands: cmds},
			nil,
			"/fleet /ship fix it",
			[]chipSpan{{0, 6, "/fleet"}, {7, 12, "/ship"}},
		},
		{
			"codex leading built-in chipped",
			session.Snapshot{Provider: "codex", PaneID: "p", Commands: cmds},
			nil,
			"/review diff",
			[]chipSpan{{0, 7, "/review"}},
		},
		{
			"codex leading /skill not chipped",
			session.Snapshot{Provider: "codex", PaneID: "p", Commands: cmds},
			nil,
			"/fleet fix it",
			nil,
		},
		{
			"codex $skill chipped even after leading /skill prose",
			session.Snapshot{Provider: "codex", PaneID: "p", Commands: cmds},
			nil,
			"/fleet is old; use $ship.",
			[]chipSpan{{19, 24, "$ship"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c Composer
			c.slash.picks = tc.picks
			got := c.slash.chipSpans(tc.snap.Provider, tc.snap.Commands, singleLeadingSkill(&tc.snap), tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("chipSpans(%q) = %+v, want %+v", tc.text, got, tc.want)
			}
		})
	}
}

// TestMentionPaths: dropped files go in at the caret as the @ popover
// writes them, each followed by a space, a folder's too.
func TestMentionPaths(t *testing.T) {
	h := newHarness(t)
	h.typ("see ")
	h.c.Mention([]string{"main.go", "my dir/", "docs/"})
	if got, want := h.c.Text(), `see @main.go @"my dir/" @docs/ `; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
