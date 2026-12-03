package phone

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
)

func TestOldServerFleetFallback(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/stream", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "event: hello\ndata: {\"version\":\"v0.3.26\"}\n\n"+
			"event: tabs\ndata: [{\"id\":\"o\",\"workers\":[{\"tab\":\"w\"}]}]\n\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClient(Creds{Server: srv.URL + "/"})
	var hello, crew bool
	c.Stream(t.Context(), "", func(e Event) {
		switch e.Name {
		case "hello":
			hello = true
			if e.Hello.Fleet {
				t.Error("old hello advertised Fleet")
			}
		case "tabs":
			crew = len(e.Tabs) == 1 && len(e.Tabs[0].Workers) == 1
		default:
			t.Errorf("old server sent event %q", e.Name)
		}
	})
	if !hello || !crew {
		t.Fatal("old server did not return Crew")
	}
	if s, err := c.FleetSnapshots(t.Context()); len(s) != 0 || err != nil {
		t.Fatalf("older server returned fleets %+v, error %v", s, err)
	}
	if p, err := c.FleetMessages(t.Context(), "live", "", "", 0); len(p.Messages) != 0 || p.Next != "" || err != nil {
		t.Fatalf("older server returned page %+v, error %v", p, err)
	}
}

func TestFleetMachineIDs(t *testing.T) {
	f := NewFleet([]Machine{{ID: "first"}, {ID: "second"}})
	for _, machine := range f.Machines {
		f.Set(machine.ID, []remote.Tab{{ID: "o", Item: remote.Item{Session: "work"}}})
	}
	for _, machine := range f.Machines {
		c := f.Client(machine.ID)
		s := fleet.SnapshotOf(model.State{
			Sessions:   []model.Session{{ID: "s", Name: "work", FleetOwner: "o"}},
			Workspaces: []model.Workspace{{ID: "o", SessionID: "s"}},
			Fleet: map[string]model.FleetPlan{"o": {Tasks: []model.FleetTask{
				{ID: "first"}, {ID: "next", WaitsFor: []model.FleetWait{{Task: "first"}}},
			}}},
		}, "s")
		ss := []fleet.Snapshot{s}
		c.namespaceFleet(ss)
		s = ss[0]
		prefix := machine.ID + "/"
		lanes := s.Graph.Lanes()
		plan := s.Plans[prefix+"o"]
		if got := f.MachinesOf(s.Session.ID); !slices.Equal(got, f.Machines) {
			t.Errorf("machine %q snapshot session %q finds machines %v, want %v", machine.ID, s.Session.ID, got, f.Machines)
		}
		if s.Owner != prefix+"o" || s.Graph.Orchestrators[0].ID != s.Owner ||
			len(lanes) != 2 || lanes[0].ID != prefix+"o/first" || lanes[1].WaitsFor[0].Task != lanes[0].Task ||
			plan.Tasks[1].WaitsFor[0].Task != lanes[0].Task || lanes[0].Workspace != "" {
			t.Fatalf("machine %q plan and lanes use different IDs", machine.ID)
		}
		m := c.namespaceMessage(model.FleetMessage{ID: "msg", Broadcast: "broadcast",
			From: model.FleetActor{Kind: model.FleetYou}, To: model.FleetActor{Pane: "p", Workspace: "w", Orchestrator: "o"}})
		if m.ID != prefix+"msg" || m.Broadcast != prefix+"broadcast" || m.From.Pane != "" ||
			m.To.Pane != prefix+"p" || m.To.Workspace != prefix+"w" || m.To.Orchestrator != s.Owner {
			t.Fatalf("machine %q message IDs = %+v", machine.ID, m)
		}
	}
}
