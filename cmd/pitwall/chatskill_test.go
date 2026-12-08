//go:build !nogui

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
	"github.com/quanticstudios/pitwall/internal/vt"
)

type recordPane struct {
	mu     sync.Mutex
	writes []string
	cwd    string
	dirty  chan struct{}
	done   chan struct{}
}

func newRecordPane(cwd string) *recordPane {
	return &recordPane{cwd: cwd, dirty: make(chan struct{}), done: make(chan struct{})}
}

func (p *recordPane) Write(b []byte) (int, error) {
	p.mu.Lock()
	p.writes = append(p.writes, string(b))
	p.mu.Unlock()
	return len(b), nil
}

func (p *recordPane) Resize(int, int) error { return nil }
func (p *recordPane) Snapshot() vt.Grid {
	const cols, rows = 80, 6
	cells := make([]vt.Cell, cols*rows)
	put := func(y int, s string) {
		for x, r := range []rune(s) {
			if x < cols {
				cells[y*cols+x] = vt.Cell{Content: string(r), Width: 1}
			}
		}
	}
	put(2, strings.Repeat("─", cols))
	put(3, "❯ ")
	put(4, strings.Repeat("─", cols))
	return vt.Grid{Cols: cols, Rows: rows, Cells: cells}
}
func (p *recordPane) SnapshotAt(int) vt.Grid { return p.Snapshot() }
func (p *recordPane) ScrollbackLen() int     { return 0 }
func (p *recordPane) Modes() vt.Modes        { return vt.Modes{BracketedPaste: true} }
func (p *recordPane) Dirty() <-chan struct{} { return p.dirty }
func (p *recordPane) Done() <-chan struct{}  { return p.done }
func (p *recordPane) ExitCode() int          { return 0 }
func (p *recordPane) Cwd() string            { return p.cwd }
func (p *recordPane) Close() error           { return nil }

func (p *recordPane) takeWrites() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := append([]string(nil), p.writes...)
	p.writes = nil
	return out
}

// TestComposerMultiSkillSend drives the chat composer's send path with 2+
// skills picked from the / menu, forwards each emitted proto.ChatSend to a
// real daemon pane chat, and checks that every message is sent once, verbatim
// as written, and typed into the pane as a single prompt.
func TestComposerMultiSkillSend(t *testing.T) {
	dir := t.TempDir()
	claudeLog := filepath.Join(dir, "s.jsonl")
	if err := os.WriteFile(claudeLog, []byte(`{"type":"user","uuid":"p1","timestamp":"2026-12-08T10:00:00Z","message":{"role":"user","content":"hi"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var rp *recordPane
	o := daemonOptions()
	o.DevProxy.Enabled = false
	o.UpdateScreenPatterns = nil
	o.StartPane = func(cfg pane.Config) (daemon.Pane, error) {
		mu.Lock()
		defer mu.Unlock()
		rp = newRecordPane(cfg.Cwd)
		return rp, nil
	}
	o.Load = func() (model.State, error) { return model.State{}, nil }
	o.Save = func(model.State) error { return nil }
	d, err := daemon.NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "d.sock")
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

	nc, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	// A missed state fails the test instead of hanging the package.
	if err := nc.SetDeadline(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	conn := proto.NewConn(nc)
	if err := conn.Send(proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	var paneID string
	for paneID == "" {
		m, err := conn.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if st, ok := m.(proto.StateMsg); ok && len(st.State.Panes) > 0 {
			paneID = st.State.Panes[0].ID
		}
	}
	// why: json.Marshal keeps the native path (backslashes on Windows) so the
	// daemon's pane Transcript compares equal to claudeLog below.
	logJSON, err := json.Marshal(claudeLog)
	if err != nil {
		t.Fatal(err)
	}
	hookPayload := []byte(`{"hook_event_name":"Stop","session_id":"s1","transcript_path":` + string(logJSON) + `}`)
	if err := conn.Send(proto.AgentEvent{Pane: paneID, Provider: model.ProviderClaude, Payload: hookPayload}); err != nil {
		t.Fatal(err)
	}
	// Wait until the daemon registers the pane's Claude provider and completed state.
	for {
		m, err := conn.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if st, ok := m.(proto.StateMsg); ok {
			ready := false
			for _, p := range st.State.Panes {
				if p.ID == paneID && p.Provider == model.ProviderClaude && p.Transcript == claudeLog {
					ready = true
				}
			}
			if ready {
				break
			}
		}
	}

	cmds := []session.Command{
		{Name: "ux-ui:ux-ui", Description: "Design UI", Source: "user"},
		{Name: "generate-html", Description: "Generate HTML", Source: "user"},
		{Name: "fleet", Description: "Run a fleet", Source: "user"},
	}

	th := theme.Dark()
	drive := func(setup func(typ func(string), press func(key.Name))) (string, []any) {
		t.Helper()
		var c chatin.Composer
		var r input.Router
		var ops op.Ops
		snap := session.Snapshot{
			SessionID:    paneID,
			PaneID:       paneID,
			Provider:     model.ProviderClaude,
			SessionState: session.StateReady,
			Commands:     cmds,
		}
		frame := func() []any {
			ops.Reset()
			gtx := layout.Context{
				Ops:         &ops,
				Source:      r.Source(),
				Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(image.Pt(700, 400)),
				Now:         time.Unix(1e9, 0),
			}
			gtx.Constraints.Min.Y = 0
			c.Layout(gtx, th, chatin.Env{Chat: paneID, Snap: &snap, Width: 640, Focus: true, Commands: true})
			r.Frame(&ops)
			return c.Messages()
		}
		frame()
		frame()
		typ := func(s string) {
			c.SetText(c.Text() + s)
			frame()
		}
		press := func(n key.Name) {
			r.Queue(key.Event{Name: n, State: key.Press})
			frame()
		}
		setup(typ, press)
		written := c.Text()
		r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
		msgs := frame()
		msgs = append(msgs, frame()...)
		return written, msgs
	}

	cases := []struct {
		name  string
		setup func(typ func(string), press func(key.Name))
		want  string
	}{
		{
			name: "two mid-text skills picked from menu",
			setup: func(typ func(string), press func(key.Name)) {
				typ("ok, /ux-ui")
				press(key.NameTab)
				typ("/generate")
				press(key.NameTab)
				typ("lets create view")
			},
			want: "ok, /ux-ui:ux-ui /generate-html lets create view",
		},
		{
			name: "leading skill plus two mid-text skills",
			setup: func(typ func(string), press func(key.Name)) {
				typ("/ux-ui")
				press(key.NameTab)
				typ("ok, /ux-ui")
				press(key.NameTab)
				typ("/generate")
				press(key.NameTab)
				typ("lets create view")
			},
			want: "/ux-ui:ux-ui ok, /ux-ui:ux-ui /generate-html lets create view",
		},
		{
			name: "three skills in a row",
			setup: func(typ func(string), press func(key.Name)) {
				typ("/ux-ui")
				press(key.NameTab)
				typ("/generate")
				press(key.NameTab)
				typ("/fl")
				press(key.NameTab)
				typ("go")
			},
			want: "/ux-ui:ux-ui /generate-html /fleet go",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			written, msgs := drive(tc.setup)
			if written != tc.want {
				t.Fatalf("composer draft = %q, want %q", written, tc.want)
			}
			var sends []proto.ChatSend
			for _, m := range msgs {
				if s, ok := m.(proto.ChatSend); ok {
					sends = append(sends, s)
				}
			}
			if len(sends) != 1 {
				t.Fatalf("emitted %d ChatSend messages, want 1: %+v", len(sends), sends)
			}
			if sends[0].Text != tc.want {
				t.Fatalf("ChatSend.Text = %q, want exact draft %q", sends[0].Text, tc.want)
			}

			rp.takeWrites()
			if err := conn.Send(sends[0]); err != nil {
				t.Fatal(err)
			}
			// Wait for ChatResult.
			for {
				m, err := conn.Recv()
				if err != nil {
					t.Fatal(err)
				}
				if res, ok := m.(proto.ChatResult); ok {
					if res.Code != "" {
						t.Fatalf("ChatResult error: %+v", res)
					}
					break
				}
			}
			// Wait for the pane to receive the prompt + Enter, then check no second prompt follows.
			deadline := time.Now().Add(5 * time.Second)
			var all bytes.Buffer
			for time.Now().Before(deadline) {
				for _, w := range rp.takeWrites() {
					all.WriteString(w)
				}
				if strings.Contains(all.String(), "\r") {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			// Brief settle to catch any accidental second submission.
			time.Sleep(100 * time.Millisecond)
			for _, w := range rp.takeWrites() {
				all.WriteString(w)
			}
			got := all.String()
			if enters := strings.Count(got, "\r"); enters != 1 {
				t.Fatalf("pane got %d Enter submissions, want 1; raw=%q", enters, got)
			}
			wantPaste := "\x1b[200~" + tc.want + "\x1b[201~"
			if !strings.Contains(got, wantPaste) {
				t.Fatalf("pane got %q, want bracketed paste %q", got, wantPaste)
			}
		})
	}
}

// TestLiveClaudeMultiSkill runs an end-to-end check against a real temporary
// pitwall daemon and a real Claude Code process: drives chatin.Composer with
// two picked mid-text skills, sends the emitted proto.ChatSend to the live
// daemon's Claude Code pane, and verifies the Claude Code terminal shows
// exactly one prompt with the exact text as written.
// Set PITWALL_LIVE_CLAUDE_SKILL=1 to run.
func TestLiveClaudeMultiSkill(t *testing.T) {
	if os.Getenv("PITWALL_LIVE_CLAUDE_SKILL") == "" {
		t.Skip("PITWALL_LIVE_CLAUDE_SKILL is not set")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude not on PATH")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(cwd, "..", ".."))

	// Short temp dir so the Unix socket path fits under Linux's 108-byte limit.
	tmp, err := os.MkdirTemp("/tmp", "pw3751live-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	for _, sub := range []string{"run", "state", "cfg", "data"} {
		if err := os.MkdirAll(filepath.Join(tmp, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	bin := filepath.Join(tmp, "pitwall")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	liveHome := os.Getenv("PITWALL_LIVE_HOME")
	baseEnv := func() []string {
		var out []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "PITWALL_SOCKET=") || strings.HasPrefix(kv, "PITWALL_PANE=") ||
				strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") || strings.HasPrefix(kv, "XDG_STATE_HOME=") ||
				strings.HasPrefix(kv, "XDG_CONFIG_HOME=") || strings.HasPrefix(kv, "XDG_DATA_HOME=") ||
				strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") ||
				(liveHome != "" && strings.HasPrefix(kv, "HOME=")) {
				continue
			}
			out = append(out, kv)
		}
		if liveHome != "" {
			out = append(out, "HOME="+liveHome)
		}
		return append(out,
			"XDG_RUNTIME_DIR="+filepath.Join(tmp, "run"),
			"XDG_STATE_HOME="+filepath.Join(tmp, "state"),
			"XDG_CONFIG_HOME="+filepath.Join(tmp, "cfg"),
			"XDG_DATA_HOME="+filepath.Join(tmp, "data"),
		)
	}()

	dcmd := exec.Command(bin, "daemon")
	dcmd.Env = baseEnv
	var dlog bytes.Buffer
	dcmd.Stdout, dcmd.Stderr = &dlog, &dlog
	if err := dcmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = dcmd.Process.Kill()
		_ = dcmd.Wait()
	})

	runPW := func(args ...string) string {
		t.Helper()
		c := exec.Command(bin, args...)
		c.Env = baseEnv
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("pitwall %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	sock := filepath.Join(tmp, "run", "pitwall", "pitwall.sock")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	runPW("session", "new", "live")
	tab := runPW("new", "-n", "claude-live", repoRoot, "--", "claude", "--model", "haiku")

	// Connect over the temp daemon socket to get the pane ID and send via ChatSend.
	nc, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	conn := proto.NewConn(nc)
	if err := conn.Send(proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: repoRoot}); err != nil {
		t.Fatal(err)
	}
	var paneID string
	for paneID == "" {
		m, err := conn.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if st, ok := m.(proto.StateMsg); ok {
			for _, p := range st.State.Panes {
				if p.Provider == model.ProviderClaude {
					paneID = p.ID
					break
				}
			}
		}
	}

	// Wait for Claude Code's main input box to be ready (dismissing any startup
	// external-imports prompt with Esc without changing user settings).
	readyAt := time.Now().Add(30 * time.Second)
	for time.Now().Before(readyAt) {
		c := exec.Command(bin, "read", tab, "--screen")
		c.Env = baseEnv
		out, err := c.Output()
		scr := string(out)
		if err == nil && strings.Contains(scr, "Allow external") {
			_ = conn.Send(proto.Input{Pane: paneID, Data: []byte{0x1b}})
			time.Sleep(500 * time.Millisecond)
			continue
		}
		if err == nil && strings.Contains(scr, "❯") && strings.Contains(scr, "Haiku") && !strings.Contains(scr, "Allow external") && !strings.Contains(scr, "Yes, I trust") {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}

	// Drive chatin.Composer with two picked mid-text skills.
	var cmp chatin.Composer
	var router input.Router
	var ops op.Ops
	snap := session.Snapshot{
		SessionID:    paneID,
		PaneID:       paneID,
		Provider:     model.ProviderClaude,
		SessionState: session.StateReady,
		Commands: []session.Command{
			{Name: "caveman", Description: "Terse mode", Source: "user"},
			{Name: "tdd", Description: "TDD", Source: "user"},
		},
	}
	th := theme.Dark()
	frame := func() []any {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      router.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(700, 400)),
			Now:         time.Unix(1e9, 0),
		}
		gtx.Constraints.Min.Y = 0
		cmp.Layout(gtx, th, chatin.Env{Chat: paneID, Snap: &snap, Width: 640, Focus: true, Commands: true})
		router.Frame(&ops)
		return cmp.Messages()
	}
	frame()
	frame()
	typ := func(s string) { cmp.SetText(cmp.Text() + s); frame() }
	press := func(k key.Name) { router.Queue(key.Event{Name: k, State: key.Press}); frame() }
	typ("ok, /cav")
	press(key.NameTab)
	typ("/td")
	press(key.NameTab)
	typ("just reply OK")
	want := "ok, /caveman /tdd just reply OK"
	if got := cmp.Text(); got != want {
		t.Fatalf("composer text = %q, want %q", got, want)
	}
	router.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	msgs := append(frame(), frame()...)
	var sends []proto.ChatSend
	for _, m := range msgs {
		if s, ok := m.(proto.ChatSend); ok {
			sends = append(sends, s)
		}
	}
	if len(sends) != 1 || sends[0].Text != want {
		t.Fatalf("sends = %+v, want 1 with %q", sends, want)
	}
	if err := conn.Send(sends[0]); err != nil {
		t.Fatal(err)
	}

	// Wait for Claude Code to answer and finish its turn.
	waitDone := time.Now().Add(45 * time.Second)
	var screen string
	for time.Now().Before(waitDone) {
		screen = runPW("read", tab, "--screen")
		if strings.Contains(screen, "●") && strings.Contains(screen, "done ") {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("Claude Code terminal screen:\n%s", screen)

	// Count non-empty prompt lines (❯ followed by prompt text, excluding the empty input box).
	var prompts []string
	for _, line := range strings.Split(screen, "\n") {
		tr := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(tr, "❯"); ok {
			rest = strings.TrimSpace(strings.ReplaceAll(rest, "\u00a0", " "))
			if rest != "" && !strings.HasPrefix(rest, "Try \"") {
				prompts = append(prompts, rest)
			}
		}
	}
	if len(prompts) != 1 || prompts[0] != want {
		t.Fatalf("terminal prompts = %q, want exactly 1 prompt %q", prompts, want)
	}
}
