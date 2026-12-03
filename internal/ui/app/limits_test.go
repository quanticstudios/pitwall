package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

// TestLimitNotice: a window reaching 90% shows one notice, later reads of
// the same window cycle, its reset time drifting a second, show no other,
// and the notice goes when the window resets; the next cycle notifies
// again.
func TestLimitNotice(t *testing.T) {
	now := time.Date(2026, 10, 9, 14, 0, 0, 0, time.Local)
	resets := time.Date(2026, 10, 9, 16, 40, 0, 0, time.Local)
	read := func(used float64, resets time.Time) []flow.Limit {
		return []flow.Limit{{Provider: model.ProviderClaude, Seen: now, Windows: []flow.Window{
			{Minutes: 300, Used: used, Resets: resets},
			{Minutes: 10080, Used: 30, Resets: resets.Add(72 * time.Hour)},
		}}}
	}
	var lw limitWatch
	lw.set(read(85, resets), now)
	if lw.shown() != "" {
		t.Fatalf("notice at 85%%: %q", lw.shown())
	}
	lw.set(read(91.2, resets), now)
	if want := "Claude 5-hour window at 91%, resets 16:40"; lw.shown() != want {
		t.Fatalf("got %q, want %q", lw.shown(), want)
	}
	lw.notice = "" // dismissed
	lw.set(read(96, resets.Add(time.Second)), now.Add(time.Minute))
	if lw.shown() != "" {
		t.Fatalf("the same window notified again: %q", lw.shown())
	}
	lw.notice = "x"
	lw.key = limitKey(read(0, resets)[0], read(0, resets)[0].Windows[0])
	lw.set(read(96, resets), resets.Add(time.Minute))
	if lw.shown() != "" {
		t.Fatalf("the notice outlived the reset: %q", lw.shown())
	}
	next := resets.Add(5 * time.Hour)
	lw.set(read(90, next), resets.Add(4*time.Hour))
	if lw.shown() == "" {
		t.Fatal("the next cycle did not notify")
	}
}

func TestLimitWatchRefreshCoalesces(t *testing.T) {
	var lw limitWatch
	lw.refresh()
	lw.refresh() // must not block when already queued
	select {
	case <-lw.pokeChan():
	default:
		t.Fatal("refresh did not signal poke channel")
	}
	select {
	case <-lw.pokeChan():
		t.Fatal("poke channel should coalesce multiple refreshes")
	default:
	}
}

func TestLimitWatchRetriesRefreshAfterFailedRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake agy uses a shell script")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AGY_TEST_DIR", dir)
	script := `#!/bin/sh
if [ ! -e "$AGY_TEST_DIR/started" ]; then
    touch "$AGY_TEST_DIR/started"
    while [ ! -e "$AGY_TEST_DIR/release" ]; do sleep 0.01; done
    exit 1
fi
printf '%s\n' '{"command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.75}]}]}}}'
`
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var lw limitWatch
	stop, done := make(chan struct{}), make(chan struct{})
	updated := make(chan struct{}, 1)
	go func() {
		defer close(done)
		lw.watch(stop, func() {
			select {
			case updated <- struct{}{}:
			default:
			}
		})
	}()
	defer func() {
		close(stop)
		<-done
	}()
	deadline := time.After(3 * time.Second)
	for {
		_, err := os.Stat(filepath.Join(dir, "started"))
		if !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("background agy read did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	lw.refresh()
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for {
		for _, l := range lw.get() {
			if l.Provider == model.ProviderAntigravity && l.Name == "Gemini Models" {
				return
			}
		}
		select {
		case <-deadline:
			t.Fatal("queued refresh did not retry the failed agy read")
		case <-updated:
		}
	}
}
