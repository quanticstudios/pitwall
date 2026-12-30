package daemon

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func fleetPlan() model.FleetPlan {
	return model.FleetPlan{
		Stacks: []model.FleetStack{{Name: "data", Branch: "fleet/data", Base: "main"}},
		Tasks: []model.FleetTask{
			{ID: "t1", Ticket: "ENG-1", Stack: "data", Lane: "normal"},
			{ID: "t2", Ticket: "ENG-2", Stack: "data", Onto: "fleet/data", WaitsFor: []model.FleetWait{{Task: "t1", Until: model.WaitPR}}},
		},
	}
}

func plan(d *Daemon, owner string) (model.FleetPlan, bool) {
	p, ok := snapshot(d).Fleet[owner]
	return p, ok
}

// TestFleetPlanAtomic sets, patches and clears a plan; an invalid set or
// patch fails and leaves the plan as it was.
func TestFleetPlanAtomic(t *testing.T) {
	d, _, orch := closedDaemon(t, t.TempDir())
	if err := d.setFleetPlan("nope", fleetPlan()); err == nil {
		t.Fatal("set a plan for a tab that is not there")
	}
	must(t, d.setFleetPlan(orch, fleetPlan()))
	want, _ := plan(d, orch)

	bad := fleetPlan()
	bad.Tasks[0].WaitsFor = []model.FleetWait{{Task: "t2"}}
	for name, err := range map[string]error{
		"cycle":            d.setFleetPlan(orch, bad),
		"unknown stack":    d.patchFleetPlan(orch, model.FleetPatch{Tasks: []model.FleetTask{{ID: "t3", Stack: "ui"}}}),
		"duplicate":        d.setFleetPlan(orch, model.FleetPlan{Tasks: []model.FleetTask{{ID: "x"}, {ID: "x"}}}),
		"duplicate upsert": d.patchFleetPlan(orch, model.FleetPatch{Tasks: []model.FleetTask{{ID: "t3", Ticket: "ENG-3"}, {ID: "t3", Ticket: "ENG-4"}}}),
		"duplicate stack":  d.patchFleetPlan(orch, model.FleetPatch{Stacks: []model.FleetStack{{Name: "ui"}, {Name: "ui", Branch: "fleet/ui"}}}),
		"dangling wait":    d.patchFleetPlan(orch, model.FleetPatch{RemoveTasks: []string{"t1"}}),
		"orphaned stack":   d.patchFleetPlan(orch, model.FleetPatch{RemoveStacks: []string{"data"}}),
		"wait condition":   d.patchFleetPlan(orch, model.FleetPatch{Tasks: []model.FleetTask{{ID: "t3", WaitsFor: []model.FleetWait{{Task: "t1", Until: "later"}}}}}),
		"self dependency":  d.patchFleetPlan(orch, model.FleetPatch{Tasks: []model.FleetTask{{ID: "t1", WaitsFor: []model.FleetWait{{Task: "t1"}}}}}),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
		if got, _ := plan(d, orch); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s changed the plan: %+v", name, got)
		}
	}

	must(t, d.patchFleetPlan(orch, model.FleetPatch{Tasks: []model.FleetTask{{ID: "t3", Ticket: "ENG-3", Stack: "data"}}}))
	if got, _ := plan(d, orch); len(got.Tasks) != 3 || !got.Tasks[2].Queued() {
		t.Fatalf("after patch: %+v", got.Tasks)
	}
	d.clearFleetPlan(orch)
	if _, ok := plan(d, orch); ok {
		t.Fatal("clear left the plan")
	}
}

func TestFleetPlanQueuedAtPreservedOnReplaceAndPatch(t *testing.T) {
	d, _, orch := closedDaemon(t, t.TempDir())
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	// Initial plan with explicit QueuedAt and a task whose QueuedAt is stamped by putFleetPlan.
	must(t, d.setFleetPlan(orch, model.FleetPlan{
		Tasks: []model.FleetTask{
			{ID: "t1", Ticket: "ENG-1", Title: "Initial", QueuedAt: t0},
			{ID: "t2", Ticket: "ENG-2", Title: "Stamped"},
		},
	}))
	got, ok := plan(d, orch)
	if !ok || len(got.Tasks) != 2 {
		t.Fatalf("initial plan = %+v, %t", got, ok)
	}
	if !got.Tasks[0].QueuedAt.Equal(t0) {
		t.Fatalf("t1 QueuedAt = %v, want %v", got.Tasks[0].QueuedAt, t0)
	}
	stamped := got.Tasks[1].QueuedAt
	if stamped.IsZero() {
		t.Fatal("t2 QueuedAt was not stamped")
	}

	// Plan replacement with zero QueuedAt preserves the existing timestamps.
	must(t, d.setFleetPlan(orch, model.FleetPlan{
		Tasks: []model.FleetTask{
			{ID: "t1", Ticket: "ENG-1", Title: "Replaced"},
			{ID: "t2", Ticket: "ENG-2", Title: "Replaced 2"},
		},
	}))
	got, _ = plan(d, orch)
	if !got.Tasks[0].QueuedAt.Equal(t0) || !got.Tasks[1].QueuedAt.Equal(stamped) {
		t.Fatalf("after replace QueuedAt = (%v, %v), want (%v, %v)", got.Tasks[0].QueuedAt, got.Tasks[1].QueuedAt, t0, stamped)
	}

	// Plan patch with zero QueuedAt preserves the existing timestamp via FleetPlan.Apply.
	must(t, d.patchFleetPlan(orch, model.FleetPatch{
		Tasks: []model.FleetTask{
			{ID: "t1", Ticket: "ENG-1", Title: "Patched"},
		},
	}))
	got, _ = plan(d, orch)
	if !got.Tasks[0].QueuedAt.Equal(t0) {
		t.Fatalf("after patch t1 QueuedAt = %v, want %v", got.Tasks[0].QueuedAt, t0)
	}
}

// TestFleetPlanSurvivesReopen keeps a plan through its orchestrator closing
// and moves it, and links to the tab, to the id the tab reopens with.
func TestFleetPlanSurvivesReopen(t *testing.T) {
	d, _, orch := closedDaemon(t, t.TempDir())
	ctx := context.Background()
	p := fleetPlan()
	p.Tasks[0].Workspace = orch // a task can name any tab, the orchestrator too
	must(t, d.setFleetPlan(orch, p))
	must(t, d.handle(ctx, proto.ClosePane{Pane: d.st.Panes[0].ID}))
	if got, ok := plan(d, orch); !ok || got.Tasks[0].Workspace != orch {
		t.Fatalf("plan after close: %+v, %t", got, ok)
	}
	c := d.st.Closed[0]
	must(t, d.handle(ctx, proto.ReopenTab{ID: c.ID}))
	if _, ok := plan(d, orch); ok && orch != c.ID {
		t.Fatal("plan stayed under the old id")
	}
	got, ok := plan(d, c.ID)
	if !ok || got.Tasks[0].Workspace != c.ID || len(got.Tasks) != 2 {
		t.Fatalf("plan after reopen: %+v, %t", got, ok)
	}
}

// TestFleetTaskLaunch starts a worker for a task twice and gets one tab,
// linked to the task; attaching is idempotent and refuses a second tab.
func TestFleetTaskLaunch(t *testing.T) {
	d, f, orch := closedDaemon(t, t.TempDir())
	ctx := context.Background()
	lead := d.st.Panes[0].ID
	must(t, d.setFleetPlan(orch, fleetPlan()))
	project := d.st.Workspaces[0].ProjectID
	start := proto.NewWorkspace{ProjectID: project, Name: "worker", ParentPane: lead, Task: "t1", Lane: "normal", Cmd: []string{"claude"}}
	if err := d.newWorkspace(ctx, proto.NewWorkspace{ProjectID: project, ParentPane: lead, Task: "zz", Cmd: []string{"claude"}}); err == nil {
		t.Fatal("started an unknown task")
	}
	tabs := len(d.st.Workspaces)

	var wg sync.WaitGroup
	for range 2 { // a retry racing the first start
		wg.Go(func() { must(t, d.newWorkspace(ctx, start)) })
	}
	wg.Wait()
	must(t, d.newWorkspace(ctx, start))
	st := snapshot(d)
	if len(st.Workspaces) != tabs+1 {
		t.Fatalf("%d tabs after three starts of one task, want %d", len(st.Workspaces), tabs+1)
	}
	w := st.Workspaces[len(st.Workspaces)-1]
	p := st.Fleet[orch]
	task := p.Task("t1")
	if task.Workspace != w.ID || w.Parent != orch || task.Queued() || !p.Task("t2").Queued() {
		t.Fatalf("worker %+v, task %+v", w, task)
	}
	if n := len(f.panes); n != 2 {
		t.Fatalf("%d panes started, want 2", n)
	}

	must(t, d.newSession(ctx, proto.NewSession{Name: "other", Cwd: t.TempDir()}))
	other := snapshot(d).Workspaces[len(snapshot(d).Workspaces)-1].ID
	must(t, d.attachFleetTask(orch, "t2", other))
	must(t, d.attachFleetTask(orch, "t2", other))
	if err := d.attachFleetTask(orch, "t1", other); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("attached a task another tab runs: %v", err)
	}
	if p, _ = plan(d, orch); p.Task("t2").Workspace != other {
		got := p.Task("t2").Workspace
		t.Fatalf("t2 runs in %q, want %q", got, other)
	}
}

// TestPollGroupPRs polls a stack's group PR when no tab is on its branch
// and takes a tab's PR when one is.
func TestPollGroupPRs(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	var calls []string
	o.GroupPR = func(_ context.Context, dir, ref string) (*model.PR, error) {
		calls = append(calls, dir+" "+ref)
		return &model.PR{Number: 652, State: model.PROpen, Base: "main", Checks: []model.Check{{Name: "test", State: model.CheckFail}}}, nil
	}
	o.CommonDir = func(_ context.Context, dir string) string {
		return map[string]string{"/r": "/r/.git", "/wt/ui": "/r/.git", "/wt/data": "/r/.git"}[dir]
	}
	o.PRs = func(context.Context, []string) map[string]forge.Result {
		return map[string]forge.Result{
			"/wt/ui":   {Ref: "fleet/ui", PR: &model.PR{Number: 653, State: model.PROpen, Base: "fleet/data"}},
			"/wt/data": {Ref: "fleet/data", PR: &model.PR{Number: 999, State: model.PROpen}},
		}
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.st.Sessions = []model.Session{{ID: "s", Name: "s"}}
	d.st.Workspaces = []model.Workspace{
		// The orchestrator's shell may cd elsewhere: gh still runs in /r.
		{ID: "orch", SessionID: "s", Branch: "main", Path: "/r/sub", RepoRoot: "/r"},
		// Linked worktrees of /r, toplevels of their own.
		{ID: "w", SessionID: "s", Parent: "orch", Branch: "fleet/ui", Path: "/wt/ui", RepoRoot: "/wt/ui"},
		{ID: "x", SessionID: "s", Branch: "fleet/data", Path: "/wt/data", RepoRoot: "/wt/data"},
	}
	t0 := time.Now()
	d.pollGroupPRs(t.Context(), t0)
	for _, w := range snapshot(d).Workspaces {
		if w.RepoCommonDir != "/r/.git" {
			t.Errorf("%s common directory without a plan: %q", w.ID, w.RepoCommonDir)
		}
	}
	must(t, d.setFleetPlan("orch", model.FleetPlan{Stacks: []model.FleetStack{
		{Name: "data", Branch: "fleet/data", PR: 652},
		{Name: "ui", Branch: "fleet/ui"},
		{Name: "later", Branch: "fleet/later"},
	}}))
	d.pollPRs(t.Context(), t0)
	d.pollGroupPRs(t.Context(), t0)
	if want := []string{"/r 652", "/r fleet/later"}; !slices.Equal(sorted(calls), want) {
		t.Fatalf("gh calls %q, want %q", calls, want)
	}
	p := snapshot(d).Fleet["orch"]
	if pr := p.Stacks[0].Pull; pr == nil || pr.Number != 652 || pr.CI() != model.CheckFail {
		t.Fatalf("group PR: %+v", pr)
	}
	if pr := p.Stacks[1].Pull; pr == nil || pr.Number != 653 {
		t.Fatalf("tab's PR: %+v", pr)
	}
	calls = nil
	d.pollGroupPRs(t.Context(), t0.Add(time.Second))
	if len(calls) != 0 {
		t.Fatalf("polled again at once: %q", calls)
	}
	// A new plan keeps what was polled until the next answer.
	must(t, d.setFleetPlan("orch", model.FleetPlan{Stacks: []model.FleetStack{{Name: "data", Branch: "fleet/data", PR: 652}}}))
	if pr := snapshot(d).Fleet["orch"].Stacks[0].Pull; pr == nil || pr.Number != 652 {
		t.Fatalf("replaced plan lost its group PR: %+v", pr)
	}
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}

// TestStackedStats counts a stacked worker against its PR's base, else its
// task's onto branch, and the rest against the default branch.
func TestStackedStats(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	var mu sync.Mutex
	onto := map[string]string{}
	o.StatsFrom = func(_ context.Context, wt, base string) (model.BranchStats, error) {
		mu.Lock()
		defer mu.Unlock()
		onto[wt] = base
		return model.BranchStats{Base: "refs/remotes/origin/" + base, Additions: 1}, nil
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.st.Sessions = []model.Session{{ID: "s", Name: "s"}}
	d.st.Workspaces = []model.Workspace{
		{ID: "orch", SessionID: "s", Path: "/x/repo"},
		{ID: "pr", SessionID: "s", Path: "/x/a/repo"},
		{ID: "task", SessionID: "s", Path: "/x/b/repo"},
		{ID: "plain", SessionID: "s", Path: "/x/c/repo"},
	}
	d.st.PRs["pr"] = model.PR{Number: 1, Base: "fleet/data"}
	must(t, d.setFleetPlan("orch", model.FleetPlan{Tasks: []model.FleetTask{{ID: "t", Onto: "fleet/ui", Workspace: "task"}}}))
	d.refreshStats(t.Context(), "")
	if want := map[string]string{"/x/a/repo": "fleet/data", "/x/b/repo": "fleet/ui"}; !reflect.DeepEqual(onto, want) {
		t.Fatalf("StatsFrom bases %v, want %v", onto, want)
	}
	st := snapshot(d)
	if st.Stats["pr"].Base != "refs/remotes/origin/fleet/data" || st.Stats["plain"].Base != "" || f.statsCalls["/x/c/repo"] != 1 {
		t.Fatalf("stats %+v, default calls %v", st.Stats, f.statsCalls)
	}
}

// TestFleetTaskOneBinding keeps a tab on one task across every plan:
// attaching, setting and patching a second binding fail.
func TestFleetTaskOneBinding(t *testing.T) {
	d, _, orch := closedDaemon(t, t.TempDir())
	ctx := context.Background()
	must(t, d.newSession(ctx, proto.NewSession{Name: "lead2", Cwd: t.TempDir()}))
	must(t, d.newSession(ctx, proto.NewSession{Name: "worker", Cwd: t.TempDir()}))
	ws := snapshot(d).Workspaces
	lead2, worker := ws[len(ws)-2].ID, ws[len(ws)-1].ID
	must(t, d.setFleetPlan(orch, fleetPlan()))
	must(t, d.setFleetPlan(lead2, model.FleetPlan{Tasks: []model.FleetTask{{ID: "o1", Ticket: "ENG-9", Onto: "other"}}}))
	must(t, d.attachFleetTask(orch, "t1", worker))
	want := snapshot(d).Fleet

	bound := model.FleetPlan{Tasks: []model.FleetTask{{ID: "o1", Ticket: "ENG-9", Workspace: worker}}}
	twice := fleetPlan()
	twice.Tasks[0].Workspace, twice.Tasks[1].Workspace = worker, worker
	for name, err := range map[string]error{
		"attach":    d.attachFleetTask(lead2, "o1", worker),
		"set":       d.setFleetPlan(lead2, bound),
		"patch":     d.patchFleetPlan(lead2, model.FleetPatch{Tasks: bound.Tasks}),
		"same plan": d.setFleetPlan(orch, twice),
		"start":     d.newWorkspace(ctx, proto.NewWorkspace{ID: worker, ParentTab: lead2, Task: "o1", Cmd: []string{"claude"}}),
	} {
		if err == nil {
			t.Errorf("%s: bound the tab twice", name)
		}
	}
	if got := snapshot(d).Fleet; !reflect.DeepEqual(got, want) {
		t.Fatalf("plans changed: %+v", got)
	}
	if owner, task, _ := snapshot(d).FleetTaskOf(worker); owner != orch || task.ID != "t1" {
		t.Fatalf("worker runs %s in %s", task.ID, owner)
	}
}

// TestFleetTaskTakenDuringStart fails a task start whose task another tab
// took while its worktree was made, before any pane runs.
func TestFleetTaskTakenDuringStart(t *testing.T) {
	d, f, orch := closedDaemon(t, t.TempDir())
	ctx := context.Background()
	lead := d.st.Panes[0].ID
	must(t, d.setFleetPlan(orch, fleetPlan()))
	must(t, d.newSession(ctx, proto.NewSession{Name: "other", Cwd: t.TempDir()}))
	other := snapshot(d).Workspaces[len(snapshot(d).Workspaces)-1].ID
	add := d.o.AddWorktree
	entered, release := make(chan struct{}), make(chan struct{})
	d.o.AddWorktree = func(ctx context.Context, root, name string, from model.WorktreeFrom) (string, string, error) {
		close(entered)
		<-release
		return add(ctx, root, name, from)
	}
	panes, tabs := len(f.panes), len(snapshot(d).Workspaces)
	done := make(chan error)
	go func() {
		done <- d.newWorkspace(ctx, proto.NewWorkspace{Root: t.TempDir(), ParentPane: lead, Task: "t1", Cmd: []string{"claude"}})
	}()
	<-entered
	must(t, d.attachFleetTask(orch, "t1", other))
	close(release)
	if err := <-done; err == nil {
		t.Fatal("started a task another tab took")
	}
	if len(f.panes) != panes || len(snapshot(d).Workspaces) != tabs {
		t.Fatalf("%d panes, %d tabs after a refused start; want %d, %d", len(f.panes), len(snapshot(d).Workspaces), panes, tabs)
	}
	if p, _ := plan(d, orch); p.Task("t1").Workspace != other {
		t.Fatalf("t1 runs in %q, want %q", p.Task("t1").Workspace, other)
	}
}

// TestFleetTaskStartReplay links a task to the worker an earlier start
// with the same id made, and refuses one that cannot run it.
func TestFleetTaskStartReplay(t *testing.T) {
	d, f, orch := closedDaemon(t, t.TempDir())
	ctx := context.Background()
	lead := d.st.Panes[0].ID
	project := d.st.Workspaces[0].ProjectID
	must(t, d.setFleetPlan(orch, fleetPlan()))
	const id = "00000000000000a1"
	start := proto.NewWorkspace{ID: id, ProjectID: project, ParentPane: lead, Cmd: []string{"claude"}}
	must(t, d.newWorkspace(ctx, start)) // an unplanned worker
	panes := len(f.panes)
	start.Task = "t1"
	must(t, d.newWorkspace(ctx, start))
	if p, _ := plan(d, orch); p.Task("t1").Workspace != id || len(f.panes) != panes {
		t.Fatalf("replay: t1 runs in %q, %d panes, want %s, %d", p.Task("t1").Workspace, len(f.panes), id, panes)
	}
	start.Task = "t2" // the worker runs t1
	if err := d.newWorkspace(ctx, start); err == nil {
		t.Fatal("a replay bound a second task to the worker")
	}
	if p, _ := plan(d, orch); !p.Task("t2").Queued() {
		t.Fatalf("t2 runs in %q", p.Task("t2").Workspace)
	}
}

// TestFleetTaskRetryAfterReopen checks that a reopened orchestrator still
// reports a closed worker's task as a conflict.
func TestFleetTaskRetryAfterReopen(t *testing.T) {
	d, f, orch := closedDaemon(t, t.TempDir())
	ctx := context.Background()
	lead := d.st.Panes[0].ID
	must(t, d.setFleetPlan(orch, fleetPlan()))
	start := proto.NewWorkspace{ProjectID: d.st.Workspaces[0].ProjectID, ParentPane: lead, Task: "t1", Cmd: []string{"claude"}}
	must(t, d.newWorkspace(ctx, start))
	p, _ := plan(d, orch)
	worker := p.Task("t1").Workspace
	for _, ws := range []string{worker, orch} {
		pane := snapshot(d).Panes[slices.IndexFunc(snapshot(d).Panes, func(p model.Pane) bool { return p.WorkspaceID == ws })].ID
		must(t, d.handle(ctx, proto.ClosePane{Pane: pane}))
	}
	closed := snapshot(d).Closed
	c := closed[slices.IndexFunc(closed, func(c model.ClosedTab) bool { return c.Tab.ID == orch })]
	must(t, d.handle(ctx, proto.ReopenTab{ID: c.ID}))
	if c.ID == orch {
		t.Fatal("the orchestrator reopened under its old id")
	}
	st := snapshot(d)
	o := st.Workspaces[slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.ID == c.ID })]
	start.ProjectID, start.ParentPane = o.ProjectID, st.Panes[slices.IndexFunc(st.Panes, func(p model.Pane) bool { return p.WorkspaceID == c.ID })].ID
	panes := len(f.panes)
	d.mu.Lock()
	delete(d.st.Starts, worker) // The archive still identifies the closed tab.
	d.mu.Unlock()
	if err := d.newWorkspace(ctx, start); err == nil || !strings.Contains(err.Error(), "tab is closed") {
		t.Fatalf("retry of a closed tab: %v", err)
	}
	if len(f.panes) != panes {
		t.Fatal("a retry after the orchestrator reopened started a second worker")
	}
	if p, _ := plan(d, c.ID); p.Task("t1").Workspace != worker {
		t.Fatalf("t1 runs in %q, want %q", p.Task("t1").Workspace, worker)
	}
}

func TestFleetTaskStartStaleBinding(t *testing.T) {
	d, f, orch := closedDaemon(t, t.TempDir())
	const missing = "00000000000000a1"
	p := fleetPlan()
	p.Tasks[0].Workspace = missing
	must(t, d.setFleetPlan(orch, p))
	start := proto.NewWorkspace{ProjectID: d.st.Workspaces[0].ProjectID, ParentPane: d.st.Panes[0].ID, Task: "t1", Cmd: []string{"claude"}}
	panes := len(f.panes)
	for _, id := range []string{"", missing} {
		start.ID = id
		if err := d.newWorkspace(t.Context(), start); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("start with id %q and missing tab %s: %v", id, missing, err)
		}
	}
	if got, _ := plan(d, orch); got.Task("t1").Workspace != missing || len(f.panes) != panes {
		t.Fatalf("refused start changed the binding or started a pane: %+v", got.Task("t1"))
	}
}

// TestGroupPRsApart keeps group polls off the ordinary PR poller's rate
// limit pause and inside their own time budget.
func TestGroupPRsApart(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	var calls int
	o.GroupPR = func(context.Context, string, string) (*model.PR, error) {
		calls++
		time.Sleep(2 * time.Millisecond)
		return nil, forge.ErrRateLimited
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.st.Sessions = []model.Session{{ID: "s", Name: "s"}}
	d.st.Workspaces = []model.Workspace{{ID: "orch", SessionID: "s", Path: "/r", RepoRoot: "/r"}}
	must(t, d.setFleetPlan("orch", model.FleetPlan{Stacks: []model.FleetStack{
		{Name: "a", Branch: "a"}, {Name: "b", Branch: "b"}, {Name: "c", Branch: "c"},
	}}))
	t0 := time.Now()
	d.pollGroupPRs(t.Context(), t0)
	if !d.prs.pause.IsZero() || !d.prs.groupPause.After(t0) {
		t.Fatalf("a group rate limit paused pause %v, group pause %v", d.prs.pause, d.prs.groupPause)
	}
	var roundDeadline time.Time
	o.GroupPR = func(ctx context.Context, _, ref string) (*model.PR, error) {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > groupBudget {
			t.Fatalf("group lookup deadline %v exceeds the %v round budget", deadline, groupBudget)
		}
		if !roundDeadline.IsZero() && !deadline.Equal(roundDeadline) {
			t.Fatalf("lookup %s got a new deadline %v, want %v", ref, deadline, roundDeadline)
		}
		roundDeadline = deadline
		if ref == "b" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return &model.PR{Number: 19, State: model.PROpen}, nil
	}
	d.o.GroupPR = o.GroupPR
	defer func(b time.Duration) { groupBudget = b }(groupBudget)
	groupBudget = 100 * time.Millisecond
	calls = 0
	later := t0.Add(24 * time.Hour) // all stacks due
	d.pollGroupPRs(t.Context(), later)
	if calls != 2 {
		t.Fatalf("%d group calls before the budget expired, want 2", calls)
	}
	if p := d.st.Fleet["orch"].Stacks[0].Pull; p == nil || p.Number != 19 {
		t.Fatalf("timed-out lookup discarded an earlier answer: %+v", p)
	}
	calls = 0
	roundDeadline = time.Time{}
	d.pollGroupPRs(t.Context(), later.Add(time.Second))
	if calls != 1 {
		t.Fatalf("the stack the budget left was not due: %d calls", calls)
	}
}

// TestFleetStateOwnTabs: the fleet view reads its state without d.mu, so
// the state must not share the tabs that retitle and splits change in place.
func TestFleetStateOwnTabs(t *testing.T) {
	s := fleetSettings()
	d, _ := fleetDaemon(t, time.Now(), &s)
	st := ctlHub{d}.FleetState()
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, w := range d.st.Workspaces {
		if &w.Tabs[0] == &st.Workspaces[i].Tabs[0] || w.Tabs[0].Layout == st.Workspaces[i].Tabs[0].Layout {
			t.Errorf("tab %s is shared with the daemon's state", w.ID)
		}
	}
}

// TestAdoptTakesFleetPlan: an orchestrator that adopts a closed one's worker
// takes its plan over, so a task that already had a worker, open or closed,
// does not queue again, whether the new plan was written before or after.
func TestAdoptTakesFleetPlan(t *testing.T) {
	for _, planFirst := range []bool{false, true} {
		d, _, next := closedDaemon(t, t.TempDir())
		sess := d.st.Workspaces[0].SessionID
		d.mu.Lock()
		d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: "w1", SessionID: sess, Parent: "gone"})
		d.st.Closed = append(d.st.Closed, model.ClosedTab{ID: "c2", ClosedAt: time.Now(), Tab: model.Workspace{ID: "w2", SessionID: sess, Parent: "gone"}})
		done := &model.FleetOutcome{}
		d.st.Fleet = map[string]model.FleetPlan{"gone": {
			Stacks: []model.FleetStack{{Name: "data", Branch: "fleet/data"}},
			Tasks: []model.FleetTask{
				{ID: "t1", Ticket: "ENG-1", Stack: "data", Workspace: "w1"},
				{ID: "t2", Ticket: "ENG-2", Workspace: "w2", Outcome: done},
				{ID: "t3", Ticket: "ENG-3"},
			},
		}}
		d.mu.Unlock()
		again := model.FleetPatch{Tasks: []model.FleetTask{{ID: "t1", Ticket: "ENG-1", Title: "new"}, {ID: "t2", Ticket: "ENG-2"}, {ID: "t4", Ticket: "ENG-4"}}}
		if planFirst {
			must(t, d.patchFleetPlan(next, again))
		}
		must(t, d.reparent(proto.Reparent{WorkspaceID: "w1", ParentTab: next}))
		if !planFirst {
			must(t, d.patchFleetPlan(next, again))
		}
		if _, ok := plan(d, "gone"); ok {
			t.Fatalf("plan first %t: the closed tab kept its plan", planFirst)
		}
		got, _ := plan(d, next)
		var queued []string
		for _, task := range got.Tasks {
			if task.Queued() {
				queued = append(queued, task.ID)
			}
		}
		slices.Sort(queued)
		if len(got.Tasks) != 4 || !slices.Equal(queued, []string{"t3", "t4"}) || got.Task("t1").Workspace != "w1" || got.Task("t1").Title != "new" || got.Task("t2").Outcome == nil {
			t.Fatalf("plan first %t: %+v", planFirst, got.Tasks)
		}
	}
}

// TestMendFleetPlans: a plan an older daemon's adopt left with the closed
// tab goes to the tab that has its workers; one whose workers nobody took
// stays.
func TestMendFleetPlans(t *testing.T) {
	d, _, next := closedDaemon(t, t.TempDir())
	sess := d.st.Workspaces[0].SessionID
	d.mu.Lock()
	for _, w := range []model.Workspace{{ID: "w1", Parent: next}, {ID: "w2", Parent: "gone"}, {ID: "w3", Parent: "other"}} {
		w.SessionID = sess
		d.st.Closed = append(d.st.Closed, model.ClosedTab{ID: "c" + w.ID, ClosedAt: time.Now(), Tab: w})
	}
	d.st.Fleet = map[string]model.FleetPlan{
		"gone":  {Tasks: []model.FleetTask{{ID: "t1", Workspace: "w1"}, {ID: "t2", Workspace: "w2"}}},
		"other": {Tasks: []model.FleetTask{{ID: "t3", Workspace: "w3"}}},
		next:    {Tasks: []model.FleetTask{{ID: "t1"}, {ID: "t2"}, {ID: "t3"}}},
	}
	d.mendFleetPlans()
	d.mu.Unlock()
	if _, ok := plan(d, "gone"); ok {
		t.Fatal("the closed tab kept the plan of adopted workers")
	}
	if _, ok := plan(d, "other"); !ok {
		t.Fatal("a plan nobody took over went")
	}
	got, _ := plan(d, next)
	if len(got.Tasks) != 3 || got.Task("t1").Workspace != "w1" || got.Task("t2").Workspace != "w2" || !got.Task("t3").Queued() {
		t.Fatalf("mended plan %+v", got.Tasks)
	}
}

// TestLandFleetTasks: a queued task whose ticket landed after it was queued
// leaves the queue and holds nothing back, in the repo of the plan's tab or
// of a closed worker, and setting the plan again does not requeue it.
func TestLandFleetTasks(t *testing.T) {
	d, _, orch := closedDaemon(t, t.TempDir())
	must(t, d.setFleetPlan(orch, model.FleetPlan{Tasks: []model.FleetTask{
		{ID: "t0", Ticket: "ENG-0", Workspace: "w0"},
		{ID: "t1", Ticket: "ENG-1"},
		{ID: "t2", Ticket: "ENG-2"},
		{ID: "t3", Ticket: "ENG-3", WaitsFor: []model.FleetWait{{Task: "t1"}}},
		{ID: "t4"},
	}}))
	now := time.Now()
	d.mu.Lock()
	d.workspace(orch).RepoRoot = "/lead"
	d.st.Closed = append(d.st.Closed, model.ClosedTab{ID: "c0", ClosedAt: now, Tab: model.Workspace{ID: "w0", RepoRoot: "/work"}})
	d.mu.Unlock()
	d.o.LandedTickets = func(_ context.Context, repo string, _ time.Time) (map[string]time.Time, error) {
		if repo == "/lead" {
			return map[string]time.Time{"ENG-2": now.Add(-time.Hour), "": now.Add(time.Hour)}, nil
		}
		return map[string]time.Time{"ENG-0": now.Add(time.Hour), "ENG-1": now.Add(time.Hour)}, nil
	}
	d.landFleetTasks(t.Context())
	again, _ := plan(d, orch)
	again = again.Clone()
	for i := range again.Tasks {
		again.Tasks[i].Landed = time.Time{}
	}
	must(t, d.setFleetPlan(orch, again))

	p, _ := plan(d, orch)
	var queued []string
	for _, task := range p.Tasks {
		if task.Queued() {
			queued = append(queued, task.ID)
		}
	}
	if !slices.Equal(queued, []string{"t2", "t3", "t4"}) || !p.Task("t0").Landed.IsZero() {
		t.Fatalf("queued %v, tasks %+v", queued, p.Tasks)
	}

	// Another ticket under the same id is new work, planned now.
	other := p.Clone()
	other.Task("t1").Ticket, other.Task("t1").QueuedAt = "ENG-9", now.Add(-time.Hour)
	must(t, d.setFleetPlan(orch, other))
	if o, _ := plan(d, orch); !o.Task("t1").Queued() || o.Task("t1").QueuedAt.Before(now) {
		t.Errorf("a new ticket kept what the old one had: %+v", o.Task("t1"))
	}
	must(t, d.setFleetPlan(orch, p))
	d.landFleetTasks(t.Context())

	// Only git lands a task, not a client that sends the field.
	must(t, d.patchFleetPlan(orch, model.FleetPatch{Tasks: []model.FleetTask{{ID: "t2", Ticket: "ENG-2", Landed: now}}}))
	if o, _ := plan(d, orch); !o.Task("t2").Queued() || o.Task("t1").Queued() {
		t.Errorf("after a client sent Landed: %+v", o.Tasks)
	}

	// A worker that leaves the plan while git runs takes its repo along.
	d.o.LandedTickets = func(_ context.Context, repo string, _ time.Time) (map[string]time.Time, error) {
		must(t, d.patchFleetPlan(orch, model.FleetPatch{RemoveTasks: []string{"t0"}}))
		if repo == "/work" {
			return map[string]time.Time{"ENG-2": now.Add(time.Hour)}, nil
		}
		return nil, nil
	}
	d.landFleetTasks(t.Context())
	if o, _ := plan(d, orch); !o.Task("t2").Queued() {
		t.Error("a repo that left the plan landed a task")
	}

	// A closed orchestrator's landed task stays landed in the tab that takes
	// its plan, queued there or not; a tab that runs it again counts instead.
	d.mu.Lock()
	next := model.Workspace{ID: "next", SessionID: d.workspace(orch).SessionID}
	d.st.Workspaces = append(d.st.Workspaces, next, model.Workspace{ID: "third", SessionID: next.SessionID})
	d.mu.Unlock()
	must(t, d.setFleetPlan("next", model.FleetPlan{Tasks: []model.FleetTask{{ID: "t1", Ticket: "ENG-1"}}}))
	must(t, d.setFleetPlan("third", model.FleetPlan{Tasks: []model.FleetTask{{ID: "t1", Ticket: "ENG-7"}}}))
	d.mu.Lock()
	gone, third := d.st.Fleet[orch].Clone(), d.st.Fleet["third"].Tasks[0]
	gone.Task("t1").QueuedAt = third.QueuedAt.Add(-time.Hour)
	d.takeFleetPlan(orch, "next")
	d.st.Fleet["gone"] = gone
	d.takeFleetPlan("gone", "third")
	d.mu.Unlock()
	if o, _ := plan(d, "third"); !o.Task("t1").Queued() || !o.Task("t1").QueuedAt.Equal(third.QueuedAt) {
		t.Errorf("another ticket changed the task with its id: %+v", o.Task("t1"))
	}
	p, _ = plan(d, "next")
	if len(p.Tasks) != 4 || p.Task("t1").Landed.IsZero() {
		t.Errorf("the plan's new tab has %+v", p.Tasks)
	}
	for _, l := range fleet.Build(fleet.Input{State: snapshot(d), Now: now}).Lanes() {
		if l.Owner == "next" && (l.Task == "t1" || l.Task == "t3" && len(l.WaitsFor) > 0) {
			t.Errorf("lane %s still waits: %+v", l.Task, l.WaitsFor)
		}
	}
	must(t, d.attachFleetTask("next", "t1", orch))
	if p, _ = plan(d, "next"); !p.Task("t1").Landed.IsZero() {
		t.Error("a task a tab runs again still counts as landed")
	}
}
