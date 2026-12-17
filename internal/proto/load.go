package proto

import (
	"encoding/gob"

	"github.com/quanticstudios/pitwall/internal/model"
)

// LoadLevel added LoadMsg.
const LoadLevel = 148

// LoadMsg is the daemon's new State.Load when nothing else in its state
// changed, as a machine load sample every few seconds. A GUI at LoadLevel
// gets it in place of a whole StateMsg and sets it as the Load of the last
// StateMsg it holds; nil is unknown load. A GUI below LoadLevel gets the
// StateMsg.
type LoadMsg struct {
	Load *model.MachineLoad
}

func init() {
	Messages = append(Messages, LoadMsg{})
	gob.Register(LoadMsg{})
}
