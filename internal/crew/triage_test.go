package crew

import (
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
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
		{"failed check", Worker{State: model.LaneFailed, FailedChecks: []string{"test (linux)"}, PR: &model.PR{Number: 712, State: model.PROpen}}, "test (linux) failed · #712"},
		{"ci running", Worker{State: model.LaneCI, StateSince: ago(4), PR: &model.PR{Number: 714, Checks: []model.Check{{State: model.CheckPass}, {State: model.CheckPass}, {State: model.CheckPending}}}}, "CI running 4m · 2 of 3 checks · #714"},
		{"queued", Worker{QueuedTask: true, WaitsFor: "ENG-3744"}, "after ENG-3744"},
		{"merged", Worker{State: model.LaneMerged, PR: &model.PR{Number: 709, State: model.PRMerged}}, "merged #709"},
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
