package crew

import (
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestTriageGroupingAndOrdering(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }

	workers := []Worker{
		{Worker: model.Worker{ID: "merged", Name: "Restore split sizes"}, State: model.LaneMerged, Stage: fleet.StageMerged, PR: &model.PR{Number: 709, State: model.PRMerged}, StateSince: ago(48)},
		{Worker: model.Worker{ID: "queued", Name: "Docs: phone pairing"}, QueuedTask: true, WaitsFor: "ENG-3744", Ticket: "ENG-3749"},
		{Worker: model.Worker{ID: "working", Name: "Show model and effort"}, State: model.LaneWorking, Stage: fleet.StageWorking, StateSince: ago(22)},
		{Worker: model.Worker{ID: "failed", Name: "Keep scrollback"}, State: model.LaneFailed, Stage: fleet.StageCI, FailedChecks: []string{"test (linux)"}, PR: &model.PR{Number: 712, State: model.PROpen}, StateSince: ago(5)},
		{Worker: model.Worker{ID: "silent", Name: "Fold long tool output"}, State: model.LaneIdle, Stage: fleet.StageWorking, Idle: fleet.IdleSilent, StateSince: ago(6)},
		{Worker: model.Worker{ID: "asks", Name: "Ask before closing a tab"}, State: model.LaneNeedsYou, Stage: fleet.StageWorking, StateSince: ago(3)},
		{Worker: model.Worker{ID: "reported", Name: "Show unpushed work"}, State: model.LaneIdle, Stage: fleet.StageWorking, Idle: fleet.IdleReported, ReportLine: "Picker drawn, keys next", StateSince: ago(1)},
		{Worker: model.Worker{ID: "unpushed", Name: "Hold shutdown"}, State: model.LaneDone, Stage: fleet.StageWorking, Idle: fleet.IdleUnpushed, StateSince: ago(4)},
		{Worker: model.Worker{ID: "shell", Name: "Default worker model"}, State: model.LaneIdle, Stage: fleet.StageWorking, Idle: fleet.IdleShell, StateSince: ago(2)},
		{Worker: model.Worker{ID: "done-pr", Name: "Drop stale subagents"}, State: model.LaneDone, Stage: fleet.StagePR, PR: &model.PR{Number: 707, State: model.PROpen}, StateSince: ago(15)},
	}

	items := BuildItems(workers, nil, now)
	if !AnyNeedsYou(items, now) {
		t.Fatal("AnyNeedsYou = false, want true")
	}
	groups := TriageGroups(items, now)
	if len(groups) != 4 {
		t.Fatalf("groups = %d, want 4", len(groups))
	}
	wantBuckets := []TriageBucket{BucketNeedsYou, BucketInFlight, BucketQueued, BucketLanded}
	for i, b := range wantBuckets {
		if groups[i].Bucket != b {
			t.Errorf("group[%d].Bucket = %v, want %v", i, groups[i].Bucket, b)
		}
	}

	// Needs you: direct asks before silent.
	needIDs := itemIDs(groups[0].Items)
	if len(needIDs) != 2 || needIDs[0] != "asks" || needIDs[1] != "silent" {
		t.Fatalf("Needs you = %v, want [asks silent]", needIDs)
	}
	// In flight: failed first, then working, then reported/unpushed/shell.
	flightIDs := itemIDs(groups[1].Items)
	if len(flightIDs) != 5 || flightIDs[0] != "failed" || flightIDs[1] != "working" {
		t.Fatalf("In flight = %v, want failed first, working second (5 total)", flightIDs)
	}
	// Queued: queued task.
	if qIDs := itemIDs(groups[2].Items); len(qIDs) != 1 || qIDs[0] != "queued" {
		t.Fatalf("Queued = %v, want [queued]", qIDs)
	}
	// Landed today: merged and finished done (not unpushed/reported/silent).
	if landedIDs := itemIDs(groups[3].Items); len(landedIDs) != 2 {
		t.Fatalf("Landed = %v, want 2 items", landedIDs)
	}
}

func TestIdleReasonsAndStateSummary(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }

	cases := []struct {
		name string
		w    Worker
		want string
	}{
		{"working", Worker{State: model.LaneWorking, StateSince: ago(22)}, "working 22m"},
		{"plain idle", Worker{State: model.LaneIdle, StateSince: ago(4)}, "idle 4m"},
		{"reported", Worker{State: model.LaneIdle, Idle: fleet.IdleReported, ReportLine: "Picker drawn, keys next", StateSince: ago(1)}, "reported 1m: Picker drawn, keys next"},
		{"silent", Worker{State: model.LaneIdle, Idle: fleet.IdleSilent, StateSince: ago(3)}, "stopped 3m, no report"},
		{"unpushed", Worker{State: model.LaneDone, Idle: fleet.IdleUnpushed, StateSince: ago(4)}, "done 4m, not pushed"},
		{"bg shell", Worker{State: model.LaneIdle, Idle: fleet.IdleShell, StateSince: ago(2)}, "background shell 2m"},
		{"asks", Worker{State: model.LaneNeedsYou, StateSince: ago(3)}, "asks 3m"},
		{"failed check", Worker{State: model.LaneFailed, FailedChecks: []string{"test (linux)"}, PR: &model.PR{Number: 712, State: model.PROpen}, StateSince: ago(5)}, "test (linux) failed 5m · #712"},
		{"ci failed", Worker{State: model.LaneFailed, PR: &model.PR{Number: 712, State: model.PROpen, Checks: []model.Check{{State: model.CheckFail}}}, StateSince: ago(5)}, "CI failed 5m · #712"},
		{"ci running", Worker{State: model.LaneCI, StateSince: ago(4), PR: &model.PR{Number: 714, Checks: []model.Check{{State: model.CheckPass}, {State: model.CheckPass}, {State: model.CheckPending}}}}, "CI running 4m · 2 of 3 checks · #714"},
		{"green pr", Worker{State: model.LanePROpen, StateSince: ago(10), PR: &model.PR{Number: 714, State: model.PROpen, Checks: []model.Check{{State: model.CheckPass}}}}, "green 10m · #714"},
		{"queued with waits", Worker{QueuedTask: true, WaitsFor: "ENG-3744", StateSince: ago(7)}, "after ENG-3744 · 7m"},
		{"queued bare", Worker{QueuedTask: true, StateSince: ago(7)}, "queued 7m"},
		{"merged", Worker{State: model.LaneMerged, StateSince: ago(48), PR: &model.PR{Number: 709, State: model.PRMerged}}, "merged 48m · #709"},
		{"done pr", Worker{State: model.LaneDone, StateSince: ago(15), PR: &model.PR{Number: 707, State: model.PROpen}}, "done 15m · #707"},
	}
	for _, tc := range cases {
		if got := StateSummary(&tc.w, now); got != tc.want {
			t.Errorf("%s: StateSummary = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTimeboxOverNeverTrueOnFinished(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	workingOver := Worker{State: model.LaneWorking, Timebox: 45 * time.Minute, Elapsed: 52 * time.Minute}
	if !TimeboxOver(&workingOver, now) {
		t.Fatal("working worker past timebox should be TimeboxOver")
	}
	mergedOver := Worker{State: model.LaneMerged, Timebox: 45 * time.Minute, Elapsed: 52 * time.Minute}
	if TimeboxOver(&mergedOver, now) {
		t.Fatal("merged worker must never be TimeboxOver")
	}
	doneOver := Worker{State: model.LaneDone, Timebox: 45 * time.Minute, Elapsed: 60 * time.Minute}
	if TimeboxOver(&doneOver, now) {
		t.Fatal("done worker must never be TimeboxOver")
	}
}

func TestRoleModelTextAndStageTooltip(t *testing.T) {
	if got := RoleModelText("Engineer", "Opus high", model.ProviderClaude); got != "Engineer · Opus high" {
		t.Fatalf("RoleModelText = %q", got)
	}
	if got := RoleModelText("", "", model.ProviderClaude); got != "Claude" {
		t.Fatalf("RoleModelText provider fallback = %q", got)
	}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	w := Worker{State: model.LaneCI, Stage: fleet.StageCI, StateSince: now.Add(-4 * time.Minute), PR: &model.PR{Number: 714}}
	if got := StageTooltip(&w, 0, now); got != "Claimed · passed" {
		t.Fatalf("StageTooltip(0) = %q", got)
	}
	if got := StageTooltip(&w, 4, now); got != "CI · CI running 4m · #714" {
		t.Fatalf("StageTooltip(4) = %q", got)
	}
	if got := StageTooltip(&w, 5, now); got != "Merged · upcoming" {
		t.Fatalf("StageTooltip(5) = %q", got)
	}
}

func TestNextExpiryIncludesSilentAfterThreshold(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	now := t0.Add(90 * time.Second) // 30s before fleet.SilentAfter
	want := t0.Add(fleet.SilentAfter)

	items := BuildItems([]Worker{
		{Worker: model.Worker{ID: "w-silent", Name: "Quiet worker"}, State: model.LaneIdle, Stage: fleet.StageWorking, Idle: fleet.IdleSilent, StateSince: t0},
	}, nil, now)
	if got := NextExpiry(items, now); !got.Equal(want) {
		t.Fatalf("NextExpiry(before SilentAfter) = %v, want %v", got, want)
	}

	// Once past SilentAfter, no silent wakeup is needed.
	atThreshold := t0.Add(fleet.SilentAfter)
	if got := NextExpiry(items, atThreshold); !got.IsZero() {
		t.Fatalf("NextExpiry(at SilentAfter) = %v, want zero", got)
	}

	// Silent workers already at PR or later never escalate to Needs you.
	prItems := BuildItems([]Worker{
		{Worker: model.Worker{ID: "w-pr", Name: "PR worker"}, State: model.LaneIdle, Stage: fleet.StagePR, Idle: fleet.IdleSilent, StateSince: t0},
	}, nil, now)
	if got := NextExpiry(prItems, now); !got.IsZero() {
		t.Fatalf("NextExpiry(at StagePR) = %v, want zero", got)
	}
}

func TestLandedTodayLocalDate(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.FixedZone("UTC+2", 2*3600)
	t.Cleanup(func() { time.Local = oldLocal })

	// 22:30 UTC on Dec 8 is 00:30 local on Dec 9.
	now := time.Date(2026, 12, 8, 22, 30, 0, 0, time.UTC)
	todayLocal := time.Date(2026, 12, 8, 22, 10, 0, 0, time.UTC)       // 00:10 local Dec 9
	sameUTCPrevLocal := time.Date(2026, 12, 8, 21, 30, 0, 0, time.UTC) // 23:30 local Dec 8
	earlierDay := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)

	workers := []Worker{
		{Worker: model.Worker{ID: "today", Name: "Merged today"}, State: model.LaneMerged, PR: &model.PR{Number: 710, State: model.PRMerged, MergedAt: todayLocal}, StateSince: todayLocal},
		{Worker: model.Worker{ID: "polled-late", Name: "Merged before midnight, polled after"}, State: model.LaneMerged, PR: &model.PR{Number: 708, State: model.PRMerged, MergedAt: sameUTCPrevLocal}, StateSince: todayLocal, History: []model.WorkerEvent{{State: model.LaneMerged, At: todayLocal}}},
		{Worker: model.Worker{ID: "prev-local", Name: "Merged last night"}, State: model.LaneMerged, PR: &model.PR{Number: 709, State: model.PRMerged}, StateSince: sameUTCPrevLocal},
		{Worker: model.Worker{ID: "older", Name: "Merged two days ago"}, State: model.LaneMerged, PR: &model.PR{Number: 701, State: model.PRMerged}, StateSince: earlierDay},
		{Worker: model.Worker{ID: "undated", Name: "Merged undated"}, State: model.LaneMerged, PR: &model.PR{Number: 700, State: model.PRMerged}},
		{Worker: model.Worker{ID: "undated-since", Name: "Merged with only recent activity", Since: todayLocal}, State: model.LaneMerged, PR: &model.PR{Number: 699, State: model.PRMerged}, Activity: &model.Activity{UpdatedAt: todayLocal}},
		{Worker: model.Worker{ID: "undated-start", Name: "Merged with only start time"}, State: model.LaneMerged, PR: &model.PR{Number: 698, State: model.PRMerged}, StartedAt: todayLocal},
		{Worker: model.Worker{ID: "done-undated", Name: "Done with only start and activity", Since: todayLocal}, State: model.LaneDone, PR: &model.PR{Number: 697, State: model.PROpen}, StartedAt: todayLocal, Activity: &model.Activity{UpdatedAt: todayLocal}},
	}
	items := BuildItems(workers, nil, now)
	groups := TriageGroups(items, now)
	if len(groups) != 1 || groups[0].Bucket != BucketLanded {
		t.Fatalf("groups = %+v, want only BucketLanded", groups)
	}
	gotIDs := itemIDs(groups[0].Items)
	if len(gotIDs) != 1 || gotIDs[0] != "today" {
		t.Fatalf("Landed today = %v, want [today]", gotIDs)
	}
	if summary := LandedSummary(groups[0].Items); summary != "1 landed today: #710" {
		t.Fatalf("LandedSummary = %q, want %q", summary, "1 landed today: #710")
	}
	if LandedToday(Item{Subagent: &flow.Subagent{}, Updated: todayLocal}, now) {
		t.Fatal("undated subagent with only Updated must not count as landed today")
	}

	// Fleet projection must not turn recent activity or Lane.Start into a landing date.
	st := model.State{
		Workspaces: []model.Workspace{
			{ID: "lead", Name: "lead"},
			{ID: "w-merged-undated", Name: "merged-undated", Parent: "lead", Lane: model.Lane{Start: todayLocal}},
		},
		Activities: []model.Activity{
			{WorkspaceID: "w-merged-undated", PaneID: "p1", State: model.StateCompleted, UpdatedAt: todayLocal},
		},
		PRs: map[string]model.PR{
			"w-merged-undated": {Number: 696, State: model.PRMerged},
		},
	}
	g := fleet.Build(fleet.Input{State: st, Now: now, Orchestrator: "lead"})
	cw := Worker{Worker: model.Worker{ID: "w-merged-undated", Name: "merged-undated"}, State: model.LaneMerged, PR: &model.PR{Number: 696, State: model.PRMerged}}
	for _, l := range g.Lanes() {
		if l.Workspace == "w-merged-undated" {
			ApplyFleetLane(&cw, l)
		}
	}
	if LandedToday(BuildItems([]Worker{cw}, nil, now)[0], now) {
		t.Fatalf("merged worker projected without merge date or history must not count as landed today (StateSince=%v)", cw.StateSince)
	}
}

func itemIDs(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		if it.Worker != nil {
			out[i] = it.Worker.ID
		} else {
			out[i] = it.Key
		}
	}
	return out
}
