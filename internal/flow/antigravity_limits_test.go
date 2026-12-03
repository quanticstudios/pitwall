package flow

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

func TestAntigravityUsage(t *testing.T) {
	data, err := os.ReadFile("testdata/antigravity/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	got, ok := AntigravityUsage(data, now)
	if !ok {
		t.Fatal("AntigravityUsage = false, want true")
	}
	want := []Limit{
		{
			Provider:    model.ProviderAntigravity,
			Name:        "Gemini Models",
			Description: "Models within this group: Gemini 4 Neon, Gemini 4 Carbon, Gemini 4 Hydrogen",
			Seen:        now,
			Windows: []Window{
				{Minutes: 300, Used: 25, Resets: time.Date(2026, 10, 5, 15, 0, 0, 0, time.UTC)},
				{Minutes: 10080, Used: 40, Resets: time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)},
			},
		},
		{
			Provider:    model.ProviderAntigravity,
			Name:        "Claude and GPT models",
			Description: "Models within this group: Claude Opus 5.5, Claude Sonnet 5.5",
			Seen:        now,
			Windows: []Window{
				{Minutes: 300, Used: 0},
				{Minutes: 10080, Used: 0},
			},
		},
	}
	if !equalLimits(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}

	// Non-SUCCESS status, invalid JSON, and empty groups return false.
	for _, bad := range []string{
		`not json`,
		`{"status":"ERROR","command":{"data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":0.5}]}]}}}`,
		`{"status":"SUCCESS","command":{"data":{"groups":[]}}}`,
	} {
		if _, ok := AntigravityUsage([]byte(bad), now); ok {
			t.Errorf("AntigravityUsage(%s) = true, want false", bad)
		}
	}
}

func TestAntigravityLimitsCacheAndFallback(t *testing.T) {
	fixture, err := os.ReadFile("testdata/antigravity/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	updated := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.5,"reset_time":"2026-10-05T15:00:00Z"}]}]}}}`)

	// Missing agy on PATH never invokes run and returns nil.
	missing := AntigravityLimits{
		lookPath: func(string) (string, error) { return "", errors.New("not found") },
		run: func(context.Context, string) ([]byte, error) {
			t.Fatal("run called when agy is not on PATH")
			return nil, nil
		},
	}
	if got := missing.Read(context.Background(), false); len(got) != 0 {
		t.Fatalf("missing PATH got %+v, want empty", got)
	}

	clock := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	calls := 0
	var nextOut []byte
	var nextErr error
	var a AntigravityLimits
	a = AntigravityLimits{
		lookPath: func(string) (string, error) { return "/usr/bin/agy", nil },
		now:      func() time.Time { return clock },
		timeout:  3 * time.Second,
		run: func(ctx context.Context, bin string) ([]byte, error) {
			calls++
			if _, ok := ctx.Deadline(); !ok {
				t.Error("run called without a timeout deadline")
			}
			// Verify the subprocess never runs while holding a.mu.
			if !a.mu.TryLock() {
				t.Error("a.mu is held during subprocess execution")
			} else {
				a.mu.Unlock()
			}
			return nextOut, nextErr
		},
	}

	// First read runs agy and returns parsed groups.
	nextOut = fixture
	got := a.Read(context.Background(), false)
	if calls != 1 || len(got) != 2 || !near(got[0].Windows[0].Used, 25) {
		t.Fatalf("first read: calls=%d got=%+v", calls, got)
	}

	// Within 5 minutes with force=false: returns cache without running agy.
	clock = clock.Add(2 * time.Minute)
	got = a.Read(context.Background(), false)
	if calls != 1 || len(got) != 2 {
		t.Fatalf("cached read: calls=%d got=%+v", calls, got)
	}

	// Within 5 minutes with force=true (Settings > Usage open): runs agy.
	nextOut = updated
	got = a.Read(context.Background(), true)
	if calls != 2 || len(got) != 1 || !near(got[0].Windows[0].Used, 50) {
		t.Fatalf("forced read: calls=%d got=%+v", calls, got)
	}

	// After 5 minutes when agy fails: keeps last good result.
	clock = clock.Add(6 * time.Minute)
	nextOut, nextErr = nil, errors.New("network timeout")
	got = a.Read(context.Background(), false)
	if calls != 3 || len(got) != 1 || !near(got[0].Windows[0].Used, 50) {
		t.Fatalf("failed read should keep last good: calls=%d got=%+v", calls, got)
	}

	// Concurrent Read while inFlight does not launch a second subprocess.
	started := make(chan struct{})
	release := make(chan struct{})
	clock = clock.Add(6 * time.Minute)
	a.run = func(ctx context.Context, bin string) ([]byte, error) {
		calls++
		close(started)
		<-release
		return fixture, nil
	}
	done := make(chan []Limit, 1)
	go func() { done <- a.Read(context.Background(), false) }()
	<-started
	if c := a.Read(context.Background(), true); len(c) != 1 || calls != 4 {
		t.Fatalf("in-flight read launched duplicate or dropped cache: calls=%d got=%+v", calls, c)
	}
	close(release)
	if res := <-done; len(res) != 2 {
		t.Fatalf("finished concurrent read = %+v", res)
	}
}
