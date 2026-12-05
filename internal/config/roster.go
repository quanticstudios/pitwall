package config

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/roster"
)

// DefaultAgentSkills is [agents] skills when unset.
var DefaultAgentSkills = []string{"pitwall"}

// Models is [models]: providers_off plus [models.<id>] score overrides.
type Models struct {
	ProvidersOff []string                      `toml:"providers_off" doc:"Model families auto casting skips: claude, gpt, gemini"`
	Overrides    map[string]ModelScoreOverride `toml:",remain" doc:"Per-model axis score overrides from 1 to 10, as [models.<id>] tables"`
}

// ModelScoreOverride is [models.<id>].
type ModelScoreOverride struct {
	Intel   *float64 `toml:"intel" min:"1" max:"10" doc:"Intelligence score override, 1 to 10"`
	UITaste *float64 `toml:"ui_taste" min:"1" max:"10" doc:"UI taste score override, 1 to 10"`
	Writing *float64 `toml:"writing" min:"1" max:"10" doc:"Writing taste score override, 1 to 10"`
	Cost    *float64 `toml:"cost" min:"1" max:"10" doc:"Cost score override, 1 to 10 (higher is cheaper)"`
}

// AgentOverride is [agents.<name>].
type AgentOverride struct {
	Skills  []string `toml:"skills" doc:"Role skills this agent loads on top of [agents] skills, replacing the agent file's skills list"`
	RanksBy *RanksBy `toml:"ranks_by" doc:"Axis weights for this agent, 0 to 3, merged per axis over the agent file's ranks_by"`
}

// RanksBy is [agents.<name>.ranks_by].
type RanksBy struct {
	Intel   *float64 `toml:"intel" min:"0" max:"3" doc:"Intelligence weight, 0 to 3"`
	UITaste *float64 `toml:"ui_taste" min:"0" max:"3" doc:"UI taste weight, 0 to 3"`
	Writing *float64 `toml:"writing" min:"0" max:"3" doc:"Writing taste weight, 0 to 3"`
	Cost    *float64 `toml:"cost" min:"0" max:"3" doc:"Cost weight, 0 to 3"`
}

// ModelsSettings is [models] resolved.
type ModelsSettings struct {
	ProvidersOff []string
	Overrides    map[string]map[roster.Axis]float64
}

// AgentOverrideSettings is [agents.<name>] resolved.
type AgentOverrideSettings struct {
	Skills    []string
	SkillsSet bool
	RanksBy   map[roster.Axis]int
}

func resolveModels(c Models) (ModelsSettings, []issue) {
	var out ModelsSettings
	var issues []issue

	for _, raw := range c.ProvidersOff {
		f := strings.TrimSpace(raw)
		if !roster.ValidFamily(f) {
			issues = append(issues, issue{"models.providers_off", fmt.Sprintf("%q is not claude, gpt or gemini%s", raw, suggest(f, roster.Families))})
			continue
		}
		if slices.Contains(out.ProvidersOff, f) {
			issues = append(issues, issue{"models.providers_off", fmt.Sprintf("provider %q is listed twice", f)})
			continue
		}
		out.ProvidersOff = append(out.ProvidersOff, f)
	}

	var modelIDs []string
	for _, m := range roster.Models() {
		modelIDs = append(modelIDs, m.ID)
	}
	for _, id := range slices.Sorted(mapKeys(c.Overrides)) {
		if _, ok := roster.ModelByID(id); !ok {
			issues = append(issues, issue{"models." + id, fmt.Sprintf("unknown model %q%s", id, suggest(id, modelIDs))})
			continue
		}
		o := c.Overrides[id]
		axes := map[roster.Axis]float64{}
		for _, pair := range []struct {
			axis roster.Axis
			val  *float64
		}{
			{roster.AxisIntel, o.Intel},
			{roster.AxisUITaste, o.UITaste},
			{roster.AxisWriting, o.Writing},
			{roster.AxisCost, o.Cost},
		} {
			if pair.val == nil {
				continue
			}
			v := *pair.val
			if !(v >= 1 && v <= 10 && v*2 == math.Trunc(v*2)) {
				issues = append(issues, issue{"models." + id + "." + string(pair.axis), fmt.Sprintf("%g is not a score from 1 to 10 in steps of 0.5", v)})
				continue
			}
			axes[pair.axis] = v
		}
		if len(axes) > 0 {
			if out.Overrides == nil {
				out.Overrides = map[string]map[roster.Axis]float64{}
			}
			out.Overrides[id] = axes
		}
	}
	return out, issues
}

func resolveSkillList(raw []string, path string) ([]string, []issue) {
	out := []string{}
	var issues []issue
	for _, item := range raw {
		s := strings.TrimSpace(item)
		if s == "" {
			issues = append(issues, issue{path, "skill name cannot be empty"})
			continue
		}
		if slices.Contains(out, s) {
			issues = append(issues, issue{path, fmt.Sprintf("skill %q is listed twice", s)})
			continue
		}
		out = append(out, s)
	}
	return out, issues
}

func resolveAgentSkills(raw []string) ([]string, []issue) {
	if raw == nil {
		return slices.Clone(DefaultAgentSkills), nil
	}
	return resolveSkillList(raw, "agents.skills")
}

func resolveAgentOverrides(in map[string]AgentOverride) (map[string]AgentOverrideSettings, []issue) {
	var out map[string]AgentOverrideSettings
	var issues []issue
	for _, name := range slices.Sorted(mapKeys(in)) {
		path := "agents." + name
		if !roster.ValidAgentName(name) {
			issues = append(issues, issue{path, fmt.Sprintf("invalid agent name %q", name)})
			continue
		}
		o := in[name]
		var res AgentOverrideSettings
		if o.Skills != nil {
			var si []issue
			res.Skills, si = resolveSkillList(o.Skills, path+".skills")
			issues = append(issues, si...)
			res.SkillsSet = true
		}
		if o.RanksBy != nil {
			weights := map[roster.Axis]int{}
			for _, pair := range []struct {
				axis roster.Axis
				val  *float64
			}{
				{roster.AxisIntel, o.RanksBy.Intel},
				{roster.AxisUITaste, o.RanksBy.UITaste},
				{roster.AxisWriting, o.RanksBy.Writing},
				{roster.AxisCost, o.RanksBy.Cost},
			} {
				if pair.val == nil {
					continue
				}
				v := *pair.val
				if !(v >= 0 && v <= 3 && v == math.Trunc(v)) {
					issues = append(issues, issue{path + ".ranks_by." + string(pair.axis), fmt.Sprintf("%g is not a whole number from 0 to 3", v)})
					continue
				}
				weights[pair.axis] = int(v)
			}
			if len(weights) > 0 {
				res.RanksBy = weights
			}
		}
		if res.SkillsSet || len(res.RanksBy) > 0 {
			if out == nil {
				out = map[string]AgentOverrideSettings{}
			}
			out[name] = res
		}
	}
	return out, issues
}
