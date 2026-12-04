package settings

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/timelog"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestTimingPage: Timing reads the log off the UI goroutine, sums only
// the chosen window and draws its charts without asking for frames
// forever.
func TestTimingPage(t *testing.T) {
	dir := t.TempDir()
	var p Page
	p.Show(filepath.Join(dir, "config.toml"))
	p.tm.path = filepath.Join(dir, "timing.jsonl")
	p.focusSearch = false
	now := time.Now()
	l, err := timelog.Open(p.tm.path)
	if err != nil {
		t.Fatal(err)
	}
	turn := func(end time.Time, tab string) timelog.Event {
		return timelog.Event{T: end, Kind: timelog.Turn, Tab: tab, Name: tab, Provider: "claude", Start: end.Add(-10 * time.Minute), Ms: 600000, Model: 240000, Wait: 60000,
			Tools: map[string]int64{timelog.Test: 200000, timelog.Search: 20000, timelog.Sleep: 10000, timelog.WorkerWait: 10000, timelog.CI: 60000},
			Slow:  []timelog.Cmd{{Command: "go test ./...", Kind: timelog.Test, Ms: 200000}, {Command: "gh pr checks 4 --watch", Kind: timelog.CI, Ms: 60000}}}
	}
	l.Add(turn(now.AddDate(0, 0, -20), "old"))
	l.Add(turn(now.Add(-2*time.Hour), "t"))
	l.Add(turn(now.Add(-time.Hour), "t"))
	l.Add(timelog.Event{T: now.Add(-30 * time.Minute), Kind: timelog.PR, Tab: "t", PR: 4})
	l.Close(time.Second)

	cfg := p.s
	var r input.Router
	var ops op.Ops
	draw := func() bool {
		ops.Reset()
		p.cat = catTiming
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1000, 700)), Now: time.Now()}
		p.Layout(gtx, theme.Dark(), cfg, nil)
		r.Frame(&ops)
		_, again := r.WakeupTime()
		return again
	}
	sum := func(win string) *timelog.Summary {
		t.Helper()
		p.tm.window, p.tm.read = win, false
		for start := time.Now(); draw(); time.Sleep(time.Millisecond) {
			if time.Since(start) > 5*time.Second {
				t.Fatal("the page never stopped asking for frames")
			}
		}
		p.tm.mu.Lock()
		defer p.tm.mu.Unlock()
		if p.tm.err != "" {
			t.Fatal(p.tm.err)
		}
		return p.tm.sum
	}
	s := sum(week)
	if s.Turns != 2 || s.Parts[timelog.Sleep] != 20000 || s.Parts[timelog.WorkerWait] != 20000 || s.Parts[timelog.Test] != 400000 || len(s.Tabs) != 1 || s.Tabs[0].PR != 4 || len(s.Sinks) != 2 {
		t.Errorf("week %+v", s)
	}
	if len(s.Polls) != 1 || s.Polls[0].Command != "gh pr checks" || ciLine(s) != "CI and GitHub commands took 2m 00s, 10% of turn time." {
		t.Errorf("CI wait %+v, %q", s.Polls, ciLine(s))
	}
	if s := sum(month); s.Turns != 3 || len(s.Tabs) != 2 {
		t.Errorf("month %+v", s)
	}
	cfg.Stats.Exclude = []string{"t"}
	for start := time.Now(); draw(); time.Sleep(time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("config change never finished reading")
		}
	}
	p.tm.mu.Lock()
	if p.tm.sum.Turns != 1 || p.tm.excluded != 1 {
		t.Errorf("config reload: %+v, excluded %d", p.tm.sum, p.tm.excluded)
	}
	p.tm.mu.Unlock()
	if got := timingNote(&timelog.Summary{}, true, false, week); got != "No turns in the last 7 days." {
		t.Errorf("empty week note %q", got)
	}
	if pt := p.partOf(timelog.Git); pt.name != "Other commands" {
		t.Errorf("git is in %q", pt.name)
	}
}

func TestTimingAgentOutcomes(t *testing.T) {
	dir := t.TempDir()
	var p Page
	p.Show(filepath.Join(dir, "config.toml"))
	p.tm.path = filepath.Join(dir, "timing.jsonl")
	p.focusSearch = false
	now := time.Now()
	l, err := timelog.Open(p.tm.path)
	if err != nil {
		t.Fatal(err)
	}
	l.Add(timelog.Event{T: now.Add(-2 * time.Hour), Kind: timelog.Turn, Tab: "plain", Name: "plain", Provider: "claude", Start: now.Add(-130 * time.Minute), Ms: 600000, Model: 600000})
	l.Close(time.Second)

	readWindow := func(win string) *timelog.Summary {
		t.Helper()
		var r input.Router
		var ops op.Ops
		p.tm.window, p.tm.read = win, false
		for start := time.Now(); ; time.Sleep(time.Millisecond) {
			ops.Reset()
			p.cat = catTiming
			gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1000, 700)), Now: time.Now()}
			p.Layout(gtx, theme.Dark(), p.s, nil)
			r.Frame(&ops)
			if _, again := r.WakeupTime(); !again {
				break
			}
			if time.Since(start) > 5*time.Second {
				t.Fatal("timing read never finished")
			}
		}
		p.tm.mu.Lock()
		defer p.tm.mu.Unlock()
		return p.tm.sum
	}

	// No rows carry an agent yet: table stays empty and shows the empty line.
	if s := readWindow(week); len(s.Agents) != 0 {
		t.Fatalf("expected no agent outcomes, got %+v", s.Agents)
	}
	if agentOutcomesEmpty != "No agent runs yet" {
		t.Fatalf("empty message = %q", agentOutcomesEmpty)
	}

	// Add agent runs across two models and re-read.
	l, err = timelog.Open(p.tm.path)
	if err != nil {
		t.Fatal(err)
	}
	l.Add(timelog.Event{T: now.Add(-90 * time.Minute), Kind: timelog.Spawn, Tab: "w1", Task: "t1", Attempt: 1, AgentName: "designer", ModelName: "opus", Preset: "Deep"})
	l.Add(timelog.Event{T: now.Add(-50 * time.Minute), Kind: timelog.PR, Tab: "w1", Task: "t1", Attempt: 1, AgentName: "designer", ModelName: "opus", Preset: "Deep", Start: now.Add(-90 * time.Minute)})
	l.Add(timelog.Event{T: now.Add(-40 * time.Minute), Kind: timelog.Merged, Tab: "w1", Task: "t1", Attempt: 1, AgentName: "designer", ModelName: "opus", Preset: "Deep", FirstTry: true})
	l.Add(timelog.Event{T: now.Add(-30 * time.Minute), Kind: timelog.Spawn, Tab: "w2", Task: "t2", Attempt: 1, AgentName: "engineer", ModelName: "sol", Preset: "Quick"})
	l.Close(time.Second)

	s := readWindow(week)
	var got [][8]string
	for _, o := range s.Agents {
		got = append(got, agentOutcomeCells(o))
	}
	want := [][8]string{
		{"designer", "opus", "1", "100%", "1", "0", "0", "40m"},
		{"engineer", "sol", "1", "0%", "0", "0", "0", "no PR yet"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("agentOutcomeCells:\n got  %v\n want %v", got, want)
	}
}

// TestTimingShot draws Settings, Timing with fake agent outcome rows into
// $PITWALL_RENDER_DIR; it skips without it.
func TestTimingShot(t *testing.T) {
	outDir := os.Getenv("PITWALL_RENDER_DIR")
	if outDir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var p Page
	p.Show(filepath.Join(dir, "config.toml"))
	p.tm.path = filepath.Join(dir, "timing.jsonl")
	p.focusSearch = false
	now := time.Now()
	l, err := timelog.Open(p.tm.path)
	if err != nil {
		t.Fatal(err)
	}
	l.Add(timelog.Event{T: now.Add(-3 * time.Hour), Kind: timelog.Turn, Tab: "w1", Name: "design-card", Branch: "feat/design-card", Provider: "claude",
		Start: now.Add(-200 * time.Minute), Ms: 1200000, Model: 720000, Wait: 120000,
		Tools: map[string]int64{timelog.Test: 240000, timelog.CI: 120000},
		Slow:  []timelog.Cmd{{Command: "go test ./...", Kind: timelog.Test, Ms: 240000}, {Command: "gh pr checks --watch", Kind: timelog.CI, Ms: 120000}}})
	// Fake agent runs for the per-agent-and-model table.
	addRun := func(task, agent, mdl string, ago, toPR time.Duration, merged, firstTry bool, ciFails int) {
		start := now.Add(-ago)
		l.Add(timelog.Event{T: start, Kind: timelog.Spawn, Repo: "/repo", Tab: task, Task: task, Attempt: 1, AgentName: agent, ModelName: mdl})
		for i := range ciFails {
			l.Add(timelog.Event{T: start.Add(toPR + time.Minute), Kind: timelog.Checks, Repo: "/repo", Tab: task, Task: task, Attempt: 1, AgentName: agent, ModelName: mdl, CI: "fail", Head: task + string(rune('a'+i))})
		}
		if toPR > 0 {
			l.Add(timelog.Event{T: start.Add(toPR), Kind: timelog.PR, Repo: "/repo", Tab: task, Task: task, Attempt: 1, AgentName: agent, ModelName: mdl, Start: start})
		}
		if merged {
			l.Add(timelog.Event{T: start.Add(toPR + 5*time.Minute), Kind: timelog.Merged, Repo: "/repo", Tab: task, Task: task, Attempt: 1, AgentName: agent, ModelName: mdl, FirstTry: firstTry})
		}
	}
	addRun("d1", "designer", "opus", 6*time.Hour, 41*time.Minute, true, true, 0)
	addRun("d2", "designer", "opus", 5*time.Hour, 35*time.Minute, true, false, 1)
	addRun("d3", "designer", "opus", 4*time.Hour, 47*time.Minute, false, false, 1)
	addRun("d4", "designer", "neon", 4*time.Hour, 29*time.Minute, true, true, 0)
	addRun("d5", "designer", "neon", 3*time.Hour, 25*time.Minute, true, true, 0)
	addRun("e1", "engineer", "sol", 3*time.Hour, 18*time.Minute, true, true, 0)
	addRun("e2", "engineer", "sol", 2*time.Hour, 0, false, false, 0)
	l.Close(time.Second)

	// Wait for the background read to populate p.tm.sum.
	var r input.Router
	var ops op.Ops
	for start := time.Now(); ; time.Sleep(time.Millisecond) {
		ops.Reset()
		p.cat = catTiming
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1100, 2600)), Now: now}
		p.Layout(gtx, theme.Dark(), p.s, nil)
		r.Frame(&ops)
		if _, again := r.WakeupTime(); !again {
			break
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("timing read never finished")
		}
	}

	size := image.Pt(1100, 2600)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	for range 2 {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(size), Now: now}
		p.Layout(gtx, theme.Dark(), p.s, nil)
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(outDir, "settings-timing.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
