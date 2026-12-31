package proto

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"github.com/quanticstudios/pitwall/internal/skillshare"
	"io"
	"net"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/sector/procs"
	"github.com/quanticstudios/sector/sample"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/testenv"
	"github.com/quanticstudios/pitwall/internal/vt"
)

func TestPromptFromWireCompatibility(t *testing.T) {
	type oldPrompt struct{ Pane, Text string }
	old := oldPrompt{Pane: "a", Text: "review"}
	current := Prompt{Pane: old.Pane, Text: old.Text, From: "b"}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(old); err != nil {
		t.Fatal(err)
	}
	var got Prompt
	if err := gob.NewDecoder(&buf).Decode(&got); err != nil || got != (Prompt{Pane: old.Pane, Text: old.Text}) {
		t.Fatalf("old prompt decoded as %+v, %v", got, err)
	}
	if err := gob.NewEncoder(&buf).Encode(current); err != nil {
		t.Fatal(err)
	}
	var peer oldPrompt
	if err := gob.NewDecoder(&buf).Decode(&peer); err != nil || peer != old {
		t.Fatalf("current prompt decoded as %+v, %v", peer, err)
	}
}

func bigGrid(cols, rows int) vt.Grid {
	g := vt.Grid{Cols: cols, Rows: rows, Cells: make([]vt.Cell, cols*rows),
		Cursor: vt.Cursor{X: 3, Y: 4, Visible: true, Shape: vt.CursorBar}, Title: "zsh", AltScreen: true}
	for i := range g.Cells {
		g.Cells[i] = vt.Cell{Content: string(rune('a' + i%26)), Width: 1,
			FG: vt.PaletteFlag | vt.Color(i%256), BG: vt.RGBFlag | 0x102030, Attrs: vt.Bold}
	}
	return g
}

func allMessages() []any {
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	tree := &layout.Node{Dir: layout.Vertical, Ratios: []float64{0.5, 0.5},
		Children: []*layout.Node{{Pane: "a"}, {Pane: "b"}}}
	st := model.State{
		Version:    7,
		Projects:   []model.Project{{ID: "p", Name: "n", Root: "/r", Kind: model.ProjectGit, Color: "red"}},
		Workspaces: []model.Workspace{{ID: "w", ProjectID: "p", Name: "x", Branch: "x", Path: "/r/x", UpdatedAt: now, Tabs: []model.Tab{{ID: "t", Layout: tree}}, ActiveTab: "t", Popup: &model.Popup{Pane: "p", Width: "80%", Height: "20", Title: "pick"}}},
		Panes:      []model.Pane{{ID: "a", WorkspaceID: "w", Cmd: []string{"claude"}, Cwd: "/r/x", Exited: true, ExitCode: 2, Provider: model.ProviderClaude, SessionID: "s"}},
		Activities: []model.Activity{{PaneID: "a", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StatePendingApproval, UpdatedAt: now, Unseen: true,
			AutoContinues: true}},
		Stats:  map[string]model.BranchStats{"w": {Additions: 1, Deletions: 2, MergeStatus: model.MergeClean, Ahead: 3, Behind: 4}},
		Tasks:  []model.Task{{ID: "t", SessionID: "s", GroupID: "p", Dir: "/r", Branch: "fix", Cmd: []string{"claude", "fix it"}}},
		Queued: map[string]int{"a": 2},
		Closed: []model.ClosedTab{{ID: "c", Tab: model.Workspace{ID: "w0", Name: "fix", Branch: "fix", Path: "/r/.worktrees/fix", WorktreeRoot: "/r"},
			Pane:    model.Pane{ID: "a0", Cwd: "/r/.worktrees/fix", Provider: model.ProviderClaude, SessionID: "s0", AgentMode: "plan"},
			Session: "work", Group: model.Project{ID: "p", Name: "n", Root: "/r", Kind: model.ProjectGit}, PR: 7, ClosedAt: now, Gone: true, FinishedWorker: true}},
	}
	return []any{
		Tmux{From: "a", Args: []string{"list-panes", "-F", "#{pane_id}"}, Env: []string{"PATH=/bin", "TMUX=/run/test,1,0"}},
		TmuxResult{Output: "%1\n", Error: "example error"},
		Hello{Version: Version, Level: Level, Kind: "gui", Session: "work"},
		Input{Pane: "a", Data: []byte("ls\r")},
		Resize{Pane: "a", Cols: 80, Rows: 24},
		AddProject{Path: "/r"},
		NewWorkspace{ProjectID: "p", Name: "x", From: model.WorktreeFrom{Kind: model.FromPR, PR: 7}, Cmd: []string{"claude"}, ParentPane: "o", ID: "0123456789abcdef", ParentTab: "t", SessionID: "s"},
		RenameWorkspace{WorkspaceID: "w", Name: "y"},
		ArchiveWorkspace{WorkspaceID: "w", Archived: true},
		DeleteWorkspace{WorkspaceID: "w", RemoveBranch: true, Force: true},
		OpenPane{WorkspaceID: "w", Target: "a", Dir: layout.Vertical, Cmd: []string{"codex"}},
		NewTab{WorkspaceID: "w", FromPane: "a"}, CloseTab{WorkspaceID: "w", TabID: "t"}, RenameTab{Pane: "a", Name: "fix auth"},
		SelectTab{WorkspaceID: "w", TabID: "t"}, DetachSession{WorkspaceID: "w", Detached: true}, KillSession{WorkspaceID: "w"},
		CloseDoneWorkers{WorkspaceID: "w"},
		AllowWebAccess{WorkspaceID: "w"},
		MergeWhenGreen{WorkspaceID: "w", On: true},
		PageWindow{},
		OpenPage{Pane: "p1", ID: "1", URL: "https://example.com/device?code=1"},
		PageOpened{Pane: "p1", ID: "1", Opened: true, Here: true, Why: "denied"},
		ReadFile{ID: 7, Path: "~/app/main.go"},
		ReadFileResult{ID: 7, Data: []byte("package main\n"), Err: "no"},
		Skillshare{Pane: "p", ID: 3, Call: skillshare.Call{Op: skillshare.OpRead, Name: "list", Scope: skillshare.Global}},
		SkillshareResult{ID: 3, Done: true, Reply: skillshare.Reply{Result: skillshare.Result{Stdout: "[]"}, Preview: skillshare.Preview{MCP: []skillshare.KV{{Key: "env", Value: skillshare.Mask}}}}},
		GroupByFolder{WorkspaceID: "w"}, Sync{}, FocusSession{WorkspaceID: "w", TabID: "t", SessionID: "s", Pane: "a"},
		MoveSession{WorkspaceID: "w", GroupID: "g", Before: "x"}, MoveGroup{GroupID: "g", Before: "h"}, SeePane{Pane: "a"}, DismissNotice{Notice: "n"},
		SessionNew{Name: "work", Cwd: "/tmp", FromPane: "a"}, SessionRename{SessionID: "s", Name: "play"},
		SessionKill{SessionID: "s"}, SessionShow{SessionID: "s"},
		NewSession{Cwd: "/tmp", GroupID: "g", Cmd: []string{"make", "test"}, ParentPane: "o", ID: "0123456789abcdef", ParentTab: "t"}, SetSessionGroup{WorkspaceID: "w", GroupID: "g"},
		NewGroup{Name: "agents", WorkspaceIDs: []string{"w", "x"}}, RenameGroup{GroupID: "g", Name: "n"}, DeleteGroup{GroupID: "g"},
		Scroll{Pane: "a", Lines: -3},
		Search{Pane: "a", Query: "Error"},
		Commands{Pane: "a", ID: 12},
		CommandResult{Pane: "a", ID: 12, Integrated: true, More: true, Blocks: []vt.CommandBlock{{Command: "false", Output: "failed\n", ExitCode: 1, Finished: true, StatusKnown: true}}},
		RespawnAs{Workspace: "w", Pane: "p", Preset: "Deep"},
		AskStatus{Workspace: "w", Pane: "p"},
		FleetMessages{ID: 3, Since: time.Unix(1700000000, 0).UTC(), AfterSeq: 2, AfterID: "m2", Session: "s", Workspace: "w", Limit: 4},
		FleetMessagesResult{ID: 3, Messages: []model.FleetMessage{{ID: "m1", At: time.Unix(1700000000, 0).UTC(), Kind: model.FleetNudge, Excerpt: "hi"}}, Err: "partial"},
		SearchAll{ID: 123, Query: "Error"},
		SearchAllResult{ID: 123, Done: true, More: true, Matches: []SessionMatch{{Workspace: "w", Pane: "a", Match: vt.Match{Line: 42}, Snippet: "Error in a transcript", Transcript: true}}},
		ChatNew{SessionID: "s", Dir: "/repo", Worktree: "fix", Provider: model.ProviderCodex, Model: "m", Prompt: "fix it", Images: []string{"/a.png"}},
		ChatSend{Chat: "c", Text: "more", How: "steer"},
		ChatInterrupt{Chat: "c"},
		ChatProviders{}, ChatProviderList{Providers: []ChatProvider{
			{ID: "acp:grok", Name: "grok"},
			{ID: "claude", Name: "claude", Path: "/usr/bin/claude", Version: "2.1.0", SignedIn: "no", Fix: "Run `claude login`"},
		}},
		ChatApprove{Chat: "c", Request: "r", Decision: "deny", Reason: "no"},
		ChatAnswer{Chat: "c", Request: "r", Answers: map[string][]string{"q": {"yes"}}, Step: "answer", Target: 1},
		ChatSet{Chat: "c", Mode: "plan"},
		ChatQueue{Chat: "c", Queue: []session.QueuedMessage{{ID: "m", Text: "later"}}},
		ChatRead{Chat: "c", After: 3},
		ChatArchive{Chat: "c", Delete: true},
		ChatFork{Chat: "c", Turn: "2", Worktree: "try"}, ChatRewind{Chat: "c", Turn: "t1", Stash: true},
		ChatRename{Chat: "c", Title: "Daily review"}, ChatPin{Chat: "c", Pinned: true}, ChatUnarchive{Chat: "c"}, ChatAside{Chat: "c", ID: "a1", Question: "why?"}, ChatAsideResult{Chat: "c", ID: "a1", Answer: "because"}, SecretSave{Chat: "c", ID: "s1", Value: "v"}, SecretSaved{Chat: "c", ID: "s1", Path: "/s/f"}, OpenRequest{Chat: "c", Request: session.AgentRequest{ID: "r1", Kind: session.AskLink, Title: "Which machine?"}}, RequestAnswer{ID: "r1", Answer: session.AgentAnswer{Answer: "accept", Secret: "v"}, Path: "/s/f"}, ChatTerminal{Chat: "c", On: true},
		ChatRewindCheck{Chat: "c", Turn: "t1"}, ChatRewindFiles{Chat: "c", Turn: "t1", Files: []RewindFile{{Path: "new.go", From: "old.go", Status: "renamed"}}, Unsaved: []RewindFile{{Path: "mine.go", Status: "modified"}}, Refused: "no"},
		ChatFind{Chat: "c", Query: "needle"}, ChatFindResult{Chat: "c", Query: "needle", Hits: []session.FindHit{{Item: "i", At: []int{0, 9}, Runes: 20}}, More: true},
		ChatSubscribe{Chat: "c", After: 4},
		ServerStop{Workspace: "w", PID: 12, Port: 3000, Force: true}, ServerStopResult{Workspace: "w", PID: 12, Port: 3000, Running: true, Err: "x"}, ChatSuggest{Chat: "c", Turn: "t1"}, ChatSuggestResult{Chat: "c", Turn: "t1", Text: "run the tests", Code: "busy", Err: "e"}, ChatAwayDismiss{Chat: "c"},
		ChatResult{Chat: "c", Turn: "t", Code: "busy", Message: "a turn is running"},
		ChatDeltas{Chat: "c", Snapshot: []byte(`{}`), Seq: 1, Deltas: [][]byte{[]byte(`{"seq":2}`)}, Push: true},
		Answer{Pane: "a", At: 1 << 60, Allow: true},
		Press{Pane: "a", At: 1 << 60, Label: "Redis"},
		SearchResult{Pane: "a", Query: "Error", Matches: []vt.Match{{Line: 1 << 40, Col: 3, Cols: 5}}, More: true},
		Text{Pane: "a", Sel: vt.Selection{A: vt.Pos{Line: 1 << 40, Col: 2}, B: vt.Pos{Line: 1<<40 + 3}, Mode: vt.SelectBlock}},
		TextResult{Pane: "a", Sel: vt.Selection{B: vt.Pos{Col: 4}}, Text: "hello\nworld"},
		View{Panes: []string{"a", "b"}},
		Prompt{Pane: "a", Text: "review the plan\nin plan.md", From: "b"}, Read{Pane: "a", Screen: true}, ReadResult{Pane: "a", Text: "SHIP", Err: "none"},
		Send{Pane: "a", From: "b", Text: "AGREE", Wait: true, Timeout: 5 * time.Second},
		Deliver{Pane: "a", Text: "fix it", Images: []string{"/s/a.png"}, Seq: 7},
		FocusDir{Pane: "a", Dir: layout.Down},
		CancelResume{Pane: "a"},
		SecondOpinion{Pane: "a", Agent: "/usr/bin/codex"},
		SetStatus{WorkspaceID: "w", Text: "CI 3/7"},
		Favicon{Dir: "/r/src"},
		FaviconResult{Dir: "/r/src", Root: "/r", Files: []FaviconFile{{Name: "/r/favicon.svg", Data: []byte("<svg/>")}}},
		PasteImage{Pane: "a", Data: []byte("\x89PNG")},
		PasteImageResult{Pane: "a", Path: "/s/paste/image-1.png", Err: "e"},
		Image{Pane: "a", Key: 7},
		ImageResult{Pane: "a", Image: vt.Image{Key: 7, W: 1, H: 1, Pix: []byte{1, 2, 3, 4}}},
		FrameRows{Pane: "a", Rows: []int{2}, Cells: []vt.Cell{{Content: "x", Width: 1}}, Wrapped: []bool{false, false, true}, Title: "t", ScrollPushed: 1 << 40},
		ClosePane{Pane: "a"},
		SetLayout{WorkspaceID: "w", Layout: tree},
		AgentEvent{Pane: "a", Provider: model.ProviderCodex, Payload: []byte(`{"x":1}`)},
		AgentExplain{Pane: "a", Provider: model.ProviderCodex},
		AgentExplanation{SchemaVersion: 1, Pane: "a", Provider: model.ProviderCodex, State: model.StateWorking, Rule: "busy/esc to interrupt",
			Screen: agent.ScreenTrace{Provider: model.ProviderCodex, State: model.StateWorking, Rule: "busy/esc to interrupt",
				Matched: &agent.ScreenCheck{Name: "busy/esc to interrupt", Pattern: "esc to interrupt", Matched: true, Line: "esc to interrupt"},
				Checks:  []agent.ScreenCheck{{Name: "form/esc back", Pattern: "esc back"}, {Name: "busy/esc to interrupt", Pattern: "esc to interrupt", Matched: true, Line: "esc to interrupt"}}},
			Process: &AgentProcess{Foreground: 42, Provider: model.ProviderCodex, Comm: "codex"},
			Hook:    &AgentHook{Provider: model.ProviderCodex, State: model.StateWorking, At: now, AgeMS: 1500}},
		StateMsg{State: st, Level: Level},
		Frame{Pane: "a", Grid: bigGrid(200, 60), Modes: vt.Modes{AppCursorKeys: true, Mouse: vt.MouseAny, MouseSGR: true, KittyKeyboard: 3},
			ScrollOffset: 2, ScrollMax: 9, ScrollPushed: 1 << 40},
		PaneExited{Pane: "a", ExitCode: 1},
		Error{Message: "boom"},
		SetProjectAppearance{ProjectID: "p", Icon: "code", Color: "sky"},
		SetTabOptions{WorkspaceID: "w", Pinned: true, Color: "teal"},
		SetTabInbox{WorkspaceID: "w", Only: InboxSnoozedUntil},
		ReopenTab{ID: "c", AtRoot: true},
		ForgetTab{ID: "c"},
		OpenForm{ID: "f", Pane: "a", Spec: "<form/>", Update: true},
		FormAnswer{ID: "f", Answers: `{"button":"ok"}`, Cancel: true, Closed: true},
		OpenPopup{WorkspaceID: "w", Pane: "p", Cmd: []string{"fzf"}, Dir: "/r", Width: "80%", Height: "20", Title: "pick", Path: "~/a b.md"},
		WorktreeQuery{ProjectID: "p", Orphans: true},
		WorktreeInfo{Query: WorktreeQuery{WorkspaceID: "w"}, Default: "origin/main", Local: []string{"main"}, Remote: []string{"origin/fix"}, GitHub: true,
			Changed: []string{"a.go"}, Unmerged: true, UsedBy: []string{"side question"}, Orphans: []model.Orphan{{Root: "/r", Path: "/r/.worktrees/x", Branch: "x", Committed: now, Dirty: true}}},
		DeleteWorktree{Root: "/r", Path: "/r/.worktrees/x", Force: true},
		TriggerAutomation{Name: "review"},
		NewTask{Task: model.Task{NextStart: now, Repeat: 24 * time.Hour, ID: "t", SessionID: "s", Dir: "/tmp", Worktree: "fix", FreshWorktree: true, Base: "main", Cmd: []string{"codex", "fix it"}}, Queue: true, FromPane: "a"},
		DropTask{ID: "t", Start: true},
		EditScrollback{Pane: "a"},
		ClearPane{Pane: "a"},
		Scrollback{Pane: "a", Lines: 20},
		ScrollbackResult{Pane: "a", Text: "history\nscreen\n"},
		ForkPane{Pane: "a", Worktree: "side", Name: "alternative", ParentPane: "caller"},
		SessionLink{SessionID: "s", Host: "box", Remote: "r", Forget: []string{"t"}, Unforget: []string{"u"}},
		SetOrigin{SessionID: "s", Origin: model.Origin{Daemon: "d", Session: "o"}},
		RemoteWorkers{SessionID: "s", Add: []model.RemoteWorker{{ID: "w", Host: "box", Parent: "p", Since: time.Unix(1, 0).UTC()}}, Set: []model.RemoteWorker{{ID: "v", Host: "box", Parent: "p", Lost: "never started"}}, Drop: []string{"x"}},
		Reparent{WorkspaceID: "w", ParentTab: "p", Origin: model.Origin{Daemon: "d", Session: "o"}},
		HostCheck{Cmd: []string{"claude"}, Env: []string{"PITWALL_GUARD=1"}, Repo: "~/app", Clone: "https://example.com/app.git", Cwd: "~/app/.worktrees/fix"},
		HostCheckResult{Problems: []HostProblem{{What: "claude is not on the daemon's PATH", Fix: "install it"}, {What: "no login", Warn: true}}},
		SessionOrder{SessionID: "s", Order: []string{"a", "b"}},
		MonitorWatch{WorkspaceID: "w", Interval: 2 * time.Second},
		MonitorSample{
			Snapshot: sample.Snapshot{Time: now, Host: sample.Host{Name: "box", Threads: 2}, CPU: sample.CPU{Total: 0.5, Threads: []float64{0.25, 0.75}}},
			Table:    procs.Table{Groups: []procs.Group{{Key: "claude 7", Kind: procs.Agent, PID: 7, Procs: []procs.Proc{{PID: 7, Comm: "claude"}}}}, Procs: 1},
			Tabs:     map[string]string{"claude 7": "a"},
		},
		SyncRemoteDev{
			Hosts: []RemoteDevHost{{
				Host:  "box",
				SSH:   "me@box",
				Tabs:  []RemoteDevTab{{ID: "rw", DevHost: "fix.app.localhost", Ports: model.PortBlock{First: 3010, Last: 3019}, Listening: []int{3010}}},
				Ports: []int{5173},
			}},
			Merge: true,
		},
		SendResult{Pane: "a", Delivered: false, Queued: true, Reason: "claude is working on a turn", TimedOut: true, Err: ""},
		ReopenSignOff{WorkspaceID: "w"},
		CacheRecap{Pane: "a"},
		MoveToWorktree{Chat: "a", Name: "fix-login"},
		ChatHandoff{Chat: "a", Provider: model.ProviderCodex, Model: "m", Effort: "high"},
		AgentAvatar{Hash: "0123456789abcdef"},
		AgentAvatarResult{Hash: "0123456789abcdef", Name: "designer.png", Data: []byte("png")},
		CouncilStart{Pane: "a", Question: "Postgres or Redis?", Context: model.CouncilContext{ChatSince: time.Unix(1700000000, 0).UTC(), Diff: true, Files: []string{"deliver.ts"}},
			Rounds: 2, Programs: map[string]string{"claude": "/usr/bin/claude"}},
		CouncilStop{WorkspaceID: "w"},
		CouncilSend{WorkspaceID: "w"},
		WorkspaceImage{Workspace: "w", Path: "design/card.png", MaxWidth: 1280, ModTime: 12345},
		WorkspaceImageResult{Workspace: "w", Path: "design/card.png", MaxWidth: 1280, Data: []byte("png"), ModTime: 12345, Unchanged: true, Err: ""},
		LoadMsg{Load: &model.MachineLoad{CPU: 12, Mem: 34, DiskFree: 56, Seq: 9, Detail: &model.MachineLoadDetail{PerCore: []int{10, 14}}}},
	}
}

func TestRoundTrip(t *testing.T) {
	a, b := net.Pipe()
	ca, cb := NewConn(a), NewConn(b)
	defer ca.Close()
	defer cb.Close()
	msgs := allMessages()
	if len(msgs) != len(Messages) {
		t.Fatalf("test covers %d of %d message types", len(msgs), len(Messages))
	}
	msgs = append(msgs, msgs...)
	go func() {
		for _, m := range msgs {
			if err := ca.Send(m); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for _, want := range msgs {
		got, err := cb.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%T round trip:\n got %+v\nwant %+v", want, got, want)
		}
	}
}

func TestRecvRejectsOversizedFrame(t *testing.T) {
	for _, size := range []uint32{64<<20 + 1, ^uint32(0)} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			b.SetReadDeadline(time.Now().Add(time.Second))
			c := NewConn(b)
			go func() {
				var header [4]byte
				binary.BigEndian.PutUint32(header[:], size)
				a.Write(header[:])
			}()
			if _, err := c.Recv(); err == nil || !strings.Contains(err.Error(), "exceeds") {
				t.Fatalf("Recv() = %v; want size rejection before reading a body", err)
			}
		})
	}
}

func TestRecvTruncatedFrame(t *testing.T) {
	for _, data := range [][]byte{{0, 0, 0}, {0, 0, 0, 10, 1, 2, 3}} {
		t.Run(fmt.Sprint(data), func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			go func() {
				defer a.Close()
				a.Write(data)
			}()
			if _, err := NewConn(b).Recv(); !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("Recv() = %v; want a truncated frame error", err)
			}
		})
	}
}

func TestConcurrentSend(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	a.SetDeadline(time.Now().Add(5 * time.Second))
	b.SetDeadline(time.Now().Add(5 * time.Second))
	sender, receiver := NewConn(a), NewConn(b)
	const n = 32
	errs := make(chan error, n)
	for i := range n {
		go func() { errs <- sender.Send(Input{Pane: fmt.Sprint(i), Data: []byte("input")}) }()
	}
	seen := make(map[string]bool)
	for range n {
		m, err := receiver.Recv()
		if err != nil {
			t.Fatal(err)
		}
		input, ok := m.(Input)
		if !ok || seen[input.Pane] || string(input.Data) != "input" {
			t.Fatalf("unexpected message: %#v", m)
		}
		seen[input.Pane] = true
	}
	for range n {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestFrameSize(t *testing.T) {
	plain := bigGrid(200, 60)
	for i := range plain.Cells {
		plain.Cells[i] = vt.Cell{Content: "a", Width: 1}
	}
	frameSize(t, "colored", bigGrid(200, 60))
	frameSize(t, "plain", plain)
}

func frameSize(t *testing.T, name string, g vt.Grid) {
	f := Frame{Pane: "0123456789abcdef", Grid: g}
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	if err := enc.Encode(envelope{f}); err != nil {
		t.Fatal(err)
	}
	first := buf.Len()
	buf.Reset()
	start := time.Now()
	const n = 20
	for range n {
		buf.Reset()
		if err := enc.Encode(envelope{f}); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%s 200x60 Frame: first %d bytes (with type info), then %d bytes, encode %v each", name,
		first, buf.Len(), time.Since(start)/n)
}

func TestDial(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		s := NewConn(c)
		m, _ := s.Recv()
		s.Send(m)
	}()
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Send(Hello{Version: Version, Kind: "cli"})
	m, err := c.Recv()
	if err != nil || m != (Hello{Version: Version, Kind: "cli"}) {
		t.Fatalf("got %v, %v", m, err)
	}
}

// A message type from a newer peer comes out of Recv as Unknown, and the
// messages after it, even a second one of that type, still decode.
func TestRecvUnknown(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	b.SetDeadline(time.Now().Add(5 * time.Second))
	sender, receiver := NewConn(testenv.FromFuture(a)), NewConn(b)
	sent := []any{testenv.Future{Note: "new"}, Hello{Version: Version, Kind: "cli"}, testenv.Future{Note: "again"}, Sync{}}
	go func() {
		for _, m := range sent {
			if err := sender.Send(m); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	lost := Unknown{Name: "pitwall.test/future-lost"}
	for i, w := range []any{lost, sent[1], lost, sent[3]} {
		got, err := receiver.Recv()
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if got != w {
			t.Fatalf("message %d = %#v, want %#v", i, got, w)
		}
	}
}

// Clients read the daemon's Version from its refusal, which every daemon
// since Version 2 words the same.
func TestRefusedVersion(t *testing.T) {
	for _, c := range []struct {
		msg string
		v   int
		ok  bool
	}{
		{Refusal().Message, Version, true},
		{"daemon speaks protocol version 15; send Hello{Version: 15} first", 15, true},
		{"no session named work", 0, false},
	} {
		if v, ok := RefusedVersion(Error{Message: c.msg}); v != c.v || ok != c.ok {
			t.Errorf("%q: %d %v, want %d %v", c.msg, v, ok, c.v, c.ok)
		}
	}
}

// oldActivity, oldState and oldApprove have the fields Level 64 removed, as a
// peer of Level 63 sends and reads them.
type oldActivity struct {
	PaneID, Detail        string
	Advice, AdviceRule    string
	AdviceP               float64
	Urgency               string
	Review, Stuck, Unseen bool
}

type oldCount struct {
	Feature       string
	Calls, Errors int
}

type oldDecide struct {
	Provider string
	Counts   []oldCount
}

type oldState struct {
	Version    uint64
	Activities []oldActivity
	Decide     oldDecide
}

type oldApprove struct {
	Chat, Request, Decision, Reason, By string
}

func gobCopy[T any](t *testing.T, in any) T {
	t.Helper()
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(in); err != nil {
		t.Fatal(err)
	}
	var out T
	if err := gob.NewDecoder(&buf).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestLevel63Peer: a window and a daemon one release apart read each other.
// The side without a removed field skips it, and the side with it reads zero.
func TestLevel63Peer(t *testing.T) {
	st := gobCopy[model.State](t, oldState{Version: 7,
		Activities: []oldActivity{{PaneID: "a", Detail: "go test", Advice: "allow", AdviceP: 0.96, AdviceRule: "sudo", Urgency: "now", Review: true, Stuck: true, Unseen: true}},
		Decide:     oldDecide{Provider: "jev", Counts: []oldCount{{Feature: "approvals", Calls: 3, Errors: 1}}}})
	if a := st.Activities; st.Version != 7 || len(a) != 1 || a[0].PaneID != "a" || a[0].Detail != "go test" || !a[0].Unseen {
		t.Errorf("new reader of an old state: %+v", st)
	}
	back := gobCopy[oldState](t, model.State{Version: 8, Activities: []model.Activity{{PaneID: "b", Detail: "x", Unseen: true}}})
	if a := back.Activities; back.Version != 8 || len(a) != 1 || a[0] != (oldActivity{PaneID: "b", Detail: "x", Unseen: true}) || back.Decide.Provider != "" || back.Decide.Counts != nil {
		t.Errorf("old reader of a new state: %+v", back)
	}
	if m := gobCopy[ChatApprove](t, oldApprove{Chat: "c", Request: "r", Decision: "deny", Reason: "no", By: "cli"}); m != (ChatApprove{Chat: "c", Request: "r", Decision: "deny", Reason: "no"}) {
		t.Errorf("new reader of an old approve: %+v", m)
	}
	if m := gobCopy[oldApprove](t, ChatApprove{Chat: "c", Decision: "allow"}); m != (oldApprove{Chat: "c", Decision: "allow"}) {
		t.Errorf("old reader of a new approve: %+v", m)
	}
}

func TestRepeatGobCompatibility(t *testing.T) {
	// A level-81 activity has these fields and no repeat projection.
	type beforeRepeats struct {
		PaneID string
		State  model.AgentState
		Detail string
	}
	old := beforeRepeats{PaneID: "a", State: model.StateWorking, Detail: "building"}
	current := gobCopy[model.Activity](t, old)
	if current.PaneID != old.PaneID || current.State != old.State || current.Detail != old.Detail || current.Repeats != 0 || current.Repeating != "" {
		t.Fatalf("new reader of old activity: %+v", current)
	}
	current.Repeats, current.Repeating = 5, "magick not found"
	if got := gobCopy[beforeRepeats](t, current); got != old {
		t.Fatalf("old reader of new activity: %+v", got)
	}
	if got := gobCopy[model.Activity](t, current); got.Repeats != current.Repeats || got.Repeating != current.Repeating {
		t.Fatalf("repeat fields lost: %+v", got)
	}
}

// A daemon from before the JSON socket reads a JSON line as a gob frame
// whose length is past the limit, and drops the connection.
func TestRecvRejectsJSONFrame(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go io.WriteString(a, `{"type":"hello","protocol":1,"client":{"name":"script"}}`+"\n")
	if m, err := NewConn(b).Recv(); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("got %v, %v; want the frame size refused", m, err)
	}
}

// The daemon tells JSON from gob by the first byte: a gob frame's length
// never starts with '{'.
func TestFrameSizeBelowJSON(t *testing.T) {
	if maxFrameSize >= 0x7b<<24 {
		t.Fatalf("maxFrameSize %#x reaches '{' (%#x)", maxFrameSize, 0x7b<<24)
	}
}

// TestSendAfterPeerLeft: a peer that says why it refuses and closes is
// still heard by a client whose next send fails.
func TestSendAfterPeerLeft(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a unix socket pair")
	}
	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	left := make(chan struct{})
	go func() {
		defer close(left)
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		peer := NewConn(nc)
		peer.Recv()
		peer.Send(Refusal())
		peer.Close()
	}()
	nc, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c := NewConn(nc)
	defer c.Close()
	if err := c.Send(Hello{Version: Version}); err != nil {
		t.Fatal(err)
	}
	<-left
	for c.Send(Sync{}) == nil { // the first send after a close can still succeed
	}
	msg, err := c.Recv()
	if e, ok := msg.(Error); !ok || e != Refusal() {
		t.Fatalf("got %v, %v; want the refusal", msg, err)
	}
}

func TestConnBufferShrink(t *testing.T) {
	a, b := net.Pipe()
	ca, cb := NewConn(a), NewConn(b)
	defer ca.Close()
	defer cb.Close()
	big := PasteImage{Pane: "a", Data: bytes.Repeat([]byte("x"), maxRetainCap+4096)}
	small := Input{Pane: "a", Data: []byte("ok")}
	errCh := make(chan error, 1)
	go func() {
		if err := ca.Send(big); err != nil {
			errCh <- err
			return
		}
		errCh <- ca.Send(small)
	}()
	gotBig, err := cb.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := gotBig.(PasteImage); !ok || len(p.Data) != len(big.Data) {
		t.Fatalf("got %T len %d", gotBig, len(p.Data))
	}
	if cap(cb.inBuf) > maxRetainCap {
		t.Fatalf("inBuf cap = %d, want <= %d after oversized frame", cap(cb.inBuf), maxRetainCap)
	}
	gotSmall, err := cb.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if in, ok := gotSmall.(Input); !ok || string(in.Data) != "ok" {
		t.Fatalf("second frame after shrink: %#v", gotSmall)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	ca.mu.Lock()
	outCap := ca.out.Cap()
	ca.mu.Unlock()
	if outCap > maxRetainCap {
		t.Fatalf("out cap = %d, want <= %d after oversized frame", outCap, maxRetainCap)
	}
}

func TestConnRetainsLargeFrameBuffers(t *testing.T) {
	a, b := net.Pipe()
	ca, cb := NewConn(a), NewConn(b)
	defer ca.Close()
	defer cb.Close()
	const size = 420 << 10
	sent := make(chan error, 1)
	go func() { sent <- ca.Send(PasteImage{Pane: "a", Data: make([]byte, size)}) }()
	if _, err := cb.Recv(); err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if ca.out.Cap() < size || cap(cb.inBuf) < size {
		t.Fatalf("420 KiB frame buffers discarded: out=%d in=%d", ca.out.Cap(), cap(cb.inBuf))
	}
}
