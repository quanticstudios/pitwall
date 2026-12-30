package app

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestCouncilHelpers(t *testing.T) {
	for reply, want := range map[string]string{
		"I fixed it. Should due retries queue in Postgres, or in a Redis stream? Tell me.": "Should due retries queue in Postgres, or in a Redis stream?",
		"Done.\n\n**Which one do you want?**":                                              "Which one do you want?",
		"All tests pass.":                                                                  "",
	} {
		if got := lastQuestion(reply); got != want {
			t.Errorf("lastQuestion(%q) = %q, want %q", reply, got, want)
		}
	}

	if got := lastQuestion("Done. Should we change config.go? Say."); got != "Should we change config.go?" {
		t.Errorf("a file name split the question: %q", got)
	}

	// The last turn's changed files, newest first, from its tool calls.
	snap := session.Snapshot{Content: []session.Item{
		{Kind: session.KindToolCall, Tool: &session.ToolCall{Files: []session.ToolFile{{Path: "old.go"}}}},
		{Kind: session.KindUserPrompt},
		{Kind: session.KindToolCall, Tool: &session.ToolCall{Files: []session.ToolFile{{Path: "/r/internal/x/a.go"}}}},
		{Kind: session.KindToolCall, Tool: &session.ToolCall{}},
		{Kind: session.KindToolCall, Tool: &session.ToolCall{Files: []session.ToolFile{{Path: "b.go"}, {Path: "/r/internal/x/a.go"}}}},
	}}
	if got := editedFiles(snap); !slices.Equal(got, []string{"/r/internal/x/a.go", "b.go"}) {
		t.Errorf("editedFiles = %v", got)
	}

	now := time.Now()
	limits := []flow.Limit{
		{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Minutes: 300, Used: 90}, {Minutes: 10080, Used: 58.4}}},
		{Provider: model.ProviderCodex, Name: "spark", Windows: []flow.Window{{Minutes: 10080, Used: 99}}},
	}
	if w, peak := seatUsage(limits, model.ProviderCodex, now); w != 58 || peak != 90 {
		t.Errorf("seatUsage codex = %d, %v", w, peak)
	}
	limits[0].Windows[0].Resets = now.Add(-time.Minute) // the 5 h window reset: no reading of the new one
	if _, peak := seatUsage(limits, model.ProviderCodex, now); peak != 58.4 {
		t.Errorf("an expired window still counts: peak %v", peak)
	}
	if w, _ := seatUsage(limits, model.ProviderClaude, now); w != -1 {
		t.Errorf("seatUsage with no limit = %d, want -1", w)
	}

	c := &model.Council{Rounds: 2, Phase: model.CouncilAnswers, Started: now.Add(-42 * time.Second), Seats: []model.CouncilSeat{
		{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-42 * time.Second), Ended: now.Add(-10 * time.Second), Position: "Postgres row"}}},
		{Name: "Astra", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-42 * time.Second)}}},
	}}
	if got := councilNotice(c, "Claude", map[string]string{"Astra": "A stream"}, nil, now); got != "Answers · Fable done, Astra writing · 0:42" {
		t.Errorf("sitting notice %q", got)
	}
	c.Phase, c.Verdict = model.CouncilDone, &model.CouncilVerdict{}
	if got := councilNotice(c, "Claude", nil, nil, now); got != "Verdict ready for Claude · 1 of 1 agree" {
		t.Errorf("verdict notice %q", got)
	}
	if councilNotice(nil, "Claude", nil, nil, now) != "" {
		t.Error("nil council should produce empty notice")
	}
}

// latestSeatCall and councilCalls extract each writing seat's latest tool call
// from its session feed without blocking when a seat's transcript is missing.
func TestCouncilLatestSeatCall(t *testing.T) {
	now := time.Now()
	since := now.Add(-30 * time.Second)
	feed := &flow.Feed{
		Provider: model.ProviderClaude,
		Turns: []flow.Turn{
			{Start: now.Add(-2 * time.Minute), End: now.Add(-time.Minute), Calls: []flow.Call{{Time: now.Add(-90 * time.Second), Tool: "Read", Arg: "old.go"}}},
			{Start: since, Calls: []flow.Call{
				{Time: now.Add(-20 * time.Second), Tool: "Read", Arg: "src/deliver.ts"},
				{Time: now.Add(-2 * time.Second), Tool: "Grep", Arg: "XAUTOCLAIM", Running: true},
			}},
		},
	}
	got, ok := latestSeatCall(feed, since)
	if !ok || got.Tool != "Grep" || got.Arg != "XAUTOCLAIM" {
		t.Fatalf("latestSeatCall = (%+v, %v), want Grep XAUTOCLAIM", got, ok)
	}
	// Finished turn yields no active call.
	feed.Turns[1].End = now
	if _, ok := latestSeatCall(feed, since); ok {
		t.Fatal("ended turn returned a call")
	}
	// Call before the current council turn's start is ignored.
	feed.Turns[1].End = time.Time{}
	if _, ok := latestSeatCall(feed, now.Add(time.Second)); ok {
		t.Fatal("call before since was returned")
	}

	// councilCalls watches available seat transcripts and skips missing ones.
	oldW := watchFeed
	t.Cleanup(func() { watchFeed = oldW })
	ready := make(chan struct{}, 1)
	watchFeed = func(_ context.Context, _ model.Provider, path string, changed func(flow.Feed)) {
		if path == "/tmp/fable.jsonl" {
			changed(flow.Feed{
				Provider: model.ProviderClaude,
				Turns:    []flow.Turn{{Start: since, Calls: []flow.Call{{Time: now, Tool: "Read", Arg: "db/schema.sql", Running: true}}}},
			})
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	}
	u := &ui{}
	defer u.usage.prune(nil)
	st := &model.State{
		Panes: []model.Pane{
			{ID: "s1", Provider: model.ProviderClaude, Transcript: "/tmp/fable.jsonl"},
			{ID: "s2", Provider: model.ProviderCodex, Transcript: ""}, // missing transcript: must not block
		},
	}
	c := &model.Council{
		Phase: model.CouncilAnswers, Rounds: 2, Started: since,
		Seats: []model.CouncilSeat{
			{Name: "Fable", Provider: model.ProviderClaude, Pane: "s1", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: since}}},
			{Name: "Sol", Provider: model.ProviderCodex, Pane: "s2", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: since}}},
		},
	}
	_ = u.councilCalls(st, c)
	<-ready
	calls := u.councilCalls(st, c)
	if calls["Fable"].Tool != "Read" || calls["Fable"].Arg != "db/schema.sql" {
		t.Fatalf("Fable call = %+v, want Read db/schema.sql", calls["Fable"])
	}
	if _, ok := calls["Sol"]; ok {
		t.Fatalf("Sol without transcript should be omitted, got %+v", calls["Sol"])
	}
}

// A council seat's pane is no part of its tab: tab search doesn't read its
// prompt and its activity doesn't make the tab recently used.
func TestCouncilSeatsLeaveTab(t *testing.T) {
	old, now := time.Now().Add(-time.Hour), time.Now()
	w := model.Workspace{ID: "w", UpdatedAt: old, Council: &model.Council{Seats: []model.CouncilSeat{{Name: "Sage", Pane: "seat"}}}}
	st := &model.State{
		Workspaces: []model.Workspace{w},
		Panes:      []model.Pane{{ID: "main", WorkspaceID: "w", Prompt: "fix retries"}, {ID: "seat", WorkspaceID: "w", Prompt: "council brief"}},
		Activities: []model.Activity{{PaneID: "seat", WorkspaceID: "w", UpdatedAt: now}},
	}
	if _, rest := tabText(st, w); !strings.Contains(rest, "fix retries") || strings.Contains(rest, "council brief") {
		t.Errorf("tab search text %q", rest)
	}
	if got := tabUsed(st, w); !got.Equal(old) {
		t.Errorf("a seat's activity made the tab used at %v", got)
	}
}

// Ctrl+Enter in the Council tab's question box sends proto.CouncilStart
// through the window without letting the pane steal focus or keys.
func TestCouncilConveneCtrlEnterInWindow(t *testing.T) {
	now := time.Now()
	fb := NewFakeBackend()
	fb.st = model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main", UsedAt: now, Order: []string{"w1"}}},
		Workspaces: []model.Workspace{{
			ID: "w1", SessionID: "s1", Name: "app", NameSet: true,
			ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p1"}}},
		}},
		Panes: []model.Pane{{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude}},
	}
	u := &ui{
		b:     fb,
		th:    theme.Dark(),
		panes: map[string]*paneUI{},
		nav:   nav{keys: aide, panelTabs: allPanels(fb)},
		cfg: config.Settings{
			Presets: []config.AgentPreset{
				{Name: "Fable", Agent: "claude"},
				{Name: "Astra", Agent: "codex"},
			},
			Council: config.CouncilSettings{Seats: []string{"Fable", "Astra"}, Rounds: 2},
		},
	}
	u.panel.feed = &flow.Feed{
		Provider: model.ProviderClaude,
		Turns:    []flow.Turn{{Start: now.Add(-time.Minute), Reply: "Should retries live in Postgres?"}},
	}
	var r input.Router
	var ops op.Ops
	at := now
	frame := func() {
		ops.Reset()
		at = at.Add(time.Second)
		u.layout(gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1440, 800)), Now: at})
		r.Frame(&ops)
	}

	u.askCouncil(&fb.st, "w1", "")
	frame()
	frame()
	if u.panel.view.View() != panel.ViewCouncil || !u.panel.view.Editing() {
		t.Fatalf("after AskCouncil: view=%q editing=%v", u.panel.view.View(), u.panel.view.Editing())
	}

	r.Queue(key.Event{Name: key.NameReturn, Modifiers: key.ModCtrl, State: key.Press})
	frame()
	var got *proto.CouncilStart
	for _, m := range fb.Sent() {
		if cs, ok := m.(proto.CouncilStart); ok {
			got = &cs
		}
	}
	if got == nil || got.Pane != "p1" || got.Question != "Should retries live in Postgres?" || got.Rounds != 2 {
		t.Fatalf("sent CouncilStart = %+v, all sent = %+v", got, fb.Sent())
	}
}

// Once a council's verdict is in, clicking the × dismisses the chat bar for
// that council without opening the Council tab, while a new council on the
// same tab shows the bar again.
func TestCouncilLineDismiss(t *testing.T) {
	now := time.Date(2026, 12, 9, 16, 0, 0, 0, time.UTC)
	started1 := now.Add(-2 * time.Minute)
	fb := NewFakeBackend()
	ws := model.Workspace{
		ID: "w1", SessionID: "s1", Name: "app",
		ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p1"}}},
		Council: &model.Council{
			Phase: model.CouncilDone, Rounds: 2, Started: started1, Ended: now, SentAt: now,
			Seats: []model.CouncilSeat{
				{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 1, Position: "Postgres row", Started: started1, Ended: now}}},
			},
			Verdict: &model.CouncilVerdict{Chair: "Fable", Raw: "Use Postgres."},
		},
	}
	st := &model.State{
		Workspaces: []model.Workspace{ws},
		Panes:      []model.Pane{{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude}},
	}
	u := &ui{b: fb, th: theme.Dark(), nav: nav{workspace: "w1"}}
	var r input.Router
	var ops op.Ops
	draw := func(w *model.Workspace) gl.Dimensions {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(640, 80)), Now: now}
		dm := u.councilLine(gtx, st, w)
		r.Frame(&ops)
		return dm
	}

	if dm := draw(&ws); dm.Size.Y == 0 {
		t.Fatal("verdict council bar should be visible before dismissal")
	}
	// Clicking the main bar opens the Council tab.
	u.panel.councilLine.Click()
	_ = draw(&ws)
	if !u.nav.panelOpen() || u.panel.ask == nil {
		t.Fatal("clicking the council bar did not open the Council tab")
	}
	u.nav.setPanel(false)
	u.panel.ask = nil

	// Clicking × dismisses the bar for this council without opening the Council tab.
	u.panel.councilDismiss.Click()
	if dm := draw(&ws); dm.Size != (image.Point{}) {
		t.Fatalf("bar still drew %v on dismiss click", dm.Size)
	}
	if u.nav.panelOpen() || u.panel.ask != nil {
		t.Fatal("clicking × opened the Council tab")
	}
	// Stays hidden on subsequent frames for the same council.
	if dm := draw(&ws); dm.Size != (image.Point{}) {
		t.Fatalf("dismissed verdict bar reappeared: %v", dm.Size)
	}

	// Another tab with the same Started time is unaffected.
	other := ws
	other.ID = "w2"
	if dm := draw(&other); dm.Size.Y == 0 {
		t.Fatal("dismissing w1 hid w2's bar")
	}

	// A new council on the same tab (new Started time) shows the bar again.
	ws.Council = &model.Council{
		Phase: model.CouncilDone, Rounds: 2, Started: now.Add(time.Minute), Ended: now.Add(2 * time.Minute),
		Seats:   []model.CouncilSeat{{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 1, Position: "Redis", Started: now.Add(time.Minute), Ended: now.Add(2 * time.Minute)}}}},
		Verdict: &model.CouncilVerdict{Chair: "Fable", Raw: "Use Redis."},
	}
	if dm := draw(&ws); dm.Size.Y == 0 {
		t.Fatal("new council on same tab did not show bar again")
	}
}

// Switching tabs in the window keeps each tab's Council tab open and preserves
// what is expanded inside it when returning to the first tab.
func TestCouncilSwitchTabsKeepsView(t *testing.T) {
	now := time.Date(2026, 12, 9, 16, 0, 0, 0, time.UTC)
	fb := NewFakeBackend()
	fb.st = model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main", UsedAt: now, Order: []string{"w1", "w2"}}},
		Workspaces: []model.Workspace{
			{
				ID: "w1", SessionID: "s1", Name: "one", NameSet: true,
				ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p1"}}},
				Council: &model.Council{
					Pane: "p1", Chair: "Fable", Rounds: 2, Phase: model.CouncilAnswers, Started: now.Add(-30 * time.Second),
					Question: "Should due retries queue in Postgres on the delivery row, or in a Redis stream?\nWe send about 40k webhooks a day and retry six times over 2 h 50 min with backoff. The worker pool scales to four replicas, and Redis is already deployed for sessions.",
					Seats: []model.CouncilSeat{
						{Name: "Fable", Provider: model.ProviderClaude, Pane: "s1", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-30 * time.Second)}}},
						{Name: "Sol", Provider: model.ProviderCodex, State: model.SeatSatOut, Reason: "weekly usage 91%, over the 85% line"},
					},
				},
			},
			{
				ID: "w2", SessionID: "s1", Name: "two", NameSet: true,
				ActiveTab: "t2", Tabs: []model.Tab{{ID: "t2", Layout: &layout.Node{Pane: "p2"}}},
			},
		},
		Panes: []model.Pane{
			{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
			{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderClaude},
		},
	}
	u := &ui{
		b:     fb,
		th:    theme.Dark(),
		panes: map[string]*paneUI{},
		nav:   nav{keys: aide, workspace: "w1", panelTabs: map[string]string{"w1": "open"}},
	}
	var r input.Router
	var ops op.Ops
	at := now
	frame := func() {
		ops.Reset()
		at = at.Add(time.Second)
		u.layout(gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1440, 800)), Now: at})
		r.Frame(&ops)
	}

	u.openCouncil(&fb.st, "w1")
	frame()
	frame()
	if u.panel.view.View() != panel.ViewCouncil {
		t.Fatalf("w1 view = %q, want council", u.panel.view.View())
	}
	findCursorY := func(x, y0, y1 int, want pointer.Cursor) (int, bool) {
		for y := y0; y <= y1; y += 4 {
			r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(float32(x), float32(y)), Source: pointer.Mouse})
			frame()
			if r.Cursor() == want {
				return y, true
			}
		}
		return 0, false
	}
	clickAt := func(x, y int) {
		pt := f32.Pt(float32(x), float32(y))
		r.Queue(
			pointer.Event{Kind: pointer.Move, Position: pt, Source: pointer.Mouse},
			pointer.Event{Kind: pointer.Press, Position: pt, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
			pointer.Event{Kind: pointer.Release, Position: pt, Source: pointer.Mouse},
		)
		frame()
		frame()
	}
	// Expand the long question on w1 by clicking its Show all toggle (the first
	// pointer-cursor target in the panel body); expanding pushes Show less down.
	const panelX = 1040
	collapsedY, ok := findCursorY(panelX, 60, 300, pointer.CursorPointer)
	if !ok {
		t.Fatal("w1 council panel body has no Show all toggle")
	}
	clickAt(panelX, collapsedY)
	expandedY, ok := findCursorY(panelX, 60, 300, pointer.CursorPointer)
	if !ok || expandedY <= collapsedY {
		t.Fatalf("clicking Show all did not expand w1 question: y before=%d after=%d (ok=%v)", collapsedY, expandedY, ok)
	}

	// Switch to w2 (no council, Timeline view) and back to w1: Council stays open
	// and the question stays expanded.
	u.nav.selectWorkspace(&fb.st, "w2", "")
	frame()
	u.nav.selectWorkspace(&fb.st, "w1", "")
	frame()
	if u.panel.view.View() != panel.ViewCouncil {
		t.Fatalf("w1 view after return = %q, want council", u.panel.view.View())
	}
	returnY, ok := findCursorY(panelX, 60, 300, pointer.CursorPointer)
	if !ok || returnY != expandedY {
		t.Fatalf("w1 expanded question did not stay expanded across tab switch: y=%d (ok=%v), want %d (collapsed %d)", returnY, ok, expandedY, collapsedY)
	}

	// Closing a finished council on w1 stays closed after switching to w2 and back.
	fb.st.Workspaces[0].Council.Phase = model.CouncilDone
	fb.st.Workspaces[0].Council.Ended = now
	fb.st.Workspaces[0].Council.Verdict = &model.CouncilVerdict{Chair: "Fable", Raw: "Use Postgres."}
	fb.st.Workspaces[0].Council.Seats[0].State = model.SeatDone
	fb.st.Workspaces[0].Council.Seats[0].Turns[0].Ended = now
	frame()
	closeY, ok := findCursorY(panelX, 720, 796, pointer.CursorPointer)
	if !ok {
		t.Fatal("finished council missing Close button in footer")
	}
	clickAt(panelX, closeY)
	if _, ok := findCursorY(1100, 60, 300, pointer.CursorText); !ok {
		t.Fatal("clicking Close did not open Convene")
	}
	u.nav.selectWorkspace(&fb.st, "w2", "")
	frame()
	u.nav.selectWorkspace(&fb.st, "w1", "")
	frame()
	if _, ok := findCursorY(1100, 60, 300, pointer.CursorText); !ok {
		t.Fatal("dismissed council board returned after switching tabs")
	}

	// Closing tab w1 discards its saved tabView and panel Council state.
	u.nav.selectWorkspace(&fb.st, "w2", "")
	frame()
	fb.st.Workspaces = fb.st.Workspaces[1:]
	fb.st.Sessions[0].Order = []string{"w2"}
	frame()
	if _, ok := u.panel.tabView["w1"]; ok {
		t.Fatalf("closed tab w1 still in tabView: %v", u.panel.tabView)
	}
}

// TestCouncilLineShots renders the chat's council bar (sitting with animated
// spinner and verdict ready with the × dismiss button) in dark and light themes
// into $PITWALL_RENDER_DIR.
func TestCouncilLineShots(t *testing.T) {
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
	now := time.Date(2026, 12, 9, 16, 22, 0, 0, time.UTC)
	started := now.Add(-118 * time.Second)
	sittingWS := model.Workspace{
		ID: "w1", SessionID: "s1", ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p1"}}},
		Council: &model.Council{
			Phase: model.CouncilRebuttals, Rounds: 2, Chair: "Fable", Started: started,
			Seats: []model.CouncilSeat{
				{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 2, Position: "Postgres row", Started: started.Add(82 * time.Second), Ended: started.Add(109 * time.Second)}}},
				{Name: "Sol", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 2, Position: "Postgres row", Started: started.Add(82 * time.Second), Ended: started.Add(113 * time.Second)}}},
				{Name: "Neon", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 2, Started: started.Add(82 * time.Second)}}},
			},
		},
	}
	doneWS := model.Workspace{
		ID: "w2", SessionID: "s1", ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p1"}}},
		Council: &model.Council{
			Phase: model.CouncilDone, Rounds: 2, Chair: "Fable", Started: started, Ended: now, SentAt: now,
			Seats: []model.CouncilSeat{
				{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{
					{Round: 1, Position: "Postgres row", Started: started, Ended: started.Add(40 * time.Second)},
					{Round: 2, Position: "Postgres row", Started: started.Add(45 * time.Second), Ended: now},
				}},
				{Name: "Sol", State: model.SeatDone, Turns: []model.CouncilTurn{
					{Round: 1, Position: "Postgres row", Started: started, Ended: started.Add(42 * time.Second)},
					{Round: 2, Position: "Postgres row", Started: started.Add(45 * time.Second), Ended: now},
				}},
				{Name: "Neon", State: model.SeatDone, Turns: []model.CouncilTurn{
					{Round: 1, Position: "Redis stream", Started: started, Ended: started.Add(44 * time.Second)},
					{Round: 2, Position: "Postgres row", Started: started.Add(45 * time.Second), Ended: now},
				}},
			},
			Verdict: &model.CouncilVerdict{Chair: "Fable", Raw: "Use Postgres."},
		},
	}
	satOutWS := model.Workspace{
		ID: "w3", SessionID: "s1", ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p3"}}},
		Council: &model.Council{
			Phase: model.CouncilAnswers, Rounds: 2, Chair: "Fable", Started: now.Add(-40 * time.Second),
			Seats: []model.CouncilSeat{
				{Name: "Fable", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-40 * time.Second)}}},
				{Name: "Sol", State: model.SeatSatOut, Reason: "weekly usage 91%, over the 85% line"},
				{Name: "Neon", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-40 * time.Second)}}},
			},
		},
	}
	st := &model.State{
		Workspaces: []model.Workspace{sittingWS, doneWS, satOutWS},
		Panes:      []model.Pane{{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude}},
	}
	// Give w2 and w3 their own agent panes so Reviewed resolves "Claude".
	st.Panes = append(st.Panes,
		model.Pane{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderClaude},
		model.Pane{ID: "p3", WorkspaceID: "w3", Provider: model.ProviderClaude},
	)
	doneWS.Tabs = []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p2"}}}

	scale := float32(2)
	dp := image.Pt(640, 156)
	size := image.Pt(int(float32(dp.X)*scale), int(float32(dp.Y)*scale))
	for tn, th := range themes {
		win, err := headless.NewWindow(size.X, size.Y)
		if err != nil {
			t.Skip("no headless GPU:", err)
		}
		u := &ui{b: NewFakeBackend(), th: th}
		var r input.Router
		var ops op.Ops
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: gl.Exact(size), Now: now}
		paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: size}.Op())
		gl.Inset{Top: 12}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions { return u.councilLine(gtx, st, &sittingWS) }),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions { return u.councilLine(gtx, st, &satOutWS) }),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions { return u.councilLine(gtx, st, &doneWS) }),
			)
		})
		if err := win.Frame(&ops); err != nil {
			win.Release()
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rectangle{Max: size})
		if err := win.Screenshot(img); err != nil {
			win.Release()
			t.Fatal(err)
		}
		win.Release()
		out := filepath.Join(dir, "council-bar-"+tn+".png")
		f, err := os.Create(out)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}
}

type councilSittingBackend struct {
	*FakeBackend
	snap session.Snapshot
}

func (b councilSittingBackend) Chat(string) (session.Snapshot, bool) { return b.snap, true }

// TestCouncilSittingDocShot draws the full 1280x800 window while a council sits
// into $PITWALL_RENDER_DIR/docs-council-sitting-dark.png.
func TestCouncilSittingDocShot(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	now := time.Date(2026, 12, 18, 16, 22, 0, 0, time.UTC)
	started := now.Add(-14 * time.Second)
	turn := "t1"
	reply := "| Finding | Status |\n| --- | --- |\n" +
		"| `fetch` has no timeout and thrown errors aren't caught | Confirmed in `deliver.ts` |\n" +
		"| Delivery id isn't sent | Confirmed, `row.id` is never used |\n" +
		"| Postgres over Redis, `next_attempt_at`, leased claim | Can't verify. Only `deliver.ts` is tracked |\n\n" +
		"If you say go, I'll make these changes:\n\n" +
		"- `deliver.ts`: add a 10s timeout, treat thrown errors like a non-OK response, send a `webhook-id` header.\n" +
		"- `next_attempt_at.sql`: add the nullable column and partial index on `deliveries`.\n" +
		"- `claim.sql`: claim 10 rows with `for update skip locked` and a 5 minute lease.\n" +
		"- `deliver.test.ts`: cover the timeout and error paths.\n\n" +
		"Should due retries queue in Postgres on the delivery row, or in a Redis stream?"
	modelName := "claude-sonnet-5-5"
	snap := session.Snapshot{
		SessionID:    "c1",
		Provider:     model.ProviderClaude,
		Model:        &modelName,
		SessionState: session.StateReady,
		Content: []session.Item{
			{ID: "p1", Kind: session.KindUserPrompt, Text: "Audit deliver.ts and propose the due-retries queue design.", TurnID: &turn, CreatedAt: now.Add(-3 * time.Minute).Format(time.RFC3339Nano)},
			{ID: "a1", Kind: session.KindAssistantText, Text: reply, TurnID: &turn, CreatedAt: now.Add(-2 * time.Minute).Format(time.RFC3339Nano)},
		},
		Turns: []session.TurnSummary{{ID: turn, State: session.TurnCompleted}},
	}
	fb := NewFakeBackend()
	fb.st.Sessions = []model.Session{{ID: "s1", Name: "acme", UsedAt: now, Order: []string{"w-sh", "wc"}}}
	fb.st.Projects = nil
	fb.st.Workspaces = []model.Workspace{
		{ID: "w-sh", SessionID: "s1", Name: "api-server", NameSet: true, Path: "~/src/api", UpdatedAt: now.Add(-10 * time.Minute),
			Tabs: []model.Tab{{ID: "ts", Layout: layout.Leaf("ps")}}, ActiveTab: "ts"},
		{ID: "wc", SessionID: "s1", Name: "retries", NameSet: true, Path: "~/src/api", Branch: "retries", Chat: "c1", UpdatedAt: now,
			Tabs: []model.Tab{{ID: "tc", Layout: layout.Leaf("pc")}}, ActiveTab: "tc",
			Council: &model.Council{
				Question: "Should due retries queue in Postgres on the delivery row, or in a Redis stream?",
				Phase:    model.CouncilAnswers, Rounds: 2, Chair: "Sage", Started: started,
				Seats: []model.CouncilSeat{
					{Name: "Sage", Provider: model.ProviderClaude, State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: started}}},
					{Name: "Sol", Provider: model.ProviderCodex, State: model.SeatSatOut, Reason: "weekly usage 90%, over the 85% line"},
					{Name: "Quill", Provider: model.ProviderClaude, State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: started}}},
				},
			}},
		{ID: "wc1", SessionID: "s1", Parent: "wc", Name: "deliver.ts due retries queue", NameSet: true, Path: "~/src/api", Branch: "retries", UpdatedAt: now},
		{ID: "wc2", SessionID: "s1", Parent: "wc", Name: "Sage (seat 1)", NameSet: true, Path: "~/src/api", Branch: "retries", UpdatedAt: now},
		{ID: "wc3", SessionID: "s1", Parent: "wc", Name: "Quill (seat 3)", NameSet: true, Path: "~/src/api", Branch: "retries", UpdatedAt: now},
	}
	fb.st.Chats = []model.Chat{{ID: "c1", WorkspaceID: "wc", Provider: model.ProviderClaude, State: session.StateReady, Title: "retries", Model: "claude-sonnet-5-5"}}
	fb.st.Panes = []model.Pane{
		{ID: "ps", WorkspaceID: "w-sh"},
		{ID: "pc", WorkspaceID: "wc", Provider: model.ProviderClaude},
		{ID: "pc1", WorkspaceID: "wc1", Provider: model.ProviderClaude},
		{ID: "pc2", WorkspaceID: "wc2", Provider: model.ProviderClaude},
		{ID: "pc3", WorkspaceID: "wc3", Provider: model.ProviderClaude},
	}
	fb.st.Activities = []model.Activity{
		{PaneID: "pc", WorkspaceID: "wc", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
		{PaneID: "pc1", WorkspaceID: "wc1", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: now},
		{PaneID: "pc2", WorkspaceID: "wc2", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
		{PaneID: "pc3", WorkspaceID: "wc3", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
	}

	b := councilSittingBackend{FakeBackend: fb, snap: snap}
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide, panelTabs: allPanels(b)}}
	u.cfg.Font.UISize, u.cfg.Font.ChatSize = 13, 13
	u.cfg.Sidebar.MachineLoad = config.MachineLoadOff
	st := b.State()
	u.nav.sync(&st)
	u.nav.selectWorkspace(&st, "wc", "")
	u.openCouncil(&st, "wc")

	size := image.Pt(1280, 800)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	at := now
	for i := range 6 {
		if i == 2 {
			u.openCouncil(&st, "wc")
		}
		at = at.Add(200 * time.Millisecond)
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(size), Now: at}
		u.layout(gtx)
		r.Frame(&ops)
	}
	if u.panel.view.View() != panel.ViewCouncil {
		t.Fatalf("council view = %q, want %q", u.panel.view.View(), panel.ViewCouncil)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "docs-council-sitting-dark.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
