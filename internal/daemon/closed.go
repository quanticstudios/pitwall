package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

// recordClosed adds tab w, which is closing, to State.Closed for tab search
// to reopen. gone are its panes already taken out of st.Panes. A chat tab has
// its own archive and a tab with no pane nothing to reopen. Callers hold d.mu.
func (d *Daemon) recordClosed(w model.Workspace, gone []model.Pane) {
	if w.Chat != "" {
		return
	}
	panes := slices.Clone(gone)
	for _, p := range d.st.Panes {
		if p.WorkspaceID == w.ID {
			panes = append(panes, d.liveCwd(p))
		}
	}
	panes = slices.DeleteFunc(panes, func(p model.Pane) bool { return p.ScrollbackFile != "" })
	if len(panes) == 0 {
		return
	}
	p := panes[0]
	if i := slices.IndexFunc(panes, store.Resumes); i >= 0 {
		p = panes[i]
	}
	// why: a helper split beside a worker outlives it over a fix round, and
	// the next one reads the worker's report, guard and account from here.
	if d.isWorker(w) {
		if own := d.workerPane(w); own.ID != "" {
			p = d.liveCwd(own)
		}
	}
	p.History = nil
	c := model.ClosedTab{ID: newID(), Pane: p, PR: d.st.PRs[w.ID].Number, ClosedAt: time.Now()}
	// The history, not the state now: the panes in gone took their activity along.
	if h := d.st.WorkerHistory[w.ID]; len(h) > 0 {
		c.End = h[len(h)-1]
	}
	w.Tabs, w.ActiveTab = nil, ""
	c.Tab = w
	d.keepWorkerResult(&c, panes)
	d.moveStageReplies(w.ID, c.ID)
	if s := d.st.Session(w.SessionID); s != nil {
		c.Session = s.Name
		c.Origin = s.Origin
	}
	if g := d.project(w.ProjectID); g != nil {
		c.Group = *g
	}
	c.Gone = !isDir(c.Folder())
	d.st.Closed = model.PruneClosed(append(d.st.Closed, c), c.ClosedAt)
	d.pruneWorkerReplies()
}

// liveCwd is p with the directory its process is in now, while its handle is
// still open. Callers hold d.mu.
func (d *Daemon) liveCwd(p model.Pane) model.Pane {
	if h := d.panes[p.ID]; h != nil && !p.Exited {
		if cwd := h.Cwd(); cwd != "" {
			p.Cwd = cwd
		}
	}
	return p
}

// closedTitle names closed tab w in an error: its name, else what it showed.
func closedTitle(w model.Workspace) string {
	if w.NameSet {
		return w.Name
	}
	return cmp.Or(w.Label, w.Name, filepath.Base(w.Path))
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// checkClosed works out which closed tabs' folders are gone, outside d.mu,
// and drops the records past PruneClosed's bounds.
func (d *Daemon) checkClosed() {
	d.mu.Lock()
	dirs := map[string]string{}
	for _, c := range d.st.Closed {
		dirs[c.ID] = c.Folder()
	}
	d.mu.Unlock()
	gone := map[string]bool{}
	for id, dir := range dirs {
		gone[id] = !isDir(dir)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	n := len(d.st.Closed)
	d.st.Closed = model.PruneClosed(d.st.Closed, time.Now())
	d.pruneWorkerReplies()
	moved := n != len(d.st.Closed)
	for i := range d.st.Closed {
		if c := &d.st.Closed[i]; c.Gone != gone[c.ID] && dirs[c.ID] != "" {
			c.Gone, moved = gone[c.ID], true
		}
	}
	if moved {
		d.changed()
	}
}

// reopenTab opens closed tab m.ID again; see proto.ReopenTab.
func (d *Daemon) reopenTab(ctx context.Context, m proto.ReopenTab) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.ID == m.ID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("no closed tab %s", m.ID)
	}
	c := d.st.Closed[i]
	d.mu.Unlock()
	dir := c.Folder()
	if m.AtRoot {
		dir = c.Root()
	}
	if dir == "" || !isDir(dir) {
		d.checkClosed()
		if m.AtRoot {
			return fmt.Errorf("the repository of %q is gone too", closedTitle(c.Tab))
		}
		return fmt.Errorf("%s is gone", dir)
	}
	// why: the tab keeps its own folder, the worktree root Archive removes,
	// and only the pane goes back to the subfolder it was in.
	path := dir
	if !m.AtRoot && isDir(c.Tab.Path) {
		path = c.Tab.Path
	}
	at := d.closedPlace(ctx, c, path)

	d.mu.Lock()
	defer d.mu.Unlock()
	if i = slices.IndexFunc(d.st.Closed, func(r model.ClosedTab) bool { return r.ID == m.ID }); i < 0 {
		return fmt.Errorf("no closed tab %s", m.ID) // reopened by another window meanwhile
	}
	w := d.closedWorkspace(c, at)
	p := c.Pane
	p.ID, p.WorkspaceID, p.Cwd = newID(), w.ID, dir
	p.Exited, p.ExitCode, p.ExitUnknown = false, 0, false
	agyRepair(&p)
	if !store.Resumes(p) {
		// why: a command that is not an agent's resume, such as gh pr merge,
		// must not run again; the tab comes back as a shell in its folder.
		p = model.Pane{ID: p.ID, WorkspaceID: w.ID, Cwd: dir, Env: p.Env}
	}
	w.Tabs = []model.Tab{{ID: newID(), Layout: &layout.Node{Pane: p.ID}}}
	w.ActiveTab = w.Tabs[0].ID
	d.st.Workspaces = append(d.st.Workspaces, w)
	d.st.Panes = append(d.st.Panes, p)
	if err := d.restorePane(p, nil); err != nil {
		d.st.Panes = d.st.Panes[:len(d.st.Panes)-1]
		d.st.Workspaces = d.st.Workspaces[:len(d.st.Workspaces)-1]
		d.endSession(w.SessionID)
		d.changed()
		return errors.Join(fmt.Errorf("reopen %q", closedTitle(c.Tab)), err)
	}
	d.st.Closed = slices.Delete(d.st.Closed, i, i+1)
	d.repoint(c.Tab.ID, w.ID)
	d.changed()
	if w.Branch != "" {
		go d.refreshStats(ctx, w.ID)
	}
	return nil
}

// closedPlace is the folder a closed tab opens in again and what git says
// of it, read outside d.mu.
type closedPlace struct {
	path, branch, root string
	worktree           bool // path is the tab's own worktree
	base, step         int  // the worktree's ports
}

func (d *Daemon) closedPlace(ctx context.Context, c model.ClosedTab, path string) closedPlace {
	at := closedPlace{path: path, root: d.repoRoot(ctx, path), worktree: c.Tab.WorktreeRoot != "" && path == c.Tab.Path}
	at.branch, _ = d.o.Branch(ctx, path)
	if at.worktree && d.o.Worktrees != nil {
		wt, _ := d.o.Worktrees(c.Tab.WorktreeRoot)
		at.base, at.step = wt.PortBase, wt.PortStep
	}
	return at
}

// closedWorkspace is closed tab c as it opens again at at, with no panes
// yet: in its session and group, off its lane but with its outcome, which
// a later fix round counts on from, and still local-only. Callers hold d.mu.
func (d *Daemon) closedWorkspace(c model.ClosedTab, at closedPlace) model.Workspace {
	w := c.Tab
	w.TaskRun = nil
	w.AutoMerge = model.AutoMerge{} // a reopened tab starts with it off
	w.ID, w.SessionID = c.ID, d.reopenSession(c)
	if w.ClientID {
		w.ID = c.Tab.ID
	}
	w.ProjectID = d.reopenGroup(c, w.SessionID)
	if at.path != c.Tab.Path {
		w.Trust, w.TrustLost = nil, "" // trust is for the folder it was given in (B2)
	}
	w.Path, w.Branch, w.RepoRoot = at.path, at.branch, at.root
	w.Detached, w.Pinned, w.Chat, w.Status, w.Lane = false, false, "", "", model.Lane{Outcome: w.Lane.Outcome, Local: w.Lane.Local || d.localTask(c.Tab.ID)}
	w.Settled, w.SnoozedUntil, w.SnoozedAt = time.Time{}, time.Time{}, time.Time{}
	w.UpdatedAt = time.Now()
	if d.workspace(w.Parent) == nil && !w.RemoteParent {
		w.Parent = ""
	}
	if w.NameSet && d.nameTaken(w.SessionID, w.Name, "") {
		w.Name, w.NameSet = "", false
	}
	w.WorktreeRoot, w.Ports = "", model.PortBlock{}
	if at.worktree {
		w.WorktreeRoot, w.Ports = c.Tab.WorktreeRoot, portBlock(d.st.Workspaces, at.base, at.step)
	}
	recheck(&w) // as a start does: the folder may have changed while the tab was closed
	return w
}

// repoint makes the workers of tab old, which reopened as tab id, its
// workers again: the tabs here, and the records of tabs on other machines,
// whose copy there follows once a window or the CLI compares the two.
// Callers hold d.mu.
func (d *Daemon) repoint(old, id string) {
	d.repointFleet(old, id)
	d.conflicts.repoint(old, id)
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; w.Parent == old && !w.RemoteParent {
			w.Parent = id
		}
	}
	for i := range d.st.Closed {
		if w := &d.st.Closed[i].Tab; w.Parent == old && !w.RemoteParent {
			w.Parent = id
		}
	}
	for i := range d.st.Sessions {
		s := &d.st.Sessions[i]
		for j := range s.Workers {
			if s.Workers[j].Parent == old {
				s.Workers = slices.Clone(s.Workers)
				s.Workers[j].Parent = id
			}
		}
	}
}

// reopenSession is the session closed tab c reopens in: its own, else one
// with its name, else a new one with its name. Callers hold d.mu.
func (d *Daemon) reopenSession(c model.ClosedTab) string {
	// why: an Origin is only ever stamped on, never changed, so the tab's
	// own session is still its session even when stamped after it closed.
	if d.st.Session(c.Tab.SessionID) != nil {
		return c.Tab.SessionID
	}
	if c.Origin != (model.Origin{}) {
		if s := d.st.PartOf(c.Origin); s != nil {
			return s.ID
		}
		name := c.Session
		for n := 2; name != "" && d.st.SessionNamed(name) != nil; n++ {
			name = c.Session + "-" + fmt.Sprint(n)
		}
		id := d.makeSession(name)
		d.st.Session(id).Origin = c.Origin
		return id
	}
	if s := d.st.SessionNamed(c.Session); s != nil && c.Session != "" {
		if s.Origin == (model.Origin{}) {
			return s.ID
		}
		// A local tab must not join another daemon's part by name either.
		return d.makeSession("")
	}
	return d.makeSession(c.Session)
}

// reopenGroup is the group closed tab c rejoins in session: its own, else
// the session's group with its name, else that group made again. "" for a
// tab that had none. Callers hold d.mu.
func (d *Daemon) reopenGroup(c model.ClosedTab, session string) string {
	if c.Group.ID == "" {
		return ""
	}
	if g := d.project(c.Group.ID); g != nil && g.SessionID == session {
		return g.ID
	}
	for _, g := range d.st.Projects {
		if g.SessionID == session && g.Name == c.Group.Name {
			return g.ID
		}
	}
	g := c.Group
	g.ID, g.SessionID = newID(), session
	d.st.Projects = append(d.st.Projects, g)
	return g.ID
}

// forgetTab drops closed tab m.ID.
func (d *Daemon) forgetTab(m proto.ForgetTab) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.ID == m.ID })
	if i < 0 {
		return fmt.Errorf("no closed tab %s", m.ID)
	}
	d.st.Closed = slices.Delete(d.st.Closed, i, i+1)
	d.changed()
	return nil
}
