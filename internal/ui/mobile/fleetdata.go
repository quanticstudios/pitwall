package mobile

import (
	"strconv"
	"time"

	"gioui.org/op"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// A fleet worker's Crew lane shows its timebox meter from the machine's
// fleet snapshots; these read a lane out of them.

// fleetMinuteTick redraws at the next minute, when a meter moves on.
func fleetMinuteTick(gtx C, now time.Time) {
	gtx.Execute(op.InvalidateCmd{At: now.Truncate(time.Minute).Add(time.Minute)})
}

// fleetElapsed is how long l has run at now. The snapshot carries its
// start, so a running lane's time moves on between events; a done or
// merged one keeps the time to its last phase change.
func fleetElapsed(l *graph.Lane, now time.Time) time.Duration {
	if l.Queued || l.Start.IsZero() {
		return 0
	}
	if l.State == model.LaneDone || l.State == model.LaneMerged || l.Stage == graph.StageMerged {
		return l.Elapsed
	}
	return max(0, now.Sub(l.Start))
}

// fleetMeter is the timebox meter's text, "38/30m", and whether the lane
// is past its timebox; "" for a queued lane.
func fleetMeter(l *graph.Lane, now time.Time) (string, bool) {
	if l.Queued || l.Start.IsZero() {
		return "", false
	}
	e := fleetElapsed(l, now)
	s := strconv.Itoa(int(e.Minutes()))
	if l.Timebox <= 0 {
		return s + "m", false
	}
	return s + "/" + strconv.Itoa(int(l.Timebox.Minutes())) + "m", e > l.Timebox
}

// findLane is the lane with State id id in the machines' fleets.
func findLane(snaps map[string][]graph.Snapshot, id string) *graph.Lane {
	for _, ss := range snaps {
		for _, s := range ss {
			for _, r := range s.Graph.Repos {
				for _, g := range r.Groups {
					for _, l := range g.Lanes {
						if l.ID == id {
							return l
						}
					}
				}
			}
		}
	}
	return nil
}
