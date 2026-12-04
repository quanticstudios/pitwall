package daemon

import (
	"fmt"
	"os"
	"path/filepath"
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

func TestFleetRoutingReadsAntigravityQuota(t *testing.T) {
	s := fleetRoutingSettings(config.RoutingStatic)
	s.Fleet.LimitFallbackAt = 85
	s.Presets[0] = config.AgentPreset{Name: "Neon", Agent: "agy", Args: []string{"--model", "orchestrator-neon"}}
	s.Fleet.Lanes[0].Preset = "Neon"
	bin := t.TempDir()
	reset := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	must(t, os.WriteFile(filepath.Join(bin, "agy"), []byte(fmt.Sprintf(`#!/bin/sh
[ "$1 $2" = "usage --json" ] || exit 1
cat <<'JSON'
{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
  {"name":"Gemini Models","description":"Models within this group: Orchestrator (Neon)",
   "buckets":[{"window":"5h","remaining_fraction":0.15,"reset_time":%q}]}
]}}}
JSON
`, reset)), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	repo := gitRepo(t)
	d, _, sock := controlDaemon(t, func(o *Options) {
		o.Fleet = func() config.Settings { return s }
		o.Limits = func() []flow.Limit { return nil }
	})
	c := dialJSON(t, sock)
	c.hello(t)
	r := c.call(t, fmt.Sprintf(`{"type":"worktreeNew","id":"1","repo":%q,"name":"quota","lane":"small","routing":"auto","cmd":["fix CI"]}`, repo))
	tab, _ := dataOf(r)["tab"].(string)
	st := snapshot(d)
	w := st.Workspace(tab)
	if w == nil || w.Lane.Driver != "Opus" || w.Lane.Route == nil || len(w.Lane.Route.Rejected) != 1 ||
		w.Lane.Route.Rejected[0].UsageUnknown || !strings.Contains(w.Lane.Route.Rejected[0].Reason, "Gemini Models 5h at 85%") {
		t.Fatalf("start result %v, workspace %+v", r, w)
	}
}

func TestFleetRoutingRefusalReportsReset(t *testing.T) {
	s := fleetRoutingSettings(config.RoutingAuto)
	now := time.Now().UTC().Truncate(time.Second)
	soon, later := now.Add(time.Hour), now.Add(3*time.Hour)
	d := &Daemon{routing: fleetRouting{limits: []flow.Limit{
		{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Used: 85, Resets: soon}}},
		{Provider: model.ProviderClaude, Seen: now, Windows: []flow.Window{{Used: 90, Resets: later}}},
	}}}
	_, _, err := d.routeWorkspace(s, &proto.NewWorkspace{Lane: "small"}, "fix CI", now)
	if err == nil || !strings.Contains(err.Error(), "skipped Sol") || !strings.Contains(err.Error(), "skipped Opus") ||
		!strings.Contains(err.Error(), "usage resets at "+soon.Format(time.RFC3339)) || strings.Contains(err.Error(), later.Format(time.RFC3339)) {
		t.Fatalf("refusal = %v, want both rejections and the earliest usage reset %s", err, soon)
	}
}

func fleetWorkerNamed(s model.State, name string) *model.Workspace {
	if i := slices.IndexFunc(s.Workspaces, func(w model.Workspace) bool { return w.Name == name }); i >= 0 {
		return &s.Workspaces[i]
	}
	return nil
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
			d.refreshFleetLimits(t.Context(), s)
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
