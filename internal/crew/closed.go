package crew

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// ClosedWorkers are parent's workers whose tab closed, newest first: those
// that finished today, and the planned ones that closed before they finished.
// The second kind is queued work again, and stays past today while another
// queued task waits for it.
func ClosedWorkers(st *model.State, parent string, now time.Time) []Worker {
	tasks := st.Fleet[parent].Tasks
	waited := map[string]bool{}
	for _, t := range tasks {
		if t.Queued() {
			for _, w := range t.WaitsFor {
				waited[w.Task] = true
			}
		}
	}
	var out []Worker
	seen := map[string]bool{}
	for _, c := range slices.Backward(st.Closed) {
		id := c.Tab.ID
		var task model.FleetTask
		if i := slices.IndexFunc(tasks, func(t model.FleetTask) bool { return t.Workspace == id }); i >= 0 {
			task = tasks[i]
		}
		if c.End.State == "" || c.Tab.Parent != parent && task.ID == "" || seen[id] || st.Workspace(id) != nil {
			continue
		}
		seen[id] = true
		name := cmp.Or(c.Tab.Label, c.Tab.Name)
		if c.Tab.NameSet {
			name = c.Tab.Name
		}
		w := Worker{
			Worker:     model.Worker{ID: id, Name: name, Group: model.WorkDone},
			Title:      cmp.Or(task.Title, c.Tab.FleetMeta.Title, name),
			Ticket:     st.Ticket(c.Tab),
			Agent:      c.Tab.Lane.Agent,
			Face:       c.Tab.Lane.Face,
			Provider:   c.Pane.Provider,
			Model:      cmp.Or(c.Tab.Lane.Model, c.Pane.Model),
			Effort:     cmp.Or(c.Tab.Lane.Effort, c.Pane.Effort),
			Driver:     c.Tab.Lane.Driver,
			State:      c.End.State,
			StateSince: c.End.At,
			TabClosed:  true,
		}
		if c.PR > 0 {
			w.PR = &model.PR{Number: c.PR}
		}
		if !task.Landed.IsZero() {
			w.State, w.StateSince = model.LaneMerged, task.Landed
		}
		if w.State == model.LaneDone || w.State == model.LaneMerged {
			if LandedToday(Item{Worker: &w}, now) {
				out = append(out, w)
			}
			continue
		}
		if task.ID == "" || !waited[task.ID] && !sameDay(c.ClosedAt, now) {
			continue
		}
		w.QueuedTask, w.Ended = true, endedText(w.State, c.PR)
		w.State, w.StateSince = "", c.ClosedAt
		out = append(out, w)
	}
	return out
}

// endedText says how far a worker was when its tab closed in st.
func endedText(st model.LaneState, pr int) string {
	switch st {
	case model.LaneNeedsYou:
		return "blocked"
	case model.LaneFailed:
		return "failed"
	case model.LanePROpen, model.LaneCI:
		if pr > 0 {
			return fmt.Sprintf("PR #%d open", pr)
		}
		return "PR open"
	}
	return "not finished"
}
