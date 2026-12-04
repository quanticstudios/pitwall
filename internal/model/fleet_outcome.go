package model

import "time"

// FleetOutcome records the observations for one task across its attempts.
// The daemon replaces the whole outcome when an observation changes.
type FleetOutcome struct {
	Started      time.Time `json:",omitzero"`
	FirstPR      time.Time `json:",omitzero"`
	FailingHeads []string  `json:",omitempty"`
	Drivers      []string  `json:",omitempty"` // one preset name per attempt
	Agent        string    `json:",omitempty"` // named agent role, such as "designer"
	Respawns     int       `json:",omitempty"`
	Result       PRState   `json:",omitempty"`
	Escalated    bool      `json:",omitempty"`
	UnknownCI    bool      `json:",omitempty"`
}
