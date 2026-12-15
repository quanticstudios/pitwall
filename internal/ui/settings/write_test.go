package settings

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/input"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestPageEnqueueOffUIAndErrorSurfacing verifies that when Page.Enqueue is
// wired, config edits do not execute synchronously during Layout or event
// handling, wake the window via Invalidate when done, and surface both
// success (Saved) and failure (p.err / pr.err / im.err) on the UI goroutine.
func TestPageEnqueueOffUIAndErrorSurfacing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[[agents.preset]]\nname = \"Quick\"\nagent = \"claude\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	type queued struct {
		fn   func() error
		done func(error)
	}
	var jobs []queued
	var inv atomic.Int32
	var p Page
	p.Enqueue = func(fn func() error, done func(error)) {
		jobs = append(jobs, queued{fn: fn, done: done})
	}
	p.Invalidate = func() { inv.Add(1) }
	p.Show(path)
	p.s, _ = config.LoadFile(path)
	p.th = theme.Dark()
	p.tm.path, p.er.path = filepath.Join(dir, "timing.jsonl"), filepath.Join(dir, "errors.jsonl")
	t.Cleanup(func() { waitStatsReads(t, &p) })

	var r input.Router
	var ops op.Ops
	frame := func() Result {
		ops.Reset()
		gtx := gl.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1000, 900)),
			Now:         time.Now(),
		}
		res := p.Layout(gtx, p.th, p.s, nil)
		r.Frame(&ops)
		return res
	}
	runOne := func() {
		t.Helper()
		if len(jobs) == 0 {
			t.Fatal("expected a queued config write")
		}
		j := jobs[0]
		jobs = jobs[1:]
		err := j.fn()
		if j.done != nil {
			j.done(err)
		}
	}

	// 1. Toggle in Layout queues write without modifying disk synchronously.
	p.btn("appearance.follow_system").Click()
	if res := frame(); res != None {
		t.Fatalf("frame with queued save returned %v, want None", res)
	}
	if len(jobs) != 1 {
		t.Fatalf("queued jobs = %d, want 1", len(jobs))
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "follow_system") {
		t.Fatalf("config.toml written synchronously during Layout:\n%s", raw)
	}

	// Running the job off-frame invalidates and delivers Saved on the next frame.
	beforeInv := inv.Load()
	runOne()
	if inv.Load() <= beforeInv {
		t.Fatal("Invalidate not called after background write completed")
	}
	if res := frame(); res != Saved || p.err != "" {
		t.Fatalf("next frame after write: res=%v err=%q, want Saved and empty err", res, p.err)
	}
	if s, _ := config.LoadFile(path); !s.FollowSystem {
		t.Fatal("follow_system not written after queued job ran")
	}

	// 2. excludeTab, saveLane, savePreset, deletePreset, runThemeImport all queue without sync I/O.
	p.excludeTab("watcher")
	p.saveLane("fleet.small", []string{"Quick"})
	p.editPreset(&p.s.Presets[0])
	p.pr.name.SetText("Fast")
	p.savePreset()
	if len(jobs) != 3 {
		t.Fatalf("queued jobs after excludeTab+saveLane+savePreset = %d, want 3", len(jobs))
	}
	if !p.pr.open {
		t.Fatal("preset editor closed before background savePreset completed")
	}
	for len(jobs) > 0 {
		runOne()
	}
	if res := frame(); res != Saved || p.err != "" || p.pr.open {
		t.Fatalf("after running 3 queued jobs: res=%v err=%q pr.open=%v", res, p.err, p.pr.open)
	}
	s, probs := config.LoadFile(path)
	if len(probs) != 0 || len(s.Presets) != 1 || s.Presets[0].Name != "Fast" || s.Fleet.Lanes[0].Preset != "Fast" {
		t.Fatalf("after queued writes: presets=%+v lanes=%+v probs=%v", s.Presets, s.Fleet.Lanes, probs)
	}

	// 3. Write failure surfaces on p.err, p.pr.err, and p.im.err without blocking.
	p.s.Path = dir // directory path causes config writes to fail
	p.saveValue("sidebar", "view", config.Quote("inbox"))
	p.editPreset(&s.Presets[0])
	p.deletePreset()
	p.runThemeImport(filepath.Join(dir, "missing.ghostty"))
	if len(jobs) != 3 {
		t.Fatalf("queued error jobs = %d, want 3", len(jobs))
	}
	for len(jobs) > 0 {
		runOne()
	}
	if res := frame(); res != None {
		t.Fatalf("frame after failed writes returned %v, want None", res)
	}
	if p.err == "" {
		t.Fatal("expected p.err to be set after failed save")
	}
	if !p.pr.open || p.pr.err == "" {
		t.Fatalf("expected preset editor to stay open with error, open=%v err=%q", p.pr.open, p.pr.err)
	}
	if p.im.err == "" {
		t.Fatal("expected p.im.err to be set after failed theme import")
	}
}
