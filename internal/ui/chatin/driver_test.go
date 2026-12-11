package chatin

import "testing"

func TestDriverLabel(t *testing.T) {
	for _, tc := range []struct{ id, effort, want string }{
		{"gpt-6-2-sol", "high", "Sol high"},
		{"gpt-6-2-sol", "xhigh", "Sol xhigh"},
		{"gpt-6-luna", "low", "Luna low"},
		{"claude-opus-5-5", "medium", "Opus medium"},
		{"claude-opus-5-5[1m]", "High", "Opus high"},
		{"opus", "high", "Opus high"},
		{"gemini-4-neon", "high", "Neon high"},
		{"gemini-3.8-flash", "low", "Flash low"},
		{"claude-sonnet-5-5", "", "Sonnet 5.5"},
		{"claude-sonnet-5-5[1m]", "", "Sonnet 5.5"},
		{"gpt-6", "high", "GPT-6 high"},
		{"some-local-model", "high", "some-local-model high"},
		{"", "high", ""},
	} {
		if got := DriverLabel(tc.id, tc.effort); got != tc.want {
			t.Errorf("DriverLabel(%q, %q) = %q, want %q", tc.id, tc.effort, got, tc.want)
		}
	}
}

func TestShortModel(t *testing.T) {
	for _, tc := range []struct{ id, want string }{
		{"gemini-4-neon", "Neon"},
		{"claude-opus-5-5[1m]", "Opus"},
		{"gpt-6-2-sol", "Sol"},
		{"", ""},
		{"[1m]", ""}, // only the 1M mark
		{"claude-", ModelName("claude-")},
	} {
		if got := ShortModel(tc.id); got != tc.want {
			t.Errorf("ShortModel(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
	// Roster short IDs stay unchanged in the shared composer/ledger formatter;
	// Crew resolves roster labels locally.
	for _, id := range []string{"neon", "sol", "astra"} {
		if got := ModelName(id); got != id {
			t.Errorf("ModelName(%q) = %q, want %q", id, got, id)
		}
	}
}
