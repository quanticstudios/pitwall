package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// fakeWatch serves one watch connection that receives msgs, then stays open
// until the client hangs up.
func fakeWatch(t *testing.T, msgs ...any) {
	t.Helper()
	t.Setenv("PITWALL_PANE", "")
	path := sockPath(t, "watch.sock")
	t.Setenv("PITWALL_SOCKET", path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- func() error {
			nc, err := ln.Accept()
			if err != nil {
				return err
			}
			defer nc.Close()
			c := proto.NewConn(nc)
			if got, err := c.Recv(); err != nil || got != (proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "watch"}) {
				return fmt.Errorf("Hello = %#v, %v", got, err)
			}
			for _, m := range msgs {
				if err := c.Send(m); err != nil {
					return err
				}
			}
			c.Recv() // until the client hangs up
			return nil
		}()
	}()
	t.Cleanup(func() {
		ln.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// driveState is one session with tab "build" (#1): pane p, running provider
// (none for a shell) in state, or exited with code.
func driveState(provider model.Provider, state model.AgentState, exited bool, code int) proto.StateMsg {
	s := model.State{
		Sessions:   []model.Session{{ID: "m", Name: "main", Order: []string{"w"}}},
		Projects:   []model.Project{{ID: "g", SessionID: "m", Name: "agents"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "m", Name: "build", NameSet: true, ProjectID: "g", Path: "/work/app", Branch: "main", Tabs: []model.Tab{{ID: "t", Layout: &layout.Node{Pane: "p"}}}, ActiveTab: "t"}},
		Panes:      []model.Pane{{ID: "p", WorkspaceID: "w", Cwd: "/work/app/src", Provider: provider, Exited: exited, ExitCode: code}},
	}
	if state != "" {
		s.Activities = []model.Activity{{PaneID: "p", WorkspaceID: "w", Provider: provider, State: state, Detail: "Run make?"}}
	}
	return proto.StateMsg{State: s}
}

func TestCLIWait(t *testing.T) {
	claude := model.ProviderClaude
	gone := driveState(claude, model.StateWorking, false, 0)
	gone.State.Panes = nil
	for _, tc := range []struct {
		name string
		args []string
		msgs []any
		code int
		out  string
	}{
		{"done", []string{"--until", "done"}, []any{driveState(claude, model.StateWorking, false, 0), driveState(claude, model.StateCompleted, false, 0)}, 0, "done\n"},
		{"done already", []string{"--until", "done"}, []any{driveState(claude, model.StateError, false, 0)}, 0, "done\n"},
		{"idle takes done", []string{"--until", "idle"}, []any{driveState(claude, model.StateCompleted, false, 0)}, 0, "done\n"},
		{"interrupted", []string{"--until", "done"}, []any{driveState(claude, model.StateWorking, false, 0), driveState(claude, "", false, 0)}, 0, "idle\n"},
		{"not started yet", []string{"--until", "done", "--timeout", "50ms"}, []any{driveState(claude, "", false, 0)}, 124, ""},
		{"blocked", []string{"--until", "done"}, []any{driveState(claude, model.StateWorking, false, 0), driveState(claude, model.StatePendingApproval, false, 0)}, 2, "blocked: Run make?\n"},
		{"until blocked", []string{"--until", "blocked"}, []any{driveState(claude, model.StateAwaitingInput, false, 0)}, 0, "blocked\n"},
		{"agent exited", []string{"--until", "done"}, []any{driveState(claude, model.StateWorking, false, 0), driveState(claude, "", true, 7)}, 3, "exit 7\n"},
		{"agent gone", []string{"--until", "exit"}, []any{driveState(claude, model.StateWorking, false, 0), gone, proto.PaneExited{Pane: "p", ExitCode: 5}}, 5, "exit 5\n"},
		// The pane's agent is gone with it, but it was an agent: exited, not a pass.
		{"agent gone done", []string{"--until", "done"}, []any{driveState(claude, model.StateWorking, false, 0), gone, proto.PaneExited{Pane: "p", ExitCode: 0}}, 3, "exit 0\n"},
		{"timeout before state", []string{"--until", "done", "--timeout", "50ms"}, nil, 124, ""},
		// A shell is no agent sitting idle.
		{"shell never idle", []string{"--until", "idle", "--timeout", "50ms"}, []any{driveState("", "", false, 0)}, 124, ""},
		// An OSC question before pitwall has seen the agent still blocks.
		{"notice before agent", []string{"--until", "done"}, []any{noticeBeforeAgent()}, 2, "blocked: approve?\n"},
		{"shell exit", []string{"--until", "exit"}, []any{driveState("", model.StateTerminalRunning, false, 0), driveState("", "", true, 7)}, 7, "exit 7\n"},
		{"shell done is exit", []string{"--until", "done"}, []any{driveState("", model.StateTerminalRunning, false, 0), driveState("", "", true, 0)}, 0, "exit 0\n"},
		{"timeout", []string{"--until", "done", "--timeout", "50ms"}, []any{driveState(claude, model.StateWorking, false, 0)}, 124, ""},
		// A program's own exit codes are its exit, never blocked (2) or a timeout (124).
		{"shell exit 2", []string{"--until", "done"}, []any{driveState("", model.StateTerminalRunning, false, 0), driveState("", "", true, 2)}, 2, "exit 2\n"},
		{"shell exit 3", []string{"--until", "exit"}, []any{driveState("", model.StateTerminalRunning, false, 0), driveState("", "", true, 3)}, 3, "exit 3\n"},
		{"shell exit 124", []string{"--until", "done"}, []any{driveState("", model.StateTerminalRunning, false, 0), driveState("", "", true, 124)}, 124, "exit 124\n"},
		{"killed", []string{"--until", "exit"}, []any{driveState("", "", true, -1)}, 1, "exit -1\n"},
		{"closed", []string{"--until", "exit"}, []any{gone}, 1, ""},
		{"parked", []string{"--until", "done"}, []any{driveState(claude, model.StateParked, false, 0)}, 0, "parked\n"},
		{"pr-open until idle", []string{"--until", "idle"}, []any{driveState(claude, model.StateWorking, false, 0), driveState(claude, model.StatePROpen, false, 0)}, 0, "pr-open\n"},
		{"idle from the start", []string{"--until", "done", "--timeout", "50ms"}, []any{driveState(claude, "", false, 0)}, 124, ""},
		{"bad until", []string{"--until", "later"}, nil, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.code != 1 || tc.msgs != nil {
				fakeWatch(t, tc.msgs...)
			}
			old := exitGrace
			exitGrace = 50 * time.Millisecond // "closed" sends no exit code
			t.Cleanup(func() { exitGrace = old })
			// The tab first, flags after it, as scripts write it.
			code, out, stderr := cliOutput(append([]string{"wait", "build"}, tc.args...)...)
			if code != tc.code || out != tc.out {
				t.Fatalf("code %d out %q stderr %q; want %d %q", code, out, stderr, tc.code, tc.out)
			}
		})
	}
}

// noticeBeforeAgent is tab build started with claude, not yet seen running,
// with an OSC notification asking for input.
func noticeBeforeAgent() proto.StateMsg {
	m := driveState("", "", false, 0)
	m.State.Panes[0].Cmd = []string{"claude"}
	m.State.Activities = []model.Activity{{PaneID: "p", WorkspaceID: "w", Provider: model.ProviderTerminal, State: model.StateAwaitingInput, Detail: "approve?"}}
	return m
}

func TestCLIListJSON(t *testing.T) {
	st := driveState(model.ProviderCodex, model.StatePendingApproval, false, 0).State
	// A shell that exited, right of the agent.
	st.Workspaces[0].Tabs[0].Layout = &layout.Node{Children: []*layout.Node{{Pane: "p"}, {Pane: "q"}}}
	st.Panes = append(st.Panes, model.Pane{ID: "q", WorkspaceID: "w", Exited: true, ExitCode: 4})
	st.Activities[0].UpdatedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	st.PRs = map[string]model.PR{"w": {Number: 7, State: model.PROpen, Reason: model.ReasonChecksFailing}}
	st.Workspaces[0].Status = "CI 3/7"
	st.Activities[0].QuietSince = time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	st.Activities[0].Repeats, st.Activities[0].Repeating = 6, "magick not found"
	fakeCLI(t, cliExchange{state: st})
	code, out, stderr := cliOutput("ls", "--json")
	want := `[{"n":1,"id":"w","title":"build","group":"agents","cwd":"/work/app/src","branch":"main","agent":"codex","state":"blocked","question":"Run make?","exit_code":null,"panes":2,"detached":false,` +
		`"pane_list":[{"n":1,"id":"p","agent":"codex","state":"blocked","question":"Run make?","exit_code":null,"queued":0,"since":"2026-01-02T03:04:05Z","repeats":6,"repeating":"magick not found"},{"n":2,"id":"q","agent":"","state":"exited","question":"","exit_code":4,"queued":0,"since":null,"repeats":0,"repeating":""}],` +
		`"parent":"","since":"2026-01-02T03:04:05Z","pr_state":"checks_failing","quiet_since":"2026-10-26T12:00:00Z","repeats":6,"repeating":"magick not found","status":"CI 3/7","host":"","addr":"#1","stale":false,"away":null}]` + "\n"
	if code != 0 || out != want || stderr != "" {
		t.Fatalf("%d %s\n%s\nwant %s", code, stderr, out, want)
	}
}

func TestCLINewCommand(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip(err)
	}
	before, after := cliState(), cliState()
	after.Workspaces = append(after.Workspaces, model.Workspace{ID: "new", SessionID: "m"})
	dir := t.TempDir()
	t.Chdir(dir)
	fakeCLI(t, cliExchange{state: before}, cliExchange{request: proto.NewSession{Cwd: dir, SessionID: "m", Cmd: []string{sh, "-c", "go test -v"}}, state: after})
	if code, out, stderr := cliOutput("new", "--", "sh", "-c", "go test -v"); code != 0 || out != "#3\n" || stderr != "" {
		t.Fatalf("%d: %s %s", code, out, stderr)
	}
	if code, _, stderr := cliOutput("new", "--"); code != 1 || !strings.Contains(stderr, "usage") {
		t.Fatalf("new with an empty command: %d %s", code, stderr)
	}
}

// exeName is the file name exec.LookPath finds for a command: Windows
// looks for it with an extension from PATHEXT.
func exeName(cmd string) string {
	if runtime.GOOS == "windows" {
		return cmd + ".exe"
	}
	return cmd
}

var tool = exeName("tool")

// A relative command path is the caller's, not one in the tab's folder.
func TestCLINewRelativeCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	t.Chdir(dir)
	before, after := cliState(), cliState()
	after.Workspaces = append(after.Workspaces, model.Workspace{ID: "new", SessionID: "m"})
	fakeCLI(t, cliExchange{state: before}, cliExchange{request: proto.NewSession{Cwd: other, SessionID: "m", Cmd: []string{filepath.Join(dir, tool), "-v"}}, state: after})
	if code, out, stderr := cliOutput("new", other, "--", "./tool", "-v"); code != 0 || out != "#3\n" {
		t.Fatalf("%d: %s %s", code, out, stderr)
	}
}

// A program found through a relative PATH entry is the caller's too.
func TestCLINewRelativePath(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("PATH", "bin")
	before, after := cliState(), cliState()
	after.Workspaces = append(after.Workspaces, model.Workspace{ID: "new", SessionID: "m"})
	fakeCLI(t, cliExchange{state: before}, cliExchange{request: proto.NewSession{Cwd: dir, SessionID: "m", Cmd: []string{filepath.Join(dir, "bin", tool)}}, state: after})
	if code, out, stderr := cliOutput("new", "--", "tool"); code != 0 || out != "#3\n" {
		t.Fatalf("%d: %s %s", code, out, stderr)
	}
}

// restoredHeld is tab build after a daemon restart: its held command had
// exited with code (unknown false), or was still running (unknown true).
func restoredHeld(code int, unknown bool) proto.StateMsg {
	m := driveState("", "", true, code)
	m.State.Panes[0].Cmd, m.State.Panes[0].Held, m.State.Panes[0].ExitUnknown = []string{"make"}, true, unknown
	return m
}

func TestCLIRestoredHeld(t *testing.T) {
	for _, tc := range []struct {
		name    string
		unknown bool
		until   string
		code    int
		out     string
		json    string
	}{
		{"exited", false, "exit", 4, "exit 4\n", `"exit_code":4`},
		{"exited done", false, "done", 4, "exit 4\n", `"exit_code":4`},
		{"unknown", true, "exit", 3, "exit unknown\n", `"exit_code":null`},
		{"unknown done", true, "done", 3, "exit unknown\n", `"exit_code":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := restoredHeld(4, tc.unknown)
			if tc.unknown {
				m.State.Panes[0].ExitCode = 0
			}
			fakeWatch(t, m)
			code, out, stderr := cliOutput("wait", "build", "--until", tc.until)
			if code != tc.code || out != tc.out {
				t.Fatalf("wait: code %d out %q stderr %q; want %d %q", code, out, stderr, tc.code, tc.out)
			}
			fakeCLI(t, cliExchange{state: m.State})
			code, out, stderr = cliOutput("ls", "--json")
			if code != 0 || !strings.Contains(out, `"state":"exited"`) || !strings.Contains(out, tc.json) {
				t.Fatalf("ls --json: %d %s\n%s\nwant %s", code, stderr, out, tc.json)
			}
		})
	}
}

// fleetState is tab orch (pane o) with workers w1 and w2 it opened, their
// agents in s1 and s2, and tab x that nobody opened.
func fleetState(s1, s2 model.AgentState) proto.StateMsg {
	tab := func(id, name, parent string) model.Workspace {
		return model.Workspace{ID: id, SessionID: "m", ProjectID: "g", Name: name, NameSet: true, Parent: parent, Tabs: []model.Tab{{ID: "t" + id, Layout: &layout.Node{Pane: "p" + id}}}, ActiveTab: "t" + id}
	}
	s := model.State{
		Sessions:   []model.Session{{ID: "m", Name: "main", Order: []string{"g"}}},
		Projects:   []model.Project{{ID: "g", SessionID: "m", Name: "agents"}},
		Workspaces: []model.Workspace{tab("o", "orch", ""), tab("x", "x", ""), tab("w1", "w1", "o"), tab("w2", "w2", "o")},
	}
	for _, w := range s.Workspaces {
		s.Panes = append(s.Panes, model.Pane{ID: "p" + w.ID, WorkspaceID: w.ID, Provider: model.ProviderClaude})
	}
	for i, st := range []model.AgentState{s1, s2} {
		if st != "" {
			id := s.Workspaces[2+i].ID
			s.Activities = append(s.Activities, model.Activity{PaneID: "p" + id, WorkspaceID: id, Provider: model.ProviderClaude, State: st, Detail: "Run make?"})
		}
	}
	return proto.StateMsg{State: s}
}

func TestCLIWaitChildrenBackgroundTasks(t *testing.T) {
	for _, kind := range []string{"shell", "monitor"} {
		for _, until := range []string{"idle", "done"} {
			t.Run(kind+"/"+until, func(t *testing.T) {
				payload := fmt.Sprintf(`{"hook_event_name":"Stop","background_tasks":[{"type":%q,"status":"running","server":"mcp"}]}`, kind)
				a, ok := agent.Derive(nil, model.ProviderClaude, []byte(payload), time.Now())
				if !ok {
					t.Fatal("Stop hook did not produce an activity")
				}
				fakeWatch(t, fleetState(a.State, model.StateCompleted))
				t.Setenv("PITWALL_PANE", "po")
				code, out, stderr := cliOutput("wait", "--children", "--until", until, "--timeout", "50ms")
				if code != 124 || out != "" {
					t.Fatalf("code %d out %q stderr %q; want timeout", code, out, stderr)
				}
			})
		}
	}
}

func TestCLIWaitChildren(t *testing.T) {
	work, done, ask := model.StateWorking, model.StateCompleted, model.StatePendingApproval
	for _, tc := range []struct {
		name string
		pane string
		args []string
		msgs []any
		code int
		out  string
	}{
		{"all done", "po", []string{"--until", "done"}, []any{fleetState(work, work), fleetState(done, work), fleetState(done, done)}, 0, "#2 w1 done\n#3 w2 done\n"},
		{"one blocks", "po", []string{"--until", "done"}, []any{fleetState(work, work), fleetState(done, ask)}, 2, "#3 w2 blocked: Run make?\n"},
		{"not started", "po", []string{"--until", "done", "--timeout", "50ms"}, []any{fleetState("", "")}, 124, ""},
		{"no workers", "px", []string{"--until", "done"}, []any{fleetState(work, work)}, 1, ""},
		{"outside a pane", "", []string{"--until", "done"}, []any{fleetState(work, work)}, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeWatch(t, tc.msgs...)
			t.Setenv("PITWALL_PANE", tc.pane)
			code, out, stderr := cliOutput(append([]string{"wait", "--children"}, tc.args...)...)
			if code != tc.code || out != tc.out {
				t.Fatalf("code %d out %q stderr %q; want %d %q", code, out, stderr, tc.code, tc.out)
			}
		})
	}
}

// A reviewer that ended with DONE and no verdict is blocked, not done.
func TestCLIWaitHeldStage(t *testing.T) {
	st := fleetState(model.StateCompleted, model.StateCompleted)
	st.State.Workspaces[2].Lane = model.Lane{StageIndex: 1, Stages: []model.StageStep{{Agent: "engineer"}, {Agent: "reviewer", Hold: model.HoldNoVerdict}}}
	for _, args := range [][]string{nil, {"--done-line"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			fakeFleet(t, []any{st}, []string{"DONE", "DONE"}, "")
			t.Setenv("PITWALL_PANE", "po")
			code, out, stderr := cliOutput(append([]string{"wait", "--children", "--until", "done", "--timeout", "2s"}, args...)...)
			if code != 2 || !strings.Contains(out, "w1 blocked: reviewer (no verdict)") {
				t.Fatalf("code %d out %q stderr %q", code, out, stderr)
			}
		})
	}
	// After a restart its pane may have no turn, and nothing would start one.
	st.State.Activities = slices.DeleteFunc(st.State.Activities, func(a model.Activity) bool { return a.WorkspaceID == st.State.Workspaces[2].ID })
	st.State.Workspaces[2].Lane.Stages[1].Hold = model.HoldBlocked + "no access"
	fakeFleet(t, []any{st}, []string{"DONE", "DONE"}, "")
	t.Setenv("PITWALL_PANE", "po")
	if code, out, stderr := cliOutput("wait", "--children", "--until", "done", "--timeout", "2s"); code != 2 || !strings.Contains(out, "w1 blocked: no access") {
		t.Fatalf("code %d out %q stderr %q", code, out, stderr)
	}
}

// ls --tree puts each tab under the tab that opened it, and ls --json
// names that tab in parent.
func TestCLIListTree(t *testing.T) {
	st := fleetState(model.StateWorking, "").State
	// w3 is w1's worker.
	w3 := st.Workspaces[2]
	w3.ID, w3.Name, w3.Parent, w3.Tabs = "w3", "w3", "w1", []model.Tab{{ID: "tw3", Layout: &layout.Node{Pane: "pw3"}}}
	st.Workspaces = append(st.Workspaces, w3)
	st.Panes = append(st.Panes, model.Pane{ID: "pw3", WorkspaceID: "w3"})
	fakeCLI(t, cliExchange{state: st})
	code, out, stderr := cliOutput("ls", "--tree")
	var names []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		f := strings.Fields(l)
		names = append(names, strings.Join(f[:len(f)-3], " "))
	}
	want := "1 orch|2 ├─ w1|4 │ └─ w3|3 └─ w2|5 x"
	if code != 0 || strings.Join(names, "|") != want {
		t.Fatalf("%d %s\n%s\nwant %s", code, stderr, out, want)
	}
	parents := map[string]string{}
	for _, tab := range tabsJSON(st, "m", nil) {
		parents[tab.Title] = tab.Parent
	}
	if parents["orch"] != "" || parents["w1"] != "o" || parents["w3"] != "w1" {
		t.Fatalf("parents %v", parents)
	}
}

// A worker whose own parent closed hangs, in ls --tree as in the sidebar,
// under that tab's open parent, while ls --json keeps parent "" for it.
func TestCLIListTreeClosedParent(t *testing.T) {
	st := fleetState(model.StateWorking, "").State
	g := st.Workspaces[2]
	g.ID, g.Name, g.Parent, g.Tabs = "g", "g", "m", []model.Tab{{ID: "tg", Layout: &layout.Node{Pane: "pg"}}}
	st.Workspaces = append(st.Workspaces, g)
	st.Panes = append(st.Panes, model.Pane{ID: "pg", WorkspaceID: "g"})
	st.Closed = []model.ClosedTab{{ID: "c", Tab: model.Workspace{ID: "m", SessionID: g.SessionID, ProjectID: g.ProjectID, Parent: "o"}}}
	fakeCLI(t, cliExchange{state: st})
	code, out, stderr := cliOutput("ls", "--tree")
	var names []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		f := strings.Fields(l)
		names = append(names, strings.Join(f[:len(f)-3], " "))
	}
	want := "1 orch|2 ├─ w1|3 ├─ w2|4 └─ g|5 x"
	if code != 0 || strings.Join(names, "|") != want {
		t.Fatalf("%d %s\n%s\nwant %s", code, stderr, out, want)
	}
	for _, tab := range tabsJSON(st, "m", nil) {
		if tab.Title == "g" && tab.Parent != "" {
			t.Fatalf("g's parent %q, want the closed tab left out", tab.Parent)
		}
	}
}

func TestCLIListChildren(t *testing.T) {
	fakeCLI(t, cliExchange{state: fleetState(model.StateWorking, "").State})
	t.Setenv("PITWALL_PANE", "po")
	code, out, stderr := cliOutput("ls", "--children")
	var names []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		names = append(names, strings.Fields(l)[0]+" "+strings.Fields(l)[1])
	}
	if code != 0 || strings.Join(names, ",") != "2 w1,3 w2" {
		t.Fatalf("%d %q %s", code, out, stderr)
	}
}

// fakeFleet serves a watch connection that receives states, and a CLI
// connection that answers each proto.Read with the next of replies ("" is
// "no reply kept"; a screen read gets screen) and records each proto.Send.
func fakeFleet(t *testing.T, states []any, replies []string, screen string) *[]proto.Send {
	t.Helper()
	path := sockPath(t, "fleet.sock")
	t.Setenv("PITWALL_SOCKET", path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var sent []proto.Send
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			c := proto.NewConn(nc)
			hello, err := c.Recv()
			if err != nil {
				nc.Close()
				return
			}
			if hello.(proto.Hello).Kind == "watch" {
				go func() {
					defer nc.Close()
					for _, m := range states {
						c.Send(m)
					}
					c.Recv()
				}()
				continue
			}
			for {
				m, err := c.Recv()
				if err != nil {
					break
				}
				switch m := m.(type) {
				case proto.Read:
					r := proto.ReadResult{Pane: m.Pane}
					switch {
					case m.Screen && screen == "": // the tab closed
						r.Err = "no pane " + m.Pane
					case m.Screen:
						r.Text = screen
					case len(replies) == 0 || replies[0] == "":
						r.Err = "no reply kept"
					default:
						r.Text = replies[0]
					}
					if !m.Screen && len(replies) > 0 {
						replies = replies[1:]
					}
					c.Send(r)
				case proto.Send:
					sent = append(sent, m)
				case proto.Sync:
					c.Send(proto.StateMsg{})
				}
			}
			nc.Close()
		}
	}()
	t.Cleanup(func() { ln.Close(); <-done })
	return &sent
}

// turnBase is a time after any test's wait starts.
var turnBase = time.Now().Add(time.Hour)

// at is fleetState with w1's and w2's turns ending mins minutes past
// turnBase.
func at(m proto.StateMsg, mins ...int) proto.StateMsg {
	for i := range m.State.Activities {
		m.State.Activities[i].UpdatedAt = turnBase.Add(time.Duration(mins[i]) * time.Minute)
	}
	return m
}

func TestCLIWaitDoneLine(t *testing.T) {
	work, done := model.StateWorking, model.StateCompleted
	queued := at(fleetState(done, done), 0, 0)
	queued.State.Queued = map[string]int{"pw1": 1}
	for _, tc := range []struct {
		name    string
		states  []any
		replies []string
		screen  string
		code    int
		out     string
		nudges  int
	}{
		{"both done", []any{fleetState(work, work), at(fleetState(done, done), 0, 0)},
			[]string{"shipped\n\nDONE", "⏺ **DONE**"}, "", 0, "#2 w1 done\n#3 w2 done\n", 0},
		{"a message still to type", []any{queued, at(fleetState(done, done), 0, 0)},
			[]string{"DONE", "DONE"}, "", 0, "#2 w1 done\n#3 w2 done\n", 0},
		{"nudged, then done", []any{at(fleetState(done, done), 0, 0), at(fleetState(done, done), 1, 0)},
			[]string{"all set", "DONE", "oops\nDONE"}, "", 0, "#2 w1 done\n#3 w2 done\n", 1},
		{"no line twice", []any{at(fleetState(done, done), 0, 0), at(fleetState(done, done), 1, 0)},
			[]string{"all set", "DONE", "still nothing"}, "", 0, "#2 w1 no-done-line\n#3 w2 done\n", 1},
		{"blocked line", []any{at(fleetState(done, work), 0, 0)},
			[]string{"tried\nBLOCKED: no API key"}, "", 2, "#2 w1 BLOCKED: no API key\n", 0},
		{"screen after a restart", []any{at(fleetState(done, done), 0, 0)},
			[]string{"", ""}, "⏺ Committed.\n\n⏺ DONE\n\n╭────╮\n│ >  │\n╰────╯", 0, "#2 w1 done\n#3 w2 done\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := fakeFleet(t, tc.states, tc.replies, tc.screen)
			t.Setenv("PITWALL_PANE", "po")
			code, out, stderr := cliOutput("wait", "--children", "--done-line", "--until", "done", "--timeout", "2s")
			if code != tc.code || out != tc.out {
				t.Fatalf("code %d out %q stderr %q; want %d %q", code, out, stderr, tc.code, tc.out)
			}
			if len(*sent) != tc.nudges || tc.nudges > 0 && ((*sent)[0].Pane != "pw1" || (*sent)[0].From != "po" || (*sent)[0].Text != doneNudge) {
				t.Fatalf("sent %+v, want %d nudge to pw1", *sent, tc.nudges)
			}
		})
	}
	if code, _, stderr := cliOutput("wait", "w1", "--done-line", "--until", "done"); code != 1 || !strings.Contains(stderr, "--children") {
		t.Fatalf("--done-line without --children: %d %q", code, stderr)
	}
}

func TestCLIWaitClosedWorkers(t *testing.T) {
	st := fleetState(model.StateCompleted, model.StateCompleted)
	for _, w := range st.State.Workspaces[2:] {
		p := tabPanes(st.State, w)[0]
		w.Tabs = nil
		st.State.Closed = append(st.State.Closed, model.ClosedTab{ID: "closed-" + w.ID, Tab: w, Pane: p, FinishedWorker: true, ClosedAt: time.Now()})
	}
	st.State.Workspaces = st.State.Workspaces[:2]
	st.State.Panes = st.State.Panes[:2]
	st.State.Activities = nil
	fakeWatch(t, st)
	t.Setenv("PITWALL_PANE", "po")
	code, out, stderr := cliOutput("wait", "--children", "--until", "done", "--timeout", "2s")
	if code != 0 || !strings.Contains(out, "w1 done") || !strings.Contains(out, "w2 done") {
		t.Fatalf("wait after cleanup: %d %q %q", code, out, stderr)
	}
	if len(st.State.Workspaces) != 2 || len(st.State.Panes) != 2 {
		t.Fatal("retained workers leaked into the live state")
	}
}

// A closed worker whose reply is gone has no done line, and it does not
// fail the wait.
func TestCLIWaitClosedWorkerReplyGone(t *testing.T) {
	st := fleetState(model.StateCompleted, model.StateCompleted)
	w1, p1 := st.State.Workspaces[2], st.State.Panes[2]
	w1.Tabs = nil
	st.State.Closed = []model.ClosedTab{{ID: "c1", Tab: w1, Pane: p1, FinishedWorker: true, ClosedAt: time.Now()}}
	st.State.Workspaces, st.State.Panes = st.State.Workspaces[:2], st.State.Panes[:2]
	st.State.Activities = nil
	sent := fakeFleet(t, []any{st}, nil, "")
	t.Setenv("PITWALL_PANE", "po")
	code, out, stderr := cliOutput("wait", "--children", "--done-line", "--until", "done", "--timeout", "2s")
	if code != 0 || out != "@pw1 w1 no-done-line\n" || len(*sent) != 0 {
		t.Fatalf("code %d out %q stderr %q, sent %+v", code, out, stderr, *sent)
	}
}

// A closed worker keeps the live tabs' numbers, which read and send use,
// and counts as exited for --until exit: its process ended with the tab.
func TestCLIWaitClosedWorkerNumbers(t *testing.T) {
	for _, tc := range []struct {
		until string
		live  model.AgentState
		out   string
	}{
		{"done", model.StateCompleted, "#2 w2 done\n@pw1 w1 done\n"},
		{"exit", "", "#2 w2 exit unknown\n@pw1 w1 exit unknown\n"},
	} {
		t.Run(tc.until, func(t *testing.T) {
			st := fleetState(model.StateCompleted, tc.live)
			w1, p1 := st.State.Workspaces[2], st.State.Panes[2]
			w1.Tabs = nil
			st.State.Closed = []model.ClosedTab{{ID: "c1", Tab: w1, Pane: p1, FinishedWorker: true, ClosedAt: time.Now()}}
			st.State.Workspaces = append(st.State.Workspaces[:2], st.State.Workspaces[3])
			st.State.Panes = append(st.State.Panes[:2], st.State.Panes[3])
			st.State.Activities = st.State.Activities[1:]
			if tc.until == "exit" {
				st.State.Panes[2].Exited, st.State.Panes[2].ExitUnknown = true, true
			}
			fakeWatch(t, st)
			t.Setenv("PITWALL_PANE", "po")
			code, out, stderr := cliOutput("wait", "--children", "--until", tc.until, "--timeout", "2s")
			if code != 0 || out != tc.out {
				t.Fatalf("code %d out %q stderr %q; want %q", code, out, stderr, tc.out)
			}
		})
	}
}

func TestCLIWaitStagePanes(t *testing.T) {
	now := time.Now()
	t.Run("open staged and unstaged", func(t *testing.T) {
		st := fleetState(model.StateCompleted, model.StateCompleted)
		st.State.Workspaces[2].Lane = model.Lane{
			Agent:      "reviewer",
			StageIndex: 2,
			Stages: []model.StageStep{
				{Agent: "engineer", Pane: "pe1", StartedAt: now.Add(-2 * time.Minute), FinishedAt: now.Add(-time.Minute)},
				{Agent: "reviewer", Pane: "pw1", StartedAt: now.Add(-time.Minute), FinishedAt: now},
			},
		}
		fakeWatch(t, st)
		t.Setenv("PITWALL_PANE", "po")
		code, out, stderr := cliOutput("wait", "--children", "--until", "done", "--timeout", "2s")
		want := "#2 w1 done (engineer @pe1, reviewer @pw1)\n#3 w2 done\n"
		if code != 0 || out != want {
			t.Fatalf("code %d out %q stderr %q; want %q", code, out, stderr, want)
		}
	})

	t.Run("closed staged worker keeps stage panes", func(t *testing.T) {
		st := fleetState(model.StateCompleted, model.StateCompleted)
		w1, p1 := st.State.Workspaces[2], st.State.Panes[2]
		w1.Tabs = nil
		w1.Lane = model.Lane{
			Agent:      "reviewer",
			StageIndex: 2,
			Stages: []model.StageStep{
				{Agent: "engineer", Pane: "pe1", StartedAt: now.Add(-2 * time.Minute), FinishedAt: now.Add(-time.Minute)},
				{Agent: "reviewer", Pane: p1.ID, StartedAt: now.Add(-time.Minute), FinishedAt: now},
			},
		}
		st.State.Closed = []model.ClosedTab{{ID: "c1", Tab: w1, Pane: p1, FinishedWorker: true, ClosedAt: now}}
		st.State.Workspaces = append(st.State.Workspaces[:2], st.State.Workspaces[3])
		st.State.Panes = append(st.State.Panes[:2], st.State.Panes[3])
		st.State.Activities = st.State.Activities[1:]
		fakeWatch(t, st)
		t.Setenv("PITWALL_PANE", "po")
		code, out, stderr := cliOutput("wait", "--children", "--until", "done", "--timeout", "2s")
		want := "#2 w2 done\n@pw1 w1 done (engineer @pe1, reviewer @pw1)\n"
		if code != 0 || out != want {
			t.Fatalf("code %d out %q stderr %q; want %q", code, out, stderr, want)
		}
	})

	t.Run("only finished stages listed", func(t *testing.T) {
		st := fleetState("", "")
		st.State.Workspaces[2].Lane = model.Lane{
			Agent:      "reviewer",
			StageIndex: 1,
			Stages: []model.StageStep{
				{Agent: "engineer", Pane: "pe1", StartedAt: now.Add(-2 * time.Minute), FinishedAt: now.Add(-time.Minute)},
				{Agent: "reviewer", Pane: "pw1", StartedAt: now.Add(-time.Minute)},
			},
		}
		fakeWatch(t, st)
		t.Setenv("PITWALL_PANE", "po")
		code, out, stderr := cliOutput("wait", "--children", "--until", "idle", "--timeout", "2s")
		want := "#2 w1 idle (engineer @pe1)\n#3 w2 idle\n"
		if code != 0 || out != want {
			t.Fatalf("code %d out %q stderr %q; want %q", code, out, stderr, want)
		}
	})
}
