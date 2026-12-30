package mobile

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
)

// A held control goes in and comes back out after the finger lifts.
func TestPressDepth(t *testing.T) {
	var r input.Router
	var c widget.Clickable
	now := time.Unix(100, 0)
	frame := func(after time.Duration) float32 {
		now = now.Add(after)
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Now: now, Source: r.Source(), Constraints: layout.Exact(image.Pt(50, 50))}
		var k float32
		c.Layout(gtx, func(gtx C) D { k = pressDepth(gtx, &c); return D{Size: image.Pt(50, 50)} })
		r.Frame(&ops)
		return k
	}
	frame(0)
	at := f32.Pt(20, 20)
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, Position: at})
	frame(0)
	if k := frame(100 * time.Millisecond); k != 1 {
		t.Errorf("held for 100ms: %v, want 1", k)
	}
	r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Touch, Position: at})
	frame(0)
	if k := frame(30 * time.Millisecond); k <= 0 || k >= 1 {
		t.Errorf("30ms after lifting: %v, want between 0 and 1", k)
	}
	if k := frame(200 * time.Millisecond); k != 0 {
		t.Errorf("after lifting: %v, want 0", k)
	}
}
