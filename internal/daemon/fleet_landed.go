package daemon

import (
	"cmp"
	"context"
	"log"
	"maps"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// landTimeout bounds one landFleetTasks, which the stats loop waits for.
const landTimeout = 5 * time.Second

// landFleetTasks marks queued fleet tasks whose ticket has a newer commit on
// the default branch as landed: an orchestrator can do planned work itself or
// in its own subagents, and no tab ever takes the task off the queue then. The
// same goes for a task whose tab closed before its pull request merged.
func (d *Daemon) landFleetTasks(ctx context.Context) {
	if d.o.LandedTickets == nil {
		return
	}
	since := map[string]time.Time{} // repository -> its oldest queued task
	d.mu.Lock()
	for owner, p := range d.st.Fleet {
		var oldest time.Time
		for _, t := range p.Tasks {
			if from := d.landsAfter(t); !from.IsZero() && (oldest.IsZero() || from.Before(oldest)) {
				oldest = from
			}
		}
		if oldest.IsZero() {
			continue
		}
		for _, r := range d.fleetRepos(owner) {
			if at, ok := since[r]; !ok || oldest.Before(at) {
				since[r] = oldest
			}
		}
	}
	d.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, landTimeout)
	defer cancel()
	landed := map[string]map[string]time.Time{}
	for r, at := range since {
		if ctx.Err() != nil {
			break
		}
		got, err := d.o.LandedTickets(ctx, r, at)
		if err != nil {
			log.Printf("fleet: landed tickets in %s: %v", r, err)
			continue
		}
		landed[r] = got
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	fleet := maps.Clone(d.st.Fleet) // replaced whole: snapshots share the old map
	changed := false
	for owner := range d.st.Fleet {
		p := d.st.Fleet[owner].Clone()
		repos := d.fleetRepos(owner) // again: the plan may have changed while git ran
		for i := range p.Tasks {
			t := &p.Tasks[i]
			for _, r := range repos {
				if from, at := d.landsAfter(*t), landed[r][t.Ticket]; !from.IsZero() && at.After(from) {
					t.Landed, changed = at, true
				}
			}
		}
		fleet[owner] = p
	}
	if changed {
		d.st.Fleet = fleet
		d.changed()
	}
}

// landsAfter is when t's work began, for a task only git can tell is finished:
// it has a ticket, and no tab or one that closed too early. Zero for any
// other. Callers hold d.mu.
func (d *Daemon) landsAfter(t model.FleetTask) time.Time {
	if t.Ticket == "" || !t.Landed.IsZero() {
		return time.Time{}
	}
	if t.Workspace == "" {
		return t.QueuedAt
	}
	i := slices.IndexFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.Tab.ID == t.Workspace })
	if i < 0 || d.workspace(t.Workspace) != nil {
		return time.Time{}
	}
	c := d.st.Closed[i]
	if c.End.State == "" || c.End.Finished() {
		return time.Time{}
	}
	return cmp.Or(t.QueuedAt, c.Tab.Lane.Start, c.End.At)
}

// fleetRepos are the repositories owner's plan is about: its tab's, and
// those of the tabs that ran its tasks; none once its tab has closed.
// Callers hold d.mu.
func (d *Daemon) fleetRepos(owner string) []string {
	o := d.workspace(owner)
	if o == nil {
		return nil
	}
	roots := []string{o.RepoRoot}
	for _, t := range d.st.Fleet[owner].Tasks {
		if t.Workspace == "" {
			continue
		}
		if w := d.workspace(t.Workspace); w != nil {
			roots = append(roots, w.RepoRoot)
		} else if i := slices.IndexFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.Tab.ID == t.Workspace }); i >= 0 {
			roots = append(roots, d.st.Closed[i].Tab.RepoRoot)
		}
	}
	slices.Sort(roots)
	return slices.DeleteFunc(slices.Compact(roots), func(r string) bool { return r == "" })
}
