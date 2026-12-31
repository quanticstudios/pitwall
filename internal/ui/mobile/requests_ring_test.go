package mobile

import (
	"image/color"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

// Only an agent that waits on you has a ring, and asking and stopped differ.
func TestStateRing(t *testing.T) {
	th := Theme()
	dashes := func(state string, online bool) int {
		_, n, _ := ringShape(th, remote.Tab{Item: remote.Item{Pane: "p", State: state}}, online)
		return n
	}
	for _, state := range []string{"working", "completed", "parked", ""} {
		if n := dashes(state, true); n != 0 {
			t.Errorf("%q has a ring of %d dashes", state, n)
		}
	}
	asks, stopped := dashes("awaiting-input", true), dashes("error", true)
	if asks == 0 || stopped == 0 || asks == stopped {
		t.Errorf("asking has %d dashes and stopped %d, want two rings that differ", asks, stopped)
	}
	if dashes("error", false) != 0 {
		t.Error("an offline machine's agent has a ring")
	}
}

// The dot pulses for a while, then rests, and rests with reduced motion.
func TestWorkingDot(t *testing.T) {
	defer anim.SetReduced(anim.Reduced())
	from := time.Unix(100, 0)
	wakes := func(after time.Duration) bool {
		var r input.Router
		var ops op.Ops
		workingDot(layout.Context{Ops: &ops, Source: r.Source(), Now: from.Add(after)}, color.NRGBA{A: 255}, from)
		r.Frame(&ops)
		_, wakes := r.WakeupTime()
		return wakes
	}
	anim.SetReduced(false)
	if !wakes(0) || !wakes(pulseFor-1) || wakes(pulseFor) {
		t.Error("want frames until pulseFor and none after")
	}
	anim.SetReduced(true)
	if wakes(0) {
		t.Error("the dot pulses with reduced motion")
	}
}
