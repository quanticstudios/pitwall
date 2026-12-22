package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// [fleet] resolves its lanes against the presets, reports a lane naming
// none and a bad escalate, and puts the contract before a brief.
func TestFleet(t *testing.T) {
	dir := t.TempDir()
	contract := filepath.Join(dir, "contract.md")
	os.WriteFile(contract, []byte("Commit on the branch.\n"), 0o644)
	p := write(t, dir, "config.toml", `[[agents.preset]]
name = "Quick"
agent = "claude"

[fleet]
enabled = true
contract = "`+filepath.ToSlash(contract)+`"
escalate = "loud"

[fleet.small]
preset = "Quick"
timebox = 15
host = " box "

[fleet.big]
preset = "Missing"
timebox = 2000
`)
	s, probs := LoadFile(p)
	f := s.Fleet
	if !f.On || f.Escalate != "parent" || f.Nudge != DefaultNudge {
		t.Errorf("fleet %+v", f)
	}
	if f.Routing != RoutingStatic || f.LimitFallbackAt != 85 || len(f.Concurrency) != 0 {
		t.Errorf("legacy routing defaults: %+v", f)
	}
	if l, ok := f.Lane("small"); !ok || l.Preset != "Quick" || l.Timebox != 15*time.Minute || l.Host != "box" {
		t.Errorf("small %+v %v", l, ok)
	}
	if big := f.Lanes[2]; big.Preset != "" || !slices.Equal(big.Listed, []string{"Missing"}) {
		t.Errorf("big lists %q for the editor, routes %q", big.Listed, big.Preset)
	}
	if _, ok := f.Lane("big"); ok || f.Timebox("big") != 2*time.Hour || f.Timebox("normal") != time.Hour {
		t.Errorf("big should be off at its default timebox: %+v", f.Lanes)
	}
	var got []string
	for _, pr := range probs {
		got = append(got, pr.Msg)
	}
	for _, want := range []string{`fleet.escalate: "loud" is not parent`, `fleet.big.preset: no [[agents.preset]] named "Missing"`, "fleet.big.timebox: 2000"} {
		if !strings.Contains(strings.Join(got, "\n"), want) {
			t.Errorf("problems %q lack %q", got, want)
		}
	}
	if b, err := f.Brief("Fix the login."); err != nil || b != "Commit on the branch.\n\nFix the login." {
		t.Errorf("brief %q %v", b, err)
	}
	f.Contract = ""
	if b, _ := f.Brief("Fix the login."); b != "Fix the login." {
		t.Errorf("brief without a contract %q", b)
	}
	f.On = false
	if _, ok := f.Lane("small"); ok {
		t.Error("a lane with fleet mode off")
	}
}

func TestFleetRoutingExample(t *testing.T) {
	doc, err := os.ReadFile("../../docs/usage.md")
	if err != nil {
		t.Fatal(err)
	}
	_, fleet, found := strings.Cut(strings.ReplaceAll(string(doc), "\r\n", "\n"), "### Fleet mode\n")
	_, block, opened := strings.Cut(fleet, "```toml\n")
	toml, _, closed := strings.Cut(block, "\n```")
	if !found || !opened || !closed {
		t.Fatal("fleet mode TOML example is missing")
	}
	s, probs := LoadFile(write(t, t.TempDir(), "config.toml", toml))
	if len(probs) != 0 {
		t.Fatalf("example: %v", probs)
	}
	if l, ok := s.Fleet.Lane("small"); !ok || l.Preset != "Quick" || !slices.Equal(l.Fallbacks, []string{"Standard", "Deep"}) {
		t.Errorf("small lane: %+v, enabled %t", l, ok)
	}
	want := map[model.Provider]int{model.ProviderClaude: 3, model.ProviderCodex: 4, model.ProviderAntigravity: 2}
	if s.Fleet.Routing != RoutingStatic || s.Fleet.LimitFallbackAt != 85 || !maps.Equal(s.Fleet.Concurrency, want) {
		t.Errorf("example routing: %+v", s.Fleet)
	}
}

func TestFleetRoutingValidation(t *testing.T) {
	const presets = `[[agents.preset]]
name = "Quick"
agent = "codex"

[[agents.preset]]
name = "Deep"
agent = "claude"

[fleet]
enabled = true
`
	for _, tc := range []struct {
		name, cfg, wantProblem string
		wantRouting            string
		wantLimit              float64
	}{
		{"auto and minimum", "routing = \"auto\"\nlimit_fallback_at = 1", "", RoutingAuto, 1},
		{"maximum", "limit_fallback_at = 100", "", RoutingStatic, 100},
		{"invalid routing", "routing = \"dynamic\"", "fleet.routing:", RoutingStatic, 85},
		{"empty routing", "routing = \"\"", "fleet.routing:", RoutingStatic, 85},
		{"below minimum", "limit_fallback_at = 0", "fleet.limit_fallback_at:", RoutingStatic, 85},
		{"above maximum", "limit_fallback_at = 101", "fleet.limit_fallback_at:", RoutingStatic, 85},
		{"negative cap", "[fleet.concurrency]\npi = -1", "fleet.concurrency.pi:", RoutingStatic, 85},
		{"fractional cap", "[fleet.concurrency]\ngemini = 1.5", "fleet.concurrency.gemini:", RoutingStatic, 85},
		{"unknown cap", "[fleet.concurrency]\nother = 1", "fleet.concurrency.other:", RoutingStatic, 85},
		{"zero cap", "[fleet.concurrency]\nopencode = 0", "", RoutingStatic, 85},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, probs := LoadFile(write(t, t.TempDir(), "config.toml", presets+tc.cfg+"\n"))
			if tc.wantProblem == "" && len(probs) != 0 ||
				tc.wantProblem != "" && (len(probs) != 1 || !strings.HasPrefix(probs[0].Msg, tc.wantProblem)) {
				t.Errorf("problems %v, want %q", probs, tc.wantProblem)
			}
			if f := s.Fleet; f.Routing != tc.wantRouting || f.LimitFallbackAt != tc.wantLimit || len(f.Concurrency) != 0 {
				t.Errorf("routing: %+v", f)
			}
		})
	}
	s, probs := LoadFile(write(t, t.TempDir(), "config.toml", presets+`
[fleet.small]
preset = "Quick"
fallbacks = [" Deep ", "Missing", "Deep", "Quick"]

[fleet.normal]
fallbacks = ["Quick"]
`))
	if len(probs) != 3 {
		t.Fatalf("fallbacks: %v", probs)
	}
	for i, name := range []string{"Missing", "Deep", "Quick"} {
		if p := probs[i]; !strings.HasPrefix(p.Msg, "fleet.small.fallbacks:") || !strings.Contains(p.Msg, name) {
			t.Errorf("fallback error %d: %v", i, p)
		}
	}
	if l, ok := s.Fleet.Lane("small"); !ok || !slices.Equal(l.Fallbacks, []string{"Deep"}) {
		t.Errorf("small lane: %+v, enabled %t", l, ok)
	}
	if _, ok := s.Fleet.Lane("normal"); ok {
		t.Error("fallbacks turned on a lane without a primary preset")
	}
}

// [fleet] conflict_exclude is CHANGELOG.md until set, [] excludes nothing,
// and a bad glob is reported and dropped.
func TestFleetConflictExclude(t *testing.T) {
	for _, c := range []struct {
		name, toml string
		out, in    []string
		problem    string
	}{
		{"default", "", []string{"CHANGELOG.md", "apps/web/CHANGELOG.md"}, []string{"proto.go", "changelog.md"}, ""},
		{"empty", "conflict_exclude = []", nil, []string{"CHANGELOG.md"}, ""},
		{"globs", `conflict_exclude = ["docs/*.md", "*.lock", "["]`, []string{"docs/a.md", "x/y/bun.lock"},
			[]string{"CHANGELOG.md", "docs/x/a.md", "sub/docs/a.md"}, `fleet.conflict_exclude: "[" is not a glob`},
	} {
		s, probs := LoadFile(write(t, t.TempDir(), "config.toml", "[fleet]\n"+c.toml+"\n"))
		if c.problem == "" && len(probs) != 0 || c.problem != "" && (len(probs) != 1 || !strings.Contains(probs[0].Msg, c.problem)) {
			t.Errorf("%s: problems %v, want %q", c.name, probs, c.problem)
		}
		for want, files := range map[bool][]string{true: c.out, false: c.in} {
			for _, f := range files {
				if s.Fleet.ExcludesConflict(f) != want {
					t.Errorf("%s: ExcludesConflict(%q) = %v", c.name, f, !want)
				}
			}
		}
	}
}
