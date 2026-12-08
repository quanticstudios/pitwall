package proto

import (
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// FleetViewLevel is the level that added RespawnAs and FleetMessages for
// the fleet view.
const FleetViewLevel = 122
const FleetViewActionsLevel = 123

// AskStatusLevel is the level that added AskStatus.
const AskStatusLevel = 130

// AskStatusPrompt is the exact message AskStatus queues for a worker's agent.
const AskStatusPrompt = "Where are you? End with DONE, BLOCKED or what is next."

// AskStatus sends AskStatusPrompt to a worker's agent pane through the normal
// delivery queue. Workspace names the worker's tab; Pane may also name a
// specific agent pane inside Workspace.
type AskStatus struct {
	Workspace string
	Pane      string
}

// RespawnAs starts Preset in place of the agent of worker tab Workspace,
// as the fleet view's Respawn as asks: the new agent starts before the old
// one closes, and a failure leaves the old one running and says why in
// State.Notice.
type RespawnAs struct {
	Workspace string
	Pane      string
	Preset    string
}

// RespawnRefusedPrefix starts the State.Notice for a refused RespawnAs.
const RespawnRefusedPrefix = "Not respawned: "

// FleetMessages reads the journal oldest first at or after Since, or
// strictly after (Since, AfterSeq, AfterID) when AfterID is set. Session
// and Workspace filter by either message endpoint before applying Limit
// (0 for all). Level 122 clients get newest first without pagination.
type FleetMessages struct {
	ID        uint64
	Since     time.Time
	AfterSeq  uint64
	AfterID   string
	Session   string
	Workspace string
	Limit     int
}

// FleetMessagesResult answers FleetMessages. Err is set when the journal
// on disk could not be read; Messages then holds what memory had.
type FleetMessagesResult struct {
	ID       uint64
	Messages []model.FleetMessage
	Err      string
}
