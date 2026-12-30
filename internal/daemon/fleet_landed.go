package daemon

import (
	"context"
	"log"
	"maps"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// landFleetTasks marks queued fleet tasks whose ticket has a newer commit on
// the default branch as landed: an orchestrator can do planned work itself or
// in its own subagents, and no tab ever takes the task off the queue then. It
// looks in the repositories of the plan's tab and of the tabs that ran its
// tasks.
func (d *Daemon) landFleetTasks(ctx context.Context) {
	if d.o.LandedTickets == nil {
		return
	}
	since := map[string]time.Time{} // repository -> its oldest queued task
	repos := map[string][]string{}  // plan owner -> repositories
	d.mu.Lock()
	for owner, p := range d.st.Fleet {
		o := d.workspace(owner)
		if o == nil {
			continue
		}
		var oldest time.Time
		roots := []string{o.RepoRoot}
		for _, t := range p.Tasks {
			if t.Queued() && t.Ticket != "" && !t.QueuedAt.IsZero() && (oldest.IsZero() || t.QueuedAt.Before(oldest)) {
				oldest = t.QueuedAt
			}
			if w := d.workspace(t.Workspace); w != nil {
				roots = append(roots, w.RepoRoot)
			} else if i := slices.IndexFunc(d.st.Closed, func(c model.ClosedTab) bool { return t.Workspace != "" && c.Tab.ID == t.Workspace }); i >= 0 {
				roots = append(roots, d.st.Closed[i].Tab.RepoRoot)
			}
		}
		if oldest.IsZero() {
			continue
		}
		for _, r := range roots {
			if r == "" || slices.Contains(repos[owner], r) {
				continue
			}
			repos[owner] = append(repos[owner], r)
			if at, ok := since[r]; !ok || oldest.Before(at) {
				since[r] = oldest
			}
		}
	}
	d.mu.Unlock()

	landed := map[string]map[string]time.Time{}
	for r, at := range since {
		got, err := d.o.LandedTickets(ctx, r, at)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("fleet: landed tickets in %s: %v", r, err)
			continue
		}
		landed[r] = got
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	changed := false
	for owner, rs := range repos {
		p := d.st.Fleet[owner].Clone()
		mine := false
		for i := range p.Tasks {
			t := &p.Tasks[i]
			for _, r := range rs {
				if at := landed[r][t.Ticket]; t.Queued() && t.Ticket != "" && at.After(t.QueuedAt) {
					t.Landed, mine = at, true
				}
			}
		}
		if mine {
			m := maps.Clone(d.st.Fleet) // replaced whole: snapshots share the old map
			m[owner] = p
			d.st.Fleet, changed = m, true
		}
	}
	if changed {
		d.changed()
	}
}
