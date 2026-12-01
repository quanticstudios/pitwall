package app

import (
	"encoding/json"
	"image"
	"slices"
	"testing"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
	"github.com/quanticstudios/pitwall/internal/vt"
)

type crewBackend struct {
	*FakeBackend
	level       int
	grids       map[string]vt.Grid
	sendResults map[string]proto.SendResult
	chats       map[string]session.Snapshot
	chatReady   map[string]bool
	chatCalls   map[string]int
	chatResults map[string][]chatin.Result
	shownPanes  []string
	shownLive   []string
}

func (b *crewBackend) Link() Link {
	return Link{State: LinkUp, Epoch: 1, Level: b.level}
}
func (b *crewBackend) Reconnect() {}
func (b *crewBackend) Restart()   {}

var (
	_ Linker       = (*crewBackend)(nil)
	_ SendReporter = (*crewBackend)(nil)
	_ Chatter      = (*crewBackend)(nil)
	_ ChatResulter = (*crewBackend)(nil)
)

func (b *crewBackend) Frame(pane string) (vt.Grid, vt.Modes, bool) {
	if g, ok := b.grids[pane]; ok {
		return g, vt.Modes{}, true
	}
	return b.FakeBackend.Frame(pane)
}

func (b *crewBackend) Show(panes, live []string) {
	b.shownPanes = slices.Clone(panes)
	b.shownLive = slices.Clone(live)
}

func (b *crewBackend) TakeSendResult(pane string) (proto.SendResult, bool) {
	r, ok := b.sendResults[pane]
	delete(b.sendResults, pane)
	return r, ok
}

func (b *crewBackend) Chat(id string) (session.Snapshot, bool) {
	if b.chatCalls == nil {
		b.chatCalls = map[string]int{}
	}
	b.chatCalls[id]++
	if !b.chatReady[id] {
		return session.Snapshot{}, false
	}
	return b.chats[id], true
}

func (b *crewBackend) ChatResults(id string) []chatin.Result {
	r := b.chatResults[id]
	delete(b.chatResults, id)
	return r
}

func gridFromLines(lines ...string) vt.Grid {
	cols := 60
	for _, l := range lines {
		if len(l) > cols {
			cols = len(l)
		}
	}
	rows := max(len(lines), 8)
	cells := make([]vt.Cell, cols*rows)
	for y, l := range lines {
		for x, ch := range []rune(l) {
			if x >= cols {
				break
			}
			cells[y*cols+x] = vt.Cell{Content: string(ch), Width: 1}
		}
	}
	return vt.Grid{Cols: cols, Rows: rows, Cells: cells}
}

// TestCrewAutoOpenOnFirstWorker verifies the right panel auto-opens on Crew
// the first time a tab starts a worker, stays closed after the user dismisses
// it, and waits until a background tab is focused before opening.
func TestCrewAutoOpenOnFirstWorker(t *testing.T) {
	now := time.Now()
	fb := NewFakeBackend()
	fb.st = model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main", UsedAt: now, Order: []string{"lead", "other"}}},
		Workspaces: []model.Workspace{
			{ID: "lead", SessionID: "s1", Name: "lead", NameSet: true, ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p-lead"}}}},
			{ID: "other", SessionID: "s1", Name: "other", NameSet: true, ActiveTab: "t2", Tabs: []model.Tab{{ID: "t2", Layout: &layout.Node{Pane: "p-other"}}}},
		},
		Panes: []model.Pane{
			{ID: "p-lead", WorkspaceID: "lead", Provider: model.ProviderClaude},
			{ID: "p-other", WorkspaceID: "other", Provider: model.ProviderClaude},
		},
	}
	b := &crewBackend{FakeBackend: fb, level: proto.Level, grids: map[string]vt.Grid{}, sendResults: map[string]proto.SendResult{}}
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide}}
	var ops op.Ops
	frame := func() {
		ops.Reset()
		u.layout(gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1440, 800)), Now: now})
	}

	// Frame 1: no workers yet; panel stays closed.
	frame()
	if u.nav.panelOpen {
		t.Fatal("panel opened with no workers")
	}

	// Lead starts its first worker: panel auto-opens on Crew.
	fb.st.Workspaces = append(fb.st.Workspaces, model.Workspace{
		ID: "w1", SessionID: "s1", Name: "eng-3473", NameSet: true, Parent: "lead",
		ActiveTab: "tw1", Tabs: []model.Tab{{ID: "tw1", Layout: &layout.Node{Pane: "pw1"}}},
	})
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pw1", WorkspaceID: "w1", Provider: model.ProviderClaude})
	fb.st.Activities = append(fb.st.Activities, model.Activity{PaneID: "pw1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now})
	frame()
	if !u.nav.panelOpen {
		t.Fatal("panel did not auto-open when lead started its first worker")
	}

	// User closes panel; starting a second worker must not reopen it.
	u.nav.panelOpen = false
	frame()
	fb.st.Workspaces = append(fb.st.Workspaces, model.Workspace{
		ID: "w2", SessionID: "s1", Name: "eng-3474", NameSet: true, Parent: "lead",
		ActiveTab: "tw2", Tabs: []model.Tab{{ID: "tw2", Layout: &layout.Node{Pane: "pw2"}}},
	})
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pw2", WorkspaceID: "w2", Provider: model.ProviderClaude})
	frame()
	if u.nav.panelOpen {
		t.Fatal("panel reopened after user dismissed it")
	}

	// Background tab "other" starts a worker while "lead" is focused: stays closed on lead.
	fb.st.Workspaces = append(fb.st.Workspaces, model.Workspace{
		ID: "w-bg", SessionID: "s1", Name: "bg-worker", NameSet: true, Parent: "other",
		ActiveTab: "twbg", Tabs: []model.Tab{{ID: "twbg", Layout: &layout.Node{Pane: "pwbg"}}},
	})
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pwbg", WorkspaceID: "w-bg", Provider: model.ProviderClaude})
	frame()
	if u.nav.panelOpen {
		t.Fatal("panel opened on lead when background tab other started a worker")
	}

	// Switching to "other" auto-opens the panel once for it.
	st := b.State()
	u.nav.selectWorkspace(&st, "other", "")
	frame()
	if !u.nav.panelOpen {
		t.Fatal("panel did not auto-open when switching to tab that started its first worker")
	}
}

// TestCrewAutoOpenSkipsUnfocusedChatsAndPastSubagents verifies syncCrewAutoOpen
// never subscribes to non-focused chats, does not auto-open when a chat's first
// loaded snapshot already carries past subagents (GUI restart), and DOES
// auto-open when a new subagent arrives after the chat's initial snapshot.
func TestCrewAutoOpenSkipsUnfocusedChatsAndPastSubagents(t *testing.T) {
	now := time.Now()
	str := func(s string) *string { return &s }
	subSnap := func(id string, rev int64, withSub bool) session.Snapshot {
		s := session.Snapshot{
			SessionID: id, Provider: model.ProviderClaude, Revision: rev,
			Turns: []session.TurnSummary{{ID: "t1", RequestText: "go", StartedAt: now.UTC().Format(time.RFC3339Nano)}},
		}
		if withSub {
			s.Content = []session.Item{{
				ID: "sub1", Kind: session.KindToolCall, TurnID: str("t1"),
				CreatedAt: now.UTC().Format(time.RFC3339Nano),
				Tool: &session.ToolCall{
					CallID: "call-1", ToolName: "Agent", Status: "running",
					Input: json.RawMessage(`{"description":"recon","subagent_type":"Explore"}`),
				},
			}}
		}
		return s
	}

	fb := NewFakeBackend()
	fb.st = model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main", UsedAt: now, Order: []string{"tab-old", "tab-bg", "tab-new"}}},
		Chats: []model.Chat{
			{ID: "c-old", WorkspaceID: "tab-old", Provider: model.ProviderClaude},
			{ID: "c-bg", WorkspaceID: "tab-bg", Provider: model.ProviderClaude},
			{ID: "c-new", WorkspaceID: "tab-new", Provider: model.ProviderClaude},
		},
		Workspaces: []model.Workspace{
			{ID: "tab-old", SessionID: "s1", Name: "old", NameSet: true, Chat: "c-old"},
			{ID: "tab-bg", SessionID: "s1", Name: "bg", NameSet: true, Chat: "c-bg"},
			{ID: "tab-new", SessionID: "s1", Name: "new", NameSet: true, Chat: "c-new"},
		},
	}
	b := &crewBackend{
		FakeBackend: fb,
		level:       proto.Level,
		chats: map[string]session.Snapshot{
			"c-old": subSnap("c-old", 1, true),
			"c-bg":  subSnap("c-bg", 1, true),
			"c-new": subSnap("c-new", 1, false),
		},
		chatReady: map[string]bool{}, // not loaded yet at crewInit (GUI restart)
	}
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide}}
	st := b.State()
	u.nav.sync(&st)

	// Frame 1 (crewInit): snapshots not loaded yet.
	u.syncCrewAutoOpen(&st)
	if u.nav.panelOpen {
		t.Fatal("panel opened before snapshots loaded")
	}

	// Unfocused chat c-bg must never be queried by syncCrewAutoOpen.
	b.chatReady["c-old"] = true
	b.chatReady["c-bg"] = true
	u.syncCrewAutoOpen(&st)
	if b.chatCalls["c-bg"] != 0 {
		t.Fatalf("syncCrewAutoOpen called Chat on unfocused tab c-bg %d times, want 0", b.chatCalls["c-bg"])
	}
	// First loaded snapshot of c-old has a past subagent: must NOT auto-open.
	if u.nav.panelOpen {
		t.Fatal("panel auto-opened on past subagent when chat snapshot first loaded")
	}

	// Switch to tab-new: first loaded snapshot has no subagents.
	u.nav.selectWorkspace(&st, "tab-new", "")
	b.chatReady["c-new"] = true
	u.syncCrewAutoOpen(&st)
	if u.nav.panelOpen {
		t.Fatal("panel opened on tab-new with no subagents")
	}

	// A new subagent arrives in a newer revision after tab-new's state is known: auto-opens!
	b.chats["c-new"] = subSnap("c-new", 2, true)
	u.syncCrewAutoOpen(&st)
	if !u.nav.panelOpen {
		t.Fatal("panel did not auto-open when a new subagent started after initial load")
	}
}

// TestCrewActionsSendPressKillAndScreen verifies Crew actions wire through
// proto.Send, proto.Press, proto.Answer, proto.FormAnswer, proto.KillSession,
// live pane frames, and truthful SendResult/ChatResult feedback, and that
// approvals/menus never fall back to typed text.
func TestCrewActionsSendPressKillAndScreen(t *testing.T) {
	now := time.Now()
	askAt := now.Add(-3 * time.Minute)
	fb := NewFakeBackend()
	fb.st = model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main", UsedAt: now, Order: []string{"lead"}}},
		Chats:    []model.Chat{{ID: "c-worker", WorkspaceID: "w-chat", Provider: model.ProviderClaude}},
		Workspaces: []model.Workspace{
			{ID: "lead", SessionID: "s1", Name: "lead", NameSet: true, ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p-lead"}}}},
			{ID: "w-ask", SessionID: "s1", Name: "top-memory", NameSet: true, Parent: "lead", ActiveTab: "ta", Tabs: []model.Tab{{ID: "ta", Layout: &layout.Node{Pane: "p-ask"}}}},
			{ID: "w-multi", SessionID: "s1", Name: "multi-pane", NameSet: true, Parent: "lead", ActiveTab: "tm", Tabs: []model.Tab{{ID: "tm", Layout: &layout.Node{Dir: layout.Horizontal, Children: []*layout.Node{{Pane: "p-shell"}, {Pane: "p-agent"}}}}}},
			{ID: "w-chat", SessionID: "s1", Name: "chat-worker", NameSet: true, Parent: "lead", Chat: "c-worker"},
		},
		Panes: []model.Pane{
			{ID: "p-lead", WorkspaceID: "lead", Provider: model.ProviderClaude},
			{ID: "p-ask", WorkspaceID: "w-ask", Provider: model.ProviderClaude},
			{ID: "p-shell", WorkspaceID: "w-multi", Provider: model.ProviderTerminal},
			{ID: "p-agent", WorkspaceID: "w-multi", Provider: model.ProviderClaude},
		},
		Activities: []model.Activity{
			{PaneID: "p-ask", WorkspaceID: "w-ask", Provider: model.ProviderClaude, State: model.StateAwaitingInput, Detail: "Under Top CPU or replace swap?", Buttons: []string{"Under Top CPU", "Replace swap"}, UpdatedAt: askAt},
			{PaneID: "p-agent", WorkspaceID: "w-multi", Provider: model.ProviderClaude, State: model.StatePendingApproval, Detail: "rm -rf tmp", UpdatedAt: askAt},
		},
		Forms: []model.Form{
			{ID: "f-btn", WorkspaceID: "w-ask", PaneID: "p-ask", Title: "Deploy?", Waits: true, Spec: `<form title="Deploy?"><button id="go">Go</button><button cancel>Cancel</button></form>`},
		},
		WorkerHistory: map[string][]model.WorkerEvent{
			"w-ask":   {{State: model.LaneWorking, At: now.Add(-15 * time.Minute)}, {State: model.LaneNeedsYou, At: askAt}},
			"w-multi": {{State: model.LaneWorking, At: now.Add(-10 * time.Minute)}, {State: model.LaneNeedsYou, At: askAt}},
		},
	}
	b := &crewBackend{
		FakeBackend: fb,
		level:       proto.Level,
		grids: map[string]vt.Grid{
			"p-ask":   gridFromLines("line 1", "line 2", "line 3", "line 4", "line 5", "line 6", "line 7"),
			"p-agent": gridFromLines("l1", "l2", "l3", "l4", "l5", "l6", "l7"),
		},
		sendResults: map[string]proto.SendResult{},
		chatResults: map[string][]chatin.Result{},
	}
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide, panelOpen: true}}
	var ops op.Ops
	frameAt := now
	frame := func() {
		ops.Reset()
		u.layout(gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1440, 800)), Now: frameAt})
		frameAt = frameAt.Add(time.Second)
	}
	frame()
	frame()

	// Opened needs-you pane is kept live in View.
	if !slices.Contains(b.shownLive, "p-ask") {
		t.Fatalf("shownLive = %v, want p-ask included", b.shownLive)
	}

	// crewWorkers picks Activity.PaneID (p-agent, not p-shell), sets ChatID for chat-only worker, and parses button-only form.
	st := b.State()
	workers := u.crewWorkers(&st, st.Workspaces[0])
	byID := map[string]panel.Worker{}
	for _, w := range workers {
		byID[w.ID] = w
	}
	if byID["w-multi"].PaneID != "p-agent" {
		t.Fatalf("w-multi PaneID = %q, want p-agent (from Activity.PaneID)", byID["w-multi"].PaneID)
	}
	if byID["w-chat"].PaneID != "" || byID["w-chat"].ChatID != "c-worker" {
		t.Fatalf("w-chat = (pane=%q, chat=%q), want (\"\", \"c-worker\")", byID["w-chat"].PaneID, byID["w-chat"].ChatID)
	}
	if byID["w-ask"].FormID != "f-btn" || len(byID["w-ask"].FormButtons) != 2 {
		t.Fatalf("w-ask form = (%q, %+v), want f-btn with 2 buttons", byID["w-ask"].FormID, byID["w-ask"].FormButtons)
	}

	// lastScreenLines trims to the last 6 non-empty lines.
	lines := lastScreenLines(b.grids["p-agent"], 6)
	if len(lines) != 6 || lines[0].Text != "l2" || lines[5].Text != "l7" {
		t.Fatalf("lastScreenLines = %+v, want l2..l7", lines)
	}

	// Option digit routes through proto.Send and waits for SendResult.
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAnswer, WorkspaceID: "w-ask", PaneID: "p-ask", Text: "1"})
	if !slices.ContainsFunc(b.Sent(), func(m any) bool {
		s, ok := m.(proto.Send)
		return ok && s.Pane == "p-ask" && s.Text == "1"
	}) {
		t.Fatalf("sent = %#v, want proto.Send \"1\"", b.Sent())
	}
	b.sendResults["p-ask"] = proto.SendResult{Pane: "p-ask", Delivered: true}
	u.pollCrewSendResults()
	if u.panel.pendingSends["p-ask"] != "" {
		t.Fatal("pendingSends still set after SendResult")
	}

	// TUI menu answer routes through proto.Press and waits for SendResult.
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAnswer, WorkspaceID: "w-ask", PaneID: "p-ask", Text: "Under Top CPU", Menu: true, At: askAt.UnixNano()})
	if !slices.ContainsFunc(b.Sent(), func(m any) bool {
		p, ok := m.(proto.Press)
		return ok && p.Pane == "p-ask" && p.Label == "Under Top CPU" && p.At == askAt.UnixNano()
	}) {
		t.Fatalf("sent = %#v, want proto.Press Under Top CPU", b.Sent())
	}
	if u.panel.pendingSends["p-ask"] != "w-ask" {
		t.Fatal("proto.Press should track pendingSends until daemon SendResult arrives")
	}

	// Waiting pitwall form answer sends proto.FormAnswer, never proto.Send.
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewFormAnswer, WorkspaceID: "w-ask", PaneID: "p-ask", FormID: "f-btn", FormButtonID: "go"})
	if !slices.ContainsFunc(b.Sent(), func(m any) bool {
		fa, ok := m.(proto.FormAnswer)
		return ok && fa.ID == "f-btn" && !fa.Cancel && fa.Answers == `{"button":"go"}`
	}) {
		t.Fatalf("sent = %#v, want proto.FormAnswer go", b.Sent())
	}

	// Chat-only worker sends proto.ChatSend and reports real queued status from ChatResults.
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewSend, WorkspaceID: "w-chat", ChatID: "c-worker", Text: "status?"})
	if !slices.ContainsFunc(b.Sent(), func(m any) bool {
		cs, ok := m.(proto.ChatSend)
		return ok && cs.Chat == "c-worker" && cs.Text == "status?"
	}) {
		t.Fatalf("sent = %#v, want proto.ChatSend", b.Sent())
	}
	if u.panel.pendingChats["c-worker"] != "w-chat" {
		t.Fatal("ChatSend should wait on ChatResults instead of assuming delivered")
	}
	b.chatResults["c-worker"] = []chatin.Result{{Req: proto.ChatSend{Chat: "c-worker", Text: "status?"}, Note: "queued"}}
	u.pollCrewSendResults()
	if u.panel.pendingChats["c-worker"] != "" {
		t.Fatal("pendingChats still set after ChatResult")
	}

	// Approval when daemon cannot take proto.Answer must NEVER fall back to typed text.
	b.level = proto.Since(proto.Answer{}) - 1
	beforeCount := len(b.Sent())
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAnswer, WorkspaceID: "w-multi", PaneID: "p-agent", Text: "Deny", Approval: true, Allow: false, At: askAt.UnixNano()})
	if len(b.Sent()) != beforeCount {
		t.Fatalf("approval with old daemon sent %#v, want nothing sent", b.Sent()[beforeCount:])
	}

	// Menu option when daemon cannot take proto.Press must NEVER fall back to typed text.
	b.level = proto.Since(proto.Press{}) - 1
	beforeCount = len(b.Sent())
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAnswer, WorkspaceID: "w-ask", PaneID: "p-ask", Text: "Replace swap", Menu: true, At: askAt.UnixNano()})
	if len(b.Sent()) != beforeCount {
		t.Fatalf("menu option with old daemon sent %#v, want nothing sent", b.Sent()[beforeCount:])
	}

	// Approval when daemon supports Answer and activity is remote.Answerable sends proto.Answer.
	b.level = proto.Level
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAnswer, WorkspaceID: "w-multi", PaneID: "p-agent", Text: "Deny", Approval: true, Allow: false, At: askAt.UnixNano()})
	if !slices.ContainsFunc(b.Sent(), func(m any) bool {
		a, ok := m.(proto.Answer)
		return ok && a.Pane == "p-agent" && !a.Allow && a.At == askAt.UnixNano()
	}) {
		t.Fatalf("sent = %#v, want proto.Answer Deny on p-agent", b.Sent())
	}

	// Approval on non-Answerable provider sends nothing.
	st.Activities[1].Provider = model.ProviderTerminal
	beforeCount = len(b.Sent())
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAnswer, WorkspaceID: "w-multi", PaneID: "p-agent", Text: "Allow", Approval: true, Allow: true, At: askAt.UnixNano()})
	if len(b.Sent()) != beforeCount {
		t.Fatalf("non-answerable approval sent %#v, want nothing", b.Sent()[beforeCount:])
	}

	// Open tab switches workspace.
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewOpen, WorkspaceID: "w-multi", PaneID: "p-agent"})
	if u.nav.workspace != "w-multi" {
		t.Fatalf("workspace = %q, want w-multi", u.nav.workspace)
	}

	// Kill emits proto.KillSession.
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewKill, WorkspaceID: "w-multi", PaneID: "p-agent"})
	if !slices.ContainsFunc(b.Sent(), func(m any) bool {
		k, ok := m.(proto.KillSession)
		return ok && k.WorkspaceID == "w-multi"
	}) {
		t.Fatalf("sent = %#v, want proto.KillSession w-multi", b.Sent())
	}
}

// TestCrewPreservesViewPerTab verifies switching tabs preserves each tab's
// chosen panel view (such as Changes or Timeline) instead of resetting it.
func TestCrewPreservesViewPerTab(t *testing.T) {
	now := time.Now()
	fb := NewFakeBackend()
	fb.st = model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main", UsedAt: now, Order: []string{"a", "b"}}},
		Workspaces: []model.Workspace{
			{ID: "a", SessionID: "s1", Name: "a", NameSet: true, ActiveTab: "ta", Tabs: []model.Tab{{ID: "ta", Layout: &layout.Node{Pane: "pa"}}}},
			{ID: "b", SessionID: "s1", Name: "b", NameSet: true, ActiveTab: "tb", Tabs: []model.Tab{{ID: "tb", Layout: &layout.Node{Pane: "pb"}}}},
			{ID: "wa", SessionID: "s1", Name: "wa", NameSet: true, Parent: "a", ActiveTab: "twa", Tabs: []model.Tab{{ID: "twa", Layout: &layout.Node{Pane: "pwa"}}}},
			{ID: "wb", SessionID: "s1", Name: "wb", NameSet: true, Parent: "b", ActiveTab: "twb", Tabs: []model.Tab{{ID: "twb", Layout: &layout.Node{Pane: "pwb"}}}},
		},
		Panes: []model.Pane{
			{ID: "pa", WorkspaceID: "a", Provider: model.ProviderClaude},
			{ID: "pb", WorkspaceID: "b", Provider: model.ProviderClaude},
			{ID: "pwa", WorkspaceID: "wa", Provider: model.ProviderClaude},
			{ID: "pwb", WorkspaceID: "wb", Provider: model.ProviderClaude},
		},
	}
	b := &crewBackend{FakeBackend: fb, level: proto.Level, grids: map[string]vt.Grid{}, sendResults: map[string]proto.SendResult{}}
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide, panelOpen: true}}
	var ops op.Ops
	frameAt := now
	frame := func() {
		ops.Reset()
		u.layout(gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1440, 800)), Now: frameAt})
		frameAt = frameAt.Add(time.Second)
	}
	frame()
	frame()
	// User picks Changes on tab a.
	u.panel.view.SetView(panel.ViewChanges)
	frame()
	if u.panel.view.View() != panel.ViewChanges {
		t.Fatalf("tab a view = %q, want changes", u.panel.view.View())
	}
	// Switch to tab b: defaults to Crew (tab b has workers).
	st := b.State()
	u.nav.selectWorkspace(&st, "b", "")
	frame()
	if u.panel.view.View() != panel.ViewCrew {
		t.Fatalf("tab b view = %q, want crew", u.panel.view.View())
	}
	// Switch back to tab a: restores Changes.
	u.nav.selectWorkspace(&st, "a", "")
	frame()
	if u.panel.view.View() != panel.ViewChanges {
		t.Fatalf("returned to tab a view = %q, want changes preserved", u.panel.view.View())
	}
}

// TestCrewDisappearsAutoOpenAndTabView verifies:
//  1. A chat whose initial snapshot holds only stale (20h-old) finished
//     subagents does not auto-open on initial load, and DOES auto-open when a
//     new subagent starts later.
//  2. A pending auto-open for a background tab is dropped (without opening
//     Changes or burning autoOpened) if its worker closes before the tab is
//     focused.
//  3. When Crew disappears on a tab viewing Crew, the panel falls back to
//     Changes without pinning the tab to Changes; when Crew returns, Crew
//     becomes active again unless the user had explicitly chosen Changes.
func TestCrewDisappearsAutoOpenAndTabView(t *testing.T) {
	now := time.Now()
	str := func(s string) *string { return &s }
	staleDone := now.Add(-20 * time.Hour).UTC().Format(time.RFC3339Nano)
	staleStart := now.Add(-21 * time.Hour).UTC().Format(time.RFC3339Nano)
	freshStart := now.Add(-10 * time.Second).UTC().Format(time.RFC3339Nano)

	staleSnap := session.Snapshot{
		SessionID: "c-stale", Provider: model.ProviderClaude, Revision: 1,
		Turns: []session.TurnSummary{{ID: "t1", RequestText: "old", StartedAt: staleStart, CompletedAt: &staleDone}},
		Content: []session.Item{{
			ID: "sub-old", Kind: session.KindToolCall, TurnID: str("t1"),
			CreatedAt: staleStart, UpdatedAt: staleDone,
			Tool: &session.ToolCall{
				CallID: "call-old", ToolName: "Agent", Status: "completed",
				StartedAt: staleStart, EndedAt: staleDone,
				Input: json.RawMessage(`{"description":"old review","subagent_type":"Explore"}`),
			},
		}},
	}
	freshSnap := staleSnap
	freshSnap.Revision = 2
	freshSnap.Turns = append(slices.Clone(staleSnap.Turns), session.TurnSummary{ID: "t2", RequestText: "new", StartedAt: freshStart})
	freshSnap.Content = append(slices.Clone(staleSnap.Content), session.Item{
		ID: "sub-new", Kind: session.KindToolCall, TurnID: str("t2"),
		CreatedAt: freshStart,
		Tool: &session.ToolCall{
			CallID: "call-new", ToolName: "Agent", Status: "running",
			StartedAt: freshStart,
			Input:     json.RawMessage(`{"description":"new recon","subagent_type":"Explore"}`),
		},
	})

	fb := NewFakeBackend()
	fb.st = model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main", UsedAt: now, Order: []string{"lead", "bg", "pinned"}}},
		Chats:    []model.Chat{{ID: "c-stale", WorkspaceID: "lead", Provider: model.ProviderClaude}},
		Workspaces: []model.Workspace{
			{ID: "lead", SessionID: "s1", Name: "lead", NameSet: true, Chat: "c-stale"},
			{ID: "bg", SessionID: "s1", Name: "bg", NameSet: true, ActiveTab: "tbg", Tabs: []model.Tab{{ID: "tbg", Layout: &layout.Node{Pane: "pbg"}}}},
			{ID: "pinned", SessionID: "s1", Name: "pinned", NameSet: true, ActiveTab: "tp", Tabs: []model.Tab{{ID: "tp", Layout: &layout.Node{Pane: "pp"}}}},
			{ID: "wp", SessionID: "s1", Name: "wp", NameSet: true, Parent: "pinned", ActiveTab: "twp", Tabs: []model.Tab{{ID: "twp", Layout: &layout.Node{Pane: "pwp"}}}},
		},
		Panes: []model.Pane{
			{ID: "pbg", WorkspaceID: "bg", Provider: model.ProviderClaude},
			{ID: "pp", WorkspaceID: "pinned", Provider: model.ProviderClaude},
			{ID: "pwp", WorkspaceID: "wp", Provider: model.ProviderClaude},
		},
	}
	b := &crewBackend{
		FakeBackend: fb,
		level:       proto.Level,
		grids:       map[string]vt.Grid{},
		sendResults: map[string]proto.SendResult{},
		chats:       map[string]session.Snapshot{"c-stale": staleSnap},
		chatReady:   map[string]bool{"c-stale": true},
	}
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide}}
	var ops op.Ops
	frameAt := now
	frame := func() {
		ops.Reset()
		u.layout(gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1440, 800)), Now: frameAt})
		frameAt = frameAt.Add(time.Second)
	}

	// Frame 1 & 2: stale subagent does not auto-open the panel.
	frame()
	frame()
	if u.nav.panelOpen {
		t.Fatal("panel auto-opened for stale finished subagent")
	}

	// Background tab "bg" starts a worker, then that worker closes before "bg"
	// is focused: switching to "bg" must NOT open the panel or burn autoOpened.
	wbg := model.Workspace{ID: "wbg", SessionID: "s1", Name: "wbg", NameSet: true, Parent: "bg", ActiveTab: "twbg", Tabs: []model.Tab{{ID: "twbg", Layout: &layout.Node{Pane: "pwbg"}}}}
	fb.st.Workspaces = append(fb.st.Workspaces, wbg)
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pwbg", WorkspaceID: "wbg", Provider: model.ProviderClaude})
	frame()
	fb.st.Workspaces = fb.st.Workspaces[:len(fb.st.Workspaces)-1]
	fb.st.Panes = fb.st.Panes[:len(fb.st.Panes)-1]
	st := b.State()
	u.nav.selectWorkspace(&st, "bg", "")
	frame()
	if u.nav.panelOpen {
		t.Fatal("panel auto-opened on bg after its worker had already closed")
	}
	// Starting a new worker on "bg" now still auto-opens Crew.
	fb.st.Workspaces = append(fb.st.Workspaces, wbg)
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pwbg", WorkspaceID: "wbg", Provider: model.ProviderClaude})
	frame()
	if !u.nav.panelOpen || u.panel.view.View() != panel.ViewCrew {
		t.Fatalf("bg after fresh worker: open=%v view=%q, want open+crew", u.nav.panelOpen, u.panel.view.View())
	}

	// When "bg" loses its worker while viewing Crew, it falls back to Changes;
	// when a worker returns, Crew becomes active again (not pinned to Changes).
	fb.st.Workspaces = fb.st.Workspaces[:len(fb.st.Workspaces)-1]
	fb.st.Panes = fb.st.Panes[:len(fb.st.Panes)-1]
	frame()
	if u.panel.view.View() != panel.ViewChanges {
		t.Fatalf("bg after Crew disappeared: view=%q, want changes", u.panel.view.View())
	}
	fb.st.Workspaces = append(fb.st.Workspaces, wbg)
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pwbg", WorkspaceID: "wbg", Provider: model.ProviderClaude})
	frame()
	if u.panel.view.View() != panel.ViewCrew {
		t.Fatalf("bg after Crew returned: view=%q, want crew", u.panel.view.View())
	}

	// On "pinned", the user explicitly chooses Changes while Crew exists; if
	// Crew disappears and later returns, Changes stays preserved.
	st = b.State()
	u.nav.selectWorkspace(&st, "pinned", "")
	frame()
	u.panel.view.SetView(panel.ViewChanges)
	frame()
	if u.panel.view.View() != panel.ViewChanges {
		t.Fatalf("pinned explicit Changes: view=%q", u.panel.view.View())
	}
	// Remove wp (index 3) so Crew disappears on "pinned".
	wp := fb.st.Workspaces[3]
	fb.st.Workspaces = slices.Delete(fb.st.Workspaces, 3, 4)
	frame()
	if u.panel.view.View() != panel.ViewChanges {
		t.Fatalf("pinned without Crew: view=%q, want changes", u.panel.view.View())
	}
	// Re-add wp: user's explicit Changes choice stays preserved.
	fb.st.Workspaces = append(fb.st.Workspaces, wp)
	frame()
	if u.panel.view.View() != panel.ViewChanges {
		t.Fatalf("pinned after Crew returned: view=%q, want explicit changes preserved", u.panel.view.View())
	}

	// Switch back to "lead" (closed panel, only stale subagent so far), then a
	// new subagent arrives: panel auto-opens on Crew!
	u.nav.panelOpen = false
	st = b.State()
	u.nav.selectWorkspace(&st, "lead", "")
	frame()
	b.chats["c-stale"] = freshSnap
	frame()
	if !u.nav.panelOpen || u.panel.view.View() != panel.ViewCrew {
		t.Fatalf("lead after new subagent following stale ones: open=%v view=%q, want open+crew", u.nav.panelOpen, u.panel.view.View())
	}
}
