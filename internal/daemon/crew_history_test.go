package daemon

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func TestWorkerHistoryLifecycleAndPersistence(t *testing.T) {
	f := &fakes{}
	d := newDaemon(t, f.options())
	ctx := context.Background()
	must(t, d.handle(ctx, proto.NewSession{Name: "lead", Cwd: t.TempDir()}))
	st := d.state()
	leadWS := st.Workspaces[0].ID
	leadPane := st.Panes[0].ID

	must(t, d.handle(ctx, proto.NewSession{Name: "worker-1", Cwd: t.TempDir(), ParentPane: leadPane}))
	st = d.state()
	var workerWS, workerPane string
	for _, w := range st.Workspaces {
		if w.Parent == leadWS {
			workerWS = w.ID
		}
	}
	for _, p := range st.Panes {
		if p.WorkspaceID == workerWS {
			workerPane = p.ID
		}
	}
	if workerWS == "" || workerPane == "" {
		t.Fatalf("missing worker workspace/pane in %+v", st)
	}
	_ = f

	// A new worker with no agent activity yet records idle.
	hist := st.WorkerHistory[workerWS]
	if len(hist) != 1 || hist[0].State != model.LaneIdle {
		t.Fatalf("initial WorkerHistory = %+v, want [idle]", hist)
	}
	if _, ok := st.WorkerHistory[leadWS]; ok {
		t.Fatalf("root tab %s should not record WorkerHistory", leadWS)
	}

	// Transition through needs-you, working, CI pending, PR open, merged.
	t0 := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	step := func(at time.Time, act model.AgentState, pr *model.PR) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.st.Activities = []model.Activity{{PaneID: workerPane, WorkspaceID: workerWS, Provider: model.ProviderClaude, State: act, UpdatedAt: at}}
		if pr != nil {
			if d.st.PRs == nil {
				d.st.PRs = map[string]model.PR{}
			}
			d.st.PRs[workerWS] = *pr
		}
		d.recordWorkerHistory(at)
	}
	step(t0.Add(2*time.Minute), model.StateAwaitingInput, nil)
	step(t0.Add(3*time.Minute), model.StateAwaitingInput, nil) // duplicate ignored
	step(t0.Add(5*time.Minute), model.StateWorking, nil)
	step(t0.Add(10*time.Minute), model.StateCompleted, &model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{State: model.CheckPending}}})
	step(t0.Add(15*time.Minute), model.StateCompleted, &model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{State: model.CheckPass}}})
	mergedAt := t0.Add(18 * time.Minute)
	step(t0.Add(20*time.Minute), model.StateCompleted, &model.PR{Number: 617, State: model.PRMerged, MergedAt: mergedAt})

	st = d.state()
	hist = st.WorkerHistory[workerWS]
	want := []model.LaneState{model.LaneIdle, model.LaneNeedsYou, model.LaneWorking, model.LaneCI, model.LanePROpen, model.LaneMerged}
	if len(hist) != len(want) {
		t.Fatalf("WorkerHistory len = %d (%+v), want %d (%v)", len(hist), hist, len(want), want)
	}
	for i, w := range want {
		if hist[i].State != w {
			t.Fatalf("WorkerHistory[%d] = %q, want %q", i, hist[i].State, w)
		}
	}
	if last := hist[len(hist)-1]; !last.At.Equal(mergedAt) {
		t.Fatalf("LaneMerged At = %v, want PR.MergedAt %v", last.At, mergedAt)
	}

	// Survives JSON save/load (daemon and GUI restarts).
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	var restored model.State
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if len(restored.WorkerHistory[workerWS]) != len(want) {
		t.Fatalf("restored WorkerHistory = %+v, want %d events", restored.WorkerHistory[workerWS], len(want))
	}

	// Closing the worker tab prunes its history.
	must(t, d.handle(ctx, proto.KillSession{WorkspaceID: workerWS}))
	st = d.state()
	if len(st.WorkerHistory) != 0 {
		t.Fatalf("WorkerHistory after kill = %+v, want empty", st.WorkerHistory)
	}
}

func TestWorkerHistoryOlderMergeTimestampStaysOrdered(t *testing.T) {
	f := &fakes{}
	d := newDaemon(t, f.options())
	ctx := context.Background()
	must(t, d.handle(ctx, proto.NewSession{Name: "lead", Cwd: t.TempDir()}))
	st := d.state()
	leadPane := st.Panes[0].ID

	must(t, d.handle(ctx, proto.NewSession{Name: "worker-1", Cwd: t.TempDir(), ParentPane: leadPane}))
	st = d.state()
	var workerWS, workerPane string
	for _, w := range st.Workspaces {
		if w.Parent != "" {
			workerWS = w.ID
		}
	}
	for _, p := range st.Panes {
		if p.WorkspaceID == workerWS {
			workerPane = p.ID
		}
	}

	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	d.mu.Lock()
	d.st.WorkerHistory[workerWS] = []model.WorkerEvent{
		{State: model.LaneWorking, At: t0},
		{State: model.LanePROpen, At: t0.Add(15 * time.Minute)},
	}
	d.st.Activities = []model.Activity{{PaneID: workerPane, WorkspaceID: workerWS, Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: t0.Add(15 * time.Minute)}}
	d.st.PRs = map[string]model.PR{
		workerWS: {Number: 715, State: model.PRMerged, MergedAt: t0.Add(10 * time.Minute)},
	}
	d.recordWorkerHistory(t0.Add(20 * time.Minute))
	hist := append([]model.WorkerEvent(nil), d.st.WorkerHistory[workerWS]...)
	d.mu.Unlock()

	if len(hist) != 3 || hist[2].State != model.LaneMerged {
		t.Fatalf("WorkerHistory = %+v, want 3 events ending in merged", hist)
	}
	for i := 1; i < len(hist); i++ {
		if hist[i].At.Before(hist[i-1].At) {
			t.Fatalf("WorkerHistory out of order at %d: %+v", i, hist)
		}
	}
}

// TestGUISendPreservesQueueOrderAndReportsResult verifies rapid GUI Send calls
// enqueue synchronously on the connection loop in arrival order, and that Press
// reports real delivery/failure outcomes via SendResult.
func TestGUISendPreservesQueueOrderAndReportsResult(t *testing.T) {
	d, _ := draftDaemon(t)
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"busy"}`)

	// Short temp dir keeps the unix socket path under sockaddr_un's 108-byte limit on Windows.
	dir, err := os.MkdirTemp("", "pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- d.Serve(ctx, ln) }()
	defer func() {
		cancel()
		<-served
	}()
	waitUntil(t, "serving", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.served != nil
	})

	gui := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	want := []string{"m1", "m2", "m3", "m4", "m5"}
	for _, txt := range want {
		gui.send(proto.Send{Pane: "a", Text: txt})
	}
	for i := range want {
		r := gui.waitFor("send result", func(m any) bool {
			sr, ok := m.(proto.SendResult)
			return ok && sr.Pane == "a"
		}).(proto.SendResult)
		if !r.Queued || r.Delivered || r.Err != "" || r.Reason == "" {
			t.Fatalf("result[%d] = %+v, want Queued with Reason", i, r)
		}
	}

	d.mu.Lock()
	q := append([]letter(nil), d.mail.queue["a"]...)
	d.mu.Unlock()
	if len(q) != len(want) {
		t.Fatalf("queue len = %d, want %d", len(q), len(want))
	}
	for i, w := range want {
		if q[i].text != w {
			t.Fatalf("queue[%d] = %q, want %q (full order: %+v)", i, q[i].text, w, q)
		}
	}

	// Stale Press reports real error via SendResult rather than claiming delivered.
	gui.send(proto.Press{Pane: "a", At: 123, Label: "Allow"})
	pr := gui.waitFor("press result", func(m any) bool {
		sr, ok := m.(proto.SendResult)
		return ok && sr.Pane == "a" && sr.Err != ""
	}).(proto.SendResult)
	if pr.Delivered || pr.Err == "" {
		t.Fatalf("stale Press result = %+v, want Err", pr)
	}
}

// TestClosedWorkerKeepsItsEnd: a worker's closed tab keeps the state it ended
// in, also when its last pane closed first, and a planned task whose tab
// closed too early lands with the ticket's commit.
func TestClosedWorkerKeepsItsEnd(t *testing.T) {
	d, _, lead := closedDaemon(t, t.TempDir())
	ctx := t.Context()
	d.mu.Lock()
	leadPane := d.st.Panes[0].ID
	d.workspace(lead).RepoRoot = "/lead"
	d.mu.Unlock()
	must(t, d.handle(ctx, proto.NewSession{Name: "worker", Cwd: t.TempDir(), ParentPane: leadPane}))
	var ws, pane string
	d.mu.Lock()
	for _, p := range d.st.Panes {
		if p.ID != leadPane {
			ws, pane = p.WorkspaceID, p.ID
		}
	}
	at := time.Now()
	d.st.Activities = append(d.st.Activities, model.Activity{PaneID: pane, WorkspaceID: ws, Provider: model.ProviderClaude,
		State: model.StateCompleted, ReportStatus: model.ReportBlocked, UpdatedAt: at})
	d.recordWorkerHistory(at)
	d.mu.Unlock()
	must(t, d.setFleetPlan(lead, model.FleetPlan{Tasks: []model.FleetTask{{ID: "t1", Ticket: "ENG-1", Workspace: ws}}}))
	must(t, d.handle(ctx, proto.ClosePane{Pane: pane}))

	st := d.state()
	if n := len(st.Closed); n != 1 || st.Closed[0].End.State != model.LaneNeedsYou || !st.Closed[0].End.At.Equal(at) {
		t.Fatalf("closed %+v, want one that ended needing you", st.Closed)
	}
	d.o.LandedTickets = func(context.Context, string, time.Time) (map[string]time.Time, error) {
		return map[string]time.Time{"ENG-1": at.Add(time.Hour)}, nil
	}
	d.landFleetTasks(ctx)
	if p, _ := plan(d, lead); p.Task("t1").Landed.IsZero() {
		t.Error("the closed worker's ticket landed and its task did not")
	}
}

// TestRestartedWorkerTakesItsTask: a worker started again on a planned task's
// branch, without naming the task, runs it, unless the task is finished.
func TestRestartedWorkerTakesItsTask(t *testing.T) {
	d, _, lead := closedDaemon(t, t.TempDir())
	must(t, d.setFleetPlan(lead, model.FleetPlan{Tasks: []model.FleetTask{
		{ID: "t1", Branch: "me/eng-1", Workspace: "gone"}, {ID: "t2", Branch: "me/eng-2", Workspace: "done"},
		{ID: "t3", Branch: "me/eng-3", Workspace: lead}, {ID: "t4"},
	}}))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.Closed = []model.ClosedTab{
		{Tab: model.Workspace{ID: "gone"}, End: model.WorkerEvent{State: model.LaneNeedsYou}},
		{Tab: model.Workspace{ID: "done"}, End: model.WorkerEvent{State: model.LaneDone}},
	}
	for branch, want := range map[string]string{"me/eng-1": "t1", "me-eng-1": "t1", "me/eng-2": "", "me/eng-3": "", "other": "", "": ""} {
		if got := d.fleetTaskOnBranch(lead, model.Workspace{Branch: branch}); got != want {
			t.Errorf("branch %q takes task %q, want %q", branch, got, want)
		}
	}
}
