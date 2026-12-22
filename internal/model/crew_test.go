package model

import (
	"testing"
	"time"
)

func TestWorkerLaneState(t *testing.T) {
	w := Workspace{ID: "w1", SessionID: "s1", Parent: "root"}
	for _, tc := range []struct {
		name string
		st   State
		want LaneState
	}{
		{
			name: "live pane without activity is idle",
			st:   State{Panes: []Pane{{ID: "p1", WorkspaceID: "w1"}}},
			want: LaneIdle,
		},
		{
			name: "watching agent",
			st:   State{Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateWatching}}},
			want: LaneWorking,
		},
		{
			name: "working agent",
			st:   State{Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateWorking}}},
			want: LaneWorking,
		},
		{
			name: "awaiting input overrides CI pending",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateAwaitingInput}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PROpen, Checks: []Check{{State: CheckPending}}}},
			},
			want: LaneNeedsYou,
		},
		{
			name: "waiting form needs you",
			st:   State{Forms: []Form{{ID: "f1", WorkspaceID: "w1", Waits: true}}},
			want: LaneNeedsYou,
		},
		{
			name: "pending approval needs you",
			st:   State{Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StatePendingApproval}}},
			want: LaneNeedsYou,
		},
		{
			name: "plan ready beats working in another pane",
			st: State{Activities: []Activity{
				{PaneID: "p1", WorkspaceID: "w1", State: StateWorking},
				{PaneID: "p2", WorkspaceID: "w1", State: StatePlanReady},
			}},
			want: LaneNeedsYou,
		},
		{
			name: "awaiting input beats error in another pane",
			st: State{Activities: []Activity{
				{PaneID: "p1", WorkspaceID: "w1", State: StateError},
				{PaneID: "p2", WorkspaceID: "w1", State: StateAwaitingInput},
			}},
			want: LaneNeedsYou,
		},
		{
			name: "error overrides PR open",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateError}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PROpen}},
			},
			want: LaneFailed,
		},
		{
			name: "CI pending while working",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateWorking}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PROpen, Checks: []Check{{State: CheckPending}}}},
			},
			want: LaneCI,
		},
		{
			name: "PR open and waiting after turn done",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateCompleted}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PROpen, Checks: []Check{{State: CheckPass}}}},
			},
			want: LanePROpen,
		},
		{
			name: "PR CI failed after turn done",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StatePROpen}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PROpen, Checks: []Check{{State: CheckFail}}}},
			},
			want: LaneFailed,
		},
		{
			name: "PR CI failed while worker actively fixing",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateWorking}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PROpen, Checks: []Check{{State: CheckFail}}}},
			},
			want: LaneWorking,
		},
		{
			name: "PR merged",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateCompleted}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PRMerged}},
			},
			want: LaneMerged,
		},
		{
			name: "completed without PR",
			st:   State{Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateCompleted}}},
			want: LaneDone,
		},
		{
			name: "turn ended without DONE is idle",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateCompleted, ReportStatus: ReportProgress}},
			},
			want: LaneIdle,
		},
		{
			name: "turn ended with DONE is done",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateCompleted, ReportStatus: ReportDone}},
			},
			want: LaneDone,
		},
		{
			name: "BLOCKED turn needs you",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateCompleted, ReportStatus: ReportBlocked}},
			},
			want: LaneNeedsYou,
		},
		{
			name: "BLOCKED turn with open PR still needs you",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StatePROpen, ReportStatus: ReportBlocked}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PROpen, Checks: []Check{{State: CheckPass}}}},
			},
			want: LaneNeedsYou,
		},
		{
			name: "merged PR beats stale BLOCKED status",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateCompleted, ReportStatus: ReportBlocked}},
				PRs:        map[string]PR{"w1": {Number: 12, State: PRMerged}},
			},
			want: LaneMerged,
		},
		{
			name: "background progress turn stays idle",
			st: State{
				Activities: []Activity{{PaneID: "p1", WorkspaceID: "w1", State: StateWorking, Background: true, ReportStatus: ReportProgress}},
			},
			want: LaneIdle,
		},
		{
			name: "exited non-zero without activity",
			st:   State{Panes: []Pane{{ID: "p1", WorkspaceID: "w1", Exited: true, ExitCode: 1}}},
			want: LaneFailed,
		},
		{
			name: "exited zero without activity",
			st:   State{Panes: []Pane{{ID: "p1", WorkspaceID: "w1", Exited: true, ExitCode: 0}}},
			want: LaneDone,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.st.WorkerLaneState(w); got != tc.want {
				t.Fatalf("WorkerLaneState = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestLocalWorkerLaneState: a local-only worker's commits stand in for a pull
// request, so its ended turn reads done without a DONE line, except where a
// later stage still waits for one.
func TestLocalWorkerLaneState(t *testing.T) {
	ended := Activity{PaneID: "p1", WorkspaceID: "w1", State: StateCompleted, ReportStatus: ReportProgress}
	blocked, shell := ended, ended
	blocked.ReportStatus = ReportBlocked
	shell.State, shell.Background = StateWorking, true
	chain := []StageStep{{Agent: "engineer"}, {Agent: "reviewer"}}
	for name, tc := range map[string]struct {
		lane  Lane
		ahead int
		act   Activity
		want  LaneState
	}{
		"local with commits":        {Lane{Local: true}, 2, ended, LaneDone},
		"local without commits":     {Lane{Local: true}, 0, ended, LaneIdle},
		"local, last stage":         {Lane{Local: true, Stages: chain, StageIndex: 1}, 2, ended, LaneDone},
		"local, stage before last":  {Lane{Local: true, Stages: chain}, 2, ended, LaneIdle},
		"local, blocked":            {Lane{Local: true}, 2, blocked, LaneNeedsYou},
		"local, a shell still runs": {Lane{Local: true}, 2, shell, LaneIdle},
		"not local":                 {Lane{}, 2, ended, LaneIdle},
	} {
		st := State{Activities: []Activity{tc.act}, Stats: map[string]BranchStats{"w1": {Ahead: tc.ahead}}}
		if got := st.WorkerLaneState(Workspace{ID: "w1", Lane: tc.lane}); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// TestHeldWorkerLaneState: a held stage needs you once its agent stops, also
// with no activity left after a restart, and works while a turn runs.
func TestHeldWorkerLaneState(t *testing.T) {
	w := Workspace{ID: "w1", Lane: Lane{StageIndex: 1, Stages: []StageStep{{Agent: "engineer"}, {Agent: "reviewer", Hold: HoldNoVerdict}}}}
	act := func(s AgentState, r ReportStatus) []Activity {
		return []Activity{{PaneID: "p1", WorkspaceID: "w1", State: s, ReportStatus: r}}
	}
	for name, tc := range map[string]struct {
		st   State
		want LaneState
	}{
		"no activity":     {State{Panes: []Pane{{ID: "p1", WorkspaceID: "w1"}}}, LaneNeedsYou},
		"in progress":     {State{Activities: act(StateCompleted, ReportProgress)}, LaneNeedsYou},
		"working":         {State{Activities: act(StateWorking, "")}, LaneWorking},
		"merged":          {State{Activities: act(StateCompleted, ReportDone), PRs: map[string]PR{"w1": {State: PRMerged}}}, LaneMerged},
		"open, CI passes": {State{Activities: act(StateCompleted, ReportDone), PRs: map[string]PR{"w1": {State: PROpen}}}, LaneNeedsYou},
	} {
		if got := tc.st.WorkerLaneState(w); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestViewWorkerHistory(t *testing.T) {
	now := time.Now()
	st := State{
		Sessions: []Session{{ID: "s1"}, {ID: "s2"}},
		Workspaces: []Workspace{
			{ID: "root", SessionID: "s1"},
			{ID: "w1", SessionID: "s1", Parent: "root"},
			{ID: "other", SessionID: "s2", Parent: "root2"},
		},
		WorkerHistory: map[string][]WorkerEvent{
			"w1":    {{State: LaneWorking, At: now}},
			"other": {{State: LaneWorking, At: now}},
		},
	}
	v := st.View("s1")
	if len(v.WorkerHistory) != 1 || len(v.WorkerHistory["w1"]) != 1 {
		t.Fatalf("View(s1).WorkerHistory = %+v, want only w1", v.WorkerHistory)
	}
}
