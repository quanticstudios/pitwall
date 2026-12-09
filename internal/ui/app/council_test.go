package app

import (
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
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

	c := &model.Council{Rounds: 2, Phase: model.CouncilAnswers, Seats: []model.CouncilSeat{
		{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 1}}},
		{Name: "Astra", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1}}},
	}}
	if got := councilNotice(c); got != "The council is sitting, round 1 of 2: Fable answered, Astra writing." {
		t.Errorf("sitting notice %q", got)
	}
	c.Phase, c.Verdict = model.CouncilDone, &model.CouncilVerdict{}
	if got := councilNotice(c); got != "The council's verdict is ready to send." {
		t.Errorf("verdict notice %q", got)
	}
	if councilNotice(nil) != "" || joinAnd([]string{"a", "b", "c"}) != "a, b and c" {
		t.Error("no council or joinAnd")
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
		nav:   nav{keys: aide, panelOpen: true},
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
