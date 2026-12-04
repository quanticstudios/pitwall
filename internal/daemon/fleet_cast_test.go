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

func TestResumeReinjectsSkillsForCodexOnly(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	claudeDir := filepath.Join(home, ".claude")
	writeSkillFile(t, filepath.Join(codexDir, "skills"), "tdd", "TDD_RESUME_BODY")
	writeSkillFile(t, filepath.Join(claudeDir, "skills"), "tdd", "TDD_RESUME_BODY")

	dir := t.TempDir()
	f := &fakes{
		saved: model.State{
			Sessions: []model.Session{{ID: "s1", Name: "work", Order: []string{"wcodex", "wclaude"}}},
			Workspaces: []model.Workspace{
				{
					ID: "wcodex", SessionID: "s1", Name: "codex-w", Path: dir,
					Lane: model.Lane{Agent: "engineer", Skills: []string{"tdd"}},
					Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "pcodex"}}}, ActiveTab: "t1",
				},
				{
					ID: "wclaude", SessionID: "s1", Name: "claude-w", Path: dir,
					Lane: model.Lane{Agent: "engineer", Skills: []string{"tdd"}},
					Tabs: []model.Tab{{ID: "t2", Layout: &layout.Node{Pane: "pclaude"}}}, ActiveTab: "t2",
				},
			},
			Panes: []model.Pane{
				{ID: "pcodex", WorkspaceID: "wcodex", Cwd: dir, Provider: model.ProviderCodex, SessionID: "codex-sess-1", Cmd: []string{"codex"}},
				{ID: "pclaude", WorkspaceID: "wclaude", Cwd: dir, Provider: model.ProviderClaude, SessionID: "claude-sess-1", Cmd: []string{"claude"}},
			},
		},
	}
	o := f.options()
	o.SkillsEnv = func(workDir string, _ []string) skills.Env {
		return skills.Env{Home: home, ConfigHome: filepath.Join(home, ".config"), ClaudeConfigDir: claudeDir, CodexHome: codexDir, WorkDir: workDir}
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}

	d.mu.Lock()
	codexQ := slices.Clone(d.mail.queue["pcodex"])
	claudeQ := slices.Clone(d.mail.queue["pclaude"])
	d.mu.Unlock()

	if len(codexQ) != 1 || !strings.Contains(codexQ[0].text, "Resumed session.") || !strings.Contains(codexQ[0].text, "TDD_RESUME_BODY") {
		t.Fatalf("codex resume queue = %+v, want pasted tdd skill", codexQ)
	}
	if len(claudeQ) != 0 {
		t.Fatalf("claude keeps skills across resume, want empty queue, got %+v", claudeQ)
	}
}
