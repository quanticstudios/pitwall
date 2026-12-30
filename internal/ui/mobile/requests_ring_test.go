package mobile

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

// Each state has its own ring, and only a working agent's asks for frames,
// for a while.
func TestStateRing(t *testing.T) {
	defer anim.SetReduced(anim.Reduced())
	th := Theme()
	spin := time.Unix(100, 0)
	draw := func(tab remote.Tab, online bool) bool {
		var r input.Router
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: time.Unix(100, 0), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
		if d := stateRing(gtx, th, tab, online, spin, func(C) D { return D{Size: image.Pt(28, 28)} }); d.Size != image.Pt(40, 40) {
			t.Errorf("size %v, want 40x40", d.Size)
		}
		r.Frame(&ops)
		_, wakes := r.WakeupTime()
		return wakes
	}
	seen := map[int]string{}
	for _, state := range []string{"working", "awaiting-input", "error", "completed"} {
		tab := remote.Tab{Item: remote.Item{Pane: "p", State: state}}
		_, dashes, _, _ := ringShape(th, tab, true)
		if other, ok := seen[dashes]; ok {
			t.Errorf("%s and %s share a shape", state, other)
		}
		seen[dashes] = state
		anim.SetReduced(false)
		if got := draw(tab, true); got != (state == "working") {
			t.Errorf("%s asks for frames: %v", state, got)
		}
		if draw(tab, false) {
			t.Errorf("%s offline asks for frames", state)
		}
		anim.SetReduced(true)
		if draw(tab, true) {
			t.Errorf("%s asks for frames with reduced motion", state)
		}
	}
	anim.SetReduced(false)
	spin = spin.Add(-ringSpins * time.Second)
	if draw(remote.Tab{Item: remote.Item{Pane: "p", State: "working"}}, true) {
		t.Error("a working ring turns for ever")
	}
	idle, _, _, _ := ringShape(th, remote.Tab{}, true)
	off, _, _, _ := ringShape(th, remote.Tab{Item: remote.Item{State: "working"}}, false)
	if idle != off || idle == th.Green {
		t.Errorf("idle ring %v, offline ring %v, want one faint color", idle, off)
	}
}
