package daemon

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/timelog"
)

func restartFleet(t *testing.T, d *Daemon) *Daemon {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	must(t, store.Save(path, snapshot(d)))
	o := d.o
	o.Load = func() (model.State, error) { return store.Load(path) }
	restored, err := NewWith(o)
	must(t, err)
	t.Cleanup(func() {
		restored.mu.Lock()
		var panes []Pane
		for _, p := range restored.panes {
			panes = append(panes, p)
		}
		restored.mu.Unlock()
		closeAll(panes)
	})
	return restored
}

func TestFleetEscalationLadderOnceAfterRestart(t *testing.T) {
	for _, tc := range []struct{ from, preset, lane, startLane string }{
		{"Quick", "Fallback", "small", "small"},
		{"Fallback", "Deep", "big", "small"},
		{"Deep", "Deep", "big", "big"},
	} {
		t.Run(tc.from, func(t *testing.T) {
			now := time.Now()
			s := fleetSettings()
			s.Fleet.Escalate = "respawn"
			s.Fleet.Lanes[0].Fallbacks = []string{"Fallback"}
			s.Fleet.Lanes[2].Preset = "Deep"
			s.Presets = []config.AgentPreset{
				{Name: "Fallback", Agent: "claude", Args: []string{"--model", "opus"}},
				{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus", "--effort", "max"}},
			}
			d, _ := fleetDaemon(t, now, &s)
			must(t, d.setFleetPlan("p", model.FleetPlan{Tasks: []model.FleetTask{{ID: "task", Workspace: "w"}}}))
			d.mu.Lock()
			w := d.workspace("w")
			w.Lane.Driver, w.Lane.Model = tc.from, "sonnet"
			w.Lane.Name = tc.startLane
			d.fleetAttempt(w, nil, now)
			d.mu.Unlock()
			check := func(d *Daemon, head string) []escalation {
				d.mu.Lock()
				defer d.mu.Unlock()
				const key = "worker"
				d.st.PRs["w"] = model.PR{Number: 7, State: model.PROpen, Head: head, Checks: []model.Check{{Name: "ci", State: model.CheckFail}}}
				d.prs.sent[key] = []string{"h1", "h2"}
				return d.escalations(map[string]bool{key: true}, map[string]string{"w": key}, "respawn", now)
			}
			escalations := check(d, "h3")
			if len(escalations) != 1 {
				t.Fatalf("escalations = %+v", escalations)
			}
			d.escalate(t.Context(), s, escalations[0])
			st := snapshot(d)
			l := st.Workspace("w").Lane
			if slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.ID == "wa" }) || l.Name != tc.lane || l.Driver != tc.preset || l.PrevDriver != tc.from || l.PrevModel != "sonnet" ||
				!strings.Contains(l.RouteReason, "CI failed 3 times") || !strings.Contains(l.RouteReason, tc.preset) {
				t.Fatalf("after escalation: %+v", l)
			}
			again := restartFleet(t, d)
			if es := check(again, "h4"); len(es) != 0 {
				t.Fatalf("another escalation after restart: %+v", es)
			}
			st = snapshot(again)
			_, task, _ := st.FleetTaskOf("w")
			if task.Outcome == nil || !task.Outcome.Escalated || task.Outcome.Respawns != 1 ||
				!slices.Equal(task.Outcome.Drivers, []string{tc.from, tc.preset}) || !st.Workspace("w").Lane.Escalated {
				t.Fatalf("restored outcome: %+v", task.Outcome)
			}
		})
	}
}

func TestFleetOutcomeAcrossRestartAndDistinctHeads(t *testing.T) {
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	s := fleetRoutingSettings(config.RoutingStatic)
	d, _ := fleetDaemon(t, now, &s)
	path := filepath.Join(t.TempDir(), "timing.jsonl")
	log, err := timelog.Open(path)
	must(t, err)
	t.Cleanup(func() { log.Close(time.Second) })
	d.o.Timing = log
	repo := t.TempDir()
	must(t, d.setFleetPlan("p", model.FleetPlan{Tasks: []model.FleetTask{{ID: "task", Workspace: "w"}}}))
	d.mu.Lock()
	w := d.workspace("w")
	w.WorktreeRoot = repo
	w.Lane.Driver, w.Lane.Model, w.Lane.Effort = "Sol", "sol", "high"
	d.fleetAttempt(w, nil, now)
	d.mu.Unlock()
	record := func(d *Daemon, head string, state model.PRState, at time.Time) {
		d.mu.Lock()
		defer d.mu.Unlock()
		old, had := d.st.PRs["w"]
		pr := model.PR{Number: 7, State: state, Head: head}
		if state == model.PROpen {
			pr.Checks = []model.Check{{Name: "test", State: model.CheckFail}}
		}
		d.prMilestones(*d.workspace("w"), old, had, pr, at)
		d.st.PRs["w"] = pr
	}
	first := now.Add(time.Minute)
	record(d, "h1", model.PROpen, first)
	record(d, "h2", model.PROpen, first.Add(time.Minute))
	st := snapshot(d)
	_, task, _ := st.FleetTaskOf("w")
	if task.Outcome == nil || !task.Outcome.FirstPR.Equal(first) || !slices.Equal(task.Outcome.FailingHeads, []string{"h1", "h2"}) || st.Workspace("w").Lane.Outcome != nil {
		t.Fatalf("planned outcome %+v, lane %+v", task.Outcome, st.Workspace("w").Lane)
	}
	again := restartFleet(t, d)
	record(again, "h1", model.PROpen, first.Add(2*time.Minute))
	record(again, "h3", model.PRMerged, first.Add(3*time.Minute))
	must(t, again.patchFleetPlan("p", model.FleetPatch{Tasks: []model.FleetTask{{ID: "task", Title: "renamed"}}}))
	st = snapshot(again)
	_, task, _ = st.FleetTaskOf("w")
	if task.Outcome == nil || !task.Outcome.FirstPR.Equal(first) || !slices.Equal(task.Outcome.FailingHeads, []string{"h1", "h2"}) ||
		task.Outcome.Result != model.PRMerged || !slices.Equal(task.Outcome.Drivers, []string{"Sol"}) {
		t.Fatalf("restored task outcome %+v", task.Outcome)
	}

	log.Close(time.Second)
	lines, err := timelog.Read(path, now)
	must(t, err)
	var heads []string
	var prs, merges int
	for _, e := range lines {
		if e.Task != "task" || e.Attempt != 1 || e.Preset != "Sol" || e.ModelName != "sol" || e.Effort != "high" || e.V != 3 {
			t.Fatalf("timing metadata %+v", e)
		}
		switch e.Kind {
		case timelog.PR:
			prs++
		case timelog.Merged:
			merges++
			if e.FirstTry {
				t.Fatal("merge after two failed commits counted as first try")
			}
		case timelog.Checks:
			heads = append(heads, e.Head)
		}
	}
	if prs != 1 || merges != 1 || !slices.Equal(heads, []string{"h1", "h2"}) {
		t.Fatalf("events %+v", lines)
	}
	out, err := again.FleetOutcomes(repo)
	must(t, err)
	if !out.Partial || len(out.Presets) != 1 || out.Presets[0].CIBounces != 2 || out.Presets[0].MedianFirstPR != time.Minute {
		t.Fatalf("aggregate %+v", out)
	}
}

func TestFleetUnplannedOutcomeStaysOnLane(t *testing.T) {
	s := fleetRoutingSettings(config.RoutingStatic)
	f := &fakes{saved: model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Projects: []model.Project{{ID: "g", SessionID: "s", Root: t.TempDir(), Kind: model.ProjectGroup}},
	}}
	o := f.options()
	o.Fleet = func() config.Settings { return s }
	d, err := NewWith(o)
	must(t, err)
	must(t, d.newWorkspace(t.Context(), proto.NewWorkspace{ProjectID: "g", Name: "worker", Lane: "small", LaneBrief: "fix CI"}))
	restored := restartFleet(t, d)
	st := snapshot(restored)
	w := st.Workspaces[0]
	if w.Lane.Outcome == nil || w.Lane.Outcome.Started.IsZero() || !slices.Equal(w.Lane.Outcome.Drivers, []string{"Sol"}) {
		t.Fatalf("lane outcome %+v", w.Lane.Outcome)
	}
	restored.mu.Lock()
	panes := restored.removeWorkspace(w.ID)
	restored.mu.Unlock()
	closeAll(panes)
	if got := snapshot(restored).Closed; len(got) != 1 || got[0].Tab.Lane.Outcome == nil || got[0].Tab.Lane.Outcome.Result != "" {
		t.Fatalf("closed lane %+v", got)
	}
}

func TestFleetTabCloseKeepsPullRequestOutcome(t *testing.T) {
	for _, state := range []model.PRState{model.PROpen, model.PRClosed, model.PRMerged} {
		t.Run(string(state), func(t *testing.T) {
			now := time.Now()
			s := fleetSettings()
			d, _ := fleetDaemon(t, now, &s)
			must(t, d.setFleetPlan("p", model.FleetPlan{Tasks: []model.FleetTask{{ID: "task", Workspace: "w"}}}))
			d.mu.Lock()
			w := d.workspace("w")
			d.fleetAttempt(w, nil, now)
			d.prMilestones(*w, model.PR{}, false, model.PR{Number: 7, State: state}, now)
			before := d.fleetOutcome(*w)
			panes := d.removeWorkspace(w.ID)
			d.mu.Unlock()
			closeAll(panes)
			_, task, _ := snapshot(d).FleetTaskOf("w")
			if task.Outcome == nil || task.Outcome.Result != before.Result {
				t.Fatalf("closing the tab changed %q to %+v", before.Result, task.Outcome)
			}
		})
	}
}

func TestFleetFirstTryMergeExcludesGroupPR(t *testing.T) {
	now := time.Now().Add(-time.Hour)
	s := fleetSettings()
	d, _ := fleetDaemon(t, now, &s)
	log, err := timelog.Open(filepath.Join(t.TempDir(), "timing.jsonl"))
	must(t, err)
	t.Cleanup(func() { log.Close(time.Second) })
	d.o.Timing = log
	must(t, d.setFleetPlan("p", model.FleetPlan{
		Stacks: []model.FleetStack{{Name: "stack", Branch: "integration"}},
		Tasks:  []model.FleetTask{{ID: "task", Workspace: "w", Stack: "stack"}},
	}))
	d.mu.Lock()
	w := d.workspace("w")
	w.Lane.Driver = "Quick"
	d.fleetAttempt(w, nil, now)
	w.Branch = "integration"
	d.prMilestones(*w, model.PR{}, false, model.PR{Number: 7, State: model.PRMerged}, now.Add(time.Minute))
	out := d.fleetOutcome(*w)
	if !out.FirstPR.IsZero() || out.Result != "" {
		d.mu.Unlock()
		t.Fatalf("group PR credited to task: %+v", out)
	}
	w.Branch = "worker"
	d.prMilestones(*w, model.PR{}, false, model.PR{Number: 8, State: model.PRMerged}, now.Add(2*time.Minute))
	d.mu.Unlock()
	log.Close(time.Second)
	report, err := d.FleetOutcomes("/r")
	must(t, err)
	if len(report.Presets) != 1 || report.Presets[0].FirstTryMerges != 1 || report.Presets[0].MedianFirstPR != 2*time.Minute {
		t.Fatalf("worker merge: %+v", report)
	}
}

func TestFleetAgentRecordedAcrossRespawnAndRestart(t *testing.T) {
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	s := fleetSettings()
	s.Fleet.Escalate = "respawn"
	s.Fleet.Lanes[0].Fallbacks = []string{"Deep"}
	s.Presets = []config.AgentPreset{
		{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus"}},
	}
	d, _ := fleetDaemon(t, now, &s)
	path := filepath.Join(t.TempDir(), "timing.jsonl")
	log, err := timelog.Open(path)
	must(t, err)
	t.Cleanup(func() { log.Close(time.Second) })
	d.o.Timing = log
	repo := t.TempDir()
	must(t, d.setFleetPlan("p", model.FleetPlan{Tasks: []model.FleetTask{{ID: "task", Workspace: "w"}}}))

	d.mu.Lock()
	w := d.workspace("w")
	w.WorktreeRoot = repo
	w.Lane.Agent, w.Lane.Driver, w.Lane.Model, w.Lane.Effort = "designer", "Quick", "sonnet", "medium"
	d.fleetAttempt(w, nil, now)
	where := d.where(&d.st.Panes[1])
	if where.AgentName != "designer" {
		d.mu.Unlock()
		t.Fatalf("where.AgentName = %q, want designer", where.AgentName)
	}
	const key = "worker"
	d.st.PRs["w"] = model.PR{Number: 9, State: model.PROpen, Head: "h3", Checks: []model.Check{{Name: "ci", State: model.CheckFail}}}
	d.prs.sent[key] = []string{"h1", "h2"}
	es := d.escalations(map[string]bool{key: true}, map[string]string{"w": key}, "respawn", now.Add(time.Minute))
	d.mu.Unlock()
	if len(es) != 1 {
		t.Fatalf("escalations = %+v", es)
	}
	d.escalate(t.Context(), s, es[0])

	again := restartFleet(t, d)
	again.mu.Lock()
	w = again.workspace("w")
	if w.Lane.Agent != "designer" {
		again.mu.Unlock()
		t.Fatalf("lane agent after respawn+restart = %q, want designer", w.Lane.Agent)
	}
	again.prMilestones(*w, model.PR{Number: 9, State: model.PROpen}, true, model.PR{Number: 9, State: model.PRMerged}, now.Add(5*time.Minute))
	again.mu.Unlock()

	_, task, _ := snapshot(again).FleetTaskOf("w")
	if task.Outcome == nil || task.Outcome.Agent != "designer" {
		t.Fatalf("outcome agent = %+v", task.Outcome)
	}

	log.Close(time.Second)
	lines, err := timelog.Read(path, now)
	must(t, err)
	if len(lines) == 0 {
		t.Fatal("no timing lines written")
	}
	for _, e := range lines {
		if e.AgentName != "designer" {
			t.Fatalf("line missing agent: %+v", e)
		}
	}
	out, err := again.FleetOutcomes(repo)
	must(t, err)
	if len(out.Agents) != 2 {
		t.Fatalf("expected 2 agent/model rows (sonnet + opus), got %+v", out.Agents)
	}
}
