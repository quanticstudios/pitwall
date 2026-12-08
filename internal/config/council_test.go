package config

import (
	"slices"
	"strings"
	"testing"
)

const councilPresets = `[[agents.preset]]
name = "Fable"
agent = "claude"

[[agents.preset]]
name = "Astra"
agent = "codex"

[[agents.preset]]
name = "Neon"
agent = "agy"
`

// [council] resolves its seats against the presets, defaults the chair
// to the first seat and fills the defaults.
func TestCouncil(t *testing.T) {
	p := write(t, t.TempDir(), "config.toml", councilPresets+`
[council]
seats = ["Fable", "Astra", "Neon"]
`)
	s, probs := LoadFile(p)
	c := s.Council
	if len(probs) != 0 {
		t.Errorf("problems %v", probs)
	}
	if !slices.Equal(c.Seats, []string{"Fable", "Astra", "Neon"}) || c.Chair != "Fable" || c.Rounds != 2 || !c.SendVerdict || c.SitOutAt != 85 {
		t.Errorf("council %+v", c)
	}

	s, _ = LoadFile(write(t, t.TempDir(), "config.toml", ""))
	if len(s.Council.Seats) != 0 || s.Council.Rounds != 2 || !s.Council.SendVerdict || s.Council.SitOutAt != 85 {
		t.Errorf("no [council]: %+v", s.Council)
	}
}

// Every bad [council] key is a problem, and the rest still resolves.
func TestCouncilValidation(t *testing.T) {
	for _, tc := range []struct {
		name, toml string
		want       string
		check      func(CouncilSettings) bool
	}{
		{"unknown seat", `seats = ["Fable", "Missing", "Astra"]`, `council.seats: no [[agents.preset]] named "Missing"`,
			func(c CouncilSettings) bool { return slices.Equal(c.Seats, []string{"Fable", "Astra"}) }},
		{"twice", `seats = ["Fable", "Fable", "Astra"]`, `council.seats: preset "Fable" is listed twice`,
			func(c CouncilSettings) bool { return slices.Equal(c.Seats, []string{"Fable", "Astra"}) }},
		{"one seat", `seats = ["Fable"]`, "council.seats: 1 seat; a council takes 2 to 5",
			func(c CouncilSettings) bool { return len(c.Seats) == 1 }},
		{"six seats", `seats = ["Fable", "Astra", "Neon", "A", "B", "C"]`, "council.seats: 6 seats; a council takes 2 to 5",
			func(c CouncilSettings) bool { return len(c.Seats) == 5 }},
		{"chair no seat", "seats = [\"Fable\", \"Astra\"]\nchair = \"Neon\"", `council.chair: "Neon" is no seat; using Fable`,
			func(c CouncilSettings) bool { return c.Chair == "Fable" }},
		{"rounds", "seats = [\"Fable\", \"Astra\"]\nrounds = 3", "council.rounds: 3 is not 1 or 2",
			func(c CouncilSettings) bool { return c.Rounds == 2 }},
		{"sit out", "seats = [\"Fable\", \"Astra\"]\nsit_out_at = 120", "council.sit_out_at: 120 is not a percent from 0 to 100",
			func(c CouncilSettings) bool { return c.SitOutAt == 85 }},
		{"good", "seats = [\"Fable\", \"Astra\"]\nchair = \"Astra\"\nrounds = 1\nsend_verdict = false\nsit_out_at = 0", "",
			func(c CouncilSettings) bool {
				return c.Chair == "Astra" && c.Rounds == 1 && !c.SendVerdict && c.SitOutAt == 0
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toml := councilPresets
			for _, n := range []string{"A", "B", "C"} {
				toml += "\n[[agents.preset]]\nname = \"" + n + "\"\nagent = \"claude\"\n"
			}
			s, probs := LoadFile(write(t, t.TempDir(), "config.toml", toml+"\n[council]\n"+tc.toml+"\n"))
			var got []string
			for _, pr := range probs {
				got = append(got, pr.Msg)
			}
			if tc.want == "" && len(got) != 0 || tc.want != "" && !strings.Contains(strings.Join(got, "\n"), tc.want) {
				t.Errorf("problems %q, want %q", got, tc.want)
			}
			if !tc.check(s.Council) {
				t.Errorf("council %+v", s.Council)
			}
		})
	}
}
