package model

import (
	"strings"
	"time"
)

// StageStep is one agent stage in a lane's hand-off chain.
type StageStep struct {
	Agent      string     `json:",omitempty"`
	Face       *AgentFace `json:"-"`          // visual identity filled by the daemon
	Pane       string     `json:",omitempty"` // pane id that ran this stage; "" also in a state an older pitwall saved
	Model      string     `json:",omitempty"` // roster model id or raw model that ran this stage
	Driver     string     `json:",omitempty"` // preset name that ran this stage
	StartedAt  time.Time  `json:",omitzero"`
	FinishedAt time.Time  `json:",omitzero"`
	SignedOff  time.Time  `json:",omitzero"`
	Spec       string     `json:",omitempty"` // design spec path handed off by this stage
	Hold       string     `json:",omitempty"` // why this stage's DONE did not hand off, such as HoldNoVerdict
}

// Holds of a stage that ended with DONE: a reviewer, or any for HoldNoPane.
const (
	HoldNoVerdict = "no verdict"           // its report has no readable SHIP or FIX
	HoldNoAuthor  = "FIX, no stage to fix" // no stage before it wrote the code
	HoldBlocked   = "BLOCKED: "            // and then why, once a held reviewer says that it is blocked
	HoldNoPane    = "pane unknown"         // the pane pitwall started for it is gone, or an older pitwall saved the state without its id
)

// StageHold is why the active stage's DONE did not hand off, or "".
func (l Lane) StageHold() string {
	if l.StageIndex < 0 || l.StageIndex >= len(l.Stages) {
		return ""
	}
	return l.Stages[l.StageIndex].Hold
}

// HoldReason is StageHold for a line about the tab: the reviewer's own reason,
// or the stage and its hold, as "reviewer (no verdict)". "" for no hold.
func (l Lane) HoldReason() string {
	hold := l.StageHold()
	if why, ok := strings.CutPrefix(hold, HoldBlocked); ok || hold == "" {
		return why
	}
	return l.CurrentStage() + " (" + hold + ")"
}

// StageSignOff holds the pending user sign-off for the active stage until a
// hand-off succeeds or the designer is sent back, so Cancel, failed builds,
// and daemon restarts never lose it.
type StageSignOff struct {
	NextAgent string   `json:",omitempty"`
	Spec      string   `json:",omitempty"`
	Summary   string   `json:",omitempty"`
	Report    string   `json:",omitempty"`
	Images    []string `json:",omitempty"`
	// MoreImages is set when the design has more images than Images lists.
	MoreImages bool      `json:",omitempty"`
	Error      string    `json:",omitempty"`
	Dismissed  bool      `json:",omitempty"`
	OpenedAt   time.Time `json:",omitzero"`
}

// StageAdvance records an in-flight stage hand-off on the lane so a daemon
// restart can resume it instead of leaving the previous stage idle.
type StageAdvance struct {
	FromIndex   int    `json:",omitempty"`
	TargetIndex int    `json:",omitempty"`
	Spec        string `json:",omitempty"`
	Report      string `json:",omitempty"`
	SignedOff   bool   `json:",omitempty"`
	Fix         bool   `json:",omitempty"`
	Note        string `json:",omitempty"` // the user's comment with the sign-off
}

// CurrentStage returns the active stage's agent name, "done" once all stages
// have finished, or "" when the lane has no stage chain.
func (l Lane) CurrentStage() string {
	if len(l.Stages) == 0 {
		return ""
	}
	if l.StageIndex >= len(l.Stages) {
		return "done"
	}
	if l.StageIndex < 0 {
		return l.Stages[0].Agent
	}
	return l.Stages[l.StageIndex].Agent
}

// StageNames returns the ordered stage agent names, or nil when unstaged.
func (l Lane) StageNames() []string {
	if len(l.Stages) == 0 {
		return nil
	}
	out := make([]string, len(l.Stages))
	for i, s := range l.Stages {
		out[i] = s.Agent
	}
	return out
}

// StageChain renders the lane's stage chain and progress, such as
// "designer ✓ → frontend ● → reviewer → qa", with the active stage's hold
// after it, as "reviewer ● (no verdict)".
func (l Lane) StageChain() string {
	if len(l.Stages) == 0 {
		return ""
	}
	parts := make([]string, len(l.Stages))
	for i, s := range l.Stages {
		switch {
		case i < l.StageIndex:
			parts[i] = s.Agent + " ✓"
		case i == l.StageIndex:
			parts[i] = s.Agent + " ●"
			if s.Hold != "" {
				parts[i] += " (" + s.Hold + ")"
			}
		default:
			parts[i] = s.Agent
		}
	}
	return strings.Join(parts, " → ")
}

// SpecPath returns the latest design spec path recorded on the lane's stages
// or pending sign-off, or "" for none.
func (l Lane) SpecPath() string {
	if l.SignOff != nil && l.SignOff.Spec != "" {
		return l.SignOff.Spec
	}
	for i := len(l.Stages) - 1; i >= 0; i-- {
		if l.Stages[i].Spec != "" {
			return l.Stages[i].Spec
		}
	}
	return ""
}
