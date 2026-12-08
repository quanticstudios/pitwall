package model

import (
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/layout"
)

// Handoff is the note line, then the chair's reply as it wrote it.
func TestCouncilHandoff(t *testing.T) {
	c := Council{Seats: []CouncilSeat{{Name: "Fable", State: SeatDone}, {Name: "Astra", State: SeatFailed}, {Name: "Neon", State: SeatSatOut}}}
	if got := c.Handoff(); got != "" {
		t.Errorf("no verdict: %q", got)
	}
	c.Verdict = &CouncilVerdict{Agreed: []string{"a", "b", "c"}, Splits: []CouncilSplit{{Point: "d"}}, Raw: "Agreed:\n- a", Parsed: true}
	want := "The council (Fable and Astra) agreed on 3 points and split on 1. Check each point against the code before you change anything, and say which you drop and why.\n\nAgreed:\n- a"
	if got := c.Handoff(); got != want {
		t.Errorf("handoff %q, want %q", got, want)
	}
	c.Verdict = &CouncilVerdict{Agreed: []string{"a"}, Parsed: true}
	if got := c.Handoff(); !strings.HasPrefix(got, "The council (Fable and Astra) agreed on 1 point and split on 0.") {
		t.Errorf("one point: %q", got)
	}
	c.Verdict = &CouncilVerdict{Raw: "prose"}
	if got := c.Handoff(); !strings.HasPrefix(got, "The council (Fable and Astra) gave this verdict.") || !strings.HasSuffix(got, "\n\nprose") {
		t.Errorf("unparsed: %q", got)
	}
}

// A council seat's pane is no agent of its tab, and its activity counts
// for the tab only while it waits on the user.
func TestCouncilSeatsLeaveTheTab(t *testing.T) {
	s := State{
		Workspaces: []Workspace{{ID: "w", Tabs: []Tab{{ID: "t", Layout: &layout.Node{Pane: "a"}}},
			Council: &Council{Pane: "a", Phase: CouncilAnswers, Seats: []CouncilSeat{{Name: "Fable", Pane: "s"}}}}},
		Panes:      []Pane{{ID: "a", WorkspaceID: "w", Provider: ProviderClaude}, {ID: "s", WorkspaceID: "w", Provider: ProviderClaude}},
		Activities: []Activity{{PaneID: "a", WorkspaceID: "w", Provider: ProviderClaude, State: StateCompleted}, {PaneID: "s", WorkspaceID: "w", Provider: ProviderClaude, State: StateWorking}},
	}
	if aps := s.AgentPanes(s.Workspaces[0]); len(aps) != 1 || aps[0].Pane.ID != "a" {
		t.Errorf("agent panes %+v", aps)
	}
	if a := s.TabActivity("w"); a == nil || a.State != StateCompleted {
		t.Errorf("a working seat makes the tab %+v", a)
	}
	if got := s.WorkerLaneState(s.Workspaces[0]); got == LaneWorking {
		t.Errorf("lane %s", got)
	}
	if got := s.TabShared(s.Activities); len(got) != 1 || got[0].PaneID != "a" {
		t.Errorf("shared %+v", got)
	}
	s.Activities[1].State = StatePendingApproval
	if a := s.TabActivity("w"); a == nil || a.State != StatePendingApproval || a.PaneID != "s" {
		t.Errorf("a seat asking is the tab's: %+v", a)
	}
	if got := s.TabShared(s.Activities); len(got) != 2 {
		t.Errorf("an asking seat notifies: %+v", got)
	}
}
