package model

import (
	"testing"
	"time"
)

func TestAggregateRepeatingPane(t *testing.T) {
	old := time.Unix(1, 0)
	a := []Activity{
		{PaneID: "healthy", State: StateWorking, UpdatedAt: old.Add(time.Minute)},
		{PaneID: "repeating", State: StateWorking, UpdatedAt: old, Repeats: 5},
	}
	if got := Aggregate(a); got.PaneID != "repeating" {
		t.Errorf("healthy work hides repeated failures: %+v", got)
	}
	a = append(a, Activity{PaneID: "approval", State: StatePendingApproval})
	if got := Aggregate(a); got.PaneID != "approval" {
		t.Errorf("approval must still take priority: %+v", got)
	}
}

// A finished turn reads PR open only while its tab's pull request is
// open, and sorts above a plain finished turn.
func TestAwaitPR(t *testing.T) {
	s := State{PRs: map[string]PR{"open": {State: PROpen}, "merged": {State: PRMerged}}}
	for _, tc := range []struct {
		ws         string
		state, out AgentState
	}{
		{"open", StateCompleted, StatePROpen},
		{"open", StateWorking, StateWorking},
		{"open", StateError, StateError},
		{"merged", StateCompleted, StateCompleted},
		{"none", StateCompleted, StateCompleted},
	} {
		if got := s.AwaitPR(Activity{WorkspaceID: tc.ws, State: tc.state}).State; got != tc.out {
			t.Errorf("%s %s: %s, want %s", tc.ws, tc.state, got, tc.out)
		}
	}
	a := []Activity{{State: StateCompleted}, {State: StatePROpen}}
	if Aggregate(a).State != StatePROpen || !NeedsYou(StatePROpen) || Tier(&a[1]) != TierActive || PillLabel(a[1]) != "PR open" {
		t.Error("PR open: want above Done, needs you, active, labeled PR open")
	}
}

func TestTabActivity(t *testing.T) {
	st := State{
		Workspaces: []Workspace{
			{ID: "orch", SessionID: "s"},
			{ID: "w1", SessionID: "s", Parent: "orch"},
			{ID: "pr", SessionID: "s"},
			{ID: "split", SessionID: "s"},
			{ID: "dead", SessionID: "s"},
		},
		Panes: []Pane{
			{ID: "po", WorkspaceID: "orch"},
			{ID: "pw", WorkspaceID: "w1"},
			{ID: "ppr", WorkspaceID: "pr"},
			{ID: "ps1", WorkspaceID: "split"},
			{ID: "ps2", WorkspaceID: "split"},
			{ID: "pd", WorkspaceID: "dead", Exited: true},
		},
		Activities: []Activity{
			{PaneID: "po", WorkspaceID: "orch", State: StateCompleted, Unseen: true},
			{PaneID: "pw", WorkspaceID: "w1", State: StateWorking, Background: true},
			{PaneID: "ppr", WorkspaceID: "pr", State: StateCompleted},
			{PaneID: "ps1", WorkspaceID: "split", State: StateCompleted},
			{PaneID: "ps2", WorkspaceID: "split", State: StatePendingApproval, Detail: "Run?"},
			{PaneID: "pd", WorkspaceID: "dead", State: StateWorking},
		},
		PRs: map[string]PR{"pr": {State: PROpen}},
	}
	if a := st.TabActivity("orch"); a == nil || a.State != StateWatching || a.Unseen {
		t.Errorf("orch = %+v, want StateWatching with Unseen=false", a)
	}
	if a := st.TabActivity("w1"); a == nil || a.State != StateWorking || !a.Background {
		t.Errorf("w1 = %+v, want StateWorking Background=true", a)
	}
	if a := st.TabActivity("pr"); a == nil || a.State != StatePROpen {
		t.Errorf("pr = %+v, want StatePROpen", a)
	}
	if a := st.TabActivity("split"); a == nil || a.State != StatePendingApproval || a.PaneID != "ps2" {
		t.Errorf("split = %+v, want StatePendingApproval from ps2", a)
	}
	if a := st.TabActivity("dead"); a != nil {
		t.Errorf("dead = %+v, want nil for exited pane", a)
	}
}

func TestTabActivityExitedError(t *testing.T) {
	st := State{
		Workspaces: []Workspace{{ID: "failed", SessionID: "s"}},
		Panes:      []Pane{{ID: "p1", WorkspaceID: "failed", Provider: ProviderClaude, Exited: true, ExitCode: 1}},
		Activities: []Activity{{PaneID: "p1", WorkspaceID: "failed", Provider: ProviderClaude, State: StateError, Detail: "crashed"}},
	}
	a := st.TabActivity("failed")
	if a == nil || a.State != StateError || a.Detail != "crashed" {
		t.Fatalf("TabActivity(failed) = %+v, want StateError", a)
	}
}
