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
	for _, path := range []string{"/api/fleet", "/api/fleet/messages", "/api/stream"} {
		if status, _ := call(t, h, "GET", path, "", ""); status != http.StatusUnauthorized {
			t.Errorf("GET %s without token = %d, want 401", path, status)
		}
	}
	for _, path := range []string{"/api/fleet", "/api/fleet/messages", "/api/fleet/dispatch"} {
		status, _ := call(t, h, "POST", path, token, `{"owner":"o","task":"x"}`)
		if status != http.StatusMethodNotAllowed && status != http.StatusNotFound {
			t.Errorf("POST %s with token = %d, want 405 or 404", path, status)
		}
	}
}

func TestFleetMessageWindows(t *testing.T) {
	s, _ := newServer(t)
	zone := time.FixedZone("daemon", 5*60*60)
	now := time.Date(2026, 1, 2, 0, 5, 0, 0, zone)
	var got FleetCursor
	var ws string
	var limit int
	s.Fleet = &FleetSource{Messages: func(after FleetCursor, workspace string, n int) ([]model.FleetMessage, error) {
		got, ws, limit = after, workspace, n
		return nil, nil
	}}
	h := s.Handler()
	token := pairDevice(t, s, h, "phone")
	s.now = func() time.Time { return now }
	for _, tc := range []struct {
		window string
		start  time.Time
	}{
		{"live", now.Add(-15 * time.Minute)},
		{"today", time.Date(2026, 1, 2, 0, 0, 0, 0, zone)},
	} {
		t.Run(tc.window, func(t *testing.T) {
			status, body := call(t, h, "GET", "/api/fleet/messages?workspace=w&limit=3&window="+tc.window, token, "")
			if status != 200 || body != "{\"messages\":[]}\n" || !got.At.Equal(tc.start) || got.ID != "" || ws != "w" || limit != 4 {
				t.Fatalf("response %d %s, cursor %+v, workspace %q, limit %d", status, body, got, ws, limit)
			}
		})
	}
	for _, q := range []string{"cursor=invalid", "limit=201", "window=week"} {
		if status, _ := call(t, h, "GET", "/api/fleet/messages?"+q, token, ""); status != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", q, status)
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
