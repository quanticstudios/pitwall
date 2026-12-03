package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func fleetRoutingSettings(policy string) config.Settings {
	return config.Settings{
		Fleet: config.FleetSettings{On: true, Routing: policy, Lanes: []config.LaneSettings{
			{Name: "small", Preset: "Sol", Fallbacks: []string{"Opus"}},
		}},
		Presets: []config.AgentPreset{
			{Name: "Sol", Agent: "codex", Args: []string{"--model", "sol", "-c", "model_reasoning_effort=high"}},
			{Name: "Opus", Agent: "claude", Args: []string{"--model", "opus", "--effort", "max"}},
		},
	}
}

func TestFleetRoutingUsesCallerPathsAfterFallback(t *testing.T) {
	s := fleetRoutingSettings(config.RoutingAuto)
	s.Fleet.Contract = filepath.Join(t.TempDir(), "missing-contract")
	callerDir := t.TempDir()
	contract := filepath.Join(callerDir, "contract")
	must(t, os.WriteFile(contract, []byte("Commit the fix.\n"), 0o600))
	program := filepath.Join(callerDir, "claude")
	f := &fakes{saved: model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Projects: []model.Project{{ID: "g", SessionID: "s", Root: t.TempDir(), Kind: model.ProjectGroup}},
	}}
	o := f.options()
	o.Fleet = func() config.Settings { return s }
	d, err := NewWith(o)
	must(t, err)
	now := time.Now()
	d.routing.limits = []flow.Limit{{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Used: 90, Resets: now.Add(time.Hour)}}}}
	must(t, d.newWorkspace(t.Context(), proto.NewWorkspace{
		ProjectID: "g", Lane: "small", LaneBrief: "fix CI", LaneContract: contract,
		LanePrograms: map[string]string{"codex": filepath.Join(callerDir, "codex"), "claude": program},
	}))
	cmd := snapshot(d).Panes[0].Cmd
	if cmd[0] != program || cmd[len(cmd)-1] != "Commit the fix.\n\nfix CI" {
		t.Fatalf("worker command = %q", cmd)
	}
}

func TestFleetContractReadLeavesDaemonUnlocked(t *testing.T) {
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("requires a POSIX FIFO")
	}
	s := fleetRoutingSettings(config.RoutingStatic)
	s.Fleet.Contract = filepath.Join(t.TempDir(), "contract")
	must(t, exec.Command(mkfifo, s.Fleet.Contract).Run())
	f := &fakes{saved: model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Projects: []model.Project{{ID: "g", SessionID: "s", Root: t.TempDir(), Kind: model.ProjectGroup}},
	}}
	o := f.options()
	o.Fleet = func() config.Settings { return s }
	d, err := NewWith(o)
	must(t, err)
	started := make(chan error, 1)
	go func() {
		started <- d.newWorkspace(t.Context(), proto.NewWorkspace{ProjectID: "g", Lane: "small", LaneBrief: "fix CI"})
	}()
	w, err := os.OpenFile(s.Fleet.Contract, os.O_WRONLY, 0)
	must(t, err)
	defer w.Close()
	acquired := make(chan struct{})
	go func() {
		d.mu.Lock()
		d.mu.Unlock()
		close(acquired)
	}()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Error("contract read holds the daemon lock")
	}
	_, err = w.WriteString("Commit the fix.\n")
	must(t, err)
	must(t, w.Close())
	must(t, <-started)
}

func TestFleetRoutingScreenCooldownExpires(t *testing.T) {
	s := fleetRoutingSettings(config.RoutingAuto)
	s.Presets[0].Agent = "agy"
	s.Presets[0].Args = []string{"--model", "gemini-4-neon"}
	d, f := fleetDaemon(t, time.Now(), &s)
	d.mu.Lock()
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == "wa" {
			d.st.Panes[i].Provider = model.ProviderAntigravity
		}
	}
	if i := d.activityIndex("wa"); i >= 0 {
		d.st.Activities[i].State = model.StateError
	}
	d.mu.Unlock()
	f.paneNamed("wa").draw("API Error: Rate limit reached")
	d.checkLimits()
	d.mu.Lock()
	defer d.mu.Unlock()
	until := d.routing.cooldowns[""][model.ProviderAntigravity]
	if until.IsZero() {
		t.Fatal("rate-limit screen set no cooldown")
	}
	for _, tc := range []struct {
		at   time.Time
		want string
	}{{until.Add(-time.Second), "Opus"}, {until, "Sol"}} {
		m := proto.NewWorkspace{Lane: "small", LaneBrief: "fix CI"}
		if _, _, err := d.routeWorkspace(s, &m, m.LaneBrief, tc.at); err != nil || m.Driver != tc.want {
			t.Fatalf("route at %v: got %q, %v, want %s", tc.at, m.Driver, err, tc.want)
		}
	}
}

func TestFleetRoutingIgnoresOrdinaryOutputAndUserTabs(t *testing.T) {
	for _, tc := range []struct{ pane, output string }{
		{"wa", "⏺ Rate limiting now applies to /api/login; tests pass."},
		{"wa", "● rate limit handling added in retry.go"},
		{"pa", "API Error: 429 Too Many Requests"},
		{"pa", "You've hit your session limit"},
	} {
		t.Run(tc.output, func(t *testing.T) {
			s := fleetRoutingSettings(config.RoutingAuto)
			d, f := fleetDaemon(t, time.Now(), &s)
			claudeHook(t, d, tc.pane, fmt.Sprintf(`{"hook_event_name":"Stop","last_assistant_message":%q}`, tc.output))
			f.paneNamed(tc.pane).draw(tc.output)
			d.checkLimits()
			d.mu.Lock()
			defer d.mu.Unlock()
			if len(d.routing.cooldowns) != 0 {
				t.Fatalf("unexpected cooldown: %v", d.routing.cooldowns)
			}
		})
	}
}

func TestFleetRoutingCooldownUsesProfile(t *testing.T) {
	for _, source := range []string{"hook", "screen"} {
		t.Run(source, func(t *testing.T) {
			s := fleetRoutingSettings(config.RoutingAuto)
			s.Fleet.Lanes[0].Preset, s.Fleet.Lanes[0].Fallbacks = "Opus", []string{"Sol"}
			d, f := fleetDaemon(t, time.Now(), &s)
			d.mu.Lock()
			for i := range d.st.Panes {
				if d.st.Panes[i].ID == "wa" {
					d.st.Panes[i].Env = []string{"PITWALL_PROFILE=work"}
				}
			}
			d.mu.Unlock()
			if source == "hook" {
				claudeHook(t, d, "wa", `{"hook_event_name":"Stop","last_assistant_message":"You've hit your session limit"}`)
			} else {
				claudeHook(t, d, "wa", `{"hook_event_name":"Stop"}`)
				f.paneNamed("wa").draw("API Error: 429 Too Many Requests")
				d.checkLimits()
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			for _, tc := range []struct{ profile, want string }{{"", "Opus"}, {"work", "Sol"}, {"personal", "Opus"}} {
				m := proto.NewWorkspace{Lane: "small", LaneBrief: "fix CI", Env: []string{"PITWALL_PROFILE=" + tc.profile}}
				if _, _, err := d.routeWorkspace(s, &m, m.LaneBrief, time.Now()); err != nil || m.Driver != tc.want {
					t.Errorf("profile %q: got %q, %v, want %q", tc.profile, m.Driver, err, tc.want)
				}
			}
			s.Presets[1].Env = []string{"PITWALL_PROFILE=work"}
			m := proto.NewWorkspace{Lane: "small", LaneBrief: "fix CI"}
			if _, _, err := d.routeWorkspace(s, &m, m.LaneBrief, time.Now()); err != nil || m.Driver != "Sol" {
				t.Errorf("preset with a cooling profile: got %q, %v, want Sol", m.Driver, err)
			}
		})
	}
}
