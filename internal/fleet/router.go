package fleet

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

// RouteState holds the observations for one worker launch or preview.
type RouteState struct {
	Now              time.Time
	Profile          string // the launch account, empty for the default account
	Limits           []flow.Limit
	Running          map[model.Provider]int
	Cooldowns        map[model.Provider]time.Time // cooldowns when no profile map is supplied
	ProfileCooldowns map[string]map[model.Provider]time.Time
	Env              []string // launch environment overrides the preset's environment
	Override         *Override
}

// Override is an explicit preset choice and its reason.
type Override struct {
	Preset string
	Reason string
}

// Decision is the preset and why Select chose it.
type Decision struct {
	Preset       config.AgentPreset
	Routing      string
	Reason       string
	Rejected     []Rejection
	UsageUnknown bool      // any missing or stale usage for Preset
	NextReset    time.Time // earliest known time all blocking usage windows reset for a candidate
}

// Rejection explains why auto routing skipped a candidate.
type Rejection struct {
	Preset       string
	Reason       string
	UsageUnknown bool
}

// Select returns the first eligible preset in the lane's order. Static
// routing and explicit overrides bypass limits, caps and cooldowns.
func Select(s config.Settings, lane config.LaneSettings, state RouteState) (Decision, error) {
	policy := cmp.Or(s.Fleet.Routing, config.RoutingStatic)
	threshold := cmp.Or(s.Fleet.LimitFallbackAt, config.DefaultLimitFallbackAt)
	name := lane.Preset
	if state.Override != nil {
		name = state.Override.Preset
	}
	preset, ok := s.FindPreset(name)
	if !ok {
		return Decision{}, fmt.Errorf("no [[agents.preset]] named %q", name)
	}
	d := Decision{Preset: preset, Routing: policy}
	if state.Override != nil || policy == config.RoutingStatic {
		_, _, d.UsageUnknown = checkUsage(state.forPreset(preset), preset, agent.Identify("", preset.Agent), threshold)
		d.Reason = fmt.Sprintf("%s: preset for the %s lane", name, lane.Name)
		if state.Override != nil {
			d.Reason = name + ": " + cmp.Or(strings.TrimSpace(state.Override.Reason), "manual override")
		}
		return d, nil
	}

	var nextReset time.Time
	for _, name := range slices.Concat([]string{lane.Preset}, lane.Fallbacks) {
		p, ok := s.FindPreset(name)
		if !ok {
			d.Rejected = append(d.Rejected, Rejection{name, fmt.Sprintf("skipped %s: preset is missing", name), true})
			continue
		}
		provider := agent.Identify("", p.Agent)
		candidate := state.forPreset(p)
		reason, reset, unknown := checkUsage(candidate, p, provider, threshold)
		if name == lane.Preset {
			d.UsageUnknown = unknown
		}
		if !reset.IsZero() && (nextReset.IsZero() || reset.Before(nextReset)) {
			nextReset = reset
		}
		if reason == "" {
			switch cap, running, until := s.Fleet.Concurrency[provider], state.Running[provider], candidate.Cooldowns[provider]; {
			case cap > 0 && running >= cap:
				reason = fmt.Sprintf("%s reached its worker cap (%d running, cap %d)", agent.Command(provider), running, cap)
			case state.Now.Before(until):
				reason = fmt.Sprintf("%s is cooling down until %s", agent.Command(provider), until.UTC().Format(time.RFC3339))
			default:
				d.Preset, d.UsageUnknown = p, unknown
				d.Reason = fmt.Sprintf("%s: first eligible preset in the %s lane", name, lane.Name)
				return d, nil
			}
		}
		d.Rejected = append(d.Rejected, Rejection{name, fmt.Sprintf("skipped %s: %s", name, reason), unknown})
	}
	d.Reason = "all candidates over their limit"
	d.NextReset = nextReset
	return d, nil
}

// OverLimit is why preset is at or past threshold percent on one of its
// usage windows in limits, as auto routing skips it; "" when it is not or
// its usage is unknown.
func OverLimit(limits []flow.Limit, preset config.AgentPreset, threshold float64, now time.Time) string {
	reason, _, _ := checkUsage(RouteState{Now: now, Limits: limits}.forPreset(preset), preset, agent.Identify("", preset.Agent), threshold)
	return reason
}

// PresetUsage is the highest valid usage window percent for preset in limits,
// matching OverLimit's profile, model and named-limit selection.
func PresetUsage(limits []flow.Limit, preset config.AgentPreset, now time.Time) (peak float64, known bool) {
	state := RouteState{Now: now, Limits: limits}.forPreset(preset)
	forPresetWindows(state, preset, agent.Identify("", preset.Agent), func(_ flow.Limit, w flow.Window, valid bool) {
		if !valid {
			return
		}
		if !known || w.Used > peak {
			peak = w.Used
		}
		known = true
	})
	return peak, known
}

func (state RouteState) forPreset(preset config.AgentPreset) RouteState {
	if profile, ok := config.EnvProfile(state.Env); ok {
		state.Profile = profile
	} else if profile, ok := config.EnvProfile(preset.Env); ok {
		state.Profile = profile
	}
	if state.ProfileCooldowns != nil {
		state.Cooldowns = state.ProfileCooldowns[state.Profile]
	}
	return state
}

func forPresetWindows(state RouteState, preset config.AgentPreset, provider model.Provider, fn func(flow.Limit, flow.Window, bool)) {
	modelName, _, _ := config.SplitArgs(preset.Agent, preset.Args)
	if provider == model.ProviderAntigravity {
		modelName, _ = flow.SplitAntigravityModel(modelName)
	}
	modelName = normalizeModelName(modelName)
	_, family := codexModelKeys(modelName)
	named := provider == model.ProviderCodex && family == "spark" || slices.ContainsFunc(state.Limits, func(limit flow.Limit) bool {
		return limit.Provider == provider && (limit.Name != "" || limit.ID != "") && limitApplies(limit, modelName)
	})
	for _, limit := range state.Limits {
		if limit.Provider != provider || limit.Profile != state.Profile || named != (limit.Name != "" || limit.ID != "") || !limitApplies(limit, modelName) {
			continue
		}
		for _, w := range limit.Windows {
			// After a reported reset there is no observation of the new window.
			valid := !limit.Seen.IsZero() &&
				(w.Minutes <= 0 || state.Now.Sub(limit.Seen) <= time.Duration(w.Minutes)*time.Minute) &&
				(!w.Resets.IsZero() || w.Minutes > 0) &&
				(w.Resets.IsZero() || state.Now.Before(w.Resets)) &&
				w.Used >= 0 && w.Used <= 100
			fn(limit, w, valid)
		}
	}
}

func checkUsage(state RouteState, preset config.AgentPreset, provider model.Provider, threshold float64) (reason string, reset time.Time, unknown bool) {
	var known, resetUnknown bool
	var highest float64
	forPresetWindows(state, preset, provider, func(limit flow.Limit, w flow.Window, valid bool) {
		if !valid {
			unknown = true
			return
		}
		known = true
		if w.Used < threshold {
			return
		}
		if w.Resets.IsZero() {
			resetUnknown = true
		} else if w.Resets.After(reset) {
			reset = w.Resets
		}
		if w.Used > highest {
			highest = w.Used
			window := fmt.Sprintf("%dm window", w.Minutes)
			switch w.Minutes {
			case 0:
				window = "usage"
			case 300:
				window = "5h"
			case 10080:
				window = "weekly"
			}
			label := cmp.Or(agent.Command(provider), "agent")
			label = strings.ToUpper(label[:1]) + label[1:]
			if limit.Name != "" {
				label += " " + limit.Name
			}
			reason = fmt.Sprintf("%s %s at %g%% (limit %g%%)", label, window, w.Used, threshold)
		}
	})
	if resetUnknown {
		reset = time.Time{}
	}
	return reason, reset, unknown || !known
}

func normalizeModelName(name string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return unicode.IsSpace(r) || r == '-' || r == '_'
	}), " ")
}

func limitApplies(limit flow.Limit, modelName string) bool {
	if limit.Name == "" && limit.ID == "" {
		return limit.Provider != model.ProviderAntigravity
	}
	if modelName == "" {
		return false
	}
	name := normalizeModelName(limit.Name)
	if limit.Provider == model.ProviderCodex {
		full, family := codexModelKeys(modelName)
		for _, alias := range []string{normalizeModelName(limit.ID), name} {
			if key, _ := codexModelKeys(alias); key != "" && (key == full || key == family) {
				return true
			}
		}
		return false
	}
	if limit.Provider != model.ProviderAntigravity {
		return modelName == name
	}
	if models, ok := strings.CutPrefix(limit.Description, "Models within this group:"); ok {
		modelName = normalizeModelName(strings.ReplaceAll(modelName, ".", " "))
		for name := range strings.SplitSeq(models, ",") {
			name = strings.ReplaceAll(strings.ReplaceAll(name, "(", " "), ")", " ")
			if normalizeModelName(strings.ReplaceAll(name, ".", " ")) == modelName {
				return true
			}
		}
		return false
	}
	// shortcut: Use the vendor in the group name when agy omits the model list.
	vendor, _, _ := strings.Cut(modelName, " ")
	switch vendor {
	case "gemini", "claude", "gpt":
		return slices.Contains(strings.Fields(name), vendor)
	default:
		return false
	}
}

// codexModelKeys lets a family bucket such as codex_spark cover versioned
// models while keeping a limit that names a specific version scoped to it.
func codexModelKeys(name string) (full, family string) {
	name = strings.TrimPrefix(strings.TrimPrefix(name, "gpt "), "codex ")
	version, rest, _ := strings.Cut(name, " ")
	if rest != "" && strings.Trim(version, "0123456789.") == "" {
		family = strings.TrimPrefix(rest, "codex ")
		return version + " " + family, family
	}
	return name, name
}

// NextPreset advances past current in the lane. Once that list is spent,
// it returns the big lane's primary preset, or "" if there is no next preset.
func NextPreset(lane, big config.LaneSettings, current string) string {
	if lane.Preset != "" {
		names := slices.Concat([]string{lane.Preset}, lane.Fallbacks)
		if i := slices.Index(names, current); i >= 0 {
			if i+1 < len(names) {
				return names[i+1]
			}
			if lane.Name == "big" {
				return ""
			}
		}
	}
	if big.Preset == current {
		return ""
	}
	return big.Preset
}
