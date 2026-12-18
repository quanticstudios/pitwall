package phone

import (
	"context"
	"errors"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// FleetSnapshots reads this machine's fleets. An older daemon has none.
func (c *Client) FleetSnapshots(ctx context.Context) ([]fleet.Snapshot, error) {
	var out []fleet.Snapshot
	err := c.call(ctx, "GET", "api/fleet", nil, &out)
	if errors.Is(err, ErrNotServed) {
		return nil, nil
	}
	c.namespaceFleet(out)
	return out, err
}

func (c *Client) fleetID(id string) string {
	if id == "" {
		return ""
	}
	return NS(c.machine, id)
}

func (c *Client) namespaceFleet(ss []fleet.Snapshot) {
	if c.machine == "" {
		return
	}
	for i := range ss {
		s := &ss[i]
		if s.Session != nil {
			s.Session.ID = sessionID(s.Session.Name)
		}
		s.Owner = c.fleetID(s.Owner)
		plans := make(map[string]model.FleetPlan, len(s.Plans))
		for owner, p := range s.Plans {
			for j := range p.Tasks {
				t := &p.Tasks[j]
				t.ID = c.fleetID(owner + "/" + t.ID)
				t.Workspace = c.fleetID(t.Workspace)
				for k := range t.WaitsFor {
					w := &t.WaitsFor[k]
					w.Task = c.fleetID(owner + "/" + w.Task)
				}
			}
			plans[c.fleetID(owner)] = p
		}
		s.Plans = plans
		for j := range s.Graph.Orchestrators {
			o := &s.Graph.Orchestrators[j]
			o.ID = c.fleetID(o.ID)
		}
		for _, l := range s.Graph.Lanes() {
			if l.Task != "" {
				l.Task = c.fleetID(l.Owner + "/" + l.Task)
			}
			for j := range l.WaitsFor {
				w := &l.WaitsFor[j]
				w.Task = c.fleetID(l.Owner + "/" + w.Task)
			}
			l.ID, l.Owner, l.Workspace = c.fleetID(l.ID), c.fleetID(l.Owner), c.fleetID(l.Workspace)
			for j := range l.Crew {
				m := &l.Crew[j]
				m.ID = c.fleetID(m.ID)
			}
		}
		for j := range s.Graph.Repos {
			r := &s.Graph.Repos[j]
			r.Root = c.fleetID(r.Root)
		}
	}
}
