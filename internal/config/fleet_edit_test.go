package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFleetPresetTOMLForms(t *testing.T) {
	for _, tc := range []struct{ name, fleet, untouched string }{
		{"table", "[fleet.small]\npreset = 'Old'\ntimebox = 41 # keep\n", "timebox = 41 # keep"},
		{"quoted table", `["fl\u0065et".'small']` + "\n'preset' = 'Old'\ntimebox = 41\n", "timebox = 41"},
		{"dotted at root", "fleet.small.preset = 'Old'\nfleet.small.timebox = 41\n", "fleet.small.timebox = 41"},
		{"dotted in fleet", "[fleet]\n'small'.preset = 'Old'\nsmall.timebox = 41\n", "small.timebox = 41"},
		{"inline lane", "[fleet]\nsmall = { preset = 'Old', timebox = 41 } # keep\n", "timebox = 41 } # keep"},
		{"nested inline lane", "fleet = { small = { timebox = 41, preset = 'Old' } }\n", "timebox = 41"},
		{"inline dotted lane", "fleet = { small.preset = 'Old', small.timebox = 41 }\n", "small.timebox = 41"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const presets = "[[agents.preset]]\nname = 'Old'\nagent = 'claude'\n\n[[agents.preset]]\nname = 'Next'\nagent = 'claude'\n"
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tc.fleet+"\n"+presets), 0o600); err != nil {
				t.Fatal(err)
			}
			check := func(want ...string) {
				t.Helper()
				s, problems := LoadFile(path)
				if l := s.Fleet.Lanes[0]; !slices.Equal(l.Listed, want) || len(problems) != 0 {
					t.Fatalf("lane %q, want %q, problems %v", l.Listed, want, problems)
				}
				b, err := os.ReadFile(path)
				if err != nil || !strings.Contains(string(b), tc.untouched) {
					t.Fatalf("read config %v, want %q in:\n%s", err, tc.untouched, b)
				}
			}
			if err := SetFleetLanePresets(path, "small", []string{"Old", "Next"}); err != nil {
				t.Fatal(err)
			}
			check("Old", "Next")
			if _, err := SetFleetPreset(path, "Old", &AgentPreset{Name: "New", Agent: "claude"}); err != nil {
				t.Fatal(err)
			}
			check("New", "Next")
			if _, err := SetFleetPreset(path, "New", nil); err != nil {
				t.Fatal(err)
			}
			check("Next")
			if off, err := SetFleetPreset(path, "Next", nil); err != nil || !slices.Equal(off, []string{"small"}) {
				t.Fatalf("lanes off %v, error %v", off, err)
			}
			check()
		})
	}
}
