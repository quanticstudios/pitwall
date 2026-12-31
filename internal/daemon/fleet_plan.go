package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// setFleetPlan replaces orchestrator tab owner's plan with p. Tasks and
// stacks that p leaves without a tab or a polled PR keep the ones they had.
// An invalid plan changes nothing.
func (d *Daemon) setFleetPlan(owner string, p model.FleetPlan) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.workspace(owner) == nil {
		return fmt.Errorf("no tab %s", owner)
	}
	p = p.Clone()
	old := d.st.Fleet[owner]
	for i := range p.Tasks {
		p.Tasks[i].Landed = time.Time{} // the daemon's own, which putFleetPlan keeps
		if t := old.Task(p.Tasks[i].ID); t != nil {
			if p.Tasks[i].Workspace == "" {
				p.Tasks[i].Workspace = t.Workspace
			}
			if p.Tasks[i].QueuedAt.IsZero() {
				p.Tasks[i].QueuedAt = t.QueuedAt
			}
		}
	}
	for i := range p.Stacks {
		for _, o := range old.Stacks {
			if s := &p.Stacks[i]; o.Name == s.Name && o.Branch == s.Branch {
				s.Pull = o.Pull
			}
		}
	}
	return d.putFleetPlan(owner, p)
}

// patchFleetPlan applies patch to owner's plan, all of it or, when the
// result is invalid, none of it.
func (d *Daemon) patchFleetPlan(owner string, patch model.FleetPatch) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	old, ok := d.st.Fleet[owner]
	if !ok && d.workspace(owner) == nil && !slices.ContainsFunc(d.st.Closed, func(c model.ClosedTab) bool {
		return c.Tab.ID == owner && !c.Tab.Monitor
	}) {
		return fmt.Errorf("no tab %s", owner)
	}
	if err := patch.Validate(); err != nil {
		return err
	}
	patch.Tasks = slices.Clone(patch.Tasks)
	for i := range patch.Tasks {
		patch.Tasks[i].Landed = time.Time{} // as in setFleetPlan
	}
	return d.putFleetPlan(owner, old.Apply(patch))
}

// clearFleetPlan removes owner's plan.
func (d *Daemon) clearFleetPlan(owner string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dropFleetPlan(owner)
}

// takeFleetPlan merges the plan of closed tab old into the plan of tab id,
// which takes its workers over. id's own fields win for a task both have,
// but a task it only queued gets the worker old started on the same ticket.
// Plans that do not merge into a valid one stay as they are. Callers hold d.mu.
func (d *Daemon) takeFleetPlan(old, id string) {
	from, ok := d.st.Fleet[old]
	if !ok {
		return
	}
	from, p := from.Clone(), d.st.Fleet[id].Clone()
	for _, s := range from.Stacks {
		if !slices.ContainsFunc(p.Stacks, func(o model.FleetStack) bool { return o.Name == s.Name }) {
			p.Stacks = append(p.Stacks, s)
		}
	}
	for _, t := range from.Tasks {
		if mine := p.Task(t.ID); mine == nil {
			p.Tasks = append(p.Tasks, t)
		} else if mine.Queued() && mine.Ticket == t.Ticket { // the same id can be other work
			mine.Workspace, mine.QueuedAt, mine.Landed = t.Workspace, t.QueuedAt, t.Landed
		}
	}
	if p.Cast == nil {
		p.Cast = from.Cast
	}
	if err := p.Validate(); err != nil {
		log.Printf("fleet plan of closed tab %s not taken over by %s: %v", old, id, err)
		return
	}
	d.dropFleetPlan(old) // first: a tab runs a task of one plan, and its lane keeps the outcome
	if err := d.putFleetPlan(id, p); err != nil {
		log.Printf("fleet plan of closed tab %s not taken over by %s: %v", old, id, err)
	}
}

// mendFleetPlans gives each closed tab's plan to the open tab that adopted
// one of its workers: up to v0.6.8 an adopt left the plan behind, and the
// new tab's Crew kept started tasks as queued. Callers hold d.mu.
func (d *Daemon) mendFleetPlans() {
	for owner, p := range d.st.Fleet { // takeFleetPlan replaces the map, not its entries
		if d.workspace(owner) != nil {
			continue
		}
		for _, t := range p.Tasks {
			w := d.workspace(t.Workspace)
			if i := slices.IndexFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.Tab.ID == t.Workspace }); w == nil && i >= 0 {
				w = &d.st.Closed[i].Tab
			}
			if w != nil && !w.RemoteParent && w.Parent != owner && d.workspace(w.Parent) != nil {
				d.takeFleetPlan(owner, w.Parent)
				break
			}
		}
	}
}

// dropFleetPlan is clearFleetPlan with d.mu held.
func (d *Daemon) dropFleetPlan(owner string) {
	if _, ok := d.st.Fleet[owner]; !ok {
		return
	}
	for _, t := range d.st.Fleet[owner].Tasks {
		if l := d.taskLane(t.Workspace); l != nil {
			l.Outcome = t.Outcome
		}
	}
	m := maps.Clone(d.st.Fleet) // replaced whole: snapshots share the old map
	delete(m, owner)
	d.st.Fleet = m
	d.changed()
}

// taskLane is the lane of tab id, open or closed, which keeps the outcome
// of a task no plan has; nil for a tab with no record. Callers hold d.mu.
func (d *Daemon) taskLane(id string) *model.Lane {
	if w := d.workspace(id); w != nil {
		return &w.Lane
	}
	for i := range d.st.Closed {
		if c := &d.st.Closed[i]; id != "" && c.Tab.ID == id {
			return &c.Tab.Lane
		}
	}
	return nil
}

func (d *Daemon) chooseFleet(session, owner string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.st.Session(session)
	if s == nil {
		return fmt.Errorf("no session %s", session)
	}
	if w := d.workspace(owner); owner != "" && (w == nil || w.SessionID != session || w.Monitor) {
		return fmt.Errorf("no orchestrator tab %s in session %s", owner, session)
	}
	if s.FleetOwner != owner {
		s.FleetOwner = owner
		d.changed()
	}
	return nil
}

// attachFleetTask links tab ws to task in owner's plan. Linking it again is
// a no-op; a task another open tab runs, or a tab on another task, is an
// error.
func (d *Daemon) attachFleetTask(owner, task, ws string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.workspace(ws) == nil {
		return fmt.Errorf("no tab %s", ws)
	}
	return d.linkFleetTask(owner, task, ws)
}

// linkFleetTask is attachFleetTask with d.mu held.
func (d *Daemon) linkFleetTask(owner, task, ws string) error {
	if err := d.canLinkFleetTask(owner, task, ws); err != nil {
		return err
	}
	p := d.st.Fleet[owner].Clone()
	if t := p.Task(task); t.Workspace != ws {
		t.Workspace = ws
		return d.putFleetPlan(owner, p)
	}
	return nil
}

// fleetTaskOnBranch is the task in owner's plan that worker w takes up without
// naming it: the one on w's branch that no tab has run, or whose tab closed
// before it finished. "" for none. Callers hold d.mu.
func (d *Daemon) fleetTaskOnBranch(owner string, w model.Workspace) string {
	flat := func(s string) string { return strings.ReplaceAll(s, "/", "-") } // a worktree's branch can be its name flattened
	for _, t := range d.st.Fleet[owner].Tasks {
		if t.Branch == "" || w.Branch == "" || flat(t.Branch) != flat(w.Branch) || d.workspace(t.Workspace) != nil {
			continue
		}
		if slices.ContainsFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.Tab.ID == t.Workspace && c.End.Finished() }) {
			continue // a review or a follow-up of finished work
		}
		return t.ID
	}
	return ""
}

// canLinkFleetTask reports why tab ws cannot run task in owner's plan.
// Callers hold d.mu.
func (d *Daemon) canLinkFleetTask(owner, task, ws string) error {
	p, ok := d.st.Fleet[owner]
	if !ok {
		return fmt.Errorf("tab %s has no fleet plan", owner)
	}
	t := p.Task(task)
	if t == nil {
		return fmt.Errorf("no fleet task %q", task)
	}
	if t.Workspace != "" && t.Workspace != ws && d.workspace(t.Workspace) != nil {
		return fmt.Errorf("fleet task %q already runs in tab %s", task, t.Workspace)
	}
	return d.boundElsewhere(owner, task, ws)
}

// boundElsewhere reports tab ws running a fleet task other than task in
// owner's plan, in any plan: a tab runs one task. Callers hold d.mu.
func (d *Daemon) boundElsewhere(owner, task, ws string) error {
	for o, p := range d.st.Fleet {
		for _, t := range p.Tasks {
			if t.Workspace == ws && (o != owner || t.ID != task) {
				return fmt.Errorf("tab %s already runs fleet task %q", ws, t.ID)
			}
		}
	}
	return nil
}

// putFleetPlan validates p and makes it owner's plan. A tab that two tasks
// name, in p or in p and another plan, is an error. Callers hold d.mu.
func (d *Daemon) putFleetPlan(owner string, p model.FleetPlan) error {
	if err := p.Validate(); err != nil {
		return err
	}
	now := time.Now()
	old := d.st.Fleet[owner]
	for i := range p.Tasks {
		t := &p.Tasks[i]
		if previous := old.Task(t.ID); previous != nil {
			if previous.Ticket != t.Ticket { // other work: what landed before it was planned is not it
				t.QueuedAt, t.Landed = time.Time{}, time.Time{}
			} else if t.Landed.IsZero() {
				t.Landed = previous.Landed
			}
		}
		if t.Workspace != "" {
			t.Landed = time.Time{} // a tab does it again, and says itself how far it is
		}
		if t.Queued() && t.QueuedAt.IsZero() {
			t.QueuedAt = now
		}
	}
	bound := map[string]string{}
	for _, t := range p.Tasks {
		if t.Workspace == "" {
			continue
		}
		if other, ok := bound[t.Workspace]; ok {
			return fmt.Errorf("tab %s runs fleet tasks %q and %q", t.Workspace, other, t.ID)
		}
		bound[t.Workspace] = t.ID
	}
	for o, q := range d.st.Fleet {
		for _, t := range q.Tasks {
			if _, ok := bound[t.Workspace]; ok && o != owner {
				return fmt.Errorf("tab %s already runs fleet task %q of tab %s", t.Workspace, t.ID, o)
			}
		}
	}
	for _, t := range old.Tasks {
		if bound[t.Workspace] == "" {
			if l := d.taskLane(t.Workspace); l != nil && t.Outcome != nil {
				l.Outcome = t.Outcome
			}
		}
	}
	for i := range p.Tasks {
		t := &p.Tasks[i]
		t.Outcome = nil
		if previous := old.Task(t.ID); previous != nil {
			t.Outcome = previous.Outcome
		}
		if l := d.taskLane(t.Workspace); l != nil && t.Outcome == nil {
			t.Outcome, l.Outcome = l.Outcome, nil
		}
		// why: a start's --local must outlive its tab, and a plan can mark
		// work already running; an open worker never goes back to pushing.
		if l := d.taskLane(t.Workspace); l != nil && l.Local != t.Local && (t.Local || d.workspace(t.Workspace) != nil) {
			t.Local, l.Local = true, true
		}
	}
	m := maps.Clone(d.st.Fleet)
	if m == nil {
		m = map[string]model.FleetPlan{}
	}
	m[owner] = p
	d.st.Fleet = m
	d.changed()
	return nil
}

// localTask reports whether a plan's local-only task belongs to tab ws.
// Callers hold d.mu.
func (d *Daemon) localTask(ws string) bool {
	for _, p := range d.st.Fleet {
		if slices.ContainsFunc(p.Tasks, func(t model.FleetTask) bool { return t.Local && t.Workspace == ws }) {
			return true
		}
	}
	return false
}

// fleetTaskStart fills in m's plan owner, Local for a local-only task and,
// when it has none, its tab id from its Task, and checks the task can start. replay is true when the
// binding resolves to an open tab. Callers hold d.mu.
func (d *Daemon) fleetTaskStart(m *proto.NewWorkspace) (replay bool, err error) {
	if m.ParentTab == "" {
		if t := d.paneTab(m.ParentPane); t != nil {
			m.ParentTab = t.ID
		}
	}
	p := d.st.Fleet[m.ParentTab]
	t := p.Task(m.Task)
	if t != nil {
		m.Local = m.Local || t.Local
	}
	if t != nil && t.Workspace != "" {
		open := d.workspace(t.Workspace) != nil
		if !open && d.recordedTabStart(t.Workspace) {
			return false, control.ClosedFleetTask(m.Task)
		}
		if m.ID == "" || m.ID == t.Workspace {
			if open {
				return true, nil
			}
			return false, fmt.Errorf("fleet task %q is bound to missing tab %s", m.Task, t.Workspace)
		}
	}
	if m.ID == "" {
		m.ID = taskStartID(m.ParentTab, m.Task)
		// An unbound task can start again after its old worker closes.
		for d.workspace(m.ID) == nil && d.recordedTabStart(m.ID) {
			m.ID = taskStartID(m.ID, m.Task)
		}
	}
	return false, d.canLinkFleetTask(m.ParentTab, m.Task, m.ID)
}

func (d *Daemon) recordedTabStart(id string) bool {
	_, started := d.st.Starts[id]
	return started || slices.ContainsFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.Tab.ID == id })
}

// replayFleetTask links task in owner's plan to tab id, which an earlier
// start with the same id made, or reports why it cannot: a start that
// returns no error has its task linked. Callers hold d.mu.
func (d *Daemon) replayFleetTask(owner, task, id string) error {
	p := d.st.Fleet[owner]
	if t := p.Task(task); t != nil && t.Workspace == id {
		if d.workspace(id) == nil {
			return control.ClosedFleetTask(task)
		}
		return nil
	}
	if d.workspace(id) == nil {
		return fmt.Errorf("tab %s started without fleet task %q and is closed", id, task)
	}
	return d.linkFleetTask(owner, task, id)
}

// taskStartID derives a stable id from the plan owner or the previous start.
func taskStartID(seed, task string) string {
	sum := sha256.Sum256([]byte("fleet\x00" + seed + "\x00" + task))
	return hex.EncodeToString(sum[:8])
}

// repointFleet moves plans and task links from tab old to id, which
// reopened it. Callers hold d.mu.
func (d *Daemon) repointFleet(old, id string) {
	if old == id {
		return
	}
	for i := range d.st.Sessions {
		if s := &d.st.Sessions[i]; s.FleetOwner == old {
			s.FleetOwner = id
		}
	}
	if len(d.st.Fleet) == 0 {
		return
	}
	m := make(map[string]model.FleetPlan, len(d.st.Fleet))
	for owner, p := range d.st.Fleet {
		p = p.Clone()
		for i := range p.Tasks {
			if p.Tasks[i].Workspace == old {
				p.Tasks[i].Workspace = id
			}
		}
		if owner == old {
			owner = id
		}
		m[owner] = p
	}
	d.st.Fleet = m
}

// statsOnto is the branch tab w's diff stats count against: its pull
// request's base, else the branch its fleet task starts from, else ""
// for the default branch. Callers hold d.mu.
func (d *Daemon) statsOnto(w model.Workspace) string {
	if pr, ok := d.st.PRs[w.ID]; ok && pr.Base != "" {
		return pr.Base
	}
	_, t, _ := d.st.FleetTaskOf(w.ID)
	return t.Onto
}
