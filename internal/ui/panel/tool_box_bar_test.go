package panel

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestMonoBoxBarDrags: a box wider than its column scrolls sideways when
// its bar is dragged, to the far end and back, and when the wheel turns
// sideways over the bar.
func TestMonoBoxBarDrags(t *testing.T) {
	var tr Transcript
	tr.init()
	d := &cdraw{t: &tr, th: theme.Dark(), s: &session.Snapshot{}}
	b := monoBox{id: "out", lines: []monoLine{{text: strings.Repeat("wide ", 200)}, {text: "short"}}}
	var r input.Router
	var ops op.Ops
	var dims layout.Dimensions
	frame := func(evs ...pointer.Event) {
		for _, e := range evs {
			r.Queue(e)
		}
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(400, 600)}, Now: time.Now()}
		dims = d.box(gtx, b)
		r.Frame(&ops)
	}
	frame()
	frame()
	y := float32(dims.Size.Y - 3)
	// A sideways wheel over the bar's strip scrolls the box as it does
	// over the text.
	frame(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(200, y), Scroll: f32.Pt(300, 0)})
	frame()
	if got := tr.tool.offs["out"]; got == 0 {
		t.Fatal("a sideways wheel over the bar left the box unscrolled")
	}
	frame(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(200, y), Scroll: f32.Pt(-3000, 0)})
	frame()
	frame(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(20, y)})
	frame(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(399, y)})
	far := tr.tool.offs["out"]
	if far < 1000 {
		t.Fatalf("dragged the bar to the right end: offset %d", far)
	}
	frame(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(0, y)})
	frame(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(0, y)})
	if got := tr.tool.offs["out"]; got != 0 {
		t.Fatalf("dragged the bar back to the left end: offset %d", got)
	}
}
