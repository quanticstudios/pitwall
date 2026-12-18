package chatin

import (
	"testing"

	"gioui.org/io/key"
)

// TestIMEKeepsKeys: while an input method composes in the box, Enter,
// Tab and the arrows are the input method's: Enter sends nothing and
// picks no mention; once the composition ends they work again.
func TestIMEKeepsKeys(t *testing.T) {
	h := newHarness(t)
	h.paths = []string{"main.go"}
	h.typ("look at @ma")
	if !h.c.mention.open() {
		t.Fatal("the mention popover did not open")
	}
	h.r.Queue(key.CompositionEvent{Start: 9, End: 11})
	h.frame()
	h.frame() // the keys follow the frame before's filters
	for _, k := range []key.Name{key.NameReturn, key.NameTab, key.NameDownArrow, key.NameUpArrow} {
		if m := h.press(k, 0); len(m) != 0 {
			t.Fatalf("%s while composing sent %+v", k, m)
		}
		if h.c.Text() != "look at @ma" {
			t.Fatalf("%s while composing changed the box to %q", k, h.c.Text())
		}
	}
	h.r.Queue(key.CompositionEvent{Start: -1, End: -1})
	h.frame()
	h.frame()
	h.press(key.NameReturn, 0)
	if h.c.Text() != "look at @main.go " {
		t.Fatalf("Enter after the composition: %q, want the mention picked", h.c.Text())
	}
}
