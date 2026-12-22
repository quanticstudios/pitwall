package config

import (
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Fleet is [fleet]: lanes that map a task's size to a preset, and what
// pitwall does about workers that run long or keep failing CI.
type Fleet struct {
	Enabled  *bool  `toml:"enabled" doc:"Fleet mode: pitwall worktree new --lane starts a lane's preset, prepends the worker contract, nudges a worker past its timebox and escalates repeat red checks. Off by default"`
	Contract string `toml:"contract" doc:"A text file whose contents go before every brief pitwall worktree new --lane starts, such as how to commit and when to stop. Empty prepends nothing"`
	Nudge    string `toml:"nudge" doc:"What pitwall sends, once, to a worker past its lane's timebox with no pull request open. It types it at the worker's prompt, as pitwall send does"`
	Escalate string `toml:"escalate" enum:"parent,respawn,off" doc:"When CI fails again after auto_send_failures sent a worker its failures twice, parent tells the tab that started it. Respawn starts one fresh agent per task in the same worktree. It tries the lane's next preset, then the big lane's first preset, then the current preset if the ladder ends. Off does nothing"`
	Small    Lane   `toml:"small" doc:"One clear pull request, mechanical work included."`
	Normal   Lane   `toml:"normal" doc:"Normal work."`
	Big      Lane   `toml:"big" doc:"Whole features, investigations and risky changes."`

	Routing         *string          `toml:"routing" enum:"static,auto" doc:"Static picks the lane's preset. Auto picks the first available preset in lane order"`
	LimitFallbackAt *float64         `toml:"limit_fallback_at" min:"1" max:"100" doc:"In auto routing, skip an agent when a current usage window reaches this percent. The default is 85"`
	Concurrency     FleetConcurrency `toml:"concurrency" doc:"Maximum running fleet workers per agent in auto routing. 0 leaves the agent uncapped"`

	ConflictExclude []string `toml:"conflict_exclude" doc:"Leave files out of the line that tells an orchestrator two of its workers conflict, for files nearly every branch changes. Path globs from the repository root, where * matches any text except /; a glob without / matches the file name in any folder. The default is CHANGELOG.md, [] leaves nothing out"`
}

// FleetConcurrency is [fleet.concurrency].
type FleetConcurrency struct {
	Claude   float64 `toml:"claude" min:"0" doc:"Maximum Claude workers, 0 for no cap"`
	Codex    float64 `toml:"codex" min:"0" doc:"Maximum Codex workers, 0 for no cap"`
	Agy      float64 `toml:"agy" min:"0" doc:"Maximum Antigravity workers, 0 for no cap"`
	Gemini   float64 `toml:"gemini" min:"0" doc:"Maximum Gemini workers, 0 for no cap"`
	Pi       float64 `toml:"pi" min:"0" doc:"Maximum Pi workers, 0 for no cap"`
	OpenCode float64 `toml:"opencode" min:"0" doc:"Maximum OpenCode workers, 0 for no cap"`
}

// Lane is [fleet.small], [fleet.normal] or [fleet.big].
type Lane struct {
	Preset    string   `toml:"preset" doc:"The [[agents.preset]] name this lane starts. Empty turns the lane off"`
	Fallbacks []string `toml:"fallbacks" doc:"Other [[agents.preset]] names in the order auto routing and escalation try them"`
	Timebox   *float64 `toml:"timebox" min:"0" max:"1440" doc:"Minutes a worker on this lane may run with no pull request open before pitwall nudges it, once. Past twice this, pitwall tells the tab that started it. 0 turns it off"`
	Host      string   `toml:"host" doc:"A [[hosts]] name: pitwall worktree new --lane starts this lane's workers on that machine, as --host does. --host local keeps one here. Empty runs them here"`
}

// LaneNames are the lanes in size order.
var LaneNames = []string{"small", "normal", "big"}

// LaneDescs say what each lane takes, in LaneNames order.
var LaneDescs = []string{"One clear pull request, mechanical work included.", "Normal work.", "Whole features, investigations and risky changes."}

// DefaultTimeboxes are the lanes' timebox defaults in minutes, in
// LaneNames order.
var DefaultTimeboxes = []float64{30, 60, 120}

// DefaultNudge is [fleet] nudge's default.
const DefaultNudge = "You are past this task's timebox and no pull request is open. Commit what works, open the pull request, and list what is left in it."

const (
	RoutingStatic          = "static"
	RoutingAuto            = "auto"
	DefaultLimitFallbackAt = 85
)

// FleetSettings is [fleet] resolved.
type FleetSettings struct {
	On              bool
	Contract        string // the contract file's path, ~ expanded; "" for none
	Nudge           string
	Escalate        string // parent, respawn or off
	Lanes           []LaneSettings
	Routing         string
	LimitFallbackAt float64
	Concurrency     map[model.Provider]int
	ConflictExclude []string // valid globs only; see ExcludesConflict
}

// LaneSettings is one lane resolved.
type LaneSettings struct {
	Name      string
	Preset    string // "" when the lane is off
	Fallbacks []string
	Timebox   time.Duration
	Host      string // the [[hosts]] name its workers start on, "" for here
	// Listed is the preset and fallbacks as config.toml names them, in
	// order, those that name no preset included; routing uses Preset and
	// Fallbacks.
	Listed        []string
	ListedPrimary bool // the first entry is an authored primary, even if missing
}

// Lane is the lane named name, if fleet mode is on and the lane has a
// preset.
func (f FleetSettings) Lane(name string) (LaneSettings, bool) {
	for _, l := range f.Lanes {
		if l.Name == name && f.On && l.Preset != "" {
			return l, true
		}
	}
	return LaneSettings{}, false
}

// ReadContract is the worker contract's text, "" without one.
func (f FleetSettings) ReadContract() (string, error) {
	if f.Contract == "" {
		return "", nil
	}
	b, err := os.ReadFile(f.Contract)
	if err != nil {
		return "", fmt.Errorf("[fleet] contract: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// Brief is text with the worker contract before it.
func (f FleetSettings) Brief(text string) (string, error) {
	c, err := f.ReadContract()
	if err != nil || c == "" {
		return text, err
	}
	return c + "\n\n" + text, nil
}

// ExcludesConflict reports whether [fleet] conflict_exclude leaves file, a
// path from the repository root, out of the fleet's conflict warning.
func (f FleetSettings) ExcludesConflict(file string) bool {
	return slices.ContainsFunc(f.ConflictExclude, func(glob string) bool {
		name := file
		if !strings.Contains(glob, "/") {
			name = path.Base(file)
		}
		ok, _ := path.Match(glob, name)
		return ok
	})
}

// Timebox is the timebox of the lane named name, 0 for none.
func (f FleetSettings) Timebox(name string) time.Duration {
	for _, l := range f.Lanes {
		if l.Name == name {
			return l.Timebox
		}
	}
	return 0
}

func defaultFleet() Fleet {
	off := false
	routing := RoutingStatic
	limit := float64(DefaultLimitFallbackAt)
	f := Fleet{Enabled: &off, Nudge: DefaultNudge, Escalate: "parent", Routing: &routing, LimitFallbackAt: &limit, ConflictExclude: []string{"CHANGELOG.md"}}
	for i, l := range []*Lane{&f.Small, &f.Normal, &f.Big} {
		tb := DefaultTimeboxes[i]
		l.Timebox = &tb
	}
	return f
}

// resolveFleet is c resolved against presets, the presets that loaded.
func resolveFleet(c Fleet, presets []AgentPreset) (FleetSettings, []issue) {
	f := FleetSettings{On: c.Enabled != nil && *c.Enabled, Nudge: strings.TrimSpace(c.Nudge), Escalate: c.Escalate,
		Routing: RoutingStatic, LimitFallbackAt: DefaultLimitFallbackAt}
	var issues []issue
	if f.Nudge == "" {
		f.Nudge = DefaultNudge
	}
	switch c.Escalate {
	case "":
		f.Escalate = "parent"
	case "parent", "respawn", "off":
	default:
		issues = append(issues, issue{"fleet.escalate", fmt.Sprintf("%q is not parent, respawn or off; using parent", c.Escalate)})
		f.Escalate = "parent"
	}
	if v := c.Routing; v != nil {
		switch *v {
		case RoutingStatic, RoutingAuto:
			f.Routing = *v
		default:
			issues = append(issues, issue{"fleet.routing", fmt.Sprintf("%q is not static or auto; using static", *v)})
		}
	}
	if v := c.LimitFallbackAt; v != nil {
		if *v >= 1 && *v <= 100 {
			f.LimitFallbackAt = *v
		} else {
			issues = append(issues, issue{"fleet.limit_fallback_at", fmt.Sprintf("%g is not a percent from 1 to 100", *v)})
		}
	}
	f.Concurrency, issues = resolveFleetConcurrency(c.Concurrency, issues)
	if c.ConflictExclude == nil { // unset; [] is an empty list
		c.ConflictExclude = defaultFleet().ConflictExclude
	}
	for _, glob := range c.ConflictExclude {
		if _, err := path.Match(glob, ""); err != nil {
			issues = append(issues, issue{"fleet.conflict_exclude", fmt.Sprintf("%q is not a glob: %v", glob, err)})
		} else {
			f.ConflictExclude = append(f.ConflictExclude, glob)
		}
	}
	if p := strings.TrimSpace(c.Contract); p != "" {
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			home, _ := os.UserHomeDir()
			p = filepath.Join(home, rest)
		}
		f.Contract = p
	}
	settings := Settings{Presets: presets}
	for i, l := range []Lane{c.Small, c.Normal, c.Big} {
		name := LaneNames[i]
		ls := LaneSettings{Name: name, Preset: strings.TrimSpace(l.Preset), Timebox: time.Duration(DefaultTimeboxes[i] * float64(time.Minute)), Host: strings.TrimSpace(l.Host)}
		if ls.Preset != "" {
			ls.Listed = append(ls.Listed, ls.Preset)
			ls.ListedPrimary = true
		}
		if _, ok := settings.FindPreset(ls.Preset); ls.Preset != "" && !ok {
			issues = append(issues, issue{"fleet." + name + ".preset", fmt.Sprintf("no [[agents.preset]] named %q", ls.Preset)})
			ls.Preset = ""
		}
		path := "fleet." + name + ".fallbacks"
		for _, raw := range l.Fallbacks {
			preset := strings.TrimSpace(raw)
			ls.Listed = append(ls.Listed, preset)
			if _, ok := settings.FindPreset(preset); !ok {
				issues = append(issues, issue{path, fmt.Sprintf("no [[agents.preset]] named %q", preset)})
			} else if preset == ls.Preset || slices.Contains(ls.Fallbacks, preset) {
				issues = append(issues, issue{path, fmt.Sprintf("preset %q is listed twice", preset)})
			} else {
				ls.Fallbacks = append(ls.Fallbacks, preset)
			}
		}
		switch v := l.Timebox; {
		case v == nil:
		case *v < 0 || *v > 1440:
			issues = append(issues, issue{"fleet." + name + ".timebox", fmt.Sprintf("%g is not a number of minutes from 0 to 1440", *v)})
		default:
			ls.Timebox = time.Duration(*v * float64(time.Minute))
		}
		f.Lanes = append(f.Lanes, ls)
	}
	return f, issues
}

// MaxFleetCap is the largest whole float64 that config accepts as a cap.
func MaxFleetCap() float64 {
	return math.Floor(math.Nextafter(float64(math.MaxInt), 0))
}

func resolveFleetConcurrency(c FleetConcurrency, issues []issue) (map[model.Provider]int, []issue) {
	var caps map[model.Provider]int
	for _, cap := range []struct {
		key      string
		provider model.Provider
		count    float64
	}{
		{"claude", model.ProviderClaude, c.Claude},
		{"codex", model.ProviderCodex, c.Codex},
		{"agy", model.ProviderAntigravity, c.Agy},
		{"gemini", model.ProviderGemini, c.Gemini},
		{"pi", model.ProviderPi, c.Pi},
		{"opencode", model.ProviderOpenCode, c.OpenCode},
	} {
		if cap.count == 0 {
			continue
		}
		if !(cap.count > 0 && cap.count <= MaxFleetCap() && cap.count == math.Trunc(cap.count)) {
			issues = append(issues, issue{"fleet.concurrency." + cap.key, "want a nonnegative whole number of workers"})
			continue
		}
		if caps == nil {
			caps = make(map[model.Provider]int)
		}
		caps[cap.provider] = int(cap.count)
	}
	return caps, issues
}
