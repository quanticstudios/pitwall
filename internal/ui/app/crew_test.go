package app

import (
	"encoding/json"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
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

func TestCrewWorkerRoleFollowsStage(t *testing.T) {
	worker := model.Workspace{ID: "w"}
	st := model.State{}
	u := ui{}
	got := u.crewWorker(&st, &worker, model.Worker{ID: worker.ID}, false)
	if got.Agent != "" || got.Face != nil {
		t.Fatalf("unnamed worker = %q, %+v", got.Agent, got.Face)
	}
	worker.Lane = model.Lane{
		Stages: []model.StageStep{{Agent: "engineer"}, {Agent: "reviewer"}},
	}
	for index, title := range []string{"Engineer", "Reviewer"} {
		worker.Lane.StageIndex = index
		worker.Lane.Agent = worker.Lane.CurrentStage()
		got = u.crewWorker(&st, &worker, model.Worker{ID: worker.ID}, false)
		if got.Agent != worker.Lane.Agent || got.Face == nil || got.Face.Title != title {
			t.Errorf("stage %d has role %q, face %+v, want %q", index, got.Agent, got.Face, title)
		}
	}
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
	if u.nav.panelOpen() {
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
	if !u.nav.panelOpen() {
		t.Fatal("panel did not auto-open when lead started its first worker")
	}

	// User closes panel; starting a second worker must not reopen it.
	u.nav.setPanel(false)
	frame()
	fb.st.Workspaces = append(fb.st.Workspaces, model.Workspace{
		ID: "w2", SessionID: "s1", Name: "eng-3474", NameSet: true, Parent: "lead",
		ActiveTab: "tw2", Tabs: []model.Tab{{ID: "tw2", Layout: &layout.Node{Pane: "pw2"}}},
	})
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pw2", WorkspaceID: "w2", Provider: model.ProviderClaude})
	frame()
	if u.nav.panelOpen() {
		t.Fatal("panel reopened after user dismissed it")
	}

	// Background tab "other" starts a worker while "lead" is focused: stays closed on lead.
	fb.st.Workspaces = append(fb.st.Workspaces, model.Workspace{
		ID: "w-bg", SessionID: "s1", Name: "bg-worker", NameSet: true, Parent: "other",
		ActiveTab: "twbg", Tabs: []model.Tab{{ID: "twbg", Layout: &layout.Node{Pane: "pwbg"}}},
	})
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pwbg", WorkspaceID: "w-bg", Provider: model.ProviderClaude})
	frame()
	if u.nav.panelOpen() {
		t.Fatal("panel opened on lead when background tab other started a worker")
	}

	// Switching to "other" auto-opens the panel once for it.
	st := b.State()
	u.nav.selectWorkspace(&st, "other", "")
	frame()
	if !u.nav.panelOpen() {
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
	if u.nav.panelOpen() {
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
	if u.nav.panelOpen() {
		t.Fatal("panel auto-opened on past subagent when chat snapshot first loaded")
	}

	// Switch to tab-new: first loaded snapshot has no subagents.
	u.nav.selectWorkspace(&st, "tab-new", "")
	b.chatReady["c-new"] = true
	u.syncCrewAutoOpen(&st)
	if u.nav.panelOpen() {
		t.Fatal("panel opened on tab-new with no subagents")
	}

	// A new subagent arrives in a newer revision after tab-new's state is known: auto-opens!
	b.chats["c-new"] = subSnap("c-new", 2, true)
	u.syncCrewAutoOpen(&st)
	if !u.nav.panelOpen() {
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
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide, panelTabs: allPanels(b)}}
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
// chosen panel view (such as Timeline) instead of resetting it.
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
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide, panelTabs: allPanels(b)}}
	var ops op.Ops
	frameAt := now
	frame := func() {
		ops.Reset()
		u.layout(gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1440, 800)), Now: frameAt})
		frameAt = frameAt.Add(time.Second)
	}
	frame()
	frame()
	// User picks Timeline on tab a.
	u.panel.view.SetView(panel.ViewTimeline)
	frame()
	if u.panel.view.View() != panel.ViewTimeline {
		t.Fatalf("tab a view = %q, want timeline", u.panel.view.View())
	}
	// Switch to tab b: defaults to Crew (tab b has workers).
	st := b.State()
	u.nav.selectWorkspace(&st, "b", "")
	frame()
	if u.panel.view.View() != panel.ViewCrew {
		t.Fatalf("tab b view = %q, want crew", u.panel.view.View())
	}
	// Switch back to tab a: restores Timeline.
	u.nav.selectWorkspace(&st, "a", "")
	frame()
	if u.panel.view.View() != panel.ViewTimeline {
		t.Fatalf("returned to tab a view = %q, want timeline preserved", u.panel.view.View())
	}
}

// TestCrewDisappearsAutoOpenAndTabView verifies:
//  1. A chat whose initial snapshot holds only stale (20h-old) finished
//     subagents does not auto-open on initial load, and DOES auto-open when a
//     new subagent starts later.
//  2. A pending auto-open for a background tab is dropped (without opening
//     Timeline or burning autoOpened) if its worker closes before the tab is
//     focused.
//  3. When Crew disappears on a tab viewing Crew, the panel falls back to
//     Timeline without pinning the tab to Timeline; when Crew returns, Crew
//     becomes active again unless the user had explicitly chosen Timeline.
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
	if u.nav.panelOpen() {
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
	if u.nav.panelOpen() {
		t.Fatal("panel auto-opened on bg after its worker had already closed")
	}
	// Starting a new worker on "bg" now still auto-opens Crew.
	fb.st.Workspaces = append(fb.st.Workspaces, wbg)
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pwbg", WorkspaceID: "wbg", Provider: model.ProviderClaude})
	frame()
	if !u.nav.panelOpen() || u.panel.view.View() != panel.ViewCrew {
		t.Fatalf("bg after fresh worker: open=%v view=%q, want open+crew", u.nav.panelOpen(), u.panel.view.View())
	}

	// When "bg" loses its worker while viewing Crew, it falls back to Timeline;
	// when a worker returns, Crew becomes active again (not pinned to Timeline).
	fb.st.Workspaces = fb.st.Workspaces[:len(fb.st.Workspaces)-1]
	fb.st.Panes = fb.st.Panes[:len(fb.st.Panes)-1]
	frame()
	if u.panel.view.View() != panel.ViewTimeline {
		t.Fatalf("bg after Crew disappeared: view=%q, want timeline", u.panel.view.View())
	}
	fb.st.Workspaces = append(fb.st.Workspaces, wbg)
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "pwbg", WorkspaceID: "wbg", Provider: model.ProviderClaude})
	frame()
	if u.panel.view.View() != panel.ViewCrew {
		t.Fatalf("bg after Crew returned: view=%q, want crew", u.panel.view.View())
	}

	// On "pinned", the user explicitly chooses Timeline while Crew exists; if
	// Crew disappears and later returns, Timeline stays preserved.
	st = b.State()
	u.nav.selectWorkspace(&st, "pinned", "")
	frame()
	u.panel.view.SetView(panel.ViewTimeline)
	frame()
	if u.panel.view.View() != panel.ViewTimeline {
		t.Fatalf("pinned explicit Timeline: view=%q", u.panel.view.View())
	}
	// Remove wp (index 3) so Crew disappears on "pinned".
	wp := fb.st.Workspaces[3]
	fb.st.Workspaces = slices.Delete(fb.st.Workspaces, 3, 4)
	frame()
	if u.panel.view.View() != panel.ViewTimeline {
		t.Fatalf("pinned without Crew: view=%q, want timeline", u.panel.view.View())
	}
	// Re-add wp: user's explicit Timeline choice stays preserved.
	fb.st.Workspaces = append(fb.st.Workspaces, wp)
	frame()
	if u.panel.view.View() != panel.ViewTimeline {
		t.Fatalf("pinned after Crew returned: view=%q, want explicit timeline preserved", u.panel.view.View())
	}

	// Switch back to "lead" (closed panel, only stale subagent so far), then a
	// new subagent arrives: panel auto-opens on Crew!
	u.nav.setPanel(false)
	st = b.State()
	u.nav.selectWorkspace(&st, "lead", "")
	frame()
	b.chats["c-stale"] = freshSnap
	frame()
	frame() // the panel draws from the frame after it opens
	if !u.nav.panelOpen() || u.panel.view.View() != panel.ViewCrew {
		t.Fatalf("lead after new subagent following stale ones: open=%v view=%q, want open+crew", u.nav.panelOpen(), u.panel.view.View())
	}
}

func TestWorkerPeekSourcesAndSubscriptions(t *testing.T) {
	now := time.Now()
	fb := NewFakeBackend()
	fb.st = model.State{
		Sessions: []model.Session{{ID: "s1", Name: "pitwall", UsedAt: now}},
		Workspaces: []model.Workspace{
			{ID: "lead", SessionID: "s1", Name: "lead", NameSet: true, ActiveTab: "t0", Tabs: []model.Tab{{ID: "t0", Layout: &layout.Node{Pane: "p-lead"}}}},
			{ID: "w-claude", SessionID: "s1", Name: "claude-w", NameSet: true, Parent: "lead", ActiveTab: "t1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p-claude"}}}},
			{ID: "w-codex", SessionID: "s1", Name: "codex-w", NameSet: true, Parent: "lead", ActiveTab: "t2", Tabs: []model.Tab{{ID: "t2", Layout: &layout.Node{Pane: "p-codex"}}}},
			{ID: "w-agy", SessionID: "s1", Name: "agy-w", NameSet: true, Parent: "lead", ActiveTab: "t3", Tabs: []model.Tab{{ID: "t3", Layout: &layout.Node{Pane: "p-agy"}}}},
			{ID: "w-idle", SessionID: "s1", Name: "agy-idle", NameSet: true, Parent: "lead", ActiveTab: "t4", Tabs: []model.Tab{{ID: "t4", Layout: &layout.Node{Pane: "p-idle"}}}},
			{ID: "w-shell", SessionID: "s1", Name: "shell-w", NameSet: true, Parent: "lead", ActiveTab: "t5", Tabs: []model.Tab{{ID: "t5", Layout: &layout.Node{Pane: "p-shell"}}}},
			{ID: "w-chat", SessionID: "s1", Name: "chat-w", NameSet: true, Parent: "lead", Chat: "c-worker"},
		},
		Panes: []model.Pane{
			{ID: "p-lead", WorkspaceID: "lead", Provider: model.ProviderClaude},
			{ID: "p-claude", WorkspaceID: "w-claude", Provider: model.ProviderClaude},
			{ID: "p-codex", WorkspaceID: "w-codex", Provider: model.ProviderCodex},
			{ID: "p-agy", WorkspaceID: "w-agy", Provider: model.ProviderAntigravity},
			{ID: "p-idle", WorkspaceID: "w-idle", Provider: model.ProviderAntigravity},
			{ID: "p-shell", WorkspaceID: "w-shell", Provider: model.ProviderTerminal},
		},
	}

	turnID := "t1"
	claudeScreen := gridFromLines(
		"● Streaming the fix summary from Claude.",
		"  Updated the layout metrics.",
		"✽ Moseying… (2s · ↓ 42 tokens)",
		"────────────────────────────────────────────────────────────────────────────────",
		"❯ ",
		"────────────────────────────────────────────────────────────────────────────────",
		"  Opus 5.5 · high · pitwall main · 6% 56k/1.0M",
		"  ⏸ manual mode on",
	)
	codexScreen := gridFromLines(
		"› Fix the legend alignment",
		"",
		"• Centered the legend swatches on the x-height middle.",
		"",
		"› Ask Codex to do anything",
		"",
		"  GPT-6-Luna low · ~/Work/pitwall",
		"  ? for shortcuts",
	)
	agyWorkingScreen := gridFromLines(
		"────────────────────────────────────────────────────────────",
		"> Run the sidebar tests",
		"● Running (go test ./internal/ui/...) (ctrl+o to expand)",
		"⡿  Checking hover allocation path in loadcard before pushing... 14s",
		"────────────────────────────────────────────────────────────────────────────────",
		">",
		"────────────────────────────────────────────────────────────────────────────────",
		"auto · Gemini 4 Neon · xhigh · ~/Work/pitwall/.worktrees/eng-3481",
		"? for shortcuts",
	)
	agyIdleScreen := gridFromLines(
		"────────────────────────────────────────────────────────────────────────────────",
		">",
		"────────────────────────────────────────────────────────────────────────────────",
		"auto · Gemini 4 Neon · xhigh · ~/Work/pitwall/.worktrees/eng-3481",
		"? for shortcuts",
	)
	shellScreen := gridFromLines(
		"line 1",
		"",
		"line 2",
		"   ",
		"line 3",
		"line 4",
		"line 5",
		"line 6",
		"line 7",
		"",
	)

	b := &crewBackend{
		FakeBackend: fb,
		level:       proto.Level,
		chats: map[string]session.Snapshot{
			"p-claude": {
				SessionID: "p-claude",
				Provider:  model.ProviderClaude,
				Turns:     []session.TurnSummary{{ID: turnID, State: session.TurnRunning}},
				Content: []session.Item{
					{ID: "a1", Kind: session.KindAssistantText, TurnID: &turnID, Text: "Line 1\n\nLine 2\nLine 3\nLine 4\nLine 5\nLine 6\nLine 7"},
					{ID: "tc1", Kind: session.KindToolCall, TurnID: &turnID, Tool: &session.ToolCall{ToolName: "Bash", Command: "go test ./internal/ui/...", Status: "running"}},
				},
			},
			// p-codex has a chat snapshot with no assistant text yet: must fall back to LiveScreen.
			"p-codex": {
				SessionID: "p-codex",
				Provider:  model.ProviderCodex,
				Turns:     []session.TurnSummary{{ID: turnID, State: session.TurnRunning}},
				Content:   []session.Item{{ID: "u1", Kind: session.KindUserPrompt, TurnID: &turnID, Text: "Fix the legend alignment"}},
			},
			// p-agy and p-idle have no chat loaded yet: fall back to LiveScreen.
			"c-worker": {
				SessionID: "c-worker",
				Provider:  model.ProviderClaude,
				Content:   []session.Item{{ID: "ac1", Kind: session.KindAssistantText, Text: "Chat worker reply"}},
			},
		},
		chatReady: map[string]bool{"p-claude": true, "p-codex": true, "c-worker": true},
		grids: map[string]vt.Grid{
			"p-claude": claudeScreen,
			"p-codex":  codexScreen,
			"p-agy":    agyWorkingScreen,
			"p-idle":   agyIdleScreen,
			"p-shell":  shellScreen,
		},
		sendResults: map[string]proto.SendResult{},
		chatResults: map[string][]chatin.Result{},
	}

	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide, panelTabs: allPanels(b)}}
	st := b.State()
	u.nav.sync(&st)

	// Closed drawers must NEVER subscribe to worker chats.
	workers := u.crewWorkers(&st, st.Workspaces[0])
	if len(b.chatCalls) != 0 {
		t.Fatalf("closed drawers subscribed to chats: %v, want none", b.chatCalls)
	}
	for _, w := range workers {
		if len(w.Screen) != 0 {
			t.Fatalf("closed worker %s got peek %+v, want empty", w.ID, w.Screen)
		}
	}

	texts := func(ls []panel.ScreenLine) []string {
		out := make([]string, len(ls))
		for i, l := range ls {
			out[i] = l.Text
		}
		return out
	}
	assertNoChrome := func(name string, ls []panel.ScreenLine) {
		t.Helper()
		for _, l := range ls {
			for _, bad := range []string{"────", "❯", "Ask Codex", "? for shortcuts", "Opus 5.5", "GPT-6-Luna", "Gemini 4 Neon", "manual mode"} {
				if strings.Contains(l.Text, bad) {
					t.Errorf("%s peek leaked chrome %q in %q", name, bad, l.Text)
				}
			}
			if strings.TrimSpace(l.Text) == ">" {
				t.Errorf("%s peek leaked empty > prompt", name)
			}
		}
	}

	// Claude pane with chat: last 5 assistant text lines + blue running tool line, no chrome.
	gotClaude := u.workerPeek(&st, "p-claude", "", nil, 6)
	wantClaude := []string{"Line 3", "Line 4", "Line 5", "Line 6", "Line 7", "Running go test ./internal/ui/..."}
	if !slices.Equal(texts(gotClaude), wantClaude) {
		t.Fatalf("claude chat peek = %q, want %q", texts(gotClaude), wantClaude)
	}
	if gotClaude[5].Tone != panel.ToneBlue {
		t.Fatalf("running tool tone = %v, want ToneBlue", gotClaude[5].Tone)
	}
	assertNoChrome("claude-chat", gotClaude)

	// Claude pane without chat: falls back to agent.LiveScreen without input box or footer.
	b.chatReady["p-claude"] = false
	gotClaudeLive := u.workerPeek(&st, "p-claude", "", nil, 6)
	assertNoChrome("claude-live", gotClaudeLive)
	if !slices.ContainsFunc(gotClaudeLive, func(l panel.ScreenLine) bool { return strings.Contains(l.Text, "Streaming the fix summary") }) {
		t.Fatalf("claude live peek = %+v, want LiveScreen reply text", gotClaudeLive)
	}

	// Codex pane whose chat has no assistant text yet: falls back to agent.LiveScreen, never shows input box/footer.
	gotCodex := u.workerPeek(&st, "p-codex", "", nil, 6)
	assertNoChrome("codex-live", gotCodex)
	if !slices.ContainsFunc(gotCodex, func(l panel.ScreenLine) bool { return strings.Contains(l.Text, "Centered the legend swatches") }) {
		t.Fatalf("codex live peek = %+v, want LiveScreen reply text", gotCodex)
	}

	// Antigravity pane without chat: uses LiveScreen thought and running command, never shows input box/footer.
	gotAgy := u.workerPeek(&st, "p-agy", "", nil, 6)
	assertNoChrome("agy-live", gotAgy)
	if !slices.ContainsFunc(gotAgy, func(l panel.ScreenLine) bool { return strings.Contains(l.Text, "Checking hover allocation path") }) {
		t.Fatalf("agy live peek = %+v, want LiveScreen thought", gotAgy)
	}
	if !slices.ContainsFunc(gotAgy, func(l panel.ScreenLine) bool {
		return l.Text == "Running go test ./internal/ui/..." && l.Tone == panel.ToneBlue
	}) {
		t.Fatalf("agy live peek = %+v, want blue running command", gotAgy)
	}

	// Idle Antigravity pane with only TUI chrome on screen: returns empty peek, never leaks chrome.
	gotIdle := u.workerPeek(&st, "p-idle", "", nil, 6)
	assertNoChrome("agy-idle", gotIdle)
	if len(gotIdle) != 0 {
		t.Fatalf("agy idle peek = %+v, want empty", gotIdle)
	}

	// Plain shell pane: keeps raw non-blank screen tail (last 6 non-blank lines).
	gotShell := u.workerPeek(&st, "p-shell", "", nil, 6)
	wantShell := []string{"line 2", "line 3", "line 4", "line 5", "line 6", "line 7"}
	if !slices.Equal(texts(gotShell), wantShell) {
		t.Fatalf("shell peek = %q, want %q", texts(gotShell), wantShell)
	}

	// Chat-only worker: reads its own chat.
	gotChat := u.workerPeek(&st, "", "c-worker", nil, 6)
	if !slices.Equal(texts(gotChat), []string{"Chat worker reply"}) {
		t.Fatalf("chat worker peek = %q, want [Chat worker reply]", texts(gotChat))
	}

	// New turn after an earlier completed turn: previous turn's assistant text
	// must NOT appear above the new running command, and workerPeek must fall
	// back to agent.LiveScreen for the new turn's streaming reply.
	t1, t2 := "t1", "t2"
	b.chatReady["p-claude"] = true
	b.chats["p-claude"] = session.Snapshot{
		SessionID: "p-claude",
		Provider:  model.ProviderClaude,
		Turns: []session.TurnSummary{
			{ID: t1, State: session.TurnCompleted},
			{ID: t2, State: session.TurnRunning},
		},
		Content: []session.Item{
			{ID: "u1", Kind: session.KindUserPrompt, TurnID: &t1, Text: "Old task"},
			{ID: "a1", Kind: session.KindAssistantText, TurnID: &t1, Text: "Previous turn final answer"},
			{ID: "u2", Kind: session.KindUserPrompt, TurnID: &t2, Text: "New task"},
			{ID: "tc2", Kind: session.KindToolCall, TurnID: &t2, Tool: &session.ToolCall{ToolName: "Bash", Command: "go test ./internal/ui/panel", Status: "running"}},
		},
	}
	gotNewTurn := u.workerPeek(&st, "p-claude", "", nil, 6)
	assertNoChrome("claude-new-turn", gotNewTurn)
	for _, l := range gotNewTurn {
		if strings.Contains(l.Text, "Previous turn final answer") {
			t.Fatalf("new turn peek leaked previous turn answer: %+v", gotNewTurn)
		}
	}
	if !slices.ContainsFunc(gotNewTurn, func(l panel.ScreenLine) bool { return strings.Contains(l.Text, "Streaming the fix summary") }) {
		t.Fatalf("new turn peek did not fall back to LiveScreen: %+v", gotNewTurn)
	}
	if !slices.ContainsFunc(gotNewTurn, func(l panel.ScreenLine) bool {
		return l.Text == "Running go test ./internal/ui/panel" && l.Tone == panel.ToneBlue
	}) {
		t.Fatalf("new turn peek missing running tool call: %+v", gotNewTurn)
	}
}

func TestCrewWorkersIdleReasonsFromFleet(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }

	st := model.State{
		Workspaces: []model.Workspace{
			{ID: "lead", Name: "lead", RepoRoot: "/repo"},
			{ID: "w-rep", Name: "rep", Parent: "lead", RepoRoot: "/repo", Lane: model.Lane{Start: ago(20)}},
			{ID: "w-silent", Name: "silent", Parent: "lead", RepoRoot: "/repo", Lane: model.Lane{Start: ago(20)}},
			{ID: "w-unpushed", Name: "unpushed", Parent: "lead", RepoRoot: "/repo", Lane: model.Lane{Start: ago(20)}},
			{ID: "w-shell", Name: "shell", Parent: "lead", RepoRoot: "/repo", Lane: model.Lane{Start: ago(20)}},
		},
		Activities: []model.Activity{
			{PaneID: "p-rep", WorkspaceID: "w-rep", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: ago(1)},
			{PaneID: "p-silent", WorkspaceID: "w-silent", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: ago(3)},
			{PaneID: "p-unpushed", WorkspaceID: "w-unpushed", Provider: model.ProviderClaude, State: model.StateCompleted, ReportStatus: model.ReportDone, UpdatedAt: ago(4)},
			{PaneID: "p-shell", WorkspaceID: "w-shell", Provider: model.ProviderClaude, State: model.StateWorking, Background: true, UpdatedAt: ago(2)},
		},
		Reports: map[string][]model.Report{
			"lead": {{Tab: "w-rep", At: ago(1), Line: "Picker drawn, keys next"}},
		},
		Stats: map[string]model.BranchStats{
			"w-unpushed": {Ahead: 2, Pushed: false},
		},
	}

	u := &ui{b: NewFakeBackend(), th: theme.Dark(), panes: map[string]*paneUI{}}
	workers := u.crewWorkersAt(&st, st.Workspaces[0], now)
	byID := map[string]panel.Worker{}
	for _, w := range workers {
		byID[w.ID] = w
	}

	if w := byID["w-rep"]; w.Idle != graph.IdleReported || w.ReportLine != "Picker drawn, keys next" || w.Silent {
		t.Fatalf("w-rep = (Idle=%q, ReportLine=%q, Silent=%v), want (reported, Picker drawn, keys next, false)", w.Idle, w.ReportLine, w.Silent)
	}
	if w := byID["w-silent"]; w.Idle != graph.IdleSilent || !w.Silent {
		t.Fatalf("w-silent = (Idle=%q, Silent=%v), want (silent, true)", w.Idle, w.Silent)
	}
	if w := byID["w-unpushed"]; w.Idle != graph.IdleUnpushed || w.Silent {
		t.Fatalf("w-unpushed = (Idle=%q, Silent=%v), want (unpushed, false)", w.Idle, w.Silent)
	}
	if w := byID["w-shell"]; w.Idle != graph.IdleShell || w.Silent {
		t.Fatalf("w-shell = (Idle=%q, Silent=%v), want (shell, false)", w.Idle, w.Silent)
	}
}

// TestCrewKeepsClosedWorkers: Crew lists closed workers beside open ones, and
// goes away once only finished ones are left.
func TestCrewKeepsClosedWorkers(t *testing.T) {
	now := time.Now()
	end := func(st model.LaneState) model.WorkerEvent { return model.WorkerEvent{State: st, At: now} }
	st := model.State{
		Workspaces: []model.Workspace{{ID: "lead"}, {ID: "live", Parent: "lead"}},
		Closed: []model.ClosedTab{
			{ID: "c1", ClosedAt: now, End: end(model.LaneDone), Tab: model.Workspace{ID: "done", Parent: "lead"}},
			{ID: "c2", ClosedAt: now, End: end(model.LaneNeedsYou), Tab: model.Workspace{ID: "blocked", Parent: "lead"}},
		},
		Fleet: map[string]model.FleetPlan{"lead": {Tasks: []model.FleetTask{{ID: "t", Workspace: "blocked"}}}},
	}
	u := &ui{b: NewFakeBackend(), th: theme.Dark(), panes: map[string]*paneUI{}}
	got := func() (ids []string) {
		for _, w := range u.crewWorkersAt(&st, st.Workspaces[0], now) {
			ids = append(ids, w.ID)
		}
		return ids
	}
	if ids := got(); !slices.Equal(ids, []string{"live", "blocked", "done"}) {
		t.Errorf("workers %v", ids)
	}
	st.Workspaces = st.Workspaces[:1]
	if ids := got(); !slices.Equal(ids, []string{"blocked", "done"}) {
		t.Errorf("with no open worker %v, want the blocked one kept", ids)
	}
	st.Fleet = nil
	if ids := got(); ids != nil {
		t.Errorf("with nothing left to do %v, want no Crew", ids)
	}
}
