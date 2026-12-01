package app

import (
	"encoding/json"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// OpenPanel opens the side panel on the window's first frame; the demo sets it.
var OpenPanel bool

// FakeCrew is a fake backend whose selected tab is an orchestrator chat with
// a needs-you worker, a working+CI worker, two merged workers, a Claude
// subagent, and a 5-step plan.
type FakeCrew struct {
	*FakeBackend
	snap    session.Snapshot
	chats   map[string]session.Snapshot
	grids   map[string]vt.Grid
	results map[string]proto.SendResult
}

// NewFakeCrew returns the Crew tab's demo state for pwdemo-app -crew.
func NewFakeCrew() *FakeCrew {
	f := &FakeCrew{
		FakeBackend: NewFakeBackend(),
		chats:       map[string]session.Snapshot{},
		grids:       map[string]vt.Grid{},
		results:     map[string]proto.SendResult{},
	}
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	ts := func(d time.Duration) string { return ago(d).UTC().Format(time.RFC3339Nano) }
	m := time.Minute
	str := func(s string) *string { return &s }

	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "pitwall", UsedAt: now}},
		Projects: []model.Project{
			{ID: "pw", SessionID: "s1", Name: "pitwall", Root: fakeHome + "/Work/pitwall", Kind: model.ProjectGit, Color: "blue"},
		},
		Chats:  []model.Chat{{ID: "c1", WorkspaceID: "o1", Provider: model.ProviderClaude, Title: "Crew fleet"}},
		Queued: map[string]int{"p-ci": 1},
		Stats: map[string]model.BranchStats{
			"o1":   {Additions: 412, Deletions: 38},
			"w-ci": {Additions: 64, Deletions: 12},
		},
		PRs: map[string]model.PR{
			"w-ci": {Number: 617, State: model.PROpen, Checks: append(fakeChecks(12, model.CheckPass), fakeChecks(17, model.CheckPending)...)},
			"w-m1": {Number: 615, State: model.PRMerged, Checks: fakeChecks(29, model.CheckPass)},
			"w-m2": {Number: 614, State: model.PRMerged, Checks: fakeChecks(29, model.CheckPass)},
		},
		WorkerHistory: map[string][]model.WorkerEvent{
			"w-ask": {
				{State: model.LaneWorking, At: ago(22 * m)},
				{State: model.LaneNeedsYou, At: ago(4 * m)},
			},
			"w-ci": {
				{State: model.LaneWorking, At: ago(18 * m)},
				{State: model.LaneCI, At: ago(5 * m)},
			},
			"w-m1": {
				{State: model.LaneWorking, At: ago(85 * m)},
				{State: model.LaneCI, At: ago(65 * m)},
				{State: model.LanePROpen, At: ago(58 * m)},
				{State: model.LaneWorking, At: ago(52 * m)},
				{State: model.LaneCI, At: ago(46 * m)},
				{State: model.LanePROpen, At: ago(43 * m)},
				{State: model.LaneMerged, At: ago(41 * m)},
			},
			"w-m2": {
				{State: model.LaneWorking, At: ago(80 * m)},
				{State: model.LaneCI, At: ago(71 * m)},
				{State: model.LaneMerged, At: ago(60 * m)},
			},
		},
	}
	dir := fakeHome + "/Work/pitwall"
	st.Workspaces = []model.Workspace{
		{ID: "o1", SessionID: "s1", ProjectID: "pw", Name: "fleet-lead", NameSet: true, Branch: "main", Path: dir, RepoRoot: dir, Chat: "c1", UpdatedAt: ago(1 * m)},
		{ID: "w-ask", SessionID: "s1", ProjectID: "pw", Parent: "o1", Name: "3473-top-memory", NameSet: true, Branch: "eng-3473-top-memory", Path: dir, ActiveTab: "t-ask", Tabs: []model.Tab{{ID: "t-ask", Layout: &layout.Node{Pane: "p-ask"}}}, UpdatedAt: ago(4 * m)},
		{ID: "w-ci", SessionID: "s1", ProjectID: "pw", Parent: "o1", Name: "3474-freeze-log", NameSet: true, Branch: "eng-3474-freeze-log", Path: dir, ActiveTab: "t-ci", Tabs: []model.Tab{{ID: "t-ci", Layout: &layout.Node{Pane: "p-ci"}}}, UpdatedAt: ago(2 * m)},
		{ID: "w-m1", SessionID: "s1", ProjectID: "pw", Parent: "o1", Name: "3472-load-strip-pairing", NameSet: true, Branch: "eng-3472", Path: dir, ActiveTab: "t-m1", Tabs: []model.Tab{{ID: "t-m1", Layout: &layout.Node{Pane: "p-m1"}}}, UpdatedAt: ago(41 * m)},
		{ID: "w-m2", SessionID: "s1", ProjectID: "pw", Parent: "o1", Name: "3462-r2", NameSet: true, Branch: "eng-3462-r2", Path: dir, ActiveTab: "t-m2", Tabs: []model.Tab{{ID: "t-m2", Layout: &layout.Node{Pane: "p-m2"}}}, UpdatedAt: ago(60 * m)},
	}
	st.Panes = []model.Pane{
		{ID: "p-ask", WorkspaceID: "w-ask", Cwd: dir, Provider: model.ProviderClaude},
		{ID: "p-ci", WorkspaceID: "w-ci", Cwd: dir, Provider: model.ProviderAntigravity},
		{ID: "p-m1", WorkspaceID: "w-m1", Cwd: dir, Provider: model.ProviderClaude},
		{ID: "p-m2", WorkspaceID: "w-m2", Cwd: dir, Provider: model.ProviderClaude},
	}
	st.Activities = []model.Activity{
		{PaneID: "p-ask", WorkspaceID: "w-ask", Provider: model.ProviderClaude, State: model.StateAwaitingInput, Detail: "Should Top memory sit under Top CPU or replace swap?", Buttons: []string{"Under Top CPU", "Replace swap"}, UpdatedAt: ago(4 * m)},
		{PaneID: "p-ci", WorkspaceID: "w-ci", Provider: model.ProviderAntigravity, State: model.StateWorking, Detail: "Waiting on CI checks for PR #617", UpdatedAt: ago(5 * m)},
		{PaneID: "p-m1", WorkspaceID: "w-m1", Provider: model.ProviderClaude, State: model.StateCompleted, Detail: "DONE", UpdatedAt: ago(41 * m)},
		{PaneID: "p-m2", WorkspaceID: "w-m2", Provider: model.ProviderClaude, State: model.StateCompleted, Detail: "DONE", UpdatedAt: ago(60 * m)},
	}
	f.st = st

	doneAt := ts(12 * m)
	f.snap = session.Snapshot{
		SessionID:    "c1",
		Provider:     model.ProviderClaude,
		Running:      true,
		SessionState: session.StateRunning,
		Model:        str("claude-opus-5-5"),
		Turns: []session.TurnSummary{
			{ID: "t1", RequestText: "Run the load-strip and freeze-log tickets in parallel", StartedAt: ts(85 * m), CompletedAt: &doneAt, State: session.TurnCompleted},
			{ID: "t2", RequestText: "Check on the remaining workers and answer any open questions", StartedAt: ts(6 * m), State: session.TurnRunning},
		},
		Content: []session.Item{
			{ID: "u1", Kind: session.KindUserPrompt, TurnID: str("t1"), CreatedAt: ts(85 * m), Text: "Run the load-strip and freeze-log tickets in parallel"},
			{ID: "a1", Kind: session.KindAssistantText, TurnID: str("t1"), CreatedAt: ts(12 * m), Text: "Merged PR #614 (eng-3462-r2) and PR #615 (eng-3472-load-strip-pairing) after all 29 checks passed. Two workers remain active: eng-3474-freeze-log has PR #617 in CI, and eng-3473-top-memory is waiting on a layout question."},
			{ID: "u2", Kind: session.KindUserPrompt, TurnID: str("t2"), CreatedAt: ts(6 * m), Text: "Check on the remaining workers and answer any open questions"},
			{ID: "plan1", Kind: session.KindToolCall, TurnID: str("t2"), CreatedAt: ts(5 * m), Tool: &session.ToolCall{
				CallID: "plan1", ToolName: "TodoWrite", Status: "completed",
				Tasks: []session.Task{
					{Subject: "Merge eng-3462-r2 (#614)", Status: "completed"},
					{Subject: "Merge eng-3472-load-strip-pairing (#615)", Status: "completed"},
					{Subject: "Push eng-3474-freeze-log (#617)", Status: "completed"},
					{Subject: "Answer eng-3473-top-memory layout question", Status: "in_progress"},
					{Subject: "Close fleet and clean up worktrees", Status: "pending"},
				},
			}},
			{ID: "sub1", Kind: session.KindToolCall, TurnID: str("t2"), CreatedAt: ts(3 * m), Tool: &session.ToolCall{
				CallID: "sub1", ToolName: "Agent", Status: "running", StartedAt: ts(3 * m),
				Input:    json.RawMessage(`{"description":"Load test for /orders","subagent_type":"Explore","prompt":"Check whether loadcard.go has room for 3 rows below Top CPU."}`),
				Progress: "Checking loadcard.go row heights and spacing.",
				SubagentCalls: []session.ToolCall{
					{ToolName: "Read", Status: "completed", StartedAt: ts(2 * m), Input: json.RawMessage(`{"file_path":"internal/ui/sidebar/loadcard.go"}`)},
					{ToolName: "Grep", Status: "running", StartedAt: ts(1 * m), Input: json.RawMessage(`{"pattern":"Top CPU"}`)},
				},
			}},
		},
	}

	const (
		cPlain  = vt.Color(0)
		cMuted  = vt.PaletteFlag | 8
		cGreen  = vt.PaletteFlag | 2
		cYellow = vt.PaletteFlag | 3
		cBlue   = vt.PaletteFlag | 4
	)
	f.grids["p-ask"] = coloredGrid(
		coloredLine{cMuted, "● Reading internal/ui/sidebar/loadcard.go"},
		coloredLine{cPlain, "  Card has room for 3 rows below Top CPU."},
		coloredLine{cYellow, "? Should Top memory sit under Top CPU or replace swap?"},
		coloredLine{cYellow, "  1. Under Top CPU   2. Replace swap"},
		coloredLine{cMuted, "> waiting for your answer"},
	)
	f.grids["p-ci"] = coloredGrid(
		coloredLine{cMuted, "● Read internal/ui/sidebar/load.go"},
		coloredLine{cPlain, "● Edit internal/ui/sidebar/load.go (+24 -6 lines in loadRow hover logging)"},
		coloredLine{cMuted, "  go test -race ./internal/ui/sidebar -run TestSidebarLoadHoverLoggingAndThrottle"},
		coloredLine{cGreen, "  ok   github.com/quanticstudios/pitwall/internal/ui/sidebar  1.42s"},
		coloredLine{cMuted, "● Running (git push origin eng-3474-freeze-log && gh pr checks 617) (ctrl+o to expand)"},
		coloredLine{cBlue, "⡿  Running command... 14s"},
		coloredLine{cMuted, "────────────────────────────────────────────────────────────────────────────────"},
		coloredLine{cPlain, ">"},
		coloredLine{cMuted, "────────────────────────────────────────────────────────────────────────────────"},
		coloredLine{cMuted, "auto · Gemini 4 Neon · xhigh · ~/Work/pitwall/.worktrees/eng-3474-freeze-log"},
		coloredLine{cMuted, "? for shortcuts"},
	)
	f.grids["p-m1"] = coloredGrid(
		coloredLine{cPlain, "  go test ./internal/ui/... ./cmd/...: exit 0 (2374 passed)"},
		coloredLine{cPlain, "  git push origin eng-3472-load-strip-pairing: exit 0"},
		coloredLine{cGreen, "  DONE"},
	)
	f.grids["p-m2"] = coloredGrid(
		coloredLine{cPlain, "  gofmt -l cmd internal: exit 0"},
		coloredLine{cPlain, "  go vet ./...: exit 0"},
		coloredLine{cGreen, "  DONE"},
	)
	f.chats["p-ci"] = session.Snapshot{
		SessionID: "p-ci",
		PaneID:    "p-ci",
		Provider:  model.ProviderAntigravity,
		Running:   true,
		Turns:     []session.TurnSummary{{ID: "t1", StartedAt: ts(18 * m), State: session.TurnRunning}},
		Content: []session.Item{
			{
				ID:        "a-ci",
				Kind:      session.KindAssistantText,
				TurnID:    str("t1"),
				CreatedAt: ts(6 * m),
				Text: "Patched loadRow hover logging to skip per-frame allocations while the cursor rests on a host row.\n" +
					"Verified internal/ui/sidebar with -race (1.42s, all passing) and pushed commit a1b2c3d to PR #617.\n" +
					"Waiting for the remaining CI checks on eng-3474-freeze-log before reporting done.",
			},
			{
				ID:        "tool-ci",
				Kind:      session.KindToolCall,
				TurnID:    str("t1"),
				CreatedAt: ts(5 * m),
				Tool: &session.ToolCall{
					CallID:   "tool-ci",
					ToolName: "Bash",
					Command:  "go test -race ./internal/ui/sidebar -run TestSidebarLoadHoverLoggingAndThrottle",
					Status:   "running",
				},
			},
		},
	}
	f.chats["p-m1"] = session.Snapshot{
		SessionID: "p-m1",
		PaneID:    "p-m1",
		Provider:  model.ProviderClaude,
		Turns:     []session.TurnSummary{{ID: "t1", StartedAt: ts(85 * m), CompletedAt: &doneAt, State: session.TurnCompleted}},
		Content: []session.Item{
			{ID: "a-m1", Kind: session.KindAssistantText, TurnID: str("t1"), CreatedAt: ts(41 * m), Text: "All 2374 UI and CLI tests passed; PR #615 merged cleanly.\nDONE"},
		},
	}
	f.chats["p-m2"] = session.Snapshot{
		SessionID: "p-m2",
		PaneID:    "p-m2",
		Provider:  model.ProviderClaude,
		Turns:     []session.TurnSummary{{ID: "t1", StartedAt: ts(80 * m), CompletedAt: &doneAt, State: session.TurnCompleted}},
		Content: []session.Item{
			{ID: "a-m2", Kind: session.KindAssistantText, TurnID: str("t1"), CreatedAt: ts(60 * m), Text: "gofmt and go vet are clean; PR #614 merged.\nDONE"},
		},
	}
	return f
}

func (f *FakeCrew) Chat(id string) (session.Snapshot, bool) {
	if id == f.snap.SessionID {
		return f.snap, true
	}
	if s, ok := f.chats[id]; ok {
		return s, true
	}
	return session.Snapshot{}, false
}

func (f *FakeCrew) Frame(pane string) (vt.Grid, vt.Modes, bool) {
	if g, ok := f.grids[pane]; ok {
		return g, vt.Modes{}, true
	}
	return f.FakeBackend.Frame(pane)
}

func (f *FakeCrew) Send(msg any) error {
	var pane string
	switch m := msg.(type) {
	case proto.Send:
		pane = m.Pane
	case proto.Press:
		pane = m.Pane
	case proto.Answer:
		pane = m.Pane
	}
	if pane != "" {
		f.mu.Lock()
		f.results[pane] = proto.SendResult{Pane: pane, Delivered: true}
		f.mu.Unlock()
		select {
		case f.changed <- struct{}{}:
		default:
		}
	}
	return f.FakeBackend.Send(msg)
}

func (f *FakeCrew) TakeSendResult(pane string) (proto.SendResult, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.results[pane]
	delete(f.results, pane)
	return r, ok
}

func (f *FakeCrew) Run(time.Duration, <-chan struct{}) {}

func fakeChecks(n int, st model.CheckState) []model.Check {
	out := make([]model.Check, n)
	for i := range out {
		out[i] = model.Check{State: st}
	}
	return out
}

type coloredLine struct {
	fg   vt.Color
	text string
}

func coloredGrid(lines ...coloredLine) vt.Grid {
	cols := 64
	for _, l := range lines {
		if r := len([]rune(l.text)); r > cols {
			cols = r
		}
	}
	rows := max(len(lines), 6)
	cells := make([]vt.Cell, cols*rows)
	for y, l := range lines {
		x := 0
		for _, r := range l.text {
			if x >= cols {
				break
			}
			cells[y*cols+x] = vt.Cell{Content: string(r), Width: 1, FG: l.fg}
			x++
		}
	}
	return vt.Grid{Cols: cols, Rows: rows, Cells: cells}
}
