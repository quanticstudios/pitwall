package timelog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	if len(out.Agents) != 0 {
		t.Fatalf("rows without agent should produce no agent outcomes: %+v", out.Agents)
	}
}

func TestReadOldAndNewAgentRows(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "timing.jsonl")
	oldLine := `{"v":3,"t":"2026-12-04T10:00:00Z","kind":"merged","repo":"/r","preset":"Sol","model_name":"sol","task":"old-1","attempt":1,"first_try":true}`
	if err := os.WriteFile(path, []byte(oldLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	l.Add(Event{T: now.Add(-time.Hour), Kind: Spawn, Repo: "/r", AgentName: "designer", Preset: "Deep", ModelName: "opus", Task: "t1", Attempt: 1})
	l.Add(Event{T: now.Add(-30 * time.Minute), Kind: PR, Repo: "/r", AgentName: "designer", Preset: "Deep", ModelName: "opus", Task: "t1", Attempt: 1, Start: now.Add(-time.Hour)})
	l.Add(Event{T: now, Kind: Merged, Repo: "/r", AgentName: "designer", Preset: "Deep", ModelName: "opus", Task: "t1", Attempt: 1, FirstTry: true})
	l.Close(time.Second)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"agent":"designer"`) {
		t.Fatalf("expected agent field in jsonl:\n%s", raw)
	}

	evs, err := Read(path, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 4 {
		t.Fatalf("got %d events, want 4", len(evs))
	}
	if evs[0].AgentName != "" || evs[0].Task != "old-1" {
		t.Fatalf("old row: %+v", evs[0])
	}
	for _, e := range evs[1:] {
		if e.AgentName != "designer" {
			t.Fatalf("new row missing agent: %+v", e)
		}
	}

	out, err := ReadFleetOutcomes(path, "/r", now)
	if err != nil {
		t.Fatal(err)
	}
	want := []AgentOutcome{{
		Agent:          "designer",
		Model:          "opus",
		Runs:           1,
		Merges:         1,
		FirstTryMerges: 1,
		FirstPRs:       1,
		MedianFirstPR:  30 * time.Minute,
	}}
	if !slices.Equal(out.Agents, want) {
		t.Fatalf("agents = %+v, want %+v", out.Agents, want)
	}
	if len(out.Presets) != 2 {
		t.Fatalf("presets = %+v, want 2 presets including old row", out.Presets)
	}
}

func TestAgentOutcomesAggregation(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	events := []Event{
		// Rows without agent are ignored.
		{V: 3, T: now, Kind: Merged, Task: "no-agent", ModelName: "opus", FirstTry: true},
		// Outside window is ignored.
		{V: 3, T: now.Add(-10 * 24 * time.Hour), Kind: Merged, AgentName: "designer", ModelName: "opus", Task: "too-old", FirstTry: true},

		// designer + opus: 2 runs, 1 merged (first try), 1 unmerged, median PR 30m (20m and 40m).
		{V: 3, T: now.Add(-2 * time.Hour), Kind: Spawn, AgentName: "designer", ModelName: "opus", Task: "d1", Tab: "w1", Attempt: 1},
		{V: 3, T: now.Add(-110 * time.Minute), Kind: Turn, AgentName: "designer", ModelName: "opus", Task: "d1", Tab: "w1", Attempt: 1, Start: now.Add(-2 * time.Hour), Ms: 600000},
		{V: 3, T: now.Add(-100 * time.Minute), Kind: PR, AgentName: "designer", ModelName: "opus", Task: "d1", Tab: "w1", Attempt: 1, Start: now.Add(-2 * time.Hour)},
		{V: 3, T: now.Add(-90 * time.Minute), Kind: Merged, AgentName: "designer", ModelName: "opus", Task: "d1", Tab: "w1", Attempt: 1, FirstTry: true},
		{V: 3, T: now.Add(-80 * time.Minute), Kind: Spawn, AgentName: "designer", ModelName: "opus", Task: "d2", Tab: "w2", Attempt: 1},
		{V: 3, T: now.Add(-40 * time.Minute), Kind: PR, AgentName: "designer", ModelName: "opus", Task: "d2", Tab: "w2", Attempt: 1, Start: now.Add(-80 * time.Minute)},
		{V: 3, T: now.Add(-35 * time.Minute), Kind: Checks, AgentName: "designer", ModelName: "opus", Task: "d2", Tab: "w2", Attempt: 1, CI: "fail", Head: "abc"},
		{V: 3, T: now.Add(-34 * time.Minute), Kind: Checks, AgentName: "designer", ModelName: "opus", Task: "d2", Tab: "w2", Attempt: 1, CI: "fail", Head: "abc"}, // duplicate head

		// engineer: attempt 1 on sol fails CI and respawns to attempt 2 on opus which merges (not first try).
		{V: 3, T: now.Add(-50 * time.Minute), Kind: Spawn, AgentName: "engineer", ModelName: "sol", Preset: "Sol", Task: "e1", Tab: "w3", Attempt: 1},
		{V: 3, T: now.Add(-45 * time.Minute), Kind: Checks, AgentName: "engineer", ModelName: "sol", Preset: "Sol", Task: "e1", Tab: "w3", Attempt: 1, CI: "fail", Head: "h1"},
		{V: 3, T: now.Add(-40 * time.Minute), Kind: Respawn, AgentName: "engineer", ModelName: "opus", Preset: "Opus", PrevModel: "sol", PrevPreset: "Sol", Task: "e1", Tab: "w3", Attempt: 2},
		{V: 3, T: now.Add(-25 * time.Minute), Kind: PR, AgentName: "engineer", ModelName: "opus", Preset: "Opus", Task: "e1", Tab: "w3", Attempt: 2, Start: now.Add(-40 * time.Minute)},
		{V: 3, T: now.Add(-10 * time.Minute), Kind: Merged, AgentName: "engineer", ModelName: "opus", Preset: "Opus", Task: "e1", Tab: "w3", Attempt: 2, FirstTry: false},
	}

	got := AgentOutcomes(events, now.Add(-7*24*time.Hour), now)
	want := []AgentOutcome{
		{Agent: "designer", Model: "opus", Runs: 2, Merges: 1, FirstTryMerges: 1, CIBounces: 1, FirstPRs: 2, MedianFirstPR: 30 * time.Minute},
		{Agent: "engineer", Model: "opus", Runs: 1, Merges: 1, FirstTryMerges: 0, FirstPRs: 1, MedianFirstPR: 15 * time.Minute},
		{Agent: "engineer", Model: "sol", Runs: 1, Merges: 0, CIBounces: 1, Respawns: 1},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("AgentOutcomes:\n got  %+v\n want %+v", got, want)
	}

	sum := Summarize(events, now.Add(-7*24*time.Hour), now, time.UTC)
	if !slices.Equal(sum.Agents, want) {
		t.Fatalf("Summarize.Agents:\n got  %+v\n want %+v", sum.Agents, want)
	}
}
