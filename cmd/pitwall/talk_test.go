//go:build unix

package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

// fakeClaude is an agent that reports through pitwall's hook as Claude
// Code does: idle at start, then for each line typed a turn that ends with
// a reply, or that asks permission for a line starting "block".
const fakeClaude = `#!/bin/sh
hook() { printf '%s' "$1" | PITWALL_TEST_MAIN=1 "$PITWALL_TEST_EXE" hook claude; }
hook '{"hook_event_name":"SessionStart","session_id":"s1"}'
while IFS= read -r line; do
	hook '{"hook_event_name":"UserPromptSubmit","session_id":"s1","prompt":"go"}'
	case $line in
	block*) hook '{"hook_event_name":"PermissionRequest","session_id":"s1","tool_name":"Bash","tool_input":{"description":"Run make"}}' ;;
	*) hook "{\"hook_event_name\":\"Stop\",\"session_id\":\"s1\",\"last_assistant_message\":\"critique of: $line\"}" ;;
	esac
done
`

// talkDaemon serves a real daemon in temp dirs, with fake Claude at
// <bin>/claude, and returns bin and run, which runs pitwall and checks
// its exit code and that its output has wantOut, and returns its stderr.
func talkDaemon(t *testing.T) (bin string, run func(wantCode int, wantOut string, args ...string) string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	setHome(t, home)
	for _, k := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(k, t.TempDir())
	}
	sock := sockPath(t, "d.sock")
	t.Setenv("PITWALL_SOCKET", sock)
	t.Setenv("PITWALL_PANE", "")
	t.Setenv("PITWALL_TEST_EXE", exe)
	bin = filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(bin, "claude")
	if err := os.WriteFile(claude, []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}

	d, err := daemon.New()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- d.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})

	return bin, func(wantCode int, wantOut string, args ...string) string {
		t.Helper()
		code, out, stderr := cliOutput(args...)
		if code != wantCode || !strings.Contains(out, wantOut) {
			t.Fatalf("pitwall %s: %d %q %q; want %d and %q", strings.Join(args, " "), code, out, stderr, wantCode, wantOut)
		}
		return stderr
	}
}

// TestAgentTalk drives a real daemon the way one agent talks to another:
// split a fake Claude into a tab, prompt it and wait for its reply, read
// it again, and stop at a permission prompt.
func TestAgentTalk(t *testing.T) {
	bin, run := talkDaemon(t)
	claude := filepath.Join(bin, "claude")
	run(0, "#1\n", "new", "-n", "lead", "--", "sh")
	run(0, "#1.2\n", "split", "lead", "--", claude)
	run(0, "critique of: review plan.md\n", "prompt", "#1.2", "--wait", "--timeout", "30s", "--", "review", "plan.md")
	run(0, "critique of: review plan.md\n", "read", "lead.2")
	run(0, `"pane_list":[{"n":1,`, "ls", "--json")
	if stderr := run(1, "", "read", "1.1"); !strings.Contains(stderr, "no reply") {
		t.Fatalf("read of a shell: %q", stderr)
	}

	// prompt waits for the turn it typed, here into a permission prompt,
	// and never types into one.
	run(2, "blocked: Bash\nRun make\n", "prompt", "1.2", "--wait", "--timeout", "30s", "block please")
	run(2, "blocked: Bash\nRun make\n", "prompt", "1.2", "--", "anything")
	run(0, "block please", "read", "1.2", "--screen") // the terminal echoes what was typed

	// A Codex sends its first hook with its first prompt, so pitwall types
	// into one it saw start; this one never reports a turn.
	codex := filepath.Join(bin, "codex")
	if err := os.WriteFile(codex, []byte("#!/bin/sh\nwhile read -r line; do :; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := startWait
	startWait = 500 * time.Millisecond
	defer func() { startWait = old }()
	run(0, "#1.3\n", "split", "--down", "lead", "--", codex)
	if stderr := run(1, "", "prompt", "1.3", "--wait", "--timeout", "30s", "hello"); !strings.Contains(stderr, "did not start a turn") {
		t.Fatalf("prompt into a silent codex: %q", stderr)
	}

	t.Setenv("PITWALL_PANE", paneID(t, "1.2"))
	if stderr := run(1, "", "prompt", "1.2", "--", "hi"); !strings.Contains(stderr, "this pane") {
		t.Fatalf("prompt into its own pane: %q", stderr)
	}
}

// fakePeer is a fake Claude that talks with send: on "start" it sends
// ping to its argument's address, and it answers a message ending in ping
// with pong to the address in its header. Each turn's reply is the line
// it got, without quotes.
const fakePeer = `#!/bin/sh
pw() { PITWALL_TEST_MAIN=1 "$PITWALL_TEST_EXE" "$@"; }
hook() { printf '%s' "$1" | pw hook claude; }
hook '{"hook_event_name":"SessionStart","session_id":"p"}'
while IFS= read -r line; do
	hook '{"hook_event_name":"UserPromptSubmit","session_id":"p","prompt":"go"}'
	case $line in
	start) pw send "$1" -- ping ;;
	*ping) to=${line#*reply with: pitwall send }; pw send "${to%% *}" -- pong ;;
	esac
	line=$(printf '%s' "$line" | tr -d '"\\')
	hook "{\"hook_event_name\":\"Stop\",\"session_id\":\"p\",\"last_assistant_message\":\"got: $line\"}"
done
`

// TestAgentSend has two fake agents message each other while both run a
// turn: neither waits on the other, and each reply reaches its sender
// once that sender's turn ends.
func TestAgentSend(t *testing.T) {
	bin, run := talkDaemon(t)
	peer := filepath.Join(bin, "peer")
	if err := os.WriteFile(peer, []byte(fakePeer), 0o755); err != nil {
		t.Fatal(err)
	}
	run(0, "#1\n", "new", "-n", "lead", "--", "sh")
	run(0, "#1.2\n", "split", "lead", "--", peer)
	b := paneID(t, "1.2")
	run(0, "#1.3\n", "split", "lead", "--", peer, "@"+b)
	a := paneID(t, "1.3")
	run(0, "idle\n", "wait", "1.2", "--until", "idle", "--timeout", "10s")
	run(0, "idle\n", "wait", "1.3", "--until", "idle", "--timeout", "10s")
	t.Setenv("PITWALL_PANE", b)
	run(0, "got: start\n", "prompt", "@"+a, "--wait", "--timeout", "10s", "--", "start")
	t.Setenv("PITWALL_PANE", "")
	path := filepath.Join(filepath.Dir(store.Path()), "fleet-messages.jsonl")
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		got, err := logs.ReadJSONL(path, func(m model.FleetMessage) bool {
			return m.Kind == model.FleetPrompt && m.State == model.FleetDelivered
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 1 {
			if m := got[0]; m.From.Pane != b || m.To.Pane != a || m.Excerpt != "start" {
				t.Fatalf("prompt journal = %+v", m)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatalf("delivered prompt journal = %+v", got)
		}
	}

	// A's ping reached B, and B's pong came back to A as A's next prompt.
	want := map[string]string{
		b: "got: [pitwall: message from claude in #1.3; reply with: pitwall send @" + a + " ...] ping",
		a: "got: [pitwall: message from claude in #1.2; reply with: pitwall send @" + b + " ...] pong",
	}
	for pane, reply := range want {
		for start := time.Now(); ; time.Sleep(50 * time.Millisecond) {
			code, out, _ := cliOutput("read", "@"+pane)
			if code == 0 && strings.TrimSpace(out) == reply {
				break
			}
			if time.Since(start) > 15*time.Second {
				t.Fatalf("read @%s: %d %q, want %q", pane, code, out, reply)
			}
		}
	}

	// A message to an agent waiting on the user stays queued; a send from
	// a script needs no pane, and one to its own pane is refused.
	run(0, "#1.4\n", "split", "lead", "--", filepath.Join(bin, "claude"))
	run(0, "idle\n", "wait", "1.4", "--until", "idle", "--timeout", "10s")
	run(2, "blocked: Bash\nRun make\n", "prompt", "1.4", "--wait", "--timeout", "10s", "block please")
	run(0, "", "send", "1.4", "later")
	run(0, `"queued":1,`, "ls", "--json")
	t.Setenv("PITWALL_PANE", a)
	if stderr := run(1, "", "send", "@"+a, "hi"); !strings.Contains(stderr, "this pane") {
		t.Fatalf("send to its own pane: %q", stderr)
	}
	if stderr := run(1, "", "send", "@gone", "hi"); !strings.Contains(stderr, "no pane @gone") {
		t.Fatalf("send to a closed pane: %q", stderr)
	}
}

// paneID is the id of the pane at addr, from pitwall ls --json.
func paneID(t *testing.T, addr string) string {
	t.Helper()
	conn, err := dialCLI()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	state, err := syncCLI(conn)
	if err != nil {
		t.Fatal(err)
	}
	s, err := currentSession(state, "")
	if err != nil {
		t.Fatal(err)
	}
	_, p, err := resolvePane(state, s.ID, addr)
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

// fakeReviewer stands in for Codex in a second opinion: it reports one
// turn as soon as it starts, whose reply names the flags it got.
const fakeReviewer = `#!/bin/sh
hook() { printf '%s' "$1" | PITWALL_TEST_MAIN=1 "$PITWALL_TEST_EXE" hook claude; }
hook '{"hook_event_name":"UserPromptSubmit","session_id":"r","prompt":"go"}'
hook "{\"hook_event_name\":\"Stop\",\"session_id\":\"r\",\"last_assistant_message\":\"No findings with $1 $2.\"}"
while IFS= read -r line; do :; done
`

// TestReview asks a fake Codex for a second opinion on a fake Claude's
// branch, and its reply reaches the Claude as a message.
func TestReview(t *testing.T) {
	bin, run := talkDaemon(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for name, script := range map[string]string{"peer": fakePeer, "codex": fakeReviewer} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run(0, "#1\n", "new", "-n", "lead", repo, "--", filepath.Join(bin, "peer"))
	run(0, "idle\n", "wait", "1.1", "--until", "idle", "--timeout", "10s")
	if stderr := run(1, "", "review", "lead", "--agent", "gemini"); !strings.Contains(stderr, "pick claude or codex") {
		t.Fatalf("review by gemini: %q", stderr)
	}
	// The daemon reads the tab's branch in the background.
	for start := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		code, out, stderr := cliOutput("review", "lead", "--agent", "codex")
		if code == 0 && out == "#1.2\n" {
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatalf("review: %d %q %q", code, out, stderr)
		}
	}
	want := "got: [pitwall: message from claude in #1.2; reply with: pitwall send @" + paneID(t, "1.2") + " ...] Another agent reviewed your changes."
	for start := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		code, out, _ := cliOutput("read", "1.1")
		if code == 0 && strings.HasPrefix(out, want) && strings.Contains(out, "No findings with -s read-only.") {
			break
		}
		if time.Since(start) > 15*time.Second {
			t.Fatalf("read 1.1: %d %q, want %q ... No findings with -s read-only.", code, out, want)
		}
	}
}

// The same CLI addresses the reply by stable id after the tab disappears.
func TestReadClosedWorker(t *testing.T) {
	bin, run := talkDaemon(t)
	run(0, "", "session", "new", "work", "-d")
	lead := paneID(t, "1")
	t.Setenv("PITWALL_PANE", lead)
	run(0, "#2", "new", "-n", "worker", "--", filepath.Join(bin, "claude"))
	worker := paneID(t, "worker")
	run(0, "idle", "wait", "worker", "--until", "idle", "--timeout", "30s")
	run(0, "critique of: task", "prompt", "worker", "--wait", "--timeout", "30s", "--", "task")
	run(0, "", "kill", "-f", "worker")
	run(0, "critique of: task", "read", "@"+worker)
	run(0, "worker done", "wait", "--children", "--until", "done", "--timeout", "2s")
}

// A quick split's pane can open and close between the daemon's coalesced
// states; watchNewPane still names it from its PaneExited, skipping exits
// of panes that were there before.
func TestWatchNewPaneFromExit(t *testing.T) {
	before := cliState()
	before.Workspaces[0].ActiveTab = "ta"
	before.Workspaces[0].Tabs[0].Layout = layout.Leaf("pa")
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	watch := &watcher{cliConn: &cliConn{Conn: proto.NewConn(b), socket: b}, exits: map[string]int{}}
	go func() {
		d := proto.NewConn(a)
		d.Send(proto.StateMsg{State: before, Level: proto.Level})
		d.Send(proto.PaneExited{Pane: "pb", ExitCode: 3})
		d.Send(proto.PaneExited{Pane: "quick", ExitCode: 9})
	}()
	tabIdx, paneIdx, p, err := watchNewPane(watch, before, before.Workspaces[0])
	if err != nil || tabIdx != 1 || paneIdx != 2 || p.ID != "quick" || !p.Exited || p.ExitCode != 9 {
		t.Fatalf("watchNewPane = %d %d %+v %v, want #1.2 quick exited 9", tabIdx, paneIdx, p, err)
	}
	if code, ok := watch.exitOf(before, "quick"); !ok || code != 9 {
		t.Fatalf("exitOf(quick) = %d %v, want 9", code, ok)
	}
}

// fakeBgClaude is a fake Claude whose "bg" turn ends with a Stop hook that
// keeps a background shell running (Working + Background).
const fakeBgClaude = `#!/bin/sh
hook() { printf '%s' "$1" | PITWALL_TEST_MAIN=1 "$PITWALL_TEST_EXE" hook claude; }
hook '{"hook_event_name":"SessionStart","session_id":"bg1"}'
while IFS= read -r line; do
	hook '{"hook_event_name":"UserPromptSubmit","session_id":"bg1","prompt":"go"}'
	case $line in
	bg*) hook '{"hook_event_name":"Stop","session_id":"bg1","background_tasks":[{"type":"shell","status":"running"}],"last_assistant_message":"waiting in bg"}' ;;
	block*) hook '{"hook_event_name":"PermissionRequest","session_id":"bg1","tool_name":"Bash","tool_input":{"description":"Run make"}}' ;;
	slow*) sleep 0.4; hook '{"hook_event_name":"Stop","session_id":"bg1","last_assistant_message":"finished slow"}' ;;
	*) hook "{\"hook_event_name\":\"Stop\",\"session_id\":\"bg1\",\"last_assistant_message\":\"reply: $line\"}" ;;
	esac
done
`

// TestSendCLIStatusWaitAndBackground tests the full CLI send path: stderr
// reports delivery or queue reason, --wait[=dur] waits or exits 124 on
// timeout, unset PITWALL_PANE names the resolved session, and both send and
// prompt work on a Working+Background agent.
func TestSendCLIStatusWaitAndBackground(t *testing.T) {
	bin, run := talkDaemon(t)
	bg := filepath.Join(bin, "bgclaude")
	if err := os.WriteFile(bg, []byte(fakeBgClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	run(0, "#1\n", "new", "-n", "orch", "--", bg)
	run(0, "idle\n", "wait", "1", "--until", "idle", "--timeout", "10s")
	orchID := paneID(t, "1")

	// Idle target: delivered immediately, reported on stderr with address,
	// title, stable id and session (since PITWALL_PANE is unset).
	stderr := run(0, "", "send", "#1", "--", "hello")
	for _, want := range []string{"delivered to #1", `"orch"`, "@" + orchID, "in session"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("idle send stderr = %q, want %q", stderr, want)
		}
	}
	// Let the delivered send's turn finish before the next prompt.
	run(0, "done\n", "wait", "1", "--until", "done", "--timeout", "10s")

	// Put orch into Working + Background: both send and prompt --wait succeed.
	run(0, "waiting in bg\n", "prompt", "#1", "--wait", "--timeout", "10s", "--", "bg start")
	stderr = run(0, "", "send", "#1", "--wait=5s", "--", "while bg")
	if !strings.Contains(stderr, "delivered to #1") {
		t.Fatalf("send to Working+Background stderr = %q", stderr)
	}
	run(0, "done\n", "wait", "1", "--until", "done", "--timeout", "10s")
	// Put orch back into Working + Background, then prompt --wait while Working+Background.
	run(0, "waiting in bg\n", "prompt", "#1", "--wait", "--timeout", "10s", "--", "bg again")
	run(0, "reply: ping bg\n", "prompt", "#1", "--wait", "--timeout", "10s", "--", "ping bg")

	// Blocked target: plain send returns 0 and names why it queued; --wait=dur
	// exits 124 naming why and saying the message stays queued.
	run(2, "blocked: Bash\nRun make\n", "prompt", "#1", "--wait", "--timeout", "10s", "--", "block me")
	stderr = run(0, "", "send", "#1", "--", "after block")
	for _, want := range []string{"queued for #1", "waits on the user", "it will be typed when that ends"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("blocked send stderr = %q, want %q", stderr, want)
		}
	}
	stderr = run(124, "", "send", "#1", "--wait=150ms", "--", "still blocked")
	for _, want := range []string{"timed out after 150ms", "still queued"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("wait timeout stderr = %q, want %q", stderr, want)
		}
	}

	// Second session with PITWALL_PANE unset: stderr explicitly calls out
	// multiple open sessions so the caller sees which session #1 resolved to.
	run(0, "", "session", "new", "second", "-d")
	run(0, "#2\n", "new", "-s", "second", "-n", "other", "--", bg)
	run(0, "idle\n", "wait", "-s", "second", "other", "--until", "idle", "--timeout", "10s")
	stderr = run(0, "", "send", "#2", "--", "hi second")
	if !strings.Contains(stderr, "in session second") || !strings.Contains(stderr, "2 sessions open") {
		t.Fatalf("multi-session unset PITWALL_PANE stderr = %q", stderr)
	}

	// Flag validation and --help.
	run(0, "usage: pitwall send", "send", "--help")
	if stderr := run(1, "", "send", "#1", "--timeout", "1s", "--", "x"); !strings.Contains(stderr, "--timeout requires --wait") {
		t.Fatalf("--timeout without --wait: %q", stderr)
	}
	if stderr := run(1, "", "send", "#1", "--wait=1s", "--timeout", "2s", "--", "x"); !strings.Contains(stderr, "not both") {
		t.Fatalf("both --wait=dur and --timeout: %q", stderr)
	}
}

// serveFakeSendDaemon starts a mock unix socket daemon that completes the
// initial Sync handshake and passes any proto.Send to onSend.
func serveFakeSendDaemon(t *testing.T, onSend func(c *proto.Conn, s proto.Send)) {
	t.Helper()
	sock := sockPath(t, "fake-send.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	t.Setenv("PITWALL_SOCKET", sock)
	t.Setenv("PITWALL_PANE", "")
	st := driveState(model.ProviderClaude, model.StateCompleted, false, 0).State
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				c := proto.NewConn(nc)
				if _, err := c.Recv(); err != nil {
					return
				}
				for {
					m, err := c.Recv()
					if err != nil {
						return
					}
					switch req := m.(type) {
					case proto.Sync:
						_ = c.Send(proto.StateMsg{State: st, Level: proto.Level})
					case proto.Send:
						onSend(c, req)
						return
					}
				}
			}(nc)
		}
	}()
}

// A "daemon restarting" SendResult on --wait exits with sendUnconfirmed (4),
// so callers know not to resend. EOF before any reply exits 1: the daemon may
// never have read the Send, so the caller must check or resend.
func TestSendEOFAndRestartUnconfirmed(t *testing.T) {
	t.Run("wait EOF before a reply exits 1", func(t *testing.T) {
		serveFakeSendDaemon(t, func(c *proto.Conn, _ proto.Send) {
			// Close immediately without replying (as Serve ctx cancel does).
			c.Close()
		})
		code, _, stderr := cliOutput("send", "#1", "--wait=5s", "--", "hello")
		if code != 1 || !strings.Contains(stderr, "may not have arrived") {
			t.Fatalf("wait EOF: code=%d stderr=%q; want code 1 saying it may not have arrived", code, stderr)
		}
	})

	t.Run("non-wait EOF before a reply exits 1", func(t *testing.T) {
		serveFakeSendDaemon(t, func(c *proto.Conn, _ proto.Send) {
			c.Close()
		})
		code, _, stderr := cliOutput("send", "#1", "--", "hello")
		if code != 1 || !strings.Contains(stderr, "may not have arrived") {
			t.Fatalf("non-wait EOF: code=%d stderr=%q; want code 1 saying it may not have arrived", code, stderr)
		}
	})

	t.Run("wait EOF after the daemon accepted exits 4", func(t *testing.T) {
		serveFakeSendDaemon(t, func(c *proto.Conn, s proto.Send) {
			_ = c.Send(proto.SendResult{Pane: s.Pane, Queued: true, Accepted: true})
			c.Close()
		})
		code, _, stderr := cliOutput("send", "#1", "--wait=5s", "--", "hello")
		if code != 4 || !strings.Contains(stderr, "unconfirmed") {
			t.Fatalf("wait EOF after accept: code=%d stderr=%q; want code 4 with unconfirmed", code, stderr)
		}
	})

	t.Run("wait SendResult daemon restarting exits 4", func(t *testing.T) {
		serveFakeSendDaemon(t, func(c *proto.Conn, s proto.Send) {
			_ = c.Send(proto.SendResult{Pane: s.Pane, Queued: true, Reason: "daemon restarting; message stays queued"})
		})
		code, _, stderr := cliOutput("send", "#1", "--wait=5s", "--", "hello")
		if code != 4 || !strings.Contains(stderr, "daemon restarting") || !strings.Contains(stderr, "unconfirmed") {
			t.Fatalf("wait daemon restarting: code=%d stderr=%q; want code 4 with daemon restarting/unconfirmed", code, stderr)
		}
	})

	t.Run("wait timeout while being typed reports being typed", func(t *testing.T) {
		serveFakeSendDaemon(t, func(c *proto.Conn, s proto.Send) {
			_ = c.Send(proto.SendResult{Pane: s.Pane, TimedOut: true, Reason: "being typed"})
		})
		code, _, stderr := cliOutput("send", "#1", "--wait=50ms", "--", "hello")
		if code != 124 || !strings.Contains(stderr, "being typed") || strings.Contains(stderr, "still queued") {
			t.Fatalf("wait mid-paste timeout: code=%d stderr=%q; want code 124 with being typed", code, stderr)
		}
	})

	t.Run("real daemon shutdown during send --wait exits 4 and persists mail", func(t *testing.T) {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		home := t.TempDir()
		setHome(t, home)
		stateDir := t.TempDir()
		t.Setenv("XDG_STATE_HOME", stateDir)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		sock := sockPath(t, "stop.sock")
		t.Setenv("PITWALL_SOCKET", sock)
		t.Setenv("PITWALL_PANE", "")
		t.Setenv("PITWALL_TEST_EXE", exe)
		bin := filepath.Join(home, "bin")
		if err := os.Mkdir(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		claude := filepath.Join(bin, "claude")
		if err := os.WriteFile(claude, []byte(fakeClaude), 0o755); err != nil {
			t.Fatal(err)
		}
		d, err := daemon.New()
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		served := make(chan error, 1)
		go func() { served <- d.Serve(ctx, ln) }()

		if code, _, stderr := cliOutput("new", "-n", "lead", "--", claude); code != 0 {
			cancel()
			<-served
			t.Fatalf("new: %d %q", code, stderr)
		}
		if code, _, stderr := cliOutput("wait", "1", "--until", "idle", "--timeout", "10s"); code != 0 {
			cancel()
			<-served
			t.Fatalf("wait idle: %d %q", code, stderr)
		}
		if code, _, stderr := cliOutput("prompt", "1", "--wait", "--timeout", "10s", "block please"); code != 2 {
			cancel()
			<-served
			t.Fatalf("prompt block: %d %q", code, stderr)
		}

		type res struct {
			code   int
			stderr string
		}
		done := make(chan res, 1)
		go func() {
			code, _, stderr := cliOutput("send", "1", "--wait=10s", "--", "survives real shutdown")
			done <- res{code, stderr}
		}()
		// Wait until the message is queued in the daemon before shutting down,
		// polling directly over proto.Dial so we never race cliOutput's global onHost.
		for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
			c, derr := proto.Dial(sock)
			if derr == nil {
				_ = c.Send(proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})
				_ = c.Send(proto.Sync{})
				msg, rerr := c.Recv()
				c.Close()
				if rerr == nil {
					if sm, ok := msg.(proto.StateMsg); ok {
						queued := 0
						for _, n := range sm.State.Queued {
							queued += n
						}
						if queued == 1 {
							break
						}
					}
				}
			}
			if time.Since(start) > 5*time.Second {
				cancel()
				<-served
				t.Fatal("send --wait was not queued in time")
			}
		}
		cancel()
		if err := <-served; err != nil {
			t.Fatal(err)
		}
		got := <-done
		if got.code != 4 || !strings.Contains(got.stderr, "unconfirmed") {
			t.Fatalf("send --wait across real daemon stop: code=%d stderr=%q; want code 4 with unconfirmed", got.code, got.stderr)
		}
		qData, err := os.ReadFile(filepath.Join(stateDir, "pitwall", "chat-queues.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(qData), "survives real shutdown") {
			t.Fatalf("chat-queues.json missing message after shutdown: %s", qData)
		}
	})
}
