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

type queuedJob struct {
	fn   func() error
	done func(error)
}

type testQueuedPage struct {
	t    *testing.T
	dir  string
	path string
	p    Page
	jobs []queuedJob
	inv  atomic.Int32
	r    input.Router
	ops  op.Ops
}

func newQueuedPage(t *testing.T, initial string) *testQueuedPage {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	tp := &testQueuedPage{t: t, dir: dir, path: path}
	tp.p.Enqueue = func(fn func() error, done func(error)) {
		tp.jobs = append(tp.jobs, queuedJob{fn: fn, done: done})
	}
	tp.p.Invalidate = func() { tp.inv.Add(1) }
	tp.p.Show(path)
	tp.p.s, _ = config.LoadFile(path)
	tp.p.th = theme.Dark()
	tp.p.tm.path, tp.p.er.path = filepath.Join(dir, "timing.jsonl"), filepath.Join(dir, "errors.jsonl")
	t.Cleanup(func() { waitStatsReads(t, &tp.p) })
	return tp
}

func (tp *testQueuedPage) frame(height int) Result {
	tp.ops.Reset()
	gtx := gl.Context{
		Ops:         &tp.ops,
		Source:      tp.r.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: gl.Exact(image.Pt(1000, height)),
		Now:         time.Now(),
	}
	res := tp.p.Layout(gtx, tp.p.th, tp.p.s, nil)
	tp.r.Frame(&tp.ops)
	return res
}

func (tp *testQueuedPage) runOne() {
	tp.t.Helper()
	if len(tp.jobs) == 0 {
		tp.t.Fatal("expected a queued config write")
	}
	j := tp.jobs[0]
	tp.jobs = tp.jobs[1:]
	err := j.fn()
	if j.done != nil {
		j.done(err)
	}
}

func (tp *testQueuedPage) runAll() {
	tp.t.Helper()
	for len(tp.jobs) > 0 {
		tp.runOne()
	}
}

// TestPageEnqueueOffUIAndErrorSurfacing verifies that when Page.Enqueue is
// wired, config edits do not execute synchronously during Layout or event
// handling, wake the window via Invalidate when done, and surface both
// success (Saved) and failure (p.err / pr.err) on the UI goroutine.
func TestPageEnqueueOffUIAndErrorSurfacing(t *testing.T) {
	tp := newQueuedPage(t, "[[agents.preset]]\nname = \"Quick\"\nagent = \"claude\"\n")

	// 1. Toggle in Layout queues write without modifying disk synchronously.
	tp.p.btn("appearance.follow_system").Click()
	if res := tp.frame(900); res != None {
		t.Fatalf("frame with queued save returned %v, want None", res)
	}
	if len(tp.jobs) != 1 {
		t.Fatalf("queued jobs = %d, want 1", len(tp.jobs))
	}
	if raw, _ := os.ReadFile(tp.path); strings.Contains(string(raw), "follow_system") {
		t.Fatalf("config.toml written synchronously during Layout:\n%s", raw)
	}

	// Running the job off-frame invalidates and delivers Saved on the next frame.
	beforeInv := tp.inv.Load()
	tp.runOne()
	if tp.inv.Load() <= beforeInv {
		t.Fatal("Invalidate not called after background write completed")
	}
	if res := tp.frame(900); res != Saved || tp.p.err != "" {
		t.Fatalf("next frame after write: res=%v err=%q, want Saved and empty err", res, tp.p.err)
	}
	if s, _ := config.LoadFile(tp.path); !s.FollowSystem {
		t.Fatal("follow_system not written after queued job ran")
	}

	// 2. excludeTab, saveLane and savePreset all queue without sync I/O.
	tp.p.excludeTab("watcher")
	tp.p.saveLane("fleet.small", []string{"Quick"})
	tp.p.editPreset(&tp.p.s.Presets[0])
	tp.p.pr.name.SetText("Fast")
	tp.p.savePreset()
	if len(tp.jobs) != 3 {
		t.Fatalf("queued jobs after excludeTab+saveLane+savePreset = %d, want 3", len(tp.jobs))
	}
	if !tp.p.pr.open {
		t.Fatal("preset editor closed before background savePreset completed")
	}
	tp.runAll()
	if res := tp.frame(900); res != Saved || tp.p.err != "" || tp.p.pr.open {
		t.Fatalf("after running 3 queued jobs: res=%v err=%q pr.open=%v", res, tp.p.err, tp.p.pr.open)
	}
	s, probs := config.LoadFile(tp.path)
	if len(probs) != 0 || len(s.Presets) != 1 || s.Presets[0].Name != "Fast" || s.Fleet.Lanes[0].Preset != "Fast" {
		t.Fatalf("after queued writes: presets=%+v lanes=%+v probs=%v", s.Presets, s.Fleet.Lanes, probs)
	}

	// 3. Write failure surfaces on p.err and p.pr.err without blocking.
	tp.p.s.Path = tp.dir // directory path causes config writes to fail
	tp.p.saveValue("sidebar", "view", config.Quote("inbox"))
	tp.p.editPreset(&s.Presets[0])
	tp.p.deletePreset()
	if len(tp.jobs) != 2 {
		t.Fatalf("queued error jobs = %d, want 2", len(tp.jobs))
	}
	tp.runAll()
	if res := tp.frame(900); res != None {
		t.Fatalf("frame after failed writes returned %v, want None", res)
	}
	if tp.p.err == "" {
		t.Fatal("expected p.err to be set after failed save")
	}
	if !tp.p.pr.open || tp.p.pr.err == "" {
		t.Fatalf("expected preset editor to stay open with error, open=%v err=%q", tp.p.pr.open, tp.p.pr.err)
	}
}

// TestPageRapidSegmentedChoiceDuringSlowSave verifies that clicking Inbox and
// then Tree in Settings while the first background save is still in flight
// queues both writes in order and leaves Tree persisted instead of dropping
// the second click against the stale config value.
func TestPageRapidSegmentedChoiceDuringSlowSave(t *testing.T) {
	tp := newQueuedPage(t, "# keep\n")

	// Select Inbox while current config is Tree.
	tp.p.btn("sidebar.view:inbox").Click()
	tp.frame(3000) // tall enough to lay out Sidebar section
	if len(tp.jobs) != 1 {
		t.Fatalf("after clicking Inbox: queued jobs = %d, want 1", len(tp.jobs))
	}

	// Before the first save finishes (p.s.Sidebar.Inbox is still false), click Tree.
	tp.p.btn("sidebar.view:tree").Click()
	tp.frame(3000)
	if len(tp.jobs) != 2 {
		t.Fatalf("after clicking Tree during slow save: queued jobs = %d, want 2", len(tp.jobs))
	}

	tp.runAll()
	tp.frame(3000)

	s, probs := config.LoadFile(tp.path)
	if len(probs) != 0 {
		t.Fatalf("config.LoadFile probs = %v", probs)
	}
	if s.Sidebar.Inbox {
		t.Fatal("persisted sidebar.view = inbox, want tree")
	}
}
