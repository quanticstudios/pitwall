package remote

import (
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// FleetSource provides the phone's read-only fleet data.
type FleetSource struct {
	State    func() model.State
	Settings func() config.Settings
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
