package daemon

import (
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func secretsOnly(env []string) bool {
	return slices.ContainsFunc(env, guard.SecretsOn) && !slices.ContainsFunc(env, guard.EnvOn)
}

func paneEnv(st model.State, pane string) []string {
	i := slices.IndexFunc(st.Panes, func(p model.Pane) bool { return p.ID == pane })
	if i < 0 {
		return nil
	}
	return st.Panes[i].Env
}

// TestSecretsGate: the secrets rule never refuses a start: no hooks, an
// agent without any, a shell. With the full guard too, the gate holds.
func TestSecretsGate(t *testing.T) {
	t.Setenv(guard.Env, "")
	env := []string{guard.SecretsEnv + "=1", "CLAUDE_CONFIG_DIR=" + t.TempDir()}
	for _, cmd := range [][]string{{"claude"}, {"gemini"}, nil} {
		if err := guardGate(cmd, env, t.TempDir()); err != nil {
			t.Errorf("%q: %v", cmd, err)
		}
		if err := guardGate(cmd, append([]string{guard.Env + "=1"}, env...), t.TempDir()); err == nil {
			t.Errorf("%q: the full guard started without hooks", cmd)
		}
	}
}

// TestSecretsLane: a lane worker an agent opened gets the rule, and so does
// one whose own machine asked for it; a user's lane tab does not.
func TestSecretsLane(t *testing.T) {
	s := fleetRoutingSettings(config.RoutingAuto)
	d, _ := fleetDaemon(t, time.Now(), &s)
	asked := []string{guard.SecretsEnv + "=1"}
	for _, tc := range []struct {
		name string
		on   bool
		m    proto.NewWorkspace
		want bool
	}{
		{"from a pane", true, proto.NewWorkspace{ParentPane: "pa"}, true},
		{"from another machine", true, proto.NewWorkspace{ParentTab: "far"}, true},
		{"a user's", true, proto.NewWorkspace{}, false},
		{"off", false, proto.NewWorkspace{ParentPane: "pa"}, false},
		{"off here, asked there", false, proto.NewWorkspace{ParentTab: "far", Driver: "Sol", Cmd: []string{"codex"}, Env: asked}, true},
	} {
		s.GuardSecrets = tc.on
		tc.m.Lane, tc.m.LaneBrief = "small", "fix CI"
		d.mu.Lock()
		_, _, err := d.routeWorkspace(s, &tc.m, tc.m.LaneBrief, time.Now())
		d.mu.Unlock()
		if err != nil || secretsOnly(tc.m.Env) != tc.want {
			t.Errorf("%s: env %q, %v", tc.name, tc.m.Env, err)
		}
	}
}

// TestSecretsStages: a named agent an agent opened has the rule, and so do
// the stage after it and the agent a respawn starts, though the setting has
// been turned off since.
func TestSecretsStages(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	s.GuardSecrets = true
	d, _, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{Root: repo, ParentPane: "po", Name: "eng", Agent: "engineer", LaneBrief: "Add cache."}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "eng")
	first := d.agentPane(w)
	if env := paneEnv(snapshot(d), first); !secretsOnly(env) {
		t.Fatalf("engineer's env %q", env)
	}
	s.GuardSecrets = false
	provider := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))
	sendStopHook(t, d, first, provider, "Added cache.\nDONE")
	w = waitWorkspaceStage(t, d, "eng", 1)
	second := d.agentPane(w)
	if env := paneEnv(snapshot(d), second); second == first || !secretsOnly(env) {
		t.Fatalf("reviewer's env %q", env)
	}
	d.mu.Lock() // the fakes leave a started pane's agent unset
	d.st.Panes[slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == second })].Provider = model.ProviderClaude
	d.mu.Unlock()
	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: w.ID, Pane: second, Preset: w.Lane.Stages[1].Driver}); err != nil {
		t.Fatal(err)
	}
	w, _ = workspaceByName(snapshot(d), "eng")
	third := w.Tabs[0].Layout.Pane
	if env := paneEnv(snapshot(d), third); third == second || !secretsOnly(env) {
		t.Fatalf("respawned env %q", env)
	}
}

// TestSecretsRespawn: a lane worker from before the rule gets it with the
// agent that takes over, when an agent opened its tab.
func TestSecretsRespawn(t *testing.T) {
	s := fleetSettings()
	s.GuardSecrets = true
	s.Presets = []config.AgentPreset{{Name: "Deep", Agent: "claude"}}
	d, _ := fleetDaemon(t, time.Now(), &s)
	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: "w", Pane: "wa", Preset: "Deep"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range snapshot(d).Panes {
		if p.WorkspaceID == "w" && (p.ID == "wa" || !secretsOnly(p.Env)) {
			t.Errorf("pane %s: env %q", p.ID, p.Env)
		}
	}
}

// TestSecretsAutomation: an automation with guarded = false still has the
// secrets rule, unless guard_secrets is off.
func TestSecretsAutomation(t *testing.T) {
	for _, on := range []bool{true, false} {
		d := automationDaemon(t, "event='tab_done'")
		if !d.automations.settings.GuardSecrets {
			t.Fatal("guard_secrets is off by default")
		}
		d.automations.settings.GuardSecrets = on
		must(t, d.handle(t.Context(), proto.TriggerAutomation{Name: "review"}))
		if env := d.state().Panes[0].Env; secretsOnly(env) != on {
			t.Errorf("guard_secrets %v: env %q", on, env)
		}
	}
}
