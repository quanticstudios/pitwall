package chatin

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"
	"gioui.org/io/transfer"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// Fake keys, built here so no scanner takes them for real ones.
var (
	fakeBody   = strings.Repeat("aB3dE6gH", 5)
	fakeGitHub = "ghp" + "_" + fakeBody[:36]
	fakeAPI    = "sk" + "-" + fakeBody
)

func secretHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.files = true
	h.opts = func(e *Env) { e.Secrets = true }
	h.frame()
	return h
}

// tap presses and releases k, as a focused button needs, and draws until
// the focus it moved settled.
func (h *harness) tap(k key.Name, mods key.Modifiers) (out []any) {
	h.r.Queue(key.Event{Name: k, Modifiers: mods, State: key.Press}, key.Event{Name: k, Modifiers: mods, State: key.Release})
	for range 3 {
		out = append(out, h.frame()...)
	}
	return out
}

// saveOf is the one SecretSave in m.
func saveOf(t *testing.T, m []any) proto.SecretSave {
	t.Helper()
	if len(m) != 1 {
		t.Fatalf("sent %d messages, want one SecretSave", len(m))
	}
	s, ok := m[0].(proto.SecretSave)
	if !ok {
		t.Fatalf("sent %T, want SecretSave", m[0])
	}
	return s
}

func (h *harness) saved(s proto.SecretSave, path string) {
	h.c.SecretSaved(proto.SecretSaved{Chat: s.Chat, ID: s.ID, Path: path})
	h.frame()
	h.frame()
}

// clean fails when anything the composer keeps or shows as text, or
// writes to disk, holds secret.
func (h *harness) clean(secret string) {
	h.t.Helper()
	stash, err := json.Marshal(h.c.stash)
	if err != nil {
		h.t.Fatal(err)
	}
	parts, err := json.Marshal(h.c.draft.Parts)
	if err != nil {
		h.t.Fatal(err)
	}
	for what, s := range map[string]string{
		"draft":        h.c.Text(),
		"message":      h.c.draft.Expand(h.c.Text()),
		"stash":        string(stash),
		"draft memory": fmt.Sprintf("%+v", h.c.draft),
		"parts":        string(parts),
		"note":         h.c.note,
	} {
		if strings.Contains(s, secret) {
			h.t.Errorf("the %s holds the secret", what)
		}
	}
}

// /secret by keyboard, for each agent: the form takes a name and a value,
// the chip goes in at the cursor, and the agent gets the name, the path
// and one line on how to use it.
func TestSecretForm(t *testing.T) {
	for _, p := range []model.Provider{model.ProviderClaude, model.ProviderCodex, model.ProviderAntigravity} {
		t.Run(string(p), func(t *testing.T) {
			h := secretHarness(t)
			h.snap.Provider = p
			h.snap.Commands = []session.Command{{Name: "compact"}, {Name: "secret", Description: "an agent's own"}}
			h.typ("log in with  please")
			h.c.ed.SetCaret(12, 12)
			h.typ("/sec")
			if r := h.c.slash.Rows(); len(r) != 1 || r[0].Description != secretCommand.Description {
				t.Fatalf("the / menu lists %+v", r)
			}
			h.tap(key.NameReturn, 0)
			if !h.c.secret.open || h.c.Text() != "log in with  please" {
				t.Fatalf("form open %v, draft %q", h.c.secret.open, h.c.Text())
			}
			if !h.r.Source().Focused(&h.c.secret.name) {
				t.Fatal("the name field has no focus")
			}
			h.c.secret.name.Insert("Staging key")
			h.tap(key.NameTab, 0)
			if !h.r.Source().Focused(&h.c.secret.value) {
				t.Fatal("Tab did not go to the value")
			}
			h.tap(key.NameTab, key.ModShift)
			if !h.r.Source().Focused(&h.c.secret.name) {
				t.Fatal("Shift+Tab did not go back to the name")
			}
			h.tap(key.NameReturn, 0) // no value yet: on to it
			h.c.secret.value.Insert(" hunter2-value \n")
			if h.c.secret.value.Mask == 0 {
				t.Error("the value shows")
			}
			h.clean("hunter2-value")
			s := saveOf(t, h.press(key.NameReturn, 0))
			if s.Chat != "c1" || s.Value != " hunter2-value \n" {
				t.Fatalf("saved for %q: %q", s.Chat, s.Value)
			}
			if m := h.press(key.NameReturn, 0); len(m) != 0 {
				t.Fatalf("Enter while it saves sent %v", m)
			}
			h.saved(s, "/state/secrets/c1/secret-1")
			if h.c.Text() != "log in with [Secret Staging_key]  please" || h.c.secret.open || h.c.secret.value.Len() != 0 {
				t.Fatalf("draft %q, form open %v", h.c.Text(), h.c.secret.open)
			}
			if !h.r.Source().Focused(&h.c.ed) {
				t.Error("the draft has no focus after the save")
			}
			h.clean("hunter2-value")
			m := sendOf(t, h.press(key.NameReturn, 0))
			if m.Text != "log in with [Secret Staging_key, saved at /state/secrets/c1/secret-1]  please\n\n"+secretLine {
				t.Fatalf("sent %q", m.Text)
			}
		})
	}
}

// A paste with keys keeps the text around them, asks for each in turn,
// and lets nothing out until the user chose.
func TestSecretPaste(t *testing.T) {
	for _, inline := range []bool{false, true} {
		h := secretHarness(t)
		h.pasteText("export A="+fakeGitHub+"\nexport B="+fakeAPI+"\nand A again "+fakeGitHub+" done", inline)
		if got := h.c.Text(); got != "export A=[Secret GITHUB_TOKEN]\nexport B=[Secret API_KEY]\nand A again [Secret GITHUB_TOKEN] done" {
			t.Fatalf("draft %q", got)
		}
		if held := h.c.heldKeys(); len(held) != 2 || held[0].keyKind != "GitHub token" {
			t.Fatalf("held %d keys", len(held))
		}
		h.clean(fakeGitHub)
		h.clean(fakeAPI)
		// Ctrl+S and Enter say to choose, and give the question the keys.
		h.press("S", key.ModCtrl)
		if len(h.c.stash) != 0 || !strings.Contains(h.c.note, "GitHub token") {
			t.Fatalf("stashed %d, note %q", len(h.c.stash), h.c.note)
		}
		h.frame()
		h.tap(key.NameEscape, 0) // back to the draft
		if m := h.tap(key.NameReturn, 0); len(m) != 0 {
			t.Fatalf("sent %d messages with keys held", len(m))
		}
		if !h.r.Source().Focused(&h.c.keyB) {
			t.Fatal("Save as secret has no focus")
		}
		h.tap(key.NameReturn, 0)
		if !h.c.secret.open || h.c.secret.name.Text() != "GITHUB_TOKEN" {
			t.Fatalf("form open %v, name %q", h.c.secret.open, h.c.secret.name.Text())
		}
		h.c.secret.name.SetText("GH")
		s := saveOf(t, h.press(key.NameReturn, 0))
		if s.Value != fakeGitHub {
			t.Fatal("saved another value")
		}
		h.saved(s, "/s/1")
		if got := h.c.Text(); got != "export A=[Secret GH]\nexport B=[Secret API_KEY]\nand A again [Secret GH] done" {
			t.Fatalf("draft %q", got)
		}
		h.clean(fakeGitHub)
		// The other one as text, by keyboard: Tab to the question, Tab on.
		h.tap(key.NameTab, 0)
		h.tap(key.NameTab, 0)
		if !h.r.Source().Focused(&h.c.keyTextB) {
			t.Fatal("Paste as text has no focus")
		}
		h.tap(key.NameReturn, 0)
		if got := h.c.Text(); got != "export A=[Secret GH]\nexport B="+fakeAPI+"\nand A again [Secret GH] done" {
			t.Fatal("Paste as text did not put the key back")
		}
		m := sendOf(t, h.tap(key.NameReturn, 0))
		if strings.Contains(m.Text, fakeGitHub) || strings.Count(m.Text, "saved at /s/1]") != 2 || strings.Count(m.Text, secretLine) != 1 {
			t.Fatal("the message is not the two references and one line")
		}
	}
}

// Ordinary text goes in as before, and asks nothing.
func TestPasteWithoutSecret(t *testing.T) {
	h := secretHarness(t)
	s := "sk-learn-examples at " + strings.Repeat("0a1b2c3d", 5) + " and 8c1f3a90-d2e4-47a1-9c55-0123456789ab"
	h.pasteText(s, false)
	if h.c.Text() != s || len(h.c.draft.Parts) != 0 {
		t.Fatalf("draft %q, parts %v", h.c.Text(), h.c.draft.Parts)
	}
}

// A key in a paste that goes as a file stays out of the file too, and
// goes back there when the user wants it as text.
func TestSecretInPastedFile(t *testing.T) {
	big := strings.Repeat("a line of a log\n", FoldAt/16+1)
	h := secretHarness(t)
	h.pasteText(big+fakeGitHub+"\n"+fakeAPI+"\n", false)
	if got := h.c.Text(); got != "[Pasted text #1] [Secret GITHUB_TOKEN] [Secret API_KEY] " {
		t.Fatalf("draft %q", got)
	}
	h.clean(fakeGitHub)
	h.clean(fakeAPI)
	h.c.keyAsk = true
	h.tap("", 0)
	h.tap(key.NameReturn, 0)
	h.saved(saveOf(t, h.press(key.NameReturn, 0)), "/s/1")
	h.c.keyAsText(h.c.heldKeys()[0])
	m := sendOf(t, h.tap(key.NameReturn, 0))
	if len(m.Attachments) != 1 || m.Attachments[0].Text != big+"[Secret GITHUB_TOKEN]\n"+fakeAPI+"\n" {
		t.Fatal("the file does not hold the saved secret's name and the other key")
	}
	if !strings.HasPrefix(m.Text, "[Pasted text #1] [Secret GITHUB_TOKEN, saved at /s/1]") {
		t.Fatalf("sent %q", m.Text)
	}
}

// An older daemon: the key still stays out of the draft, and saving says
// why it can't; nothing is sent.
func TestSecretOldDaemon(t *testing.T) {
	h := secretHarness(t)
	h.opts = nil
	h.pasteText("use "+fakeGitHub, false)
	h.clean(fakeGitHub)
	h.c.keyAsk = true
	h.tap("", 0)
	if m := h.tap(key.NameReturn, 0); len(m) != 0 || h.c.secret.open || h.c.note != secretOld {
		t.Fatalf("sent %d, form open %v, note %q", len(m), h.c.secret.open, h.c.note)
	}
	h.tap(key.NameEscape, 0)
	if !h.r.Source().Focused(&h.c.ed) || len(h.c.heldKeys()) != 1 {
		t.Fatal("Esc did not go back to the draft with the key still held")
	}
	h = secretHarness(t)
	h.opts = nil
	h.c.openSecret(nil)
	h.c.secret.name.SetText("K")
	h.c.secret.value.SetText("v4lue")
	h.frame()
	if m := h.press(key.NameReturn, 0); len(m) != 0 || h.c.note != secretOld {
		t.Fatalf("sent %d, note %q", len(m), h.c.note)
	}
}

// What the form refuses, and a failed save, which keeps the form.
func TestSecretFormRefusals(t *testing.T) {
	h := secretHarness(t)
	h.typ("/secret " + fakeAPI) // typed out, the value with it
	h.c.slash.Close(h.c.Text())
	if m := h.press(key.NameReturn, 0); len(m) != 0 || !h.c.secret.open {
		t.Fatalf("/secret with a value sent %d messages, form open %v", len(m), h.c.secret.open)
	}
	h.c.secret.name.SetText(fakeAPI)
	h.c.secret.value.SetText("x")
	h.frame()
	h.frame()
	if m := h.press(key.NameReturn, 0); len(m) != 0 || !strings.Contains(h.c.note, "name is a key") {
		t.Fatalf("a key as the name: sent %d, note %q", len(m), h.c.note)
	}
	h.c.secret.name.SetText("K")
	s := saveOf(t, h.press(key.NameReturn, 0))
	h.c.SecretSaved(proto.SecretSaved{Chat: "c1", ID: s.ID, Err: "disk full"})
	if !h.c.secret.open || h.c.secret.value.Text() != "x" || h.c.note != "Can't save the secret: disk full" {
		t.Fatalf("after a failure: open %v, note %q", h.c.secret.open, h.c.note)
	}
	h.tap(key.NameEscape, 0)
	if h.c.secret.open || h.c.secret.value.Len() != 0 {
		t.Fatal("Esc left the form or its value")
	}
	h.c.SecretSaved(proto.SecretSaved{Chat: "c1", ID: s.ID, Path: "/late"}) // an answer nobody waits for
	if strings.Contains(h.c.Text(), "[Secret") {
		t.Fatal("a late answer put a chip in")
	}
}

// A stashed draft keeps the chip, name and path, and comes back beside a
// secret of the same name; a deleted chip comes back with undo.
func TestSecretStash(t *testing.T) {
	h := secretHarness(t)
	add := func(path string) {
		h.c.insertToken(h.c.draft.AddPart(Part{Kind: PartSecret, Label: "K", Text: path}))
		h.frame()
	}
	add("/s/1")
	h.press("S", key.ModCtrl)
	if h.c.Text() != "" || len(h.c.stash) != 1 {
		t.Fatalf("draft %q, %d stashed", h.c.Text(), len(h.c.stash))
	}
	b, err := json.Marshal(h.c.stash)
	if err != nil {
		t.Fatal(err)
	}
	var back []Stash
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	h.c.stash = back
	add("/s/2")
	h.c.unstash(0)
	if got := h.c.draft.Expand(h.c.Text()); !strings.Contains(got, "[Secret K, saved at /s/2]") || !strings.Contains(got, "[Secret K_2, saved at /s/1]") {
		t.Fatalf("message %q", got)
	}
	h.c.SetText("")
	add("/s/3")
	n := h.c.ed.Len()
	h.c.ed.SetCaret(n-1, n-1) // after the chip
	h.frame()
	h.press(key.NameDeleteBackward, 0)
	if strings.Contains(h.c.Text(), "Secret") {
		t.Fatalf("Backspace left %q", h.c.Text())
	}
	h.press("Z", key.ModShortcut)
	h.frame()
	if !slices.ContainsFunc(h.c.draft.Parts, func(p Part) bool { return p.Text == "/s/3" }) {
		t.Fatal("undo did not bring the secret back")
	}
}

// A quote's comment field takes pasted text, but not a key.
func TestSecretInComment(t *testing.T) {
	h := secretHarness(t)
	h.c.AddQuote("the passage", Source{Item: "a1"})
	h.frame()
	h.c.editComment("[Quote #1]")
	h.frame()
	h.frame()
	for _, s := range []string{"see " + fakeGitHub, "plain words"} {
		h.press("V", key.ModShortcut)
		h.r.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader(s)) }})
		h.frame()
		h.frame()
		if s != "plain words" && !strings.Contains(h.c.note, "holds a key") {
			t.Fatalf("note %q", h.c.note)
		}
	}
	if got := h.c.comment.Text(); got != "plain words" {
		t.Fatalf("the comment holds the key: %v; it has %d characters", strings.Contains(got, fakeGitHub), len(got))
	}
	h.clean(fakeGitHub)
}

// A typed "/secret NAME value" is kept from the stash and from a queued
// message's edit, as it is from a send.
func TestTypedSecretNotKept(t *testing.T) {
	h := secretHarness(t)
	h.typ("/secret db hunter2-value")
	h.press("S", key.ModCtrl)
	if len(h.c.stash) != 0 || !h.c.secret.open {
		t.Fatalf("Ctrl+S: %d stashed, form open %v", len(h.c.stash), h.c.secret.open)
	}
	h = secretHarness(t)
	h.typ("/secret db hunter2-value")
	h.c.qedit = queueEdit{id: "q1", orig: "before"}
	h.c.saveQueued(Env{Chat: "c1", Snap: &h.snap, Secrets: true})
	if len(h.c.out) != 0 || !h.c.secret.open {
		t.Fatalf("a queued edit sent %d messages, form open %v", len(h.c.out), h.c.secret.open)
	}
}

// While a save is on its way its fields take no edit, and one that gets
// no answer gives them back.
func TestSecretSavePending(t *testing.T) {
	h := secretHarness(t)
	h.c.openSecret(nil)
	h.c.secret.name.SetText("K")
	h.c.secret.value.SetText("v4lue")
	h.frame()
	saveOf(t, h.press(key.NameReturn, 0))
	h.frame()
	if !h.c.secret.value.ReadOnly || !h.c.secret.name.ReadOnly {
		t.Fatal("the fields take edits while the secret saves")
	}
	h.c.secret.at = h.c.secret.at.Add(-holdFor)
	h.frame()
	if h.c.secret.id != "" || h.c.secret.value.ReadOnly || h.c.note == "" {
		t.Fatalf("no answer: read only %v, note %q", h.c.secret.value.ReadOnly, h.c.note)
	}
	saveOf(t, h.press(key.NameReturn, 0))
}

// Undo after a pasted key was saved under another name brings back a chip
// that still names the file.
func TestSecretRenameUndo(t *testing.T) {
	h := secretHarness(t)
	h.pasteText("use "+fakeGitHub, false)
	h.c.openSecret(&h.c.heldKeys()[0])
	h.c.secret.name.SetText("GH")
	h.frame()
	h.saved(saveOf(t, h.press(key.NameReturn, 0)), "/s/1")
	h.press("Z", key.ModShortcut)
	h.frame()
	h.clean(fakeGitHub)
	if got := h.c.draft.Expand(h.c.Text()); !strings.Contains(got, "saved at /s/1]") {
		t.Fatalf("after undo the message is %q", got)
	}
}

// Codex's own $secret skill is not the composer's /secret.
func TestCodexSecretSkill(t *testing.T) {
	h := secretHarness(t)
	h.snap.Provider = model.ProviderCodex
	h.snap.Commands = []session.Command{{Name: "secret", Source: "user"}}
	h.typ("$secr")
	h.tap(key.NameReturn, 0)
	if h.c.secret.open || h.c.Text() != "$secret " {
		t.Fatalf("form open %v, draft %q", h.c.secret.open, h.c.Text())
	}
}

func TestSecretDiscardPaste(t *testing.T) {
	h := secretHarness(t)
	h.pasteText(fakeGitHub, false)
	h.clean(fakeGitHub)
	h.c.RemovePart("[Secret GITHUB_TOKEN]")
	if len(h.c.pendingKeys) != 0 {
		t.Fatal("composer kept the discarded value")
	}
	h.clean(fakeGitHub)
	h.press("Z", key.ModShortcut)
	h.frame()
	if len(h.c.heldKeys()) != 0 {
		t.Fatal("undo restored a discarded key")
	}
}

func TestSecretNamedMultiline(t *testing.T) {
	h := secretHarness(t)
	h.typ("/secret DEPLOY_KEY")
	h.tap(key.NameReturn, 0)
	if h.c.secret.name.Text() != "DEPLOY_KEY" || h.c.Text() != "" {
		t.Fatal("expected the name in the form and an empty draft")
	}
	const value = "  first\n second\t\n\n"
	h.c.secret.value.Insert(value)
	if saveOf(t, h.press(key.NameReturn, 0)).Value != value {
		t.Fatal("save changed multiline whitespace")
	}
}
