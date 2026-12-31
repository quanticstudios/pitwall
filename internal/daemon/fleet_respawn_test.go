package daemon

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// TestRespawnAs replaces a worker's agent with the preset the fleet view
// asked for, keeps its lane and records the old driver; an unknown preset
// leaves the old agent running and says why.
func TestRespawnAs(t *testing.T) {
	now := time.Now()
	s := fleetSettings()
	s.Presets = []config.AgentPreset{{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus"}}}
	d, _ := fleetDaemon(t, now, &s)
	d.mu.Lock()
	w := d.workspace("w")
	w.Lane.Driver, w.Lane.Model, w.Lane.Timebox = "Quick", "sonnet", 30*time.Minute
	key := prKey(d.st.LivePath(*w), w.Branch)
	d.prs.sent[key] = []string{"h1", "h2", "h3"}
	d.prs.red[key] = prRed{}
	w.Lane.CISent, w.Lane.CISentAt = 3, now
	d.mu.Unlock()

	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: "w", Pane: "wa", Preset: "Nope"}); err == nil {
		t.Fatal("an unknown preset respawned")
	}
	st := snapshot(d)
	if !slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.ID == "wa" }) || !strings.HasPrefix(st.Notice, proto.RespawnRefusedPrefix) {
		t.Fatalf("after a refused respawn: notice %q, panes %+v", st.Notice, st.Panes)
	}

	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: "w", Pane: "wa", Preset: "Deep"}); err != nil {
		t.Fatal(err)
	}
	st = snapshot(d)
	l := st.Workspace("w").Lane
	if slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.ID == "wa" }) {
		t.Fatal("the old agent pane is still open")
	}
	if l.Name != "small" || l.Driver != "Deep" || l.PrevDriver != "Quick" || l.PrevModel != "sonnet" || l.Escalated ||
		!strings.Contains(l.RouteReason, "Respawned as Deep") || l.Timebox != 30*time.Minute {
		t.Fatalf("lane after respawn: %+v", l)
	}
	if st.Notice != "" {
		t.Fatalf("notice %q after a respawn that worked", st.Notice)
	}
	if l.CISent != 3 || !l.CISentAt.Equal(now) {
		t.Fatalf("the respawn lost the worker's CI send-backs: %d at %v", l.CISent, l.CISentAt)
	}
	if _, ok := d.prs.sent[key]; ok {
		t.Fatal("the replacement inherited the exhausted retry count")
	}
	if _, ok := d.prs.red[key]; ok {
		t.Fatal("the replacement inherited the previous failing head")
	}
}

func TestRespawnAsLeavesShell(t *testing.T) {
	s := fleetSettings()
	s.Presets = []config.AgentPreset{{Name: "Deep", Agent: "claude"}}
	d, _ := fleetDaemon(t, time.Now(), &s)
	d.mu.Lock()
	w := d.workspace("w")
	w.Tabs[0].Layout = &layout.Node{Pane: "sh"}
	d.panes["sh"] = d.panes["wa"]
	delete(d.panes, "wa")
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == "wa" {
			d.st.Panes[i] = model.Pane{ID: "sh", WorkspaceID: "w"}
		}
	}
	d.mu.Unlock()

	for _, pane := range []string{"wa", "sh"} {
		if err := d.handle(t.Context(), proto.RespawnAs{Workspace: "w", Pane: pane, Preset: "Deep"}); err == nil {
			t.Fatalf("Respawn as accepted pane %s", pane)
		}
	}
	st := snapshot(d)
	if st.Workspace("w").Tabs[0].Layout.Pane != "sh" {
		t.Fatal("Respawn as closed the shell")
	}
}

func TestRespawnAsRevalidatesConfirmedPane(t *testing.T) {
	s := fleetSettings()
	s.Presets = []config.AgentPreset{{Name: "Deep", Agent: "claude"}}
	d, _ := fleetDaemon(t, time.Now(), &s)
	d.o.DiffStat = func(context.Context, string) (string, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.st.Panes {
			if d.st.Panes[i].ID == "wa" {
				d.st.Panes[i].Exited = true
			}
		}
		return "", nil
	}
	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: "w", Pane: "wa", Preset: "Deep"}); err == nil {
		t.Fatal("Respawn as replaced a pane that exited while it prepared the brief")
	}
	st := snapshot(d)
	if got := st.Workspace("w").Tabs[0].Layout.Pane; got != "wa" {
		t.Fatalf("worker's pane is %q, want wa", got)
	}
}

func TestRespawnAsSocketKinds(t *testing.T) {
	f := &fakes{}
	d, sock, stop := runDaemon(t, f, func(*Options) {})
	defer stop()
	for _, kind := range []string{"cli", "watch", "hook", "", "other", "gui"} {
		t.Run(kind, func(t *testing.T) {
			c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: kind, Cwd: t.TempDir()})
			c.send(proto.RespawnAs{Workspace: "missing", Preset: "Deep"})
			for {
				select {
				case m, ok := <-c.in:
					if !ok {
						t.Fatal("socket closed without a reply")
					}
					if e, ok := m.(proto.Error); ok {
						if gui := kind == "gui"; strings.Contains(e.Message, "GUI connection") == gui {
							t.Fatalf("%q received %q", kind, e.Message)
						}
						if got := strings.HasPrefix(snapshot(d).Notice, proto.RespawnRefusedPrefix); got != (kind == "gui") {
							t.Fatalf("%q reached the handler: %v", kind, got)
						}
						return
					}
				case <-time.After(2 * time.Second):
					t.Fatal("no Respawn as reply")
				}
			}
		})
	}
}
