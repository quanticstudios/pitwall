package remote

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestFleetRoutesReadOnly(t *testing.T) {
	s, _ := newServer(t)
	s.Tabs = func() []Tab { return nil }
	s.Fleet = &FleetSource{State: func() model.State { return model.State{} }}
	h := s.Handler()
	token := pairDevice(t, s, h, "phone")
	for _, path := range []string{"/api/fleet", "/api/stream"} {
		if status, _ := call(t, h, "GET", path, "", ""); status != http.StatusUnauthorized {
			t.Errorf("GET %s without token = %d, want 401", path, status)
		}
	}
	// The phone's Fleet page read messages here; it is gone, and so is the route.
	if status, _ := call(t, h, "GET", "/api/fleet/messages", token, ""); status != http.StatusNotFound {
		t.Errorf("GET /api/fleet/messages = %d, want 404", status)
	}
	for _, path := range []string{"/api/fleet", "/api/fleet/messages", "/api/fleet/dispatch"} {
		status, _ := call(t, h, "POST", path, token, `{"owner":"o","task":"x"}`)
		if status != http.StatusMethodNotAllowed && status != http.StatusNotFound {
			t.Errorf("POST %s with token = %d, want 405 or 404", path, status)
		}
	}
}

func TestFleetSnapshotEvaluatesSilence(t *testing.T) {
	s, _ := newServer(t)
	ended := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	now := ended.Add(fleet.SilentAfter - time.Second)
	s.now = func() time.Time { return now }
	s.Tabs = func() []Tab { return nil }
	s.Fleet = &FleetSource{State: func() model.State {
		return model.State{
			Sessions: []model.Session{{ID: "s", Name: "work"}},
			Workspaces: []model.Workspace{
				{ID: "o", SessionID: "s", Name: "lead", RepoRoot: "/r"},
				{ID: "w", SessionID: "s", Parent: "o", Name: "worker", Branch: "eng-1-task", RepoRoot: "/r",
					Lane: model.Lane{Start: ended.Add(-5 * time.Minute)}},
			},
			Activities: []model.Activity{{WorkspaceID: "w", PaneID: "pw", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: ended}},
			WorkerHistory: map[string][]model.WorkerEvent{
				"w": {{State: model.LaneWorking, At: ended.Add(-5 * time.Minute)}, {State: model.LaneIdle, At: ended}},
			},
		}
	}}
	h := s.Handler()
	token := pairDevice(t, s, h, "phone")

	fetch := func() *fleet.Lane {
		t.Helper()
		status, body := call(t, h, "GET", "/api/fleet", token, "")
		if status != http.StatusOK {
			t.Fatalf("GET /api/fleet = %d %s", status, body)
		}
		var snaps []fleet.Snapshot
		if err := json.Unmarshal([]byte(body), &snaps); err != nil {
			t.Fatal(err)
		}
		return snaps[0].Graph.Lanes()[0]
	}

	if l := fetch(); l.Silent || l.Attention != fleet.AttentionNone {
		t.Fatalf("before SilentAfter: silent=%v att=%v", l.Silent, l.Attention)
	}
	now = ended.Add(fleet.SilentAfter)
	if l := fetch(); !l.Silent || l.Attention != fleet.AttentionNeedsYou {
		t.Fatalf("at SilentAfter: silent=%v att=%v", l.Silent, l.Attention)
	}
}
