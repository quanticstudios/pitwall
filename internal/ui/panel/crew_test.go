package panel

import (
	"fmt"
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
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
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
	tabs := tabsForCrew(items)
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
// lanes are built, the Crew tab disappears, and Panel falls back to Timeline.
func TestCrewHidesWhenOnlyStaleSubagents(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	in := Input{
		Now:  now,
		Pane: &model.Pane{ID: "p1", Provider: model.ProviderClaude},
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
	tabs := tabsForCrew(items)
	if len(tabs) != 0 {
		t.Fatalf("tabs = %+v, want none", tabs)
	}
	var p Panel
	p.SetView(ViewCrew)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 800)), Now: now}
	p.Layout(gtx, theme.Dark(), in)
	if p.View() != ViewTimeline {
		t.Fatalf("panel view = %q, want timeline when Crew disappears", p.View())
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
	noCrew := Input{Now: now, Pane: &model.Pane{ID: "other"}}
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

func TestCrewTriageRowAndTabCounts(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	workers := []Worker{
		{Worker: model.Worker{ID: "w1", Name: "working", Group: model.WorkMoving, Chip: "working"}, State: model.LaneWorking, StartedAt: now.Add(-10 * time.Minute)},
		{Worker: model.Worker{ID: "w2", Name: "merged", Group: model.WorkDone, Chip: "merged"}, State: model.LaneMerged, StartedAt: now.Add(-20 * time.Minute), StateSince: now.Add(-15 * time.Minute)},
	}
	feed := &flow.Feed{
		Subagents: []flow.Subagent{
			{ID: "s1", Name: "audit", Start: now.Add(-4 * time.Minute)},
		},
	}

	countTriage := func(in Input) (rows int, tabCount string, lanes int) {
		in.Now = now
		items := buildCrewItems(&in)
		var p Panel
		d := drawer{th: th, c: palette(th), p: &p, in: &in, crewItems: items}
		tabs := tabsForCrew(items)
		return len(d.crew()), tabs[0].count, len(items)
	}

	// Only workers: In flight header + 1 row + Landed today header + 1 folded line = 4.
	wRows, wCount, wLanes := countTriage(Input{Workers: workers})
	if wRows != 4 || wCount != "2" || wLanes != 2 {
		t.Fatalf("workers-only = (rows=%d, count=%q, lanes=%d), want (4, 2, 2)", wRows, wCount, wLanes)
	}

	// Only subagent: In flight header + 1 subagent row = 2.
	sRows, sCount, sLanes := countTriage(Input{Feed: feed})
	if sRows != 2 || sCount != "1" || sLanes != 1 {
		t.Fatalf("subagents-only = (rows=%d, count=%q, lanes=%d), want (2, 1, 1)", sRows, sCount, sLanes)
	}

	// Both workers and subagent: In flight header + 1 worker + 1 subagent + Landed header + 1 folded line = 5.
	bRows, bCount, bLanes := countTriage(Input{Workers: workers, Feed: feed})
	if bRows != 5 || bCount != "3" || bLanes != 3 {
		t.Fatalf("both sections = (rows=%d, count=%q, lanes=%d), want (5, 3, 3)", bRows, bCount, bLanes)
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
	const name = "Fold long tool output in the chat view and keep each fold open across reloads and restarts"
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
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(100, 96)})
	beforeHover := frame(0)
	if slices.ContainsFunc(beforeHover, func(s string) bool { return strings.Contains(s, "Engineer") }) {
		t.Fatalf("unnamed worker shows Engineer: %v", beforeHover)
	}

	in.Workers[0].Agent = "engineer"
	in.Workers[0].Model = "claude-opus-4-6"
	in.Workers[0].Effort = "high"
	named := frame(0)
	if !slices.ContainsFunc(named, func(s string) bool { return strings.Contains(s, "Engineer · Opus high") }) {
		t.Fatalf("named worker lacks Engineer · Opus high: %v", named)
	}
	after := frame(tipDelay)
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

func TestCrewListStageHoverTooltipAndClickThrough(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 1, 14, 42, 0, 0, time.UTC)

	in := Input{
		Now: now,
		Workers: []Worker{
			{
				Worker:     model.Worker{ID: "w1", Name: "ci-worker", Group: model.WorkMoving, Chip: "working"},
				Ticket:     "ENG-3742",
				Agent:      "engineer",
				Model:      "gpt-5-sol",
				Effort:     "high",
				State:      model.LaneCI,
				Stage:      fleet.StageCI,
				StateSince: now.Add(-4 * time.Minute),
				PR:         &model.PR{Number: 714, State: model.PROpen, Checks: []model.Check{{State: model.CheckPass}, {State: model.CheckPending}}},
				StartedAt:  now.Add(-40 * time.Minute),
			},
		},
	}

	var p Panel
	p.SetCrewMode(CrewList)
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

	t0 := now
	frame(t0)

	// Stage bar sits on Line 2 of the first List card (~92px Y); first segment near X=110, last segment near X=390.
	stageY := float32(92)
	claimedPt := f32.Pt(110, stageY)
	mergedPt := f32.Pt(390, stageY)

	const wantClaimed = "Claimed · passed"
	if got := frame(t0, pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: claimedPt}); slices.Contains(got, wantClaimed) {
		t.Fatalf("stage tooltip showed before delay: %v", got)
	}
	if got := frame(t0.Add(crewTrackTipDelay + 10*time.Millisecond)); !slices.Contains(got, wantClaimed) {
		t.Fatalf("Claimed hover tooltip missing from semantics %v, want %q", got, wantClaimed)
	}

	// Gliding onto the Merged segment chains immediately.
	const wantMerged = "Merged · upcoming"
	t1 := t0.Add(crewTrackTipDelay + 50*time.Millisecond)
	frame(t1, pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: mergedPt})
	if got := frame(t1.Add(10 * time.Millisecond)); !slices.Contains(got, wantMerged) {
		t.Fatalf("Merged hover tooltip missing from semantics %v, want %q", got, wantMerged)
	}

	// Clicking on the stage bar still passes through to toggle the card open.
	t2 := t1.Add(40 * time.Millisecond)
	frame(t2,
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: claimedPt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: claimedPt},
	)
	frame(t2.Add(10 * time.Millisecond))
	if !p.laneState("w:w1").open {
		t.Fatal("clicking a stage segment did not toggle the lane open")
	}
}

func TestCrewSwitchPerTabMemoryAndDefault(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	working := []Worker{
		{Worker: model.Worker{ID: "w1", Name: "Show model"}, Agent: "frontend", Model: "gemini-3-neon", Effort: "high", State: model.LaneWorking, StateSince: now.Add(-22 * time.Minute)},
	}
	asking := []Worker{
		{Worker: model.Worker{ID: "w2", Name: "Ask before closing"}, Agent: "engineer", Model: "claude-opus-4-6", Effort: "high", State: model.LaneNeedsYou, StateSince: now.Add(-3 * time.Minute)},
	}
	silent := []Worker{
		{Worker: model.Worker{ID: "w3", Name: "Fold long output"}, Agent: "frontend", Model: "claude-opus-4-6", Effort: "medium", State: model.LaneIdle, Idle: fleet.IdleSilent, StateSince: now.Add(-6 * time.Minute)},
	}

	var p Panel
	run := func(ws string, wsList []Worker) {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 600))}
		p.Layout(gtx, th, Input{WorkspaceID: ws, Now: now, Workers: wsList})
	}

	// First visit defaults to Triage.
	run("tab-a", working)
	if p.CrewMode() != CrewTriage {
		t.Fatalf("initial mode = %v, want CrewTriage", p.CrewMode())
	}

	// Segmented switch: clicking List picks List; clicking List again stays List (not a cycle toggle).
	p.crewSeg[1].Click()
	run("tab-a", working)
	if p.CrewMode() != CrewList {
		t.Fatalf("after clicking List = %v, want CrewList", p.CrewMode())
	}
	p.crewSeg[1].Click()
	run("tab-a", working)
	if p.CrewMode() != CrewList {
		t.Fatalf("second click on List cycled to %v, want CrewList", p.CrewMode())
	}

	// Tab B keeps its own choice (Triage); switching back to Tab A restores List.
	run("tab-b", working)
	if p.CrewMode() != CrewTriage {
		t.Fatalf("tab-b initial = %v, want CrewTriage", p.CrewMode())
	}
	run("tab-a", working)
	if p.CrewMode() != CrewList {
		t.Fatalf("returning to tab-a = %v, want saved CrewList", p.CrewMode())
	}

	// When a worker needs you on Tab A, opening/switching to Tab A opens on Triage.
	run("tab-b", working)
	run("tab-a", asking)
	if p.CrewMode() != CrewTriage {
		t.Fatalf("tab-a with asking worker = %v, want CrewTriage", p.CrewMode())
	}
	// A silent worker (>= 2m) also opens on Triage after Hide + reopen.
	p.crewSeg[1].Click()
	run("tab-a", working)
	p.Hide()
	run("tab-a", silent)
	if p.CrewMode() != CrewTriage {
		t.Fatalf("tab-a reopened with silent worker = %v, want CrewTriage", p.CrewMode())
	}
	// Once no worker needs you, reopening restores Tab A's saved List choice.
	p.Hide()
	run("tab-a", working)
	if p.CrewMode() != CrewList {
		t.Fatalf("tab-a reopened without needs-you = %v, want saved CrewList", p.CrewMode())
	}
}

func TestCrewRowsAgentModelIdleReasonsAndAskStatus(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }

	workers := []Worker{
		{Worker: model.Worker{ID: "w-silent", Name: "Fold long tool output"}, PaneID: "p-silent", Agent: "frontend", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "medium", State: model.LaneIdle, Idle: fleet.IdleSilent, StateSince: ago(6)},
		{Worker: model.Worker{ID: "w-work", Name: "Show model"}, Agent: "engineer", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high", State: model.LaneWorking, Timebox: 45 * time.Minute, Elapsed: 22 * time.Minute, StateSince: ago(22)},
		{Worker: model.Worker{ID: "w-rep", Name: "Show unpushed"}, Agent: "engineer", Provider: model.ProviderAntigravity, Model: "gemini-3-neon", Effort: "high", State: model.LaneIdle, Idle: fleet.IdleReported, ReportLine: "Picker drawn, keys next", StateSince: ago(1)},
		{Worker: model.Worker{ID: "w-unp", Name: "Hold shutdown"}, Agent: "engineer", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high", State: model.LaneDone, Idle: fleet.IdleUnpushed, StateSince: ago(4)},
		{Worker: model.Worker{ID: "w-sh", Name: "Settings default"}, Agent: "designer", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high", State: model.LaneIdle, Idle: fleet.IdleShell, StateSince: ago(2)},
		{Worker: model.Worker{ID: "w-land", Name: "Restore splits"}, Agent: "engineer", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high", State: model.LaneMerged, Stage: fleet.StageMerged, PR: &model.PR{Number: 709, State: model.PRMerged}, StateSince: ago(48)},
	}
	in := Input{WorkspaceID: "tab-1", Now: now, Workers: workers}

	var p Panel
	var r input.Router
	var ops op.Ops
	render := func() []string {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 900))}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
		return collectPanelSemantics(&r)
	}

	// Triage shows agent+model, idle reasons, folded landed line, and Ask for status.
	triageLabels := render()
	joined := strings.Join(triageLabels, " | ")
	for _, want := range []string{
		"Needs you",
		"In flight",
		"Landed today",
		"Engineer · Opus high",
		"Frontend engineer · Opus medium",
		"working 22m",
		"reported 1m: Picker drawn, keys next",
		"stopped 6m, no report",
		"done 4m, not pushed",
		"background shell 2m",
		"1 landed today: #709",
		"Ask for status",
		"Open tab",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("Triage semantics missing %q in: %s", want, joined)
		}
	}
	if strings.Contains(joined, "Restore splits") {
		t.Error("Landed row should be folded until clicked")
	}

	// Clicking the landed fold opens it.
	p.crewLandedBtn.Click()
	if opened := strings.Join(render(), " | "); !strings.Contains(opened, "Restore splits") {
		t.Errorf("Landed row did not unfold after click: %s", opened)
	}

	// Clicking Ask for status emits CrewAskStatus for the silent worker and
	// keeps its silent time and reason visible until delivery changes state.
	lu := p.laneState("w:w-silent")
	lu.askStatusBtn.Click()
	afterAsk := strings.Join(render(), " | ")
	acts := p.Actions()
	if len(acts) != 1 || acts[0].Kind != CrewAskStatus || acts[0].WorkspaceID != "w-silent" || acts[0].PaneID != "p-silent" {
		t.Fatalf("Ask for status actions = %+v, want CrewAskStatus for w-silent/p-silent", acts)
	}
	if !strings.Contains(afterAsk, "stopped 6m, no report") {
		t.Fatalf("Ask for status replaced silent time and reason: %s", afterAsk)
	}
	if strings.Contains(afterAsk, "asked for a status") {
		t.Fatalf("Ask for status claimed delivery before confirmation: %s", afterAsk)
	}

	// List view shows agent+model, idle reasons, and readable stage legend.
	p.SetCrewMode(CrewList)
	listJoined := strings.Join(render(), " | ")
	for _, want := range []string{
		"Engineer · Opus high",
		"Frontend engineer · Opus medium",
		"working 22m",
		"stopped 6m, no report",
		"done 4m, not pushed",
		"background shell 2m",
		"Stages: Claimed · Working · Pushed · PR · CI · Merged",
	} {
		if !strings.Contains(listJoined, want) {
			t.Errorf("List semantics missing %q in: %s", want, listJoined)
		}
	}
}

func TestCrewAndCouncilTabCoexistence(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	working := []Worker{
		{Worker: model.Worker{ID: "w1", Name: "Show model"}, PaneID: "pw1", Agent: "frontend", Provider: model.ProviderAntigravity, Model: "gemini-3-neon", Effort: "high", State: model.LaneWorking, StateSince: now.Add(-10 * time.Minute)},
	}
	asking := []Worker{
		{Worker: model.Worker{ID: "w1", Name: "Show model"}, PaneID: "pw1", Agent: "frontend", Provider: model.ProviderAntigravity, Model: "gemini-3-neon", Effort: "high", State: model.LaneNeedsYou, StateSince: now.Add(-2 * time.Minute)},
	}
	convene := Convene{
		Question: "Should due retries queue in Postgres?",
		From:     "Claude's last reply",
		Agent:    "Claude",
		Rounds:   2,
		Seats:    shotSeats(),
	}
	in := Input{
		WorkspaceID: "tab-coexist",
		Now:         now,
		Pane:        &model.Pane{ID: "lead", Provider: model.ProviderClaude},
		Workers:     working,
		Convene:     convene,
	}

	var p Panel
	var r input.Router
	var ops op.Ops
	frame := func() []string {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Now:         now,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(432, 760)),
		}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
		return collectPanelSemantics(&r)
	}

	// Opens on Crew with both Crew and Council tabs and the Triage | List switch.
	labels := frame()
	if p.View() != ViewCrew || p.CrewMode() != CrewTriage {
		t.Fatalf("initial view/mode = (%v, %v), want (crew, triage)", p.View(), p.CrewMode())
	}
	joined := strings.Join(labels, " | ")
	for _, want := range []string{"Crew", "Council", "Triage", "List"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Crew header missing %q in: %s", want, joined)
		}
	}
	if strings.Index(joined, "Crew") > strings.Index(joined, "Council") {
		t.Fatalf("Council tab should appear after Crew in: %s", joined)
	}

	// Pick List and expand a worker lane so OpenWorkers is populated.
	p.crewSeg[1].Click()
	frame()
	if p.CrewMode() != CrewList {
		t.Fatalf("after List click = %v, want CrewList", p.CrewMode())
	}
	lu := p.laneState("w:w1")
	lu.btn.Click()
	lu.stageHover = true
	frame()
	if len(p.OpenWorkers()) != 1 || p.OpenWorkers()[0] != "w1" {
		t.Fatalf("OpenWorkers = %v, want [w1]", p.OpenWorkers())
	}

	// Switch to Council: hides Triage | List switch, opens Convene, and clears Crew open/hover state.
	p.tabBtn[ViewCouncil].Click()
	councilLabels := frame()
	if p.View() != ViewCouncil {
		t.Fatalf("view after Council click = %v, want ViewCouncil", p.View())
	}
	if len(p.OpenWorkers()) != 0 {
		t.Fatalf("OpenWorkers on Council = %v, want empty", p.OpenWorkers())
	}
	if lu.stageHover || lu.trackHover {
		t.Fatalf("Crew hover state not cleared on Council: stage=%v track=%v", lu.stageHover, lu.trackHover)
	}
	cJoined := strings.Join(councilLabels, " | ")
	if strings.Contains(cJoined, "Triage") {
		t.Fatalf("Crew switch leaked onto Council tab: %s", cJoined)
	}
	if !strings.Contains(cJoined, "Convene") {
		t.Fatalf("Council Convene view missing: %s", cJoined)
	}

	// Returning to Crew with no needs-you restores the tab's saved List choice.
	p.tabBtn[ViewCrew].Click()
	frame()
	if p.View() != ViewCrew || p.CrewMode() != CrewList {
		t.Fatalf("back on Crew without needs-you = (%v, %v), want (crew, list)", p.View(), p.CrewMode())
	}

	// Visiting Council then returning while a worker needs you opens Triage.
	p.tabBtn[ViewCouncil].Click()
	frame()
	in.Workers = asking
	p.tabBtn[ViewCrew].Click()
	frame()
	if p.View() != ViewCrew || p.CrewMode() != CrewTriage {
		t.Fatalf("back on Crew with needs-you = (%v, %v), want (crew, triage)", p.View(), p.CrewMode())
	}
}

// TestTriageFlightRowIsTwoLines: an In flight row is the picked design's two
// lines, agent, model, state and timebox bar included, so Triage stays
// denser than List.
func TestTriageFlightRowIsTwoLines(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	in := Input{Now: now, Workers: []Worker{{
		Worker: model.Worker{ID: "w", Name: "Show model"}, Agent: "frontend", Provider: model.ProviderClaude,
		Model: "claude-opus-4-6", Effort: "medium", State: model.LaneWorking, Timebox: 45 * time.Minute,
		Elapsed: 22 * time.Minute, StateSince: now.Add(-22 * time.Minute), Additions: 184, Deletions: 36,
	}}}
	items := buildCrewItems(&in)
	var p Panel
	d := drawer{th: th, c: palette(th), p: &p, in: &in, crewItems: items}
	gtx := layout.Context{Ops: new(op.Ops), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(420, 400)}}
	if h := d.triageFlightItem(items[0], 1, now)(gtx).Size.Y; h > 54 {
		t.Fatalf("In flight row is %dpx tall, want two lines (51px in the design)", h)
	}
}

// TestTriageRedrawsAtSilentAfter: an idle worker without a report schedules a
// panel wakeup at fleet.SilentAfter so Ask for status shows on time without
// another event arriving.
func TestTriageRedrawsAtSilentAfter(t *testing.T) {
	th := theme.Dark()
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	before := t0.Add(90 * time.Second)
	wantAt := t0.Add(fleet.SilentAfter)

	in := Input{
		WorkspaceID: "tab-silent",
		Workers: []Worker{{
			Worker:     model.Worker{ID: "w1", Name: "Quiet worker"},
			PaneID:     "p1",
			Agent:      "frontend",
			Provider:   model.ProviderClaude,
			Model:      "claude-opus-4-6",
			Effort:     "medium",
			State:      model.LaneIdle,
			Stage:      fleet.StageWorking,
			Idle:       fleet.IdleSilent,
			StateSince: t0,
		}},
	}

	var p Panel
	var ops op.Ops
	var r input.Router
	frame := func(ts time.Time) []string {
		ops.Reset()
		in.Now = ts
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(432, 600)),
			Now:         ts,
		}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
		return collectPanelSemantics(&r)
	}

	labelsBefore := strings.Join(frame(before), " | ")
	if strings.Contains(labelsBefore, "Ask for status") {
		t.Fatalf("Ask for status appeared before SilentAfter: %s", labelsBefore)
	}
	if got, ok := r.WakeupTime(); !ok || !got.Equal(wantAt) {
		t.Fatalf("panel wakeup before SilentAfter = (%v, ok=%v), want (%v, true)", got, ok, wantAt)
	}

	labelsAt := strings.Join(frame(wantAt), " | ")
	if !strings.Contains(labelsAt, "Ask for status") {
		t.Fatalf("Ask for status missing at SilentAfter: %s", labelsAt)
	}

	// With a running subagent (1s tick), an earlier SilentAfter deadline wins
	// over the next whole-second tick.
	tSub := time.Date(2026, 12, 8, 12, 0, 0, 300*int(time.Millisecond), time.UTC)
	wantSub := tSub.Add(fleet.SilentAfter)
	near := tSub.Add(fleet.SilentAfter - 250*time.Millisecond) // 12:02:00.050; next 1s tick is 12:02:01.000
	in.Workers[0].StateSince = tSub
	in.Feed = &flow.Feed{
		Provider: model.ProviderClaude,
		Subagents: []flow.Subagent{
			{ID: "s1", Name: "Explore", Type: "Explore", Start: tSub},
		},
	}
	prevReduced := anim.Reduced()
	anim.SetReduced(true)
	t.Cleanup(func() { anim.SetReduced(prevReduced) })
	frame(near)
	if got, ok := r.WakeupTime(); !ok || !got.Equal(wantSub) {
		t.Fatalf("wakeup with running subagent = (%v, ok=%v), want earlier SilentAfter (%v, true)", got, ok, wantSub)
	}
}

func TestTriageFailedCheckReservesDuration(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	longCheck := "very-long-integration-verification-check-suite-that-overflows-narrow-row"
	in := Input{
		WorkspaceID: "tab-fail-dur",
		Now:         now,
		Workers: []Worker{{
			Worker:       model.Worker{ID: "w1", Name: "Fix CI timeout"},
			Agent:        "engineer",
			Provider:     model.ProviderClaude,
			Model:        "claude-opus-4-6",
			Effort:       "high",
			State:        model.LaneFailed,
			Stage:        fleet.StageCI,
			FailedChecks: []string{longCheck},
			PR:           &model.PR{Number: 706, State: model.PROpen, Checks: []model.Check{{Name: longCheck, State: model.CheckFail}}},
			StateSince:   now.Add(-4 * time.Minute),
		}},
	}
	var p Panel
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Source:      r.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(340, 500)),
		Now:         now,
	}
	p.Layout(gtx, th, in)
	r.Frame(&ops)
	labels := collectPanelSemantics(&r)
	if !slices.Contains(labels, "failed 4m · #706") {
		t.Fatalf("failed check row did not reserve duration separately from check name; labels = %q", labels)
	}
}

func TestListFailedCheckReservesDuration(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	longCheck := "very-long-integration-verification-check-suite-that-overflows-narrow-row"
	in := Input{
		WorkspaceID: "tab-fail-dur-list",
		Now:         now,
		Workers: []Worker{{
			Worker:       model.Worker{ID: "w1", Name: "Fix CI timeout"},
			Agent:        "engineer",
			Provider:     model.ProviderClaude,
			Model:        "claude-opus-4-6",
			Effort:       "high",
			State:        model.LaneFailed,
			Stage:        fleet.StageCI,
			FailedChecks: []string{longCheck},
			PR:           &model.PR{Number: 706, State: model.PROpen, Checks: []model.Check{{Name: longCheck, State: model.CheckFail}}},
			StateSince:   now.Add(-4 * time.Minute),
		}},
	}
	var p Panel
	p.SetCrewMode(CrewList)
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Source:      r.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(340, 500)),
		Now:         now,
	}
	p.Layout(gtx, th, in)
	r.Frame(&ops)
	labels := collectPanelSemantics(&r)
	if !slices.Contains(labels, "failed 4m · #706") {
		t.Fatalf("list failed check row did not reserve duration separately from check name; labels = %q", labels)
	}
}

func TestCrewSubagentRowShowsKnownMetadata(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	in := Input{
		WorkspaceID: "tab-sub",
		Now:         now,
		Pane:        &model.Pane{ID: "p1", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high"},
		Feed: &flow.Feed{
			Provider: model.ProviderClaude,
			Subagents: []flow.Subagent{
				{ID: "s1", Name: "Explore codebase", Type: "Explore", Model: "sonnet", Start: now.Add(-3 * time.Minute)},
				{ID: "s2", Name: "Verify build", Type: "general-purpose", Start: now.Add(-5 * time.Minute), End: now.Add(-2 * time.Minute)},
			},
		},
	}
	var p Panel
	var r input.Router
	var ops op.Ops
	frame := func() []string {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(432, 600)),
			Now:         now,
		}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
		return collectPanelSemantics(&r)
	}
	labels := strings.Join(frame(), " | ")
	if !strings.Contains(labels, "Explore · Sonnet 5.6") {
		t.Fatalf("subagent row missing explicit model in Triage: %s", labels)
	}
	p.crewLandedBtn.Click()
	opened := strings.Join(frame(), " | ")
	if !strings.Contains(opened, "general-purpose · Opus high") {
		t.Fatalf("inherited subagent row missing parent model/effort: %s", opened)
	}
	if !strings.Contains(opened, "done 2m") {
		t.Fatalf("finished subagent row missing time in state: %s", opened)
	}
	p.SetCrewMode(CrewList)
	listLabels := strings.Join(frame(), " | ")
	if !strings.Contains(listLabels, "Explore · Sonnet 5.6") || !strings.Contains(listLabels, "general-purpose · Opus high") {
		t.Fatalf("subagent rows missing metadata in List: %s", listLabels)
	}
}

func TestCrewListExcludesQueuedWork(t *testing.T) {
	th := theme.Dark()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	in := Input{
		WorkspaceID: "tab-list-q",
		Now:         now,
		Workers: []Worker{
			{Worker: model.Worker{ID: "w1", Name: "Show model"}, Agent: "engineer", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high", State: model.LaneWorking, StateSince: now.Add(-12 * time.Minute)},
			{Worker: model.Worker{ID: "q1", Name: "Docs: phone pairing"}, Ticket: "ENG-3749", Agent: "docs", Provider: model.ProviderClaude, Model: "sonnet", Effort: "high", QueuedTask: true, WaitsFor: "ENG-3744", StateSince: now.Add(-7 * time.Minute)},
		},
	}

	var p Panel
	var r input.Router
	var ops op.Ops
	render := func() string {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(432, 700)),
			Now:         now,
		}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
		return strings.Join(collectPanelSemantics(&r), " | ")
	}

	triage := render()
	if !strings.Contains(triage, "Docs: phone pairing") || !strings.Contains(triage, "after ENG-3744 · 7m") || !strings.Contains(triage, "Docs writer · Sonnet high") {
		t.Fatalf("Triage missing queued task details: %s", triage)
	}

	p.SetCrewMode(CrewList)
	list := render()
	if !strings.Contains(list, "Show model") {
		t.Fatalf("List missing active worker: %s", list)
	}
	if strings.Contains(list, "Docs: phone pairing") || strings.Contains(list, "ENG-3749") {
		t.Fatalf("List must exclude queued work: %s", list)
	}

	// Queue-only plan in List shows an empty message, not a queued card.
	in.Workers = in.Workers[1:]
	listQueueOnly := render()
	if strings.Contains(listQueueOnly, "Docs: phone pairing") || strings.Contains(listQueueOnly, "Stages:") {
		t.Fatalf("queue-only List showed queued card or legend: %s", listQueueOnly)
	}
}

func TestStageSegmentBoundsMatchHitDetection(t *testing.T) {
	bounds, ok := stageSegmentBounds(200, 3)
	if !ok {
		t.Fatal("stageSegmentBounds(200, 3) returned ok=false")
	}
	if bounds[5][1] != 200 {
		t.Fatalf("last segment ends at %d, want 200", bounds[5][1])
	}
	for i, b := range bounds {
		if b[1] <= b[0] {
			t.Fatalf("segment %d has empty bounds %v", i, b)
		}
		if got := hitStageSegment(200, 3, b[0]); got != i {
			t.Errorf("hitStageSegment(start of %d = %d) = %d, want %d", i, b[0], got, i)
		}
		if got := hitStageSegment(200, 3, b[1]-1); got != i {
			t.Errorf("hitStageSegment(end of %d = %d) = %d, want %d", i, b[1]-1, got, i)
		}
	}
	if got := hitStageSegment(200, 3, -1); got != -1 {
		t.Errorf("hitStageSegment(-1) = %d, want -1", got)
	}
	if got := hitStageSegment(200, 3, 200); got != -1 {
		t.Errorf("hitStageSegment(200) = %d, want -1", got)
	}
}

// TestCrewQueueFolds: Triage shows five queued tasks and the rest on a click.
func TestCrewQueueFolds(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	in := Input{WorkspaceID: "tab-queue", Now: now}
	for i := range 9 {
		in.Workers = append(in.Workers, Worker{Worker: model.Worker{ID: fmt.Sprint("q", i), Name: fmt.Sprint("Task ", i)}, QueuedTask: true, StateSince: now})
	}
	var p Panel
	var r input.Router
	var ops op.Ops
	render := func() string {
		ops.Reset()
		p.Layout(layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(432, 900)), Now: now}, theme.Dark(), in)
		r.Frame(&ops)
		return strings.Join(collectPanelSemantics(&r), " | ")
	}
	p.SetCrewMode(CrewTriage)
	if s := render(); !strings.Contains(s, "Task 4") || strings.Contains(s, "Task 5") || !strings.Contains(s, "Show 4 more") {
		t.Fatalf("folded queue: %s", s)
	}
	p.crewQueuedBtn.Click()
	render()
	if s := render(); !strings.Contains(s, "Task 8") || !strings.Contains(s, "Show fewer") {
		t.Fatalf("open queue: %s", s)
	}
	in.Workers = in.Workers[:6]
	if s := render(); !strings.Contains(s, "Task 5") || strings.Contains(s, "Show") {
		t.Fatalf("a queue one over the limit folds: %s", s)
	}
}

// TestClosedWorkersAreNotCounted: Crew's tab counts what is open or left to
// do, and a crew of closed workers has no lane for the fleet view.
func TestClosedWorkersAreNotCounted(t *testing.T) {
	now := time.Now()
	in := Input{Now: now, Workers: []Worker{
		{Worker: model.Worker{ID: "done"}, State: model.LaneDone, StateSince: now, TabClosed: true},
		{Worker: model.Worker{ID: "blocked"}, QueuedTask: true, TabClosed: true, Ended: "blocked"},
	}}
	items := buildCrewItems(&in)
	if got := tabsForCrew(items); len(got) != 1 || got[0].count != "1" || got[0].live {
		t.Errorf("tab %+v, want a count of 1 and no live dot", got)
	}
	if hasWorkerLane(items) {
		t.Error("closed workers count as lanes of the fleet view")
	}
}
