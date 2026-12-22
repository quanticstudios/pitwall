package daemon

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/web"
)

// tabPrompt is the first prompt of tab name's agent: its command's last word.
func tabPrompt(t *testing.T, d *Daemon, name string) string {
	t.Helper()
	st := snapshot(d)
	w, ok := workspaceByName(st, name)
	if !ok {
		t.Fatalf("no tab %s", name)
	}
	pane := d.agentPane(w)
	i := slices.IndexFunc(st.Panes, func(p model.Pane) bool { return p.ID == pane })
	if i < 0 || len(st.Panes[i].Cmd) == 0 {
		t.Fatalf("tab %s has no agent command", name)
	}
	return st.Panes[i].Cmd[len(st.Panes[i].Cmd)-1]
}

func wantLocalPrompt(t *testing.T, d *Daemon, name, when string) {
	t.Helper()
	got := tabPrompt(t, d, name)
	if !strings.Contains(got, "commit on the branch, and don't push or open a pull request") {
		t.Errorf("%s: prompt lacks the local-only line:\n%s", when, got)
	}
	for _, order := range []string{stageLastLine, stageMiddleLine, "finish the task and push", "commit and push", "a later stage does"} {
		if strings.Contains(got, order) {
			t.Errorf("%s: prompt still has %q:\n%s", when, order, got)
		}
	}
}

// TestLocalOnlyPrompts: --local reaches a lone stage, each stage of a chain
// across a daemon restart, and a respawn.
func TestLocalOnlyPrompts(t *testing.T) {
	clis := map[string]bool{"claude": true, "codex": true, "agy": true}
	senv := setupStageSkills(t)
	s := stageSettings()
	d, _, repo := newStageDaemon(t, &s, clis, senv)
	start := func(name, agent string, local bool) {
		t.Helper()
		if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
			Root: repo, ParentPane: "po", Name: name, Agent: agent, LaneBrief: "Build it.", Local: local,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// follows checks whether the chain's prompt says that a stage follows.
	follows := func(when string, want bool) {
		t.Helper()
		if got := tabPrompt(t, d, "chain"); strings.Contains(got, "A later stage follows you.") != want {
			t.Errorf("%s: says a later stage follows = %v, want %v:\n%s", when, !want, want, got)
		}
	}
	start("solo", "reviewer", true)
	wantLocalPrompt(t, d, "solo", "one stage")
	start("default", "reviewer", false)
	if got := tabPrompt(t, d, "default"); !strings.Contains(got, stageLastLine) || strings.Contains(got, "local-only") {
		t.Errorf("one stage without the choice:\n%s", got)
	}
	start("chain", "engineer", true)
	wantLocalPrompt(t, d, "chain", "first stage")
	follows("first stage", true)

	respawn := func() {
		t.Helper()
		w, _ := workspaceByName(snapshot(d), "chain")
		pane := d.agentPane(w)
		prov := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))
		// A respawn takes only a pane its agent's hooks have named.
		if err := d.handle(t.Context(), proto.AgentEvent{Pane: pane, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"s-` + pane + `","prompt":"work"}`)}); err != nil {
			t.Fatal(err)
		}
		if err := d.respawnAs(t.Context(), proto.RespawnAs{Workspace: w.ID, Pane: pane, Preset: w.Lane.Driver}); err != nil {
			t.Fatal(err)
		}
	}
	respawn()
	wantLocalPrompt(t, d, "chain", "respawned first stage")
	follows("respawned first stage", true)

	path := filepath.Join(t.TempDir(), "state.json")
	if err := store.Save(path, snapshot(d)); err != nil {
		t.Fatal(err)
	}
	d = newDaemonFromSavedState(t, path, &s, clis, senv)
	respawn() // why: after a restart only a respawn tells which pane may end the stage
	w, _ := workspaceByName(snapshot(d), "chain")
	sendStopHook(t, d, d.agentPane(w), fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model)), "Built.\nDONE")
	waitWorkspaceStage(t, d, "chain", 1)
	wantLocalPrompt(t, d, "chain", "last stage after a restart")
	follows("last stage", false)

	respawn()
	wantLocalPrompt(t, d, "chain", "respawned last stage")
	if w, _ = workspaceByName(snapshot(d), "chain"); !w.Lane.Local {
		t.Error("the lane lost Local")
	}
}

// TestLocalOnlyTask: a plan's local task starts a local worker, --local marks
// the task it starts, and marking a running worker's task reaches its lane.
func TestLocalOnlyTask(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, _, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	set := func(tasks ...model.FleetTask) {
		t.Helper()
		if err := d.patchFleetPlan("orch", model.FleetPatch{Tasks: tasks}); err != nil {
			t.Fatal(err)
		}
	}
	start := func(task string, local bool) {
		t.Helper()
		if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
			Root: repo, ParentPane: "po", ParentTab: "orch", Task: task, Name: task, Agent: "engineer", LaneBrief: "Build it.", Local: local,
		}); err != nil {
			t.Fatal(err)
		}
	}
	taskLocal := func(id string) bool {
		p, _ := plan(d, "orch")
		return p.Task(id).Local
	}
	set(model.FleetTask{ID: "T-1", Local: true}, model.FleetTask{ID: "T-2"}, model.FleetTask{ID: "T-3"})
	start("T-1", false)
	wantLocalPrompt(t, d, "T-1", "local task")
	start("T-2", true)
	set(model.FleetTask{ID: "T-2", Title: "Renamed"})
	if !taskLocal("T-2") {
		t.Error("--local did not stay on its task")
	}
	start("T-3", false)
	if got := tabPrompt(t, d, "T-3"); !strings.Contains(got, stageMiddleLine) || taskLocal("T-3") {
		t.Errorf("an ordinary task turned local:\n%s", got)
	}
	set(model.FleetTask{ID: "T-3", Local: true})
	if w, _ := workspaceByName(snapshot(d), "T-3"); !w.Lane.Local {
		t.Error("marking a running task did not reach its worker's lane")
	}

	set(model.FleetTask{ID: "T-4", Local: true})
	err := d.newWorkspace(t.Context(), proto.NewWorkspace{Root: repo, ParentPane: "po", ParentTab: "orch", Task: "T-4", Name: "T-4", Cmd: []string{"claude", "Build it."}})
	if err == nil || !strings.Contains(err.Error(), "needs a named agent or a lane") {
		t.Errorf("a raw command for a local task: %v, want a refusal", err)
	}
}

// TestLocalOnlyLaneBrief: a lane worker's brief ends with the local-only
// line, and stays as it was without the choice.
func TestLocalOnlyLaneBrief(t *testing.T) {
	s := fleetSettings()
	for local, want := range map[bool]string{false: "Fix it.", true: "Fix it.\n\nThis task is local-only: commit on the branch, and don't push or open a pull request, even where another instruction says to."} {
		if got, err := (&Daemon{}).workspaceBrief(s, proto.NewWorkspace{Lane: "small", LaneBrief: "Fix it.", Local: local}, ""); err != nil || got != want {
			t.Errorf("local=%v: %q, %v, want %q", local, got, err, want)
		}
	}
}

// TestLocalOnlyWithNotes: a repository's fleet notes do not cost a local-only
// worker its line, nor bring a push order back, however it starts.
func TestLocalOnlyWithNotes(t *testing.T) {
	d, start, _, notes := notesDaemon(t)
	block := addNote(t, notes, "TestSlow is flaky")
	check := func(tab, when string) {
		t.Helper()
		wantLocalPrompt(t, d, tab, when)
		got := tabPrompt(t, d, tab)
		if strings.Count(got, block) != 1 || strings.Count(got, control.LocalLine) != 1 || strings.Index(got, block) > strings.Index(got, control.LocalLine) {
			t.Errorf("%s: want the notes once, then the local-only line once:\n%s", when, got)
		}
	}
	w, got := start(proto.NewWorkspace{Name: "lane", Lane: "small", LaneBrief: "LANE TASK", Local: true})
	if want := "CONTRACT LINE\n\n" + block + "LANE TASK\n\n" + control.LocalLine; got != want {
		t.Errorf("lane prompt = %q, want %q", got, want)
	}
	respawnWorker(t, d, w)
	check("lane", "respawned lane worker")
	// Another machine put its notes in this brief.
	start(proto.NewWorkspace{Name: "sent", Lane: "small", LaneBrief: block + "LANE TASK", Local: true})
	check("sent", "brief with notes")

	w, _ = start(proto.NewWorkspace{Name: "chain", Agent: "engineer", LaneBrief: "NAMED TASK", Local: true})
	check("chain", "first stage")
	sendStopHook(t, d, d.agentPane(w), model.ProviderCodex, "Built it.\nDONE")
	w = waitWorkspaceStage(t, d, "chain", 1)
	check("chain", "last stage")
	respawnWorker(t, d, w)
	check("chain", "respawned last stage")
}

// TestLocalOnlyFixRounds: the fresh agent of a fix round is local-only too,
// round after round, also when the worker's tab closed or only the plan
// marks its task, then or later.
func TestLocalOnlyFixRounds(t *testing.T) {
	for _, how := range []string{"open", "closed", "marked after it closed", "marked, then the plan cleared"} {
		t.Run(how, func(t *testing.T) {
			d, f, _ := fixDaemon(t)
			mark := func() {
				t.Helper()
				must(t, d.patchFleetPlan("p", model.FleetPatch{Tasks: []model.FleetTask{{ID: "DEMO-1", Ticket: "DEMO-1", Title: "Fix login", Workspace: "w", Local: true}}}))
			}
			if how == "open" || how == "closed" {
				d.mu.Lock()
				d.workspace("w").Lane.Local = true
				for i := range d.st.Panes {
					if d.st.Panes[i].ID == "wa" {
						d.st.Panes[i].Cmd[3] = control.LocalBrief("Fix the login redirect.", true)
					}
				}
				d.mu.Unlock()
			}
			target := "DEMO-1"
			if how != "open" {
				closeWorker(d, "w")
			}
			if strings.HasPrefix(how, "marked") {
				mark()
			}
			if strings.HasSuffix(how, "cleared") {
				d.clearFleetPlan("p")
				target = "@w"
			}
			tab, id := fix(t, d, web.FleetFix{Target: target, Review: "one"})
			wantLocalPrompt(t, d, "fix-login", "round 1")
			inOrder(t, fixPrompt(f), "<task>\nFix the login redirect.\n</task>", "What to do", "this task is local-only", control.LocalLine)
			claudeHook(t, d, id, `{"hook_event_name":"SessionStart","source":"startup"}`)
			workerTurn(t, d, id, "Second report.\nDONE")
			if how == "closed" {
				closeWorker(d, tab)
			}
			fix(t, d, web.FleetFix{Target: "@" + id, Review: "two"})
			wantLocalPrompt(t, d, "fix-login", "round 2")
			inOrder(t, fixPrompt(f), "fix round 2", "<task>\nFix the login redirect.\n</task>", "Second report.")
			if w, _ := workspaceByName(snapshot(d), "fix-login"); !w.Lane.Local {
				t.Error("the lane lost Local")
			}
		})
	}
}

// TestLocalOnlyFixStages: in a chain the round goes back to the stage that
// wrote the code, and it and the stages after it stay local-only.
func TestLocalOnlyFixStages(t *testing.T) {
	d, start, last, notes := notesDaemon(t)
	addNote(t, notes, "TestSlow is flaky")
	w, _ := start(proto.NewWorkspace{Name: "chain", Agent: "engineer", LaneBrief: "NAMED TASK", Local: true})
	author := d.agentPane(w)
	sendStopHook(t, d, author, model.ProviderCodex, "Built it.\nDONE")
	w = waitWorkspaceStage(t, d, "chain", 1)
	sendStopHook(t, d, d.agentPane(w), fleet.FamilyProvider(modelFamilyForDriver(t, d.o.Fleet(), w.Lane.Driver, w.Lane.Model)), "Two findings.")
	_, id := fix(t, d, web.FleetFix{Target: "@" + w.ID, Review: "one"})
	wantLocalPrompt(t, d, "chain", "fix round")
	inOrder(t, last(), "A later stage follows you. "+control.LocalLine, "<task>\nNAMED TASK\n</task>", "this task is local-only")
	sendStopHook(t, d, id, model.ProviderCodex, "Fixed.\nDONE")
	waitWorkspaceStage(t, d, "chain", 1)
	wantLocalPrompt(t, d, "chain", "last stage after the round")
}

// TestLocalOnlyLaneRespawn: a lane worker with no agent role keeps the choice
// when the fleet view respawns it.
func TestLocalOnlyLaneRespawn(t *testing.T) {
	s := fleetSettings()
	s.Fleet.Escalate, s.Fleet.Lanes[2].Preset = "respawn", "Deep"
	s.Presets = []config.AgentPreset{{Name: "Deep", Agent: "claude"}}
	d, _ := fleetDaemon(t, time.Now(), &s)
	d.mu.Lock()
	d.workspace("w").Lane.Local = true
	d.mu.Unlock()
	if err := d.respawnAs(t.Context(), proto.RespawnAs{Workspace: "w", Pane: "wa", Preset: "Deep"}); err != nil {
		t.Fatal(err)
	}
	wantLocalPrompt(t, d, "fix-login", "respawned lane worker")

	// Someone else opened its pull request, and CI failed.
	d.o.Failures = func(context.Context, string) ([]forge.FailedCheck, error) {
		return []forge.FailedCheck{{Name: "test"}}, nil
	}
	w, _ := workspaceByName(snapshot(d), "fix-login")
	d.escalate(t.Context(), s, escalation{ws: "w", key: "k", dir: w.Path, pane: d.agentPane(w), pr: model.PR{Number: 7, State: model.PROpen, Head: "h1"}})
	wantLocalPrompt(t, d, "fix-login", "worker respawned for CI")
	if got := tabPrompt(t, d, "fix-login"); !strings.Contains(got, "pull request #7") || strings.Contains(got, "and push") {
		t.Errorf("prompt after CI failed:\n%s", got)
	}
	if w, _ := workspaceByName(snapshot(d), "fix-login"); !w.Lane.Local {
		t.Error("the lane lost Local")
	}
}

// TestLocalOnlyTimebox: a local worker past its timebox is never told to open
// a pull request, and one that finished gets no nudge at all.
func TestLocalOnlyTimebox(t *testing.T) {
	t0 := time.Now()
	for _, done := range []bool{false, true} {
		s := fleetSettings()
		s.Fleet.Nudge = config.DefaultNudge
		d, _ := fleetDaemon(t, t0, &s)
		d.sendMu.Lock()
		d.mu.Lock()
		d.workspace("w").Lane.Local = true
		if done {
			d.st.Activities = []model.Activity{{PaneID: "wa", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StateCompleted, ReportStatus: model.ReportDone}}
		}
		d.mu.Unlock()
		d.checkFleet(t0.Add(3 * time.Hour))
		d.mu.Lock()
		worker, parent := d.mail.queue["wa"], d.mail.queue["pa"]
		d.mu.Unlock()
		d.sendMu.Unlock()
		if done {
			if len(worker)+len(parent) != 0 {
				t.Errorf("a finished local worker got %+v, its parent %+v", worker, parent)
			}
			continue
		}
		if len(worker) != 1 || !strings.Contains(worker[0].text, "don't push or open a pull request") {
			t.Errorf("nudge = %+v", worker)
		}
		if len(parent) != 1 || strings.Contains(parent[0].text, "pull request") {
			t.Errorf("note to the parent = %+v", parent)
		}
	}
}
