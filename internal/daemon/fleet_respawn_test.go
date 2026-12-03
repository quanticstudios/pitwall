package daemon

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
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
	d.mu.Unlock()

	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: "w", Preset: "Nope"}); err == nil {
		t.Fatal("an unknown preset respawned")
	}
	st := snapshot(d)
	if !slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.ID == "wa" }) || !strings.HasPrefix(st.Notice, respawnRefused) {
		t.Fatalf("after a refused respawn: notice %q, panes %+v", st.Notice, st.Panes)
	}

	if err := d.handle(t.Context(), proto.RespawnAs{Workspace: "w", Preset: "Deep"}); err != nil {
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
}
