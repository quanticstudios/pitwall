package remote

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// FleetCursor is a journal position in ascending send order.
type FleetCursor struct {
	At  time.Time `json:"at"`
	Seq uint64    `json:"seq"`
	ID  string    `json:"id"`
}

// FleetPage holds a page of retained journal entries and the next cursor.
type FleetPage struct {
	Messages []model.FleetMessage `json:"messages"`
	Next     string               `json:"next,omitempty"`
}

// FleetSource provides the phone's read-only fleet data.
type FleetSource struct {
	State    func() model.State
	Settings func() config.Settings
	Messages func(after FleetCursor, workspace string, limit int) ([]model.FleetMessage, error)
	Watch    func() (<-chan model.FleetMessage, func())
}

func (f *FleetSource) snapshots(now time.Time) []fleet.Snapshot {
	st := f.State()
	var settings config.Settings
	if f.Settings != nil {
		settings = f.Settings()
	}
	out := make([]fleet.Snapshot, 0, len(st.Sessions))
	for _, s := range st.Sessions {
		v := fleet.SnapshotOfAtSettings(st, s.ID, now, settings)
		if len(v.Plans) > 0 || len(v.Graph.Orchestrators) > 0 {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) fleetSnapshot(w http.ResponseWriter, _ *http.Request, _ Device) {
	writeJSON200(w, s.Fleet.snapshots(s.now()))
}

func (s *Server) fleetMessages(w http.ResponseWriter, r *http.Request, _ Device) {
	q := r.URL.Query()
	now := s.now()
	var after FleetCursor
	switch q.Get("window") {
	case "live", "":
		after.At = now.Add(-15 * time.Minute)
	case "today":
		after.At = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	default:
		http.Error(w, "window must be live or today", http.StatusBadRequest)
		return
	}
	if cursor := q.Get("cursor"); cursor != "" {
		after = FleetCursor{}
		b, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(b, &after) != nil || after.ID == "" || after.At.IsZero() {
			http.Error(w, "invalid fleet message cursor", http.StatusBadRequest)
			return
		}
	}
	limit := 50
	if value := q.Get("limit"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 200 {
			http.Error(w, "limit must be between 1 and 200", http.StatusBadRequest)
			return
		}
		limit = n
	}
	rows, err := s.Fleet.Messages(after, q.Get("workspace"), limit+1)
	if err != nil {
		http.Error(w, "could not read fleet messages", http.StatusInternalServerError)
		return
	}
	page := FleetPage{Messages: rows}
	if len(rows) > limit {
		last := rows[limit-1]
		b, _ := json.Marshal(FleetCursor{At: last.At, Seq: last.Seq, ID: last.ID})
		page.Next = base64.RawURLEncoding.EncodeToString(b)
		page.Messages = rows[:limit]
	}
	if page.Messages == nil {
		page.Messages = []model.FleetMessage{}
	}
	writeJSON200(w, page)
}

// fleetEvent sends a replacement snapshot once on connect, and when the
// plans or their lane facts change.
func (f *FleetSource) fleetEvent(at time.Time, last *[]fleet.Snapshot, send func(string, any) bool) bool {
	now := f.snapshots(at)
	event := "fleet-lanes"
	if *last == nil || !slices.EqualFunc(*last, now, func(a, b fleet.Snapshot) bool {
		return *a.Session == *b.Session && a.Owner == b.Owner && reflect.DeepEqual(a.Plans, b.Plans)
	}) {
		event = "fleet-plan"
	} else if reflect.DeepEqual(*last, now) {
		return true
	}
	*last = now
	return send(event, now)
}
