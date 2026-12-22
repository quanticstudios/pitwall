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
	// Fixes counts the review rounds pitwall fleet fix started, apart from
	// Respawns, and Rejected is what those rounds ruled out, a line each.
	Fixes    int      `json:",omitempty"`
	Rejected []string `json:",omitempty"`
	// Task is what the first agent was asked, kept once another replaces it.
	Task string `json:",omitempty"`
}
