package timelog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFleetOutcomesRotationCoverage(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	old := now.Add(-20 * 24 * time.Hour)
	path := filepath.Join(t.TempDir(), "timing.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	l.Close(time.Second)
	write := func(path string, events ...Event) {
		t.Helper()
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			if err := json.NewEncoder(f).Encode(e); err != nil {
				f.Close()
				t.Fatal(err)
			}
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	const repo = "/projects/repo"
	olderFormat := Event{V: 2, T: now.Add(-40 * 24 * time.Hour), Kind: Turn}
	ci := Event{V: 3, T: old, Kind: Checks, Task: "t", Tab: "w", Repo: repo, Preset: "Sol", CI: "fail", Head: "h1"}
	first := func(minutes int) Event {
		return Event{V: 3, T: now, Kind: PR, Task: "t", Repo: repo, Preset: "Sol", Start: now.Add(-time.Duration(minutes) * time.Minute)}
	}
	write(path+".1", olderFormat, ci, first(10))
	write(path, ci, first(20),
		Event{V: 3, T: now, Kind: Respawn, Task: "t", Repo: repo, Preset: "Opus", PrevPreset: "Sol"},
		Event{V: 3, T: now, Kind: Merged, Task: "another", Repo: repo, Preset: "Sol", FirstTry: true},
		Event{V: 3, T: now, Kind: Merged, Task: "outside", Repo: repo + "-other", Preset: "Opus", FirstTry: true})
	out, err := l.FleetOutcomes(repo, now)
	if err != nil {
		t.Fatal(err)
	}
	want := PresetOutcome{Preset: "Sol", FirstTryMerges: 1, CIBounces: 1, Respawns: 1, FirstPRs: 2, MedianFirstPR: 15 * time.Minute}
	if !out.Partial || !out.ObservedFrom.Equal(old) || len(out.Presets) != 1 || out.Presets[0] != want {
		t.Fatalf("partial coverage: %+v", out)
	}
	start := now.Add(-31 * 24 * time.Hour)
	write(path+".1", Event{V: 3, T: start, Kind: Turn}, ci, first(10))
	out, err = l.FleetOutcomes(repo, now)
	if err != nil || out.Partial || !out.ObservedFrom.Equal(start) || len(out.Presets) != 1 || out.Presets[0] != want {
		t.Fatalf("full coverage: %+v, %v", out, err)
	}
}
