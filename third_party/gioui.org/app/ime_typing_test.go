// SPDX-License-Identifier: Unlicense OR MIT

package app

import (
	"image"
	"math/rand"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/font/gofont"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
)

// keyboardDriver answers editor changes as os_android.go does, and counts
// the ones that take the composing word from the keyboard.
type keyboardDriver struct {
	driver
	w    *Window
	lost int
}

func (d *keyboardDriver) EditorStateChanged(old, new editorState) {
	if old.Snippet != new.Snippet && !onlyWider(old, new) || old.Selection.Range != new.Selection.Range {
		d.lost++
	}
}
func (d *keyboardDriver) ProcessEvent(e event.Event) { d.w.processEvent(e) }
func (d *keyboardDriver) ShowTextInput(bool)         {}
func (d *keyboardDriver) SetInputHint(key.InputHint) {}
func (d *keyboardDriver) SetCursor(pointer.Cursor)   {}
func (d *keyboardDriver) SetAnimating(bool)          {}
func (d *keyboardDriver) Invalidate()                {}

// TestTypingKeepsTheComposingWord types with a keyboard that composes words
// and looks at the text round the cursor, from the middle of a message, while
// a drag elsewhere defers some of its edits by a frame.
func TestTypingKeepsTheComposingWord(t *testing.T) {
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Regular()))
	for seed := range int64(12) {
		rng := rand.New(rand.NewSource(seed))
		w := new(Window)
		d := &keyboardDriver{w: w}
		w.driver = d
		kb := &callbacks{w}
		ed := new(widget.Editor)
		draft := []rune(strings.Repeat("one two three four five six\nseven eight nine\n\nten eleven ", 90))
		at := 2200 + rng.Intn(500) // past what the editor offers the keyboard unasked
		ed.SetText(string(draft))
		ed.SetCaret(at, at)

		ops := new(op.Ops)
		now := time.Unix(0, 0)
		focus := true
		under, over := new(int), new(int)
		frame := func(grab bool) {
			now = now.Add(16 * time.Millisecond)
			ops.Reset()
			gtx := layout.Context{Ops: ops, Now: now, Source: w.queue.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(200, 130)}}
			if focus {
				gtx.Execute(key.FocusCmd{Tag: ed})
				focus = false
			}
			cl := clip.Rect(image.Rect(0, 200, 50, 250)).Push(ops)
			event.Op(ops, under)
			event.Op(ops, over)
			cl.Pop()
			for _, tag := range []event.Tag{under, over} {
				for {
					if _, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press | pointer.Release | pointer.Cancel}); !ok {
						break
					}
				}
			}
			if grab {
				gtx.Execute(pointer.GrabCmd{Tag: over, ID: 1})
			}
			m := op.Record(ops)
			paint.ColorOp{}.Add(ops)
			c := m.Stop()
			ed.Layout(gtx, shaper, gofont.Regular()[0].Font, 15, c, c)
			w.queue.Frame(ops)
			w.updateState()
		}
		for range 3 {
			frame(false)
		}
		kb.SetComposingRegion(key.Range{Start: -1, End: -1}) // as a new connection does
		d.lost = 0

		var word, typed string
		compose := func(s string) {
			r := imeRange(kb.EditorState())
			kb.EditorReplace(r, s)
			end := r.Start + utf8.RuneCountInString(s)
			kb.SetComposingRegion(key.Range{Start: r.Start, End: end})
			kb.SetEditorSelection(key.Range{Start: end, End: end})
		}
		for range 120 {
			grab := false
			switch x := rng.Intn(13); {
			case x < 8:
				c := string(rune('a' + rng.Intn(26)))
				word, typed = word+c, typed+c
				compose(word)
			case x < 10:
				sep := string(" \n"[rng.Intn(2)])
				typed += sep
				compose(word + sep)
				kb.SetComposingRegion(key.Range{Start: -1, End: -1})
				word = ""
			case x == 10 && word != "":
				word, typed = word[:len(word)-1], typed[:len(typed)-1]
				compose(word)
			case x == 11:
				s, n := kb.EditorState().Selection.Range, []int{16, 1024, 2100, 2400}[rng.Intn(4)]
				kb.SetEditorSnippet(key.Range{Start: max(0, s.Start-n), End: s.End + n})
			case x == 12:
				frame(false)
				d.ProcessEvent(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: f32.Pt(10, 210)})
				word, typed = word+"z", typed+"z"
				compose(word)
				grab = true
			}
			if grab || rng.Intn(3) == 0 {
				frame(grab)
			}
			if grab {
				d.ProcessEvent(pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 1, Position: f32.Pt(10, 210)})
			}
		}
		for range 3 {
			frame(false)
		}
		if got, want := ed.Text(), string(draft[:at])+typed+string(draft[at:]); got != want {
			t.Fatalf("seed %d: got %q, want %q", seed, got, want)
		}
		if d.lost > 0 {
			t.Fatalf("seed %d: the keyboard lost its word %d times", seed, d.lost)
		}
	}
}

// TestBackspaceKeepsTheKeyboard: Backspace and Enter arrive as keys, and
// only other changes of the text restart the keyboard.
func TestBackspaceKeepsTheKeyboard(t *testing.T) {
	state := func(text string, from, to int) (s editorState) {
		s.Snippet = key.Snippet{Range: key.Range{Start: 5, End: 5 + utf8.RuneCountInString(text)}, Text: text}
		s.Selection.Range = key.Range{Start: 5 + from, End: 5 + to}
		return s
	}
	for _, c := range []struct {
		name     string
		old, new editorState
		want     bool
	}{
		{"backspace", state("één twee", 3, 3), state("éé twee", 2, 2), true},
		{"backspace over a selection", state("één twee", 1, 4), state("étwee", 1, 1), true},
		{"enter", state("één twee", 3, 3), state("één\n twee", 4, 4), true},
		{"the message was sent", state("één twee", 8, 8), state("", 0, 0), false},
		{"another draft", state("één twee", 8, 8), state("iets", 4, 4), false},
		{"a word put in", state("één twee", 3, 3), state("één @app twee", 8, 8), false},
		{"a completion picked", state("/fl", 3, 3), state("/fleet ", 7, 7), false},
		{"text changed elsewhere", state("één twee", 3, 3), state("één drie", 2, 2), false},
	} {
		if got := atCaret(c.old, c.new) || onlyWider(c.old, c.new); got != c.want {
			t.Errorf("%s: kept %v, want %v", c.name, got, c.want)
		}
	}
}

// TestTheKeyboardSeesTheNewText: the frame after a change at the end of the
// text shows the input method all of it.
func TestTheKeyboardSeesTheNewText(t *testing.T) {
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Regular()))
	for _, c := range []struct {
		text, want string
		change     func(w *Window, ed *widget.Editor)
	}{
		{"abc", "abc\n", func(w *Window, _ *widget.Editor) {
			w.processEvent(key.Event{Name: key.NameReturn, State: key.Press})
		}},
		{"/re", "/release ", func(_ *Window, ed *widget.Editor) {
			ed.SetCaret(0, 3)
			ed.Insert("/release ")
		}},
	} {
		w := new(Window)
		w.driver = &keyboardDriver{w: w}
		ed := new(widget.Editor)
		ed.SetText(c.text)
		ed.SetCaret(ed.Len(), ed.Len())
		w.queue.Source().Execute(key.FocusCmd{Tag: ed})
		ops := new(op.Ops)
		for i := range 4 {
			if i == 3 {
				c.change(w, ed)
			}
			ops.Reset()
			gtx := layout.Context{Ops: ops, Source: w.queue.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(200, 130)}}
			ed.Layout(gtx, shaper, gofont.Regular()[0].Font, 15, op.CallOp{}, op.CallOp{})
			w.queue.Frame(ops)
			w.updateState()
		}
		if got := w.imeState.Snippet.Text; got != c.want {
			t.Errorf("%q: the keyboard sees %q, want %q", c.text, got, c.want)
		}
	}
}
