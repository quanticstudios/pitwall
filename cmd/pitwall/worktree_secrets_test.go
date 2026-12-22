package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// TestWorktreeSecretsRule: a tab an agent opens with worktree new gets the
// secrets rule and no push guard, by default and on a daemon of any age;
// [agents] guard_secrets turns it off, and a user's own tab never has it.
func TestWorktreeSecretsRule(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	sh, _ = filepath.Abs(sh)
	repo := gitRepo(t)
	t.Chdir(repo)
	before := model.State{
		Sessions:   []model.Session{{ID: "s", Name: "main"}},
		Projects:   []model.Project{{ID: "g", SessionID: "s", Root: repo, Kind: model.ProjectGit}},
		Workspaces: []model.Workspace{{ID: "o", SessionID: "s", ProjectID: "g"}},
		Panes:      []model.Pane{{ID: "op", WorkspaceID: "o"}},
	}
	after := before
	after.Workspaces = append(slices.Clone(before.Workspaces), model.Workspace{ID: "w", SessionID: "s", ProjectID: "g", Name: "fix"})
	rule := []string{"PITWALL_GUARD_SECRETS=1"}
	for _, tc := range []struct {
		name, config, pane string
		level              int
		want               []string
	}{
		{"an agent's worker", "", "op", proto.Level, rule},
		{"with guard_workers", "guard_workers = true", "op", proto.Level, []string{"PITWALL_GUARD=1", rule[0]}},
		{"off", "guard_secrets = false", "op", proto.Level, nil},
		{"the user's tab", "", "", proto.Level, nil},
		{"a daemon that drops variables", "", "op", proto.EnvLevel - 1, rule},
	} {
		cfg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", cfg)
		os.MkdirAll(filepath.Join(cfg, "pitwall"), 0o755)
		os.WriteFile(filepath.Join(cfg, "pitwall", "config.toml"), []byte("[agents]\n"+tc.config+"\n"), 0o600)
		fakeCLI(t, cliExchange{state: before, level: tc.level}, cliExchange{request: func(got any) bool {
			m, ok := got.(proto.NewWorkspace)
			return ok && slices.Equal(m.Env, tc.want) && slices.Equal(m.Cmd, []string{sh, "-c", "true"})
		}, state: after, level: tc.level})
		t.Setenv("PITWALL_PANE", tc.pane)
		if code, _, stderr := worktreeOutput("new", "fix", "--", "sh", "-c", "true"); code != 0 {
			t.Errorf("%s: exit %d: %s", tc.name, code, stderr)
		}
	}
}

// TestWorktreeSecretsOldLane: for a daemon that cannot start a lane itself,
// the CLI prepares the lane's command, and adds the secrets rule to it.
func TestWorktreeSecretsOldLane(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	repo := gitRepo(t)
	t.Chdir(repo)
	before := model.State{
		Sessions:   []model.Session{{ID: "s", Name: "main"}},
		Projects:   []model.Project{{ID: "g", SessionID: "s", Root: repo, Kind: model.ProjectGit}},
		Workspaces: []model.Workspace{{ID: "o", SessionID: "s", ProjectID: "g"}},
		Panes:      []model.Pane{{ID: "op", WorkspaceID: "o"}},
	}
	after := before
	after.Workspaces = append(slices.Clone(before.Workspaces), model.Workspace{ID: "w", SessionID: "s", ProjectID: "g", Name: "fix"})
	for _, tc := range []struct {
		config, pane string
		want         []string
	}{
		{"", "op", []string{"PITWALL_GUARD_SECRETS=1"}},
		{"guard_secrets = false", "op", nil},
		{"", "", nil},
	} {
		cfg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", cfg)
		os.MkdirAll(filepath.Join(cfg, "pitwall"), 0o755)
		os.WriteFile(filepath.Join(cfg, "pitwall", "config.toml"), []byte("[agents]\n"+tc.config+`
[[agents.preset]]
name = "Quick"
agent = "sh"
args = ["-c", "true"]
[fleet]
enabled = true
[fleet.small]
preset = "Quick"
`), 0o600)
		level := proto.FleetRoutingLevel - 1
		fakeCLI(t, cliExchange{state: before, level: level}, cliExchange{request: func(got any) bool {
			m, ok := got.(proto.NewWorkspace)
			return ok && m.Lane == "small" && len(m.Cmd) > 0 && slices.Equal(m.Env, tc.want)
		}, state: after, level: level})
		t.Setenv("PITWALL_PANE", tc.pane)
		if code, _, stderr := worktreeOutput("new", "fix", "--lane", "small", "--", "Fix it."); code != 0 {
			t.Errorf("%q from pane %q: exit %d: %s", tc.config, tc.pane, code, stderr)
		}
	}
}
