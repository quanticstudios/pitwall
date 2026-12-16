package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/skills"
)

func writeSkillFile(t *testing.T, root, name, body string) {
	t.Helper()
	p := filepath.Join(root, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: Test skill " + name + "\n---\n" + body + "\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// castFixtureModels holds Astra's UI taste below Opus's, so these fixtures keep their Claude designer as the boards move.
var castFixtureModels = config.ModelsSettings{Overrides: map[string]map[roster.Axis]float64{"astra": {roster.AxisUITaste: 8}}}

func newCastDaemon(t *testing.T, s *config.Settings, clis map[string]bool, senv skills.Env) (*Daemon, *fakes, string) {
	t.Helper()
	repo := t.TempDir()
	f := &fakes{
		saved: model.State{
			Sessions: []model.Session{{ID: "s1", Name: "work", Order: []string{"g1", "orch"}}},
			Projects: []model.Project{{ID: "g1", SessionID: "s1", Name: "repo", Root: repo, Kind: model.ProjectGit}},
			Workspaces: []model.Workspace{
				{
					ID: "orch", SessionID: "s1", ProjectID: "g1", Name: "lead", NameSet: true, Path: repo, RepoRoot: repo,
					Tabs: []model.Tab{{ID: "to", Layout: &layout.Node{Pane: "po"}}}, ActiveTab: "to",
				},
			},
			Panes: []model.Pane{{ID: "po", WorkspaceID: "orch", Cwd: repo, Cmd: []string{"claude"}}},
		},
	}
	o := f.options()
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
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	return d, f, repo
}

func TestNewWorkspaceNamedAgentPerCLIAndOrder(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	codexDir := filepath.Join(home, ".codex")
	agyDir := filepath.Join(home, ".gemini", "config")
	for _, dir := range []string{
		filepath.Join(claudeDir, "skills"),
		filepath.Join(codexDir, "skills"),
		filepath.Join(agyDir, "skills"),
	} {
		writeSkillFile(t, dir, "pitwall", "BODY_PITWALL")
		writeSkillFile(t, dir, "ux-ui", "BODY_UX_UI")
		writeSkillFile(t, dir, "agent-desktop", "BODY_DESKTOP")
		writeSkillFile(t, dir, "tdd", "BODY_TDD")
	}

	contractFile := filepath.Join(t.TempDir(), "contract.md")
	if err := os.WriteFile(contractFile, []byte("FLEET CONTRACT LINE"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := config.Settings{
		Models:      castFixtureModels,
		AgentSkills: []string{"pitwall"},
		Fleet:       config.FleetSettings{On: true, Contract: contractFile},
		Presets: []config.AgentPreset{
			{Name: "Opus high", Agent: "claude", Args: []string{"--model", "claude-opus-5-5", "--effort", "high"}},
			{Name: "Sol high", Agent: "codex", Args: []string{"-m", "gpt-6.2-sol", "-c", "model_reasoning_effort=high"}},
			{Name: "Neon high", Agent: "agy", Args: []string{"--model", "gemini-4-neon", "--effort", "high"}},
			{Name: "Fable high", Agent: "claude", Args: []string{"--model", "claude-fable-5-2", "--effort", "high"}},
		},
	}
	senv := skills.Env{Home: home, ConfigHome: filepath.Join(home, ".config"), ClaudeConfigDir: claudeDir, CodexHome: codexDir}
	d, f, repo := newCastDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)

	// 1. Designer casts auto -> opus (Claude): slashes first skill, pastes rest, then contract, brief, task.
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "design-card", Agent: "designer", LaneBrief: "TASK_DESIGN",
	}); err != nil {
		t.Fatalf("designer start: %v", err)
	}
	st := snapshot(d)
	var desWS model.Workspace
	for _, w := range st.Workspaces {
		if w.Name == "design-card" {
			desWS = w
		}
	}
	if desWS.Lane.Agent != "designer" || desWS.Lane.Driver != "Opus high" || desWS.Lane.RouteReason != "auto" {
		t.Fatalf("designer lane = %+v, want agent=designer driver=Opus high reason=auto", desWS.Lane)
	}
	if !slices.Equal(desWS.Lane.Skills, []string{"pitwall", "ux-ui", "agent-desktop"}) {
		t.Fatalf("designer skills = %v", desWS.Lane.Skills)
	}
	if desWS.Lane.Outcome == nil || desWS.Lane.Outcome.Agent != "designer" {
		t.Fatalf("designer outcome = %+v, want Agent=designer", desWS.Lane.Outcome)
	}
	claudePrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if !strings.HasPrefix(claudePrompt, "/pitwall ## Skill: ux-ui") {
		t.Fatalf("claude prompt should slash pitwall and paste ux-ui:\n%s", claudePrompt)
	}
	for _, sub := range []string{"BODY_UX_UI", "BODY_DESKTOP", "FLEET CONTRACT LINE", "You are the fleet's designer.", "TASK_DESIGN"} {
		if !strings.Contains(claudePrompt, sub) {
			t.Errorf("claude prompt missing %q:\n%s", sub, claudePrompt)
		}
	}
	if idxC, idxB, idxT := strings.Index(claudePrompt, "FLEET CONTRACT LINE"), strings.Index(claudePrompt, "You are the fleet's designer."), strings.Index(claudePrompt, "TASK_DESIGN"); !(idxC < idxB && idxB < idxT) {
		t.Errorf("claude prompt out of order: contract=%d brief=%d task=%d", idxC, idxB, idxT)
	}

	// 2. Engineer casts auto -> sol (Codex): pastes every skill, then contract, brief, task.
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-api", Agent: "engineer", LaneBrief: "TASK_API",
	}); err != nil {
		t.Fatalf("engineer start: %v", err)
	}
	codexPrompt := f.panes[len(f.panes)-1].cfg.Cmd[len(f.panes[len(f.panes)-1].cfg.Cmd)-1]
	if strings.HasPrefix(codexPrompt, "/") {
		t.Fatalf("codex prompt should paste skills, not slash:\n%s", codexPrompt)
	}
	for _, sub := range []string{"BODY_PITWALL", "BODY_TDD", "FLEET CONTRACT LINE", "You are the fleet's engineer.", "TASK_API"} {
		if !strings.Contains(codexPrompt, sub) {
			t.Errorf("codex prompt missing %q:\n%s", sub, codexPrompt)
		}
	}

	// 3. Cycle cast overrides engineer -> neon (agy): slashes all skills at the very start behind -i.
	if err := d.castFleetPlan("orch", map[string]string{"engineer": "neon"}, false); err != nil {
		t.Fatalf("castFleetPlan: %v", err)
	}
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "eng-neon", Agent: "engineer", LaneBrief: "TASK_NEON",
	}); err != nil {
		t.Fatalf("engineer cast start: %v", err)
	}
	st = snapshot(d)
	var neonWS model.Workspace
	for _, w := range st.Workspaces {
		if w.Name == "eng-neon" {
			neonWS = w
		}
	}
	if neonWS.Lane.Driver != "Neon high" || neonWS.Lane.RouteReason != "cast" {
		t.Fatalf("cast lane = %+v, want driver=Neon high reason=cast", neonWS.Lane)
	}
	agyCmd := f.panes[len(f.panes)-1].cfg.Cmd
	if len(agyCmd) < 2 || agyCmd[len(agyCmd)-2] != "-i" {
		t.Fatalf("agy cmd = %v, want -i before prompt", agyCmd)
	}
	agyPrompt := agyCmd[len(agyCmd)-1]
	if !strings.HasPrefix(agyPrompt, "/pitwall /tdd FLEET CONTRACT LINE\n\nYou are the fleet's engineer.") || !strings.HasSuffix(agyPrompt, "\n\nTASK_NEON") {
		t.Fatalf("agy prompt unexpected:\n%q", agyPrompt)
	}

	// 4. Orchestrator is pinned -> fable ("pinned").
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "orch-child", Agent: "orchestrator",
	}); err != nil {
		t.Fatalf("orchestrator start: %v", err)
	}
	st = snapshot(d)
	for _, w := range st.Workspaces {
		if w.Name == "orch-child" && (w.Lane.Driver != "Fable high" || w.Lane.RouteReason != "pinned") {
			t.Fatalf("orchestrator lane = %+v, want Fable high pinned", w.Lane)
		}
	}

	// 5. Clearing cycle cast reverts engineer back to auto (sol).
	if err := d.castFleetPlan("orch", nil, true); err != nil {
		t.Fatalf("clear cast: %v", err)
	}
	if len(snapshot(d).Fleet["orch"].Cast) != 0 {
		t.Fatalf("cast not cleared: %+v", snapshot(d).Fleet["orch"].Cast)
	}
}

func TestNewWorkspaceNamedAgentChecksQuotaAuthorAndMissingPreset(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	codexDir := filepath.Join(home, ".codex")
	writeSkillFile(t, filepath.Join(claudeDir, "skills"), "pitwall", "PITWALL")
	writeSkillFile(t, filepath.Join(codexDir, "skills"), "pitwall", "PITWALL")
	writeSkillFile(t, filepath.Join(codexDir, "skills"), "code-review", "REVIEW")
	writeSkillFile(t, filepath.Join(claudeDir, "skills"), "code-review", "REVIEW")

	s := config.Settings{
		Models:      castFixtureModels,
		AgentSkills: []string{"pitwall"},
		Presets: []config.AgentPreset{
			{Name: "Opus high", Agent: "claude", Args: []string{"--model", "claude-opus-5-5", "--effort", "high"}},
			{Name: "Sol high", Agent: "codex", Args: []string{"-m", "gpt-6.2-sol", "-c", "model_reasoning_effort=high"}},
		},
	}
	senv := skills.Env{Home: home, ConfigHome: filepath.Join(home, ".config"), ClaudeConfigDir: claudeDir, CodexHome: codexDir}
	d, _, repo := newCastDaemon(t, &s, map[string]bool{"claude": true, "codex": true}, senv)

	// Built-in designer defaults ux-ui and agent-desktop are missing -> warn & skip, start succeeds.
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "des-warn", Agent: "designer", LaneBrief: "go",
	}); err != nil {
		t.Fatalf("missing built-in skill should warn, not fail: %v", err)
	}
	st := snapshot(d)
	for _, w := range st.Workspaces {
		if w.Name == "des-warn" {
			if !slices.Equal(w.Lane.Skills, []string{"pitwall"}) {
				t.Fatalf("des-warn skills = %v, want [pitwall]", w.Lane.Skills)
			}
			if len(w.Lane.SkillWarnings) != 2 {
				t.Fatalf("des-warn warnings = %v, want 2 warnings", w.Lane.SkillWarnings)
			}
		}
	}

	// User-picked skill missing -> blocks start and removes the fresh worktree.
	s.AgentOverrides = map[string]config.AgentOverrideSettings{
		"designer": {Skills: []string{"missing-user-skill"}, SkillsSet: true},
	}
	err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "des-block", Agent: "designer", LaneBrief: "go",
	})
	if err == nil || !strings.Contains(err.Error(), "missing-user-skill") || !strings.Contains(err.Error(), "claude") {
		t.Fatalf("expected missing user-picked skill error naming skill and cli, got: %v", err)
	}
	s.AgentOverrides = nil

	// OtherFamily reviewer avoids the author's family (des-warn ran opus -> reviewer picks sol).
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "rev-design", Agent: "reviewer",
		From: model.WorktreeFrom{Ref: "des-warn"}, LaneBrief: "review it",
	}); err != nil {
		t.Fatalf("reviewer start: %v", err)
	}
	st = snapshot(d)
	for _, w := range st.Workspaces {
		if w.Name == "rev-design" {
			if w.Lane.Driver != "Sol high" || w.Lane.RouteReason != "other-family" {
				t.Fatalf("reviewer lane = %+v, want Sol high other-family", w.Lane)
			}
		}
	}

	// OtherFamily reviewer with no known author in state records author-unknown (not auto).
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "rev-external", Agent: "reviewer",
		From: model.WorktreeFrom{Ref: "unknown-external-branch"}, LaneBrief: "review external",
	}); err != nil {
		t.Fatalf("reviewer unknown-author start: %v", err)
	}
	st = snapshot(d)
	for _, w := range st.Workspaces {
		if w.Name == "rev-external" {
			if w.Lane.RouteReason != "author-unknown" {
				t.Fatalf("reviewer unknown-author RouteReason = %q, want author-unknown", w.Lane.RouteReason)
			}
		}
	}

	// OverQuota: mark Claude at 90% -> designer skips opus and picks sol.
	now := time.Now()
	d.mu.Lock()
	d.routing.limits = []flow.Limit{{
		Provider: model.ProviderClaude,
		Seen:     now,
		Windows:  []flow.Window{{Minutes: 300, Used: 90, Resets: now.Add(time.Hour)}},
	}}
	d.mu.Unlock()
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "des-quota", Agent: "designer", LaneBrief: "go",
	}); err != nil {
		t.Fatalf("over-quota designer start: %v", err)
	}
	for _, w := range snapshot(d).Workspaces {
		if w.Name == "des-quota" && w.Lane.Driver != "Sol high" {
			t.Fatalf("over-quota designer picked %q, want Sol high", w.Lane.Driver)
		}
	}

	// Missing preset: remove Sol preset while Claude is over quota -> clear error naming Sol and preset.
	s.Presets = []config.AgentPreset{
		{Name: "Opus high", Agent: "claude", Args: []string{"--model", "claude-opus-5-5", "--effort", "high"}},
	}
	err = d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "des-nopreset", Agent: "designer", LaneBrief: "go",
	})
	if err == nil || !strings.Contains(err.Error(), "GPT-6.2 Sol") || !strings.Contains(err.Error(), "agents.preset") {
		t.Fatalf("missing preset error = %v, want model and preset name", err)
	}
}

func TestNewWorkspaceNamedAgentCycleCastFallback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home := t.TempDir()
	agyDir := filepath.Join(home, ".gemini", "config")
	writeSkillFile(t, filepath.Join(agyDir, "skills"), "pitwall", "PITWALL")
	writeSkillFile(t, filepath.Join(agyDir, "skills"), "tdd", "TDD")

	s := config.Settings{
		Models:      castFixtureModels,
		AgentSkills: []string{"pitwall"},
		Presets: []config.AgentPreset{
			{Name: "Sol high", Agent: "codex", Args: []string{"-m", "gpt-6.2-sol", "-c", "model_reasoning_effort=high"}},
			{Name: "Neon high", Agent: "agy", Args: []string{"--model", "gemini-4-neon", "--effort", "high"}},
		},
	}
	senv := skills.Env{Home: home, ConfigHome: filepath.Join(home, ".config"), ClaudeConfigDir: filepath.Join(home, ".claude"), CodexHome: filepath.Join(home, ".codex")}
	d, _, repo := newCastDaemon(t, &s, map[string]bool{"codex": true, "agy": true}, senv)

	// Set cycle cast on "orch" and register "orch" as session FleetOwner, plus a child tab under "orch".
	if err := d.castFleetPlan("orch", map[string]string{"engineer": "neon"}, false); err != nil {
		t.Fatalf("castFleetPlan: %v", err)
	}
	d.mu.Lock()
	d.st.Sessions[0].FleetOwner = "orch"
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{
		ID: "child", SessionID: "s1", ProjectID: "g1", Name: "child", Parent: "orch", Path: repo, RepoRoot: repo,
		Tabs: []model.Tab{{ID: "tc", Layout: &layout.Node{Pane: "pc"}}}, ActiveTab: "tc",
	})
	d.st.Panes = append(d.st.Panes, model.Pane{ID: "pc", WorkspaceID: "child", Cwd: repo, Cmd: []string{"claude"}})
	d.mu.Unlock()

	// Starting from child tab (which has no cast of its own) inherits parent's cast.
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "pc", Name: "from-child", Agent: "engineer", LaneBrief: "task",
	}); err != nil {
		t.Fatalf("from-child start: %v", err)
	}
	for _, w := range snapshot(d).Workspaces {
		if w.Name == "from-child" && (w.Lane.Driver != "Neon high" || w.Lane.RouteReason != "cast") {
			t.Fatalf("from-child lane = %+v, want Neon high cast via parent fallback", w.Lane)
		}
	}

	// Starting in session s1 without a parent tab falls back to FleetOwner's cast.
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, SessionID: "s1", Name: "from-session", Agent: "engineer", LaneBrief: "task",
	}); err != nil {
		t.Fatalf("from-session start: %v", err)
	}
	for _, w := range snapshot(d).Workspaces {
		if w.Name == "from-session" && (w.Lane.Driver != "Neon high" || w.Lane.RouteReason != "cast") {
			t.Fatalf("from-session lane = %+v, want Neon high cast via FleetOwner fallback", w.Lane)
		}
	}
}

func TestRespawnNamedAgentRebuildsPromptAndSkills(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	codexDir := filepath.Join(home, ".codex")
	writeSkillFile(t, filepath.Join(claudeDir, "skills"), "pitwall", "BODY_PITWALL")
	writeSkillFile(t, filepath.Join(claudeDir, "skills"), "ux-ui", "BODY_UX_UI")
	writeSkillFile(t, filepath.Join(claudeDir, "skills"), "agent-desktop", "BODY_DESKTOP")
	// Codex has pitwall and ux-ui, but NOT built-in agent-desktop -> lane skills must update.
	writeSkillFile(t, filepath.Join(codexDir, "skills"), "pitwall", "BODY_PITWALL")
	writeSkillFile(t, filepath.Join(codexDir, "skills"), "ux-ui", "BODY_UX_UI")

	contractFile := filepath.Join(t.TempDir(), "contract.md")
	if err := os.WriteFile(contractFile, []byte("FLEET CONTRACT LINE"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := config.Settings{
		Models:      castFixtureModels,
		AgentSkills: []string{"pitwall"},
		Fleet:       config.FleetSettings{On: true, Contract: contractFile},
		Presets: []config.AgentPreset{
			{Name: "Opus high", Agent: "claude", Args: []string{"--model", "claude-opus-5-5", "--effort", "high"}},
			{Name: "Sol high", Agent: "codex", Args: []string{"-m", "gpt-6.2-sol", "-c", "model_reasoning_effort=high"}},
		},
	}
	senv := skills.Env{Home: home, ConfigHome: filepath.Join(home, ".config"), ClaudeConfigDir: claudeDir, CodexHome: codexDir}
	d, f, repo := newCastDaemon(t, &s, map[string]bool{"claude": true, "codex": true}, senv)

	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "design-respawn", Agent: "designer", LaneBrief: "INITIAL_TASK",
	}); err != nil {
		t.Fatalf("designer start: %v", err)
	}
	st := snapshot(d)
	var wsID, paneID string
	for _, w := range st.Workspaces {
		if w.Name == "design-respawn" {
			wsID = w.ID
			paneID = w.Tabs[0].Layout.Pane
		}
	}
	if wsID == "" || paneID == "" {
		t.Fatalf("missing workspace/pane for design-respawn")
	}

	// Mark the started pane as a live Claude agent pane (fake options leave Agent unset).
	d.mu.Lock()
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == paneID {
			d.st.Panes[i].Provider = model.ProviderClaude
		}
	}
	d.mu.Unlock()

	// Respawn the Claude designer onto Codex (Sol high).
	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: wsID, Pane: paneID, Preset: "Sol high"}); err != nil {
		t.Fatalf("respawn designer as Sol high: %v", err)
	}
	st = snapshot(d)
	w := st.Workspace(wsID)
	if w.Lane.Agent != "designer" || w.Lane.Driver != "Sol high" {
		t.Fatalf("respawned lane = %+v", w.Lane)
	}
	if !slices.Equal(w.Lane.Skills, []string{"pitwall", "ux-ui"}) {
		t.Fatalf("respawned skills = %v, want [pitwall ux-ui] matching Codex availability", w.Lane.Skills)
	}
	if len(w.Lane.SkillWarnings) != 1 || !strings.Contains(w.Lane.SkillWarnings[0], "agent-desktop") {
		t.Fatalf("respawned skill warnings = %v, want warning for missing agent-desktop", w.Lane.SkillWarnings)
	}
	codexCmd := f.panes[len(f.panes)-1].cfg.Cmd
	codexPrompt := codexCmd[len(codexCmd)-1]
	if strings.HasPrefix(codexPrompt, "/") {
		t.Fatalf("codex respawn prompt should paste skills, not slash:\n%s", codexPrompt)
	}
	for _, want := range []string{"BODY_PITWALL", "BODY_UX_UI", "FLEET CONTRACT LINE", "You are the fleet's designer.", "You take over this branch"} {
		if !strings.Contains(codexPrompt, want) {
			t.Errorf("codex respawn prompt missing %q:\n%s", want, codexPrompt)
		}
	}
	if strings.Contains(codexPrompt, "BODY_DESKTOP") {
		t.Errorf("codex respawn prompt should not include missing skill BODY_DESKTOP:\n%s", codexPrompt)
	}

	// Missing user-picked skill on the new CLI refuses respawn and leaves the running pane intact.
	newPaneID := w.Tabs[0].Layout.Pane
	d.mu.Lock()
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == newPaneID {
			d.st.Panes[i].Provider = model.ProviderCodex
		}
	}
	d.mu.Unlock()
	s.AgentOverrides = map[string]config.AgentOverrideSettings{
		"designer": {Skills: []string{"only-on-claude"}, SkillsSet: true},
	}
	writeSkillFile(t, filepath.Join(claudeDir, "skills"), "only-on-claude", "CLAUDE_ONLY")
	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: wsID, Pane: newPaneID, Preset: "Sol high"}); err == nil || !strings.Contains(err.Error(), "only-on-claude") {
		t.Fatalf("expected missing user skill refusal on respawn, got %v", err)
	}
	st = snapshot(d)
	if got := st.Workspace(wsID).Tabs[0].Layout.Pane; got != newPaneID {
		t.Fatalf("refused respawn replaced pane %s with %s", newPaneID, got)
	}
}

func TestResumeReinjectsSkillsForCodexOnly(t *testing.T) {
	oldSettle := sendSettle.set(10 * time.Millisecond)
	oldLook := sendLook.set(10 * time.Millisecond)
	t.Cleanup(func() {
		sendSettle.set(oldSettle)
		sendLook.set(oldLook)
	})

	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	claudeDir := filepath.Join(home, ".claude")
	writeSkillFile(t, filepath.Join(codexDir, "skills"), "tdd", "TDD_RESUME_BODY")
	writeSkillFile(t, filepath.Join(claudeDir, "skills"), "tdd", "TDD_RESUME_BODY")

	dir := t.TempDir()
	f := &fakes{
		saved: model.State{
			Sessions: []model.Session{{ID: "s1", Name: "work", Order: []string{"wcodex", "wclaude", "wworking", "wparked"}}},
			Workspaces: []model.Workspace{
				{
					ID: "wcodex", SessionID: "s1", Name: "codex-idle", Path: dir,
					Lane: model.Lane{Agent: "engineer", Skills: []string{"tdd"}},
					Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "pcodex"}}}, ActiveTab: "t1",
				},
				{
					ID: "wclaude", SessionID: "s1", Name: "claude-idle", Path: dir,
					Lane: model.Lane{Agent: "engineer", Skills: []string{"tdd"}},
					Tabs: []model.Tab{{ID: "t2", Layout: &layout.Node{Pane: "pclaude"}}}, ActiveTab: "t2",
				},
				{
					ID: "wworking", SessionID: "s1", Name: "codex-working", Path: dir,
					Lane: model.Lane{Agent: "engineer", Skills: []string{"tdd"}},
					Tabs: []model.Tab{{ID: "t3", Layout: &layout.Node{Pane: "pwork"}}}, ActiveTab: "t3",
				},
				{
					ID: "wparked", SessionID: "s1", Name: "codex-parked", Path: dir,
					Lane: model.Lane{Agent: "engineer", Skills: []string{"tdd"}},
					Tabs: []model.Tab{{ID: "t4", Layout: &layout.Node{Pane: "ppark"}}}, ActiveTab: "t4",
				},
			},
			Panes: []model.Pane{
				{ID: "pcodex", WorkspaceID: "wcodex", Cwd: dir, Provider: model.ProviderCodex, SessionID: "codex-sess-1", Cmd: []string{"codex"}},
				{ID: "pclaude", WorkspaceID: "wclaude", Cwd: dir, Provider: model.ProviderClaude, SessionID: "claude-sess-1", Cmd: []string{"claude"}},
				{ID: "pwork", WorkspaceID: "wworking", Cwd: dir, Provider: model.ProviderCodex, SessionID: "codex-sess-2", Cmd: []string{"codex"}},
				{ID: "ppark", WorkspaceID: "wparked", Cwd: dir, Provider: model.ProviderCodex, SessionID: "codex-sess-3", Cmd: []string{"codex"}},
			},
			Activities: []model.Activity{
				{PaneID: "pcodex", WorkspaceID: "wcodex", Provider: model.ProviderCodex, State: model.StateCompleted},
				{PaneID: "pclaude", WorkspaceID: "wclaude", Provider: model.ProviderClaude, State: model.StateCompleted},
				{PaneID: "pwork", WorkspaceID: "wworking", Provider: model.ProviderCodex, State: model.StateWorking},
				{PaneID: "ppark", WorkspaceID: "wparked", Provider: model.ProviderCodex, State: model.StateParked},
			},
		},
	}
	var d *Daemon
	o := f.options()
	o.SkillsEnv = func(workDir string, _ []string) skills.Env {
		if d != nil {
			if !d.mu.TryLock() {
				t.Errorf("d.mu was held while discovering/pasting resume skills")
			} else {
				d.mu.Unlock()
			}
		}
		return skills.Env{Home: home, ConfigHome: filepath.Join(home, ".config"), ClaudeConfigDir: claudeDir, CodexHome: codexDir, WorkDir: workDir}
	}
	var err error
	d, err = NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.mu.Lock()
		for _, w := range d.mail.wake {
			w.Stop()
		}
		clear(d.mail.queue)
		d.mu.Unlock()
	})

	d.mu.Lock()
	idleCodexQ := slices.Clone(d.mail.queue["pcodex"])
	idleClaudeQ := slices.Clone(d.mail.queue["pclaude"])
	workCodexQ := slices.Clone(d.mail.queue["pwork"])
	d.mu.Unlock()

	// 1. Idle workers must NOT get a queued resume paste (no unsolicited turn).
	if len(idleCodexQ) != 0 {
		t.Fatalf("idle codex got queued turn on resume: %+v", idleCodexQ)
	}
	if len(idleClaudeQ) != 0 {
		t.Fatalf("idle claude got queued turn on resume: %+v", idleClaudeQ)
	}

	waitTyped := func(p *fakePane, from int, needle string) string {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if got := p.got(); len(got) > from && strings.Contains(got[from:], needle) {
				return got[from:]
			}
			time.Sleep(5 * time.Millisecond)
		}
		got := p.got()
		if len(got) > from {
			got = got[from:]
		} else {
			got = ""
		}
		t.Fatalf("timed out waiting for %q, got %q", needle, got)
		return ""
	}

	// 2. Working Codex gets restartLine queued; delivering prepends skills outside d.mu.
	if len(workCodexQ) != 1 || workCodexQ[0].text != restartLine {
		t.Fatalf("working codex queue = %+v, want [restartLine]", workCodexQ)
	}
	pWork := d.panes["pwork"].(*fakePane)
	setScreen(pWork, []string{"› ", "  ? for shortcuts"})
	d.mu.Lock()
	d.resumed["pwork"] = time.Now().Add(-resumeLoad - time.Second)
	d.mu.Unlock()
	d.deliver("pwork")
	workGot := waitTyped(pWork, 0, restartLine)
	if !strings.Contains(workGot, "Resumed session.") || !strings.Contains(workGot, "TDD_RESUME_BODY") || !strings.Contains(workGot, restartLine) {
		t.Fatalf("working codex delivery missing skills or restartLine:\n%q", workGot)
	}
	if strings.Index(workGot, "TDD_RESUME_BODY") > strings.Index(workGot, restartLine) {
		t.Fatalf("skills should precede restartLine:\n%q", workGot)
	}

	// 3. Idle Codex holds skills until the next message is sent, and only pastes once.
	pCodex := d.panes["pcodex"].(*fakePane)
	setScreen(pCodex, []string{"› ", "  ? for shortcuts"})
	d.mu.Lock()
	d.resumed["pcodex"] = time.Now().Add(-resumeLoad - time.Second)
	d.mu.Unlock()
	if res, err := d.sendReport(t.Context(), proto.Send{Pane: "pcodex", Text: "FIRST_MSG", Wait: true, Timeout: 5 * time.Second}); err != nil || !res.Delivered {
		t.Fatalf("send first to idle codex = (%+v, %v), want delivered", res, err)
	}
	got1 := waitTyped(pCodex, 0, "FIRST_MSG\r")
	if !strings.Contains(got1, "Resumed session.") || !strings.Contains(got1, "TDD_RESUME_BODY") || !strings.Contains(got1, "FIRST_MSG") {
		t.Fatalf("first message to idle codex missing resume skills:\n%q", got1)
	}
	// Mark the first turn finished so the second message delivers immediately.
	d.mu.Lock()
	d.mail.typed["pcodex"] = time.Time{}
	d.mu.Unlock()
	if res, err := d.sendReport(t.Context(), proto.Send{Pane: "pcodex", Text: "SECOND_MSG", Wait: true, Timeout: 5 * time.Second}); err != nil || !res.Delivered {
		t.Fatalf("send second to idle codex = (%+v, %v), want delivered", res, err)
	}
	got2 := waitTyped(pCodex, len(got1), "SECOND_MSG\r")
	if strings.Contains(got2, "TDD_RESUME_BODY") || !strings.Contains(got2, "SECOND_MSG") {
		t.Fatalf("second message to codex should not repeat skills:\n%q", got2)
	}

	// 4. Claude keeps skills across resume: sending a message does not paste them.
	pClaude := d.panes["pclaude"].(*fakePane)
	setScreen(pClaude, []string{"────────", "❯ ", "────────"})
	d.mu.Lock()
	d.resumed["pclaude"] = time.Now().Add(-resumeLoad - time.Second)
	d.mu.Unlock()
	if res, err := d.sendReport(t.Context(), proto.Send{Pane: "pclaude", Text: "CLAUDE_MSG", Wait: true, Timeout: 5 * time.Second}); err != nil || !res.Delivered {
		t.Fatalf("send to claude = (%+v, %v), want delivered", res, err)
	}
	claudeGot := waitTyped(pClaude, 0, "CLAUDE_MSG\r")
	if strings.Contains(claudeGot, "TDD_RESUME_BODY") || !strings.Contains(claudeGot, "CLAUDE_MSG") {
		t.Fatalf("claude should not paste resume skills:\n%q", claudeGot)
	}

	// 5. Unparking a parked Codex pane must NOT queue a turn on its own; next message carries skills.
	d.mu.Lock()
	parked, uerr := d.unparkErr("ppark")
	parkQ := slices.Clone(d.mail.queue["ppark"])
	d.mu.Unlock()
	if !parked || uerr != nil {
		t.Fatalf("unparkErr(ppark) = (%v, %v), want (true, nil)", parked, uerr)
	}
	if len(parkQ) != 0 {
		t.Fatalf("unparked codex got unsolicited queued turn: %+v", parkQ)
	}
	pPark := d.panes["ppark"].(*fakePane)
	setScreen(pPark, []string{"› ", "  ? for shortcuts"})
	d.mu.Lock()
	delete(d.park.waking, "ppark")
	d.resumed["ppark"] = time.Now().Add(-resumeLoad - time.Second)
	d.mu.Unlock()
	if err := d.prompt(proto.Prompt{Pane: "ppark", Text: "AFTER_UNPARK"}); err != nil {
		t.Fatalf("prompt after unpark: %v", err)
	}
	parkGot := waitTyped(pPark, 0, "AFTER_UNPARK\r")
	if !strings.Contains(parkGot, "Resumed session.") || !strings.Contains(parkGot, "TDD_RESUME_BODY") || !strings.Contains(parkGot, "AFTER_UNPARK") {
		t.Fatalf("prompt after unpark missing resume skills:\n%q", parkGot)
	}
}
