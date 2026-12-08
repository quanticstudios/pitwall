package fleet

import (
	"math"
	"testing"
	"time"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

func TestBreathAlpha(t *testing.T) {
	prev := anim.Reduced()
	t.Cleanup(func() { anim.SetReduced(prev) })
	anim.SetReduced(false)
	low := time.UnixMilli(1_800_000_000_000 / breathPeriod.Milliseconds() * breathPeriod.Milliseconds())
	for _, tc := range []struct {
		at   time.Duration
		want float64
	}{
		{0, 0.12},
		{99 * time.Millisecond, 0.12}, // t rounds down to 100 ms
		{breathPeriod / 4, 0.335},
		{breathPeriod / 2, 0.55},
		{breathPeriod/2 + 50*time.Millisecond, 0.55},
		{breathPeriod, 0.12},
	} {
		if got := BreathAlpha(low.Add(tc.at)); math.Abs(float64(got)-tc.want) > 0.001 {
			t.Errorf("alpha at %v = %v, want %v", tc.at, got, tc.want)
		}
	}
	// Every 100 ms step moves the alpha by at most 0.43 × π / 24.
	for at := time.Duration(0); at < breathPeriod; at += BreathTick {
		if d := math.Abs(float64(BreathAlpha(low.Add(at+BreathTick)) - BreathAlpha(low.Add(at)))); d > 0.43*math.Pi/24+1e-6 {
			t.Errorf("step at %v moves %v", at, d)
		}
	}
	anim.SetReduced(true)
	if got := BreathAlpha(low.Add(breathPeriod / 2)); got != BreathStill {
		t.Errorf("reduce_motion alpha %v, want %v", got, BreathStill)
	}
}

func TestNextBreath(t *testing.T) {
	at := time.Date(2026, 12, 8, 14, 40, 0, 0, time.UTC)
	for _, tc := range []struct{ now, want time.Duration }{
		{0, 100 * time.Millisecond},
		{time.Millisecond, 100 * time.Millisecond},
		{99 * time.Millisecond, 100 * time.Millisecond},
		{100 * time.Millisecond, 200 * time.Millisecond},
	} {
		if got := nextBreath(at.Add(tc.now)); !got.Equal(at.Add(tc.want)) {
			t.Errorf("nextBreath(+%v) = +%v, want +%v", tc.now, got.Sub(at), tc.want)
		}
	}
}

// breathFleet is one working lane at the top and n idle lanes under it.
func breathFleet(now time.Time, n int, working bool) Frame {
	st := model.LaneIdle
	if working {
		st = model.LaneWorking
	}
	lanes := []*graph.Lane{fakeLane{"w", "ENG-1", "At the top", "eng-1", model.ProviderClaude, "claude-opus-5-5", "", st, graph.StageWorking, 0, 10 * time.Minute, 10 * time.Minute, time.Hour, 0, 0}.lane(now)}
	for i := range n {
		id := "i" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		lanes = append(lanes, fakeLane{id, "", "Idle " + id, "eng-" + id, model.ProviderClaude, "claude-opus-5-5", "", model.LaneIdle, graph.StageWorking, 0, 10 * time.Minute, 10 * time.Minute, time.Hour, 0, 0}.lane(now))
	}
	g := graph.Graph{
		Orchestrators: []graph.Orchestrator{{ID: FakeOrchestrator, Name: "orchestrator", Provider: model.ProviderClaude}},
		Repos:         []graph.Repo{{Root: "/r", Base: "main", Groups: []graph.Group{{Name: graph.OwnGroup, Lanes: lanes}}}},
	}
	return Frame{Graph: g, Now: now}
}

// breathWake reports whether the frame just drawn asked for a frame within
// a breath, and when.
func breathWake(h *harness) (time.Time, bool) {
	wake, ok := h.r.WakeupTime()
	return wake, ok && wake.Sub(h.now) <= BreathTick
}

// TestBreathOnlyWhenAMarkerShows checks that the view schedules the
// breath's 100 ms frames only while a working marker shows: none when it
// is scrolled away, when no lane works, or under reduce_motion.
func TestBreathOnlyWhenAMarkerShows(t *testing.T) {
	prev := anim.Reduced()
	t.Cleanup(func() { anim.SetReduced(prev) })
	anim.SetReduced(false)

	h := newHarness(breathFleet(shotNow, 30, true))
	h.size.Y = 400
	h.frame(0)
	if wake, ok := breathWake(h); !ok || !wake.Equal(nextBreath(h.now)) {
		t.Fatalf("working marker in view: wakeup %v %v, want the next breath %v", wake, ok, nextBreath(h.now))
	}
	h.v.scroll = 1 << 20
	h.frame(time.Millisecond)
	if h.v.scroll < 200 {
		t.Fatalf("scrolled only %v dp", h.v.scroll)
	}
	if wake, ok := breathWake(h); ok {
		t.Errorf("working marker scrolled away: wakeup in %v", wake.Sub(h.now))
	}
	h.v.scroll = 0
	h.frame(time.Millisecond)
	if _, ok := breathWake(h); !ok {
		t.Error("scrolled back: no breath")
	}

	idle := newHarness(breathFleet(shotNow, 3, false))
	idle.frame(0)
	if wake, ok := breathWake(idle); ok {
		t.Errorf("no lane working: wakeup in %v", wake.Sub(idle.now))
	}

	anim.SetReduced(true)
	still := newHarness(breathFleet(shotNow, 3, true))
	still.frame(0)
	if wake, ok := breathWake(still); ok {
		t.Errorf("reduce_motion: wakeup in %v", wake.Sub(still.now))
	}
}
