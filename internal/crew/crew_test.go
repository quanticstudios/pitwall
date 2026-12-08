package crew

import (
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
)

func TestAxisSpanMaxCapsTicks(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	for _, ago := range []time.Duration{
		25 * time.Second,
		4 * time.Minute,
		22 * time.Minute,
		100 * time.Minute,
		5 * time.Hour,
		36 * time.Hour,
	} {
		span, ticks := AxisSpanMax(now.Add(-ago), now, 3)
		if span < ago {
			t.Errorf("ago=%v: span=%v < ago", ago, span)
		}
		if len(ticks) > 3 {
			t.Errorf("ago=%v: len(ticks)=%d (%v), want <= 3", ago, len(ticks), ticks)
		}
		if len(ticks) < 2 || ticks[len(ticks)-1] != "now" {
			t.Errorf("ago=%v: ticks=%v, want ending in now", ago, ticks)
		}
	}
	span, ticks := AxisSpanMax(now.Add(-22*time.Minute), now, 3)
	if span != 30*time.Minute || !slices.Equal(ticks, []string{"30m ago", "15m", "now"}) {
		t.Fatalf("30m capped ticks = (%v, %v), want (30m, [30m ago, 15m, now])", span, ticks)
	}
}

func TestQuestionOptionsAllowBlockedAndForms(t *testing.T) {
	answerable := func(a model.Activity) bool {
		return a.State == model.StatePendingApproval && a.Provider == model.ProviderClaude
	}
	w := &Worker{
		Worker:       model.Worker{ID: "w1", Name: "worker"},
		PaneID:       "p1",
		State:        model.LaneNeedsYou,
		AllowBlocked: "cannot confirm prompt",
		Activity: &model.Activity{
			PaneID:   "p1",
			Provider: model.ProviderClaude,
			State:    model.StatePendingApproval,
			Command:  "rm -rf /tmp/x",
		},
	}
	opts := QuestionOptions(w, true, true, answerable)
	if len(opts) != 2 || !opts[0].Approval || !opts[0].Allow || !opts[0].Disabled || !opts[1].Approval || opts[1].Allow || opts[1].Disabled {
		t.Fatalf("AllowBlocked options = %+v, want Allow disabled and Deny enabled", opts)
	}

	// Button-only form takes precedence and does not emit text answers.
	w.FormID = "f1"
	w.FormTitle = "Ship release?"
	w.FormButtons = []FormButton{{ID: "ship", Label: "Ship"}, {ID: "cancel", Label: "Cancel", Cancel: true}}
	opts = QuestionOptions(w, true, true, answerable)
	if len(opts) != 2 || opts[0].FormID != "f1" || opts[0].FormButtonID != "ship" || !opts[1].FormCancel {
		t.Fatalf("form options = %+v, want Ship + Cancel form buttons", opts)
	}
}

func TestQuestionOptionsAlwaysAllow(t *testing.T) {
	answerable := func(a model.Activity) bool {
		return a.State == model.StatePendingApproval && (a.Provider == model.ProviderClaude || a.Provider == model.ProviderCodex || a.Provider == model.ProviderAntigravity)
	}

	// Each agent's always option appears third as "Always allow", sends the
	// prompt's menu button via proto.Press, and is not duplicated in leftovers.
	cases := []struct {
		name     string
		provider model.Provider
		buttons  []string
		wantSend string
		wantRest []string
	}{
		{"claude normalized", model.ProviderClaude, []string{agent.AllowAlways}, agent.AllowAlways, nil},
		{"claude don't ask again", model.ProviderClaude, []string{"Yes, and don’t ask again for: python3 *"}, "Yes, and don’t ask again for: python3 *", nil},
		{"claude accept edits", model.ProviderClaude, []string{"Yes, and switch to accept edits (auto-approve file edits and common file commands) for this session (shift+tab)"}, "Yes, and switch to accept edits (auto-approve file edits and common file commands) for this session (shift+tab)", nil},
		{"codex normalized", model.ProviderCodex, []string{agent.AllowAlways}, agent.AllowAlways, nil},
		{"codex always", model.ProviderCodex, []string{"Yes, and don't ask again for this command (a)"}, "Yes, and don't ask again for this command (a)", nil},
		{"codex session", model.ProviderCodex, []string{"Yes, for this session (a)"}, "Yes, for this session (a)", nil},
		{"agy normalized", model.ProviderAntigravity, []string{agent.AllowAlways}, agent.AllowAlways, nil},
		{"agy conversation", model.ProviderAntigravity, []string{"Yes, and always allow in this conversation for commands that start with 'rm -rf ./junk'"}, "Yes, and always allow in this conversation for commands that start with 'rm -rf ./junk'", nil},
		{"always moves before leftover menu buttons", model.ProviderClaude, []string{"Amend", agent.AllowAlways}, agent.AllowAlways, []string{"Amend"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := &Worker{
				Worker: model.Worker{ID: "w1", Name: "worker"},
				PaneID: "p1",
				State:  model.LaneNeedsYou,
				Activity: &model.Activity{
					PaneID:   "p1",
					Provider: tc.provider,
					State:    model.StatePendingApproval,
					Command:  "go test ./...",
					Buttons:  tc.buttons,
				},
			}
			opts := QuestionOptions(w, true, true, answerable)
			wantLen := 3 + len(tc.wantRest)
			if len(opts) != wantLen {
				t.Fatalf("len(opts) = %d (%+v), want %d", len(opts), opts, wantLen)
			}
			if opts[0].Label != "Allow" || !opts[0].Approval || !opts[0].Allow || opts[0].Disabled {
				t.Fatalf("opts[0] = %+v, want enabled Allow", opts[0])
			}
			if opts[1].Label != "Deny" || !opts[1].Approval || opts[1].Allow || opts[1].Disabled {
				t.Fatalf("opts[1] = %+v, want enabled Deny", opts[1])
			}
			if opts[2].Label != "Always allow" || opts[2].SendText != tc.wantSend || !opts[2].Menu || opts[2].Approval || opts[2].Disabled {
				t.Fatalf("opts[2] = %+v, want enabled Always allow sending %q via Menu", opts[2], tc.wantSend)
			}
			for i, rest := range tc.wantRest {
				if opts[3+i].Label != rest || !opts[3+i].Menu {
					t.Fatalf("opts[%d] = %+v, want leftover %q", 3+i, opts[3+i], rest)
				}
			}
		})
	}

	// No always option shows only Allow and Deny.
	t.Run("no always option", func(t *testing.T) {
		w := &Worker{
			Worker: model.Worker{ID: "w1", Name: "worker"},
			PaneID: "p1",
			State:  model.LaneNeedsYou,
			Activity: &model.Activity{
				PaneID:   "p1",
				Provider: model.ProviderClaude,
				State:    model.StatePendingApproval,
				Command:  "go test ./...",
			},
		}
		opts := QuestionOptions(w, true, true, answerable)
		if len(opts) != 2 || opts[0].Label != "Allow" || opts[1].Label != "Deny" {
			t.Fatalf("no-always opts = %+v, want only Allow and Deny", opts)
		}
	})

	// Guarded/blocked tab disables Always allow along with Allow, keeping Deny enabled.
	t.Run("guarded tab disables always", func(t *testing.T) {
		w := &Worker{
			Worker:       model.Worker{ID: "w1", Name: "worker"},
			PaneID:       "p1",
			State:        model.LaneNeedsYou,
			AllowBlocked: "blocked by guard",
			Activity: &model.Activity{
				PaneID:   "p1",
				Provider: model.ProviderClaude,
				State:    model.StatePendingApproval,
				Command:  "git push --force",
				Buttons:  []string{agent.AllowAlways},
			},
		}
		opts := QuestionOptions(w, true, true, answerable)
		if len(opts) != 3 {
			t.Fatalf("len(opts) = %d (%+v), want 3", len(opts), opts)
		}
		if !opts[0].Disabled || opts[1].Disabled || !opts[2].Disabled || opts[2].Label != "Always allow" {
			t.Fatalf("guarded opts = %+v, want Allow and Always allow disabled, Deny enabled", opts)
		}
	})

	// Missing answer or press capability disables Always allow.
	t.Run("capability gating", func(t *testing.T) {
		w := &Worker{
			Worker: model.Worker{ID: "w1", Name: "worker"},
			PaneID: "p1",
			State:  model.LaneNeedsYou,
			Activity: &model.Activity{
				PaneID:   "p1",
				Provider: model.ProviderClaude,
				State:    model.StatePendingApproval,
				Buttons:  []string{agent.AllowAlways},
			},
		}
		if opts := QuestionOptions(w, true, false, answerable); len(opts) != 3 || opts[0].Disabled || opts[1].Disabled || !opts[2].Disabled {
			t.Fatalf("canPress=false opts = %+v, want Always allow disabled", opts)
		}
		if opts := QuestionOptions(w, false, true, answerable); len(opts) != 3 || !opts[0].Disabled || !opts[1].Disabled || !opts[2].Disabled {
			t.Fatalf("canAnswer=false opts = %+v, want all disabled", opts)
		}
	})
}

func TestPRBadge(t *testing.T) {
	if got, st := PRBadge(nil); got != "no PR" || st != model.LaneIdle {
		t.Fatalf("PRBadge(nil) = (%q, %q), want (no PR, idle)", got, st)
	}
	if got, st := PRBadge(&model.PR{Number: 617, State: model.PRMerged}); got != "#617 merged" || st != model.LaneMerged {
		t.Fatalf("merged badge = (%q, %q)", got, st)
	}
	if got, st := PRBadge(&model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{Name: "build", State: model.CheckPass}, {Name: "test", State: model.CheckPending}}}); got != "#617 CI 1/2" || st != model.LaneCI {
		t.Fatalf("pending badge = (%q, %q)", got, st)
	}
	if got, st := PRBadge(&model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{Name: "test", State: model.CheckFail}}}); got != "#617 CI 1 failed" || st != model.LaneFailed {
		t.Fatalf("failed badge = (%q, %q)", got, st)
	}
	if got, st := PRBadge(&model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{Name: "test", State: model.CheckPass}}}); got != "#617 1/1" || st != model.LaneMerged {
		t.Fatalf("passed badge = (%q, %q)", got, st)
	}
}

func TestChatPeekLines(t *testing.T) {
	turnID := "t1"
	snap := session.Snapshot{
		Turns: []session.TurnSummary{{ID: turnID, State: session.TurnRunning}},
		Content: []session.Item{
			{Kind: session.KindUserPrompt, TurnID: &turnID, Text: "fix tests"},
			{Kind: session.KindAssistantText, TurnID: &turnID, Text: "Updated the parser.\nRunning tests now."},
			{Kind: session.KindToolCall, TurnID: &turnID, Tool: &session.ToolCall{
				ToolName: "Bash",
				Status:   "running",
				Command:  "go test ./internal/crew",
			}},
		},
	}
	lines := ChatPeekLines(snap, 6)
	if len(lines) != 3 {
		t.Fatalf("peek lines = %+v, want 3", lines)
	}
	if lines[0].Text != "Updated the parser." || lines[1].Text != "Running tests now." {
		t.Fatalf("reply lines = %+v", lines[:2])
	}
	if lines[2].Text != "Running go test ./internal/crew" || lines[2].Tone != ToneBlue {
		t.Fatalf("tool line = %+v, want blue Running go test ./internal/crew", lines[2])
	}
}

func TestBuildItemsSectionsOrderAndSplit(t *testing.T) {
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	workers := []Worker{
		{Worker: model.Worker{ID: "w-merged", Name: "merged", Group: model.WorkDone, Chip: "merged", Since: now.Add(-30 * time.Minute)}, State: model.LaneMerged},
		{Worker: model.Worker{ID: "w-idle", Name: "idle", Group: model.WorkMoving, Chip: "unknown", Since: now.Add(-5 * time.Minute)}, State: model.LaneIdle},
		{Worker: model.Worker{ID: "w-work", Name: "working", Group: model.WorkMoving, Chip: "working", Since: now.Add(-10 * time.Minute)}, State: model.LaneWorking},
		{Worker: model.Worker{ID: "w-ask", Name: "asking", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-2 * time.Minute)}, State: model.LaneNeedsYou},
	}
	feed := &flow.Feed{
		Subagents: []flow.Subagent{
			{ID: "s-done", Name: "done-sub", Start: now.Add(-4 * time.Minute), End: now.Add(-2 * time.Minute)},
			{ID: "s-run", Name: "running-sub", Start: now.Add(-1 * time.Minute)},
			{ID: "s-fail", Name: "failed-sub", Start: now.Add(-3 * time.Minute), End: now.Add(-1 * time.Minute), Failed: true},
		},
	}

	// Both sections present: every worker (needs-you pinned first, including done/idle)
	// precedes every subagent, and SplitSections divides them cleanly.
	items := BuildItems(workers, feed, now)
	wantKeys := []string{"w:w-ask", "w:w-work", "w:w-idle", "w:w-merged", "s:s-fail", "s:s-run", "s:s-done"}
	gotKeys := make([]string, len(items))
	for i, it := range items {
		gotKeys[i] = it.Key
	}
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("section order = %v, want %v", gotKeys, wantKeys)
	}
	ws, subs := SplitSections(items)
	if len(ws) != 4 || len(subs) != 3 {
		t.Fatalf("SplitSections = (%d workers, %d subagents), want (4, 3)", len(ws), len(subs))
	}

	// Workers only: subagents slice is empty.
	onlyW := BuildItems(workers, nil, now)
	if ws, subs := SplitSections(onlyW); len(ws) != 4 || len(subs) != 0 {
		t.Fatalf("workers-only SplitSections = (%d, %d), want (4, 0)", len(ws), len(subs))
	}

	// Subagents only: workers slice is empty.
	onlyS := BuildItems(nil, feed, now)
	if ws, subs := SplitSections(onlyS); len(ws) != 0 || len(subs) != 3 {
		t.Fatalf("subagents-only SplitSections = (%d, %d), want (0, 3)", len(ws), len(subs))
	}
}

func TestStateDurationsAndFormatting(t *testing.T) {
	now := time.Date(2026, 12, 1, 14, 42, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC) }

	// 1. Open-ended last state extends to now.
	openHist := []model.WorkerEvent{
		{State: model.LaneWorking, At: at(14, 2)},
		{State: model.LaneCI, At: at(14, 38)},
	}
	durs := StateDurations(openHist, model.LaneCI, at(14, 2), now)
	wantOpen := []StateDuration{
		{State: model.LaneWorking, Duration: 36 * time.Minute},
		{State: model.LaneCI, Duration: 4 * time.Minute},
	}
	if !slices.Equal(durs, wantOpen) {
		t.Fatalf("open-ended durations = %+v, want %+v", durs, wantOpen)
	}
	if got := FormatDurationSummary(durs); got != "Working 36m · CI 4m" {
		t.Fatalf("open-ended summary = %q, want %q", got, "Working 36m · CI 4m")
	}

	// Segment tooltips match the exact format for ended and ongoing states.
	segs, _, _ := BuildSegments(openHist, model.LaneCI, at(14, 2), at(14, 0), now)
	if len(segs) != 2 {
		t.Fatalf("open segs = %+v, want 2", segs)
	}
	if got := FormatSegmentTooltip(segs[0], time.UTC); got != "Working · 14:02 to 14:38 · 36m" {
		t.Fatalf("seg[0] tooltip = %q", got)
	}
	if got := FormatSegmentTooltip(segs[1], time.UTC); got != "CI · 14:38 to now · 4m" {
		t.Fatalf("seg[1] tooltip = %q", got)
	}
	if got := FormatGapTooltip(3 * time.Minute); got != "Idle · 3m" {
		t.Fatalf("gap tooltip = %q", got)
	}

	// 2. Merged tick terminates the preceding state and adds no duration after merge.
	mergedHist := []model.WorkerEvent{
		{State: model.LaneWorking, At: at(12, 0)},
		{State: model.LaneCI, At: at(13, 0)},
		{State: model.LanePROpen, At: at(13, 8)},
		{State: model.LaneIdle, At: at(13, 30)},
		{State: model.LaneWorking, At: at(13, 45)},
		{State: model.LaneMerged, At: at(13, 57)},
	}
	durs = StateDurations(mergedHist, model.LaneMerged, at(12, 0), now)
	wantMerged := []StateDuration{
		{State: model.LaneWorking, Duration: 72 * time.Minute},
		{State: model.LaneCI, Duration: 8 * time.Minute},
		{State: model.LanePROpen, Duration: 22 * time.Minute},
		{State: model.LaneIdle, Duration: 15 * time.Minute},
	}
	if !slices.Equal(durs, wantMerged) {
		t.Fatalf("merged durations = %+v, want %+v", durs, wantMerged)
	}
	if got := FormatDurationSummary(durs); got != "Working 1h 12m · CI 8m · PR open 22m · idle 15m" {
		t.Fatalf("merged summary = %q, want %q", got, "Working 1h 12m · CI 8m · PR open 22m · idle 15m")
	}

	// 3. History before the axis start is still counted in StateDurations and
	// kept unclipped on a straddling segment's From/To tooltip.
	axisStart := at(13, 42) // 1h window before now (14:42)
	earlyHist := []model.WorkerEvent{
		{State: model.LaneWorking, At: at(11, 30)}, // completely before axisStart (1h 30m)
		{State: model.LaneCI, At: at(13, 0)},       // completely before axisStart (20m)
		{State: model.LanePROpen, At: at(13, 20)},  // straddles axisStart (40m: 13:20..14:00)
		{State: model.LaneWorking, At: at(14, 0)},  // inside axis (42m: 14:00..14:42)
	}
	durs = StateDurations(earlyHist, model.LaneWorking, at(11, 30), now)
	wantEarly := []StateDuration{
		{State: model.LaneWorking, Duration: 132 * time.Minute},
		{State: model.LaneCI, Duration: 20 * time.Minute},
		{State: model.LanePROpen, Duration: 40 * time.Minute},
	}
	if !slices.Equal(durs, wantEarly) {
		t.Fatalf("before-axis durations = %+v, want %+v", durs, wantEarly)
	}
	segs, _, _ = BuildSegments(earlyHist, model.LaneWorking, at(11, 30), axisStart, now)
	if len(segs) != 2 || segs[0].State != model.LanePROpen || segs[0].Start != 0 {
		t.Fatalf("straddling segs = %+v", segs)
	}
	if got := FormatSegmentTooltip(segs[0], time.UTC); got != "PR open · 13:20 to 14:00 · 40m" {
		t.Fatalf("straddling seg tooltip = %q, want %q", got, "PR open · 13:20 to 14:00 · 40m")
	}

	// Clipping to start trims history older than the lane's start.
	clipped := StateDurations(earlyHist, model.LaneWorking, at(13, 30), now)
	wantClipped := []StateDuration{
		{State: model.LaneWorking, Duration: 42 * time.Minute},
		{State: model.LanePROpen, Duration: 30 * time.Minute},
	}
	if !slices.Equal(clipped, wantClipped) {
		t.Fatalf("clipped-to-start durations = %+v, want %+v", clipped, wantClipped)
	}

	// Mid-run Done gap counts as idle, while terminal Done stops the clock.
	gapHist := []model.WorkerEvent{
		{State: model.LaneWorking, At: at(14, 0)},
		{State: model.LaneDone, At: at(14, 10)},
		{State: model.LaneWorking, At: at(14, 13)},
		{State: model.LaneDone, At: at(14, 20)},
	}
	durs = StateDurations(gapHist, model.LaneDone, at(14, 0), now)
	wantGap := []StateDuration{
		{State: model.LaneWorking, Duration: 17 * time.Minute},
		{State: model.LaneIdle, Duration: 3 * time.Minute},
	}
	if !slices.Equal(durs, wantGap) {
		t.Fatalf("gap durations = %+v, want %+v", durs, wantGap)
	}

	// Tooltips spanning midnight or multiple days include short dates.
	prevDay := func(h, m int) time.Time { return time.Date(2026, 11, 30, h, m, 0, 0, time.UTC) }
	multiDaySeg := Seg{State: model.LaneWorking, From: prevDay(14, 0), To: at(14, 5)}
	if got := FormatSegmentTooltip(multiDaySeg, time.UTC); got != "Working · Nov 30 14:00 to Dec 1 14:05 · 1d" {
		t.Fatalf("multi-day tooltip = %q", got)
	}
	midnightOngoing := Seg{State: model.LaneWorking, From: prevDay(23, 50), To: time.Date(2026, 12, 1, 0, 15, 0, 0, time.UTC), Ongoing: true}
	if got := FormatSegmentTooltip(midnightOngoing, time.UTC); got != "Working · Nov 30 23:50 to now · 25m" {
		t.Fatalf("midnight ongoing tooltip = %q", got)
	}
	if got := FormatMergedTooltip(at(14, 41), now, time.UTC); got != "Merged · 14:41" {
		t.Fatalf("same-day merged tooltip = %q", got)
	}
	if got := FormatMergedTooltip(prevDay(14, 41), now, time.UTC); got != "Merged · Nov 30 14:41" {
		t.Fatalf("prev-day merged tooltip = %q", got)
	}

	// SummaryCache reuses cached output within the same second and refreshes on
	// second change or history update.
	var sc SummaryCache
	item := Item{
		State:   model.LaneCI,
		Start:   at(14, 2),
		History: openHist,
	}
	if got := sc.Get(item, now); got != "Working 36m · CI 4m" {
		t.Fatalf("cache initial = %q", got)
	}
	if got := sc.Get(item, now.Add(500*time.Millisecond)); got != "Working 36m · CI 4m" {
		t.Fatalf("cache same-second = %q", got)
	}
	if got := sc.Get(item, now.Add(time.Minute)); got != "Working 36m · CI 5m" {
		t.Fatalf("cache next-minute = %q", got)
	}
}
