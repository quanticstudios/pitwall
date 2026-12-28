package daemon

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

// The fake process tree of these tests. The pane's foreground group is
// 100, its agent's. That agent starts each hook in a group of its own
// (ownerHook), as Claude Code does, and runs a tool shell, 200, in another.
// From the tool shell run a nested Claude, whose hooks also lead their own
// groups (claudeChild), and a nested Codex, whose hooks stay in its group
// (codexChild). wrappedHook is an owner hook started through a shell, 1002,
// that leads the hook's group. piChild is a hook of pi, which the agent ran
// with `exec pi` in a tool shell of its own group, 210, and which starts its
// hooks in that group.
const (
	ownerHook   = 1001
	wrappedHook = 1003
	claudeChild = 2011
	codexChild  = 2021
	piChild     = 2101
)

// treeShells are the pids of the fake trees that run a shell.
var treeShells = map[int]bool{1002: true, 200: true}

var nestedTree = map[int][2]int{ // pid: parent, group
	100: {50, 100}, 50: {1, 50},
	ownerHook:   {100, ownerHook},
	1002:        {100, 1002},
	wrappedHook: {1002, 1002},
	200:         {100, 200},
	201:         {200, 200},
	claudeChild: {201, claudeChild},
	202:         {200, 200},
	codexChild:  {202, 200},
	210:         {100, 210},
	piChild:     {210, 210},
}

// useTree makes parentOf read tree, and commOf name treeShells "sh" and any
// other process "node".
func useTree(t *testing.T, tree map[int][2]int) {
	t.Helper()
	oldParent, oldComm := parentOf, commOf
	parentOf = func(pid int) (int, int) { return tree[pid][0], tree[pid][1] }
	commOf = func(pid int) string {
		if treeShells[pid] {
			return "sh"
		}
		return "node"
	}
	t.Cleanup(func() { parentOf, commOf = oldParent, oldComm })
}

// sendFrom delivers a hook as serveConn does for one from process pid.
func sendFrom(t *testing.T, d *Daemon, pid int, provider model.Provider, payload string) {
	t.Helper()
	ev := proto.AgentEvent{Pane: "a", Provider: provider, Payload: []byte(payload)}
	if !d.nestedHook(ev, pid) {
		must(t, d.agentEvent(t.Context(), ev))
	}
}

func hookFrom(t *testing.T, d *Daemon, pid int, provider model.Provider, event, sid string) {
	t.Helper()
	payload := fmt.Sprintf(`{"hook_event_name":%q,"session_id":%q,"source":"startup","prompt":"go","tool_name":"Bash","permission_mode":"plan","transcript_path":%q,"last_assistant_message":"child reply"}`,
		event, sid, filepath.Join(t.TempDir(), "session.jsonl"))
	sendFrom(t, d, pid, provider, payload)
}

// nestedHook sends a hook from the pane's agent, or, for sid "child" or
// "", from a nested agent of that provider.
func nestedHook(t *testing.T, d *Daemon, provider model.Provider, event, sid string) {
	t.Helper()
	pid := ownerHook
	if sid == "child" || sid == "" {
		pid = claudeChild
		if provider == model.ProviderCodex {
			pid = codexChild
		}
	}
	hookFrom(t, d, pid, provider, event, sid)
}

func nestedDaemon(t *testing.T) (*Daemon, *livePane) {
	t.Helper()
	d, f := talkDaemon(t)
	t.Cleanup(d.shutdown)
	useReportHooks(d)
	useTree(t, nestedTree)
	d.o.RestoreCmd = store.RestoreCmd
	lp := &livePane{fakePane: f.pane(0)}
	lp.fgGroup.Store(100)
	d.mu.Lock()
	d.panes["a"] = lp
	d.mu.Unlock()
	return d, lp
}

func TestNestedHooksLeaveOwnerUntouched(t *testing.T) {
	for _, owner := range []model.Provider{model.ProviderClaude, model.ProviderCodex} {
		for _, child := range []model.Provider{model.ProviderClaude, model.ProviderCodex} {
			t.Run(string(owner)+"/"+string(child), func(t *testing.T) {
				d, _ := nestedDaemon(t)
				nestedHook(t, d, owner, "UserPromptSubmit", "owner")
				d.mu.Lock()
				d.reviews = map[string]string{"a": "b"}
				d.replies = map[string]string{"a": "owner reply"}
				d.st.Panes[0].AgentMode = "bypassPermissions"
				pane, activity := d.st.Panes[0], d.st.Activities[0]
				at, seq, fg, version := d.live.hookAt["a"], d.live.hookSeq["a"], d.live.fg["a"], d.st.Version
				notifications, _ := model.DecideNotifications(model.Notifications{}, d.attended(), false, "", time.Now())
				d.mu.Unlock()
				for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "Stop", "SessionEnd"} {
					nestedHook(t, d, child, event, "child")
					d.mu.Lock()
					if !reflect.DeepEqual(d.st.Panes[0], pane) || !reflect.DeepEqual(d.st.Activities, []model.Activity{activity}) {
						t.Errorf("%s changed owner: pane %+v, activities %+v", event, d.st.Panes[0], d.st.Activities)
					}
					if d.live.hookAt["a"] != at || d.live.hookSeq["a"] != seq || d.live.fg["a"] != fg || d.st.Version != version {
						t.Errorf("%s changed hook bookkeeping or published state", event)
					}
					if d.replies["a"] != "owner reply" || d.reviews["a"] != "b" || len(d.mail.queue["b"]) != 0 {
						t.Errorf("%s kept or relayed a child reply", event)
					}
					var notices []model.Activity
					notifications, notices = model.DecideNotifications(notifications, d.attended(), false, "", time.Now())
					if len(notices) != 0 {
						t.Errorf("%s notified: %+v", event, notices)
					}
					d.mu.Unlock()
					if t.Failed() {
						t.FailNow()
					}
				}
				d.Save()
				saved, err := d.o.Load()
				must(t, err)
				if cmd := store.RestoreCmd(saved.Panes[0]); !reflect.DeepEqual(cmd, store.RestoreCmd(pane)) {
					t.Fatalf("resume command: %q", cmd)
				}
				d.shutdown()
				restarted := newDaemon(t, d.o)
				if got := restarted.panes["a"].(*fakePane).cfg.Cmd; !reflect.DeepEqual(got, store.RestoreCmd(pane)) {
					t.Fatalf("restarted command: %q", got)
				}
			})
		}
	}
}

func TestNestedHooksActiveStates(t *testing.T) {
	for _, state := range []model.AgentState{model.StateWorking, model.StateConnecting, model.StatePendingApproval, model.StateAwaitingInput, model.StatePlanReady, model.StateCompleted} {
		t.Run(string(state), func(t *testing.T) {
			d, _ := nestedDaemon(t)
			nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
			d.mu.Lock()
			d.st.Activities[0].State = state
			d.mu.Unlock()
			nestedHook(t, d, model.ProviderCodex, "Stop", "child")
			if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "owner" || a.State != state {
				t.Fatalf("child changed %s: %+v, %+v", state, p, a)
			}
		})
	}
}

// A nested agent's hook is dropped by where it comes from, so one without
// a session id is dropped too, of the owner's provider or not.
func TestNestedHooksWithoutSession(t *testing.T) {
	for _, provider := range []model.Provider{model.ProviderClaude, model.ProviderCodex} {
		t.Run(string(provider), func(t *testing.T) {
			d, _ := nestedDaemon(t)
			nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
			nestedHook(t, d, provider, "Stop", "")
			if p, a := reportedPane(d, "a"), d.activityOf("a"); p.Provider != model.ProviderClaude || p.SessionID != "owner" || a.State != model.StateWorking {
				t.Fatalf("sessionless hook: %+v, %+v", p, a)
			}
		})
	}
}

func TestNestedHooksReplacementBeforePoll(t *testing.T) {
	for _, provider := range []model.Provider{model.ProviderClaude, model.ProviderCodex} {
		t.Run(string(provider), func(t *testing.T) {
			d, lp := nestedDaemon(t)
			nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
			lp.fgGroup.Store(300) // the owner exits without a hook; another job starts
			nestedHook(t, d, provider, "SessionStart", "replacement")
			nestedHook(t, d, provider, "UserPromptSubmit", "replacement")
			if p, a := reportedPane(d, "a"), d.activityOf("a"); p.Provider != provider || p.SessionID != "replacement" || a.SessionID != "replacement" || a.State != model.StateWorking {
				t.Fatalf("replacement blocked: %+v, %+v", p, a)
			}
		})
	}
}

func TestNestedHooksReplacementAfterExit(t *testing.T) {
	d, lp, id := openLive(t, 100)
	useReportHooks(d)
	claudeHook(t, d, id, `{"hook_event_name":"UserPromptSubmit","session_id":"owner"}`)
	lp.fgGroup.Store(200)
	waitUntil(t, "dead owner clears", func() bool { return d.providerOf(id) == "" && d.stateOf(id) == "" })
	lp.fgGroup.Store(300)
	must(t, d.handle(t.Context(), proto.AgentEvent{Pane: id, Provider: model.ProviderCodex,
		Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"next"}`)}))
	if p, a := reportedPane(d, id), d.activityOf(id); p.Provider != model.ProviderCodex || p.SessionID != "next" || a.State != model.StateWorking {
		t.Fatalf("replacement after exit blocked: %+v, %+v", p, a)
	}
}

func TestNestedHooksOwnerChangesSession(t *testing.T) {
	for _, command := range []string{"/clear", "/resume"} {
		t.Run(command, func(t *testing.T) {
			d, _ := nestedDaemon(t)
			nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
			claudeHook(t, d, "a", fmt.Sprintf(`{"hook_event_name":"UserPromptSubmit","session_id":"owner","prompt":%q}`, command))
			nestedHook(t, d, model.ProviderClaude, "SessionEnd", "owner")
			if a := d.activityOf("a"); a.State != "" {
				t.Fatalf("owner SessionEnd kept activity: %+v", a)
			}
			nestedHook(t, d, model.ProviderClaude, "SessionStart", "next")
			nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "next")
			if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "next" || a.SessionID != "next" || a.State != model.StateWorking {
				t.Fatalf("new session blocked: %+v, %+v", p, a)
			}
		})
	}
}

func TestNestedHooksAfterInterrupt(t *testing.T) {
	d, _, id := openLive(t, 100)
	useReportHooks(d)
	claudeHook(t, d, id, `{"hook_event_name":"UserPromptSubmit","session_id":"owner"}`)
	d.noteInput(id, []byte("\x1b"))
	claudeHook(t, d, id, `{"hook_event_name":"SessionStart","session_id":"next","source":"resume"}`)
	claudeHook(t, d, id, `{"hook_event_name":"UserPromptSubmit","session_id":"next"}`)
	if p, a := reportedPane(d, id), d.activityOf(id); p.SessionID != "next" || a.SessionID != "next" || a.State != model.StateWorking {
		t.Fatalf("session after Esc blocked: %+v, %+v", p, a)
	}
}

func TestNestedHooksIdleTakeover(t *testing.T) {
	for _, event := range []string{"SessionStart", "Stop", "StopFailure", "SessionEnd"} {
		t.Run(event, func(t *testing.T) {
			d, _ := nestedDaemon(t)
			nestedHook(t, d, model.ProviderClaude, event, "owner")
			nestedHook(t, d, model.ProviderCodex, "UserPromptSubmit", "next")
			if p, a := reportedPane(d, "a"), d.activityOf("a"); p.Provider != model.ProviderCodex || p.SessionID != "next" || a.State != model.StateWorking {
				t.Fatalf("idle takeover blocked: %+v, %+v", p, a)
			}
		})
	}
}

func TestNestedHooksKeepSubagents(t *testing.T) {
	d, _ := nestedDaemon(t)
	nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
	for _, event := range []string{"SubagentStart", "PreToolUse", "PostToolUse", "SubagentStop"} {
		nestedHook(t, d, model.ProviderClaude, event, "owner")
		if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "owner" || a.State != model.StateWorking {
			t.Fatalf("%s changed owner: %+v, %+v", event, p, a)
		}
	}
}

func TestNestedHooksKeepForks(t *testing.T) {
	for _, provider := range []model.Provider{model.ProviderClaude, model.ProviderCodex} {
		t.Run(string(provider), func(t *testing.T) {
			d, _ := nestedDaemon(t)
			nestedHook(t, d, provider, "UserPromptSubmit", "owner")
			cmd, err := store.ForkCmd(model.Pane{Provider: provider, SessionID: "source"})
			must(t, err)
			d.mu.Lock()
			d.st.Panes[0].Cmd = cmd
			seq := d.live.hookSeq["a"]
			d.mu.Unlock()
			nestedHook(t, d, provider, "SessionStart", "source")
			if p := reportedPane(d, "a"); p.SessionID != "owner" {
				t.Fatalf("source replaced fork session: %+v", p)
			}
			d.mu.Lock()
			accepted := d.live.hookSeq["a"] == seq+1
			d.mu.Unlock()
			if !accepted {
				t.Fatal("fork source hook bypassed its existing handling")
			}
		})
	}
	d, _ := nestedDaemon(t)
	nestedHook(t, d, model.ProviderCodex, "UserPromptSubmit", "owner")
	must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: "a", Provider: model.ProviderCodex,
		Payload: []byte(`{"hook_event_name":"Stop","session_id":"side","transcript_path":null,"permission_mode":"plan"}`)}))
	if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "owner" || a.State != model.StateWorking {
		t.Fatalf("/side changed owner: %+v, %+v", p, a)
	}
}

func TestNestedHooksKeepPiRuntimes(t *testing.T) {
	for _, provider := range []model.Provider{model.ProviderPi, model.ProviderOmp} {
		t.Run(string(provider), func(t *testing.T) {
			d, _ := nestedDaemon(t)
			send := func(event, sid, runtime string) {
				t.Helper()
				payload := fmt.Sprintf(`{"event":%q,"session_id":%q,"runtime":%q}`, event, sid, runtime)
				must(t, d.handle(t.Context(), proto.AgentEvent{Pane: "a", Provider: provider, Payload: []byte(payload)}))
			}
			send("session_start", "old", "r1")
			send("agent_start", "old", "r1")
			send("session_start", "new", "r2")
			send("agent_start", "new", "r2")
			send("session_shutdown", "old", "r1")
			for _, event := range []string{"session_start", "agent_start", "tool_call"} {
				send(event, "old", "r1")
				if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "new" || a.SessionID != "new" || a.State != model.StateWorking {
					t.Fatalf("retired runtime changed owner: %+v, %+v", p, a)
				}
			}
		})
	}
}

func TestNestedIn(t *testing.T) {
	useTree(t, nestedTree)
	for pid, want := range map[int]bool{
		ownerHook: false, wrappedHook: false, // the pane's agent
		claudeChild: true, codexChild: true, // agents its tool shell runs
		piChild: true,  // an agent its tool shell became, leading the hook's group
		100:     false, // a hook in the foreground group
		50:      false, // the shell above it
		9999:    false, // gone
	} {
		if got := nestedIn(pid, 100); got != want {
			t.Errorf("nestedIn(%d) = %v, want %v", pid, got, want)
		}
	}
	if nestedIn(claudeChild, 300) {
		t.Error("a child counted as nested under a group that is not its ancestor")
	}
}

// Finding 1: Claude exits and Codex starts in the tab. The exit check
// clears the hooks' foreground group, and detect shows Codex working from
// its screen, with no session. Codex's hooks, with or without a
// transcript, now own the pane.
func TestNestedHooksReplacementAfterDetect(t *testing.T) {
	d, lp := nestedDaemon(t)
	nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "claude")
	nestedHook(t, d, model.ProviderClaude, "Stop", "claude")
	lp.fgGroup.Store(300)
	d.checkForeground()
	d.mu.Lock()
	d.setProvider("a", model.ProviderCodex)
	d.setActivity(t.Context(), "a", model.ProviderCodex, model.StateWorking, "")
	d.mu.Unlock()
	codex := map[int][2]int{300: {50, 300}, 3001: {300, 300}}
	useTree(t, codex)
	sendFrom(t, d, 3001, model.ProviderCodex, `{"hook_event_name":"SessionStart","session_id":"codex","transcript_path":null}`)
	sendFrom(t, d, 3001, model.ProviderCodex, `{"hook_event_name":"UserPromptSubmit","session_id":"codex","prompt":"go"}`)
	sendFrom(t, d, 3001, model.ProviderCodex, `{"hook_event_name":"Stop","session_id":"codex","last_assistant_message":"done"}`)
	if p, a := reportedPane(d, "a"), d.activityOf("a"); p.Provider != model.ProviderCodex || p.SessionID != "codex" || a.State != model.StateCompleted {
		t.Fatalf("Codex after Claude: %+v, %+v", p, a)
	}
}

// Finding 2: a background child of the pane's agent reports while that
// agent is idle, then dies without a Stop. Its hooks never took the pane,
// so the owner's next turn shows and ends.
func TestNestedHooksBackgroundChildDies(t *testing.T) {
	d, _ := nestedDaemon(t)
	nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
	nestedHook(t, d, model.ProviderClaude, "Stop", "owner")
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse"} {
		nestedHook(t, d, model.ProviderClaude, event, "child")
	}
	if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "owner" || a.State != model.StateCompleted {
		t.Fatalf("idle owner's background child took the pane: %+v, %+v", p, a)
	}
	nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
	if a := d.activityOf("a"); a.State != model.StateWorking {
		t.Fatalf("owner's prompt dropped: %+v", a)
	}
	nestedHook(t, d, model.ProviderClaude, "Stop", "owner")
	if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "owner" || a.State != model.StateCompleted {
		t.Fatalf("owner's Stop dropped: %+v, %+v", p, a)
	}
}

// Finding 3: a script in the foreground runs claude twice, and the first is
// killed mid-turn. The second Claude is in the same foreground group.
func TestNestedHooksReplacementInSameGroup(t *testing.T) {
	d, _ := nestedDaemon(t)
	useTree(t, map[int][2]int{100: {50, 100}, 101: {100, 100}, 1011: {101, 1011}, 102: {100, 100}, 1021: {102, 1021}})
	hookFrom(t, d, 1011, model.ProviderClaude, "UserPromptSubmit", "first")
	for _, event := range []string{"SessionStart", "UserPromptSubmit"} {
		hookFrom(t, d, 1021, model.ProviderClaude, event, "second")
	}
	if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "second" || a.SessionID != "second" || a.State != model.StateWorking {
		t.Fatalf("second Claude blocked: %+v, %+v", p, a)
	}
	hookFrom(t, d, 1021, model.ProviderClaude, "Stop", "second")
	if a := d.activityOf("a"); a.State != model.StateCompleted {
		t.Fatalf("second Claude's Stop dropped: %+v", a)
	}
}

// Finding 4: a Windows pane reports no foreground group and no process
// tree, so nothing is dropped and a replacement takes the pane mid-turn.
func TestNestedHooksNoForeground(t *testing.T) {
	d, lp := nestedDaemon(t)
	lp.fgGroup.Store(0)
	useTree(t, nil)
	nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
	nestedHook(t, d, model.ProviderCodex, "SessionStart", "next")
	nestedHook(t, d, model.ProviderCodex, "UserPromptSubmit", "next")
	if p, a := reportedPane(d, "a"), d.activityOf("a"); p.Provider != model.ProviderCodex || p.SessionID != "next" || a.State != model.StateWorking {
		t.Fatalf("replacement blocked: %+v, %+v", p, a)
	}
}

// Finding 5: the owner's turn ended with no hook, and the same agent starts
// a new session without a SessionEnd, as Codex's /new may.
func TestNestedHooksNewSessionWithoutEnd(t *testing.T) {
	for _, provider := range []model.Provider{model.ProviderClaude, model.ProviderCodex} {
		t.Run(string(provider), func(t *testing.T) {
			d, _ := nestedDaemon(t)
			nestedHook(t, d, provider, "UserPromptSubmit", "old")
			for _, event := range []string{"SessionStart", "UserPromptSubmit", "Stop"} {
				nestedHook(t, d, provider, event, "new")
			}
			if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "new" || a.State != model.StateCompleted {
				t.Fatalf("new session blocked: %+v, %+v", p, a)
			}
		})
	}
}

// After a daemon start (a takeover, restart or reboot resume) no hook has
// been accepted yet, so live.fg is empty. A nested child's hook that comes
// first is still dropped, against the pane's current foreground group,
// while the pane has an agent. With no agent in the pane, a background agent
// started from the shell owns it.
func TestNestedHooksAfterDaemonStart(t *testing.T) {
	d, _ := nestedDaemon(t)
	nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
	d.mu.Lock()
	delete(d.live.fg, "a")
	d.mu.Unlock()
	nestedHook(t, d, model.ProviderClaude, "Stop", "child")
	if p, a := reportedPane(d, "a"), d.activityOf("a"); p.SessionID != "owner" || a.State != model.StateWorking {
		t.Fatalf("child's first hook after a daemon start took the pane: %+v, %+v", p, a)
	}

	d, _ = nestedDaemon(t)
	nestedHook(t, d, model.ProviderClaude, "SessionStart", "child")
	if p := reportedPane(d, "a"); p.SessionID != "child" {
		t.Fatalf("agent in a pane without one was dropped: %+v", p)
	}
}

// pi run with `exec` from the agent's tool shell leads that shell's group,
// and its hooks share it. pi is the sender, not the shell it replaced, so
// its hooks never take the pane.
func TestNestedHooksExecPi(t *testing.T) {
	d, _ := nestedDaemon(t)
	nestedHook(t, d, model.ProviderClaude, "UserPromptSubmit", "owner")
	for _, event := range []string{"session_start", "agent_start", "agent_end"} {
		sendFrom(t, d, piChild, model.ProviderPi, fmt.Sprintf(`{"event":%q,"session_id":"pi","runtime":"r1"}`, event))
	}
	if p, a := reportedPane(d, "a"), d.activityOf("a"); p.Provider != model.ProviderClaude || p.SessionID != "owner" || a.State != model.StateWorking {
		t.Fatalf("exec'd pi took the pane: %+v, %+v", p, a)
	}
}

// codexTree is a Codex 0.171 machine. Pane a's Codex TUI, 300, started the
// app-server, 310, in a session of its own, and pane b's TUI, 400, connects
// to it. 301 is a hook a Codex TUI runs itself, as before 0.171. The
// app-server runs hooks direct (311) or through a shell (313), and runs
// tool shells: one, 320, runs a nested Codex, 321, and another runs
// Codex's sandbox, 330, with a Codex in it, 332. In pane c, a Claude
// Code TUI, 500, runs a Codex, 510, directly. 610 is an app-server whose TUI
// exited, so it went to init, and 620 a Codex run from its tool shell.
// Codex 0.173 starts a daemon-updater and the app-server each in a session
// of their own, and the updater restarts the app-server as its child: pane
// d's TUI, 700, started updater 710, whose app-server 720 runs hooks direct
// (721) and through a shell (723), and a Codex, 731, from a tool shell. 810
// is an updater whose TUI exited, with app-server 820.
var codexTree = map[int][2]int{
	50: {1, 50}, 300: {50, 300}, 301: {300, 301}, 400: {50, 400},
	310: {300, 310}, 311: {310, 311}, 312: {310, 312}, 313: {312, 312},
	320: {310, 320}, 321: {320, 320}, 322: {321, 322},
	330: {310, 330}, 331: {330, 331}, 332: {331, 331}, 333: {332, 333},
	500: {50, 500}, 510: {500, 510}, 511: {510, 511},
	610: {1, 610}, 611: {610, 611}, 615: {610, 615}, 620: {615, 615}, 621: {620, 621},
	700: {50, 700}, 710: {700, 710}, 720: {710, 720}, 721: {720, 721}, 722: {720, 722}, 723: {722, 722},
	730: {720, 730}, 731: {730, 730}, 732: {731, 732},
	810: {1, 810}, 820: {810, 820}, 821: {820, 821},
}

var codexComm = map[int]string{
	300: "codex", 400: "codex", 310: "codex", 312: "sh", 320: "bash", 321: "codex",
	330: "codex", 331: "bwrap", 332: "codex", 500: "claude", 510: "codex",
	610: "codex", 615: "bash", 620: "codex",
	700: "codex", 710: "codex", 720: "codex", 722: "zsh", 730: "bash", 731: "codex",
	810: "codex", 820: "codex",
}

func useCodexTree(t *testing.T) {
	t.Helper()
	oldParent, oldComm := parentOf, commOf
	parentOf = func(pid int) (int, int) { return codexTree[pid][0], codexTree[pid][1] }
	commOf = func(pid int) string { return codexComm[pid] }
	t.Cleanup(func() { parentOf, commOf = oldParent, oldComm })
}

func TestCodexServer(t *testing.T) {
	useCodexTree(t)
	fgs := map[int]string{300: "a", 400: "b", 500: "c", 700: "d"}
	for _, c := range []struct {
		pid, want int
	}{
		{311, serverHook}, {313, serverHook}, {611, serverHook},
		{721, serverHook}, {723, serverHook}, {821, serverHook},
		{322, underServer}, {333, underServer}, {621, underServer}, {732, underServer},
		{511, notServer}, {301, notServer}, {9999, notServer},
	} {
		if got := codexServer(c.pid, fgs); got != c.want {
			t.Errorf("codexServer(%d) = %v, want %v", c.pid, got, c.want)
		}
	}
	if !nestedIn(322, 300) {
		t.Error("a Codex run from the app-server's tool shell is not nested")
	}
}

// Every app-server hook names pane a, whose TUI started the server. Each
// goes to the pane whose session or folder it carries.
func TestCodexRoute(t *testing.T) {
	d, f := talkDaemon(t)
	t.Cleanup(d.shutdown)
	useReportHooks(d)
	useCodexTree(t)
	a, b := &livePane{fakePane: f.pane(0)}, &livePane{fakePane: f.pane(1)}
	root := t.TempDir() // absolute on every OS: a payload's cwd is
	w := func(dir string) string { return filepath.Join(root, dir) }
	a.fgGroup.Store(300)
	b.fgGroup.Store(400)
	a.setCwd(w("a"))
	b.setCwd(w("b"))
	d.mu.Lock()
	d.panes["a"], d.panes["b"] = a, b
	d.mu.Unlock()
	send := func(pid int, sid, cwd string, transcript bool) string {
		t.Helper()
		tr := "null"
		if transcript {
			tr = fmt.Sprintf("%q", filepath.Join(t.TempDir(), sid+".jsonl"))
		}
		ev := proto.AgentEvent{Pane: "a", Provider: model.ProviderCodex, Payload: []byte(fmt.Sprintf(
			`{"hook_event_name":"UserPromptSubmit","session_id":%q,"cwd":%q,"transcript_path":%s,"prompt":"go"}`, sid, cwd, tr))}
		pane, server, _ := d.codexRoute(ev, pid)
		if !server {
			t.Fatalf("hook %s from %d: not an app-server's", sid, pid)
		}
		if pane != "" {
			ev.Pane = pane
			must(t, d.agentEvent(t.Context(), ev))
		}
		return pane
	}
	session := func(id string) string {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.st.Panes[slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id })].SessionID
	}
	if got := send(311, "sb", w("b"), true); got != "b" || session("b") != "sb" || session("a") != "" {
		t.Fatalf("b's new session went to %q; sessions a %q, b %q", got, session("a"), session("b"))
	}
	if got := send(313, "sa", w("a"), true); got != "a" || session("a") != "sa" {
		t.Fatalf("a's new session went to %q", got)
	}
	if got := send(311, "sb", w("a"), true); got != "b" {
		t.Errorf("b's session, run in a's folder, went to %q", got)
	}
	if got := send(311, "side", w("b"), false); got != "" {
		t.Errorf("a hook without a transcript went to %q", got)
	}
	if got := send(311, "elsewhere", w("c"), true); got != "" {
		t.Errorf("a session in no pane's folder went to %q", got)
	}
	b.setCwd(w("a"))
	if got := send(311, "new", w("a"), true); got != "" {
		t.Errorf("a new session in two Codex panes' folder went to %q", got)
	}
	// Both run in a's folder: the TUI that started as the session was made
	// has it, else the one that just got the Enter, and never a guess.
	made := time.Now().Add(-time.Hour)
	sid := func(at time.Time) string {
		h := fmt.Sprintf("%012x", at.UnixMilli())
		return h[:8] + "-" + h[8:] + "-7000-8000-000000000000"
	}
	starts := map[int]time.Time{300: made.Add(-time.Minute), 400: made.Add(-time.Second)}
	oldStart := startOf
	startOf = func(pid int) time.Time { return starts[pid] }
	t.Cleanup(func() { startOf = oldStart })
	fgs := map[int]string{300: "a", 400: "b"}
	enter := func(id string, at time.Time) {
		d.mu.Lock()
		d.live.enterAt = map[string]time.Time{id: at}
		d.mu.Unlock()
	}
	for _, c := range []struct {
		name   string
		made   time.Time
		enter  string
		ago    time.Duration
		prompt bool
		want   string
	}{
		{"b's first session", made, "", 0, false, "b"},
		{"a's /new, then a prompt", made.Add(time.Minute), "a", 0, true, "a"},
		{"a tool's hook after an Enter in a", made.Add(time.Minute), "a", 0, false, ""},
		{"an old Enter", made.Add(time.Minute), "a", time.Minute, true, ""},
		{"b's first session, an Enter in a", made, "a", 0, true, ""},
	} {
		enter(c.enter, time.Now().Add(-c.ago))
		if got := d.startedSession(sid(c.made), c.prompt, fgs); got != c.want {
			t.Errorf("%s went to %q, want %q", c.name, got, c.want)
		}
	}
	enter("", time.Time{})
	if got := send(311, sid(made), w("a"), true); got != "b" || session("b") != sid(made) {
		t.Errorf("b's first session, with two Codex panes in the folder, went to %q", got)
	}
	if got := uuidTime("new"); !got.IsZero() {
		t.Errorf("uuidTime of no UUID = %v", got)
	}
	if got := send(611, sid(made), w("a"), true); got != "b" {
		t.Errorf("a hook from the app-server whose TUI exited went to %q", got)
	}
	for _, pid := range []int{721, 723, 821} {
		if got := send(pid, sid(made), w("a"), true); got != "b" {
			t.Errorf("hook %d from a Codex 0.173 updater's app-server went to %q", pid, got)
		}
	}
	d.mu.Lock()
	d.st.Chats = append(d.st.Chats, model.Chat{ID: "chat", WorkspaceID: "w", Provider: model.ProviderCodex})
	d.mu.Unlock()
	if _, server, nested := d.codexRoute(proto.AgentEvent{Pane: "chat", Provider: model.ProviderCodex}, 611); server || nested {
		t.Error("a chat's own app-server hook was routed")
	}
	for _, pid := range []int{322, 621, 732} {
		if _, server, nested := d.codexRoute(proto.AgentEvent{Pane: "a", Provider: model.ProviderCodex}, pid); server || !nested {
			t.Errorf("hook %d of a Codex the app-server runs: server %v, nested %v", pid, server, nested)
		}
	}
}
