package model

// FleetRoute records the usage information and rejected presets at launch.
type FleetRoute struct {
	UsageUnknown bool
	Rejected     []FleetRejection `json:",omitempty"`
}

type FleetRejection struct {
	Preset, Reason string
	UsageUnknown   bool
}
