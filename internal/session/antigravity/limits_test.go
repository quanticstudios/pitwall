package antigravity

import (
	"os"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
)

// TestLimitLines: agy 1.6.1's `agy usage --json`, read by flow, as its
// /usage dialog showed it at the time: each quota group, its models, and
// each limit's remaining share and when it refreshes.
func TestLimitLines(t *testing.T) {
	data, err := os.ReadFile("testdata/usage-1.6.1.json")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 17, 49, 30, 0, time.UTC)
	ls, ok := flow.AntigravityUsage(data, at)
	if !ok {
		t.Fatal("no limits")
	}
	want := `Gemini Models
Models within this group: Gemini Neon, Gemini Carbon, Gemini Helium, Gemini Hydrogen, Orchestrator (Neon), Orchestrator (Carbon)
Weekly Limit Remaining: 99.74% · refreshes in 6d 23h 31m
Five Hour Limit Remaining: 98.28% · refreshes in 4h 9m

Claude and GPT models
Models within this group: Claude Opus 5.5, Claude Sonnet 5.5
Weekly Limit Remaining: 100.00% · quota available
Five Hour Limit Remaining: 100.00% · quota available`
	if got := LimitLines(ls, at); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := LimitLines(nil, at); got != "" {
		t.Fatalf("no limits: %q", got)
	}
}
