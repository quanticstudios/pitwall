package fleet

import (
	"cmp"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/skills"
)

// FamilyProvider maps a roster model family ("claude", "gpt", "gemini") to its
// agent CLI provider.
func FamilyProvider(family string) model.Provider {
	switch family {
	case "claude":
		return model.ProviderClaude
	case "gpt":
		return model.ProviderCodex
	case "gemini":
		return model.ProviderAntigravity
	default:
		return ""
	}
}

// ProviderFamily maps an agent CLI provider to its roster model family.
func ProviderFamily(p model.Provider) string {
	switch p {
	case model.ProviderClaude:
		return "claude"
	case model.ProviderCodex:
		return "gpt"
	case model.ProviderAntigravity:
		return "gemini"
	default:
		return ""
	}
}

// FamilyCLI returns the executable name for a roster model family.
func FamilyCLI(family string) string {
	switch family {
	case "claude":
		return "claude"
	case "gpt":
		return "codex"
	case "gemini":
		return "agy"
	default:
		return ""
	}
}

// MatchModelID identifies a shipped roster model ID from a raw CLI model string
// such as "opus", "claude-opus-5-5[1m]", "gpt-6.2-sol", "gemini-4-neon-high",
// or "Gemini 4 Neon (High)". When family is non-empty, only models in that
// family match.
func MatchModelID(family, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.IndexByte(raw, '['); i >= 0 {
		raw = raw[:i]
	}
	tokens := strings.FieldsFunc(strings.ToLower(raw), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(tokens) == 0 {
		return ""
	}
	for _, m := range roster.Models() {
		if family != "" && m.Family != family {
			continue
		}
		if slices.Contains(tokens, m.ID) {
			return m.ID
		}
	}
	return ""
}

// LoadRoster loads the built-in agents, XDG user agents (~/.config/pitwall/agents)
// and optional repo agents (<repoRoot>/.pitwall/agents), then applies config
// overrides from s.AgentOverrides.
func LoadRoster(s config.Settings, repoRoot string) ([]roster.Agent, []error) {
	dirs := []string{filepath.Join(config.Dir(), "agents")}
	if strings.TrimSpace(repoRoot) != "" {
		dirs = append(dirs, filepath.Join(repoRoot, ".pitwall", "agents"))
	}
	agents, errs := roster.Load(dirs...)
	for i := range agents {
		ov, ok := s.AgentOverrides[agents[i].Name]
		if !ok {
			continue
		}
		if ov.SkillsSet {
			agents[i].Skills = slices.Clone(ov.Skills)
		}
		if len(ov.RanksBy) > 0 {
			merged := maps.Clone(agents[i].RanksBy)
			if merged == nil {
				merged = make(map[roster.Axis]int, len(ov.RanksBy))
			}
			for ax, w := range ov.RanksBy {
				merged[ax] = w
			}
			agents[i].RanksBy = merged
		}
	}
	return agents, errs
}

// FindAgent returns the agent named name from agents, if present.
func FindAgent(agents []roster.Agent, name string) (roster.Agent, bool) {
	for _, a := range agents {
		if a.Name == name {
			return a, true
		}
	}
	return roster.Agent{}, false
}

// AgentSkillSpecs builds the ordered skill requirements for agent a: global
// [agents] skills followed by a's own skills. Built-in defaults carry
// Default: true so missing ones warn instead of blocking start; user-picked
// skills (from config overrides or user/repo agent files) carry Default: false.
func AgentSkillSpecs(s config.Settings, a roster.Agent) []skills.Spec {
	global := s.AgentSkills
	globalDefault := false
	switch {
	case s.AgentSkillsSet:
		globalDefault = false
	case global == nil:
		global = config.DefaultAgentSkills
		globalDefault = true
	default:
		globalDefault = slices.Equal(global, config.DefaultAgentSkills)
	}
	ov, hasOv := s.AgentOverrides[a.Name]
	roleDefault := a.Source == "builtin" && (!hasOv || !ov.SkillsSet)

	specs := make([]skills.Spec, 0, len(global)+len(a.Skills))
	for _, name := range global {
		specs = append(specs, skills.Spec{Name: name, Default: globalDefault})
	}
	for _, name := range a.Skills {
		specs = append(specs, skills.Spec{Name: name, Default: roleDefault})
	}
	return specs
}

// EffectiveSkills returns the deduplicated skill names for agent a in load order.
func EffectiveSkills(s config.Settings, a roster.Agent) []string {
	specs := AgentSkillSpecs(s, a)
	out := make([]string, 0, len(specs))
	for _, sp := range specs {
		name := strings.TrimPrefix(strings.TrimSpace(sp.Name), "/")
		if name == "" || slices.Contains(out, name) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// FamiliesOn returns which model families are enabled by config and have an
// installed CLI on PATH (or in extraPrograms / preset executable paths).
func FamiliesOn(s config.Settings, lookPath func(string) (string, error), extraPrograms map[string]string) map[string]bool {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	on := roster.FamiliesOn(s.Models.ProvidersOff)
	for _, fam := range roster.Families {
		if !on[fam] {
			continue
		}
		cli := FamilyCLI(fam)
		if cliAvailable(cli, lookPath, extraPrograms) {
			continue
		}
		prov := FamilyProvider(fam)
		found := false
		for _, p := range s.Presets {
			if agent.Identify("", p.Agent) == prov && cliAvailable(p.Agent, lookPath, extraPrograms) {
				found = true
				break
			}
		}
		if !found {
			on[fam] = false
		}
	}
	return on
}

func cliAvailable(cmd string, lookPath func(string) (string, error), extraPrograms map[string]string) bool {
	if cmd == "" {
		return false
	}
	if extraPrograms[cmd] != "" {
		return true
	}
	_, err := lookPath(cmd)
	return err == nil
}

type agyEffortStyle int

const (
	agyEffortFlag agyEffortStyle = iota
	agyEffortHyphen
	agyEffortParen
)

var agyParenEfforts = map[string]string{
	"low":    "Low",
	"medium": "Medium",
	"high":   "High",
	"xhigh":  "XHigh",
	"max":    "Max",
}

func splitAgyParenEffort(id string) (base, effort string) {
	id = strings.TrimSpace(id)
	if !strings.HasSuffix(id, ")") {
		return id, ""
	}
	open := strings.LastIndexByte(id, '(')
	if open <= 0 {
		return id, ""
	}
	inside := strings.ToLower(strings.TrimSpace(id[open+1 : len(id)-1]))
	if _, ok := agyParenEfforts[inside]; !ok {
		return id, ""
	}
	b := strings.TrimSpace(id[:open])
	if b == "" {
		return id, ""
	}
	return b, inside
}

func presetModelEffort(p config.AgentPreset) (mdl, base, effort string, rest []string, style agyEffortStyle) {
	mdl, effort, rest = config.SplitArgs(p.Agent, p.Args)
	base = mdl
	if agent.Identify("", p.Agent) == model.ProviderAntigravity && effort == "" && mdl != "" {
		if b, e := flow.SplitAntigravityModel(mdl); e != "" {
			return mdl, b, e, rest, agyEffortHyphen
		}
		if b, e := splitAgyParenEffort(mdl); e != "" {
			return mdl, b, e, rest, agyEffortParen
		}
	}
	return mdl, base, effort, rest, agyEffortFlag
}

// ResolvePreset finds the [[agents.preset]] whose CLI and model match modelID
// and returns the preset together with its argv adjusted to effort.
// An exact effort match wins over a preset with no effort, which wins over
// another effort for the same CLI and model.
func ResolvePreset(s config.Settings, modelID, effort string) (config.AgentPreset, []string, error) {
	m, ok := roster.ModelByID(modelID)
	if !ok {
		return config.AgentPreset{}, nil, fmt.Errorf("unknown model %q", modelID)
	}
	wantProv := FamilyProvider(m.Family)
	effort = strings.TrimSpace(effort)

	type match struct {
		preset config.AgentPreset
		rank   int
		mdl    string
		base   string
		eff    string
		rest   []string
		style  agyEffortStyle
	}
	var best, donor *match
	var unmodeled []string
	for _, p := range s.Presets {
		if agent.Identify("", p.Agent) != wantProv {
			continue
		}
		mdl, base, eff, rest, style := presetModelEffort(p)
		if mdl == "" {
			unmodeled = append(unmodeled, p.Name)
			continue
		}
		if donor == nil {
			donor = &match{preset: p, eff: eff, rest: rest}
		}
		if MatchModelID(m.Family, mdl) != m.ID {
			continue
		}
		rank := 2
		switch {
		case effort == "" || eff == effort:
			rank = 0
		case eff == "":
			rank = 1
		}
		if best == nil || rank < best.rank {
			cand := match{preset: p, rank: rank, mdl: mdl, base: base, eff: eff, rest: rest, style: style}
			best = &cand
			if rank == 0 {
				break
			}
		}
	}
	// why: Codex takes the model id itself, so another Codex preset's flags
	// (its permission mode, its env) launch a GPT model no preset names.
	if best == nil && donor != nil && wantProv == model.ProviderCodex {
		if effort == "" {
			effort = donor.eff
		}
		p := donor.preset
		p.Args = config.PresetArgs(p.Agent, syntheticModelForQuota(m), effort, donor.rest)
		return p, slices.Clone(p.Args), nil
	}
	if best == nil {
		cli := FamilyCLI(m.Family)
		need := m.Label
		if effort != "" {
			need += " " + effort
		}
		if len(unmodeled) > 0 {
			flag := "--model"
			if wantProv == model.ProviderCodex {
				flag = "-m / --model"
			}
			return config.AgentPreset{}, nil, fmt.Errorf("no [[agents.preset]] matches %s (%s, model %s); %s preset(s) without %s (%s) cannot be cast: add %s or a preset such as %q with agent = %q in %s",
				m.Label, cli, m.ID, cli, flag, strings.Join(unmodeled, ", "), flag, need, cli, config.Path())
		}
		return config.AgentPreset{}, nil, fmt.Errorf("no [[agents.preset]] matches %s (%s, model %s): add a preset such as %q with agent = %q and model %q in %s",
			m.Label, cli, m.ID, need, cli, m.ID, config.Path())
	}
	if best.rank == 0 {
		return best.preset, slices.Clone(best.preset.Args), nil
	}
	switch best.style {
	case agyEffortHyphen:
		return best.preset, config.PresetArgs(best.preset.Agent, best.base+"-"+effort, "", best.rest), nil
	case agyEffortParen:
		if label, ok := agyParenEfforts[effort]; ok {
			return best.preset, config.PresetArgs(best.preset.Agent, best.base+" ("+label+")", "", best.rest), nil
		}
		return best.preset, config.PresetArgs(best.preset.Agent, best.base, effort, best.rest), nil
	default:
		return best.preset, config.PresetArgs(best.preset.Agent, best.mdl, effort, best.rest), nil
	}
}

func syntheticModelForQuota(m roster.Model) string {
	switch m.Family {
	case "gpt":
		switch m.ID {
		case "luna":
			return "gpt-6-luna"
		case "astra":
			return "gpt-6.3-astra"
		}
		return "gpt-6.2-" + m.ID
	case "gemini":
		if m.ID == "helium" {
			return "gemini-helium"
		}
		return "gemini-4-" + m.ID
	default:
		return m.ID
	}
}

// ModelOverQuota reports whether modelID is at or past the fleet usage limit
// threshold (default 85%) or cooling down after a rate limit.
func ModelOverQuota(s config.Settings, state RouteState, modelID string) bool {
	m, ok := roster.ModelByID(modelID)
	if !ok {
		return false
	}
	prov := FamilyProvider(m.Family)
	threshold := cmp.Or(s.Fleet.LimitFallbackAt, config.DefaultLimitFallbackAt)
	preset, _, err := ResolvePreset(s, modelID, "")
	if err != nil {
		cli := FamilyCLI(m.Family)
		preset = config.AgentPreset{
			Agent: cli,
			Args:  config.PresetArgs(cli, syntheticModelForQuota(m), "", nil),
		}
	}
	candidate := state.forPreset(preset)
	if reason, _, _ := checkUsage(candidate, preset, prov, threshold); reason != "" {
		return true
	}
	if !state.Now.IsZero() && state.Now.Before(candidate.Cooldowns[prov]) {
		return true
	}
	return false
}

// NoPresetFunc returns a roster.Env NoPreset callback for s, or nil when s has
// no presets at all, so a start fails with ResolvePreset's hint instead.
func NoPresetFunc(s config.Settings) func(string) bool {
	if len(s.Presets) == 0 {
		return nil
	}
	return func(modelID string) bool {
		_, _, err := ResolvePreset(s, modelID, "")
		return err != nil
	}
}

// OverQuotaFunc returns a roster.Env OverQuota callback backed by fleet routing
// usage data and cooldowns.
func OverQuotaFunc(s config.Settings, state RouteState) func(string) bool {
	return func(modelID string) bool {
		return ModelOverQuota(s, state, modelID)
	}
}

// BuildFirstPrompt constructs a named agent's initial prompt in order:
//  1. Skill tokens (and pasted SKILL.md bodies per CLI)
//  2. The fleet contract
//  3. The role brief (agent file body)
//  4. The task
func BuildFirstPrompt(cli model.Provider, resolved []skills.Resolved, contract, brief, task string) (string, error) {
	var parts []string
	for _, part := range []string{contract, brief, task} {
		if s := strings.TrimSpace(part); s != "" {
			parts = append(parts, s)
		}
	}
	body := strings.Join(parts, "\n\n")
	return skills.StartPrompt(cli, resolved, body)
}

// SkillsEnvWithOverrides starts from skills.DefaultEnv(workDir) and overlays
// HOME, XDG_CONFIG_HOME, CLAUDE_CONFIG_DIR and CODEX_HOME from env.
func SkillsEnvWithOverrides(workDir string, env []string) skills.Env {
	e := skills.DefaultEnv(workDir)
	var homeSet, xdgSet bool
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "HOME":
			e.Home = v
			homeSet = true
		case "XDG_CONFIG_HOME":
			e.ConfigHome = v
			xdgSet = true
		case "CLAUDE_CONFIG_DIR":
			e.ClaudeConfigDir = v
		case "CODEX_HOME":
			e.CodexHome = v
		}
	}
	if homeSet && !xdgSet && e.Home != "" {
		e.ConfigHome = filepath.Join(e.Home, ".config")
	}
	return e
}

// CycleCastFromState returns a copy of the cycle cast in st for tabID,
// falling back to tabID's parent tab and then the session's FleetOwner.
func CycleCastFromState(st model.State, tabID, sessionID string) map[string]string {
	if tabID != "" {
		if plan := st.Fleet[tabID]; len(plan.Cast) > 0 {
			return maps.Clone(plan.Cast)
		}
		if tab := st.Workspace(tabID); tab != nil {
			if tab.Parent != "" {
				if plan := st.Fleet[tab.Parent]; len(plan.Cast) > 0 {
					return maps.Clone(plan.Cast)
				}
			}
			if sessionID == "" {
				sessionID = tab.SessionID
			}
		}
	}
	if sessionID != "" {
		if sess := st.Session(sessionID); sess != nil && sess.FleetOwner != "" {
			if plan := st.Fleet[sess.FleetOwner]; len(plan.Cast) > 0 {
				return maps.Clone(plan.Cast)
			}
		}
	}
	return nil
}

// AuthorModelFromState reads the author's model ID (or family name) from the
// lane history in st for an OtherFamily agent such as reviewer.
func AuthorModelFromState(st model.State, s config.Settings, owner, taskID, ticket, branch string, pr int) string {
	branch = stripOriginPrefix(branch)

	modelFromPreset := func(name string) string {
		if name == "" {
			return ""
		}
		p, ok := s.FindPreset(name)
		if !ok {
			return ""
		}
		fam := ProviderFamily(agent.Identify("", p.Agent))
		mdl, _, _, _, _ := presetModelEffort(p)
		if id := MatchModelID(fam, mdl); id != "" {
			return id
		}
		return fam
	}
	modelFromWorkspace := func(w model.Workspace, panes []model.Pane) string {
		if len(w.Lane.Stages) > 0 {
			if id := StageAuthorModel(w.Lane, s, len(w.Lane.Stages)); id != "" {
				return id
			}
		}
		if id := MatchModelID("", w.Lane.Model); id != "" {
			return id
		}
		if id := modelFromPreset(w.Lane.Driver); id != "" {
			return id
		}
		if w.Lane.Outcome != nil {
			for i := len(w.Lane.Outcome.Drivers) - 1; i >= 0; i-- {
				if id := modelFromPreset(w.Lane.Outcome.Drivers[i]); id != "" {
					return id
				}
			}
		}
		if id := MatchModelID("", w.Lane.PrevModel); id != "" {
			return id
		}
		if id := modelFromPreset(w.Lane.PrevDriver); id != "" {
			return id
		}
		for _, p := range panes {
			if p.WorkspaceID != w.ID {
				continue
			}
			if id := MatchModelID("", p.Model); id != "" {
				return id
			}
			if fam := ProviderFamily(p.Provider); fam != "" {
				return fam
			}
		}
		if fam := familyFromModelString(cmp.Or(w.Lane.Model, w.Lane.PrevModel)); fam != "" {
			return fam
		}
		return ""
	}
	findWorkspace := func(id string) (model.Workspace, []model.Pane, bool) {
		if w := st.Workspace(id); w != nil {
			return *w, st.Panes, true
		}
		for i := len(st.Closed) - 1; i >= 0; i-- {
			if st.Closed[i].Tab.ID == id {
				return st.Closed[i].Tab, []model.Pane{st.Closed[i].Pane}, true
			}
		}
		return model.Workspace{}, nil, false
	}

	// 1. Check the orchestrator's fleet plan by task, ticket or branch.
	if owner != "" {
		if plan, ok := st.Fleet[owner]; ok {
			for _, t := range plan.Tasks {
				matched := (taskID != "" && t.ID == taskID) ||
					(ticket != "" && (t.Ticket == ticket || t.ID == ticket)) ||
					(branch != "" && t.Branch != "" && stripOriginPrefix(t.Branch) == branch)
				if !matched {
					continue
				}
				if t.Outcome != nil {
					for i := len(t.Outcome.Drivers) - 1; i >= 0; i-- {
						if id := modelFromPreset(t.Outcome.Drivers[i]); id != "" {
							return id
						}
					}
				}
				if t.Workspace != "" {
					if w, panes, ok := findWorkspace(t.Workspace); ok {
						if id := modelFromWorkspace(w, panes); id != "" {
							return id
						}
					}
				}
			}
		}
	}

	// 2. Check live workspaces (newest first), skipping reviewer tabs themselves.
	matchesWS := func(w model.Workspace) bool {
		if w.Lane.Agent == "reviewer" {
			return false
		}
		if ticket != "" && st.Ticket(w) == ticket {
			return true
		}
		if pr > 0 && st.PRs[w.ID].Number == pr {
			return true
		}
		if branch != "" && w.Branch != "" && stripOriginPrefix(w.Branch) == branch {
			return true
		}
		return false
	}
	for i := len(st.Workspaces) - 1; i >= 0; i-- {
		w := st.Workspaces[i]
		if !matchesWS(w) {
			continue
		}
		if id := modelFromWorkspace(w, st.Panes); id != "" {
			return id
		}
	}

	// 3. Check closed tabs (newest first).
	for i := len(st.Closed) - 1; i >= 0; i-- {
		c := st.Closed[i]
		if !matchesWS(c.Tab) && !(pr > 0 && c.PR == pr && c.Tab.Lane.Agent != "reviewer") {
			continue
		}
		if id := modelFromWorkspace(c.Tab, []model.Pane{c.Pane}); id != "" {
			return id
		}
	}
	return ""
}

func familyFromModelString(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(s, "claude"):
		return "claude"
	case strings.Contains(s, "gemini"):
		return "gemini"
	case strings.Contains(s, "gpt"), strings.Contains(s, "codex"):
		return "gpt"
	default:
		return ""
	}
}

func stripOriginPrefix(ref string) string {
	ref = strings.TrimSpace(ref)
	ref = strings.TrimPrefix(ref, "refs/heads/")
	ref = strings.TrimPrefix(ref, "refs/remotes/origin/")
	ref = strings.TrimPrefix(ref, "origin/")
	return ref
}
