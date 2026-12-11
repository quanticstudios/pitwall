package daemon

import (
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// maxWorkerHistory bounds one worker tab's recorded lane state transitions.
// When exceeded, the initial start event is kept alongside the newest entries.
const maxWorkerHistory = 128

// recordWorkerHistory records any lane-state transition for every live worker
// tab and prunes history for tabs that closed. Callers hold d.mu.
func (d *Daemon) recordWorkerHistory(now time.Time) {
	var workers []model.Workspace
	for _, w := range d.st.Workspaces {
		if w.Parent != "" {
			workers = append(workers, w)
		} else if _, _, ok := d.st.FleetTaskOf(w.ID); ok {
			workers = append(workers, w)
		}
	}
	if len(workers) == 0 {
		d.st.WorkerHistory = nil
		return
	}
	st := d.st
	st.Activities = d.attended()
	live := make(map[string]bool, len(workers))
	for _, w := range workers {
		live[w.ID] = true
		cur := st.WorkerLaneState(w)
		hist := d.st.WorkerHistory[w.ID]
		if len(hist) > 0 && hist[len(hist)-1].State == cur {
			continue
		}
		at := now
		if len(hist) == 0 && !w.Lane.Start.IsZero() && w.Lane.Start.Before(now) {
			at = w.Lane.Start
		}
		if cur == model.LaneMerged {
			if pr, ok := st.PRs[w.ID]; ok && !pr.MergedAt.IsZero() {
				at = pr.MergedAt
				if len(hist) > 0 && at.Before(hist[len(hist)-1].At) {
					at = hist[len(hist)-1].At
				}
			}
		}
		if d.st.WorkerHistory == nil {
			d.st.WorkerHistory = map[string][]model.WorkerEvent{}
		}
		// Replace the slice rather than mutating in place: snapshots hold the old one.
		next := append(slices.Clone(hist), model.WorkerEvent{State: cur, At: at})
		if len(next) > maxWorkerHistory {
			trimmed := make([]model.WorkerEvent, maxWorkerHistory)
			trimmed[0] = next[0]
			copy(trimmed[1:], next[len(next)-(maxWorkerHistory-1):])
			next = trimmed
		}
		d.st.WorkerHistory[w.ID] = next
	}
	for id := range d.st.WorkerHistory {
		if !live[id] {
			delete(d.st.WorkerHistory, id)
		}
	}
}
