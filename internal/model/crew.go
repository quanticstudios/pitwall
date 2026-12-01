package model

import "time"

// LaneState is one phase of a worker tab's run, drawn as a segment on its
// Crew lane.
type LaneState string

const (
	LaneIdle     LaneState = "idle"
	LaneWorking  LaneState = "working"
	LaneCI       LaneState = "ci"
	LanePROpen   LaneState = "pr-open"
	LaneNeedsYou LaneState = "needs-you"
	LaneFailed   LaneState = "failed"
	LaneDone     LaneState = "done"
	LaneMerged   LaneState = "merged"
)

// WorkerEvent is one state transition in a worker tab's history.
type WorkerEvent struct {
	State LaneState
	At    time.Time
}

// WorkerLaneState derives w's current Crew lane phase from st: questions and
// approvals first, then errors, pending CI on an open PR, active work, merged
// or failing or open PRs, non-zero pane exits, and completed turns. Anything
// else (an idle agent, or a tab with no activity yet) is idle, as the sidebar
// shows it.
func (s *State) WorkerLaneState(w Workspace) LaneState {
	for _, f := range s.Forms {
		if f.Waits && f.WorkspaceID == w.ID {
			return LaneNeedsYou
		}
	}
	var acts []Activity
	for _, a := range s.Activities {
		if a.WorkspaceID == w.ID {
			acts = append(acts, a)
		}
	}
	act := Aggregate(acts)
	if act != nil {
		switch act.State {
		case StateAwaitingInput, StatePendingApproval, StatePlanReady:
			return LaneNeedsYou
		case StateError:
			return LaneFailed
		}
	}
	pr, hasPR := s.PRs[w.ID]
	if hasPR && pr.State == PROpen && pr.CI() == CheckPending {
		return LaneCI
	}
	if act != nil {
		switch act.State {
		case StateWorking:
			if !act.Background {
				return LaneWorking
			}
		case StateConnecting, StateTerminalRunning, StateWatching:
			return LaneWorking
		}
	}
	if hasPR {
		switch pr.State {
		case PRMerged:
			return LaneMerged
		case PROpen:
			if pr.CI() == CheckFail {
				return LaneFailed
			}
			return LanePROpen
		}
	}
	hasPanes, allExited, anyFailed := false, true, false
	for _, p := range s.Panes {
		if p.WorkspaceID != w.ID {
			continue
		}
		hasPanes = true
		if !p.Exited {
			allExited = false
		} else if p.ExitCode != 0 {
			anyFailed = true
		}
	}
	if hasPanes && allExited && anyFailed {
		return LaneFailed
	}
	if act != nil {
		switch act.State {
		case StateCompleted, StatePROpen, StateParked:
			return LaneDone
		case StateWorking:
			if act.Background {
				return LaneDone
			}
		}
	}
	if hasPanes && allExited {
		return LaneDone
	}
	return LaneIdle
}
