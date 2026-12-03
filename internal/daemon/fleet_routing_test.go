package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
)

func fleetWorkerNamed(s model.State, name string) *model.Workspace {
	if i := slices.IndexFunc(s.Workspaces, func(w model.Workspace) bool { return w.Name == name }); i >= 0 {
		return &s.Workspaces[i]
	}
	return nil
}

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

func TestFleetRoutingClientPaths(t *testing.T) {
	for _, mode := range []string{config.RoutingStatic, config.RoutingAuto} {
		t.Run(mode, func(t *testing.T) {
			s := fleetRoutingSettings(mode)
			s.Presets[0].Name, s.Presets[0].Args[1] = "Spark", "gpt-5.3-codex-spark"
			s.Fleet.Lanes[0].Preset = "Spark"
			repo := gitRepo(t)
			now := time.Now()
			limits := []flow.Limit{{Provider: model.ProviderCodex, ID: "codex_spark", Name: "GPT-Spark",
				Seen: now, Windows: []flow.Window{{Minutes: 300, Used: 85, Resets: now.Add(time.Hour)}}}}
			d, _, sock := controlDaemon(t, func(o *Options) {
				o.Fleet = func() config.Settings { return s }
				o.Limits = func() []flow.Limit { return limits }
			})
			d.refreshFleetLimits()
			c := dialJSON(t, sock)
			c.hello(t)
			result := c.call(t, fmt.Sprintf(`{"type":"worktreeNew","id":"1","repo":%q,"name":"web","lane":"small","cmd":["fix","CI"]}`, repo))
			if dataOf(result)["tab"] == nil {
				t.Fatal(result)
			}
			p, _, err := d.phoneStart(remote.NewTab{Dir: repo, Worktree: true, Branch: "phone", Lane: "small", Brief: "fix CI"})
			if err != nil {
				t.Fatal(err)
			}
			if p == "" {
				t.Fatal("phone start returned no tab")
			}
			var project string
			for _, p := range snapshot(d).Projects {
				if p.Root == repo {
					project = p.ID
				}
			}
			native := dial(t, sock, "cli")
			native.send(proto.NewWorkspace{ProjectID: project, Name: "native", Lane: "small", LaneBrief: "fix CI"})
			native.send(proto.Sync{})
			st := native.waitState("native fleet worker", func(s model.State) bool { return fleetWorkerNamed(s, "native") != nil })
			for _, name := range []string{"web", "phone", "native"} {
				w := fleetWorkerNamed(st, name)
				if w == nil || w.Lane.Route == nil {
					t.Fatalf("%s: missing route", name)
				}
				l := w.Lane
				if mode == config.RoutingStatic {
					if l.Driver != "Spark" || l.Model != "gpt-5.3-codex-spark" || l.Effort != "high" || len(l.Route.Rejected) != 0 {
						t.Fatalf("%s: %+v", name, l)
					}
				} else if l.Driver != "Opus" || l.Model != "opus" || l.Effort != "max" || len(l.Route.Rejected) != 1 ||
					!strings.Contains(l.Route.Rejected[0].Reason, "GPT-Spark 5h at 85%") {
					t.Fatalf("%s: %+v, route %+v", name, l, l.Route)
				}
			}
		})
	}
}

func TestFleetRoutingCapOverrideAndCooldown(t *testing.T) {
	s := fleetRoutingSettings(config.RoutingAuto)
	s.Fleet.Concurrency = map[model.Provider]int{model.ProviderCodex: 1}
	repo := gitRepo(t)
	d, _, sock := controlDaemon(t, func(o *Options) {
		o.Fleet = func() config.Settings { return s }
		o.Derive = agent.Derive
	})
	c := dialJSON(t, sock)
	c.hello(t)
	start := func(name, extra string) model.Workspace {
		t.Helper()
		r := c.call(t, fmt.Sprintf(`{"type":"worktreeNew","id":"1","repo":%q,"name":%q,"lane":"small","cmd":["fix CI"]%s}`, repo, name, extra))
		id, _ := dataOf(r)["tab"].(string)
		st := snapshot(d)
		if w := st.Workspace(id); w != nil {
			return *w
		}
		t.Fatalf("%s: %v", name, r)
		return model.Workspace{}
	}
	start("first", "")
	if l := start("second", "").Lane; l.Driver != "Opus" || !strings.Contains(l.Route.Rejected[0].Reason, "worker cap") {
		t.Fatalf("cap: %+v", l)
	}
	if l := start("override", `,"driver":"Sol","reason":"compare the patch"`).Lane; l.Driver != "Sol" || l.RouteReason != "Sol: compare the patch" {
		t.Fatalf("override: %+v", l)
	}

	// The Codex cap rejects Sol. An Opus usage error then rejects Opus.
	st := snapshot(d)
	opus := fleetWorkerNamed(st, "second")
	d.mu.Lock()
	pane := d.agentPane(*opus)
	d.mu.Unlock()
	const msg = "You've hit your session limit"
	claudeHook(t, d, pane, fmt.Sprintf(`{"hook_event_name":"Stop","last_assistant_message":%q}`, msg))
	r := c.call(t, fmt.Sprintf(`{"type":"worktreeNew","id":"1","repo":%q,"name":"refused","lane":"small","cmd":["fix CI"]}`, repo))
	if dataOf(r)["tab"] != nil || !strings.Contains(fmt.Sprint(r), "cooling down") || fleetWorkerNamed(snapshot(d), "refused") != nil {
		t.Fatalf("cooldown: %v", r)
	}
	d.mu.Lock()
	until := d.routing.cooldowns[""][model.ProviderClaude]
	d.mu.Unlock()
	if left := time.Until(until); left < 14*time.Minute || left > 15*time.Minute {
		t.Fatalf("Claude cooldown ends in %s", left)
	}
}

func TestFleetRoutingDoesNotWaitForLimits(t *testing.T) {
	s := fleetRoutingSettings(config.RoutingAuto)
	repo := gitRepo(t)
	reading, release := make(chan struct{}), make(chan struct{})
	d, _, sock := controlDaemon(t, func(o *Options) {
		o.Fleet = func() config.Settings { return s }
		o.Limits = func() []flow.Limit {
			close(reading)
			<-release
			return nil
		}
	})
	t.Cleanup(func() { close(release) })
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("no background limit read started")
	}
	c := dialJSON(t, sock)
	c.hello(t)
	r := c.call(t, fmt.Sprintf(`{"type":"worktreeNew","id":"1","repo":%q,"name":"uncached","lane":"small","cmd":["fix CI"]}`, repo))
	st := snapshot(d)
	w := fleetWorkerNamed(st, "uncached")
	if dataOf(r)["tab"] == nil || w == nil || w.Lane.Route == nil || !w.Lane.Route.UsageUnknown || w.Lane.Driver != "Sol" {
		t.Fatalf("launch during the limit read: %v, tab %+v", r, w)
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
