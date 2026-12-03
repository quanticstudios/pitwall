package fleet

import (
	"fmt"
	"slices"
	"testing"
	"time"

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
