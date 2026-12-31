package panel

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func shotFleetWorkers(now time.Time) []Worker {
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	return []Worker{
		{
			Worker:     model.Worker{ID: "w1", Name: "Ask before closing a tab with a running agent", Group: model.WorkNeedsYou},
			Title:      "Ask before closing a tab with a running agent",
			Ticket:     "ENG-3741",
			Repo:       "pitwall",
			Agent:      "engineer",
			Provider:   model.ProviderClaude,
			Model:      "claude-opus-4-6",
			Effort:     "high",
			Stage:      fleet.StageWorking,
			State:      model.LaneNeedsYou,
			Timebox:    45 * time.Minute,
			Elapsed:    31 * time.Minute,
			StateSince: ago(3),
			Additions:  96,
			Deletions:  12,
			Activity: &model.Activity{
				PaneID:    "p1",
				Provider:  model.ProviderClaude,
				State:     model.StatePendingApproval,
				Command:   "git push --force-with-lease origin eng-3741-close-guard",
				Buttons:   []string{"Allow", "Deny", "Always allow"},
				UpdatedAt: ago(3),
			},
			PaneID: "p1",
		},
		{
			Worker:     model.Worker{ID: "w2", Name: "Show the model and effort under each tab name", Group: model.WorkMoving},
			Title:      "Show the model and effort under each tab name",
			Ticket:     "ENG-3744",
			Repo:       "pitwall",
			Agent:      "frontend",
			Provider:   model.ProviderAntigravity,
			Model:      "gemini-3-neon",
			Effort:     "high",
			Stage:      fleet.StageWorking,
			State:      model.LaneWorking,
			Timebox:    45 * time.Minute,
			Elapsed:    22 * time.Minute,
			StateSince: ago(22),
			Additions:  184,
			Deletions:  36,
		},
		{
			Worker:       model.Worker{ID: "w3", Name: "Keep scrollback when a pane is resized", Group: model.WorkBlocked},
			Title:        "Keep scrollback when a pane is resized",
			Ticket:       "ENG-3738",
			Repo:         "pitwall",
			Agent:        "engineer",
			Provider:     model.ProviderCodex,
			Model:        "gpt-5-sol",
			Effort:       "high",
			Stage:        fleet.StageCI,
			State:        model.LaneFailed,
			Timebox:      45 * time.Minute,
			Elapsed:      40 * time.Minute,
			StateSince:   ago(5),
			Additions:    142,
			Deletions:    58,
			FailedChecks: []string{"test (linux)"},
			PR:           &model.PR{Number: 712, State: model.PROpen, Checks: []model.Check{{Name: "test (linux)", State: model.CheckFail}}},
		},
		{
			Worker:     model.Worker{ID: "w4", Name: "Fold long tool output in the chat view and keep each fold open", Group: model.WorkDone},
			Title:      "Fold long tool output in the chat view and keep each fold open",
			Ticket:     "ENG-3747",
			Repo:       "pitwall",
			Agent:      "frontend",
			Provider:   model.ProviderClaude,
			Model:      "claude-opus-4-6",
			Effort:     "medium",
			Stage:      fleet.StageWorking,
			State:      model.LaneIdle,
			Idle:       fleet.IdleSilent,
			Silent:     true,
			Timebox:    45 * time.Minute,
			Elapsed:    38 * time.Minute,
			StateSince: ago(6),
			Additions:  61,
			Deletions:  9,
			PaneID:     "p4",
		},
		{
			Worker:     model.Worker{ID: "w5", Name: "Color the OSC 7501 progress bar by state", Group: model.WorkMoving},
			Title:      "Color the OSC 7501 progress bar by state",
			Ticket:     "ENG-3740",
			Repo:       "pitwall",
			Agent:      "frontend",
			Provider:   model.ProviderClaude,
			Model:      "claude-opus-4-6",
			Effort:     "high",
			Stage:      fleet.StageWorking,
			State:      model.LaneWorking,
			Timebox:    45 * time.Minute,
			Elapsed:    52 * time.Minute,
			StateSince: ago(52),
			Additions:  240,
			Deletions:  31,
		},
		{
			Worker:     model.Worker{ID: "w6", Name: "Name the failed check in the phone fleet sheet", Group: model.WorkMoving},
			Title:      "Name the failed check in the phone fleet sheet",
			Ticket:     "ENG-3742",
			Repo:       "pitwall",
			Agent:      "engineer",
			Provider:   model.ProviderCodex,
			Model:      "gpt-5-sol",
			Effort:     "high",
			Stage:      fleet.StageCI,
			State:      model.LaneCI,
			Timebox:    45 * time.Minute,
			Elapsed:    35 * time.Minute,
			StateSince: ago(4),
			Additions:  77,
			Deletions:  20,
			PR: &model.PR{Number: 714, State: model.PROpen, Checks: []model.Check{
				{State: model.CheckPass}, {State: model.CheckPass}, {State: model.CheckPass}, {State: model.CheckPass},
				{State: model.CheckPending}, {State: model.CheckPending}, {State: model.CheckPending},
			}},
		},
		{
			Worker:     model.Worker{ID: "w7", Name: "Show unpushed work before closing a worktree", Group: model.WorkDone},
			Title:      "Show unpushed work before closing a worktree",
			Ticket:     "ENG-3745",
			Repo:       "pitwall",
			Agent:      "engineer",
			Provider:   model.ProviderAntigravity,
			Model:      "gemini-3-neon",
			Effort:     "high",
			Stage:      fleet.StageWorking,
			State:      model.LaneIdle,
			Idle:       fleet.IdleReported,
			ReportLine: "Picker drawn, keys next",
			Timebox:    45 * time.Minute,
			Elapsed:    29 * time.Minute,
			StateSince: ago(1),
			Additions:  130,
			Deletions:  22,
		},
		{
			Worker:     model.Worker{ID: "w8", Name: "Hold the shutdown until the store has saved", Group: model.WorkDone},
			Title:      "Hold the shutdown until the store has saved",
			Ticket:     "ENG-3746",
			Repo:       "pitwall",
			Agent:      "engineer",
			Provider:   model.ProviderClaude,
			Model:      "claude-opus-4-6",
			Effort:     "high",
			Stage:      fleet.StageWorking,
			State:      model.LaneDone,
			Idle:       fleet.IdleUnpushed,
			Timebox:    30 * time.Minute,
			Elapsed:    26 * time.Minute,
			StateSince: ago(4),
			Additions:  58,
			Deletions:  14,
		},
		{
			Worker:     model.Worker{ID: "w9", Name: "Settings: pick the default worker model", Group: model.WorkDone},
			Title:      "Settings: pick the default worker model",
			Ticket:     "ENG-3750",
			Repo:       "pitwall",
			Agent:      "designer",
			Provider:   model.ProviderClaude,
			Model:      "claude-opus-4-6",
			Effort:     "high",
			Stage:      fleet.StageWorking,
			State:      model.LaneIdle,
			Idle:       fleet.IdleShell,
			Timebox:    45 * time.Minute,
			Elapsed:    14 * time.Minute,
			StateSince: ago(2),
		},
		{
			Worker:     model.Worker{ID: "w10", Name: "Docs: the phone pairing page", Group: model.WorkDone},
			Title:      "Docs: the phone pairing page",
			Ticket:     "ENG-3749",
			Repo:       "pitwall",
			Agent:      "docs",
			Provider:   model.ProviderClaude,
			Model:      "claude-sonnet-4-6",
			Effort:     "high",
			Stage:      fleet.StageQueued,
			QueuedTask: true,
			WaitsFor:   "ENG-3744",
		},
		{
			Worker:     model.Worker{ID: "w11", Name: "Restore split sizes after a reboot", Group: model.WorkDone},
			Title:      "Restore split sizes after a reboot",
			Ticket:     "ENG-3735",
			Repo:       "pitwall",
			Agent:      "engineer",
			Provider:   model.ProviderClaude,
			Model:      "claude-opus-4-6",
			Effort:     "high",
			Stage:      fleet.StageMerged,
			State:      model.LaneMerged,
			Timebox:    45 * time.Minute,
			Elapsed:    52 * time.Minute,
			StateSince: ago(48),
			PR:         &model.PR{Number: 709, State: model.PRMerged},
		},
		{
			Worker:     model.Worker{ID: "w12", Name: "Drop stale subagents from Crew after five minutes", Group: model.WorkDone},
			Title:      "Drop stale subagents from Crew after five minutes",
			Ticket:     "ENG-3736",
			Repo:       "pitwall",
			Agent:      "engineer",
			Provider:   model.ProviderCodex,
			Model:      "gpt-5-sol",
			Effort:     "medium",
			Stage:      fleet.StageMerged,
			State:      model.LaneMerged,
			Timebox:    45 * time.Minute,
			Elapsed:    33 * time.Minute,
			StateSince: ago(95),
			PR:         &model.PR{Number: 707, State: model.PRMerged},
		},
	}
}

// shotClosedWorkers is a crew two of whose workers closed: one blocked, one done.
func shotClosedWorkers(now time.Time, all []Worker) []Worker {
	return []Worker{
		all[1],
		{Worker: model.Worker{ID: "c1"}, Title: "Rename the settings page", Ticket: "ENG-3750", Agent: "mechanic", Provider: model.ProviderCodex,
			Model: "gpt-5-sol", Effort: "medium", StateSince: now.Add(-3 * time.Minute), QueuedTask: true, TabClosed: true, Ended: "blocked"},
		{Worker: model.Worker{ID: "q1"}, Title: "Settings search", Ticket: "ENG-3751", Agent: "engineer", Provider: model.ProviderClaude,
			Model: "claude-opus-4-6", Effort: "high", StateSince: now.Add(-3 * time.Minute), QueuedTask: true, WaitsFor: "ENG-3750"},
		{Worker: model.Worker{ID: "c2"}, Title: "Draw the empty states", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high",
			State: model.LaneDone, StateSince: now.Add(-20 * time.Minute), TabClosed: true},
	}
}

func renderPanelShot(t *testing.T, win *headless.Window, size image.Point, now time.Time, th *theme.Theme, in Input, mode CrewMode, landedOpen bool, outPath string) {
	t.Helper()
	var p Panel
	p.SetCrewMode(mode)
	p.crewLandedOpen = landedOpen
	var ops op.Ops
	for range 3 {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(size), Now: now}
		p.Layout(gtx, th, in)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestCrewShot draws Crew in Triage and List views at 3 and 12 workers in dark
// and light themes into $PITWALL_RENDER_DIR; it skips without it.
func TestCrewShot(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	themes := map[string]*theme.Theme{"dark": theme.Dark()}
	if lc, ok := config.Builtin("aide-light"); ok {
		lt, err := theme.New(lc, config.Font{})
		if err != nil {
			t.Fatal(err)
		}
		themes["light"] = lt
	}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	all := shotFleetWorkers(now)
	base := Input{
		WorkspaceID: "ws-shot",
		Now:         now,
		Pane:        &model.Pane{ID: "lead", Provider: model.ProviderClaude},
		CanAnswer:   true,
		CanPress:    true,
		Feed:        &flow.Feed{Provider: model.ProviderClaude},
	}

	size := image.Pt(456, 760)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()

	for tn, th := range themes {
		for _, sc := range []struct {
			name    string
			workers []Worker
			mode    CrewMode
		}{
			{"crew-triage-3-" + tn + ".png", all[:3], CrewTriage},
			{"crew-list-3-" + tn + ".png", all[:3], CrewList},
			{"crew-triage-12-" + tn + ".png", all, CrewTriage},
			{"crew-list-12-" + tn + ".png", all, CrewList},
			{"crew-triage-closed-" + tn + ".png", shotClosedWorkers(now, all), CrewTriage},
		} {
			in := base
			in.Workers = sc.workers
			landedOpen := sc.name == "crew-triage-closed-"+tn+".png"
			renderPanelShot(t, win, size, now, th, in, sc.mode, landedOpen, filepath.Join(dir, sc.name))
		}
	}
}
