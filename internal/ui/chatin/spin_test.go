package chatin

import (
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The working spinner asks for the next frame, so it turns; under
// reduce_motion it draws still and asks for none.
func TestSpinRingAnimates(t *testing.T) {
	th := theme.Dark()
	frame := func() bool {
		var ops op.Ops
		var r input.Router
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: time.Unix(100, 3e8)}
		spinRing(gtx, 12, th.Border, th.Primary)
		r.Frame(&ops)
		_, ok := r.WakeupTime()
		return ok
	}
	if !frame() {
		t.Fatal("spinner asked for no next frame, so it never turns")
	}
	anim.SetReduced(true)
	defer anim.SetReduced(false)
	if frame() {
		t.Fatal("spinner keeps redrawing under reduce_motion")
	}
}
