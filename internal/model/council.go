package model

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Council is a tab's council: the seats from [council] answer Question
// read only, each in a pane of the tab that no layout shows, then read
// each other's answers and rebut once, and the chair writes one Verdict
// for the tab's agent. The daemon keeps it on Workspace.Council until
// the next council on that tab replaces it; a restart drops it.
type Council struct {
	Pane     string // the tab's agent pane: the one that asked, and that the verdict goes to
	Question string
	Context  CouncilContext
	Seats    []CouncilSeat // in [council] seats order, sat-out seats included
	Chair    string        // the chairing seat's Name
	Rounds   int           // 1: answers only; 2: answers, then rebuttals
	Phase    CouncilPhase
	Started  time.Time
	Ended    time.Time       // when the verdict came, or the council stopped or failed; zero while it sits
	Verdict  *CouncilVerdict // nil until the chair's turn ends
	// Hold keeps the verdict until a CouncilSend: [council] send_verdict
	// off when the council started.
	Hold   bool
	SentAt time.Time // when the verdict was queued for Pane; zero until then
	Errors []string  // what went wrong, oldest first: a seat's pane exiting, a brief that could not be written
	// Mode is ModeParliament for a parliament, "" for a council. A
	// parliament's Seats are its jobs' sessions and Run is the rest of it,
	// which is replaced at each step and never edited in place.
	Mode string
	Run  *Parliament
}

// CouncilContext is what the seats get besides the question.
type CouncilContext struct {
	ChatSince time.Time // the tab agent's chat from this time on; zero for none
	Diff      bool      // the branch's diff against its base, with uncommitted changes
	Files     []string  // paths the seats read, relative to the tab's folder or absolute
}

// CouncilPhase is where a council is.
type CouncilPhase string

const (
	CouncilAnswers   CouncilPhase = "answers"   // round 1: each seat answers alone
	CouncilRebuttals CouncilPhase = "rebuttals" // round 2: each seat reads the others and rebuts once
	CouncilChairing  CouncilPhase = "chairing"  // the chair writes the verdict
	CouncilDone      CouncilPhase = "done"      // the verdict is in
	CouncilStopped   CouncilPhase = "stopped"   // stopped before its verdict
	CouncilFailed    CouncilPhase = "failed"    // too few seats left to go on; see Errors
)

// Sitting reports whether the council still runs.
func (c *Council) Sitting() bool {
	return c != nil && (c.Phase == CouncilAnswers || c.Phase == CouncilRebuttals || c.Phase == CouncilChairing)
}

// Round is the round the council is in or last finished: 1 or 2, and
// Rounds from the chair's turn on.
func (c Council) Round() int {
	if c.Phase == CouncilAnswers {
		return 1
	}
	if c.Phase == CouncilRebuttals {
		return 2
	}
	return c.Rounds
}

// Elapsed is how long the council has sat, until Ended once it has.
func (c Council) Elapsed(now time.Time) time.Duration {
	if !c.Ended.IsZero() {
		now = c.Ended
	}
	return now.Sub(c.Started)
}

// Seat is the seat whose pane is pane, nil for none.
func (c *Council) Seat(pane string) *CouncilSeat {
	if c == nil || pane == "" {
		return nil
	}
	i := slices.IndexFunc(c.Seats, func(s CouncilSeat) bool { return s.Pane == pane })
	if i < 0 {
		return nil
	}
	return &c.Seats[i]
}

// CouncilSeat is one seat: a preset, its pane and its turns.
type CouncilSeat struct {
	Name      string   // the [[agents.preset]] name
	Model     string   // the preset's model, "" for the agent's default
	Effort    string   // the preset's effort, "" for the agent's default
	Provider  Provider // the preset's agent
	Pane      string   // its pane, in the tab's State.Panes but in no layout; "" when it sat out
	State     CouncilSeatState
	FailCause CouncilFailCause // typed cause when State == SeatFailed
	Reason    string           // why it sat out or failed, "" otherwise
	Turns     []CouncilTurn    // one per round it took part in, then the chair's turn last
}

// CouncilFailCause is why a seat failed, separate from its display Reason.
type CouncilFailCause string

const (
	FailUnknown    CouncilFailCause = ""
	FailPaneExited CouncilFailCause = "pane-exited"
	FailPaneClosed CouncilFailCause = "pane-closed"
	FailTurnError  CouncilFailCause = "turn-error"
	FailStart      CouncilFailCause = "start"
)

// CouncilSeatState is a seat's state.
type CouncilSeatState string

const (
	SeatWriting CouncilSeatState = "writing" // its turn runs
	SeatDone    CouncilSeatState = "done"    // its turn of this round ended
	SeatSatOut  CouncilSeatState = "sat-out" // never started: over [council] sit_out_at, or its CLI missing
	SeatFailed  CouncilSeatState = "failed"  // its pane exited or closed before the council ended
)

// Active reports whether s still takes turns.
func (s CouncilSeat) Active() bool { return s.State == SeatWriting || s.State == SeatDone }

// CouncilTurn is one turn of a seat.
type CouncilTurn struct {
	Round     int      // 1 or 2; Rounds+1 for the chair's verdict turn
	Text      string   // the seat's final reply, "" while it writes
	Position  string   // its "Position:" line, without the label; "" when it wrote none
	RepliesTo []string // round 2: the seats its rebuttal answers, from its "Replying to:" line
	Started   time.Time
	Ended     time.Time // zero while it writes
	Tokens    int64     // tokens the turn used, 0 when unknown
}

// Duration is how long the turn took, 0 while it runs.
func (t CouncilTurn) Duration() time.Duration {
	if t.Ended.IsZero() {
		return 0
	}
	return t.Ended.Sub(t.Started)
}

// CouncilVerdict is the chair's verdict.
type CouncilVerdict struct {
	Chair  string // the chair's seat Name
	Agreed []string
	Splits []CouncilSplit
	Next   string // the next step, one line
	// Raw is the chair's whole reply, kept whether or not it parsed;
	// Parsed is false when it had neither agreed points nor a next step.
	Raw    string
	Parsed bool
}

// CouncilSplit is a point the seats split on.
type CouncilSplit struct {
	Point string
	Votes []CouncilVote
}

// CouncilVote is one seat's stand on a split.
type CouncilVote struct {
	Seat   string
	For    bool
	Reason string
}

// Clone is a deep copy of c, nil for nil.
func (c *Council) Clone() *Council {
	if c == nil {
		return nil
	}
	out := *c
	out.Context.Files = slices.Clone(c.Context.Files)
	out.Errors = slices.Clone(c.Errors)
	out.Seats = slices.Clone(c.Seats)
	for i := range out.Seats {
		out.Seats[i].Turns = slices.Clone(out.Seats[i].Turns)
		for j := range out.Seats[i].Turns {
			out.Seats[i].Turns[j].RepliesTo = slices.Clone(out.Seats[i].Turns[j].RepliesTo)
		}
	}
	if c.Verdict != nil {
		v := *c.Verdict
		v.Agreed = slices.Clone(v.Agreed)
		v.Splits = slices.Clone(v.Splits)
		for i := range v.Splits {
			v.Splits[i].Votes = slices.Clone(v.Splits[i].Votes)
		}
		out.Verdict = &v
	}
	return &out
}

// IsCouncilSeat reports whether pane is a seat of a tab's council: in
// State.Panes, but in no layout.
func (s *State) IsCouncilSeat(pane string) bool {
	return slices.ContainsFunc(s.Workspaces, func(w Workspace) bool { return w.Council.Seat(pane) != nil })
}

// Handoff is the message the daemon queues for the tab's agent with the
// verdict: one line naming the seats and the agreed and split counts and
// asking the agent to check each point first, then the chair's reply. ""
// without a verdict.
func (c Council) Handoff() string {
	if c.Verdict == nil {
		return ""
	}
	var seats []string
	for _, s := range c.Seats {
		if s.State != SeatSatOut {
			seats = append(seats, s.Name)
		}
	}
	who := strings.Join(seats, "")
	if n := len(seats); n > 1 {
		who = strings.Join(seats[:n-1], ", ") + " and " + seats[n-1]
	}
	head := fmt.Sprintf("The council (%s) gave this verdict.", who)
	if v := c.Verdict; v.Parsed {
		points := fmt.Sprintf("%d points", len(v.Agreed))
		if len(v.Agreed) == 1 {
			points = "1 point"
		}
		head = fmt.Sprintf("The council (%s) agreed on %s and split on %d.", who, points, len(v.Splits))
	}
	return head + " Check each point against the code before you change anything, and say which you drop and why.\n\n" + c.Verdict.Raw
}

// councilSeats are the panes of every tab's council seats, nil for none.
func (s *State) councilSeats() map[string]bool {
	var out map[string]bool
	for _, w := range s.Workspaces {
		if w.Council == nil {
			continue
		}
		for _, seat := range w.Council.Seats {
			if seat.Pane != "" {
				if out == nil {
					out = map[string]bool{}
				}
				out[seat.Pane] = true
			}
		}
	}
	return out
}

// TabShared is acts without the council seats' activities that are no
// business of their tab: a seat's activity counts for its tab, its row,
// lane and notifications, only while it waits on the user, since no
// layout shows the seat's pane.
func (s *State) TabShared(acts []Activity) []Activity {
	seats := s.councilSeats()
	if seats == nil {
		return acts
	}
	return slices.DeleteFunc(slices.Clone(acts), func(a Activity) bool { return seats[a.PaneID] && !AwaitingAnswer(a.State) })
}
