package proto

import (
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// FleetViewLevel is the level that added RespawnAs and FleetMessages for
// the fleet view.
const FleetViewLevel = 122

// RespawnAs starts Preset in place of the agent of worker tab Workspace,
// as the fleet view's Respawn as asks: the new agent starts before the old
// one closes, and a failure leaves the old one running and says why in
// State.Notice.
type RespawnAs struct {
	Workspace string
	Preset    string
}

// FleetMessages asks for the newest fleet messages at or after Since,
// newest first, up to Limit (0 for all), to or from Workspace ("" for
// every tab). The answer is a FleetMessagesResult with the same ID, to
// this client alone.
type FleetMessages struct {
	ID        uint64
	Since     time.Time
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
