package codex

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

// TestLimitLines: the limits in a Codex 0.179 rollout's token_count, read by
// flow's scanner, as that Codex's /status showed them at the time:
// "Weekly limit: [bar] 99% left (resets 11:03 PM on 26 Dec)".
func TestLimitLines(t *testing.T) {
	defer func(l *time.Location) { time.Local = l }(time.Local)
	time.Local = time.FixedZone("CET", 3600)
	data, err := os.ReadFile("testdata/status-limits-0.179.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rollout-a.jsonl"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	var s flow.Scanner
	at := time.Date(2026, 12, 20, 18, 52, 0, 0, time.Local)
	s.Scan([]flow.Source{{Provider: model.ProviderCodex, Dir: dir}}, at.Add(-24*time.Hour))
	if got, want := LimitLines(s.Limits(t.TempDir()), at), "Weekly limit: 99% left (resets 11:03 PM on 26 Dec)"; got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}

	// A 5h window that resets today shows the time alone, a named limit
	// its name, and a window past its reset is unused.
	ls := []flow.Limit{
		{Provider: model.ProviderCodex, Windows: []flow.Window{
			{Minutes: 300, Used: 23, Resets: time.Date(2026, 12, 20, 21, 5, 0, 0, time.Local)},
			{Minutes: 10080, Used: 40, Resets: at.Add(-time.Minute)},
		}},
		{Provider: model.ProviderCodex, ID: "codex_spark", Name: "GPT-Spark", Windows: []flow.Window{{Minutes: 300, Used: 3}}},
	}
	want := "5h limit: 77% left (resets 9:05 PM)\nWeekly limit: 100% left\nGPT-Spark 5h limit: 97% left"
	if got := LimitLines(ls, at); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := LimitLines(nil, at); got != "" {
		t.Fatalf("no limits: %q", got)
	}
}
