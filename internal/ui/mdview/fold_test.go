package mdview

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// click presses and releases the primary button at p.
func click(r *input.Router, p f32.Point) {
	r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
	)
}

// TestFoldToggle: a closed <details> shows only its summary, a click on
// the summary opens it, a second closes it, and a nested fold stays shut
// while its parent is shut even when it starts open.
func TestFoldToggle(t *testing.T) {
	src := "<details>\n<summary>Outer</summary>\n\nbody\n\n<details open><summary>Inner</summary>\n\ndeep\n\n</details>\n\n</details>\n\nafter\n"
	th := theme.Dark()
	var d Doc
	d.Set(Parse([]byte(src)))
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(600, 1<<20)}, Source: r.Source()}
	frame := func() int {
		ops.Reset()
		h := d.Layout(gtx, th).Size.Y
		r.Frame(&ops)
		return h
	}
	shown := func() (out []string) {
		for i := range d.blocks {
			if d.Shown(i) {
				out = append(out, plain(d.blocks[i].Spans))
			}
		}
		return out
	}
	closed := frame()
	if got := shown(); len(got) != 2 || got[0] != "Outer" || got[1] != "after" {
		t.Fatalf("closed shows %q", got)
	}
	click(&r, f32.Pt(20, 8))
	frame()
	opened := frame()
	if got := shown(); len(got) != 5 {
		t.Fatalf("opened shows %q", got)
	}
	if opened <= closed {
		t.Errorf("opening did not grow the doc: %d then %d", closed, opened)
	}
	click(&r, f32.Pt(20, 8))
	frame()
	if again := frame(); again != closed {
		t.Errorf("closing again: height %d, want %d", again, closed)
	}
}
