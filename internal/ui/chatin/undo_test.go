package chatin

import (
	"runtime"
	"testing"

	"gioui.org/io/key"
)

// TestPartComesBackOnUndo: a part whose token goes from the text is kept
// aside, and comes back whole when its token does, as Ctrl+Z brings it;
// a cleared draft keeps none.
func TestPartComesBackOnUndo(t *testing.T) {
	var d Draft
	tok := d.AddPart(Part{Kind: PartQuote, Text: "the passage", Comment: "why"})
	d.Sync("")
	if len(d.Parts) != 0 {
		t.Fatalf("a part outlived its token: %+v", d.Parts)
	}
	d.Sync("see " + tok)
	if p := d.Part(PartQuote, 1); p == nil || p.Text != "the passage" || p.Comment != "why" {
		t.Fatalf("the undone token's part is %+v, want it back whole", p)
	}
	d.Sync("")
	d.Clear()
	d.Sync(tok)
	if len(d.Parts) != 0 {
		t.Fatal("a cleared draft brought a part back")
	}
}

// TestComposerUndoKeepsPart: in the composer, deleting a quote's token
// and pressing Ctrl+Z (Cmd+Z on macOS) gives back the token with its part.
func TestComposerUndoKeepsPart(t *testing.T) {
	h := newHarness(t)
	h.c.AddQuote("the passage", Source{})
	h.frame()
	text := h.c.Text()
	if len(h.c.draft.Parts) != 1 {
		t.Fatalf("no part after a quote: %q", text)
	}
	h.c.ed.SetText("")
	h.c.draft.Sync(h.c.Text())
	h.frame()
	if len(h.c.draft.Parts) != 0 {
		t.Fatal("the part outlived its token")
	}
	h.press("Z", key.ModShortcut)
	if len(h.c.draft.Parts) != 1 || h.c.Text() != text {
		t.Fatalf("undo gave %q with parts %+v, want %q and its part", h.c.Text(), h.c.draft.Parts, text)
	}
}

// TestRedoCtrlY: off macOS, Ctrl+Y redoes what Ctrl+Z undid, as
// Ctrl+Shift+Z does.
func TestRedoCtrlY(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS redoes with Cmd+Shift+Z only")
	}
	h := newHarness(t)
	h.typ("hello")
	h.press("Z", key.ModShortcut)
	if h.c.Text() != "" {
		t.Fatalf("undo left %q", h.c.Text())
	}
	h.press("Y", key.ModShortcut)
	if h.c.Text() != "hello" {
		t.Fatalf("Ctrl+Y left %q, want hello", h.c.Text())
	}
}

// TestTokenKeysAtomic: Delete before a token takes it whole, and Left
// and Right step over it whole, as Backspace takes it after one.
func TestTokenKeysAtomic(t *testing.T) {
	h := newHarness(t)
	h.c.AddQuote("the passage", Source{})
	h.frame()
	tok := PartToken(PartQuote, 1)
	n := len([]rune(tok))
	h.c.ed.SetText("ab" + glue(tok) + "cd")
	h.c.draft.Sync(h.c.Text())
	h.c.ed.SetCaret(2, 2)
	h.frame()
	h.frame()
	h.press(key.NameRightArrow, 0)
	if s, e := h.c.ed.Selection(); s != 2+n || e != 2+n {
		t.Fatalf("Right from before the token: caret %d-%d, want %d", s, e, 2+n)
	}
	h.press(key.NameLeftArrow, 0)
	if s, e := h.c.ed.Selection(); s != 2 || e != 2 {
		t.Fatalf("Left from after the token: caret %d-%d, want 2", s, e)
	}
	h.press(key.NameDeleteForward, 0)
	if h.c.Text() != "abcd" || len(h.c.draft.Parts) != 0 {
		t.Fatalf("Delete before the token left %q with parts %+v", h.c.Text(), h.c.draft.Parts)
	}
}
