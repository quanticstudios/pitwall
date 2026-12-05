package phone

import (
	"cmp"
	"slices"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// MachineUsage is one machine's answer to Client.Usage.
type MachineUsage struct {
	Machine string // its name
	remote.UsageReport
}

// LimitReading is a limit as one or more machines report it: the freshest
// reading, and the machines that report it.
type LimitReading struct {
	flow.Limit
	Machines []string
}

// UseSum is the tokens and cost of a model, an agent or everything, summed
// across machines. Costed is false when no machine that priced it shows
// costs ([usage] show_cost), so Cost is not a number to show.
type UseSum struct {
	Provider model.Provider
	Model    string // "" for an agent's or the grand total
	Priced   bool   // some machine has a price for it
	Costed   bool
	Cost     float64
	Tokens   int64
	Machines []MachineUse // a model's split, by cost then tokens
}

// MachineUse is one machine's part of a model's UseSum.
type MachineUse struct {
	Machine        string
	Priced, Costed bool
	Cost           float64
	Tokens         int64
}

// AgentUse is one agent's models and their total.
type AgentUse struct {
	Total  UseSum
	Models []UseSum // by cost, then tokens
}

// UsageSum is the Usage tab's numbers across machines.
type UsageSum struct {
	Limits []LimitReading // by agent, then profile, then name
	Agents []AgentUse     // by cost, then tokens
	Total  UseSum
}

// SumUsage adds up ms. A limit several machines report (the same agent,
// profile and name) shows once, as its freshest reading. A machine whose
// show_cost is off adds tokens and no cost.
func SumUsage(ms []MachineUsage) UsageSum {
	var out UsageSum
	type limitKey struct {
		p             model.Provider
		profile, name string
	}
	limits := map[limitKey]int{}
	type modelKey struct {
		p model.Provider
		m string
	}
	models := map[modelKey]*UseSum{}
	for _, m := range ms {
		for _, l := range m.Limits {
			k := limitKey{l.Provider, l.Profile, l.Name}
			i, ok := limits[k]
			if !ok {
				limits[k] = len(out.Limits)
				out.Limits = append(out.Limits, LimitReading{Limit: l, Machines: []string{m.Machine}})
				continue
			}
			r := &out.Limits[i]
			if !slices.Contains(r.Machines, m.Machine) {
				r.Machines = append(r.Machines, m.Machine)
			}
			if l.Seen.After(r.Seen) {
				r.Limit = l
			}
		}
		for _, mu := range m.Models {
			k := modelKey{mu.Provider, mu.Model}
			s := models[k]
			if s == nil {
				s = &UseSum{Provider: mu.Provider, Model: mu.Model}
				models[k] = s
			}
			part := MachineUse{Machine: m.Machine, Priced: mu.Priced, Costed: mu.Priced && m.ShowCost, Tokens: mu.Tokens}
			if part.Costed {
				part.Cost = mu.Cost
			}
			s.add(part.Priced, part.Costed, part.Cost, part.Tokens)
			s.Machines = append(s.Machines, part)
		}
	}
	slices.SortStableFunc(out.Limits, func(a, b LimitReading) int {
		return cmp.Or(cmp.Compare(agentRank(a.Provider), agentRank(b.Provider)), cmp.Compare(a.Provider, b.Provider),
			cmp.Compare(a.Profile, b.Profile), cmp.Compare(a.Name, b.Name))
	})
	agents := map[model.Provider]*AgentUse{}
	for _, s := range models {
		slices.SortStableFunc(s.Machines, func(a, b MachineUse) int { return byUse(a.Cost, a.Tokens, b.Cost, b.Tokens) })
		ag := agents[s.Provider]
		if ag == nil {
			ag = &AgentUse{Total: UseSum{Provider: s.Provider}}
			agents[s.Provider] = ag
		}
		ag.Models = append(ag.Models, *s)
		ag.Total.add(s.Priced, s.Costed, s.Cost, s.Tokens)
		out.Total.add(s.Priced, s.Costed, s.Cost, s.Tokens)
	}
	for _, ag := range agents {
		slices.SortFunc(ag.Models, func(a, b UseSum) int {
			return cmp.Or(byUse(a.Cost, a.Tokens, b.Cost, b.Tokens), cmp.Compare(a.Model, b.Model))
		})
		out.Agents = append(out.Agents, *ag)
	}
	slices.SortFunc(out.Agents, func(a, b AgentUse) int {
		return cmp.Or(byUse(a.Total.Cost, a.Total.Tokens, b.Total.Cost, b.Total.Tokens), cmp.Compare(a.Total.Provider, b.Total.Provider))
	})
	return out
}

func (s *UseSum) add(priced, costed bool, cost float64, tokens int64) {
	s.Priced = s.Priced || priced
	s.Costed = s.Costed || costed
	s.Cost += cost
	s.Tokens += tokens
}

// byUse orders the larger cost first, then the more tokens.
func byUse(ac float64, at int64, bc float64, bt int64) int {
	return cmp.Or(cmp.Compare(bc, ac), cmp.Compare(bt, at))
}

// agentRank puts Claude, Codex and Antigravity first, as Settings lists them.
func agentRank(p model.Provider) int {
	switch p {
	case model.ProviderClaude:
		return 0
	case model.ProviderCodex:
		return 1
	case model.ProviderAntigravity:
		return 2
	}
	return 3
}
