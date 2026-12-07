package panel

import (
	"image"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestAnswerAction(t *testing.T) {
	now := time.Now()
	w := &Worker{Worker: model.Worker{ID: "worker"}, PaneID: "pane", Activity: &model.Activity{UpdatedAt: now}}
	base := CrewAction{Kind: CrewAnswer, WorkspaceID: w.ID, PaneID: w.PaneID, At: now.UnixNano()}
	approval := base
	approval.Approval, approval.Allow = true, true
	menu := base
	menu.Menu, menu.Text = true, "Continue"
	form := CrewAction{Kind: CrewFormAnswer, WorkspaceID: w.ID, PaneID: w.PaneID, FormID: "form", FormButtonID: "cancel", FormCancel: true}
	for _, tc := range []struct {
		option crew.Option
		want   CrewAction
	}{
		{crew.Option{Approval: true, Allow: true}, approval},
		{crew.Option{Menu: true, SendText: "Continue"}, menu},
		{crew.Option{FormID: "form", FormButtonID: "cancel", FormCancel: true}, form},
	} {
		if got := AnswerAction(w, tc.option); got != tc.want {
			t.Errorf("option %+v produced %+v, want %+v", tc.option, got, tc.want)
		}
	}
}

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
	if len(items) != 2 || items[0].Worker.ID != "w-ask" {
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

// TestCrewCapsFinishedSubagentsAndBoundsAxis checks that finished subagents
// older than the recency window drop out (unless part of the current turn),
// recent finished subagents are capped at maxFinishedSubagents, the Crew tab
// count equals the drawn lanes, and old finished workers do not stretch a
// short live run's time axis to days.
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
			Turns: []flow.Turn{
				{Prompt: "old turn", Start: now.Add(-60 * time.Hour), End: now.Add(-38 * time.Hour), Subagents: []int{1, 2, 3}},
				{Prompt: "recent turn", Start: now.Add(-90 * time.Minute), Subagents: []int{4, 5, 6, 7}, Calls: []flow.Call{{Time: now.Add(-2 * time.Minute), Tool: "Bash"}}},
			},
			Subagents: []flow.Subagent{
				{ID: "r1", Name: "running", Start: now.Add(-5 * time.Minute)},
				{ID: "old1", Name: "old-1", Start: now.Add(-60 * time.Hour), End: now.Add(-59 * time.Hour)},
				{ID: "old2", Name: "old-2", Start: now.Add(-50 * time.Hour), End: now.Add(-49 * time.Hour)},
				{ID: "old3", Name: "old-3", Start: now.Add(-40 * time.Hour), End: now.Add(-39 * time.Hour)},
				{ID: "rec1", Name: "recent-1", Start: now.Add(-90 * time.Minute), End: now.Add(-80 * time.Minute)},
				{ID: "rec2", Name: "recent-2", Start: now.Add(-50 * time.Minute), End: now.Add(-45 * time.Minute)},
				{ID: "rec3", Name: "recent-3", Start: now.Add(-30 * time.Minute), End: now.Add(-25 * time.Minute)},
				{ID: "rec4", Name: "recent-4", Start: now.Add(-15 * time.Minute), End: now.Add(-10 * time.Minute)},
			},
		},
	}
	items := buildCrewItems(&in)
	var subIDs []string
	for _, it := range items {
		if it.Subagent != nil {
			subIDs = append(subIDs, it.Subagent.ID)
		}
	}
	// Running subagent + latest 3 recent finished subagents (rec4, rec3, rec2);
	// old1..old3 drop out for age and rec1 drops out for maxFinishedSubagents.
	if len(subIDs) != 4 || !slices.Contains(subIDs, "r1") || !slices.Contains(subIDs, "rec4") || !slices.Contains(subIDs, "rec3") || !slices.Contains(subIDs, "rec2") || slices.Contains(subIDs, "rec1") || slices.Contains(subIDs, "old3") {
		t.Fatalf("subagent lanes = %v, want r1 + latest 3 recent finished (rec2, rec3, rec4)", subIDs)
	}
	// Tab count must equal the exact number of drawn lanes (2 workers + 4 subagents = 6).
	tabs := tabsForCrew(&in, items)
	if len(tabs) == 0 || tabs[0].view != ViewCrew || tabs[0].count != "6" || len(items) != 6 {
		t.Fatalf("tabs = %+v, drawn items = %d, want Crew count 6", tabs, len(items))
	}
	earliest := crewAxisEarliest(items, now)
	span, _ := axisSpan(earliest, now)
	if span > 2*time.Hour {
		t.Fatalf("axis span = %v (earliest %v ago), old finished items stretched live 20m run", span, now.Sub(earliest))
	}

	// A finished subagent older than finishedSubagentWindow stays visible while
	// its turn is still actively running (last activity within 2 hours).
	curTurnIn := Input{
		Now: now,
		Feed: &flow.Feed{
			Turns: []flow.Turn{
				{Prompt: "yesterday", Start: now.Add(-20 * time.Hour), End: now.Add(-19 * time.Hour), Subagents: []int{0}},
				{Prompt: "long active turn", Start: now.Add(-3 * time.Hour), Subagents: []int{1}, Calls: []flow.Call{{Time: now.Add(-10 * time.Minute), Tool: "Bash"}}},
			},
			Subagents: []flow.Subagent{
				{ID: "stale-prev", Name: "yesterday", Start: now.Add(-20 * time.Hour), End: now.Add(-19*time.Hour - 30*time.Minute)},
				{ID: "cur-turn", Name: "current turn", Start: now.Add(-3 * time.Hour), End: now.Add(-2*time.Hour - 30*time.Minute)},
			},
		},
	}
	curItems := buildCrewItems(&curTurnIn)
	if len(curItems) != 1 || curItems[0].Subagent == nil || curItems[0].Subagent.ID != "cur-turn" {
		t.Fatalf("current-turn items = %+v, want only cur-turn", curItems)
	}
}

// TestCrewStaleUnclosedTurnAndRunningSubagent verifies that an unclosed turn
// or running subagent left behind when an agent is killed drops out once its
// last activity is older than finishedSubagentWindow, while a long-running
// subagent with recent tool calls stays visible.
func TestCrewStaleUnclosedTurnAndRunningSubagent(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

	// Killed mid-turn 20h ago: Turn.End is zero, but last activity is >2h ago.
	killedTurn := Input{
		Now: now,
		Feed: &flow.Feed{
			Turns: []flow.Turn{{
				Prompt:    "killed turn",
				Start:     now.Add(-21 * time.Hour),
				Subagents: []int{0},
				Calls:     []flow.Call{{Time: now.Add(-20 * time.Hour), Tool: "Bash"}},
			}},
			Subagents: []flow.Subagent{{
				ID:    "done-in-killed-turn",
				Name:  "finished before kill",
				Start: now.Add(-21 * time.Hour),
				End:   now.Add(-20*time.Hour - 30*time.Minute),
			}},
		},
	}
	if items := buildCrewItems(&killedTurn); len(items) != 0 || killedTurn.HasCrew() {
		t.Fatalf("killed unclosed turn kept %d items (HasCrew=%v), want 0/false", len(items), killedTurn.HasCrew())
	}

	// Killed mid-subagent 20h ago: Subagent.End is zero, last call >2h ago.
	killedSub := Input{
		Now: now,
		Feed: &flow.Feed{
			Subagents: []flow.Subagent{{
				ID:    "killed-running",
				Name:  "orphaned subagent",
				Start: now.Add(-20 * time.Hour),
				Calls: []flow.Call{{Time: now.Add(-19*time.Hour - 50*time.Minute), Tool: "Read"}},
			}},
		},
	}
	if items := buildCrewItems(&killedSub); len(items) != 0 || killedSub.HasCrew() {
		t.Fatalf("killed running subagent kept %d items (HasCrew=%v), want 0/false", len(items), killedSub.HasCrew())
	}

	// Long-running subagent started 3h ago with a recent tool call 15m ago stays live.
	activeLongSub := Input{
		Now: now,
		Feed: &flow.Feed{
			Subagents: []flow.Subagent{{
				ID:    "active-long",
				Name:  "long running subagent",
				Start: now.Add(-3 * time.Hour),
				Calls: []flow.Call{{Time: now.Add(-15 * time.Minute), Tool: "Bash", Running: true}},
			}},
		},
	}
	items := buildCrewItems(&activeLongSub)
	if len(items) != 1 || !activeLongSub.HasCrew() || items[0].Subagent.ID != "active-long" {
		t.Fatalf("active long running subagent = %+v (HasCrew=%v), want active-long", items, activeLongSub.HasCrew())
	}

	// Running subagent with no Calls started 3h ago stays live while its parent
	// chat turn is still active (e.g. another call 15m ago), and expires once
	// both the subagent and turn have been quiet for >2h.
	liveTurnLongSub := Input{
		Now: now,
		Feed: &flow.Feed{
			Turns: []flow.Turn{{
				Prompt:    "long turn",
				Start:     now.Add(-3 * time.Hour),
				Subagents: []int{0},
				Calls:     []flow.Call{{Time: now.Add(-15 * time.Minute), Tool: "Bash"}},
			}},
			Subagents: []flow.Subagent{{
				ID:    "no-calls-sub",
				Name:  "blocked on one call",
				Start: now.Add(-3 * time.Hour),
			}},
		},
	}
	items = buildCrewItems(&liveTurnLongSub)
	if len(items) != 1 || !liveTurnLongSub.HasCrew() || items[0].Subagent.ID != "no-calls-sub" {
		t.Fatalf("running subagent in active turn = %+v (HasCrew=%v), want no-calls-sub", items, liveTurnLongSub.HasCrew())
	}
	liveTurnLongSub.Feed.Turns[0].Calls[0].Time = now.Add(-2*time.Hour - 10*time.Minute)
	if items := buildCrewItems(&liveTurnLongSub); len(items) != 0 || liveTurnLongSub.HasCrew() {
		t.Fatalf("running subagent after both subagent and turn quiet >2h = %+v (HasCrew=%v), want empty/false", items, liveTurnLongSub.HasCrew())
	}
}

// TestCrewIdleWorkerDoesNotStretchAxis verifies a worker idle since yesterday
// does not count as live in crewAxisEarliest or stretch a short live run (or
// an idle-only view) to a day-wide axis.
func TestCrewIdleWorkerDoesNotStretchAxis(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

	// Live 20m worker alongside a worker idle for 24h keeps a 30m axis.
	mixed := Input{
		Now: now,
		Workers: []Worker{
			{
				Worker:    model.Worker{ID: "w-live", Name: "live", Group: model.WorkMoving, Chip: "working"},
				State:     model.LaneWorking,
				StartedAt: now.Add(-20 * time.Minute),
				History:   []model.WorkerEvent{{State: model.LaneWorking, At: now.Add(-20 * time.Minute)}},
			},
			{
				Worker:    model.Worker{ID: "w-idle", Name: "idle-yesterday", Group: model.WorkMoving, Chip: "unknown"},
				State:     model.LaneIdle,
				StartedAt: now.Add(-24 * time.Hour),
				History:   []model.WorkerEvent{{State: model.LaneIdle, At: now.Add(-24 * time.Hour)}},
			},
		},
	}
	items := buildCrewItems(&mixed)
	span, _ := axisSpan(crewAxisEarliest(items, now), now)
	if span != 20*time.Minute {
		t.Fatalf("live+old-idle axis span = %v, want 20m", span)
	}

	// Only a worker idle for 24h stays bounded to 4h instead of stretching to 1d.
	idleOnly := Input{
		Now: now,
		Workers: []Worker{{
			Worker:    model.Worker{ID: "w-idle", Name: "idle-yesterday", Group: model.WorkMoving, Chip: "unknown"},
			State:     model.LaneIdle,
			StartedAt: now.Add(-24 * time.Hour),
			History:   []model.WorkerEvent{{State: model.LaneIdle, At: now.Add(-24 * time.Hour)}},
		}},
	}
	span, _ = axisSpan(crewAxisEarliest(buildCrewItems(&idleOnly), now), now)
	if span != 4*time.Hour {
		t.Fatalf("idle-only axis span = %v, want 4h", span)
	}
}

// TestCrewHidesWhenOnlyStaleSubagents verifies that when all finished
// subagents are older than the recency window and there are no workers, no
// lanes are built, the Crew tab disappears, and Panel falls back to Changes.
func TestCrewHidesWhenOnlyStaleSubagents(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	in := Input{
		Now:  now,
		Pane: &model.Pane{ID: "p1", Provider: model.ProviderClaude},
		Git:  true,
		Feed: &flow.Feed{
			Turns: []flow.Turn{
				{Prompt: "review PRs", Start: now.Add(-21 * time.Hour), End: now.Add(-20 * time.Hour), Subagents: []int{0, 1, 2}},
			},
			Subagents: []flow.Subagent{
				{ID: "s1", Name: "Review PRs", Start: now.Add(-21 * time.Hour), End: now.Add(-20*time.Hour - 40*time.Minute)},
				{ID: "s2", Name: "Review PR 619", Start: now.Add(-20*time.Hour - 30*time.Minute), End: now.Add(-20*time.Hour - 20*time.Minute)},
				{ID: "s3", Name: "Finish review", Start: now.Add(-20*time.Hour - 15*time.Minute), End: now.Add(-20*time.Hour - 5*time.Minute)},
			},
		},
	}
	items := buildCrewItems(&in)
	if len(items) != 0 {
		t.Fatalf("stale subagents produced %d items, want 0", len(items))
	}
	if in.HasCrew() {
		t.Fatal("HasCrew = true for stale subagents only, want false")
	}
	tabs := tabsForCrew(&in, items)
	if len(tabs) != 1 || tabs[0].view != ViewChanges {
		t.Fatalf("tabs = %+v, want only Changes", tabs)
	}
	var p Panel
	p.SetView(ViewCrew)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 800)), Now: now}
	p.Layout(gtx, theme.Dark(), in)
	if p.View() != ViewChanges {
		t.Fatalf("panel view = %q, want changes when Crew disappears", p.View())
	}
}

// TestCrewLegendEntries verifies the legend lists only states present in the
// drawn lanes (including done and idle) and hides when it would say nothing new.
func TestCrewLegendEntries(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	at := func(minsAgo int) time.Time { return now.Add(-time.Duration(minsAgo) * time.Minute) }
	statesFor := func(in Input) []model.LaneState {
		in.Now = now
		items := buildCrewItems(&in)
		span, _ := axisSpan(crewAxisEarliest(items, now), now)
		axisStart := now.Add(-span)
		segs := make([][]laneSeg, len(items))
		merged := make([]bool, len(items))
		for i, it := range items {
			segs[i], _, merged[i] = buildLaneSegments(it.History, it.State, it.Start, axisStart, now)
		}
		var out []model.LaneState
		for _, e := range crewLegendEntries(items, segs, merged) {
			out = append(out, e.State)
		}
		return out
	}

	// Only working lanes: spinner already indicates working, so legend hides.
	if got := statesFor(Input{
		Workers: []Worker{{Worker: model.Worker{ID: "w1", Name: "work"}, State: model.LaneWorking, StartedAt: at(10)}},
		Feed:    &flow.Feed{Subagents: []flow.Subagent{{ID: "s1", Name: "sub", Start: at(3)}}},
	}); len(got) != 0 {
		t.Fatalf("working-only legend = %v, want hidden", got)
	}

	// Only needs-you with no prior segment: banner and open drawer label it, so legend hides.
	if got := statesFor(Input{
		Workers: []Worker{{Worker: model.Worker{ID: "w1", Name: "ask"}, State: model.LaneNeedsYou, StartedAt: at(5)}},
	}); len(got) != 0 {
		t.Fatalf("needs-you-only legend = %v, want hidden", got)
	}

	// Idle workers alone: legend labels the muted idle bars.
	if got := statesFor(Input{
		Workers: []Worker{{Worker: model.Worker{ID: "w1", Name: "idle", Group: model.WorkMoving, Chip: "unknown"}, State: model.LaneIdle, StartedAt: at(10)}},
	}); !slices.Equal(got, []model.LaneState{model.LaneIdle}) {
		t.Fatalf("idle-only legend = %v, want [idle]", got)
	}

	// Mixed fleet with CI, PR open, merged, idle, and a finished subagent (no failed, no needs-you).
	got := statesFor(Input{
		Workers: []Worker{
			{
				Worker:    model.Worker{ID: "w-ci", Name: "ci"},
				State:     model.LaneCI,
				StartedAt: at(20),
				History:   []model.WorkerEvent{{State: model.LaneWorking, At: at(20)}, {State: model.LaneCI, At: at(5)}},
			},
			{
				Worker:    model.Worker{ID: "w-pr", Name: "pr"},
				State:     model.LanePROpen,
				StartedAt: at(30),
				History:   []model.WorkerEvent{{State: model.LaneWorking, At: at(30)}, {State: model.LanePROpen, At: at(10)}},
			},
			{
				Worker:    model.Worker{ID: "w-m", Name: "merged"},
				State:     model.LaneMerged,
				StartedAt: at(40),
				History:   []model.WorkerEvent{{State: model.LaneWorking, At: at(40)}, {State: model.LaneMerged, At: at(15)}},
			},
			{
				Worker:    model.Worker{ID: "w-idle", Name: "idle", Group: model.WorkMoving, Chip: "unknown"},
				State:     model.LaneIdle,
				StartedAt: at(12),
			},
		},
		Feed: &flow.Feed{
			Subagents: []flow.Subagent{{ID: "s1", Name: "recon", Start: at(8), End: at(3)}},
		},
	})
	want := []model.LaneState{model.LaneWorking, model.LaneCI, model.LanePROpen, model.LaneMerged, model.LaneDone, model.LaneIdle}
	if !slices.Equal(got, want) {
		t.Fatalf("mixed legend = %v, want %v", got, want)
	}
}

// TestCrewIdleWorkerSortsBelowWorking checks that an idle worker (even when
// WorkRail sets Group=WorkMoving, Chip="unknown") does not sort ahead of an
// active working lane or spin as working.
func TestCrewIdleWorkerSortsBelowWorking(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	in := Input{
		Now: now,
		Workers: []Worker{
			{Worker: model.Worker{ID: "w-idle", Name: "idle", Group: model.WorkMoving, Chip: "unknown", Since: now.Add(-2 * time.Minute)}, State: model.LaneIdle},
			{Worker: model.Worker{ID: "w-work", Name: "work", Group: model.WorkMoving, Chip: "working", Since: now.Add(-10 * time.Minute)}, State: model.LaneWorking},
		},
	}
	items := buildCrewItems(&in)
	if len(items) != 2 || items[0].Worker.ID != "w-work" || items[1].Worker.ID != "w-idle" {
		t.Fatalf("order = %+v, want w-work before w-idle", items)
	}
	if isWorkingLane(items[1]) {
		t.Fatal("idle worker reported isWorkingLane = true")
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
	if len(p.OpenWorkers()) != 0 {
		t.Fatalf("OpenWorkers before open = %v, want empty", p.OpenWorkers())
	}
	lu.btn.Click()
	frame()
	if !lu.open {
		t.Fatal("clicking working lane did not open it")
	}
	if !slices.Contains(p.OpenPanes(), "p1") {
		t.Fatalf("OpenPanes = %v, want p1", p.OpenPanes())
	}
	if !slices.Contains(p.OpenWorkers(), "w1") {
		t.Fatalf("OpenWorkers = %v, want w1", p.OpenWorkers())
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

// TestCrewDraftSurvivesNonCrewWorkspace verifies switching to a workspace
// without Crew and returning keeps unsent Crew drawer editor text intact.
func TestCrewDraftSurvivesNonCrewWorkspace(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	withWorker := Input{
		Now:     now,
		Pane:    &model.Pane{ID: "lead", Provider: model.ProviderClaude},
		Workers: []Worker{{Worker: model.Worker{ID: "w1", Name: "worker-1", Group: model.WorkMoving, Chip: "working"}, PaneID: "p1", State: model.LaneWorking, StartedAt: now.Add(-5 * time.Minute)}},
	}
	noCrew := Input{Now: now, Pane: &model.Pane{ID: "other"}, Git: true}
	var p Panel
	var ops op.Ops
	frame := func(in Input) {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 800)), Now: now}
		p.Layout(gtx, th, in)
	}
	frame(withWorker)
	lu := p.laneState("w:w1")
	lu.btn.Click()
	frame(withWorker)
	lu.ed.SetText("check the logs")
	frame(noCrew)
	p.SetView(ViewCrew)
	frame(withWorker)
	if got := p.laneState("w:w1").ed.Text(); got != "check the logs" {
		t.Fatalf("unsent draft after visiting non-Crew workspace = %q, want %q", got, "check the logs")
	}
}

// TestCrewExpirySchedulesRedraw verifies an idle panel showing a finished
// subagent from an ended turn schedules an invalidation at the grace cutoff,
// while a finished subagent kept by an active turn schedules none.
func TestCrewExpirySchedulesRedraw(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	endedAt := now.Add(-2 * time.Minute)
	wantDeadline := endedAt.Add(finishedSubagentGrace)

	idleFinished := Input{
		Now:  now,
		Pane: &model.Pane{ID: "p1", Provider: model.ProviderClaude},
		Git:  true,
		Feed: &flow.Feed{
			Turns:     []flow.Turn{{Prompt: "done", Start: now.Add(-7 * time.Minute), End: endedAt, Subagents: []int{0}}},
			Subagents: []flow.Subagent{{ID: "s1", Name: "recon", Start: now.Add(-6 * time.Minute), End: endedAt}},
		},
	}
	items := buildCrewItems(&idleFinished)
	if exp := crewNextExpiry(items, now); !exp.Equal(wantDeadline) {
		t.Fatalf("crewNextExpiry = %v, want %v", exp, wantDeadline)
	}
	var p Panel
	var ops op.Ops
	var r input.Router
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 800)), Now: now}
	p.Layout(gtx, th, idleFinished)
	r.Frame(&ops)
	if got, ok := r.WakeupTime(); !ok || !got.Equal(wantDeadline) {
		t.Fatalf("panel wakeup = (%v, ok=%v), want (%v, true)", got, ok, wantDeadline)
	}

	// Active current turn expires 2h after its latest activity, not indefinitely.
	lastCall := now.Add(-20 * time.Minute)
	activeTurn := Input{
		Now: now,
		Feed: &flow.Feed{
			Turns:     []flow.Turn{{Prompt: "active", Start: now.Add(-115 * time.Minute), Subagents: []int{0}, Calls: []flow.Call{{Time: lastCall, Tool: "Bash"}}}},
			Subagents: []flow.Subagent{{ID: "s1", Name: "recon", Start: now.Add(-114 * time.Minute), End: now.Add(-30 * time.Minute)}},
		},
	}
	wantActiveExp := lastCall.Add(finishedSubagentWindow)
	if exp := crewNextExpiry(buildCrewItems(&activeTurn), now); !exp.Equal(wantActiveExp) {
		t.Fatalf("active-turn crewNextExpiry = %v, want %v", exp, wantActiveExp)
	}
}

func TestScreenPeekWrapsTwoLines(t *testing.T) {
	th := theme.Dark()
	d := drawer{th: th, c: palette(th)}
	measurePeek := func(text string) int {
		var ops op.Ops
		gtx := layout.Context{
			Ops:         &ops,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(260, 400)},
		}
		return d.screenPeek([]ScreenLine{{Text: text}})(gtx).Size.Y
	}
	h1 := measurePeek("short line")
	h2 := measurePeek("go test -race ./internal/ui/sidebar -run TestSidebarLoadHoverLoggingAndThrottle")
	hLong := measurePeek(strings.Repeat("very long command output token ", 15))
	if h2 <= h1 {
		t.Fatalf("wrapped line height = %d, want > single-line height %d", h2, h1)
	}
	if hLong != h2 {
		t.Fatalf("multi-line cap height = %d, want 2-line height %d", hLong, h2)
	}
}

// A review subagent that finished in an earlier turn leaves the Crew after
// finishedSubagentGrace instead of lingering for hours.
func TestCrewFinishedSubagentGrace(t *testing.T) {
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	in := func(endedMinsAgo int) Input {
		end := now.Add(-time.Duration(endedMinsAgo) * time.Minute)
		return Input{Now: now, Feed: &flow.Feed{
			Turns:     []flow.Turn{{Prompt: "review", Start: end.Add(-5 * time.Minute), End: end, Subagents: []int{0}}},
			Subagents: []flow.Subagent{{ID: "rev", Name: "Review PR 628", Start: end.Add(-4 * time.Minute), End: end}},
		}}
	}
	recent, old := in(2), in(10)
	if n := len(buildCrewItems(&recent)); n != 1 {
		t.Fatalf("finished 2m ago: %d lanes, want 1", n)
	}
	if n := len(buildCrewItems(&old)); n != 0 {
		t.Fatalf("finished 10m ago: %d lanes, want 0", n)
	}
}

func TestCrewSectionHeadersOnlyWhenBothPresent(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	workers := []Worker{
		{Worker: model.Worker{ID: "w1", Name: "working", Group: model.WorkMoving, Chip: "working"}, State: model.LaneWorking, StartedAt: now.Add(-10 * time.Minute)},
		{Worker: model.Worker{ID: "w2", Name: "merged", Group: model.WorkDone, Chip: "merged"}, State: model.LaneMerged, StartedAt: now.Add(-20 * time.Minute)},
	}
	feed := &flow.Feed{
		Subagents: []flow.Subagent{
			{ID: "s1", Name: "audit", Start: now.Add(-4 * time.Minute)},
		},
	}

	countRows := func(in Input) (rows int, tabCount string, lanes int) {
		in.Now = now
		items := buildCrewItems(&in)
		var p Panel
		d := drawer{th: th, c: palette(th), p: &p, in: &in, crewItems: items}
		tabs := tabsForCrew(&in, items)
		return len(d.crew()), tabs[0].count, len(items)
	}

	// Only workers: axis + 2 lanes + legend (working + merged) = 4, no section headers.
	wRows, wCount, wLanes := countRows(Input{Workers: workers})
	if wRows != 4 || wCount != "2" || wLanes != 2 {
		t.Fatalf("workers-only = (rows=%d, count=%q, lanes=%d), want (4, 2, 2)", wRows, wCount, wLanes)
	}

	// Only subagent (working only -> legend hidden): axis + 1 lane = 2, no section headers.
	sRows, sCount, sLanes := countRows(Input{Feed: feed})
	if sRows != 2 || sCount != "1" || sLanes != 1 {
		t.Fatalf("subagents-only = (rows=%d, count=%q, lanes=%d), want (2, 1, 1)", sRows, sCount, sLanes)
	}

	// Both workers and subagents: axis + Workers header + 2 worker lanes + Subagents header + 1 subagent lane + legend = 7,
	// while tab count stays equal to drawn lanes (3).
	bRows, bCount, bLanes := countRows(Input{Workers: workers, Feed: feed})
	if bRows != 7 || bCount != "3" || bLanes != 3 {
		t.Fatalf("both sections = (rows=%d, count=%q, lanes=%d), want (7, 3, 3)", bRows, bCount, bLanes)
	}
}

func TestCrewExpandNeedsAWorkerTab(t *testing.T) {
	now := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	workers := []Worker{{Worker: model.Worker{ID: "w1", Name: "working", Group: model.WorkMoving}, State: model.LaneWorking, StartedAt: now.Add(-5 * time.Minute)}}
	feed := &flow.Feed{Subagents: []flow.Subagent{{ID: "s1", Name: "audit", Start: now.Add(-time.Minute)}}}
	for _, c := range []struct {
		name string
		in   Input
		want bool
	}{
		{"subagents only", Input{Feed: feed, Now: now}, false},
		{"a worker tab", Input{Workers: workers, Now: now}, true},
		{"both", Input{Workers: workers, Feed: feed, Now: now}, true},
	} {
		items := buildCrewItems(&c.in)
		if len(items) == 0 {
			t.Fatalf("%s: no crew lanes", c.name)
		}
		if got := hasWorkerLane(items); got != c.want {
			t.Errorf("%s: hasWorkerLane = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHitCrewTrackMinWidthAndGaps(t *testing.T) {
	now := time.Date(2026, 12, 1, 14, 42, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC) }

	// Narrow 15s segment draws 3px wide ([108, 111)) with a 6px hit target
	// ([106, 112)); gap between segments reports "Idle · 3m".
	segs := []laneSeg{
		{Start: 0.2, End: 0.4, State: model.LaneWorking, From: at(13, 54), To: at(14, 6)},
		{Start: 0.45, End: 0.45 + 1.0/240.0, State: model.LaneCI, From: at(14, 9), To: at(14, 9).Add(15 * time.Second)},
		{Start: 0.7, End: 1.0, State: model.LanePROpen, From: at(14, 24), To: now, Ongoing: true},
	}

	// Direct hit on Working segment.
	hit, ok := hitCrewTrack(segs, 0, time.Time{}, false, 240, 3, 6, 2, 70, now)
	if !ok || hit.text != "Working · 13:54 to 14:06 · 12m" {
		t.Fatalf("working hit = (%+v, %v)", hit, ok)
	}
	// Narrow CI segment draws [108, 111) (3px) with 6px hover target [106, 112).
	for _, px := range []int{106, 107, 108, 109, 110, 111} {
		hit, ok = hitCrewTrack(segs, 0, time.Time{}, false, 240, 3, 6, 2, px, now)
		if !ok || hit.text != "CI · 14:09 to 14:09 · 15s" {
			t.Fatalf("narrow hit at px=%d = (%+v, %v)", px, hit, ok)
		}
	}
	// Gap between Working (ends at x=96) and CI's expanded hit box (starts at x=106).
	hit, ok = hitCrewTrack(segs, 0, time.Time{}, false, 240, 3, 6, 2, 100, now)
	if !ok || hit.text != "Idle · 3m" {
		t.Fatalf("gap hit = (%+v, %v), want Idle · 3m", hit, ok)
	}
	// Ongoing PR open segment.
	hit, ok = hitCrewTrack(segs, 0, time.Time{}, false, 240, 3, 6, 2, 200, now)
	if !ok || hit.text != "PR open · 14:24 to now · 18m" {
		t.Fatalf("ongoing hit = (%+v, %v)", hit, ok)
	}
	// Empty area before the first segment does not trigger a tooltip.
	if hit, ok = hitCrewTrack(segs, 0, time.Time{}, false, 240, 3, 6, 2, 10, now); ok {
		t.Fatalf("empty track before first seg hit = %+v, want miss", hit)
	}

	// Sandwiched narrow segment between two wide bars keeps its full 6px hover
	// target: Working [0, 0.5), CI [0.5, 0.505) draws [120, 123) -> hit [118, 124),
	// PR open [0.505, 1.0).
	sandwiched := []laneSeg{
		{Start: 0, End: 0.5, State: model.LaneWorking, From: at(13, 42), To: at(14, 12)},
		{Start: 0.5, End: 0.505, State: model.LaneCI, From: at(14, 12), To: at(14, 12).Add(18 * time.Second)},
		{Start: 0.505, End: 1.0, State: model.LanePROpen, From: at(14, 12).Add(18 * time.Second), To: now, Ongoing: true},
	}
	if hit, ok = hitCrewTrack(sandwiched, 0, time.Time{}, false, 240, 3, 6, 2, 117, now); !ok || !strings.HasPrefix(hit.text, "Working ·") {
		t.Fatalf("left of sandwiched CI at px=117 = (%+v, %v), want Working", hit, ok)
	}
	for _, px := range []int{118, 119, 120, 121, 122, 123} {
		hit, ok = hitCrewTrack(sandwiched, 0, time.Time{}, false, 240, 3, 6, 2, px, now)
		if !ok || hit.text != "CI · 14:12 to 14:12 · 18s" {
			t.Fatalf("sandwiched CI hit at px=%d = (%+v, %v)", px, hit, ok)
		}
	}
	if hit, ok = hitCrewTrack(sandwiched, 0, time.Time{}, false, 240, 3, 6, 2, 124, now); !ok || !strings.HasPrefix(hit.text, "PR open ·") {
		t.Fatalf("right of sandwiched CI at px=124 = (%+v, %v), want PR open", hit, ok)
	}

	// Merged tick draws on top of the last 2px of PR open ([178, 180)) and takes
	// precedence over the preceding bar when hovered.
	mergedSegs := []laneSeg{
		{Start: 0.25, End: 0.5, State: model.LaneWorking, From: at(13, 57), To: at(14, 12)},
		{Start: 0.5, End: 0.75, State: model.LanePROpen, From: at(14, 12), To: at(14, 27)},
	}
	for _, px := range []int{176, 178, 179, 181} {
		hit, ok = hitCrewTrack(mergedSegs, 0.75, at(14, 27), true, 240, 3, 6, 2, px, now)
		if !ok || hit.text != "Merged · 14:27" {
			t.Fatalf("merged tick hit at px=%d = (%+v, %v), want Merged · 14:27", px, hit, ok)
		}
	}
	if hit, ok = hitCrewTrack(mergedSegs, 0.75, at(14, 27), true, 240, 3, 6, 2, 150, now); !ok || hit.text != "PR open · 14:12 to 14:27 · 15m" {
		t.Fatalf("PR open bar before merged tick = (%+v, %v)", hit, ok)
	}
}

func collectPanelSemantics(r *input.Router) []string {
	var out []string
	var walk func([]input.SemanticNode)
	walk = func(nodes []input.SemanticNode) {
		for _, n := range nodes {
			if n.Desc.Label != "" {
				out = append(out, n.Desc.Label)
			}
			walk(n.Children)
		}
	}
	walk(r.AppendSemantics(nil))
	return out
}

func TestCrewRoleLayoutAndNameTooltip(t *testing.T) {
	const name = "eng-3705-crew-roles"
	th := theme.Dark()
	now := time.Date(2026, 12, 1, 14, 42, 0, 0, time.UTC)
	in := Input{
		Workers: []Worker{{Worker: model.Worker{ID: "w1", Name: name}, State: model.LaneWorking, StartedAt: now}},
	}
	var p Panel
	var r input.Router
	var ops op.Ops
	frame := func(dt time.Duration) []string {
		ops.Reset()
		in.Now = now.Add(dt)
		p.Layout(layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(432, 400)),
			Now:         in.Now,
		}, th, in)
		r.Frame(&ops)
		return collectPanelSemantics(&r)
	}

	frame(0)
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(55, 92)})
	frame(0)
	before := frame(tipDelay)
	if slices.ContainsFunc(before, func(s string) bool { return strings.Contains(s, "Engineer") }) {
		t.Fatalf("unnamed worker shows Engineer: %v", before)
	}

	in.Workers[0].Agent = "engineer"
	in.Workers[0].Face = sidebar.FaceFor(nil, in.Workers[0].Agent, nil)
	named := frame(tipDelay)
	if !slices.ContainsFunc(named, func(s string) bool { return strings.Contains(s, "Engineer") }) {
		t.Fatalf("named worker lacks Engineer: %v", named)
	}
	after := frame(2 * tipDelay)
	countName := func(labels []string) int {
		n := 0
		for _, s := range labels {
			if s == name {
				n++
			}
		}
		return n
	}
	if countName(after) <= countName(named) {
		t.Fatalf("full-name tooltip should appear after the delay: before %v, after %v", named, after)
	}

	in.Feed = &flow.Feed{Subagents: []flow.Subagent{{ID: "s1", Name: "Look up the Crew layout", Type: "explore-sonnet-5-5", Start: now}}}
	if labels := frame(3 * tipDelay); !slices.ContainsFunc(labels, func(s string) bool { return strings.Contains(s, "explore-sonnet-5-5") }) {
		t.Fatalf("subagent type is missing: %v", labels)
	}
}

func TestCrewTrackHoverTooltipAndClickThrough(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 1, 14, 42, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC) }

	in := Input{
		Now: now,
		Workers: []Worker{
			{
				Worker: model.Worker{ID: "w1", Name: "ci-worker", Group: model.WorkMoving, Chip: "working"},
				State:  model.LaneCI,
				History: []model.WorkerEvent{
					{State: model.LaneWorking, At: at(14, 2)},
					{State: model.LaneCI, At: at(14, 38)},
				},
				StartedAt: at(14, 2),
			},
		},
	}

	var p Panel
	var r input.Router
	var ops op.Ops
	size := image.Pt(432, 400)
	frame := func(ts time.Time, evs ...pointer.Event) []string {
		for _, e := range evs {
			r.Queue(e)
		}
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Now:         ts,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(size),
		}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
		return collectPanelSemantics(&r)
	}

	// Render initial frame to register hit areas.
	t0 := now
	frame(t0)

	// Track on the first lane row: header (~45px) + space(12) + axis (~17px) + mid-lane (~17px) ≈ 92px.
	// Inner inset Left=14, crewLabelWidth(404)=156 -> track starts at x=170, width=246.
	// Axis span for 40m history is 1h (13:42..14:42):
	// Working (14:02..14:38) spans [0.333..0.933] -> panel x [252..400].
	// CI (14:38..14:42) spans [0.933..1.0] -> panel x [400..416].
	laneY := float32(92)
	workPt := f32.Pt(310, laneY)
	ciPt := f32.Pt(408, laneY)

	// Move onto Working segment: tooltip waits for crewTrackTipDelay.
	const wantWork = "Working · 14:02 to 14:38 · 36m"
	if got := frame(t0, pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: workPt}); slices.Contains(got, wantWork) {
		t.Fatalf("working tooltip showed before delay: %v", got)
	}
	if got := frame(t0.Add(crewTrackTipDelay + 10*time.Millisecond)); !slices.Contains(got, wantWork) {
		t.Fatalf("working hover tooltip missing from semantics %v, want %q", got, wantWork)
	}

	// Glide immediately onto CI segment (chains without waiting for delay).
	const wantCI = "CI · 14:38 to now · 4m"
	t1 := t0.Add(crewTrackTipDelay + 50*time.Millisecond)
	frame(t1, pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: ciPt})
	if got := frame(t1.Add(10 * time.Millisecond)); !slices.Contains(got, wantCI) {
		t.Fatalf("CI hover tooltip missing from semantics %v, want %q", got, wantCI)
	}

	// Clicking on the track still passes through to toggle the lane open.
	t2 := t1.Add(40 * time.Millisecond)
	frame(t2,
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: workPt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: workPt},
	)
	frame(t2.Add(10 * time.Millisecond))
	if !p.laneState("w:w1").open {
		t.Fatal("clicking a track segment did not toggle the lane open")
	}
}
