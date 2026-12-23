package model

import (
	"sort"
	"time"
)

// AgentState values match aide's WorkspaceActivityState strings.
type AgentState string

const (
	StatePendingApproval AgentState = "pending-approval"
	StateAwaitingInput   AgentState = "awaiting-input"
	StateWorking         AgentState = "working"
	StateConnecting      AgentState = "connecting"
	StatePlanReady       AgentState = "plan-ready"
	StateCompleted       AgentState = "completed"
	StateError           AgentState = "error"
	StateTerminalRunning AgentState = "terminal-running"
	// StateWatching is the sidebar's, never an agent's: an orchestrator
	// whose own turn ended while a worker of its works.
	StateWatching AgentState = "watching"
	// StatePROpen is never an agent's either: the daemon shows a finished
	// turn as it while the tab's branch has an open pull request, which
	// has not merged or closed yet (State.AwaitPR).
	StatePROpen AgentState = "pr-open"
	// StateParked is never an agent's either: the daemon ended an idle
	// agent's process to free its memory, and resumes it on the next key or
	// message ([agents] park_idle_after). Detail is the pane's notice.
	StateParked AgentState = "parked"
)

type Activity struct {
	PaneID      string
	WorkspaceID string
	Provider    Provider
	SessionID   string
	State       AgentState
	Detail      string // question text, approval detail, or error message
	// Command is the shell command a pending approval asks to run, as its
	// hook reported it; "" when the hook named none. The daemon fills it
	// in; it is not saved.
	Command   string `json:"-"`
	UpdatedAt time.Time
	// Notice marks a terminal notification that the user can view without answering.
	Notice bool `json:"-"`
	// Unseen is set while a needs-you activity (NeedsYou) has not been in
	// the focused pane of a focused window since UpdatedAt.
	Unseen bool
	// Resumes is when the daemon types continue into an agent its plan's
	// usage limit stopped; zero for no resume set.
	Resumes time.Time
	// AutoContinues means pitwall defers this usage-limit resume to
	// Claude Code's own setting. Set by the daemon for clients.
	AutoContinues bool
	// QuietSince is when a working agent's screen last changed, once it
	// has been still for [agents] quiet_after; zero otherwise.
	QuietSince time.Time
	// Repeats is how many failed calls in a row a working agent made with
	// one error signature (errlog.Signature), once that reaches 5; 0
	// otherwise. Repeating is that signature. Set by the daemon for
	// clients.
	Repeats   int
	Repeating string
	// Options are the labels a hook named for a question with one
	// single-choice answer.
	Options []string
	// OptionNotes are those options' descriptions, in the same order.
	OptionNotes []string
	// Buttons are the answers beyond Allow and Deny that the form on the
	// pane's screen takes now, which the row draws; the daemon reads them
	// off the screen each second and again before pressing one.
	Buttons []string
	// Menu marks a question with a menu of options, from the screen or just
	// after the hook that announces one: Enter picks the highlighted option,
	// so a typed reply cannot go in.
	Menu bool
	// Background marks a working activity whose agent ended its turn with a
	// background shell or subagent still running: the agent is idle until
	// that work ends and wakes it, which a long-lived shell never does.
	Background bool
	// ReportStatus records how a completed or background-held turn ended
	// when its reply was parsed (done, blocked or progress), or "" when no
	// reply was parsed or a new turn is running.
	ReportStatus ReportStatus `json:",omitempty"`
}

// ResumedDetail is the Detail of a working activity whose agent the
// daemon resumed after its usage limit reset, until the agent reports.
const ResumedDetail = "Resumed after the usage limit"

// NeedsYou reports a state that waits on the user: a question, an
// approval, a plan, an error, or a finished turn, its pull request open
// or not.
func NeedsYou(s AgentState) bool {
	switch s {
	case StateAwaitingInput, StatePendingApproval, StatePlanReady, StateError, StateCompleted, StatePROpen:
		return true
	}
	return false
}

// Ported from aide src/shared/workspace-activity.ts.
// StatePROpen, pitwall's own, sits between a plan and a finished turn.
var statePriority = map[AgentState]int{
	StateError:           8,
	StatePendingApproval: 7,
	StateAwaitingInput:   6,
	StateWorking:         5,
	StateConnecting:      5,
	StateWatching:        5,
	StatePlanReady:       4,
	StatePROpen:          3,
	StateCompleted:       2,
	StateTerminalRunning: 1,
	StateParked:          1,
}

var shortLabels = map[AgentState]string{
	StateAwaitingInput:   "Input",
	StateCompleted:       "Done",
	StateConnecting:      "Connecting",
	StateError:           "Error",
	StatePendingApproval: "Approval",
	StatePlanReady:       "Plan Ready",
	StateTerminalRunning: "Running",
	StateWorking:         "Working",
	StateWatching:        "Watching",
	StatePROpen:          "PR open",
	StateParked:          "Parked",
}

// SortActivities orders by state priority, repeated failures before other
// work, then most recent first.
func SortActivities(a []Activity) {
	sort.SliceStable(a, func(i, j int) bool {
		pi, pj := statePriority[a[i].State], statePriority[a[j].State]
		if pi != pj {
			return pi > pj
		}
		ri, rj := a[i].State == StateWorking && a[i].Repeats > 0, a[j].State == StateWorking && a[j].Repeats > 0
		if ri != rj {
			return ri
		}
		return a[i].UpdatedAt.After(a[j].UpdatedAt)
	})
}

// StateRank is state's rank in Aggregate's order, higher first: an error
// above an approval above work above a finished turn.
func StateRank(s AgentState) int { return statePriority[s] }

// Aggregate returns the activity a workspace row shows, or nil.
func Aggregate(a []Activity) *Activity {
	if len(a) == 0 {
		return nil
	}
	s := append([]Activity(nil), a...)
	SortActivities(s)
	return &s[0]
}

type AttentionTier int

const (
	TierAttention AttentionTier = iota
	TierActive
	TierIdle
)

func Tier(a *Activity) AttentionTier {
	if a == nil {
		return TierIdle
	}
	switch a.State {
	case StateError, StatePendingApproval, StateAwaitingInput:
		return TierAttention
	case StateWorking, StateConnecting, StateTerminalRunning, StateWatching, StatePROpen:
		return TierActive
	}
	return TierIdle
}

func Pulses(a *Activity) bool {
	return a != nil && (a.State == StateWorking && !a.Background || a.State == StateConnecting)
}

// tabActivities computes each tab's effective activity keyed by workspace ID
// and which finished root tabs are watching live workers.
func (s *State) tabActivities() (map[string]*Activity, map[string]bool) {
	exited := map[string]bool{}
	for _, p := range s.Panes {
		if p.Exited {
			exited[p.ID] = true
		}
	}
	acts := map[string][]Activity{}
	for _, a := range s.TabShared(s.Activities) {
		if a.PaneID != "" && exited[a.PaneID] && a.State != StateError {
			continue
		}
		acts[a.WorkspaceID] = append(acts[a.WorkspaceID], s.AwaitPR(a))
	}
	out := make(map[string]*Activity, len(acts))
	for id, list := range acts {
		out[id] = Aggregate(list)
	}
	live := make(map[string]bool, len(s.Workspaces))
	for _, ws := range s.Workspaces {
		live[ws.ID] = !ws.Detached
	}
	watching := map[string]bool{}
	for _, ws := range s.Workspaces {
		r := s.Root(ws)
		worker := out[ws.ID]
		if a := out[r]; live[ws.ID] && live[r] && a != nil && a.State == StateCompleted && worker != nil && (worker.State == StateWorking || worker.State == StateConnecting) {
			watching[r] = true
			w := *a
			w.State, w.Unseen = StateWatching, false
			out[r] = &w
		}
	}
	return out, watching
}

// TabActivities returns each tab's effective activity keyed by workspace ID:
// its live panes' activities (plus exited panes' errors) with AwaitPR applied,
// aggregated by state priority, and promoted to StateWatching when a finished
// root tab has live workers still working.
func (s *State) TabActivities() map[string]*Activity {
	acts, _ := s.tabActivities()
	return acts
}

// TabActivity returns tab wsID's effective activity, or nil when it has none.
func (s *State) TabActivity(wsID string) *Activity {
	return s.TabActivities()[wsID]
}

// Watching identifies finished root tabs whose live workers still work.
func (s *State) Watching() map[string]bool {
	_, watching := s.tabActivities()
	return watching
}

// PillLabel is a state's short label, "Working" or "Approval". It names
// no agent: every place that shows it also shows the agent's mark or name.
func PillLabel(a Activity) string {
	if a.State == StateWorking && a.Background {
		return "Background"
	}
	return shortLabels[a.State]
}

// SeenDone reports whether a is a finished turn the user has looked at. Done
// and PR open are news, and that is over: a tab's row shows neither. A turn
// that resumes by itself still says when.
func (a Activity) SeenDone() bool {
	return (a.State == StateCompleted || a.State == StatePROpen) && !a.Unseen && a.Resumes.IsZero()
}

// AwaitPR is a as clients see it: a finished turn reads StatePROpen while
// its tab's branch has an open pull request.
func (s State) AwaitPR(a Activity) Activity {
	if pr, ok := s.PRs[a.WorkspaceID]; ok && a.State == StateCompleted && pr.State == PROpen {
		a.State = StatePROpen
	}
	return a
}
