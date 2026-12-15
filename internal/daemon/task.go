package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// taskQueue is what the queue (State.Tasks) keeps between changes. Guarded
// by d.mu.
type taskQueue struct {
	running  map[string]string       // pane: session, of the panes running at the last change
	freed    map[string]int          // session: agents that finished since, which queued tasks may take
	starting map[string]int          // session: tasks taken off the queue whose tab is not open yet
	cleaning map[string]*taskCleanup // workspace: a task's worktree cleanup is running
}

// newTask starts a task, or queues it (see proto.NewTask). A failed start
// shows as State.Notice: a GUI shows no request's error.
func (d *Daemon) newTask(ctx context.Context, m proto.NewTask) error {
	t := m.Task
	if t.Repeat < 0 || t.Repeat > 0 && t.NextStart.IsZero() {
		return errors.New("a repeating task needs a next start and a positive interval")
	}
	if t.FreshWorktree && (gitstat.Slug(t.Worktree) == "" || t.Branch != "") {
		return errors.New("a fresh task worktree needs a name and cannot check out an existing branch")
	}
	if t.Repeat > 0 && (t.Branch != "" || t.Worktree != "" && !t.FreshWorktree) {
		return errors.New("repeating tasks need an existing folder or a fresh worktree each run")
	}
	if len(t.Cmd) == 0 {
		return errors.New("a task needs a command")
	}
	dir, err := filepath.Abs(t.Dir)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(dir); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	t.Dir = dir
	d.mu.Lock()
	if t.SessionID, err = d.targetSession(t.SessionID, m.FromPane); err != nil {
		d.mu.Unlock()
		return err
	}
	t.ID = newID()
	if t.GroupID == "" {
		t.GroupID = d.projectAt(t.SessionID, dir)
	}
	if m.Queue {
		d.st.Tasks = append(d.st.Tasks, t)
		d.changed()
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	return d.tryTask(ctx, t)
}

// dropTask takes a task off its queue, and starts it with m.Start.
func (d *Daemon) dropTask(ctx context.Context, m proto.DropTask) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.st.Tasks, func(t model.Task) bool { return t.ID == m.ID })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("no queued task %s", m.ID)
	}
	t := d.st.Tasks[i]
	d.st.Tasks = slices.Delete(d.st.Tasks, i, i+1)
	d.changed()
	d.mu.Unlock()
	if !m.Start {
		return nil
	}
	return d.tryTask(ctx, t)
}

// tryTask is startTask, with its error in State.Notice too.
func (d *Daemon) tryTask(ctx context.Context, t model.Task) error {
	err := d.startTask(ctx, t)
	if err != nil {
		log.Printf("task %s: %q", t.ID, err)
		d.mu.Lock()
		d.st.Notice = "Task not started: " + err.Error()
		d.changed()
		d.mu.Unlock()
	}
	return err
}

// startTask opens t's tab, in a worktree it makes first when t asks for
// one, with t.Cmd in its pane. A worktree's ports and setup come as
// NewWorkspace's do: setup, and anything that went wrong after git made
// the worktree, show in a shell pane below the agent.
func (d *Daemon) startTask(ctx context.Context, t model.Task) error {
	dir := t.Dir
	var root string
	var wt config.WorktreeSettings
	var problems []error
	var run *model.TaskRun
	if t.Worktree != "" || t.Branch != "" {
		var ok bool
		if root, ok = d.o.RepoRoot(ctx, t.Dir); !ok {
			return fmt.Errorf("%s is not in a git repository", t.Dir)
		}
		from := model.WorktreeFrom{Ref: t.Base}
		if t.Branch != "" {
			from = model.WorktreeFrom{Kind: model.FromBranch, Ref: t.Branch}
		}
		var err error
		if t.FreshWorktree {
			t.Worktree = taskWorktreeName(t.Worktree, time.Now(), newID())
		}
		if dir, _, wt, problems, err = d.worktree(ctx, root, t.Worktree, from); err != nil {
			return err
		}
		if t.FreshWorktree {
			head, err := gitstat.Head(ctx, dir)
			if err != nil {
				return fmt.Errorf("worktree kept at %s: read starting commit: %w", dir, err)
			}
			run = &model.TaskRun{Base: head}
		}
	}
	typed, err := setupInput(wt)
	if err != nil {
		problems = append(problems, err)
	}
	d.mu.Lock()
	if t.GroupID != "" && d.project(t.GroupID) == nil {
		t.GroupID = "" // ungrouped since; the folder's group, if any, takes it
	}
	d.mu.Unlock()
	var id string
	err = d.addSession(ctx, proto.NewSession{Cwd: dir, SessionID: t.SessionID, GroupID: t.GroupID, Cmd: t.Cmd, Env: t.Env, Profile: t.Profile}, "", nil, func(w *model.Workspace) {
		id = w.ID
		if root != "" {
			w.WorktreeRoot, w.Ports = root, portBlock(d.st.Workspaces, wt.PortBase, wt.PortStep)
		}
	})
	if err != nil {
		return err
	}
	if typed != nil || len(problems) > 0 {
		if err := d.worktreeSetup(id, typed, problems); err != nil {
			return err
		}
	}
	if run != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		// Register after preparation so a fast exit cannot remove the folder before setup opens.
		if w := d.workspace(id); w != nil {
			for _, p := range d.st.Panes {
				if p.WorkspaceID == id {
					run.Pane = p.ID // the command precedes the setup shell
					break
				}
			}
			w.TaskRun = run
			d.changed()
		}
	}
	return nil
}

// worktreeSetup opens a shell below a command for setup and preparation errors.
func (d *Daemon) worktreeSetup(id string, typed []byte, problems []error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(id)
	if w == nil {
		return nil // closed already
	}
	ti := tabIndex(w, "")
	pid := newID()
	env := d.profileEnv(w)
	if err := d.start(pid, nil, w.Path, w.Ports, env); err != nil {
		return err
	}
	d.st.Panes = append(d.st.Panes, model.Pane{ID: pid, WorkspaceID: w.ID, Cwd: w.Path, Env: env})
	tab := &w.Tabs[ti]
	tab.Layout = d.o.Split(tab.Layout, layout.Panes(tab.Layout)[0], pid, layout.Vertical)
	if typed != nil {
		d.inputs[pid] <- typed
	}
	if len(problems) > 0 {
		d.showNotice(pid, d.attnOf(pid), vt.Notification{Title: "Worktree setup", Body: errors.Join(problems...).Error()})
	}
	d.changed()
	return nil
}

// worktree makes a worktree of the repo at root, as gitstat.AddWorktree
// (or gitstat.AddSparseWorktree when sparse_checkout is configured) does with
// name (from.Name() when "") and from, and copies and links [worktrees] files
// into it. problems are what went wrong once git had made it.
func (d *Daemon) worktree(ctx context.Context, root, name string, from model.WorktreeFrom) (path, branch string, wt config.WorktreeSettings, problems []error, err error) {
	return d.prepareNewWorktree(ctx, root, name, from, nil)
}

func (d *Daemon) prepareNewWorktree(ctx context.Context, root, name string, from model.WorktreeFrom, created func(string, fs.FileInfo)) (path, branch string, wt config.WorktreeSettings, problems []error, err error) {
	return d.newWorktree(ctx, root, name, from, true, created)
}

// newWorktree is worktree, with the repo's submodules checked out only
// when submodules is set: a handoff's commits must not pick their URLs.
func (d *Daemon) newWorktree(ctx context.Context, root, name string, from model.WorktreeFrom, submodules bool, created func(string, fs.FileInfo)) (path, branch string, wt config.WorktreeSettings, problems []error, err error) {
	if d.o.Worktrees != nil {
		var probs []config.Problem
		wt, probs = d.o.Worktrees(root)
		for _, pr := range probs {
			problems = append(problems, errors.New(pr.String()))
		}
	}
	wtName := cmp.Or(name, from.Name())
	if len(wt.SparseCheckout) > 0 && d.o.AddSparseWorktree != nil {
		path, branch, err = d.o.AddSparseWorktree(ctx, root, wtName, from, wt.SparseCheckout)
	} else {
		path, branch, err = d.o.AddWorktree(ctx, root, wtName, from)
	}
	if err != nil {
		return path, branch, wt, nil, err
	}
	// The mark is what lets a web client remove the worktree (web_worktree.go).
	if err := gitstat.MarkOwned(ctx, root, path); err != nil {
		log.Printf("worktree %s: not marked as pitwall's: %v", path, err)
	}
	if d.o.Worktrees != nil {
		if err := prepareWorktreeFiles(root, path, wt, created); err != nil {
			problems = append(problems, err)
		}
		if submodules && (wt.Submodules == "init" || wt.Submodules == "recursive") {
			if err := gitstat.InitSubmodules(ctx, path, wt.Submodules == "recursive"); err != nil {
				problems = append(problems, err)
			}
		}
	}
	return path, branch, wt, problems, nil
}

// runningPanes maps each pane that runs an agent or a command to its
// session: a pane opened with a command (Held) or one an agent reported
// from, until it exits or its agent is done or failed.
func runningPanes(st *model.State) map[string]string {
	ended := map[string]bool{}
	for _, a := range st.Activities {
		if a.State == model.StateCompleted || a.State == model.StateError {
			ended[a.PaneID] = true
		}
	}
	out := map[string]string{}
	for _, p := range st.Panes {
		agent := p.Provider != "" && p.Provider != model.ProviderTerminal
		if p.Exited || ended[p.ID] || !p.Held && !agent {
			continue
		}
		if s := st.SessionOf(p.WorkspaceID); s != "" {
			out[p.ID] = s
		}
	}
	return out
}

// queueStarts splits tasks into the ones to start now, first first, and
// the ones that wait, given each session's running agents and starting
// tasks, the agents that finished since tasks last started (freed, which
// it takes from) and the [agents] max_running limit. Under a limit, a
// session's task starts while fewer than limit agents run there. With
// limit 0 it starts for each agent that finished, or when none runs. Future
// tasks wait; a dispatched repeat stays queued at its next future slot.
func queueStarts(tasks []model.Task, running, starting, freed map[string]int, limit int, now time.Time) (start, wait []model.Task) {
	busy := map[string]int{}
	for _, t := range tasks {
		if !t.NextStart.IsZero() && now.Before(t.NextStart) {
			wait = append(wait, t)
			continue
		}
		s := t.SessionID
		n := running[s] + starting[s] + busy[s]
		ok := limit > 0 && n < limit || limit == 0 && n == 0
		if !ok && limit == 0 && freed[s] > 0 {
			freed[s]--
			ok = true
		}
		if ok {
			start = append(start, t)
			busy[s]++
			if t.Repeat > 0 {
				// Skip missed slots, including those spent waiting for capacity.
				t.NextStart = now.Add(t.Repeat - now.Sub(t.NextStart)%t.Repeat)
				wait = append(wait, t)
			}
		} else {
			wait = append(wait, t)
		}
	}
	return start, wait
}

// pumpQueue starts the queued tasks queueStarts lets start, each on a
// goroutine of its own, and notes which agents finished since the last
// change. It reports a dispatch so the clock tick can publish and save it.
// changed also calls it; callers hold d.mu.
func (d *Daemon) pumpQueue(now time.Time) bool {
	q := &d.queue
	active := runningPanes(&d.st)
	if q.freed == nil {
		q.freed, q.starting = map[string]int{}, map[string]int{}
	}
	for id, s := range q.running {
		if _, ok := active[id]; !ok {
			q.freed[s]++
		}
	}
	q.running = active
	queued := map[string]bool{}
	for _, t := range d.st.Tasks {
		queued[t.SessionID] = true
	}
	for s := range q.freed {
		if !queued[s] {
			delete(q.freed, s) // only queued tasks take a finished agent's place
		}
	}
	if len(d.st.Tasks) == 0 || d.closing {
		return false
	}
	running := map[string]int{}
	for _, s := range active {
		running[s]++
	}
	limit := 0
	if d.o.MaxRunning != nil {
		limit = d.o.MaxRunning()
	}
	var start []model.Task
	start, d.st.Tasks = queueStarts(d.st.Tasks, running, q.starting, q.freed, limit, now)
	for _, t := range start {
		q.starting[t.SessionID]++
		go d.runQueued(t)
	}
	return len(start) > 0
}

// checkQueue uses the existing liveness tick to start due tasks even when
// no agent activity changes. Publish and save any dispatch and repeat advance.
func (d *Daemon) checkQueue(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, w := range d.st.Workspaces {
		if d.taskRunEnded(&w, false) {
			d.queueTaskCleanup(w.ID, false)
		}
	}
	if d.pumpQueue(now) {
		d.changed()
	}
}

// queuedTimeout is how long a queued task's worktree and tab may take.
const queuedTimeout = time.Minute

// runQueued starts a task pumpQueue took off the queue.
func (d *Daemon) runQueued(t model.Task) {
	log.Printf("task %s: starting from the queue", t.ID)
	ctx, cancel := context.WithTimeout(context.Background(), queuedTimeout)
	defer cancel()
	d.tryTask(ctx, t)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.queue.starting[t.SessionID]--; d.queue.starting[t.SessionID] <= 0 {
		delete(d.queue.starting, t.SessionID)
	}
	if !d.closing {
		d.changed() // its slot counts as its pane now, or is free again
	}
}
