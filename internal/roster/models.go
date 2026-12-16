// Package roster owns pitwall's named agent roles, embedded evidence boards,
// model scoring and per-cycle model casting.
package roster

import "slices"

// Axis is one of the four scoring axes: intelligence, UI taste, writing taste
// and cost.
type Axis string

const (
	AxisIntel   Axis = "intel"
	AxisUITaste Axis = "ui_taste"
	AxisWriting Axis = "writing"
	AxisCost    Axis = "cost"
)

// Axes are the four scoring axes in display order.
var Axes = []Axis{AxisIntel, AxisUITaste, AxisWriting, AxisCost}

// Families are the supported model families in display order.
var Families = []string{"claude", "gpt", "gemini"}

// ValidAxis reports whether a is one of the four canonical axes.
func ValidAxis(a Axis) bool {
	return slices.Contains(Axes, a)
}

// ValidFamily reports whether f is one of the supported model families.
func ValidFamily(f string) bool {
	return slices.Contains(Families, f)
}

// FamiliesOn returns every supported family enabled except those in off.
func FamiliesOn(off []string) map[string]bool {
	m := make(map[string]bool, len(Families))
	for _, f := range Families {
		m[f] = !slices.Contains(off, f)
	}
	return m
}

// Model is one candidate model that can play an agent role.
type Model struct {
	ID, Label, Family string
	Thinker           bool
	DoerEffort        string // a thinker that also plays doer roles, at this effort
}

var shippedModels = []Model{
	{ID: "opus", Label: "Opus 5.5", Family: "claude"},
	{ID: "fable", Label: "Fable 5.2", Family: "claude", Thinker: true},
	{ID: "sonnet", Label: "Sonnet 5.5", Family: "claude"},
	{ID: "haiku", Label: "Haiku 5.5", Family: "claude"},
	{ID: "sol", Label: "GPT-6.2 Sol", Family: "gpt"},
	{ID: "astra", Label: "GPT-6.3 Astra", Family: "gpt", Thinker: true, DoerEffort: "medium"},
	{ID: "luna", Label: "GPT-6 Luna", Family: "gpt"},
	{ID: "neon", Label: "Gemini 4 Neon", Family: "gemini"},
	{ID: "carbon", Label: "Gemini 4 Carbon", Family: "gemini", Thinker: true},
	{ID: "hydrogen", Label: "Gemini 4 Hydrogen", Family: "gemini"},
}

// Plays reports whether m may be cast for a: thinkers play thinker roles,
// doers play doer roles, and a thinker with a DoerEffort plays both.
func (m Model) Plays(a Agent) bool {
	return m.Thinker == a.Thinks || (m.Thinker && m.DoerEffort != "")
}

// EffortFor returns the effort m runs at when cast for a.
func (m Model) EffortFor(a Agent) string {
	if m.Thinker && !a.Thinks && m.DoerEffort != "" {
		return m.DoerEffort
	}
	return a.Effort
}

// Role names what m may play: "doer", "thinker", or "thinker, doer at <effort>".
func (m Model) Role() string {
	switch {
	case !m.Thinker:
		return "doer"
	case m.DoerEffort != "":
		return "thinker, doer at " + m.DoerEffort
	default:
		return "thinker"
	}
}

// Models returns the shipped models in tie-break order.
func Models() []Model {
	return slices.Clone(shippedModels)
}

// ModelByID looks up a shipped model by ID.
func ModelByID(id string) (Model, bool) {
	for _, m := range shippedModels {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}
