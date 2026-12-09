package fleet

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestSelect(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	soon := now.Add(time.Hour)
	later := now.Add(2 * time.Hour)
	weekly := now.Add(72 * time.Hour)
	claude, codex, agy := model.ProviderClaude, model.ProviderCodex, model.ProviderAntigravity
	op, sol, neon := "Opus high", "Sol high", "Neon high"
	lane := config.LaneSettings{Name: "small", Preset: op, Fallbacks: []string{sol, neon}}
	presets := []config.AgentPreset{
		{Name: neon, Agent: "/bin/agy", Args: []string{"--model", "neon", "--effort", "high"}},
		{Name: sol, Agent: "codex", Args: []string{"--model", "sol"}},
		{Name: op, Agent: "claude", Args: []string{"--model", "opus", "--effort", "high"}},
	}
	opusLimit := flow.Limit{Provider: claude, Seen: now.Add(-time.Minute), Windows: []flow.Window{
		{Minutes: 300, Used: 20, Resets: soon},
		{Minutes: 10080, Used: 91, Resets: later},
	}}
	solLimit := flow.Limit{Provider: codex, Seen: now, Windows: []flow.Window{{Minutes: 300, Used: 85, Resets: soon}}}
	multipleBlocks := flow.Limit{Provider: claude, Seen: now, Windows: []flow.Window{
		{Minutes: 300, Used: 90, Resets: soon},
		{Minutes: 10080, Used: 95, Resets: weekly},
	}}
	unknownReset := multipleBlocks
	unknownReset.Windows = slices.Clone(multipleBlocks.Windows)
	unknownReset.Windows[1].Resets = time.Time{}
	opusSkip := "skipped Opus high: Claude weekly at 91% (limit 85%)"
	multipleSkip := "skipped Opus high: Claude weekly at 95% (limit 85%)"
	solSkip := "skipped Sol high: Codex 5h at 85% (limit 85%)"
	for _, tc := range []struct {
		name, policy, pick, reason string
		state                      RouteState
		caps                       map[model.Provider]int
		threshold                  float64
		unknown                    bool
		rejected                   []Rejection
		reset                      time.Time
		fallbacks                  []string
	}{
		{name: "static ignores limits and caps", pick: op, reason: "Opus high: preset for the small lane",
			state: RouteState{Limits: []flow.Limit{opusLimit}, Running: map[model.Provider]int{claude: 1}, Cooldowns: map[model.Provider]time.Time{claude: soon}},
			caps:  map[model.Provider]int{claude: 1}},
		{name: "auto uses preferred under custom threshold", policy: config.RoutingAuto, pick: op, threshold: 92,
			state: RouteState{Limits: []flow.Limit{opusLimit}}},
		{name: "auto follows fallback order", policy: config.RoutingAuto, pick: sol,
			reason: "Sol high: first eligible preset in the small lane",
			state:  RouteState{Limits: []flow.Limit{opusLimit}}, unknown: true,
			rejected: []Rejection{{op, opusSkip, false}}},
		{name: "override bypasses auto", policy: config.RoutingAuto, pick: sol, reason: "Sol high: match the existing work",
			state: RouteState{Limits: []flow.Limit{solLimit}, Override: &Override{sol, " match the existing work "}}},
		{name: "override bypasses static", pick: neon, unknown: true, reason: "Neon high: manual override",
			state: RouteState{Override: &Override{Preset: neon}}},
		{name: "agent without a reader can run", policy: config.RoutingAuto, pick: neon, unknown: true,
			state: RouteState{Limits: []flow.Limit{opusLimit, solLimit}, Running: map[model.Provider]int{agy: 8}},
			caps:  map[model.Provider]int{agy: 0}, rejected: []Rejection{{op, opusSkip, false}, {sol, solSkip, false}}},
		{name: "caps reject even with no quota", policy: config.RoutingAuto, pick: sol, unknown: true,
			fallbacks: []string{neon, sol}, caps: map[model.Provider]int{agy: 1},
			state:    RouteState{Limits: []flow.Limit{opusLimit}, Running: map[model.Provider]int{agy: 1}},
			rejected: []Rejection{{op, opusSkip, false}, {neon, "skipped Neon high: agy reached its worker cap (1 running, cap 1)", true}}},
		{name: "cooldown rejects until it ends", policy: config.RoutingAuto, pick: neon, unknown: true,
			state:    RouteState{Limits: []flow.Limit{opusLimit}, Cooldowns: map[model.Provider]time.Time{codex: soon, agy: now}},
			rejected: []Rejection{{op, opusSkip, false}, {sol, "skipped Sol high: codex is cooling down until " + soon.Format(time.RFC3339), true}}},
		{name: "all exhausted returns preferred and soonest blocking reset", policy: config.RoutingAuto, pick: op,
			reason: "all candidates over their limit", fallbacks: []string{sol}, reset: soon,
			state:    RouteState{Limits: []flow.Limit{solLimit, opusLimit}},
			rejected: []Rejection{{op, opusSkip, false}, {sol, solSkip, false}}},
		{name: "candidate waits for both blocking windows", policy: config.RoutingAuto, pick: op,
			fallbacks: []string{}, reset: weekly, state: RouteState{Limits: []flow.Limit{multipleBlocks}},
			rejected: []Rejection{{op, multipleSkip, false}}},
		{name: "any blocking window without a reset makes the candidate reset unknown", policy: config.RoutingAuto, pick: op,
			fallbacks: []string{}, state: RouteState{Limits: []flow.Limit{unknownReset}},
			rejected: []Rejection{{op, multipleSkip, false}}},
		{name: "all capped returns preferred with unknown reset", policy: config.RoutingAuto, pick: op, unknown: true,
			reason: "all candidates over their limit", fallbacks: []string{}, caps: map[model.Provider]int{claude: 1},
			state:    RouteState{Running: map[model.Provider]int{claude: 2}},
			rejected: []Rejection{{op, "skipped Opus high: claude reached its worker cap (2 running, cap 1)", true}}},
		{name: "presets share agent usage", policy: config.RoutingAuto, pick: neon, unknown: true,
			fallbacks: []string{"Opus medium", neon}, state: RouteState{Limits: []flow.Limit{opusLimit}},
			rejected: []Rejection{{op, opusSkip, false}, {"Opus medium", "skipped Opus medium: Claude weekly at 91% (limit 85%)", false}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := config.Settings{Fleet: config.FleetSettings{Routing: tc.policy, LimitFallbackAt: tc.threshold, Concurrency: tc.caps},
				Presets: append(slices.Clone(presets), config.AgentPreset{Name: "Opus medium", Agent: "claude", Args: []string{"--effort", "medium"}})}
			lane, state := lane, tc.state
			state.Now = now
			if tc.fallbacks != nil {
				lane.Fallbacks = tc.fallbacks
			}
			d, err := Select(settings, lane, state)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := settings.FindPreset(tc.pick)
			if !reflect.DeepEqual(d.Preset, want) || d.UsageUnknown != tc.unknown || !d.NextReset.Equal(tc.reset) {
				t.Errorf("decision %+v, want %q, unknown %t, reset %v", d, tc.pick, tc.unknown, tc.reset)
			}
			wantPolicy := tc.policy
			if wantPolicy == "" {
				wantPolicy = config.RoutingStatic
			}
			if d.Routing != wantPolicy {
				t.Errorf("routing %q, want %q", d.Routing, wantPolicy)
			}
			if d.Reason == "" || tc.reason != "" && d.Reason != tc.reason {
				t.Errorf("reason %q, want %q", d.Reason, tc.reason)
			}
			if !slices.Equal(d.Rejected, tc.rejected) {
				t.Errorf("rejections %+v, want %+v", d.Rejected, tc.rejected)
			}
		})
	}
}

func TestSelectUsageFreshness(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	lane := config.LaneSettings{Name: "small", Preset: "Opus", Fallbacks: []string{"Sol"}}
	settings := config.Settings{Fleet: config.FleetSettings{Routing: config.RoutingAuto},
		Presets: []config.AgentPreset{{Name: "Opus", Agent: "claude"}, {Name: "Sol", Agent: "codex"}}}
	short := flow.Window{Minutes: 300, Used: 99}
	weekly := flow.Window{Minutes: 10080, Used: 91}
	for _, tc := range []struct {
		name, profile string
		reportProfile string
		age           time.Duration
		windows       []flow.Window
		reject        bool
		unknown       bool
	}{
		{name: "no windows", unknown: true},
		{name: "stale window", age: 5*time.Hour + time.Second, windows: []flow.Window{short}, unknown: true},
		{name: "just inside window", age: 5 * time.Hour, windows: []flow.Window{short}, reject: true},
		{name: "reset boundary", windows: []flow.Window{{Minutes: 300, Used: 99, Resets: now}}, unknown: true},
		{name: "stale short but fresh weekly", age: 6 * time.Hour, windows: []flow.Window{short, weekly}, reject: true, unknown: true},
		{name: "other profile", profile: "work", windows: []flow.Window{short}, unknown: true},
		{name: "matching profile", profile: "work", reportProfile: "work", windows: []flow.Window{short}, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := RouteState{Now: now, Profile: tc.profile, Limits: []flow.Limit{
				{Provider: model.ProviderClaude, Profile: tc.reportProfile, Seen: now.Add(-tc.age), Windows: tc.windows},
			}}
			d, err := Select(settings, lane, state)
			if err != nil {
				t.Fatal(err)
			}
			if tc.reject {
				if len(d.Rejected) != 1 || d.Rejected[0].UsageUnknown != tc.unknown || d.Preset.Name != "Sol" {
					t.Fatalf("expected fallback with Opus usage unknown %t, got %+v", tc.unknown, d)
				}
			} else if len(d.Rejected) != 0 || d.UsageUnknown != tc.unknown || d.Preset.Name != "Opus" {
				t.Fatalf("expected Opus with usage unknown %t, got %+v", tc.unknown, d)
			}
		})
	}
}

func TestSelectNamedLimits(t *testing.T) {
	now := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	limit := func(provider model.Provider, name string, used float64) flow.Limit {
		return flow.Limit{Provider: provider, Name: name, Seen: now,
			Windows: []flow.Window{{Minutes: 300, Used: used, Resets: now.Add(time.Hour)}}}
	}
	main := limit(model.ProviderCodex, "", 10)
	mainFull := limit(model.ProviderCodex, "", 100)
	spark := limit(model.ProviderCodex, "GPT-Spark", 100)
	spark.ID = "codex_spark"
	codexLimits := []flow.Limit{spark, main}
	renamed := spark
	renamed.Name = "Preview Models"
	versioned := limit(model.ProviderCodex, "GPT-5.3-Codex-Spark", 100)
	agyLimits := []flow.Limit{
		limit(model.ProviderAntigravity, "Gemini Models", 90),
		limit(model.ProviderAntigravity, "Claude and GPT models", 10),
	}
	agyLimits[0].Description = "Models within this group: Gemini 4 Neon, Orchestrator (Neon)"
	data, err := os.ReadFile("../flow/testdata/antigravity/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	reportedLimits, ok := flow.AntigravityUsage(data, now)
	if !ok {
		t.Fatal("could not parse Antigravity usage fixture")
	}
	for _, limit := range reportedLimits {
		for i := range limit.Windows {
			limit.Windows[i].Used = 95
		}
	}
	atThreshold, ok := flow.AntigravityUsage([]byte(`{"command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.80}]}]}}}`), now)
	if !ok {
		t.Fatal("could not parse Antigravity usage at threshold")
	}
	for _, tc := range []struct {
		name, agent, model string
		limits             []flow.Limit
		threshold          float64
		reject, unknown    bool
	}{
		{name: "Codex Sol uses the main limit", agent: "codex", model: "gpt-5.6-sol", limits: codexLimits},
		{name: "Codex Spark uses the named limit", agent: "codex", model: "gpt-5.3_codex spark", limits: codexLimits, reject: true},
		{name: "Codex Spark matches the id after a label change", agent: "codex", model: "gpt-5.3-codex-spark", limits: []flow.Limit{renamed, main}, reject: true},
		{name: "Codex Spark matches the label alone", agent: "codex", model: "gpt-5.3-codex-spark", limits: []flow.Limit{limit(model.ProviderCodex, "GPT-Spark", 100), main}, reject: true},
		{name: "Codex Spark matches its specific version", agent: "codex", model: "gpt-5.3_codex spark", limits: []flow.Limit{versioned, main}, reject: true},
		{name: "Codex Spark skips another version's limit", agent: "codex", model: "gpt-5.4-codex-spark", limits: []flow.Limit{versioned, main}, unknown: true},
		{name: "Codex Spark with only main usage is unknown", agent: "codex", model: "gpt-5.3-codex-spark", limits: []flow.Limit{main}, unknown: true},
		{name: "Codex Spark ignores a full main bucket", agent: "codex", model: "gpt-5.3-codex-spark", limits: []flow.Limit{limit(model.ProviderCodex, "GPT-Spark", 10), mainFull}},
		{name: "agy Neon uses the Gemini group", agent: "agy", model: "gemini-4-neon", limits: agyLimits, reject: true},
		{name: "agy Orchestrator Neon uses its reported group", agent: "agy", model: "orchestrator-neon-high", limits: agyLimits, reject: true},
		{name: "agy model absent from the group description", agent: "agy", model: "gemini-custom", limits: agyLimits, unknown: true},
		{name: "agy Claude uses the Claude and GPT group", agent: "agy", model: "Claude Opus 5.5", limits: agyLimits},
		{name: "agy GPT uses the Claude and GPT group", agent: "agy", model: "gpt-5.6-sol", limits: agyLimits},
		{name: "agy preset without a known group", agent: "agy", model: "custom", limits: agyLimits, unknown: true},
		{name: "agy preset without a model", agent: "agy", limits: agyLimits, unknown: true},
		{name: "agy reported Opus", agent: "agy", model: "claude-opus-5-5", limits: reportedLimits, reject: true},
		{name: "agy reported Opus with effort", agent: "agy", model: "claude-opus-5-5-medium", limits: reportedLimits, reject: true},
		{name: "agy reported Sonnet", agent: "agy", model: "claude-sonnet-5-5", limits: reportedLimits, reject: true},
		{name: "agy reported Gemini", agent: "agy", model: "gemini-4-neon", limits: reportedLimits, reject: true},
		{name: "agy unlisted Gemini", agent: "agy", model: "gemini-3.8-flash", limits: reportedLimits, unknown: true},
		{name: "agy at threshold", agent: "agy", model: "gemini-4-neon", limits: atThreshold, threshold: 20, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preset := config.AgentPreset{Name: "Primary", Agent: tc.agent, Args: config.PresetArgs(tc.agent, tc.model, "", nil)}
			fallback := config.AgentPreset{Name: "Fallback", Agent: "claude"}
			settings := config.Settings{
				Fleet:   config.FleetSettings{Routing: config.RoutingAuto, LimitFallbackAt: tc.threshold},
				Presets: []config.AgentPreset{preset, fallback},
			}
			lane := config.LaneSettings{Name: "small", Preset: preset.Name, Fallbacks: []string{fallback.Name}}
			d, err := Select(settings, lane, RouteState{Now: now, Limits: tc.limits})
			if err != nil {
				t.Fatal(err)
			}
			if tc.reject {
				if d.Preset.Name != fallback.Name || len(d.Rejected) != 1 || d.Rejected[0].UsageUnknown {
					t.Fatalf("expected a rejection with known usage, got %+v", d)
				}
			} else if d.Preset.Name != preset.Name || d.UsageUnknown != tc.unknown || len(d.Rejected) != 0 {
				t.Fatalf("expected the primary preset with usage unknown %t, got %+v", tc.unknown, d)
			}
		})
	}
}

func TestSelectMissingOverride(t *testing.T) {
	s := config.Settings{Presets: []config.AgentPreset{{Name: "Opus", Agent: "claude"}}}
	d, err := Select(s, config.LaneSettings{Preset: "Opus"}, RouteState{Override: &Override{Preset: "removed"}})
	if err == nil || !strings.Contains(err.Error(), "removed") || d.Preset.Name != "" {
		t.Fatalf("decision %+v, error %v", d, err)
	}
}

func TestNextPreset(t *testing.T) {
	small := config.LaneSettings{Name: "small", Preset: "Quick", Fallbacks: []string{"Standard", "Deeper"}}
	big := config.LaneSettings{Name: "big", Preset: "Deep", Fallbacks: []string{"Last"}}
	for _, tc := range []struct {
		name, current, want string
		lane, big           config.LaneSettings
	}{
		{"first fallback", "Quick", "Standard", small, big},
		{"second fallback", "Standard", "Deeper", small, big},
		{"small to big", "Deeper", "Deep", small, big},
		{"legacy attempt", "", "Deep", small, big},
		{"manual outside list", "Manual", "Deep", small, big},
		{"missing big", "Deeper", "", small, config.LaneSettings{}},
		{"big fallback", "Deep", "Last", big, big},
		{"big is spent", "Last", "", big, big},
		{"manual big override", "Manual", "Deep", big, big},
		{"already on big preset", "Deep", "", small, big},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := NextPreset(tc.lane, tc.big, tc.current); got != tc.want {
				t.Errorf("NextPreset = %q, want %q", got, tc.want)
			}
		})
	}
}

// OverLimit is the reason auto routing would skip a preset, "" under the
// threshold.
func TestOverLimit(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	limits := []flow.Limit{{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Minutes: 10080, Used: 91, Resets: now.Add(time.Hour)}}}}
	astra := config.AgentPreset{Name: "Astra", Agent: "codex"}
	if got := OverLimit(limits, astra, 85, now); got != "Codex weekly at 91% (limit 85%)" {
		t.Errorf("over: %q", got)
	}
	if got := OverLimit(limits, astra, 95, now); got != "" {
		t.Errorf("under: %q", got)
	}
	if got := OverLimit(limits, config.AgentPreset{Name: "Fable", Agent: "claude"}, 85, now); got != "" {
		t.Errorf("unknown usage: %q", got)
	}
	// PresetUsage matches named Antigravity model limits and profiled limits.
	namedLimits := []flow.Limit{
		{Provider: model.ProviderAntigravity, Name: "Gemini", Seen: now, Windows: []flow.Window{{Minutes: 300, Used: 91, Resets: now.Add(time.Hour)}}},
		{Provider: model.ProviderClaude, Profile: "work", Seen: now, Windows: []flow.Window{{Minutes: 10080, Used: 64, Resets: now.Add(time.Hour)}}},
	}
	atlas := config.AgentPreset{Name: "Atlas", Agent: "agy", Args: []string{"--model", "gemini-2.5-pro"}}
	if peak, ok := PresetUsage(namedLimits, atlas, now); !ok || peak != 91 {
		t.Errorf("PresetUsage(Atlas) = %v, %v; want 91, true", peak, ok)
	}
	workClaude := config.AgentPreset{Name: "Work", Agent: "claude", Env: []string{"PITWALL_PROFILE=work"}}
	if peak, ok := PresetUsage(namedLimits, workClaude, now); !ok || peak != 64 {
		t.Errorf("PresetUsage(Work) = %v, %v; want 64, true", peak, ok)
	}
}
