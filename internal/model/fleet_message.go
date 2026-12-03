package model

import "time"

type FleetMessageKind string

const (
	FleetSend       FleetMessageKind = "send"
	FleetPrompt     FleetMessageKind = "prompt"
	FleetAnswer     FleetMessageKind = "answer"
	FleetForm       FleetMessageKind = "form"
	FleetNudge      FleetMessageKind = "nudge"
	FleetCI         FleetMessageKind = "ci"
	FleetEscalation FleetMessageKind = "escalation"
	FleetBroadcast  FleetMessageKind = "broadcast"
)

type FleetMessageState string

const (
	FleetQueued    FleetMessageState = "queued"
	FleetDelivered FleetMessageState = "delivered"
	FleetDropped   FleetMessageState = "dropped"
)

type FleetActorKind string

const (
	FleetUnknown      FleetActorKind = "unknown"
	FleetPane         FleetActorKind = "pane"
	FleetOrchestrator FleetActorKind = "orchestrator"
	FleetYou          FleetActorKind = "you"
	FleetPitwall      FleetActorKind = "pitwall"
)

// FleetActor records the address and fleet membership when a message starts.
type FleetActor struct {
	Kind         FleetActorKind `json:"kind"`
	Workspace    string         `json:"workspace,omitempty"`
	Pane         string         `json:"pane,omitempty"`
	Orchestrator string         `json:"orchestrator,omitempty"`
}

// FleetMessage is one delivery. Broadcast deliveries share Broadcast but
// each has its own ID and state. At and Seq stay fixed as the state changes.
type FleetMessage struct {
	ID        string            `json:"id"`
	At        time.Time         `json:"at"`
	Seq       uint64            `json:"seq,omitempty"`
	From      FleetActor        `json:"from"`
	To        FleetActor        `json:"to"`
	Kind      FleetMessageKind  `json:"kind"`
	State     FleetMessageState `json:"state"`
	Excerpt   string            `json:"excerpt,omitempty"`
	Broadcast string            `json:"broadcast,omitempty"`
}
