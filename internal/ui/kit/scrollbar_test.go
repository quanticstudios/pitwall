package kit

import (
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestScrollbarDrag: a view 100px tall over 400px of content. Pressing the
// track's foot scrolls to the end, dragging the thumb back up to the top
// scrolls to 0, and content that fits draws no bar and takes no press.
func TestScrollbarDrag(t *testing.T) {
	var s Scrollbar
	var r input.Router
	var ops op.Ops
	area := image.Rect(0, 0, 200, 100)
	off, total := 0, 400
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(area.Max)}
		off = s.Layout(gtx, theme.Dark(), area, total, off)
		r.Frame(&ops)
	}
	frame()
	r.Queue(pointer.Event{Kind: pointer.Press, Position: f32.Pt(195, 99), Buttons: pointer.ButtonPrimary, Source: pointer.Mouse})
	frame()
	if off != 300 {
		t.Fatalf("press at the foot: off %d, want 300", off)
	}
	r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(195, -50), Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: f32.Pt(195, -50), Source: pointer.Mouse})
	frame()
	if off != 0 {
		t.Fatalf("drag to the top: off %d, want 0", off)
	}
	total = 80
	r.Queue(pointer.Event{Kind: pointer.Press, Position: f32.Pt(195, 99), Buttons: pointer.ButtonPrimary, Source: pointer.Mouse})
	frame()
	if off != 0 {
		t.Fatalf("content that fits scrolled to %d", off)
	}
}

// TestScrollbarList: dragging the bar of a list of 50 rows 20px tall in
// 100px scrolls the list.
func TestScrollbarList(t *testing.T) {
	var s Scrollbar
	var l layout.List
	var r input.Router
	var ops op.Ops
	area := image.Rect(0, 0, 200, 100)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(area.Max)}
		l.Axis = layout.Vertical
		l.Layout(gtx, 50, func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(200, 20)}
		})
		s.List(gtx, theme.Dark(), area, &l, 50)
		r.Frame(&ops)
	}
	frame()
	r.Queue(pointer.Event{Kind: pointer.Press, Position: f32.Pt(195, 50), Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: f32.Pt(195, 50), Source: pointer.Mouse})
	frame()
	frame()
	if l.Position.First < 15 || l.Position.First > 30 {
		t.Fatalf("a press mid-track left the list at row %d, want about 22", l.Position.First)
	}
}
