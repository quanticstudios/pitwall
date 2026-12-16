package roster

import (
	"slices"
	"sort"
)

// Ranked is one candidate model's weighted breakdown for an agent.
type Ranked struct {
	Model string
	Total float64
	Parts map[Axis]float64
	Out   string // why excluded, empty if ranked
}

// Pick is the model Cast chose for an agent, with the reasoning behind it.
type Pick struct {
	Model  string
	Reason string // "pinned", "pin-fallback", "cast", "auto", "other-family", "same-family", "author-unknown"
	Author string // for the reviewer
	Ranked []Ranked
}

// Env is the live state Cast considers when picking a model for an agent.
type Env struct {
	Scores     Scores
	FamiliesOn map[string]bool
	Cycle      map[string]string // agent name -> model id, this cycle's cast
	OverQuota  func(modelID string) bool
	NoPreset   func(modelID string) bool // the model has no preset to start it with
	Author     string                    // model id of the work under review, for OtherFamily agents
}

// Cast picks the model that plays a under env, applying pin, cycle cast,
// thinker, provider, minimum intelligence, quota, other-family and weighted auto rules.
func Cast(a Agent, env Env) Pick {
	scores := env.Scores
	if scores == nil {
		scores = ComputeScores(Boards(), nil, nil)
	}
	famOn := func(fam string) bool {
		if env.FamiliesOn == nil {
			return true
		}
		return env.FamiliesOn[fam]
	}
	overQuota := func(id string) bool {
		return env.OverQuota != nil && env.OverQuota(id)
	}
	belowMinIntel := func(id string) bool {
		return a.MinIntel > 0 && scores[id][AxisIntel].Value < a.MinIntel
	}

	var authorFamily string
	if a.OtherFamily && env.Author != "" {
		if am, ok := ModelByID(env.Author); ok {
			authorFamily = am.Family
		} else if ValidFamily(env.Author) {
			authorFamily = env.Author
		}
	}

	type entry struct {
		r      Ranked
		model  Model
		order  int
		prefAt int
	}
	entries := make([]entry, len(shippedModels))
	for i, m := range shippedModels {
		parts := make(map[Axis]float64)
		var total float64
		for _, ax := range Axes {
			w := a.RanksBy[ax]
			if w <= 0 {
				continue
			}
			p := float64(w) * scores[m.ID][ax].Value
			parts[ax] = p
			total += p
		}
		var out string
		switch {
		case !m.Plays(a):
			if m.Thinker {
				out = "thinker"
			} else {
				out = "not a thinker"
			}
		case !famOn(m.Family):
			out = "provider off"
		case belowMinIntel(m.ID):
			out = "below min intel"
		case overQuota(m.ID):
			out = "over quota"
		case env.NoPreset != nil && env.NoPreset(m.ID):
			out = "no preset"
		}
		prefAt := -1
		if len(a.Prefer) > 0 {
			prefAt = slices.Index(a.Prefer, m.ID)
		}
		entries[i] = entry{
			r:      Ranked{Model: m.ID, Total: total, Parts: parts, Out: out},
			model:  m,
			order:  i,
			prefAt: prefAt,
		}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		pi, pj := entries[i].prefAt, entries[j].prefAt
		if pi >= 0 || pj >= 0 {
			if pi >= 0 && pj >= 0 {
				return pi < pj
			}
			return pi >= 0
		}
		if entries[i].r.Total != entries[j].r.Total {
			return entries[i].r.Total > entries[j].r.Total
		}
		return entries[i].order < entries[j].order
	})

	ranked := make([]Ranked, len(entries))
	for i, e := range entries {
		ranked[i] = e.r
	}

	// 1. Pin in the agent file.
	if a.Model != "" {
		if pm, ok := ModelByID(a.Model); ok && famOn(pm.Family) && pm.Plays(a) {
			return Pick{Model: pm.ID, Reason: "pinned", Ranked: ranked}
		}
		for _, r := range ranked {
			if r.Out == "" {
				return Pick{Model: r.Model, Reason: "pin-fallback", Ranked: ranked}
			}
		}
		return Pick{Ranked: ranked}
	}

	// 2. Explicit cycle cast respects provider, thinker, and minimum intelligence rules.
	if cmID := env.Cycle[a.Name]; cmID != "" {
		if cm, ok := ModelByID(cmID); ok && famOn(cm.Family) && cm.Plays(a) && !belowMinIntel(cm.ID) {
			p := Pick{Model: cm.ID, Reason: "cast", Ranked: ranked}
			if a.OtherFamily {
				p.Author = env.Author
			}
			return p
		}
	}

	// 3. Other-family reviewer with same-family fallback or explicit unknown-author reason.
	if a.OtherFamily && env.Author != "" {
		if authorFamily == "" {
			for _, r := range ranked {
				if r.Out == "" {
					return Pick{Model: r.Model, Reason: "author-unknown", Author: env.Author, Ranked: ranked}
				}
			}
			return Pick{Reason: "author-unknown", Author: env.Author, Ranked: ranked}
		}
		var bestOther string
		for i, e := range entries {
			if ranked[i].Out == "" && e.model.Family != authorFamily {
				bestOther = e.model.ID
				break
			}
		}
		if bestOther != "" {
			for i, e := range entries {
				if ranked[i].Out == "" && e.model.Family == authorFamily {
					ranked[i].Out = "same family as author"
				}
			}
			return Pick{Model: bestOther, Reason: "other-family", Author: env.Author, Ranked: ranked}
		}
		for _, r := range ranked {
			if r.Out == "" {
				return Pick{Model: r.Model, Reason: "same-family", Author: env.Author, Ranked: ranked}
			}
		}
		return Pick{Author: env.Author, Ranked: ranked}
	}

	// 4. Auto: highest ranked eligible model.
	for _, r := range ranked {
		if r.Out == "" {
			return Pick{Model: r.Model, Reason: "auto", Ranked: ranked}
		}
	}
	return Pick{Ranked: ranked}
}
