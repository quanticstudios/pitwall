package panel

import (
	"image"
	"math"
	"slices"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestBuildLaneSegments verifies lane segments and merged end ticks built from
// a worker's state history across a shared time axis.
func TestBuildLaneSegments(t *testing.T) {
	now := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)
	axisStart := now.Add(-2 * time.Hour)
	at := func(minsAgo int) time.Time { return now.Add(-time.Duration(minsAgo) * time.Minute) }

	// Multi-round PR worker ending in a merged tick 30 minutes ago.
	mergedHist := []model.WorkerEvent{
		{State: model.LaneWorking, At: at(90)},
		{State: model.LaneCI, At: at(75)},
		{State: model.LanePROpen, At: at(60)},
		{State: model.LaneFailed, At: at(54)},
		{State: model.LaneWorking, At: at(48)},
		{State: model.LaneCI, At: at(36)},
		{State: model.LaneMerged, At: at(30)},
	}
	segs, mergedPos, hasMerged := buildLaneSegments(mergedHist, model.LaneMerged, at(90), axisStart, now)
	if !hasMerged || math.Abs(float64(mergedPos-0.75)) > 1e-4 {
		t.Fatalf("merged = (%v, %v), want (true, 0.75)", hasMerged, mergedPos)
	}
	wantStates := []model.LaneState{model.LaneWorking, model.LaneCI, model.LanePROpen, model.LaneFailed, model.LaneWorking, model.LaneCI}
	if len(segs) != len(wantStates) {
		t.Fatalf("segs = %+v, want %d segments", segs, len(wantStates))
	}
	for i, w := range wantStates {
		if segs[i].State != w {
			t.Fatalf("seg[%d].State = %q, want %q", i, segs[i].State, w)
		}
	}
	if math.Abs(float64(segs[0].Start-0.25)) > 1e-4 || math.Abs(float64(segs[len(segs)-1].End-0.75)) > 1e-4 {
		t.Fatalf("segment bounds = [%v..%v], want [0.25..0.75]", segs[0].Start, segs[len(segs)-1].End)
	}

	// Active worker waiting on a question extends to now (1.0) with no merged tick.
	askHist := []model.WorkerEvent{
		{State: model.LaneWorking, At: at(24)},
		{State: model.LaneNeedsYou, At: at(6)},
	}
	segs, _, hasMerged = buildLaneSegments(askHist, model.LaneNeedsYou, at(24), axisStart, now)
	if hasMerged || len(segs) != 2 || segs[1].State != model.LaneNeedsYou || math.Abs(float64(segs[1].End-1.0)) > 1e-4 {
		t.Fatalf("needs-you segs = %+v, hasMerged = %v", segs, hasMerged)
	}

	// Done worker without merge stops at done timestamp with no merged tick.
	doneHist := []model.WorkerEvent{
		{State: model.LaneWorking, At: at(120)},
		{State: model.LanePROpen, At: at(96)},
		{State: model.LaneDone, At: at(90)},
	}
	segs, _, hasMerged = buildLaneSegments(doneHist, model.LaneDone, at(120), axisStart, now)
	if hasMerged || len(segs) != 2 || math.Abs(float64(segs[1].End-0.25)) > 1e-4 {
		t.Fatalf("done segs = %+v, hasMerged = %v", segs, hasMerged)
	}
}

func TestAxisSpanAdapts(t *testing.T) {
	now := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		ago   time.Duration
		span  time.Duration
		ticks []string
	}{
		{25 * time.Second, time.Minute, []string{"1m ago", "45s", "30s", "15s", "now"}},
		{22 * time.Minute, 30 * time.Minute, []string{"30m ago", "20m", "10m", "now"}},
		{100 * time.Minute, 2 * time.Hour, []string{"2h ago", "1h 30m", "1h", "30m", "now"}},
		{5 * time.Hour, 8 * time.Hour, []string{"8h ago", "6h", "4h", "2h", "now"}},
	} {
		span, ticks := axisSpan(now.Add(-tc.ago), now)
		if span != tc.span || !slices.Equal(ticks, tc.ticks) {
			t.Errorf("ago=%v: got (%v, %v), want (%v, %v)", tc.ago, span, ticks, tc.span, tc.ticks)
		}
	}
}

// TestQuestionAnswerButtonsSendRightText checks structured daemon answer
// buttons (Buttons -> proto.Press, non-menu Options -> 1-based digit,
// Answerable pending approval -> Allow/Deny disabled without CanAnswer,
// button-only form -> CrewFormAnswer) and confirms screen lines alone never
// fabricate answer buttons.
func TestQuestionAnswerButtonsSendRightText(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)

	askAt := now.Add(-4 * time.Minute)
	in := Input{
		Now:       now,
		Pane:      &model.Pane{ID: "lead", Provider: model.ProviderClaude},
		CanAnswer: true,
		CanPress:  true,
		Workers: []Worker{
			{
				Worker:  model.Worker{ID: "w-work", Name: "eng-3474-freeze-log", Group: model.WorkMoving, Chip: "working"},
				PaneID:  "p-work",
				State:   model.LaneWorking,
				History: []model.WorkerEvent{{State: model.LaneWorking, At: now.Add(-18 * time.Minute)}},
			},
			{
				Worker: model.Worker{ID: "w-ask", Name: "eng-3473-top-memory", Group: model.WorkNeedsYou, Chip: "1 for you", Since: askAt},
				PaneID: "p-ask",
				State:  model.LaneNeedsYou,
				Activity: &model.Activity{
					PaneID:      "p-ask",
					WorkspaceID: "w-ask",
					Provider:    model.ProviderClaude,
					State:       model.StateAwaitingInput,
					Detail:      "Should Top memory sit under Top CPU or replace swap?",
					UpdatedAt:   askAt,
				},
				Screen: []ScreenLine{
					{Text: "? Should Top memory sit under Top CPU or replace swap?", Tone: ToneYellow},
					{Text: "  1. Under Top CPU   2. Replace swap", Tone: ToneYellow},
				},
				History: []model.WorkerEvent{
					{State: model.LaneWorking, At: now.Add(-20 * time.Minute)},
					{State: model.LaneNeedsYou, At: askAt},
				},
			},
		},
	}

	// Needs-you worker is pinned to the top lane.
	items := buildCrewItems(&in)
	if len(items) != 2 || items[0].worker.ID != "w-ask" {
		t.Fatalf("crew order = %+v, want w-ask first", items)
	}

	// Screen lines with a numbered list alone must NOT produce answer buttons.
	if opts := questionOptions(&in.Workers[1], true, true); len(opts) != 0 {
		t.Fatalf("screen-only options = %+v, want none", opts)
	}

	var p Panel
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 800)), Now: now}
		p.Layout(gtx, th, in)
	}

	// Non-menu Activity.Options sends the 1-based digit, never the label text.
	in.Workers[1].Activity.Options = []string{"Under Top CPU", "Replace swap"}
	frame()

	lu := p.laneState("w:w-ask")
	if !lu.open {
		t.Fatal("needs-you lane did not auto-open")
	}
	if len(lu.optBtn) != 2 {
		t.Fatalf("option buttons = %d, want 2", len(lu.optBtn))
	}

	lu.optBtn[0].Click()
	frame()
	acts := p.Actions()
	if len(acts) != 1 || acts[0].Kind != CrewAnswer || acts[0].PaneID != "p-ask" || acts[0].Text != "1" || acts[0].Menu {
		t.Fatalf("option 1 action = %+v, want CrewAnswer digit %q", acts, "1")
	}

	lu.optBtn[1].Click()
	frame()
	acts = p.Actions()
	if len(acts) != 1 || acts[0].Kind != CrewAnswer || acts[0].Text != "2" || acts[0].Menu {
		t.Fatalf("option 2 action = %+v, want CrewAnswer digit %q", acts, "2")
	}

	// Free-text box sends typed text.
	lu.ed.SetText("Keep both rows")
	lu.sendBtn.Click()
	frame()
	acts = p.Actions()
	if len(acts) != 1 || acts[0].Kind != CrewSend || acts[0].PaneID != "p-ask" || acts[0].Text != "Keep both rows" {
		t.Fatalf("free-text action = %+v, want CrewSend %q", acts, "Keep both rows")
	}
	if lu.ed.Text() != "" {
		t.Fatalf("editor not cleared after send: %q", lu.ed.Text())
	}

	// Delivery feedback is keyed by workspace ID.
	p.SetSendFeedback("w-ask", "delivered", false)
	if lu.feedback != "delivered" || lu.feedbackErr {
		t.Fatalf("feedback = (%q, err=%v), want delivered", lu.feedback, lu.feedbackErr)
	}

	// Structured menu options (Activity.Buttons) mark Menu=true and carry Activity.UpdatedAt.
	in.Workers[1].Activity.Options = nil
	in.Workers[1].Activity.Buttons = []string{"Option A", "Option B"}
	frame()
	lu.optBtn[1].Click()
	frame()
	acts = p.Actions()
	if len(acts) != 1 || acts[0].Kind != CrewAnswer || acts[0].Text != "Option B" || !acts[0].Menu || acts[0].At != askAt.UnixNano() {
		t.Fatalf("menu option action = %+v, want Menu=true text %q", acts, "Option B")
	}

	// When CanPress is false, menu buttons stay disabled and clicks emit nothing.
	in.CanPress = false
	frame()
	lu.optBtn[0].Click()
	frame()
	if acts := p.Actions(); len(acts) != 0 {
		t.Fatalf("disabled menu button emitted %+v, want none", acts)
	}

	// Pending approval: disabled when CanAnswer is false; Allow/Deny omitted for non-answerable providers or chats.
	in.Workers[1].Activity.State = model.StatePendingApproval
	in.Workers[1].Activity.Buttons = nil
	in.CanAnswer = false
	opts := questionOptions(&in.Workers[1], false, false)
	if len(opts) != 2 || !opts[0].Disabled || !opts[1].Disabled || !opts[0].Approval || !opts[1].Approval {
		t.Fatalf("disabled approval options = %+v, want 2 disabled approval buttons", opts)
	}
	frame()
	lu.optBtn[1].Click()
	frame()
	if acts := p.Actions(); len(acts) != 0 {
		t.Fatalf("disabled approval click emitted %+v, want none", acts)
	}
	nonAns := in.Workers[1]
	nonAns.Activity = &model.Activity{PaneID: "p-ask", Provider: model.ProviderTerminal, State: model.StatePendingApproval}
	if opts := questionOptions(&nonAns, true, true); len(opts) != 0 {
		t.Fatalf("non-answerable provider options = %+v, want none", opts)
	}
	chatWorker := in.Workers[1]
	chatWorker.ChatID = "c-ask"
	if opts := questionOptions(&chatWorker, true, true); len(opts) != 0 {
		t.Fatalf("chat worker approval options = %+v, want none", opts)
	}

	// Button-only waiting pitwall form emits CrewFormAnswer, never CrewSend.
	in.Workers[1].FormID = "deploy-form"
	in.Workers[1].FormTitle = "Deploy staging?"
	in.Workers[1].FormButtons = []FormButton{{ID: "deploy", Label: "Deploy"}, {ID: "cancel", Label: "Cancel", Cancel: true}}
	frame()
	lu.optBtn[0].Click()
	frame()
	acts = p.Actions()
	if len(acts) != 1 || acts[0].Kind != CrewFormAnswer || acts[0].FormID != "deploy-form" || acts[0].FormButtonID != "deploy" || acts[0].FormCancel {
		t.Fatalf("form button action = %+v, want CrewFormAnswer deploy", acts)
	}
}

// TestCrewCapsFinishedSubagentsAndBoundsAxis checks that old finished
// subagents are capped and do not stretch a short live run's time axis to days.
func TestCrewCapsFinishedSubagentsAndBoundsAxis(t *testing.T) {
	now := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)
	in := Input{
		Now: now,
		Workers: []Worker{
			{
				Worker:    model.Worker{ID: "w-live", Name: "live", Group: model.WorkMoving, Chip: "working"},
				State:     model.LaneWorking,
				StartedAt: now.Add(-20 * time.Minute),
				History:   []model.WorkerEvent{{State: model.LaneWorking, At: now.Add(-20 * time.Minute)}},
			},
			{
				Worker:    model.Worker{ID: "w-old", Name: "old-merged", Group: model.WorkDone, Chip: "merged"},
				State:     model.LaneMerged,
				StartedAt: now.Add(-72 * time.Hour),
				History:   []model.WorkerEvent{{State: model.LaneWorking, At: now.Add(-72 * time.Hour)}, {State: model.LaneMerged, At: now.Add(-70 * time.Hour)}},
			},
		},
		Feed: &flow.Feed{
			Subagents: []flow.Subagent{
				{ID: "r1", Name: "running", Start: now.Add(-5 * time.Minute)},
				{ID: "d1", Name: "done-1", Start: now.Add(-60 * time.Hour), End: now.Add(-59 * time.Hour)},
				{ID: "d2", Name: "done-2", Start: now.Add(-50 * time.Hour), End: now.Add(-49 * time.Hour)},
				{ID: "d3", Name: "done-3", Start: now.Add(-40 * time.Hour), End: now.Add(-39 * time.Hour)},
				{ID: "d4", Name: "done-4", Start: now.Add(-30 * time.Minute), End: now.Add(-25 * time.Minute)},
				{ID: "d5", Name: "done-5", Start: now.Add(-15 * time.Minute), End: now.Add(-10 * time.Minute)},
			},
		},
	}
	items := buildCrewItems(&in)
	var subIDs []string
	for _, it := range items {
		if it.subagent != nil {
			subIDs = append(subIDs, it.subagent.ID)
		}
	}
	// Running subagent + latest 3 finished subagents (d5, d4, d3).
	if len(subIDs) != 4 || !slices.Contains(subIDs, "r1") || !slices.Contains(subIDs, "d5") || !slices.Contains(subIDs, "d4") || !slices.Contains(subIDs, "d3") || slices.Contains(subIDs, "d1") {
		t.Fatalf("subagent lanes = %v, want r1 + latest 3 finished (d3, d4, d5)", subIDs)
	}
	earliest := crewAxisEarliest(items, now)
	span, _ := axisSpan(earliest, now)
	if span > 2*time.Hour {
		t.Fatalf("axis span = %v (earliest %v ago), old finished items stretched live 20m run", span, now.Sub(earliest))
	}
}

// TestCrewOpenTabAndKillConfirm checks expanding a working lane, Open tab, and
// two-step Kill confirmation.
func TestCrewOpenTabAndKillConfirm(t *testing.T) {
	th := theme.Dark()
	now := time.Now()
	in := Input{
		Now:  now,
		Pane: &model.Pane{ID: "lead", Provider: model.ProviderClaude},
		Workers: []Worker{
			{Worker: model.Worker{ID: "w1", Name: "worker-1", Group: model.WorkMoving, Chip: "working"}, PaneID: "p1", State: model.LaneWorking, StartedAt: now.Add(-10 * time.Minute)},
		},
		Feed: &flow.Feed{
			Subagents: []flow.Subagent{{ID: "sub1", Name: "recon", Type: "Explore", Start: now.Add(-5 * time.Minute)}},
		},
	}
	var p Panel
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 800)), Now: now}
		p.Layout(gtx, th, in)
	}
	frame()

	lu := p.laneState("w:w1")
	if lu.open {
		t.Fatal("working lane should start closed")
	}
	lu.btn.Click()
	frame()
	if !lu.open {
		t.Fatal("clicking working lane did not open it")
	}
	if !slices.Contains(p.OpenPanes(), "p1") {
		t.Fatalf("OpenPanes = %v, want p1", p.OpenPanes())
	}

	// Open tab emits CrewOpen.
	lu.openBtn.Click()
	frame()
	acts := p.Actions()
	if len(acts) != 1 || acts[0].Kind != CrewOpen || acts[0].WorkspaceID != "w1" {
		t.Fatalf("Open tab action = %+v, want CrewOpen w1", acts)
	}

	// First Kill click arms confirm without emitting CrewKill.
	lu.killBtn.Click()
	frame()
	if !lu.confirmKill || len(p.Actions()) != 0 {
		t.Fatalf("first Kill click: confirmKill=%v actions=%+v", lu.confirmKill, p.Actions())
	}

	// Cancel disarms without killing.
	lu.killNoBtn.Click()
	frame()
	if lu.confirmKill || len(p.Actions()) != 0 {
		t.Fatalf("Cancel click: confirmKill=%v actions=%+v", lu.confirmKill, p.Actions())
	}

	// Kill -> Confirm kill emits CrewKill.
	lu.killBtn.Click()
	frame()
	lu.killYesBtn.Click()
	frame()
	acts = p.Actions()
	if len(acts) != 1 || acts[0].Kind != CrewKill || acts[0].WorkspaceID != "w1" {
		t.Fatalf("Confirm kill action = %+v, want CrewKill w1", acts)
	}
}
