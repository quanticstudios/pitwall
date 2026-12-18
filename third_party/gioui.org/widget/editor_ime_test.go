package widget

import (
	"image"
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
)

// pitwall: Enter while an input method composes commits the composition;
// it must not submit the unfinished text.
func TestEditorIMEEnterDoesNotSubmit(t *testing.T) {
	var r input.Router
	var ops op.Ops
	e := &Editor{Submit: true}
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(200, 50))}
	update := func() (submits int) {
		for {
			ev, ok := e.Update(gtx)
			if !ok {
				return submits
			}
			if _, ok := ev.(SubmitEvent); ok {
				submits++
			}
		}
	}
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	frame := func() int {
		ops.Reset()
		n := update()
		e.Layout(gtx, sh, font.Font{}, 10, op.CallOp{}, op.CallOp{})
		r.Frame(&ops)
		return n
	}
	frame()
	gtx.Execute(key.FocusCmd{Tag: e})
	frame()
	e.SetText("にほ")
	r.Queue(key.CompositionEvent{Start: 0, End: 2})
	frame()
	if !e.Composing() {
		t.Fatal("Composing is false while the input method composes")
	}
	r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	if n := frame(); n != 0 {
		t.Fatal("Enter while composing submitted")
	}
	r.Queue(key.CompositionEvent{Start: -1, End: -1})
	frame()
	if e.Composing() {
		t.Fatal("Composing is true after the composition ended")
	}
	r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	if n := frame(); n != 1 {
		t.Fatalf("Enter after the composition submitted %d times, want 1", n)
	}
}
