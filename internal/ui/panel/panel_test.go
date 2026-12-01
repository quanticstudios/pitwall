package panel

import (
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestChangesDevURL(t *testing.T) {
	var p Panel
	p.SetView(ViewChanges)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 800))}
	in := Input{Pane: &model.Pane{}, Git: true, Base: "main", Ports: model.PortBlock{First: 3010, Last: 3019}, DevURL: "http://fix.web-app.localhost:7778"}
	p.Layout(gtx, theme.Dark(), in)
	p.port.Click()
	p.Layout(gtx, theme.Dark(), in)
	if got := p.OpenURL(); got != in.DevURL {
		t.Fatalf("clicked %q", got)
	}
	if p.OpenURL() != "" {
		t.Fatal("link returned twice")
	}
}

func views(in *Input) string {
	var out []string
	for _, t := range tabsForCrew(in, buildCrewItems(in)) {
		out = append(out, string(t.view)+":"+t.count)
	}
	return strings.Join(out, " ")
}

// TestTabs: Flow, Plan and Subagents are gone as top-level tabs; Timeline lives
// behind the overflow menu; Crew is first whenever the tab has child workers or
// subagents; Changes stays second (or sole tab without workers).
func TestTabs(t *testing.T) {
	now := time.Now()
	subs := &flow.Feed{
		Plan:      []flow.Step{{State: flow.StepDone}, {State: flow.StepDone}, {State: flow.StepDone}, {State: flow.StepActive}, {}},
		Subagents: []flow.Subagent{{ID: "a", Start: now}, {ID: "b", Start: now, End: now}},
	}
	workers := []Worker{
		{Worker: model.Worker{ID: "w1", Name: "worker-1", Group: model.WorkMoving, Chip: "working"}, State: model.LaneWorking},
		{Worker: model.Worker{ID: "w2", Name: "worker-2", Group: model.WorkDone, Chip: "merged"}, State: model.LaneMerged},
	}
	for _, c := range []struct {
		name string
		in   Input
		want string
	}{
		{"shell without workers", Input{Pane: &model.Pane{}, Git: true, Files: make([]gitstat.FileStat, 2)}, "changes:2"},
		{"claude without workers or subagents", Input{Pane: &model.Pane{Provider: model.ProviderClaude}}, "changes:"},
		{"claude with plan only", Input{Pane: &model.Pane{Provider: model.ProviderClaude}, Feed: &flow.Feed{Plan: subs.Plan}}, "changes:"},
		{"claude with subagents", Input{Pane: &model.Pane{Provider: model.ProviderClaude}, Feed: subs, Git: true, Files: make([]gitstat.FileStat, 1)}, "crew:2 changes:1"},
		{"tab with child workers", Input{Pane: &model.Pane{Provider: model.ProviderClaude}, Workers: workers, Git: true, Files: make([]gitstat.FileStat, 1)}, "crew:2 changes:1"},
		{"tab with child workers and subagents", Input{Pane: &model.Pane{Provider: model.ProviderClaude}, Workers: workers, Feed: subs, Git: true, Files: make([]gitstat.FileStat, 3)}, "crew:4 changes:3"},
		{"codex empty", Input{Pane: &model.Pane{Provider: model.ProviderCodex}, Feed: &flow.Feed{}}, "changes:"},
		{"pi", Input{Activity: &model.Activity{Provider: model.ProviderPi}, Feed: &flow.Feed{}}, "changes:"},
	} {
		if got := views(&c.in); got != c.want {
			t.Errorf("%s: tabs %q, want %q", c.name, got, c.want)
		}
	}
	in := Input{Pane: &model.Pane{Provider: model.ProviderClaude}, Feed: subs}
	if !tabsForCrew(&in, buildCrewItems(&in))[0].live {
		t.Error("Crew has no live dot while a subagent runs")
	}
	summary, active := planHeaderText(subs.Plan)
	if summary != "Plan 3 of 5" || active != "" {
		t.Fatalf("planHeaderText = (%q, %q), want (\"Plan 3 of 5\", \"\")", summary, active)
	}
	subs.Plan[3].Text = "Wire lanes"
	summary, active = planHeaderText(subs.Plan)
	if summary != "Plan 3 of 5" || active != "Wire lanes" {
		t.Fatalf("planHeaderText = (%q, %q), want (\"Plan 3 of 5\", \"Wire lanes\")", summary, active)
	}
}

// TestPlanCounts counts done steps only.
func TestPlanCounts(t *testing.T) {
	done, n := planCounts([]flow.Step{{State: flow.StepDone}, {State: flow.StepActive}, {State: flow.StepDone}, {}})
	if done != 2 || n != 4 {
		t.Fatalf("planCounts = %d of %d, want 2 of 4", done, n)
	}
}

// TestTimeline: prompts, calls, subagent starts and ends, finished turns
// and a pending approval merge in time order; a run of calls to one tool
// folds into a line; a failed or running call stays on its own.
func TestTimeline(t *testing.T) {
	t0 := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	in := Input{
		Feed: &flow.Feed{
			Turns: []flow.Turn{
				{Prompt: "first", Start: at(0), End: at(10), Calls: []flow.Call{{Time: at(1), Tool: "Read", Arg: "a/x.go"}}},
				{Prompt: "second", Start: at(20), Calls: []flow.Call{
					{Time: at(21), Tool: "Read", Arg: "a/b.go"}, {Time: at(22), Tool: "Read", Arg: "c.go"},
					{Time: at(23), Tool: "Read", Arg: "d.go"}, {Time: at(24), Tool: "Read", Arg: "e.go"},
					{Time: at(30), Tool: "Bash", Arg: "go test", Failed: true}, {Time: at(31), Tool: "Bash", Arg: "go vet"},
					{Time: at(32), Tool: "Bash", Arg: "go build", Running: true}, {Time: at(33), Tool: "Bash", Arg: "go doc"},
				}},
			},
			Subagents: []flow.Subagent{{Name: "recon", Type: "Explore", Start: at(25), End: at(40)}},
		},
		Activity: &model.Activity{State: model.StatePendingApproval, Detail: "rm -rf build", UpdatedAt: at(45)},
	}
	var got []string
	for _, e := range timeline(&in) {
		got = append(got, e.text)
	}
	want := []string{
		"You: first", "Read a/x.go", "Finished in 10s",
		"You: second", "Read b.go, c.go and 2 more", "Spawned Explore: recon",
		"Bash go test failed", "Bash go vet", "Bash go build", "Bash go doc", "recon finished in 15s",
		"Approval for rm -rf build",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("timeline:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestOverflowTimeline opens Timeline from the header's overflow menu.
func TestOverflowTimeline(t *testing.T) {
	th := theme.Dark()
	now := time.Now()
	in := Input{
		Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude},
		Feed: &flow.Feed{Turns: []flow.Turn{{Prompt: "go", Start: now.Add(-time.Minute)}}},
		Git:  true,
		Now:  now,
	}
	var p Panel
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 800)), Now: now}
		p.Layout(gtx, th, in)
	}
	frame()
	if p.view != ViewChanges {
		t.Fatalf("initial view = %q, want changes", p.view)
	}
	p.moreBtn.Click()
	frame()
	if !p.menuOpen {
		t.Fatal("overflow menu did not open")
	}
	p.timelineBtn.Click()
	frame()
	if p.view != ViewTimeline || p.menuOpen {
		t.Fatalf("after clicking Timeline: view = %q, menuOpen = %v", p.view, p.menuOpen)
	}
}

// TestLayoutViews draws every view of a full feed, and the empty states,
// without panicking, and asks for frames only while something is live.
func TestLayoutViews(t *testing.T) {
	th := theme.Dark()
	now := time.Now()
	full := Input{
		Pane:     &model.Pane{ID: "p", Provider: model.ProviderClaude, Transcript: "/t"},
		Activity: &model.Activity{State: model.StateWorking},
		Workers: []Worker{
			{
				Worker:   model.Worker{ID: "w1", Name: "eng-3473-top-memory", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-4 * time.Minute)},
				PaneID:   "p1",
				State:    model.LaneNeedsYou,
				Activity: &model.Activity{PaneID: "p1", State: model.StateAwaitingInput, Detail: "Under Top CPU or replace swap?", UpdatedAt: now.Add(-4 * time.Minute)},
				History:  []model.WorkerEvent{{State: model.LaneWorking, At: now.Add(-20 * time.Minute)}, {State: model.LaneNeedsYou, At: now.Add(-4 * time.Minute)}},
				Screen:   []ScreenLine{{Text: "  1. Under Top CPU   2. Replace swap", Tone: ToneYellow}},
			},
			{
				Worker:  model.Worker{ID: "w2", Name: "eng-3474-freeze-log", Group: model.WorkMoving, Chip: "working", Since: now.Add(-18 * time.Minute)},
				PaneID:  "p2",
				State:   model.LaneCI,
				PR:      &model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{State: model.CheckPass}, {State: model.CheckPending}}},
				Queued:  1,
				History: []model.WorkerEvent{{State: model.LaneWorking, At: now.Add(-18 * time.Minute)}, {State: model.LaneCI, At: now.Add(-5 * time.Minute)}},
				Screen:  []ScreenLine{{Text: "go test ./...", Tone: TonePlain}},
			},
			{
				Worker:  model.Worker{ID: "w3", Name: "eng-3472-pairing", Group: model.WorkDone, Chip: "merged", Since: now.Add(-41 * time.Minute)},
				PaneID:  "p3",
				State:   model.LaneMerged,
				PR:      &model.PR{Number: 615, State: model.PRMerged, Checks: []model.Check{{State: model.CheckPass}}},
				History: []model.WorkerEvent{{State: model.LaneWorking, At: now.Add(-90 * time.Minute)}, {State: model.LanePROpen, At: now.Add(-60 * time.Minute)}, {State: model.LaneMerged, At: now.Add(-41 * time.Minute)}},
			},
		},
		Feed: &flow.Feed{
			Turns: []flow.Turn{{Prompt: "old", Start: now.Add(-time.Hour), End: now.Add(-50 * time.Minute)},
				{Prompt: "new", Start: now.Add(-time.Minute), Subagents: []int{0}, Calls: []flow.Call{{Time: now, Tool: "Bash", Arg: "make", Running: true}}}},
			Plan:      []flow.Step{{Text: "a", State: flow.StepDone}, {Text: "b", State: flow.StepActive}, {Text: "c"}},
			Subagents: []flow.Subagent{{ID: "s", Name: "recon", Type: "Explore", Prompt: strings.Repeat("long prompt ", 20), Start: now.Add(-2 * time.Minute), Calls: []flow.Call{{Time: now, Tool: "Read", Arg: "x", Running: true}}}},
		},
		Git: true, Base: "main", Files: []gitstat.FileStat{{Path: "a/b.go", Add: 1, Status: 'M'}, {Path: "new.txt", Add: 3, Status: '?'}},
		Now: now,
	}
	empty := []Input{{}, {Pane: &model.Pane{}}, {Pane: &model.Pane{Provider: model.ProviderPi}}, {Pane: &model.Pane{Provider: model.ProviderCodex}, Feed: &flow.Feed{}}}
	var ops op.Ops
	frame := func(p *Panel, in Input, w int) {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, 800)), Now: now}
		p.Layout(gtx, th, in)
	}
	for _, v := range []View{ViewCrew, ViewChanges, ViewTimeline} {
		var p Panel
		p.SetView(v)
		frame(&p, full, 432)
		frame(&p, full, 320)
		if p.view != v {
			t.Fatalf("view %s fell back to %s", v, p.view)
		}
		if v == ViewCrew && !p.live {
			t.Error("Crew with a running worker is not live")
		}
		for _, in := range empty {
			frame(&p, in, 432)
		}
	}
	var p Panel
	p.SetView(ViewChanges)
	frame(&p, Input{Pane: &model.Pane{}, Git: true}, 432)
	if p.live || p.tick {
		t.Error("a still panel asks for frames")
	}
}
