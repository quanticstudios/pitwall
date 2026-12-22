package fleet

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
)

var t0 = time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)

// fx builds a session's state for the fleet tests.
type fx struct{ st model.State }

func newFx() *fx {
	return &fx{st: model.State{Stats: map[string]model.BranchStats{}, PRs: map[string]model.PR{}, Fleet: map[string]model.FleetPlan{}}}
}

func (f *fx) tab(id, parent, repo, branch string) {
	f.st.Workspaces = append(f.st.Workspaces, model.Workspace{ID: id, SessionID: "s", Parent: parent, RepoRoot: repo, Branch: branch, Name: id, NameSet: true})
	f.st.Panes = append(f.st.Panes, model.Pane{ID: "p" + id, WorkspaceID: id, Provider: model.ProviderClaude})
}

func (f *fx) act(id string, s model.AgentState) {
	f.st.Activities = slices.DeleteFunc(f.st.Activities, func(a model.Activity) bool { return a.WorkspaceID == id })
	f.st.Activities = append(f.st.Activities, model.Activity{PaneID: "p" + id, WorkspaceID: id, Provider: model.ProviderClaude, State: s, UpdatedAt: t0})
}

func (f *fx) pr(id string, n int, base string, ci model.CheckState) {
	pr := model.PR{Number: n, State: model.PROpen, Base: base}
	if ci != model.CheckNone {
		pr.Checks = []model.Check{{Name: "test", State: ci}}
	}
	f.st.PRs[id] = pr
}

func (f *fx) build() Graph { return Build(Input{State: f.st, Now: t0}) }

func ids(ls []*Lane) []string {
	var out []string
	for _, l := range ls {
		out = append(out, l.ID)
	}
	return out
}

func TestGroupPRFanIn(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	for _, id := range []string{"w1", "w2", "w3"} {
		f.tab(id, "o", "/r", "eng-"+id)
		f.act(id, model.StateCompleted)
	}
	pull := &model.PR{Number: 652, State: model.PROpen, Base: "main", Checks: []model.Check{{State: model.CheckPending}}}
	f.st.Fleet["o"] = model.FleetPlan{
		Stacks: []model.FleetStack{{Name: "chat-tables", Branch: "fleet/chat-tables", PR: 652, Pull: pull}},
		Tasks: []model.FleetTask{
			{ID: "a", Ticket: "ENG-1", Stack: "chat-tables", Workspace: "w1"},
			{ID: "b", Ticket: "ENG-2", Stack: "chat-tables", Workspace: "w2"},
			{ID: "c", Ticket: "ENG-3", Stack: "chat-tables", Workspace: "w3"},
		},
	}
	g := f.build()
	if len(g.Repos) != 1 || len(g.Repos[0].Groups) != 1 {
		t.Fatalf("repos %+v", g.Repos)
	}
	gr := g.Repos[0].Groups[0]
	if gr.Name != "chat-tables" || gr.Ring == nil || !gr.Ring.Group || gr.Ring.PR != 652 || gr.Ring.CI != model.CheckPending || gr.Ring.Under != nil {
		t.Fatalf("group %+v ring %+v", gr, gr.Ring)
	}
	for _, l := range gr.Lanes {
		if l.Land != LandGroup || l.Ring != gr.Ring {
			t.Errorf("%s lands %v on %p, want the group ring %p", l.ID, l.Land, l.Ring, gr.Ring)
		}
	}
	if got := ids(gr.Lanes); !slices.Equal(got, []string{"w1", "w2", "w3"}) {
		t.Errorf("order %v", got)
	}
}

// stack3 is a chain A <- B <- C of pull requests, the tabs opened top first.
func stack3() *fx {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("c", "o", "/r", "eng-c")
	f.tab("b", "o", "/r", "eng-b")
	f.tab("a", "o", "/r", "eng-a")
	f.pr("a", 651, "main", model.CheckFail)
	f.pr("b", 655, "eng-a", model.CheckNone)
	f.pr("c", 656, "eng-b", model.CheckNone)
	for _, id := range []string{"a", "b", "c"} {
		f.act(id, model.StateWorking)
	}
	return f
}

func TestThreeDeepStack(t *testing.T) {
	g := stack3().build()
	if len(g.Repos[0].Groups) != 1 {
		t.Fatalf("groups %+v", g.Repos[0].Groups)
	}
	gr := g.Repos[0].Groups[0]
	if got := ids(gr.Lanes); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("order %v, want the bottom first", got)
	}
	a, b, c := gr.Lanes[0], gr.Lanes[1], gr.Lanes[2]
	if a.Ring.Under != nil || b.Ring.Under != a.Ring || c.Ring.Under != b.Ring {
		t.Errorf("chain a.under=%v b.under ok=%v c.under ok=%v", a.Ring.Under, b.Ring.Under == a.Ring, c.Ring.Under == b.Ring)
	}
	if gr.Ring != a.Ring || gr.Name != "eng-a" {
		t.Errorf("group ring %+v name %q, want the bottom PR", gr.Ring, gr.Name)
	}
	if a.Attention != AttentionFailed || a.Stage != StageCI {
		t.Errorf("a: attention %v stage %v", a.Attention, a.Stage)
	}
	if b.Stage != StagePR {
		t.Errorf("b stage %v", b.Stage)
	}
}

func TestLinkedWorktreesShareStack(t *testing.T) {
	f := stack3()
	for i := range f.st.Workspaces {
		w := &f.st.Workspaces[i]
		w.RepoCommonDir = "/r/.git"
		if w.Parent != "" {
			w.RepoRoot = "/worktrees/" + w.ID
		}
	}
	f.st.Fleet["o"] = model.FleetPlan{Tasks: []model.FleetTask{{ID: "next", Onto: "eng-c"}}}
	g := f.build()
	d := Layout(g, Options{})
	if len(d.Rails) != 1 || !slices.Equal(ids(g.Lanes()), []string{"a", "b", "c", "o/next"}) {
		t.Fatalf("rails %+v, lanes %v", d.Rails, ids(g.Lanes()))
	}
	for i := 1; i < len(d.Lanes); i++ {
		if d.Lanes[i].Lane.Ring.Under != d.Lanes[i-1].Lane.Ring {
			t.Errorf("lane %s lost its base ring", d.Lanes[i].Lane.ID)
		}
	}
}

func TestFleetPlansFollowSession(t *testing.T) {
	f := newFx()
	f.tab("live", "", "/r", "main")
	f.tab("other", "", "/r", "main")
	f.st.Workspaces[1].SessionID = "other-session"
	f.st.Closed = []model.ClosedTab{
		{Tab: model.Workspace{ID: "closed", SessionID: "s", RepoRoot: "/r"}},
		{Tab: model.Workspace{ID: "closed-other", SessionID: "other-session", RepoRoot: "/r"}},
	}
	for _, id := range []string{"live", "other", "closed", "closed-other"} {
		f.st.Fleet[id] = model.FleetPlan{Tasks: []model.FleetTask{{ID: "next"}}}
	}
	g := Build(Input{State: f.st.View("s"), Now: t0})
	if got := ids(g.Lanes()); !slices.Equal(got, []string{"live/next", "closed/next"}) {
		t.Fatalf("session lanes %v", got)
	}
	if len(g.Repos) != 1 || g.Repos[0].Root != "/r" || len(f.st.Fleet) != 4 {
		t.Fatalf("repos %+v, source plans %d", g.Repos, len(f.st.Fleet))
	}
}

func TestGroupPRDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stack model.FleetStack
	}{
		{"branch", model.FleetStack{Name: "data", Branch: "fleet/data"}},
		{"number", model.FleetStack{Name: "data", PR: 123}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFx()
			f.tab("o", "", "/r", "main")
			f.tab("w", "o", "/r", "worker")
			f.st.Fleet["o"] = model.FleetPlan{
				Stacks: []model.FleetStack{tc.stack},
				Tasks:  []model.FleetTask{{ID: "task", Stack: "data", Workspace: "w"}},
			}
			if l := f.build().Lanes()[0]; l.Land != LandGroup || l.Ring == nil || l.Ring.PR != tc.stack.PR {
				t.Errorf("declared ring %+v", l.Ring)
			}
			f.st.Fleet["o"].Stacks[0].Pull = &model.PR{Number: 123, Base: "trunk", State: model.PROpen, Checks: []model.Check{{State: model.CheckPass}}}
			if l := f.build().Lanes()[0]; l.Land != LandGroup || l.Ring == nil || l.Ring.Planned() ||
				l.Ring.PR != 123 || l.Ring.Base != "trunk" || l.Ring.State != model.PROpen || l.Ring.CI != model.CheckPass {
				t.Errorf("polled ring %+v", l.Ring)
			}
		})
	}
}

func TestExplicitAssignmentTakesPrecedence(t *testing.T) {
	f := newFx()
	f.tab("a", "", "/r", "main")
	f.tab("b", "", "/r", "main")
	f.tab("w", "a", "/r", "worker")
	f.st.Fleet["b"] = model.FleetPlan{Tasks: []model.FleetTask{{ID: "task", Workspace: "w"}}}
	if ls := f.build().Lanes(); len(ls) != 1 || ls[0].Owner != "b" || ls[0].Task != "task" {
		t.Errorf("lanes %v, want one assigned to b", ids(ls))
	}
	if ls := Build(Input{State: f.st, Orchestrator: "a"}).Lanes(); len(ls) != 0 {
		t.Errorf("A's lanes %v, want none", ids(ls))
	}
}

func TestStandalonePRs(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w6", "o", "/r", "eng-6")
	f.tab("w7", "o", "/r", "eng-7")
	f.pr("w6", 653, "main", model.CheckPass)
	f.pr("w7", 650, "main", model.CheckPass)
	pr := f.st.PRs["w7"]
	pr.State = model.PRMerged
	f.st.PRs["w7"] = pr
	g := f.build()
	gr := g.Repos[0].Groups
	if len(gr) != 1 || gr[0].Name != OwnGroup || gr[0].Ring != nil {
		t.Fatalf("groups %+v", gr)
	}
	for _, l := range gr[0].Lanes {
		if l.Land != LandOwn || l.Ring.Under != nil || l.Ring.Planned() {
			t.Errorf("%s: land %v ring %+v", l.ID, l.Land, l.Ring)
		}
	}
	if gr[0].Lanes[1].Stage != StageMerged || gr[0].Lanes[0].Stage != StageCI {
		t.Errorf("stages %v %v", gr[0].Lanes[0].Stage, gr[0].Lanes[1].Stage)
	}
}

func queuedFx() *fx {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w4", "o", "/r", "eng-3530")
	f.act("w4", model.StateWorking)
	f.st.Fleet["o"] = model.FleetPlan{
		Stacks: []model.FleetStack{{Name: "tables", Branch: "fleet/tables", PR: 652}},
		Tasks: []model.FleetTask{
			{ID: "t4", Ticket: "ENG-3530", Workspace: "w4"},
			{ID: "q1", Ticket: "ENG-3538", Title: "Copy as CSV", Stack: "tables", Onto: "fleet/tables", WaitsFor: []model.FleetWait{{Task: "t4", Until: model.WaitPR}}},
			{ID: "q2", Ticket: "ENG-3539", Onto: "eng-3530", WaitsFor: []model.FleetWait{{Task: "t4"}}},
			{ID: "q3", Ticket: "ENG-3540", Stack: "tables", WaitsFor: []model.FleetWait{{Task: "t4", Until: model.WaitCI}, {Task: "q1"}}},
		},
	}
	return f
}

func TestQueuedLanes(t *testing.T) {
	g := queuedFx().build()
	byID := map[string]*Lane{}
	for _, l := range g.Lanes() {
		byID[l.ID] = l
	}
	q1, q2, q3, w4 := byID["o/q1"], byID["o/q2"], byID["o/q3"], byID["w4"]
	if q1 == nil || q2 == nil || q3 == nil || w4 == nil {
		t.Fatalf("lanes %v", ids(g.Lanes()))
	}
	for _, q := range []*Lane{q1, q2, q3} {
		if !q.Queued || q.Stage != StageQueued || q.Workspace != "" {
			t.Errorf("%s: queued %v stage %v", q.ID, q.Queued, q.Stage)
		}
	}
	if q1.WaitText() != "waits for ENG-3530 to open a PR" || q2.WaitText() != "waits for ENG-3530 to merge" ||
		q3.WaitText() != "waits for ENG-3530 to pass CI, ENG-3538 to merge" {
		t.Errorf("waits %q / %q / %q", q1.WaitText(), q2.WaitText(), q3.WaitText())
	}
	// q1 stacks a planned ring on the group PR, q3 fans into it, q2 stacks
	// on w4's planned ring.
	if q3.Land != LandGroup || !q3.Ring.Group || q1.Land != LandOwn || !q1.Ring.Planned() || q1.Ring.Under != q3.Ring {
		t.Errorf("q1 %+v q3 %+v", q1.Ring, q3.Ring)
	}
	if w4.Land != LandOwn || !w4.Ring.Planned() || q2.Ring.Under != w4.Ring {
		t.Errorf("w4 land %v ring %+v, q2 under %+v", w4.Land, w4.Ring, q2.Ring.Under)
	}
	if g.Orchestrators[0].Queued != 3 || g.Orchestrators[0].Workers != 1 {
		t.Errorf("orchestrator %+v", g.Orchestrators[0])
	}
	gr := g.Repos[0].Groups
	if len(gr) != 2 || gr[1].Name != "tables" || !slices.Equal(ids(gr[1].Lanes), []string{"o/q3", "o/q1"}) ||
		gr[0].Ring != w4.Ring || gr[0].Name != "eng-3530" || !slices.Equal(ids(gr[0].Lanes), []string{"w4", "o/q2"}) {
		for _, x := range gr {
			t.Logf("group %q %v", x.Name, ids(x.Lanes))
		}
		t.Error("want w4's stack (w4, q2 on it), then the tables stack (q3 fans in, q1 above), in task order")
	}
}

func TestTwoReposAndUnknownBase(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/one", "trunk")
	f.tab("w1", "o", "/one", "x")
	f.tab("w2", "o", "/two", "y")
	f.st.Stats["w1"] = model.BranchStats{DefaultBranch: "trunk", Additions: 12, Deletions: 3}
	f.st.Stats["o"] = model.BranchStats{DefaultBranch: "trunk"}
	g := f.build()
	if len(g.Repos) != 2 {
		t.Fatalf("repos %+v", g.Repos)
	}
	if g.Repos[0].Root != "/one" || g.Repos[0].Base != "trunk" || g.Repos[1].Root != "/two" || g.Repos[1].Base != UnknownBase {
		t.Errorf("repos %+v %+v", g.Repos[0], g.Repos[1])
	}
	if l := g.Repos[0].Groups[0].Lanes[0]; l.Additions != 12 || l.Deletions != 3 {
		t.Errorf("diff %+v", l)
	}
	delete(f.st.Stats, "w1")
	if repos := f.build().Repos; repos[0].Base != "trunk" || repos[1].Base != UnknownBase {
		t.Errorf("owner fallback changed both rails: %+v", repos)
	}
}

func TestRespawnKeepsLaneOrder(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("newer", "o", "/r", "newer")
	f.tab("older", "o", "/r", "older")
	f.st.Workspaces[1].Lane.Start = t0.Add(-30 * time.Minute)
	older := &f.st.Workspaces[2].Lane
	older.Start = t0.Add(-50 * time.Minute)
	want := []string{"older", "newer"}
	if got := ids(f.build().Lanes()); !slices.Equal(got, want) {
		t.Fatalf("original order %v", got)
	}
	older.OrigStart = older.Start
	older.Start = t0.Add(-10 * time.Minute)
	older.AttemptStart = older.Start
	ls := f.build().Lanes()
	if got := ids(ls); !slices.Equal(got, want) {
		t.Fatalf("order after respawn %v", got)
	}
	if ls[0].Elapsed != 10*time.Minute {
		t.Errorf("elapsed after respawn %v", ls[0].Elapsed)
	}
}

func TestRespawnedDriver(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w5", "o", "/r", "eng-5")
	w := &f.st.Workspaces[1]
	w.Lane = model.Lane{Name: "normal", Driver: "opus", Model: "Opus 5.5", Effort: "high", PrevDriver: "sol", PrevModel: "Sol 6.2 xhigh", RouteReason: "2nd red CI",
		Timebox: time.Hour, Start: t0.Add(-50 * time.Minute), AttemptStart: t0.Add(-10 * time.Minute)}
	l := f.build().Lanes()[0]
	if l.DriverText() != "Sol 6.2 xhigh -> Opus 5.5 high" || l.Driver.Reason != "2nd red CI" {
		t.Errorf("driver %q %+v", l.DriverText(), l.Driver)
	}
	if l.Elapsed != 10*time.Minute || l.Timebox != time.Hour {
		t.Errorf("elapsed %v of %v, want the attempt's", l.Elapsed, l.Timebox)
	}
	if l.Stage != StageClaimed {
		t.Errorf("stage %v, want Claimed before any activity", l.Stage)
	}
	if l.Escalated {
		t.Error("a lane pitwall has not escalated reads as escalated")
	}
	// The daemon marks Escalated before it tells the parent or tries a
	// respawn; only a respawn that started counts one in the outcome.
	w.Lane.Escalated = true
	w.Lane.Outcome = &model.FleetOutcome{Escalated: true}
	if f.build().Lanes()[0].Escalated {
		t.Error("a parent told, or a failed respawn, reads as a respawn")
	}
	w.Lane.Outcome = &model.FleetOutcome{Escalated: true, Respawns: 1}
	if !f.build().Lanes()[0].Escalated {
		t.Error("a started respawn is lost")
	}
	w.Lane = model.Lane{Driver: "sol"}
	f.st.Panes[1].Model = "Sol 6.2"
	if got := f.build().Lanes()[0].DriverText(); got != "Sol 6.2" {
		t.Errorf("pane model fallback %q", got)
	}
}

func TestStageAndAttention(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w", "o", "/r", "eng-w")
	f.act("w", model.StateCompleted)
	if s := f.build().Lanes()[0].Stage; s != StageWorking {
		t.Errorf("finished turn: stage %v, want Working until a push is seen", s)
	}
	f.st.Stats["w"] = model.BranchStats{Pushed: true}
	if s := f.build().Lanes()[0].Stage; s != StagePushed {
		t.Errorf("pushed: stage %v", s)
	}
	f.act("w", model.StateAwaitingInput)
	l := f.build().Lanes()[0]
	if l.Stage != StagePushed || l.Attention != AttentionNeedsYou {
		t.Errorf("question: stage %v attention %v", l.Stage, l.Attention)
	}
}

func TestNoPlanStageElapsedAndLocalBase(t *testing.T) {
	f := newFx()
	f.st.WorkerHistory = map[string][]model.WorkerEvent{}
	f.tab("o", "", "/local", "master")
	f.tab("trust", "o", "/local", "master")
	f.tab("work", "o", "/remote", "eng-3617-wire")
	f.tab("done", "o", "/remote", "fix-669-review")
	f.tab("form", "o", "/remote", "form-wait")
	f.tab("closedpr", "o", "/remote", "old-pr")

	f.act("trust", model.StateAwaitingInput)
	f.act("work", model.StateWorking)
	f.act("done", model.StateCompleted)
	f.act("closedpr", model.StateWorking)
	f.st.Forms = []model.Form{{ID: "f1", WorkspaceID: "form", Waits: true}}
	f.st.PRs["closedpr"] = model.PR{Number: 99, State: model.PRClosed, Base: "main"}

	f.st.Stats["trust"] = model.BranchStats{Base: "refs/heads/master"}
	f.st.Stats["work"] = model.BranchStats{DefaultBranch: "main", Additions: 14}
	f.st.Stats["done"] = model.BranchStats{DefaultBranch: "main"}

	f.st.WorkerHistory["trust"] = []model.WorkerEvent{{State: model.LaneNeedsYou, At: t0.Add(-42 * time.Minute)}}
	f.st.WorkerHistory["work"] = []model.WorkerEvent{{State: model.LaneWorking, At: t0.Add(-28 * time.Minute)}}
	f.st.WorkerHistory["done"] = []model.WorkerEvent{
		{State: model.LaneWorking, At: t0.Add(-15 * time.Minute)},
		{State: model.LaneDone, At: t0.Add(-5 * time.Minute)},
	}
	f.st.WorkerHistory["form"] = []model.WorkerEvent{{State: model.LaneNeedsYou, At: t0.Add(-12 * time.Minute)}}

	g := f.build()
	if len(g.Repos) != 2 || g.Repos[0].Base != "master" || g.Repos[1].Base != "main" {
		t.Fatalf("repos = %+v, want bases master and main", g.Repos)
	}
	byID := map[string]*Lane{}
	for _, l := range g.Lanes() {
		byID[l.ID] = l
	}
	if l := byID["trust"]; l.Stage != StageWorking || l.State != model.LaneNeedsYou || l.Attention != AttentionNeedsYou || l.Elapsed != 42*time.Minute {
		t.Errorf("trust: stage=%v state=%v att=%v elapsed=%v", l.Stage, l.State, l.Attention, l.Elapsed)
	}
	if l := byID["work"]; l.Stage != StageWorking || l.Attention != AttentionNone || l.Elapsed != 28*time.Minute {
		t.Errorf("work: stage=%v att=%v elapsed=%v", l.Stage, l.Attention, l.Elapsed)
	}
	if l := byID["done"]; l.Stage != StageWorking || l.Elapsed != 10*time.Minute {
		t.Errorf("done: stage=%v elapsed=%v, want Working and frozen 10m", l.Stage, l.Elapsed)
	}
	if l := byID["form"]; l.Stage != StageWorking || l.State != model.LaneNeedsYou || l.Attention != AttentionNeedsYou || l.Elapsed != 12*time.Minute {
		t.Errorf("form: stage=%v state=%v att=%v elapsed=%v", l.Stage, l.State, l.Attention, l.Elapsed)
	}
	if l := byID["closedpr"]; l.Stage != StageWorking || l.Ring != nil {
		t.Errorf("closed PR: stage=%v ring=%+v, want Working and no ring", l.Stage, l.Ring)
	}
}

func TestPlanWithoutLaneUsesHistoryStart(t *testing.T) {
	f := newFx()
	f.st.WorkerHistory = map[string][]model.WorkerEvent{
		"w1": {{State: model.LaneWorking, At: t0.Add(-19 * time.Minute)}},
	}
	f.tab("o", "", "/r", "main")
	f.tab("w1", "o", "/r", "eng-1")
	f.act("w1", model.StateWorking)
	f.st.Fleet["o"] = model.FleetPlan{Tasks: []model.FleetTask{{ID: "t1", Ticket: "ENG-1", Workspace: "w1"}}}
	l := f.build().Lanes()[0]
	if l.Elapsed != 19*time.Minute || l.Start != t0.Add(-19*time.Minute) {
		t.Fatalf("planned worker without --lane: start=%v elapsed=%v, want 19m", l.Start, l.Elapsed)
	}
}

func TestElapsedAdvancesWithClock(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("planned", "o", "/r", "eng-1")
	f.tab("noplan", "o", "/r", "eng-2")
	f.tab("done", "o", "/r", "eng-3")
	f.act("planned", model.StateWorking)
	f.act("noplan", model.StateWorking)
	f.act("done", model.StateCompleted)
	f.st.Workspaces[1].Lane.Start = t0.Add(-10 * time.Minute)
	f.st.WorkerHistory = map[string][]model.WorkerEvent{
		"noplan": {{State: model.LaneWorking, At: t0.Add(-7 * time.Minute)}},
		"done": {
			{State: model.LaneWorking, At: t0.Add(-20 * time.Minute)},
			{State: model.LaneDone, At: t0.Add(-12 * time.Minute)},
		},
	}

	elapsedOf := func(now time.Time) map[string]time.Duration {
		g := Build(Input{State: f.st, Now: now})
		out := map[string]time.Duration{}
		for _, l := range g.Lanes() {
			out[l.ID] = l.Elapsed
		}
		return out
	}

	at0 := elapsedOf(t0)
	at1 := elapsedOf(t0.Add(time.Minute))
	at5 := elapsedOf(t0.Add(5 * time.Minute))
	if at0["planned"] != 10*time.Minute || at1["planned"] != 11*time.Minute || at5["planned"] != 15*time.Minute {
		t.Errorf("planned elapsed: t0=%v t1=%v t5=%v", at0["planned"], at1["planned"], at5["planned"])
	}
	if at0["noplan"] != 7*time.Minute || at1["noplan"] != 8*time.Minute || at5["noplan"] != 12*time.Minute {
		t.Errorf("no-plan elapsed: t0=%v t1=%v t5=%v", at0["noplan"], at1["noplan"], at5["noplan"])
	}
	if at0["done"] != 8*time.Minute || at5["done"] != 8*time.Minute {
		t.Errorf("done elapsed must stay frozen: t0=%v t5=%v", at0["done"], at5["done"])
	}
}

func TestCrew(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w", "o", "/r", "eng-w")
	f.tab("kid", "w", "/r", "eng-w-tests")
	f.act("kid", model.StateWorking)
	g := Build(Input{State: f.st, Now: t0, Subagents: map[string][]Crew{"w": {{ID: "sa", Name: "explore", State: model.LaneDone}}}})
	if len(g.Lanes()) != 1 {
		t.Fatalf("lanes %v: the grandchild must be crew, not a lane", ids(g.Lanes()))
	}
	c := g.Lanes()[0].Crew
	if len(c) != 2 || c[0].ID != "kid" || c[0].Subagent || c[0].State != model.LaneWorking || c[1].ID != "sa" || !c[1].Subagent {
		t.Errorf("crew %+v", c)
	}
}

func TestOrderStableWhenStatesChange(t *testing.T) {
	f := many(26)
	before := ids(f.build().Lanes())
	for i, w := range f.st.Workspaces {
		states := []model.AgentState{model.StateAwaitingInput, model.StateError, model.StateCompleted, model.StateWorking}
		f.act(w.ID, states[i%len(states)])
	}
	f.st.Workspaces[3].UpdatedAt = t0
	after := ids(f.build().Lanes())
	if !slices.Equal(before, after) {
		t.Errorf("order changed with activity:\n%v\n%v", before, after)
	}
}

// many is an orchestrator with n workers: a group PR of five, a stack of
// three, queued tasks, and the rest on their own with long titles.
func many(n int) *fx {
	f := newFx()
	f.tab("o", "", "/r", "main")
	plan := model.FleetPlan{Stacks: []model.FleetStack{{Name: "group", Branch: "fleet/group", PR: 700}}}
	for i := range n {
		id := fmt.Sprintf("w%02d", i)
		f.tab(id, "o", "/r", "eng-"+id)
		f.act(id, model.StateWorking)
		t := model.FleetTask{ID: "t" + id, Ticket: fmt.Sprintf("ENG-%d", 4000+i), Workspace: id,
			Title: "A long title that keeps going well past the room the map gives a lane label " + id}
		switch {
		case i < 5:
			t.Stack = "group"
		case i == 5:
			f.pr(id, 800, "main", model.CheckPending)
		case i < 8:
			f.pr(id, 800+i, fmt.Sprintf("eng-w%02d", i-1), model.CheckNone)
		default:
			f.pr(id, 900+i, "main", model.CheckPass)
		}
		plan.Tasks = append(plan.Tasks, t)
	}
	plan.Tasks = append(plan.Tasks, model.FleetTask{ID: "q", Ticket: "ENG-5000", Title: "Queued with a title long enough to need cutting short on the map", Onto: "eng-w07", WaitsFor: []model.FleetWait{{Task: "tw07"}}})
	f.st.Fleet["o"] = plan
	return f
}

func TestStateDurationIdleAndStalled(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w-idle", "o", "/r", "eng-idle")
	f.tab("w-stalled", "o", "/r", "eng-stalled")
	f.tab("w-pr", "o", "/r", "eng-pr")
	f.tab("w-blocked", "o", "/r", "eng-blocked")

	f.st.Activities = []model.Activity{
		{PaneID: "p-idle", WorkspaceID: "w-idle", State: model.StateCompleted, ReportStatus: model.ReportProgress, UpdatedAt: t0.Add(-4 * time.Minute)},
		{PaneID: "p-stalled", WorkspaceID: "w-stalled", State: model.StateCompleted, ReportStatus: model.ReportProgress, UpdatedAt: t0.Add(-12 * time.Minute)},
		{PaneID: "p-pr", WorkspaceID: "w-pr", State: model.StateCompleted, ReportStatus: model.ReportProgress, UpdatedAt: t0.Add(-20 * time.Minute)},
		{PaneID: "p-blocked", WorkspaceID: "w-blocked", State: model.StateCompleted, ReportStatus: model.ReportBlocked, UpdatedAt: t0.Add(-3 * time.Minute)},
	}
	f.st.WorkerHistory = map[string][]model.WorkerEvent{
		"w-idle":    {{State: model.LaneWorking, At: t0.Add(-25 * time.Minute)}, {State: model.LaneIdle, At: t0.Add(-4 * time.Minute)}},
		"w-stalled": {{State: model.LaneWorking, At: t0.Add(-30 * time.Minute)}, {State: model.LaneIdle, At: t0.Add(-12 * time.Minute)}},
		"w-pr":      {{State: model.LaneWorking, At: t0.Add(-40 * time.Minute)}, {State: model.LanePROpen, At: t0.Add(-20 * time.Minute)}},
	}
	f.st.Stats["w-stalled"] = model.BranchStats{Pushed: true, DefaultBranch: "main"}
	f.pr("w-pr", 42, "main", model.CheckNone)

	g := f.build()
	byID := map[string]*Lane{}
	for _, l := range g.Lanes() {
		byID[l.ID] = l
	}

	idle := byID["w-idle"]
	if idle.State != model.LaneIdle || idle.StateFor != 4*time.Minute || idle.Elapsed != 25*time.Minute || idle.Stalled(t0) {
		t.Fatalf("w-idle = state:%v stateFor:%v elapsed:%v stalled:%v", idle.State, idle.StateFor, idle.Elapsed, idle.Stalled(t0))
	}
	if !idle.Stalled(t0.Add(6 * time.Minute)) {
		t.Fatal("w-idle should become stalled once clock crosses StallAfter")
	}

	st := byID["w-stalled"]
	if st.State != model.LaneIdle || st.Stage != StagePushed || st.StateFor != 12*time.Minute || !st.Stalled(t0) {
		t.Fatalf("w-stalled = state:%v stage:%v stateFor:%v stalled:%v", st.State, st.Stage, st.StateFor, st.Stalled(t0))
	}

	pr := byID["w-pr"]
	if pr.Stage != StagePR || pr.Stalled(t0) {
		t.Fatalf("w-pr should not be stalled past PR: stage=%v stalled=%v", pr.Stage, pr.Stalled(t0))
	}

	blk := byID["w-blocked"]
	if blk.State != model.LaneNeedsYou || blk.Attention != AttentionNeedsYou || blk.StateFor != 3*time.Minute {
		t.Fatalf("w-blocked = state:%v att:%v stateFor:%v, want needs-you/AttentionNeedsYou/3m", blk.State, blk.Attention, blk.StateFor)
	}
}

func TestUnknownDefaultBranchDoesNotShowFeatureBase(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "feature")
	f.tab("w1", "o", "/r", "worker-1")
	f.act("w1", model.StateWorking)
	f.st.Stats["w1"] = model.BranchStats{Base: "refs/heads/feature"}
	f.st.Stats["o"] = model.BranchStats{Base: "refs/heads/feature"}
	g := f.build()
	if len(g.Repos) != 1 || g.Repos[0].Base != UnknownBase {
		t.Fatalf("repo base = %+v, want %q", g.Repos, UnknownBase)
	}
}

func TestStageAt(t *testing.T) {
	at := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	h := []model.WorkerEvent{{State: model.LaneWorking, At: at(0)}, {State: model.LanePROpen, At: at(20)}, {State: model.LaneCI, At: at(30)}}
	for _, tc := range []struct {
		i       int
		started time.Time
		want    Stage
	}{
		{0, at(25), StageClaimed},      // the first stage starts the lane
		{1, at(10), StageWorking},      // before the PR
		{1, at(25), StagePR},           // the review began on an open PR
		{2, at(40), StageCI},           // after checks started
		{1, time.Time{}, StageWorking}, // not started yet
	} {
		if got := stageAt(h, tc.i, tc.started); got != tc.want {
			t.Errorf("stage %d started %v: %v, want %v", tc.i, tc.started, got, tc.want)
		}
	}
}

func TestLaneTitleFallback(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w-task", "o", "/r", "eng-3720-task-branch")
	f.tab("w-ticket", "o", "/r", "eng-3721-ticket-branch")
	f.tab("w-agent", "o", "/r", "eng-3722-turn-nav")
	f.tab("w-generic", "o", "/r", "eng-3723-code-picker")
	f.tab("w-branch", "o", "/r", "eng-3725-issue-screen")
	f.tab("w-noticket", "o", "/r", "eng-3722-turn-nav")

	// Set FleetMeta.Title on w-task and w-ticket (task title must win over ticket title).
	f.st.Workspaces[1].FleetMeta = model.FleetMeta{Ticket: "ENG-3720", Title: "Ticket fallback"}
	f.st.Workspaces[2].FleetMeta = model.FleetMeta{Ticket: "ENG-3721", Title: "Attachment previews"}
	f.st.Workspaces[3].FleetMeta = model.FleetMeta{Ticket: "ENG-3722"}
	f.st.Workspaces[4].FleetMeta = model.FleetMeta{Ticket: "ENG-3723"}
	f.st.Workspaces[5].FleetMeta = model.FleetMeta{Ticket: "ENG-3725"}

	// Agent terminal titles: real on w-task, w-ticket, w-agent; generic on w-generic.
	f.st.Panes[1].Title = "Agent title should lose to task"
	f.st.Panes[2].Title = "Agent title should lose to ticket"
	f.st.Panes[3].Title = "Turn navigation in chat"
	f.st.Panes[4].Title = "Claude Code"

	f.st.Fleet["o"] = model.FleetPlan{
		Tasks: []model.FleetTask{
			{ID: "t1", Ticket: "ENG-3720", Title: "Task title wins", Workspace: "w-task"},
			{ID: "q1", Ticket: "ENG-3729", Title: "Queued task title"},
		},
	}

	g := f.build()
	byID := map[string]*Lane{}
	for _, l := range g.Lanes() {
		byID[l.ID] = l
	}
	for _, tc := range []struct {
		id, title, from string
	}{
		{"w-task", "Task title wins", "task"},
		{"w-ticket", "Attachment previews", "ticket"},
		{"w-agent", "Turn navigation in chat", "agent"},
		{"w-generic", "Code picker", "branch"},
		{"w-branch", "Issue screen", "branch"},
		{"w-noticket", "Turn nav", "branch"},
		{"o/q1", "Queued task title", "task"},
	} {
		l := byID[tc.id]
		if l == nil {
			t.Fatalf("missing lane %s", tc.id)
		}
		if l.Title != tc.title || l.TitleFrom != tc.from {
			t.Errorf("%s: Title=%q TitleFrom=%q, want %q %q", tc.id, l.Title, l.TitleFrom, tc.title, tc.from)
		}
	}
}

func TestLaneIdleKinds(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w-work", "o", "/r", "eng-1-work")
	f.tab("w-rep", "o", "/r", "eng-2-rep")
	f.tab("w-silent", "o", "/r", "eng-3-silent")
	f.tab("w-unpushed", "o", "/r", "eng-4-unpushed")
	f.tab("w-pushed", "o", "/r", "eng-5-pushed")
	f.tab("w-shell", "o", "/r", "eng-6-shell")

	f.st.Activities = []model.Activity{
		{PaneID: "pw-work", WorkspaceID: "w-work", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: t0.Add(-1 * time.Minute)},
		{PaneID: "pw-rep", WorkspaceID: "w-rep", Provider: model.ProviderClaude, State: model.StateCompleted, ReportStatus: model.ReportProgress, UpdatedAt: t0.Add(-1 * time.Minute)},
		{PaneID: "pw-silent", WorkspaceID: "w-silent", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: t0.Add(-1 * time.Minute)},
		{PaneID: "pw-unpushed", WorkspaceID: "w-unpushed", Provider: model.ProviderClaude, State: model.StateCompleted, ReportStatus: model.ReportDone, UpdatedAt: t0.Add(-4 * time.Minute)},
		{PaneID: "pw-pushed", WorkspaceID: "w-pushed", Provider: model.ProviderClaude, State: model.StateCompleted, ReportStatus: model.ReportDone, UpdatedAt: t0.Add(-4 * time.Minute)},
		{PaneID: "pw-shell", WorkspaceID: "w-shell", Provider: model.ProviderClaude, State: model.StateWorking, Background: true, UpdatedAt: t0.Add(-3 * time.Minute)},
	}
	f.st.Reports = map[string][]model.Report{
		"po": {
			{Tab: "w-rep", Pane: "pw-rep", Status: model.ReportProgress, Line: "Older report", Turn: 1, At: t0.Add(-5 * time.Minute)},
			{Tab: "w-rep", Pane: "pw-rep", Status: model.ReportProgress, Line: "Picker drawn, keys next", Turn: 2, At: t0.Add(-1 * time.Minute)},
			// Stale report from an earlier turn on w-silent must not hide the new silent turn.
			{Tab: "w-silent", Pane: "pw-silent", Status: model.ReportProgress, Line: "Old turn", Turn: 1, At: t0.Add(-10 * time.Minute)},
			{Tab: "w-pushed", Pane: "pw-pushed", Status: model.ReportDone, Line: "All pushed", Turn: 1, At: t0.Add(-4 * time.Minute)},
		},
	}
	f.st.Stats["w-unpushed"] = model.BranchStats{Ahead: 2, Pushed: false, DefaultBranch: "main"}
	f.st.Stats["w-pushed"] = model.BranchStats{Ahead: 2, Pushed: true, DefaultBranch: "main"}

	g := f.build()
	byID := map[string]*Lane{}
	for _, l := range g.Lanes() {
		byID[l.ID] = l
	}

	if l := byID["w-work"]; l.Idle != "" || l.ReportLine != "" || l.Silent {
		t.Errorf("w-work: idle=%q line=%q silent=%v", l.Idle, l.ReportLine, l.Silent)
	}
	if l := byID["w-rep"]; l.Idle != IdleReported || l.ReportLine != "Picker drawn, keys next" || l.Silent {
		t.Errorf("w-rep: idle=%q line=%q silent=%v", l.Idle, l.ReportLine, l.Silent)
	}
	if l := byID["w-silent"]; l.Idle != IdleSilent || l.ReportLine != "" || l.Silent {
		t.Errorf("w-silent (1m): idle=%q line=%q silent=%v", l.Idle, l.ReportLine, l.Silent)
	}
	if l := byID["w-unpushed"]; l.Idle != IdleUnpushed || l.Silent {
		t.Errorf("w-unpushed: idle=%q silent=%v", l.Idle, l.Silent)
	}
	if l := byID["w-pushed"]; l.Idle == IdleUnpushed || l.Silent {
		t.Errorf("w-pushed: idle=%q silent=%v, must not be unpushed or silent", l.Idle, l.Silent)
	}
	if l := byID["w-shell"]; l.Idle != IdleShell || l.Silent {
		t.Errorf("w-shell: idle=%q silent=%v", l.Idle, l.Silent)
	}
}

// TestLocalLaneReadsDone: a local-only worker with commits and no pull request
// is plain done, never unpushed, silent or stalled, whatever its last line.
func TestLocalLaneReadsDone(t *testing.T) {
	for _, status := range []model.ReportStatus{model.ReportDone, model.ReportProgress, ""} {
		f := newFx()
		f.tab("o", "", "/r", "main")
		f.tab("w", "o", "/r", "eng-1-local")
		f.st.Workspaces[1].Lane = model.Lane{Name: "small", Local: true}
		f.act("w", model.StateCompleted)
		f.st.Activities[0].ReportStatus = status
		f.st.Stats["w"] = model.BranchStats{Ahead: 2, DefaultBranch: "main"}
		now := t0.Add(time.Hour)
		l := Build(Input{State: f.st, Now: now}).Lanes()[0]
		if !l.Local || l.State != model.LaneDone || l.Idle != "" || l.Silent || l.Attention != AttentionNone || l.Stalled(now) {
			t.Errorf("status %q: local=%v state=%q idle=%q silent=%v attention=%v stalled=%v", status, l.Local, l.State, l.Idle, l.Silent, l.Attention, l.Stalled(now))
		}
	}
}

func TestLaneSilentRuleCrossAndClear(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w", "o", "/r", "eng-3725-issue-screen")
	ended := t0
	f.st.Activities = []model.Activity{
		{PaneID: "pw", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StateCompleted, ReportStatus: model.ReportProgress, UpdatedAt: ended},
	}

	// Before SilentAfter (1m59s): idle silent, not yet Silent or NeedsYou.
	l := Build(Input{State: f.st, Now: ended.Add(SilentAfter - time.Second)}).Lanes()[0]
	if l.Idle != IdleSilent || l.Silent || l.Attention != AttentionNone {
		t.Fatalf("before SilentAfter: idle=%q silent=%v att=%v", l.Idle, l.Silent, l.Attention)
	}

	// Crossing SilentAfter (2m): Silent=true and AttentionNeedsYou, not yet Stalled.
	l = Build(Input{State: f.st, Now: ended.Add(SilentAfter)}).Lanes()[0]
	if l.Idle != IdleSilent || !l.Silent || l.Attention != AttentionNeedsYou || l.Stalled(ended.Add(SilentAfter)) {
		t.Fatalf("at SilentAfter: idle=%q silent=%v att=%v stalled=%v", l.Idle, l.Silent, l.Attention, l.Stalled(ended.Add(SilentAfter)))
	}

	// Crossing StallAfter (10m): stays Silent + NeedsYou AND Stalled stays true.
	atStall := ended.Add(StallAfter)
	l = Build(Input{State: f.st, Now: atStall}).Lanes()[0]
	if !l.Silent || l.Attention != AttentionNeedsYou || !l.Stalled(atStall) {
		t.Fatalf("at StallAfter: silent=%v att=%v stalled=%v", l.Silent, l.Attention, l.Stalled(atStall))
	}

	// Later gets a report: clears Silent and Attention, becomes IdleReported with ReportLine.
	f.st.Reports = map[string][]model.Report{
		"po": {{Tab: "w", Pane: "pw", Status: model.ReportProgress, Line: "Drawing the empty state", Turn: 1, At: ended.Add(3 * time.Minute)}},
	}
	l = Build(Input{State: f.st, Now: ended.Add(4 * time.Minute)}).Lanes()[0]
	if l.Idle != IdleReported || l.ReportLine != "Drawing the empty state" || l.Silent || l.Attention != AttentionNone {
		t.Fatalf("after report: idle=%q line=%q silent=%v att=%v", l.Idle, l.ReportLine, l.Silent, l.Attention)
	}

	// Later starts working: clears Idle, Silent, ReportLine, and Attention.
	f.st.Reports = nil
	f.st.Activities[0] = model.Activity{PaneID: "pw", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: ended.Add(5 * time.Minute)}
	l = Build(Input{State: f.st, Now: ended.Add(6 * time.Minute)}).Lanes()[0]
	if l.Idle != "" || l.ReportLine != "" || l.Silent || l.Attention != AttentionNone {
		t.Fatalf("after starting work: idle=%q line=%q silent=%v att=%v", l.Idle, l.ReportLine, l.Silent, l.Attention)
	}
}

func TestLaneFailedChecks(t *testing.T) {
	f := newFx()
	f.tab("o", "", "/r", "main")
	f.tab("w-fail", "o", "/r", "eng-3702-ci")
	f.tab("w-pass", "o", "/r", "eng-3703-ci")
	f.act("w-fail", model.StateWorking)
	f.act("w-pass", model.StateWorking)
	f.st.PRs["w-fail"] = model.PR{
		Number: 688, State: model.PROpen, Base: "main",
		Checks: []model.Check{
			{Name: "build", State: model.CheckPass},
			{Name: "test (ubuntu-latest)", State: model.CheckFail},
			{Name: "vet", State: model.CheckPass},
			{Name: "race", State: model.CheckFail},
		},
	}
	f.st.PRs["w-pass"] = model.PR{
		Number: 689, State: model.PROpen, Base: "main",
		Checks: []model.Check{{Name: "build", State: model.CheckPass}},
	}
	g := f.build()
	byID := map[string]*Lane{}
	for _, l := range g.Lanes() {
		byID[l.ID] = l
	}
	want := []string{"test (ubuntu-latest)", "race"}
	if got := byID["w-fail"].FailedChecks; !slices.Equal(got, want) {
		t.Errorf("w-fail FailedChecks = %v, want %v", got, want)
	}
	if got := byID["w-pass"].FailedChecks; len(got) != 0 {
		t.Errorf("w-pass FailedChecks = %v, want empty", got)
	}
}

func TestManagedChatAndQueuedDriverMetadata(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	queuedAt := now.Add(-7 * time.Minute)
	settings := config.Settings{
		Presets: []config.AgentPreset{
			{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus", "--effort", "high"}},
			{Name: "Quick", Agent: "codex", Args: []string{"-m", "gpt-5.4", "-c", "model_reasoning_effort=medium"}},
			{Name: "GemPro", Agent: "gemini", Args: []string{"--model", "gemini-2.5-pro"}},
		},
		Fleet: config.FleetSettings{
			On: true,
			Lanes: []config.LaneSettings{
				{Name: "small", Preset: "Quick"},
			},
		},
	}
	st := model.State{
		Sessions: []model.Session{{ID: "s"}},
		Workspaces: []model.Workspace{
			{ID: "lead", SessionID: "s", Name: "lead"},
			{ID: "w-chat", SessionID: "s", Name: "chat-worker", Parent: "lead", Chat: "c-1", Lane: model.Lane{
				Agent: "engineer", Model: "claude-sonnet-4-6", Effort: "medium", Start: now.Add(-10 * time.Minute),
			}},
			{ID: "w-chat-fallback", SessionID: "s", Name: "chat-fallback", Parent: "lead", Chat: "c-2", Lane: model.Lane{
				Agent: "engineer", Model: "claude-sonnet-4-6", Effort: "medium", Start: now.Add(-10 * time.Minute),
			}},
		},
		Chats: []model.Chat{
			{ID: "c-1", WorkspaceID: "w-chat", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high"},
			{ID: "c-2", WorkspaceID: "w-chat-fallback", Provider: model.ProviderClaude},
		},
		Fleet: map[string]model.FleetPlan{
			"lead": {
				Cast: map[string]string{"docs": "neon"},
				Tasks: []model.FleetTask{
					{ID: "q-deep", Ticket: "ENG-10", Title: "Preset queued", Driver: "Deep", Stages: []string{"engineer"}, QueuedAt: queuedAt},
					{ID: "q-lane", Ticket: "ENG-12", Title: "Lane queued", Lane: "small", QueuedAt: queuedAt},
					{ID: "q-unknown", Ticket: "ENG-13", Title: "Unknown preset", Driver: "sonnet high", QueuedAt: queuedAt},
					{ID: "q-cast", Ticket: "ENG-11", Title: "Cast queued", Stages: []string{"docs"}, QueuedAt: queuedAt},
					{ID: "q-gemini", Ticket: "ENG-14", Title: "Gemini queued", Driver: "GemPro", QueuedAt: queuedAt},
				},
			},
		},
	}

	g := Build(Input{State: st, Settings: settings, Now: now, Orchestrator: "lead"})
	byID := map[string]*Lane{}
	for _, l := range g.Lanes() {
		byID[l.ID] = l
	}

	chatLane := byID["w-chat"]
	if chatLane == nil {
		t.Fatal("missing managed chat lane w-chat")
	}
	if chatLane.Driver.Provider != model.ProviderClaude || chatLane.Driver.Model != "claude-opus-4-6" || chatLane.Driver.Effort != "high" {
		t.Fatalf("managed chat live selection = %+v, want claude / claude-opus-4-6 / high", chatLane.Driver)
	}

	fallbackLane := byID["w-chat-fallback"]
	if fallbackLane == nil {
		t.Fatal("missing managed chat lane w-chat-fallback")
	}
	if fallbackLane.Driver.Provider != model.ProviderClaude || fallbackLane.Driver.Model != "claude-sonnet-4-6" || fallbackLane.Driver.Effort != "medium" {
		t.Fatalf("managed chat fallback = %+v, want claude / claude-sonnet-4-6 / medium", fallbackLane.Driver)
	}

	qDeep := byID["lead/q-deep"]
	if qDeep == nil {
		t.Fatal("missing queued lane lead/q-deep")
	}
	if qDeep.Driver.Preset != "Deep" || qDeep.Driver.Provider != model.ProviderClaude || qDeep.Driver.Model != "opus" || qDeep.Driver.Effort != "high" {
		t.Fatalf("queued Deep preset = %+v, want Deep / claude / opus / high", qDeep.Driver)
	}
	if !qDeep.StateSince.Equal(queuedAt) {
		t.Fatalf("queued StateSince = %v, want %v", qDeep.StateSince, queuedAt)
	}

	qLane := byID["lead/q-lane"]
	if qLane == nil {
		t.Fatal("missing queued lane lead/q-lane")
	}
	if qLane.Driver.Preset != "Quick" || qLane.Driver.Provider != model.ProviderCodex || qLane.Driver.Model != "gpt-5.4" || qLane.Driver.Effort != "medium" {
		t.Fatalf("queued lane preset = %+v, want Quick / codex / gpt-5.4 / medium", qLane.Driver)
	}

	qUnknown := byID["lead/q-unknown"]
	if qUnknown == nil {
		t.Fatal("missing queued lane lead/q-unknown")
	}
	if qUnknown.Driver.Preset != "sonnet high" || qUnknown.Driver.Provider != "" || qUnknown.Driver.Model != "" || qUnknown.Driver.Effort != "" {
		t.Fatalf("unconfigured preset should not guess metadata: %+v", qUnknown.Driver)
	}

	qCast := byID["lead/q-cast"]
	if qCast == nil {
		t.Fatal("missing queued lane lead/q-cast")
	}
	if qCast.Driver.Provider != model.ProviderAntigravity || qCast.Driver.Model != "neon" {
		t.Fatalf("queued cast lane = %+v, want antigravity / neon", qCast.Driver)
	}

	qGem := byID["lead/q-gemini"]
	if qGem == nil {
		t.Fatal("missing queued lane lead/q-gemini")
	}
	if qGem.Driver.Preset != "GemPro" || qGem.Driver.Provider != model.ProviderGemini || qGem.Driver.Model != "gemini-2.5-pro" || qGem.Driver.Effort != "" {
		t.Fatalf("queued Gemini preset = %+v, want GemPro / gemini / gemini-2.5-pro / ''", qGem.Driver)
	}
}
