package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/form"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/skills"
	"github.com/quanticstudios/pitwall/internal/store"
)

func setupStageSkills(t *testing.T) skills.Env {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	codexDir := filepath.Join(home, ".codex")
	agyDir := filepath.Join(home, ".gemini", "config")
	allSkills := []string{"pitwall", "ux-ui", "agent-desktop", "modern-web-guidance", "code-review", "verify-and-stop", "tdd"}
	for _, root := range []string{
		filepath.Join(claudeDir, "skills"),
		filepath.Join(codexDir, "skills"),
		filepath.Join(agyDir, "skills"),
	} {
		for _, name := range allSkills {
			writeSkillFile(t, root, name, "BODY_"+strings.ToUpper(name))
		}
	}
	return skills.Env{Home: home, ConfigHome: filepath.Join(home, ".config"), ClaudeConfigDir: claudeDir, CodexHome: codexDir}
}

func stageSettings() config.Settings {
	return config.Settings{
		AgentSkills: []string{"pitwall"},
		Fleet:       config.FleetSettings{On: true},
		Presets: []config.AgentPreset{
			{Name: "Opus high", Agent: "claude", Args: []string{"--model", "claude-opus-5-5", "--effort", "high"}},
			{Name: "Sonnet high", Agent: "claude", Args: []string{"--model", "claude-sonnet-5-5", "--effort", "high"}},
			{Name: "Sol high", Agent: "codex", Args: []string{"-m", "gpt-6.2-sol", "-c", "model_reasoning_effort=high"}},
			{Name: "Sol medium", Agent: "codex", Args: []string{"-m", "gpt-6.2-sol", "-c", "model_reasoning_effort=medium"}},
			{Name: "Neon high", Agent: "agy", Args: []string{"--model", "gemini-4-neon", "--effort", "high"}},
			{Name: "Neon medium", Agent: "agy", Args: []string{"--model", "gemini-4-neon", "--effort", "medium"}},
		},
	}
}

func newStageDaemon(t *testing.T, s *config.Settings, clis map[string]bool, senv skills.Env, edit ...func(*Options)) (*Daemon, *fakes, string) {
	t.Helper()
	d, f, repo := newCastDaemon(t, s, clis, senv, edit...)
	d.o.Derive = agent.Derive
	d.o.SessionID = agent.SessionID
	return d, f, repo
}

func sendStopHook(t *testing.T, d *Daemon, paneID string, prov model.Provider, msg string) {
	t.Helper()
	// Start the turn first so repeated Stop hooks on the same pane mirror a real agent turn.
	startPayload, _ := json.Marshal(map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": "sess-" + paneID, "prompt": "work"})
	if err := d.handle(t.Context(), proto.AgentEvent{Pane: paneID, Provider: prov, Payload: startPayload}); err != nil {
		t.Fatalf("UserPromptSubmit hook on %s: %v", paneID, err)
	}
	payload, err := json.Marshal(map[string]any{
		"hook_event_name":        "Stop",
		"session_id":             "sess-" + paneID,
		"last_assistant_message": msg,
		"background_tasks":       []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.handle(t.Context(), proto.AgentEvent{Pane: paneID, Provider: prov, Payload: payload}); err != nil {
		t.Fatalf("Stop hook on %s: %v", paneID, err)
	}
}

func workspaceByName(st model.State, name string) (model.Workspace, bool) {
	for _, w := range st.Workspaces {
		if w.Name == name {
			return w, true
		}
	}
	return model.Workspace{}, false
}

func waitWorkspaceStage(t *testing.T, d *Daemon, wsName string, wantIdx int) model.Workspace {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		d.worktreeJobs.Wait()
		st := snapshot(d)
		if w, ok := workspaceByName(st, wsName); ok && w.Lane.StageIndex == wantIdx {
			return w
		}
		time.Sleep(10 * time.Millisecond)
	}
	st := snapshot(d)
	w, _ := workspaceByName(st, wsName)
	t.Fatalf("workspace %s stage index = %d (agent=%s notice=%q), want %d", wsName, w.Lane.StageIndex, w.Lane.Agent, st.Notice, wantIdx)
	return model.Workspace{}
}

func modelFamilyForDriver(t *testing.T, s config.Settings, driver, modelName string) string {
	t.Helper()
	if id := fleet.MatchModelID("", modelName); id != "" {
		if m, ok := roster.ModelByID(id); ok {
			return m.Family
		}
	}
	p, ok := s.FindPreset(driver)
	if !ok {
		t.Fatalf("no preset %q", driver)
	}
	return fleet.ProviderFamily(model.Provider(p.Agent))
}

func TestStageDesignerSignOffBuildAndFullChain(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-3600-card", Agent: "designer",
		FleetMeta: model.FleetMeta{Ticket: "ENG-3600"},
		LaneBrief: "Design the settings card.",
	}); err != nil {
		t.Fatalf("designer start: %v", err)
	}

	st := snapshot(d)
	w, ok := workspaceByName(st, "eng-3600-card")
	if !ok {
		t.Fatal("designer workspace missing")
	}
	if w.Lane.Agent != "designer" || w.Lane.StageIndex != 0 {
		t.Fatalf("initial lane = %+v", w.Lane)
	}
	if got := w.Lane.StageChain(); got != "designer ● → frontend → reviewer → qa" {
		t.Fatalf("initial StageChain = %q", got)
	}
	desPane := d.agentPane(w)

	// Write a design spec and screenshots into the worktree.
	designDir := filepath.Join(w.Path, "design")
	if err := os.MkdirAll(designDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(designDir, "ENG-3600.md"), []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(designDir, "empty.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(designDir, "error.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Progress message without DONE must not open sign-off.
	sendStopHook(t, d, desPane, model.ProviderClaude, "Working on the wireframe.")
	if fm := formOf(snapshot(d), stageSignOffFormID(w.ID)); fm != nil {
		t.Fatalf("non-DONE turn opened sign-off form: %+v", fm)
	}

	// Designer reports DONE -> sign-off form opens over its tab.
	designerReport := "Designed the settings card in `design/ENG-3600.md`.\n![Empty](design/empty.png)\nDONE"
	sendStopHook(t, d, desPane, model.ProviderClaude, designerReport)

	st = snapshot(d)
	fm := formOf(st, stageSignOffFormID(w.ID))
	if fm == nil || !fm.Waits || fm.WorkspaceID != w.ID || fm.PaneID != desPane {
		t.Fatalf("sign-off form missing or wrong: %+v", fm)
	}
	parsed, err := form.Parse([]byte(fm.Spec))
	if err != nil {
		t.Fatalf("sign-off form spec failed to parse: %v\n%s", err, fm.Spec)
	}
	var imgSrcs []string
	for _, it := range parsed.Items {
		if it.Kind == form.Image {
			imgSrcs = append(imgSrcs, it.Src)
		}
	}
	if !slices.Equal(imgSrcs, []string{"design/empty.png", "design/error.png"}) {
		t.Fatalf("sign-off screenshots = %v, want [design/empty.png design/error.png]", imgSrcs)
	}
	if !strings.Contains(fm.Spec, "Designed the settings card") || !strings.Contains(fm.Spec, "design/ENG-3600.md") {
		t.Fatalf("sign-off form missing summary or spec:\n%s", fm.Spec)
	}
	// Waiting sign-off form makes the pane activity a question.
	if a := activityOf(st, desPane); a == nil || a.State != model.StateAwaitingInput {
		t.Fatalf("designer activity while form open = %+v, want awaiting-input", a)
	}

	// Click "Build it" through proto.FormAnswer.
	if err := d.handle(t.Context(), proto.FormAnswer{ID: fm.ID, Answers: `{"button":"build","note":""}`}); err != nil {
		t.Fatalf("Build it answerForm: %v", err)
	}
	w = waitWorkspaceStage(t, d, "eng-3600-card", 1)
	st = snapshot(d)
	if formOf(st, fm.ID) != nil {
		t.Fatal("sign-off form still open after Build it")
	}
	if w.Lane.Agent != "frontend" || w.Lane.StageIndex != 1 {
		t.Fatalf("after Build it: lane = %+v, want frontend stage 1", w.Lane)
	}
	if got := w.Lane.StageChain(); got != "designer ✓ → frontend ● → reviewer → qa" {
		t.Fatalf("StageChain = %q", got)
	}
	if got := w.Lane.SpecPath(); got != "design/ENG-3600.md" {
		t.Fatalf("SpecPath = %q, want design/ENG-3600.md", got)
	}
	if w.Lane.Outcome != nil && w.Lane.Outcome.Respawns != 0 {
		t.Fatalf("stage hand-off should not count as CI respawn: %+v", w.Lane.Outcome)
	}
	// Designer pane was replaced by a new frontend pane in the same worktree.
	fePane := d.agentPane(w)
	if fePane == "" || fePane == desPane {
		t.Fatalf("frontend pane = %q, designer pane = %q (want replacement)", fePane, desPane)
	}
	feFake := f.panes[len(f.panes)-1]
	if feFake.cfg.Cwd != w.Path {
		t.Fatalf("frontend dir = %q, want same worktree %q", feFake.cfg.Cwd, w.Path)
	}
	fePrompt := feFake.cfg.Cmd[len(feFake.cfg.Cmd)-1]
	for _, wantSub := range []string{"design/ENG-3600.md", "Designed the settings card", "You are the fleet's frontend engineer."} {
		if !strings.Contains(fePrompt, wantSub) {
			t.Errorf("frontend first prompt missing %q:\n%s", wantSub, fePrompt)
		}
	}
	// ls --json reflects current stage and chain.
	rows := control.Tabs(st, "s1", nil)
	var cardRow control.Tab
	for _, r := range rows {
		if r.ID == w.ID {
			cardRow = r
		}
	}
	if cardRow.Stage != "frontend" || cardRow.StageChain != "designer ✓ → frontend ● → reviewer → qa" || !slices.Equal(cardRow.Stages, []string{"designer", "frontend", "reviewer", "qa"}) {
		t.Fatalf("ls --json row = %+v", cardRow)
	}
	feModel := w.Lane.Stages[1].Model
	feFamily := modelFamilyForDriver(t, s, w.Lane.Driver, feModel)
	feProv := fleet.FamilyProvider(feFamily)

	// Frontend reports DONE -> automatic hand-off to reviewer from another family!
	sendStopHook(t, d, fePane, feProv, "Implemented settings card per design/ENG-3600.md.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-3600-card", 2)
	if w.Lane.Agent != "reviewer" || w.Lane.StageChain() != "designer ✓ → frontend ✓ → reviewer ● → qa" {
		t.Fatalf("reviewer stage = %+v", w.Lane)
	}
	revFamily := modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Stages[2].Model)
	if revFamily == feFamily {
		t.Fatalf("reviewer family %q == frontend author family %q (driver=%s reason=%s)", revFamily, feFamily, w.Lane.Driver, w.Lane.RouteReason)
	}
	if w.Lane.RouteReason != "other-family" {
		t.Fatalf("reviewer route reason = %q, want other-family", w.Lane.RouteReason)
	}
	revPane := d.agentPane(w)
	if revPane == "" || revPane == fePane {
		t.Fatalf("reviewer pane = %q, want replacement of %q", revPane, fePane)
	}
	revPrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.Contains(revPrompt, "Implemented settings card") || !strings.Contains(revPrompt, "design/ENG-3600.md") {
		t.Fatalf("reviewer prompt missing history:\n%s", revPrompt)
	}

	// Reviewer reports DONE -> automatic hand-off to QA!
	sendStopHook(t, d, revPane, fleet.FamilyProvider(revFamily), "SHIP: looks clean.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-3600-card", 3)
	if w.Lane.Agent != "qa" || w.Lane.StageChain() != "designer ✓ → frontend ✓ → reviewer ✓ → qa ●" {
		t.Fatalf("qa stage = %+v", w.Lane)
	}
	qaPane := d.agentPane(w)
	qaFamily := modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Stages[3].Model)

	// QA reports DONE -> chain ends, no new pane, lane reads done!
	paneCountBefore := len(f.panes)
	sendStopHook(t, d, qaPane, fleet.FamilyProvider(qaFamily), "6 of 6 pass.\nDONE")
	d.worktreeJobs.Wait()
	st = snapshot(d)
	w, _ = workspaceByName(st, "eng-3600-card")
	if w.Lane.StageIndex != 4 || w.Lane.CurrentStage() != "done" {
		t.Fatalf("end of chain lane = %+v", w.Lane)
	}
	if got := w.Lane.StageChain(); got != "designer ✓ → frontend ✓ → reviewer ✓ → qa ✓" {
		t.Fatalf("final StageChain = %q", got)
	}
	if len(f.panes) != paneCountBefore {
		t.Fatalf("QA DONE spawned extra pane: %d -> %d", paneCountBefore, len(f.panes))
	}
	if got := st.WorkerLaneState(w); got != model.LaneDone {
		t.Fatalf("WorkerLaneState after final stage DONE = %q, want %q", got, model.LaneDone)
	}
}

func TestStageSignOffSendBackStaysOnDesigner(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "design-revise", Agent: "designer", LaneBrief: "Design modal.",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "design-revise")
	desPane := d.agentPane(w)
	desFake := f.panes[len(f.panes)-1]

	// Designer reports DONE -> sign-off form opens.
	sendStopHook(t, d, desPane, model.ProviderClaude, "Draft 1 ready.\nDONE")
	fm := formOf(snapshot(d), stageSignOffFormID(w.ID))
	if fm == nil {
		t.Fatal("sign-off form did not open")
	}

	// Send back with a note -> note queued/delivered to designer, stage stays on designer.
	if err := d.handle(t.Context(), proto.FormAnswer{
		ID:      fm.ID,
		Answers: `{"button":"send-back","note":"Make the header padding 24px."}`,
	}); err != nil {
		t.Fatalf("Send back answerForm: %v", err)
	}

	st := snapshot(d)
	w, _ = workspaceByName(st, "design-revise")
	if w.Lane.Agent != "designer" || w.Lane.StageIndex != 0 || w.Lane.SignOff != nil {
		t.Fatalf("after Send back: lane = %+v", w.Lane)
	}
	if d.agentPane(w) != desPane {
		t.Fatalf("Send back replaced designer pane %s with %s", desPane, d.agentPane(w))
	}

	// Wait for pitwall send delivery to type the note into the designer's pane.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		desFake.mu.Lock()
		typed := string(desFake.input)
		desFake.mu.Unlock()
		if strings.Contains(typed, "Make the header padding 24px.") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	desFake.mu.Lock()
	typed := string(desFake.input)
	desFake.mu.Unlock()
	if !strings.Contains(typed, "Make the header padding 24px.") {
		t.Fatalf("designer pane never received Send back note; written=%q queued=%d", typed, snapshot(d).Queued[desPane])
	}

	// Designer revises and reports DONE again -> sign-off form opens again.
	sendStopHook(t, d, desPane, model.ProviderClaude, "Draft 2 with 24px header padding.\nDONE")
	fm2 := formOf(snapshot(d), stageSignOffFormID(w.ID))
	if fm2 == nil || !strings.Contains(fm2.Spec, "Draft 2 with 24px header padding.") {
		t.Fatalf("second sign-off form missing updated summary: %+v", fm2)
	}
}

func TestStageEndOfChainNoHandsOff(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	// Custom agent with empty hands_off_to.
	agentDir := filepath.Join(repo, ".pitwall", "agents")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "solo.md"), []byte("---\nname: solo\ntitle: Solo\ncolor: \"#123456\"\nranks_by: {intel: 1, ui_taste: 0, writing: 0, cost: 2}\neffort: high\nlane: small\nskills: []\n---\nWork alone and end with DONE.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "solo-job", Agent: "solo", LaneBrief: "Do one thing.",
	}); err != nil {
		t.Fatalf("solo start: %v", err)
	}
	w, _ := workspaceByName(snapshot(d), "solo-job")
	paneID := d.agentPane(w)
	before := len(f.panes)
	prov := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))

	sendStopHook(t, d, paneID, prov, "All set.\nDONE")
	d.worktreeJobs.Wait()

	st := snapshot(d)
	w, _ = workspaceByName(st, "solo-job")
	if len(f.panes) != before {
		t.Fatalf("solo agent spawned a next stage: %d -> %d", before, len(f.panes))
	}
	if len(st.Forms) != 0 {
		t.Fatalf("solo agent opened a form: %+v", st.Forms)
	}
	if w.Lane.CurrentStage() != "done" || st.WorkerLaneState(w) != model.LaneDone {
		t.Fatalf("solo end state: stage=%q laneState=%q", w.Lane.CurrentStage(), st.WorkerLaneState(w))
	}
}

func TestStageSurvivesRestartAndOldStateLoads(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, _, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	// Force frontend onto neon (Gemini) via cycle cast so we also verify reviewer family after restart.
	if err := d.castFleetPlan("orch", map[string]string{"frontend": "neon"}, false); err != nil {
		t.Fatal(err)
	}
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-3601-restart", Agent: "designer",
		FleetMeta: model.FleetMeta{Ticket: "ENG-3601"},
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng-3601-restart")
	desPane := d.agentPane(w)

	// Designer reports DONE -> sign-off form opens; save state BEFORE signing off to test restart during sign-off.
	sendStopHook(t, d, desPane, model.ProviderClaude, "Spec at design/ENG-3601.md.\nDONE")
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := store.Save(statePath, snapshot(d)); err != nil {
		t.Fatalf("store.Save during sign-off: %v", err)
	}

	// Restart daemon from saved state while sign-off was pending -> form reopens automatically.
	restarted1 := newDaemonFromSavedState(t, statePath, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	st1 := snapshot(restarted1)
	fm := formOf(st1, stageSignOffFormID(w.ID))
	if fm == nil || !fm.Waits {
		t.Fatalf("sign-off form did not reopen after restart: forms=%+v", st1.Forms)
	}

	// Press Build it on restarted daemon -> advances to frontend (neon).
	if err := restarted1.handle(t.Context(), proto.FormAnswer{ID: fm.ID, Answers: `{"button":"build","note":""}`}); err != nil {
		t.Fatalf("Build it after restart: %v", err)
	}
	w1 := waitWorkspaceStage(t, restarted1, "eng-3601-restart", 1)
	if w1.Lane.Agent != "frontend" || w1.Lane.StageIndex != 1 || w1.Lane.Stages[1].Model != "neon" {
		t.Fatalf("frontend after restart = %+v", w1.Lane)
	}

	// Save state in the middle of the frontend stage, then restart a second daemon!
	if err := store.Save(statePath, snapshot(restarted1)); err != nil {
		t.Fatalf("store.Save mid-frontend: %v", err)
	}
	restarted2 := newDaemonFromSavedState(t, statePath, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	w2, ok := workspaceByName(snapshot(restarted2), "eng-3601-restart")
	if !ok {
		t.Fatal("workspace missing after second restart")
	}
	if w2.Lane.Agent != "frontend" || w2.Lane.StageIndex != 1 || w2.Lane.StageChain() != "designer ✓ → frontend ● → reviewer → qa" || w2.Lane.SpecPath() != "design/ENG-3601.md" {
		t.Fatalf("stage did not survive restart: %+v", w2.Lane)
	}

	// Frontend reports DONE on restarted2 -> reviewer avoids Gemini (frontend's family)!
	fePane := restarted2.agentPane(w2)
	sendStopHook(t, restarted2, fePane, model.ProviderAntigravity, "Frontend complete.\nDONE")
	w2 = waitWorkspaceStage(t, restarted2, "eng-3601-restart", 2)
	if w2.Lane.Agent != "reviewer" || w2.Lane.RouteReason != "other-family" {
		t.Fatalf("reviewer after restart = %+v", w2.Lane)
	}
	if fam := modelFamilyForDriver(t, s, w2.Lane.Driver, w2.Lane.Stages[2].Model); fam == "gemini" {
		t.Fatalf("reviewer reused frontend family %q after restart", fam)
	}

	// Old state.json (v10 without Stages/StageIndex/SignOff) must still load cleanly.
	oldPath := filepath.Join(t.TempDir(), "old-state.json")
	oldJSON := `{
  "format_version": 10,
  "state": {
    "Sessions": [{"ID": "s1", "Name": "work", "Order": ["w1"]}],
    "Workspaces": [{
      "ID": "w1", "SessionID": "s1", "Name": "legacy", "NameSet": true, "Path": "` + filepath.ToSlash(repo) + `",
      "Lane": {"Name": "normal", "Agent": "designer", "Driver": "Opus high"},
      "Tabs": [{"ID": "t1", "Layout": {"Pane": "p1"}}], "ActiveTab": "t1"
    }],
    "Panes": [{"ID": "p1", "WorkspaceID": "w1", "Cwd": "` + filepath.ToSlash(repo) + `"}]
  }
}`
	if err := os.WriteFile(oldPath, []byte(oldJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(oldPath)
	if err != nil {
		t.Fatalf("store.Load legacy state failed: %v", err)
	}
	if len(loaded.Workspaces) != 1 || loaded.Workspaces[0].Lane.Agent != "designer" || len(loaded.Workspaces[0].Lane.Stages) != 0 {
		t.Fatalf("loaded legacy workspace = %+v", loaded.Workspaces)
	}
}

func TestStageReviewerFamilyMatchesFrontendAuthor(t *testing.T) {
	// Designer runs on opus (claude), frontend is cast to opus (claude) -> reviewer avoids claude.
	senv := setupStageSkills(t)
	s := stageSettings()
	d, _, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	if err := d.castFleetPlan("orch", map[string]string{"frontend": "opus"}, false); err != nil {
		t.Fatal(err)
	}
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-fam-claude", Agent: "designer",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng-fam-claude")
	sendStopHook(t, d, d.agentPane(w), model.ProviderClaude, "Design done.\nDONE")
	if err := d.handle(t.Context(), proto.FormAnswer{ID: stageSignOffFormID(w.ID), Answers: `{"button":"build","note":""}`}); err != nil {
		t.Fatal(err)
	}
	w = waitWorkspaceStage(t, d, "eng-fam-claude", 1)
	sendStopHook(t, d, d.agentPane(w), model.ProviderClaude, "Frontend done.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-fam-claude", 2)
	if fam := modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Stages[2].Model); fam == "claude" {
		t.Fatalf("reviewer picked claude when frontend author was claude: %+v", w.Lane)
	}
	if w.Lane.RouteReason != "other-family" {
		t.Fatalf("reviewer reason = %q, want other-family", w.Lane.RouteReason)
	}

	// Single-family fallback: only Claude on -> reviewer falls back to same-family.
	sClaudeOnly := stageSettings()
	sClaudeOnly.Models.ProvidersOff = []string{"gpt", "gemini"}
	d2, _, repo2 := newStageDaemon(t, &sClaudeOnly, map[string]bool{"claude": true}, senv)
	if err := d2.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo2, ParentPane: "po", Name: "eng-fam-single", Agent: "frontend",
	}); err != nil {
		t.Fatal(err)
	}
	w2, _ := workspaceByName(snapshot(d2), "eng-fam-single")
	sendStopHook(t, d2, d2.agentPane(w2), model.ProviderClaude, "Frontend done.\nDONE")
	w2 = waitWorkspaceStage(t, d2, "eng-fam-single", 1)
	if w2.Lane.Agent != "reviewer" || w2.Lane.RouteReason != "same-family" {
		t.Fatalf("single-family reviewer = %+v, want reviewer same-family", w2.Lane)
	}
}

func newDaemonFromSavedState(t *testing.T, statePath string, s *config.Settings, clis map[string]bool, senv skills.Env, edit ...func(*Options)) *Daemon {
	t.Helper()
	st, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	f := &fakes{saved: st, statsCalls: map[string]int{}}
	o := f.options()
	o.Derive = agent.Derive
	o.SessionID = agent.SessionID
	o.Fleet = func() config.Settings { return *s }
	o.LookPath = func(name string) (string, error) {
		if clis[name] {
			return "/fake/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	o.SkillsEnv = func(workDir string, _ []string) skills.Env {
		e := senv
		e.WorkDir = workDir
		return e
	}
	o.AddWorktree = func(_ context.Context, root, name string, _ model.WorktreeFrom) (string, string, error) {
		dir := filepath.Join(root, ".worktrees", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", err
		}
		return dir, name, nil
	}
	for _, f := range edit {
		f(&o)
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatalf("NewWith restored: %v", err)
	}
	return d
}

// Item 1: clicking Build it runs advanceStage asynchronously in worktreeJobs so
// the GUI connection's request loop does not freeze during slow diff stat / cast.
func TestStageBuildItRunsAsyncWithoutBlockingGUI(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	repo := t.TempDir()
	diffStarted := make(chan struct{}, 1)
	releaseDiff := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releaseDiff:
		default:
			close(releaseDiff)
		}
	})

	f := &fakes{}
	d, sock, stop := runDaemon(t, f, func(o *Options) {
		o.Derive = agent.Derive
		o.SessionID = agent.SessionID
		o.Fleet = func() config.Settings { return s }
		o.LookPath = func(name string) (string, error) { return "/fake/bin/" + name, nil }
		o.SkillsEnv = func(workDir string, _ []string) skills.Env {
			e := senv
			e.WorkDir = workDir
			return e
		}
		o.AddWorktree = func(_ context.Context, root, name string, _ model.WorktreeFrom) (string, string, error) {
			dir := filepath.Join(root, ".worktrees", name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return "", "", err
			}
			return dir, name, nil
		}
		o.DiffStat = func(ctx context.Context, _ string) (string, error) {
			select {
			case diffStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseDiff:
				return "1 file changed", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
	})
	defer stop()

	gui := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: repo})
	initMsg := gui.waitFor("initial state", func(m any) bool { _, ok := m.(proto.StateMsg); return ok }).(proto.StateMsg)
	parentPane := initMsg.State.Panes[0].ID

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: parentPane, Name: "async-build", Agent: "designer", LaneBrief: "Design card.",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "async-build")
	sendStopHook(t, d, d.agentPane(w), model.ProviderClaude, "Ready.\nDONE")
	fm := formOf(snapshot(d), stageSignOffFormID(w.ID))
	if fm == nil {
		t.Fatal("sign-off form did not open")
	}

	// Send Build it on the GUI connection, then Sync while DiffStat is still blocked.
	gui.send(proto.FormAnswer{ID: fm.ID, Answers: `{"button":"build","note":""}`})
	select {
	case <-diffStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("advanceStage never reached DiffStat")
	}
	gui.send(proto.Sync{})
	gotSync := false
	deadline := time.After(1 * time.Second)
	for !gotSync {
		select {
		case m, ok := <-gui.in:
			if !ok {
				t.Fatal("GUI socket closed")
			}
			if _, ok := m.(proto.StateMsg); ok {
				gotSync = true
			}
		case <-deadline:
			t.Fatal("GUI connection froze during Build it advanceStage")
		}
	}
	close(releaseDiff)
	w = waitWorkspaceStage(t, d, "async-build", 1)
	if w.Lane.Agent != "frontend" {
		t.Fatalf("after async build: agent = %q, want frontend", w.Lane.Agent)
	}
}

// Item 2: Cancel keeps SignOff pending and reopenable via ReopenSignOff; a
// failed build keeps SignOff, sets Notice, and reopens the form with the error;
// windows below StagesLevel never receive the sign-off form.
func TestStageSignOffCancelReopenBuildErrorAndOldWindow(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	clis := map[string]bool{"claude": true, "codex": true, "agy": true}
	d, _, repo := newStageDaemon(t, &s, clis, senv)

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-3618-so", Agent: "designer",
		FleetMeta: model.FleetMeta{Ticket: "ENG-3618"},
		LaneBrief: "Design settings.",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng-3618-so")
	desPane := d.agentPane(w)
	sendStopHook(t, d, desPane, model.ProviderClaude, "Spec ready.\nDONE")

	st := snapshot(d)
	fm := formOf(st, stageSignOffFormID(w.ID))
	if fm == nil {
		t.Fatal("sign-off form did not open")
	}

	// Older windows (< StagesLevel) cannot parse <image> and must not get the form.
	if oldSt := forLevel(st, proto.StagesLevel-1); formOf(oldSt, fm.ID) != nil {
		t.Fatalf("forLevel(%d) leaked sign-off form to older window", proto.StagesLevel-1)
	}
	if newSt := forLevel(st, proto.StagesLevel); formOf(newSt, fm.ID) == nil {
		t.Fatalf("forLevel(%d) dropped sign-off form from current window", proto.StagesLevel)
	}

	// Esc / Cancel closes the form but keeps SignOff pending with waiting activity.
	if err := d.handle(t.Context(), proto.FormAnswer{ID: fm.ID, Cancel: true}); err != nil {
		t.Fatalf("Cancel form: %v", err)
	}
	st = snapshot(d)
	if formOf(st, fm.ID) != nil {
		t.Fatal("sign-off form still open after Cancel")
	}
	w, _ = workspaceByName(st, "eng-3618-so")
	if w.Lane.SignOff == nil || !w.Lane.SignOff.Dismissed {
		t.Fatalf("Cancel cleared SignOff instead of keeping it pending: %+v", w.Lane.SignOff)
	}
	if a := activityOf(st, desPane); a == nil || a.State != model.StateAwaitingInput {
		t.Fatalf("activity after Cancel = %+v, want awaiting-input for Reply button", a)
	}

	// ReopenSignOff (sent by sidebar Reply) reopens the form.
	if err := d.handle(t.Context(), proto.ReopenSignOff{WorkspaceID: w.ID}); err != nil {
		t.Fatalf("ReopenSignOff: %v", err)
	}
	st = snapshot(d)
	if reopened := formOf(st, fm.ID); reopened == nil || !reopened.Waits {
		t.Fatalf("ReopenSignOff did not reopen sign-off form: forms=%+v", st.Forms)
	}
	w, _ = workspaceByName(st, "eng-3618-so")
	if w.Lane.SignOff == nil || w.Lane.SignOff.Dismissed {
		t.Fatalf("SignOff after reopen = %+v", w.Lane.SignOff)
	}

	// Fail casting during Build it -> Notice set, SignOff kept, form reopens with error.
	delete(clis, "claude")
	delete(clis, "codex")
	delete(clis, "agy")
	if err := d.handle(t.Context(), proto.FormAnswer{ID: fm.ID, Answers: `{"button":"build","note":""}`}); err != nil {
		t.Fatalf("Build it dispatch: %v", err)
	}
	d.worktreeJobs.Wait()

	st = snapshot(d)
	w, _ = workspaceByName(st, "eng-3618-so")
	if w.Lane.StageIndex != 0 || w.Lane.Agent != "designer" {
		t.Fatalf("failed build moved stage: %+v", w.Lane)
	}
	if w.Lane.SignOff == nil || w.Lane.SignOff.Error == "" {
		t.Fatalf("failed build lost SignOff or Error: %+v", w.Lane.SignOff)
	}
	if w.Lane.PendingAdvance != nil {
		t.Fatalf("failed build left PendingAdvance set: %+v", w.Lane.PendingAdvance)
	}
	if !strings.Contains(st.Notice, "Stage hand-off to frontend failed") {
		t.Fatalf("Notice = %q, want stage hand-off failure", st.Notice)
	}
	reopenedErr := formOf(st, fm.ID)
	if reopenedErr == nil {
		t.Fatal("sign-off form did not reopen after failed build")
	}
	parsedErr, err := form.Parse([]byte(reopenedErr.Spec))
	if err != nil {
		t.Fatalf("reopened error form failed to parse: %v\n%s", err, reopenedErr.Spec)
	}
	hasFail := slices.ContainsFunc(parsedErr.Items, func(it form.Item) bool { return it.Kind == form.Status && it.State == form.StateFail })
	hasErrText := slices.ContainsFunc(parsedErr.Items, func(it form.Item) bool {
		return it.Kind == form.Text && strings.Contains(it.Text, w.Lane.SignOff.Error)
	})
	if !hasFail || !hasErrText {
		t.Fatalf("reopened form missing build error (fail=%v text=%v):\n%s", hasFail, hasErrText, reopenedErr.Spec)
	}

	// Restore CLIs and retry Build it -> succeeds and clears SignOff.
	clis["claude"], clis["codex"], clis["agy"] = true, true, true
	if err := d.handle(t.Context(), proto.FormAnswer{ID: fm.ID, Answers: `{"button":"build","note":""}`}); err != nil {
		t.Fatalf("Build it retry: %v", err)
	}
	w = waitWorkspaceStage(t, d, "eng-3618-so", 1)
	if w.Lane.Agent != "frontend" || w.Lane.SignOff != nil || w.Lane.PendingAdvance != nil {
		t.Fatalf("after successful retry: lane = %+v", w.Lane)
	}
}

// Item 3: CI escalation respawn in the middle of a chain (while reviewer is
// active) targets the last code-authoring stage and moves StageIndex back to it.
func TestStageCIRespawnTargetsAuthorMidChain(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	s.Fleet.Escalate = "respawn"
	s.Fleet.Lanes = []config.LaneSettings{
		{Name: "small", Preset: "Sol medium", Fallbacks: []string{"Neon medium"}},
		{Name: "normal", Preset: "Sol high", Fallbacks: []string{"Opus high"}},
		{Name: "big", Preset: "Opus high"},
	}
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-ci-chain", Agent: "engineer", LaneBrief: "Fix parser.",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng-ci-chain")
	engPane := d.agentPane(w)
	engProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))

	// Engineer reports DONE -> advances to reviewer (stage 1).
	sendStopHook(t, d, engPane, engProv, "Implemented parser fix.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-ci-chain", 1)
	if w.Lane.Agent != "reviewer" || w.Lane.StageIndex != 1 {
		t.Fatalf("expected reviewer stage 1, got %+v", w.Lane)
	}
	revPane := d.agentPane(w)

	// CI turns red and escalates while reviewer is running.
	pr := model.PR{Number: 99, State: model.PROpen, Head: "deadbeef", Checks: []model.Check{{Name: "test", State: model.CheckFail}}}
	e := escalation{ws: w.ID, key: prKey(w.Path, w.Branch), dir: w.Path, pane: revPane, pr: pr}
	d.escalate(t.Context(), s, e)

	st := snapshot(d)
	w, _ = workspaceByName(st, "eng-ci-chain")
	if w.Lane.Agent != "engineer" || w.Lane.StageIndex != 0 {
		t.Fatalf("CI respawn on reviewer left lane at agent=%q stageIndex=%d, want engineer/0", w.Lane.Agent, w.Lane.StageIndex)
	}
	if got := w.Lane.StageChain(); got != "engineer ● → reviewer" {
		t.Fatalf("StageChain after CI respawn = %q, want engineer ● → reviewer", got)
	}
	respawnedFake := f.panes[len(f.panes)-1]
	respawnedPrompt := respawnedFake.cfg.Cmd[len(respawnedFake.cfg.Cmd)-1]
	if !strings.Contains(respawnedPrompt, "You are the fleet's engineer.") {
		t.Fatalf("respawned prompt missing engineer role:\n%s", respawnedPrompt)
	}
	if strings.Contains(respawnedPrompt, "Never edit code") {
		t.Fatalf("CI respawn cast reviewer persona instead of author:\n%s", respawnedPrompt)
	}

	// When the respawned engineer finishes with DONE, it advances cleanly back to reviewer.
	newEngPane := d.agentPane(w)
	newEngProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))
	sendStopHook(t, d, newEngPane, newEngProv, "Fixed CI failure.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-ci-chain", 1)
	if w.Lane.Agent != "reviewer" || w.Lane.StageIndex != 1 {
		t.Fatalf("after respawned engineer DONE: lane = %+v, want reviewer/1", w.Lane)
	}
}

// Item 4: a reviewer returning a strict FIX verdict hands back to the author
// stage with its findings instead of advancing to QA or ending the chain.
func TestStageReviewerFixVerdictHandsBackToAuthor(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	// Case 1: engineer -> reviewer (reviewer is the last stage in the chain).
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-fix-loop", Agent: "engineer", LaneBrief: "Add cache. Don't open a pull request.",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng-fix-loop")
	engProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))
	sendStopHook(t, d, d.agentPane(w), engProv, "Added cache.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-fix-loop", 1)
	// Every later stage reads the task the first one got, once.
	const wantTask = "<task>\nAdd cache. Don't open a pull request.\n</task>"
	lastPrompt := func() string {
		cmd := f.panes[len(f.panes)-1].cfg.Cmd
		return cmd[len(cmd)-1]
	}
	if got := lastPrompt(); strings.Count(got, wantTask) != 1 {
		t.Fatalf("reviewer prompt lacks the original task:\n%s", got)
	}
	revProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Stages[1].Model))

	// Reviewer gives a FIX verdict -> must hand back to engineer (stage 0) with findings.
	sendStopHook(t, d, d.agentPane(w), revProv, "FIX: 1 finding\n- cache.go:42: missing mutex around map write\nDONE")
	w = waitWorkspaceStage(t, d, "eng-fix-loop", 0)
	if w.Lane.Agent != "engineer" || w.Lane.StageChain() != "engineer ● → reviewer" {
		t.Fatalf("after FIX verdict: lane = %+v", w.Lane)
	}
	engPrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.Contains(engPrompt, "cache.go:42: missing mutex around map write") {
		t.Fatalf("author prompt missing reviewer findings:\n%s", engPrompt)
	}
	if strings.Count(engPrompt, wantTask) != 1 {
		t.Fatalf("author prompt lacks the original task:\n%s", engPrompt)
	}

	// Engineer fixes and reports DONE -> back to reviewer (stage 1).
	engProv2 := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Stages[0].Model))
	sendStopHook(t, d, d.agentPane(w), engProv2, "Added mutex in cache.go:42.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-fix-loop", 1)
	if got := lastPrompt(); strings.Count(got, wantTask) != 1 {
		t.Fatalf("second reviewer prompt lacks the original task:\n%s", got)
	}
	revProv2 := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Stages[1].Model))

	// Reviewer gives SHIP (with prose mentioning FIX) -> must NOT loop, ends chain.
	sendStopHook(t, d, d.agentPane(w), revProv2, "SHIP: mutex looks right; no FIX items left.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-fix-loop", 2)
	if w.Lane.CurrentStage() != "done" {
		t.Fatalf("after SHIP verdict: stage = %q, want done", w.Lane.CurrentStage())
	}

	// Case 2: frontend -> reviewer -> qa (reviewer is NOT last stage): FIX goes back to frontend, not QA.
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "fe-fix-loop", Agent: "frontend", LaneBrief: "Build header.",
	}); err != nil {
		t.Fatal(err)
	}
	wf, _ := workspaceByName(snapshot(d), "fe-fix-loop")
	feProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, wf.Lane.Driver, wf.Lane.Model))
	sendStopHook(t, d, d.agentPane(wf), feProv, "Header built.\nDONE")
	wf = waitWorkspaceStage(t, d, "fe-fix-loop", 1)
	feRevProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, wf.Lane.Driver, wf.Lane.Stages[1].Model))

	sendStopHook(t, d, d.agentPane(wf), feRevProv, "Verdict: FIX\n- header.go:19: overlaps sidebar\nDONE")
	wf = waitWorkspaceStage(t, d, "fe-fix-loop", 0)
	if wf.Lane.Agent != "frontend" || wf.Lane.StageChain() != "frontend ● → reviewer → qa" {
		t.Fatalf("frontend FIX hand-back = %+v", wf.Lane)
	}
	fePrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.Contains(fePrompt, "header.go:19: overlaps sidebar") {
		t.Fatalf("frontend prompt missing findings:\n%s", fePrompt)
	}
}

// Item 5: a daemon restart while a stage hand-off is in flight resumes the
// persisted PendingAdvance in NewWith instead of stranding the previous stage.
func TestStagePendingAdvanceResumesAfterRestart(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, _, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	diffStarted := make(chan struct{}, 1)
	releaseDiff := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releaseDiff:
		default:
			close(releaseDiff)
		}
	})
	d.o.DiffStat = func(ctx context.Context, _ string) (string, error) {
		select {
		case diffStarted <- struct{}{}:
		default:
		}
		select {
		case <-releaseDiff:
			return "", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-mid-advance", Agent: "engineer", LaneBrief: "Refactor parser.",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng-mid-advance")
	engProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))

	// Engineer reports DONE -> PendingAdvance persists and advanceStage pauses in DiffStat.
	sendStopHook(t, d, d.agentPane(w), engProv, "Refactored parser.\nDONE")
	select {
	case <-diffStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("hand-off never entered DiffStat")
	}
	midSnap := snapshot(d)
	wMid, _ := workspaceByName(midSnap, "eng-mid-advance")
	if wMid.Lane.StageIndex != 0 || wMid.Lane.PendingAdvance == nil || wMid.Lane.PendingAdvance.TargetIndex != 1 {
		t.Fatalf("mid-advance state missing PendingAdvance: %+v", wMid.Lane)
	}
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := store.Save(statePath, midSnap); err != nil {
		t.Fatal(err)
	}
	close(releaseDiff)

	// New daemon starting from the saved state resumes the pending hand-off in NewWith.
	restarted := newDaemonFromSavedState(t, statePath, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	wResumed := waitWorkspaceStage(t, restarted, "eng-mid-advance", 1)
	if wResumed.Lane.Agent != "reviewer" || wResumed.Lane.PendingAdvance != nil {
		t.Fatalf("restarted daemon did not finish pending advance: %+v", wResumed.Lane)
	}
}

// TestStageDoneAgreesWithReportStatus checks that stage DONE detection agrees
// with Activity.ReportStatus when a background task holds a turn until
// SubagentStop: a subagent's own DONE must not advance a ReportProgress main
// turn, and a long ReportDone main turn truncated in d.replies still advances.
func TestStageDoneAgreesWithReportStatus(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, _, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-bg-sync", Agent: "engineer", LaneBrief: "Sync report status.",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng-bg-sync")
	paneID := d.agentPane(w)
	prov := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))

	sendHook := func(body map[string]any) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.handle(t.Context(), proto.AgentEvent{Pane: paneID, Provider: prov, Payload: raw}); err != nil {
			t.Fatalf("hook %v: %v", body["hook_event_name"], err)
		}
	}

	// Case 1: main turn ends in ReportProgress with a running subagent;
	// SubagentStop carries the subagent's own DONE and must not advance the stage.
	sendHook(map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": "sess-bg", "prompt": "work"})
	sendHook(map[string]any{
		"hook_event_name":        "Stop",
		"session_id":             "sess-bg",
		"last_assistant_message": "Still waiting on subagent.",
		"background_tasks":       []map[string]string{{"type": "subagent", "status": "running"}},
	})
	sendHook(map[string]any{
		"hook_event_name":        "SubagentStop",
		"session_id":             "sess-bg",
		"agent_id":               "sub-1",
		"last_assistant_message": "Subagent finished.\nDONE",
		"background_tasks":       []map[string]string{},
	})
	d.worktreeJobs.Wait()
	st := snapshot(d)
	w, _ = workspaceByName(st, "eng-bg-sync")
	if act := st.TabActivity(w.ID); act == nil || act.ReportStatus != model.ReportProgress {
		t.Fatalf("after progress main turn + subagent DONE: activity = %+v, want ReportProgress", act)
	}
	if w.Lane.StageIndex != 0 || w.Lane.PendingAdvance != nil {
		t.Fatalf("subagent DONE wrongly advanced stage: %+v", w.Lane)
	}

	// Case 2: main turn ends in ReportDone with a reply longer than maxReply
	// (so d.replies truncates the trailing DONE); SubagentStop ends the hold
	// and the stage must still advance because Activity.ReportStatus is ReportDone.
	longDone := strings.Repeat("x", maxReply+50) + "\nDONE"
	sendHook(map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": "sess-bg", "prompt": "finish"})
	sendHook(map[string]any{
		"hook_event_name":        "Stop",
		"session_id":             "sess-bg",
		"last_assistant_message": longDone,
		"background_tasks":       []map[string]string{{"type": "subagent", "status": "running"}},
	})
	sendHook(map[string]any{
		"hook_event_name":        "SubagentStop",
		"session_id":             "sess-bg",
		"agent_id":               "sub-2",
		"last_assistant_message": "",
		"background_tasks":       []map[string]string{},
	})
	w = waitWorkspaceStage(t, d, "eng-bg-sync", 1)
	if w.Lane.Agent != "reviewer" {
		t.Fatalf("after long ReportDone + SubagentStop: agent = %q, want reviewer", w.Lane.Agent)
	}
}

func TestStageHandoffKeepsOldPaneReply(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, _, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-stage-keep", Agent: "engineer", LaneBrief: "Keep stage reports.",
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng-stage-keep")
	engPane := d.agentPane(w)
	engProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))

	// Engineer finishes -> hands off to reviewer.
	engReply := "Implemented fix and ran tests.\nDONE"
	sendStopHook(t, d, engPane, engProv, engReply)
	w = waitWorkspaceStage(t, d, "eng-stage-keep", 1)
	revPane := d.agentPane(w)
	if revPane == "" || revPane == engPane {
		t.Fatalf("reviewer pane = %q, want replacement of %q", revPane, engPane)
	}
	if w.Lane.Stages[0].Pane != engPane || w.Lane.Stages[1].Pane != revPane {
		t.Fatalf("stage panes after hand-off = [%q %q], want [%q %q]", w.Lane.Stages[0].Pane, w.Lane.Stages[1].Pane, engPane, revPane)
	}

	// Old stage pane's reply is readable, while its screen is gone.
	if r := d.read(proto.Read{Pane: engPane}); r.Err != "" || r.Text != engReply {
		t.Fatalf("read old engineer pane = %+v, want %q", r, engReply)
	}
	if r := d.read(proto.Read{Pane: engPane, Screen: true}); r.Err == "" {
		t.Fatalf("old engineer pane screen still exists: %+v", r)
	}

	// Pruning closed history while the worker tab is still live must keep the
	// handed-off stage's reply.
	d.mu.Lock()
	d.pruneWorkerReplies()
	d.mu.Unlock()
	if r := d.read(proto.Read{Pane: engPane}); r.Err != "" || r.Text != engReply {
		t.Fatalf("read old engineer pane after prune while live = %+v, want %q", r, engReply)
	}

	// Reviewer finishes -> chain ends. Both stage replies stay readable after
	// the worker tab closes, and are evicted together with closed history.
	revProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Stages[1].Model))
	revReply := "SHIP: looks good.\nDONE"
	sendStopHook(t, d, revPane, revProv, revReply)
	w = waitWorkspaceStage(t, d, "eng-stage-keep", 2)

	if err := d.handle(t.Context(), proto.CloseDoneWorkers{WorkspaceID: "orch"}); err != nil {
		t.Fatalf("closeDoneWorkers: %v", err)
	}
	if r := d.read(proto.Read{Pane: engPane}); r.Err != "" || r.Text != engReply {
		t.Fatalf("read engineer pane after tab close = %+v, want %q", r, engReply)
	}
	if r := d.read(proto.Read{Pane: revPane}); r.Err != "" || r.Text != revReply {
		t.Fatalf("read reviewer pane after tab close = %+v, want %q", r, revReply)
	}

	d.mu.Lock()
	d.st.Closed = nil
	d.pruneWorkerReplies()
	kept := len(d.workerReplies)
	d.mu.Unlock()
	if kept != 0 {
		t.Fatalf("workerReplies = %d after closed history evicted, want 0", kept)
	}
	if r := d.read(proto.Read{Pane: engPane}); r.Err == "" {
		t.Fatalf("engineer reply outlived closed history: %+v", r)
	}
}

// A task too long to quote whole says how much of it is missing.
func TestStageHandoffSaysHowMuchTaskIsCut(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	task := "Add cache. " + strings.Repeat("x", 40<<10)
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "long-task", Agent: "engineer", LaneBrief: task,
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "long-task")
	prov := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))
	sendStopHook(t, d, d.agentPane(w), prov, "Added cache.\nDONE")
	waitWorkspaceStage(t, d, "long-task", 1)
	cmd := f.panes[len(f.panes)-1].cfg.Cmd
	want := fmt.Sprintf("[pitwall cut the last %d of %d bytes]\n</task>", len(task)-maxFixTask, len(task))
	if got := cmd[len(cmd)-1]; !strings.Contains(got, want) {
		t.Fatalf("reviewer prompt lacks %q", want)
	}
}

func TestStagePromptPushLine(t *testing.T) {
	const (
		wantMiddle = "A later stage follows you: commit on the branch, and don't push or open a pull request."
		wantLast   = "You are the last stage: push the branch and open the pull request, unless your brief says otherwise."
	)
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	// 1. Middle stage at launch (engineer -> reviewer).
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-mid", Agent: "engineer", LaneBrief: "Build widget.",
	}); err != nil {
		t.Fatal(err)
	}
	engPrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.Contains(engPrompt, wantMiddle) {
		t.Errorf("middle engineer prompt missing %q:\n%s", wantMiddle, engPrompt)
	}
	if strings.Contains(engPrompt, wantLast) || strings.Contains(engPrompt, "and open the pull request") {
		t.Errorf("middle engineer prompt should not tell it to open a PR:\n%s", engPrompt)
	}

	// 2. Hand-off to last stage (reviewer in engineer -> reviewer).
	w, _ := workspaceByName(snapshot(d), "eng-mid")
	engProv := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))
	sendStopHook(t, d, d.agentPane(w), engProv, "Built widget.\nDONE")
	w = waitWorkspaceStage(t, d, "eng-mid", 1)
	revPrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.Contains(revPrompt, wantLast) {
		t.Errorf("last reviewer prompt missing %q:\n%s", wantLast, revPrompt)
	}
	if strings.Contains(revPrompt, wantMiddle) {
		t.Errorf("last reviewer prompt has middle-stage line:\n%s", revPrompt)
	}

	// 3. Standalone named agent with no next stage (reviewer alone).
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "rev-solo", Agent: "reviewer", LaneBrief: "Review PR.",
	}); err != nil {
		t.Fatal(err)
	}
	soloPrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.Contains(soloPrompt, wantLast) || strings.Contains(soloPrompt, wantMiddle) {
		t.Errorf("standalone reviewer prompt = \n%s\nwant %q only", soloPrompt, wantLast)
	}

	// 4. Plan task overriding stages to a single stage (["engineer"]) makes engineer the last stage.
	if err := d.putFleetPlan("orch", model.FleetPlan{
		Tasks: []model.FleetTask{{ID: "T-1", Ticket: "T-1", Title: "Solo eng", Stages: []string{"engineer"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", ParentTab: "orch", Task: "T-1", Name: "eng-solo-task", Agent: "engineer", LaneBrief: "Solo task.",
	}); err != nil {
		t.Fatal(err)
	}
	taskSoloPrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.Contains(taskSoloPrompt, wantLast) || strings.Contains(taskSoloPrompt, wantMiddle) {
		t.Errorf("single-stage task engineer prompt = \n%s\nwant %q only", taskSoloPrompt, wantLast)
	}

	// 5. Frontend middle stage does not tell itself to open a pull request.
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "fe-mid", Agent: "frontend", LaneBrief: "Build card.",
	}); err != nil {
		t.Fatal(err)
	}
	fePrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.Contains(fePrompt, wantMiddle) {
		t.Errorf("frontend prompt missing %q:\n%s", wantMiddle, fePrompt)
	}
	if strings.Contains(fePrompt, wantLast) || strings.Contains(strings.ToLower(fePrompt), "open the pull request") {
		t.Errorf("frontend middle prompt should not say open the pull request:\n%s", fePrompt)
	}
}

func TestRespawnBriefPushMatchesStage(t *testing.T) {
	pr := model.PR{Number: 7}
	for _, push := range []bool{true, false} {
		for name, text := range map[string]string{
			"respawn": respawnBrief(pr, "", "", "", push),
			"asked":   askedBrief("", "", push),
		} {
			if strings.Contains(text, " push.") != push {
				t.Errorf("%s brief, push=%v: %q", name, push, text)
			}
			if !push && !strings.Contains(text, "commit on the branch") {
				t.Errorf("%s brief for a middle stage should only commit: %q", name, text)
			}
		}
	}
}
