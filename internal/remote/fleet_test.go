package remote

import (
	"net/http"
	"testing"
	"time"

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
