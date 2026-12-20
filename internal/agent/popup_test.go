package agent

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/vt"
)

var updatePopups = flag.Bool("update-popups", false, "rewrite testdata/popups.golden from what ReadPopup reads")

// popupGrid draws a captured screen at 80x24, or wider and taller when the
// capture is.
func popupGrid(t *testing.T, path string) vt.Grid {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimRight(string(b), "\n")
	lines := strings.Split(text, "\n")
	cols, rows := 80, max(24, len(lines))
	for _, l := range lines {
		cols = max(cols, utf8.RuneCountInString(l))
	}
	e := vt.New(cols, rows, nil)
	e.Write([]byte(strings.ReplaceAll(text, "\n", "\r\n")))
	return e.Snapshot()
}

func providerOf(name string) model.Provider {
	name = strings.TrimPrefix(name, "synthetic-") // a screen built from the catalog's source strings
	switch {
	case strings.HasPrefix(name, "claude-"):
		return model.ProviderClaude
	case strings.HasPrefix(name, "codex-"):
		return model.ProviderCodex
	case strings.HasPrefix(name, "agy-"):
		return model.ProviderAntigravity
	}
	return ""
}

// describePopup is the golden text for what ReadPopup read.
func describePopup(pp *Popup, ok bool) string {
	if !ok {
		return "none\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "title: %s\nbody: %s\n", pp.Title, pp.Body)
	if pp.Sideways {
		b.WriteString("slider\n")
	}
	for i, o := range pp.Options {
		mark := " "
		if i == pp.Cursor {
			mark = ">"
		}
		how := "move " + o.Key
		switch {
		case o.Text:
			how = "text"
		case o.Direct:
			how = o.Key
		}
		fmt.Fprintf(&b, "  %s %s  [%s]\n", mark, o.Label, how)
	}
	return b.String()
}

// TestPopupCaptures reads every captured screen of Claude Code, Codex and
// agy and checks its title, options and pick keys against the golden file.
func TestPopupCaptures(t *testing.T) {
	files, err := filepath.Glob("testdata/popups/*.txt")
	if err != nil || len(files) == 0 {
		t.Fatal("no captures", err)
	}
	var got strings.Builder
	for _, f := range files {
		name := filepath.Base(f)
		pp, ok := ReadPopup(providerOf(name), popupGrid(t, f))
		fmt.Fprintf(&got, "== %s\n%s", name, describePopup(pp, ok))
	}
	const golden = "testdata/popups.golden"
	if *updatePopups {
		if err := os.WriteFile(golden, []byte(got.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		gl, wl := strings.Split(got.String(), "\n"), strings.Split(string(want), "\n")
		for i := range min(len(gl), len(wl)) {
			if gl[i] != wl[i] {
				t.Fatalf("line %d: got %q, want %q (run with -update-popups to record)", i+1, gl[i], wl[i])
			}
		}
		t.Fatalf("got %d lines, want %d (run with -update-popups to record)", len(gl), len(wl))
	}
}

// TestPopupNotTranscript keeps text that only looks like a popup from
// reading as one: a quoted numbered list, an idle prompt, a spinner.
func TestPopupNotTranscript(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    model.Provider
		text string
	}{
		{"claude quoted list", model.ProviderClaude, `● Pick one of these:

  1. Yes, I trust this folder
  2. No, exit

  Enter to confirm · Esc to cancel
────────────────────────────────────────────────────────────────────────────────
❯
────────────────────────────────────────────────────────────────────────────────
  ? for shortcuts`},
		{"claude prompt echo", model.ProviderClaude, `────────────────────────────────────────────────────────────────────────────────
❯ 1. fix the bug
  2. add a test

● Done.
────────────────────────────────────────────────────────────────────────────────
❯
────────────────────────────────────────────────────────────────────────────────
  ? for shortcuts`},
		{"claude idle draft", model.ProviderClaude, `● Done.

────────────────────────────────────────────────────────────────────────────────
❯ first line of a draft
  second line of a draft
────────────────────────────────────────────────────────────────────────────────
  Enter to confirm · Esc to cancel`},
		{"claude spinner", model.ProviderClaude, `● Working on it.

✻ Brewing… (12s · esc to interrupt)

────────────────────────────────────────────────────────────────────────────────
❯
────────────────────────────────────────────────────────────────────────────────
  esc to interrupt`},
		{"codex quoted list", model.ProviderCodex, `• The menu offered:

  › 1. Trust and continue
    2. Back to Agent Command Center

  enter continue · esc back

› Ask Codex to do anything

  GPT-6.2-Sol default · ~/work`},
		{"codex idle", model.ProviderCodex, `• Done.


› Ask Codex to do anything

  GPT-6.2-Sol default · ~/work`},
		{"codex working", model.ProviderCodex, `• Working (12s • esc to interrupt)


› Ask Codex to do anything

  GPT-6.2-Sol default · ~/work`},
		{"agy quoted list", model.ProviderAntigravity, `● The prompt said:

> Yes, I trust this folder
  No, exit

  ↑/↓ Navigate · enter Confirm
────────────────────────────────────────────────────────────────────────────────
>
────────────────────────────────────────────────────────────────────────────────
? for shortcuts                                      auto · Gemini 4 Neon · high`},
		{"agy working", model.ProviderAntigravity, `────────────────────────────────────────────────────────────
> Run the shell command: echo hi

○ Thinking (3s)
────────────────────────────────────────────────────────────────────────────────
>
────────────────────────────────────────────────────────────────────────────────
esc to cancel                                                Gemini 4 Neon · low`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := vt.New(80, 24, nil)
			e.Write([]byte(strings.ReplaceAll(tc.text, "\n", "\r\n")))
			if pp, ok := ReadPopup(tc.p, e.Snapshot()); ok {
				t.Errorf("read a popup: %s", describePopup(pp, ok))
			}
		})
	}
}

// TestPopupNext walks the keys a button presses: arrows toward a row with
// no key of its own, then its key; a digit only off a text field.
func TestPopupNext(t *testing.T) {
	pp := &Popup{Cursor: 1, Options: []PopupOption{
		{Label: "Yes", Key: "1", Direct: true},
		{Label: "Type here", Key: keyEnter, Text: true},
		{Label: "Later", Key: keyEnter},
		{Label: "Later", Key: keyEnter},
	}}
	if got := pp.Find("Type here"); got != -1 {
		t.Errorf("Find(text field) = %d", got)
	}
	if got := pp.Find("Later"); got != -1 {
		t.Errorf("Find(shown twice) = %d", got)
	}
	if k, moves := pp.Next(0); k != "↑" || !moves {
		t.Errorf("digit from a text field: %q %v", k, moves)
	}
	pp.Cursor = 2
	if k, moves := pp.Next(0); k != "1" || moves {
		t.Errorf("digit: %q %v", k, moves)
	}
	pp.Options[0].Direct = false
	if k, _ := pp.Next(0); k != "↑" {
		t.Errorf("no digit: %q", k)
	}
	if k, moves := pp.Next(2); k != keyEnter || moves {
		t.Errorf("on the row: %q %v", k, moves)
	}
	if k, _ := pp.Next(3); k != "↓" {
		t.Errorf("below: %q", k)
	}
	pp.Sideways = true
	if k, _ := pp.Next(0); k != "←" {
		t.Errorf("slider left: %q", k)
	}
}

// TestPopupIdent tells two popups with one title apart, such as Codex's
// folder access for two folders, and keeps one popup the same when only
// its cursor moves.
func TestPopupIdent(t *testing.T) {
	b, err := os.ReadFile("testdata/popups/codex-trust-folder-80.txt")
	if err != nil {
		t.Fatal(err)
	}
	a := string(b)
	read := func(s string) *Popup {
		t.Helper()
		pp, ok := ReadPopup(model.ProviderCodex, gridOf(strings.Split(strings.TrimRight(s, "\n"), "\n")...))
		if !ok {
			t.Fatalf("no popup in %q", s)
		}
		return pp
	}
	pa := read(a)
	pb := read(strings.Replace(a, "codex-scratch-80", "other-folder", 1))
	if pa.Title != pb.Title || pa.Ident() == pb.Ident() {
		t.Fatalf("titles %q %q, same ident %v", pa.Title, pb.Title, pa.Ident() == pb.Ident())
	}
	moved := read(strings.Replace(strings.Replace(a, "› 1. Trust", "  1. Trust", 1), "  2. Back", "› 2. Back", 1))
	if moved.Cursor != 1 || moved.Ident() != pa.Ident() {
		t.Fatalf("cursor %d, ident changed %v", moved.Cursor, moved.Ident() != pa.Ident())
	}
	// Folder names past a wide gap still tell two dialogs apart.
	spaced := func(name string) string {
		return strings.Replace(a, "/home/tester/.cache/popup-probe/codex-scratch-80", "/tmp/project   "+name, 1)
	}
	if read(spaced("A")).Ident() == read(spaced("B")).Ident() {
		t.Fatal("folders past a wide gap share an ident")
	}
	// A " > " in a folder name is no inline field.
	if pp := read(strings.Replace(a, "codex-scratch-80", "repo > backup", 1)); pp.Title != "Folder access" {
		t.Fatalf("title %q", pp.Title)
	}
}

// TestPopupNotInTranscript refuses lists that only look like a popup: a
// Codex menu quoted in the transcript above a live draft, and a list
// behind Codex's rename field, which owns Enter.
func TestPopupNotInTranscript(t *testing.T) {
	quoted := gridOf(
		"• Here is the menu you asked about:",
		"",
		"  Pick a mode",
		"",
		"  › 1. First",
		"    2. Second",
		"",
		"  enter pick · ↑/↓ move",
		"",
		"› draft I am still typing",
		"",
		"  gpt-6.2-sol high · 100% left · ~/repo",
	)
	if pp, ok := ReadPopup(model.ProviderCodex, quoted); ok {
		t.Errorf("quoted menu read as popup %q", pp.Title)
	}
	numbered := gridOf(
		"• Here is the menu you asked about:",
		"",
		"1. Pick a mode",
		"",
		"  › 1. First",
		"    2. Second",
		"",
		"  enter pick · ↑/↓ move",
		"",
		"› draft I am still typing",
		"",
		"  gpt-6.2-sol high · 100% left · ~/repo",
	)
	if pp, ok := ReadPopup(model.ProviderCodex, numbered); ok {
		t.Errorf("quoted menu under a numbered heading read as popup %q", pp.Title)
	}
	if pp, ok := ReadPopup(model.ProviderCodex, popupGrid(t, "testdata/popups/codex-overview-rename.txt")); ok {
		t.Errorf("rename field read as popup %q", pp.Title)
	}
}

// TestTrustPopup reads the folder-trust prompt of every captured screen
// that shows one, the current versions' among them, and no other popup.
func TestTrustPopup(t *testing.T) {
	files, err := filepath.Glob("testdata/popups/*.txt")
	if err != nil || len(files) == 0 {
		t.Fatal(err, files)
	}
	for _, f := range files {
		name := filepath.Base(f)
		pp, ok := TrustPopup(providerOf(name), popupGrid(t, f))
		if want := strings.Contains(name, "-trust-folder"); ok != want {
			t.Errorf("%s: trust prompt %v, want %v", name, ok, want)
		} else if ok && (!strings.HasPrefix(pp.Body, "/home/tester/") || len(pp.Options) != 2) {
			t.Errorf("%s: %+v", name, pp)
		}
	}
}
