package mobile

import (
	"testing"
	"time"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	uifleet "github.com/quanticstudios/pitwall/internal/ui/fleet"
)

var fleetNow = time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)

// fakeSnaps is the desktop's fake fleet as machine m1's stream sends it:
// ids with the machine in front, as the phone client namespaces them.
func fakeSnaps(now time.Time) map[string][]graph.Snapshot {
	g := uifleet.Fake(now).Graph
	ns := func(id string) string { return phone.NS("m1", id) }
	for i := range g.Orchestrators {
		g.Orchestrators[i].ID = ns(g.Orchestrators[i].ID)
	}
	for _, l := range g.Lanes() {
		l.ID, l.Owner = ns(l.ID), ns(l.Owner)
		if l.Workspace != "" {
			l.Workspace = ns(l.Workspace)
		}
	}
	return map[string][]graph.Snapshot{"m1": {{Session: &graph.SessionRef{ID: ns("s1"), Name: "main"}, Graph: g}}}
}

func TestFleetMeter(t *testing.T) {
	snaps := fakeSnaps(fleetNow)
	w3 := findLane(snaps, "m1/w3")
	if m, over := fleetMeter(w3, fleetNow); m != "38/30m" || !over {
		t.Fatalf("w3 meter = %q over=%v, want 38/30m over", m, over)
	}
	run := &graph.Lane{Start: fleetNow.Add(-29 * time.Minute), Timebox: 30 * time.Minute, State: model.LaneWorking, Elapsed: 29 * time.Minute}
	later := fleetNow.Add(2 * time.Minute)
	if m, over := fleetMeter(run, later); m != "31/30m" || !over {
		t.Errorf("running meter = %q %v, want 31/30m over", m, over)
	}
	if b := crewBadges(run, later); b.meter != "31/30m" || !b.over {
		t.Errorf("running Crew badge = %+v, want 31/30m over", b)
	}
	run.State = model.LaneDone
	if m, over := fleetMeter(run, later); m != "29/30m" || over {
		t.Errorf("finished meter = %q %v, want recorded 29/30m", m, over)
	}
	q1 := findLane(snaps, "m1/orch/q1")
	if q1 == nil || !q1.Queued {
		t.Fatal("queued lane not found")
	}
	if m, _ := fleetMeter(q1, fleetNow); m != "" {
		t.Fatalf("queued meter = %q, want none", m)
	}
}

func TestCrewSheetFleetBadges(t *testing.T) {
	w3 := findLane(fakeSnaps(fleetNow), "m1/w3")
	b := crewBadges(w3, fleetNow)
	if b.driver != "Sonnet 5.6" || b.meter != "38/30m" || !b.over {
		t.Fatalf("badges = %+v", b)
	}
	if crewBadges(nil, fleetNow) != (laneBadges{}) {
		t.Fatal("a worker outside a fleet got badges")
	}
}
