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

// Finished reports whether a worker that closed in e was done with its work.
func (e WorkerEvent) Finished() bool { return e.State == LaneDone || e.State == LaneMerged }

// WorkerLaneState derives w's current Crew lane phase from st: questions and
// approvals first, then errors, blocked turns, pending CI on an open PR,
// active work, merged or failing or open PRs, non-zero pane exits, and
// completed turns. A turn that ended without DONE and with no question
// (ReportProgress) is idle; a BLOCKED turn (ReportBlocked) needs you, and so
// does a held stage (Lane.StageHold) unless its agent works. Anything
// else (an idle agent, or a tab with no activity yet) is idle, as the sidebar
// shows it.
func (s *State) WorkerLaneState(w Workspace) LaneState {
	for _, f := range s.Forms {
		if f.Waits && f.WorkspaceID == w.ID {
			return LaneNeedsYou
		}
	}
	var acts []Activity
	for _, a := range s.TabShared(s.Activities) {
		if a.WorkspaceID == w.ID {
			switch a.State {
			case StateAwaitingInput, StatePendingApproval, StatePlanReady:
				return LaneNeedsYou
			}
			acts = append(acts, a)
		}
	}
	act := Aggregate(acts)
	if act != nil && act.State == StateError {
		return LaneFailed
	}
	pr, hasPR := s.PRs[w.ID]
	blocked := isEndedTurn(act) && act.ReportStatus == ReportBlocked || (act == nil || isEndedTurn(act)) && w.Lane.StageHold() != ""
	if blocked && (!hasPR || pr.State != PRMerged) {
		return LaneNeedsYou
	}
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
	if isEndedTurn(act) {
		if act.ReportStatus == ReportProgress && !s.LocalDone(w, *act) {
			return LaneIdle
		}
		return LaneDone
	}
	if hasPanes && allExited {
		return LaneDone
	}
	return LaneIdle
}

// LocalDone reports whether w is a local-only worker whose ended turn act
// finished its work: it said DONE, or it left commits, which stand in for the
// pull request it must not open. A stage with another after it needs DONE.
func (s *State) LocalDone(w Workspace, act Activity) bool {
	if !w.Lane.Local || act.State == StateWorking || act.ReportStatus == ReportBlocked {
		return false
	}
	return act.ReportStatus == ReportDone || w.Lane.StageIndex >= len(w.Lane.Stages)-1 && s.Stats[w.ID].Ahead > 0
}

func isEndedTurn(a *Activity) bool {
	if a == nil {
		return false
	}
	return a.State == StateCompleted || a.State == StatePROpen || a.State == StateParked || (a.State == StateWorking && a.Background)
}
