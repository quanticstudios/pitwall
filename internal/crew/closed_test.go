package crew

import (
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// TestClosedWorkers: a worker that finished today stays in Landed today once
// its tab closed, and a planned one that did not finish is queued work again.
func TestClosedWorkers(t *testing.T) {
	now := time.Date(2026, 12, 31, 17, 40, 0, 0, time.Local)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	closed := func(id string, st model.LaneState, at time.Time) model.ClosedTab {
		return model.ClosedTab{ID: "c-" + id, ClosedAt: at, End: model.WorkerEvent{State: st, At: at},
			Tab: model.Workspace{ID: id, Name: id, Parent: "lead"}}
	}
	other := closed("other", model.LaneDone, ago(time.Hour))
	other.Tab.Parent = "someone"
	open := closed("open", model.LanePROpen, ago(4*time.Minute))
	open.PR = 12
	st := &model.State{
		Workspaces: []model.Workspace{{ID: "lead"}, {ID: "reopened", Parent: "lead"}},
		Closed: []model.ClosedTab{
			closed("old-blocked", model.LaneNeedsYou, ago(48*time.Hour)),
			closed("old-waited", model.LaneFailed, ago(48*time.Hour)),
			closed("yesterday", model.LaneDone, ago(24*time.Hour)),
			closed("unknown", "", ago(time.Hour)), // closed by an older daemon
			closed("reopened", model.LaneDone, ago(time.Hour)),
			closed("killed", model.LaneWorking, ago(time.Hour)), // no plan asks for it
			other,
			closed("done", model.LaneDone, ago(20*time.Minute)),
			closed("landed", model.LanePROpen, ago(15*time.Minute)),
			open,
			closed("blocked", model.LaneNeedsYou, ago(3*time.Minute)),
		},
		Fleet: map[string]model.FleetPlan{"lead": {Tasks: []model.FleetTask{
			{ID: "a", Ticket: "ENG-1", Title: "Blocked one", Workspace: "blocked"},
			{ID: "b", Ticket: "ENG-2", Workspace: "open"},
			{ID: "c", Ticket: "ENG-3", Workspace: "landed", Landed: ago(10 * time.Minute)},
			{ID: "d", Ticket: "ENG-4", Workspace: "old-blocked"},
			{ID: "e", Ticket: "ENG-5", Workspace: "old-waited"},
			{ID: "f", Ticket: "ENG-6", WaitsFor: []model.FleetWait{{Task: "e"}}},
		}}},
	}
	ws := ClosedWorkers(st, "lead", now)
	want := map[string]string{
		"blocked":    "blocked, tab closed 3m",
		"open":       "PR #12 open, tab closed 4m",
		"old-waited": "failed, tab closed 2d",
		"landed":     "merged 10m",
		"done":       "done 20m",
	}
	var ids []string
	for _, w := range ws {
		ids = append(ids, w.ID)
		if got := StateSummary(&w, now); got != want[w.ID] {
			t.Errorf("%s reads %q, want %q", w.ID, got, want[w.ID])
		}
	}
	if !slices.Equal(ids, []string{"blocked", "open", "landed", "done", "old-waited"}) {
		t.Fatalf("closed workers %v", ids)
	}
	if ws[0].Title != "Blocked one" || ws[0].Ticket != "ENG-1" {
		t.Errorf("title %q, ticket %q", ws[0].Title, ws[0].Ticket)
	}
	items := BuildItems(ws, nil, now)
	if AnyNeedsYou(items, now) {
		t.Error("a closed worker asks for an answer nobody can give")
	}
	got := map[TriageBucket]int{}
	for _, g := range TriageGroups(items, now) {
		if g.Bucket == BucketQueued {
			if s := QueuedSummary(append(g.Items, Item{Worker: &Worker{QueuedTask: true}})); s != "1 waiting to start, 3 stopped early" {
				t.Errorf("folded queue reads %q", s)
			}
		}
		got[g.Bucket] = len(g.Items)
	}
	if len(got) != 2 || got[BucketQueued] != 3 || got[BucketLanded] != 2 {
		t.Errorf("groups %v, want 3 queued and 2 landed", got)
	}
}

// TestDoneWithReportIsFinished: DONE after a report lands a worker; a report
// without DONE keeps it in flight.
func TestDoneWithReportIsFinished(t *testing.T) {
	now := time.Now()
	w := Worker{State: model.LaneDone, Idle: fleet.IdleReported, ReportLine: "All six points are done", StateSince: now.Add(-2 * time.Minute),
		Activity: &model.Activity{State: model.StateCompleted, ReportStatus: model.ReportDone}}
	if !IsFinished(&w, now) || StateSummary(&w, now) != "done 2m" {
		t.Errorf("finished %v, reads %q", IsFinished(&w, now), StateSummary(&w, now))
	}
	w.Activity.ReportStatus = ""
	if IsFinished(&w, now) || StateSummary(&w, now) != "reported 2m: All six points are done" {
		t.Errorf("without DONE: finished %v, reads %q", IsFinished(&w, now), StateSummary(&w, now))
	}
}
