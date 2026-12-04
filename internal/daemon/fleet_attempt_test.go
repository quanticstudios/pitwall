package daemon

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

func TestFleetAttemptFreezesTimebox(t *testing.T) {
	for _, tb := range []time.Duration{0, 30 * time.Minute} {
		t.Run(tb.String(), func(t *testing.T) {
			s := fleetSettings()
			s.Fleet.Lanes[0].Timebox = tb
			f := &fakes{saved: model.State{
				Sessions: []model.Session{{ID: "s", Name: "work"}},
				Projects: []model.Project{{ID: "g", SessionID: "s", Root: t.TempDir(), Kind: model.ProjectGroup}},
			}}
			o := f.options()
			o.Fleet = func() config.Settings { return s }
			d, err := NewWith(o)
			if err != nil {
				t.Fatal(err)
			}
			cmd := append([]string{"claude"}, config.WithModel("claude", []string{"--effort", "high"}, "sonnet")...)
			if err := d.newWorkspace(t.Context(), proto.NewWorkspace{ProjectID: "g", Name: "worker", Lane: "small", Driver: "Quick", Cmd: cmd}); err != nil {
				t.Fatal(err)
			}
			st := snapshot(d)
			l, p := st.Workspaces[0].Lane, st.Panes[0]
			if l.Driver != "Quick" || l.RouteReason == "" || l.Model != "sonnet" || l.Effort != "high" ||
				l.OrigStart.IsZero() || !l.OrigStart.Equal(l.AttemptStart) || l.Timebox != tb ||
				p.Model != "sonnet" || p.Effort != "high" {
				t.Fatalf("launch facts: lane %+v, pane %+v", l, p)
			}
			s.Fleet.Lanes[0].Timebox = time.Minute
			d.checkFleet(l.AttemptStart.Add(2 * time.Minute))
			if l := snapshot(d).Workspaces[0].Lane; l.Timebox != tb || l.Nudged {
				t.Fatalf("config edit changed attempt's timebox: %+v", l)
			}
			claudeHook(t, d, p.ID, `{"hook_event_name":"SessionStart","source":"startup","session_id":"test-session"}`)
			payload := agent.EncodeStatusline(agent.StatuslineState{ModelName: "Opus 5.5", Effort: "max"})
			if err := d.agentEvent(t.Context(), proto.AgentEvent{Pane: p.ID, Provider: "report", Payload: payload}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "state.json")
			if err := store.Save(path, snapshot(d)); err != nil {
				t.Fatal(err)
			}
			loaded, err := store.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if p := loaded.Panes[0]; p.Model != "Opus 5.5" || p.Effort != "max" {
				t.Errorf("restored pane: %+v", p)
			}
			if got := loaded.Workspaces[0].Lane; !got.OrigStart.Equal(l.OrigStart) || got.Model != "sonnet" || got.Timebox != tb {
				t.Errorf("restored lane: %+v", got)
			}
		})
	}
}

func TestPaneModelFromScreen(t *testing.T) {
	for _, tt := range []struct {
		provider model.Provider
		footer   string
		model    string
		effort   string
	}{
		{model.ProviderCodex, "GPT-6.2-Astra xhigh · ~/repo", "gpt-6.2-astra", "xhigh"},
		{model.ProviderAntigravity, "? for shortcuts  auto · Gemini 4 Neon · high", "Gemini 4 Neon", "high"},
	} {
		t.Run(string(tt.provider), func(t *testing.T) {
			d, f, _ := phoneDaemon(t)
			d.mu.Lock()
			d.st.Panes[0].Provider = tt.provider
			d.mu.Unlock()
			f.pane(0).draw("> ", tt.footer)
			waitUntil(t, "pane snapshot shows its footer's model and effort", func() bool {
				p := snapshot(d).Panes[0]
				return p.Model == tt.model && p.Effort == tt.effort
			})
		})
	}
}

func TestFleetFailedRespawnKeepsWorker(t *testing.T) {
	s := fleetSettings()
	d, _ := fleetDaemon(t, time.Now(), &s)
	d.mu.Lock()
	d.st.Workspaces[1].Lane.Driver = "Quick"
	d.st.Workspaces[1].Lane.Model = "sonnet"
	old := d.panes["wa"]
	d.mu.Unlock()
	before := snapshot(d).Workspaces[1].Lane
	fail := errors.New("agent did not start")
	d.o.StartPane = func(pane.Config) (Pane, error) { return nil, fail }
	if err := d.respawn(t.Context(), s, escalation{ws: "w", pane: "wa"}, config.AgentPreset{Name: "Deep", Agent: "claude"}); !errors.Is(err, fail) {
		t.Fatalf("respawn: %v", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace("w")
	if d.panes["wa"] != old || !reflect.DeepEqual(w.Lane, before) || !slices.Equal(layout.Panes(w.Tabs[0].Layout), []string{"wa"}) {
		t.Fatalf("failed respawn changed lane or pane: %+v", w)
	}
	select {
	case <-old.Done():
		t.Fatal("old pane exited")
	default:
	}
}
