package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
)

func setupAgentsTestEnv(t *testing.T) (repo, cfgDir string) {
	t.Helper()
	repo = gitRepo(t)
	cfgDir = t.TempDir()
	stateDir := t.TempDir()
	binDir := t.TempDir()
	for _, cli := range []string{"claude", "codex", "agy"} {
		p := filepath.Join(binDir, exeName(cli))
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv("PITWALL_SOCKET", filepath.Join(t.TempDir(), "none.sock"))
	t.Setenv("PITWALL_PANE", "")
	t.Chdir(repo)
	return repo, cfgDir
}

func TestAgentsLSAndJSON(t *testing.T) {
	repo, cfgDir := setupAgentsTestEnv(t)

	// Repo agent overrides designer, config overrides engineer skills.
	repoAgentDir := filepath.Join(repo, ".pitwall", "agents")
	if err := os.MkdirAll(repoAgentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoAgentDir, "designer.md"), []byte("---\nname: designer\ntitle: Product Designer\nranks_by: {intel: 1, ui_taste: 3, writing: 0, cost: 1}\neffort: high\nskills: [ux-ui]\n---\nDesign the screen.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfgDir, "pitwall"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "pitwall", "config.toml"), []byte("[agents]\nskills = [\"pitwall\"]\n\n[agents.engineer]\nskills = [\"tdd\", \"custom-eng\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fake daemon holds a cycle cast for engineer=neon.
	st := model.State{
		Sessions:   []model.Session{{ID: "s1", Name: "work", Order: []string{"orch"}}},
		Workspaces: []model.Workspace{{ID: "orch", SessionID: "s1", Name: "orch"}},
		Panes:      []model.Pane{{ID: "po", WorkspaceID: "orch"}},
		Fleet:      map[string]model.FleetPlan{"orch": {Cast: map[string]string{"engineer": "neon"}}},
	}
	fakeCLI(t, cliExchange{state: st})
	t.Setenv("PITWALL_PANE", "po")

	var out, errOut bytes.Buffer
	if code := runAgents([]string{"ls"}, &out, &errOut); code != 0 {
		t.Fatalf("agents ls exit %d: %s", code, &errOut)
	}
	text := out.String()
	for _, want := range []string{"AGENT", "PICK", "REASON", "SKILLS", "SOURCE", "engineer", "neon", "cast", "custom-eng", "orchestrator", "fable", "pinned", filepath.Join(".pitwall", "agents", "designer.md")} {
		if !strings.Contains(text, want) {
			t.Errorf("agents ls missing %q:\n%s", want, text)
		}
	}

	// JSON output.
	fakeCLI(t, cliExchange{state: st})
	t.Setenv("PITWALL_PANE", "po")
	out.Reset()
	errOut.Reset()
	if code := runAgents([]string{"ls", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("agents ls --json exit %d: %s", code, &errOut)
	}
	var rows []agentLSRow
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, out.String())
	}
	byName := map[string]agentLSRow{}
	for _, r := range rows {
		byName[r.Name] = r
	}
	if eng := byName["engineer"]; eng.Model != "neon" || eng.Reason != "cast" || !slices.Equal(eng.Skills, []string{"pitwall", "tdd", "custom-eng"}) {
		t.Fatalf("engineer json row = %+v", eng)
	}
	if des := byName["designer"]; !strings.HasSuffix(des.Source, filepath.Join(".pitwall", "agents", "designer.md")) || !slices.Equal(des.Skills, []string{"pitwall", "ux-ui"}) {
		t.Fatalf("designer json row = %+v", des)
	}
	if orch := byName["orchestrator"]; orch.Model != "fable" || orch.Reason != "pinned" {
		t.Fatalf("orchestrator json row = %+v", orch)
	}
}

func TestAgentsWhy(t *testing.T) {
	_, cfgDir := setupAgentsTestEnv(t)
	if err := os.MkdirAll(filepath.Join(cfgDir, "pitwall"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "pitwall", "config.toml"), []byte("[models]\nproviders_off = [\"gemini\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := runAgents([]string{"why", "engineer"}, &out, &errOut); code != 0 {
		t.Fatalf("agents why engineer exit %d: %s", code, &errOut)
	}
	got := out.String()
	for _, want := range []string{"Agent: engineer", "INTEL (x2)", "COST (x3)", "TOTAL", "Left out:", "thinker", "provider off", "pick (auto)"} {
		if !strings.Contains(got, want) {
			t.Errorf("agents why engineer missing %q:\n%s", want, got)
		}
	}

	out.Reset()
	errOut.Reset()
	if code := runAgents([]string{"why", "reviewer", "--author", "opus"}, &out, &errOut); code != 0 {
		t.Fatalf("agents why reviewer exit %d: %s", code, &errOut)
	}
	if got := out.String(); !strings.Contains(got, "other-family") || !strings.Contains(got, "same family as author") {
		t.Fatalf("agents why reviewer unexpected:\n%s", got)
	}

	out.Reset()
	errOut.Reset()
	if code := runAgents([]string{"why", "ghost"}, &out, &errOut); code == 0 || !strings.Contains(errOut.String(), "unknown agent") {
		t.Fatalf("unknown agent: exit %d stderr=%q", code, errOut.String())
	}
}

func TestModelsAndSources(t *testing.T) {
	_, cfgDir := setupAgentsTestEnv(t)
	if err := os.MkdirAll(filepath.Join(cfgDir, "pitwall"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "pitwall", "config.toml"), []byte("[models]\nproviders_off = [\"gemini\"]\n\n[models.opus]\nui_taste = 9.5\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := runModels(nil, &out, &errOut); code != 0 {
		t.Fatalf("models exit %d: %s", code, &errOut)
	}
	got := out.String()
	for _, want := range []string{"MODEL", "INTEL", "UI_TASTE", "WRITING", "COST", "opus", "9.5*", "gemini (off)", "user override"} {
		if !strings.Contains(got, want) {
			t.Errorf("models missing %q:\n%s", want, got)
		}
	}
	for _, off := range []string{"claude (off)", "gpt (off)"} {
		if strings.Contains(got, off) {
			t.Errorf("models unexpectedly marked %q:\n%s", off, got)
		}
	}

	out.Reset()
	errOut.Reset()
	if code := runModels([]string{"--sources"}, &out, &errOut); code != 0 {
		t.Fatalf("models --sources exit %d: %s", code, &errOut)
	}
	got = out.String()
	for _, want := range []string{"opus  Opus 5.6", "override; board default", "AA index [aa]:", "Output $/1M [price]:", "1817 Elo", "1x"} {
		if !strings.Contains(got, want) {
			t.Errorf("models --sources missing %q:\n%s", want, got)
		}
	}
}

// TestAgentsEffortIsThePicks: Astra works at medium in a role that asks for
// high, and ls and why print what the daemon launches.
func TestAgentsEffortIsThePicks(t *testing.T) {
	a := roster.Agent{Name: "engineer", Effort: "high", Model: "astra", RanksBy: map[roster.Axis]int{roster.AxisIntel: 1}}
	env := roster.Env{Scores: roster.ComputeScores(roster.Boards(), nil, nil), FamiliesOn: roster.FamiliesOn(nil)}
	var ls, why bytes.Buffer
	if err := printAgentsLS(&ls, config.Settings{}, []roster.Agent{a}, env, true); err != nil {
		t.Fatal(err)
	}
	if err := printAgentWhy(&why, a, env); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ls.String(), `"effort": "medium"`) || !strings.Contains(why.String(), "effort medium") {
		t.Fatalf("ls %s\nwhy %s", ls.String(), why.String())
	}
}
