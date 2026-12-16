package settings

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/skills"
)

// LoadModelsView builds a live ModelsView from the shipped boards, layered
// roster files, user config overrides, and installed skills. Its Recast hook
// delegates every cast computation to roster.Cast.
func LoadModelsView(s config.Settings, repoRoot string, skillEnv skills.Env) *ModelsView {
	boards := roster.Boards()
	boardCount := 0
	boardShort := make(map[string]string, len(boards))
	var latestDate time.Time
	for _, b := range boards {
		boardShort[b.ID] = cmp.Or(b.Short, b.Name, b.ID)
		if !b.Off {
			boardCount++
		}
		if d, ok := parseBoardDate(b.Date); ok && d.After(latestDate) {
			latestDate = d
		}
	}
	boardDate := "4 December 2026"
	if !latestDate.IsZero() {
		boardDate = latestDate.Format("2 January 2006")
	}

	providers := []ModelProvider{
		{Family: "claude", Label: "Claude Code", Desc: "Opus, Fable, Sonnet and Haiku, through your Claude plan.", Use: !slices.Contains(s.Models.ProvidersOff, "claude")},
		{Family: "gpt", Label: "Codex", Desc: "Sol, Astra and Luna, through your ChatGPT plan.", Use: !slices.Contains(s.Models.ProvidersOff, "gpt")},
		{Family: "gemini", Label: "Antigravity", Desc: "Neon, Carbon and Hydrogen, through your Google plan.", Use: !slices.Contains(s.Models.ProvidersOff, "gemini")},
	}

	scores := roster.ComputeScores(boards, nil, s.Models.Overrides)
	shipped := roster.Models()
	models := make([]ModelEntry, 0, len(shipped))
	for _, m := range shipped {
		axScores := make(map[ModelAxis]ModelScore, len(roster.Axes))
		for _, ax := range roster.Axes {
			sc := scores[m.ID][ax]
			var srcs []string
			for _, id := range sc.Sources {
				srcs = append(srcs, cmp.Or(boardShort[id], id))
			}
			axScores[ModelAxis(ax)] = ModelScore{
				Value:   sc.Value,
				Default: sc.Default,
				Sources: srcs,
				NoBoard: sc.NoBoard,
			}
		}
		models = append(models, ModelEntry{
			ID:      m.ID,
			Label:   m.Label,
			Short:   modelShortLabel(m),
			Family:  m.Family,
			Thinker: m.Thinker,
			Doer:    m.DoerEffort != "",
			Scores:  axScores,
		})
	}

	// Load both un-overridden agent files (for defaults / reset targets) and
	// config-merged agents (for current values).
	dirs := []string{filepath.Join(config.Dir(), "agents")}
	if strings.TrimSpace(repoRoot) != "" {
		dirs = append(dirs, filepath.Join(repoRoot, ".pitwall", "agents"))
	}
	baseAgents, _ := roster.Load(dirs...)
	baseByName := make(map[string]roster.Agent, len(baseAgents))
	for _, a := range baseAgents {
		baseByName[a.Name] = a
	}
	mergedAgents, _ := fleet.LoadRoster(s, repoRoot)

	agents := make([]ModelAgent, 0, len(mergedAgents))
	for _, ag := range mergedAgents {
		base, hasBase := baseByName[ag.Name]
		if !hasBase {
			base = ag
		}
		ma := ModelAgent{
			Name:          ag.Name,
			Color:         ag.Color,
			Effort:        ag.Effort,
			Pinned:        ag.Model,
			Prefer:        slices.Clone(ag.Prefer),
			MinIntel:      ag.MinIntel,
			Thinks:        ag.Thinks,
			OtherFamily:   ag.OtherFamily,
			Skills:        slices.Clone(ag.Skills),
			DefaultSkills: slices.Clone(base.Skills),
		}
		if ag.OtherFamily {
			ma.AuthorAgent = "engineer"
		}
		if ag.Model != "" {
			ma.FallbackWeights = rosterWeightsToModel(base.RanksBy)
		} else {
			ma.Weights = rosterWeightsToModel(ag.RanksBy)
			ma.DefaultWeights = rosterWeightsToModel(base.RanksBy)
		}
		agents = append(agents, ma)
	}

	everySkills := slices.Clone(s.AgentSkills)
	if !s.AgentSkillsSet && s.AgentSkills == nil {
		everySkills = slices.Clone(config.DefaultAgentSkills)
	}

	cat := skills.Discover(skillEnv)
	installed := make([]InstalledSkill, 0, len(cat.Skills))
	for _, sk := range cat.Skills {
		installed = append(installed, InstalledSkill{
			Name:   sk.Name,
			Source: displaySkillSource(sk.Source),
			Desc:   sk.Description,
		})
	}

	mv := &ModelsView{
		BoardCount:              boardCount,
		BoardDate:               boardDate,
		Providers:               providers,
		Models:                  models,
		Agents:                  agents,
		EveryAgentSkills:        everySkills,
		DefaultEveryAgentSkills: slices.Clone(config.DefaultAgentSkills),
		InstalledSkills:         installed,
		Recast:                  RosterRecast,
		NoPreset:                fleet.NoPresetFunc(s),
	}
	mv.Recompute()
	return mv
}

// RosterRecast computes ModelsView.Cast for every agent using roster.Cast.
func RosterRecast(v *ModelsView) {
	if v.Cast == nil {
		v.Cast = make(map[string]CastEntry, len(v.Agents))
	}
	clear(v.Cast)

	famOn := make(map[string]bool, len(v.Providers))
	for _, p := range v.Providers {
		famOn[p.Family] = p.Use
	}
	curScores := viewToRosterScores(v.Models, true)
	defScores := viewToRosterScores(v.Models, false)
	curEnvBase := roster.Env{Scores: curScores, FamiliesOn: famOn, NoPreset: v.NoPreset}
	defEnvBase := roster.Env{Scores: defScores, FamiliesOn: famOn, NoPreset: v.NoPreset}

	// Pass 1: cast non-OtherFamily agents first so reviewers can read the
	// preview author's cast model.
	curPicks := make(map[string]roster.Pick, len(v.Agents))
	defPicks := make(map[string]roster.Pick, len(v.Agents))
	for i := range v.Agents {
		a := &v.Agents[i]
		if a.OtherFamily {
			continue
		}
		curPicks[a.Name] = roster.Cast(modelAgentToRoster(a, false), curEnvBase)
		defPicks[a.Name] = roster.Cast(modelAgentToRoster(a, true), defEnvBase)
	}

	// Pass 2: cast OtherFamily agents against their AuthorAgent's pick.
	for i := range v.Agents {
		a := &v.Agents[i]
		if !a.OtherFamily {
			continue
		}
		authorName := cmp.Or(a.AuthorAgent, "engineer")
		curEnv := curEnvBase
		defEnv := defEnvBase
		if authorName != a.Name {
			curEnv.Author = curPicks[authorName].Model
			defEnv.Author = defPicks[authorName].Model
		}
		curPicks[a.Name] = roster.Cast(modelAgentToRoster(a, false), curEnv)
		defPicks[a.Name] = roster.Cast(modelAgentToRoster(a, true), defEnv)
	}

	for i := range v.Agents {
		a := &v.Agents[i]
		cur := curPicks[a.Name]
		def := defPicks[a.Name]
		m, _ := roster.ModelByID(cur.Model)
		entry := CastEntry{
			Agent:        a.Name,
			Model:        cur.Model,
			Reason:       cur.Reason,
			Author:       cur.Author,
			Effort:       m.EffortFor(modelAgentToRoster(a, false)),
			DefaultModel: def.Model,
		}
		if a.Pinned != "" {
			if entry.Model == "" && entry.Reason == "" {
				entry.Reason = "pin-fallback"
			}
			v.Cast[a.Name] = entry
			continue
		}
		for _, r := range cur.Ranked {
			if r.Model == cur.Model {
				entry.PickTotal = r.Total
			}
			if r.Model == def.Model {
				entry.DefaultTotal = r.Total
			}
		}
		var eligible, excluded []CastRanked
		for _, r := range cur.Ranked {
			cr := CastRanked{
				Model: r.Model,
				Total: r.Total,
				Parts: rosterPartsToModel(r.Parts),
				Out:   formatRosterOut(v, r.Model, r.Out),
			}
			if cr.Out == "" {
				eligible = append(eligible, cr)
			} else {
				excluded = append(excluded, cr)
			}
		}
		entry.Ranked = append(eligible, excluded...)
		v.Cast[a.Name] = entry
	}
}

func viewToRosterScores(models []ModelEntry, useCurrent bool) roster.Scores {
	out := make(roster.Scores, len(models))
	for _, m := range models {
		perAxis := make(map[roster.Axis]roster.Score, len(roster.Axes))
		for _, ax := range roster.Axes {
			sc := m.Scores[ModelAxis(ax)]
			val := sc.Default
			if useCurrent {
				val = sc.Value
			}
			perAxis[ax] = roster.Score{
				Value:   val,
				Default: sc.Default,
				NoBoard: sc.NoBoard,
			}
		}
		out[m.ID] = perAxis
	}
	return out
}

func modelAgentToRoster(a *ModelAgent, useDefaults bool) roster.Agent {
	var src map[ModelAxis]int
	switch {
	case a.Pinned != "":
		src = a.FallbackWeights
	case useDefaults:
		src = a.DefaultWeights
	default:
		src = a.Weights
	}
	ranks := make(map[roster.Axis]int, len(src))
	for ax, w := range src {
		ranks[roster.Axis(ax)] = w
	}
	return roster.Agent{
		Name:        a.Name,
		Model:       a.Pinned,
		Prefer:      a.Prefer,
		MinIntel:    a.MinIntel,
		Thinks:      a.Thinks,
		OtherFamily: a.OtherFamily,
		Effort:      a.Effort,
		RanksBy:     ranks,
	}
}

func rosterWeightsToModel(in map[roster.Axis]int) map[ModelAxis]int {
	out := make(map[ModelAxis]int, len(ModelAxes))
	for _, ax := range ModelAxes {
		out[ax] = in[roster.Axis(ax)]
	}
	return out
}

func rosterPartsToModel(in map[roster.Axis]float64) map[ModelAxis]float64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[ModelAxis]float64, len(in))
	for ax, v := range in {
		out[ModelAxis(ax)] = v
	}
	return out
}

func formatRosterOut(v *ModelsView, modelID, out string) string {
	switch out {
	case "":
		return ""
	case "thinker":
		return "thinker, decides only"
	case "provider off":
		if m := v.findModel(modelID); m != nil {
			return v.providerLabel(m.Family) + " off"
		}
		return out
	case "same family as author":
		return "author's family"
	default:
		return out
	}
}

func modelShortLabel(m roster.Model) string {
	switch m.ID {
	case "sol":
		return "Sol"
	case "astra":
		return "Astra"
	case "luna":
		return "Luna"
	case "neon":
		return "Neon"
	case "carbon":
		return "Carbon"
	case "hydrogen":
		return "Hydrogen"
	default:
		return m.Label
	}
}

func displaySkillSource(src skills.Source) string {
	switch src {
	case skills.SourceSkillshare:
		return "skillshare"
	case skills.SourceAgents:
		return "~/.agents/skills"
	case skills.SourceClaude:
		return "~/.claude/skills"
	case skills.SourceCodex:
		return "~/.codex/skills"
	case skills.SourceAgy:
		return "~/.gemini/skills"
	case skills.SourcePlugin:
		return "Plugins"
	case skills.SourceProject:
		return "Repo"
	default:
		return string(src)
	}
}

func parseBoardDate(s string) (time.Time, bool) {
	for _, tok := range strings.Fields(s) {
		if t, err := time.Parse("2006-01-02", tok); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
