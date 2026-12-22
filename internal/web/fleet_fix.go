package web

import "context"

// FleetFix asks for a fix round: a fresh agent on a worker's branch, with a
// review and the approaches already ruled out.
type FleetFix struct {
	Session  string // the session Target's tab number or name is in, "" for From's
	Target   string // the worker: a tab address, @ and an id, or a ticket
	From     string // the pane that asks, "" for the user's own shell
	Review   string
	Rejected []string
	Preset   string // "" for the worker's own
	Force    bool   // replace an agent that is mid-turn
}

// fixFleet starts the round fleetFix asks for and answers with the tab and
// pane of its agent.
func fixFleet(ctx context.Context, f fleetControl, msg []byte) (map[string]any, error) {
	var r struct {
		envelope
		Session  string   `json:"session"`
		Tab      string   `json:"tab"`
		FromPane string   `json:"fromPane"`
		Review   string   `json:"review"`
		Rejected []string `json:"rejected"`
		Preset   string   `json:"preset"`
		Force    bool     `json:"force"`
	}
	if err := decode(msg, &r); err != nil {
		return nil, ctlErr{"invalid", err.Error()}
	}
	if r.Tab == "" || r.Review == "" {
		return nil, ctlErr{"invalid", "fleetFix requires a worker in tab, and a review"}
	}
	tab, pane, err := f.FixFleet(ctx, FleetFix{r.Session, r.Tab, r.FromPane, r.Review, r.Rejected, r.Preset, r.Force})
	if err != nil {
		return nil, err
	}
	return map[string]any{"tab": tab, "pane": pane}, nil
}
