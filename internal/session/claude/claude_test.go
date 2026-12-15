package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/testenv"
)

var update = flag.Bool("update", false, "rewrite testdata/*.events.jsonl from what the driver emits")

// testdata holds the spike's captures (ENG-2677): <name>.args, the command
// line; <name>.stdin.jsonl, what the probe wrote; <name>.stdout.jsonl,
// what Claude Code 2.1.314 printed. <name>.events.jsonl is what the driver
// emits when the fake replays it, with createdAt blank and the session id
// as SESSION.

// TestMain makes the test binary a fake claude when FAKE_CLAUDE is set,
// so no test starts a real one.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_CLAUDE") != "" {
		fakeClaude()
		return
	}
	testenv.Main(m)
}

// fakeClaude replays FAKE_CLAUDE (a stdout capture): it answers the
// driver's initialize with FAKE_CLAUDE_INIT, and each user line on
// stdin gets the capture's next lines, up to and including a result or a
// control_request, which waits for the next stdin line of any type. It
// logs its arguments and stdin to FAKE_CLAUDE_LOG. FAKE_CLAUDE_MODE crash
// exits 3 on the first user line; hang prints nothing and outlives stdin.
func fakeClaude() {
	logf, err := os.Create(os.Getenv("FAKE_CLAUDE_LOG"))
	if err != nil {
		os.Exit(2)
	}
	defer logf.Close()
	args, _ := json.Marshal(os.Args[1:])
	fmt.Fprintf(logf, "%s\n", args)

	capture, err := os.ReadFile(os.Getenv("FAKE_CLAUDE"))
	if err != nil {
		os.Exit(2)
	}
	out := bytes.SplitAfter(capture, []byte("\n"))
	// A new session prints the id it was given, as the real CLI does.
	if i := slices.Index(os.Args, "--session-id"); i > 0 {
		var first struct {
			SessionID string `json:"session_id"`
		}
		for _, l := range out {
			if json.Unmarshal(l, &first) == nil && first.SessionID != "" {
				break
			}
		}
		for j := range out {
			out[j] = bytes.ReplaceAll(out[j], []byte(first.SessionID), []byte(os.Args[i+1]))
		}
	}

	mode := os.Getenv("FAKE_CLAUDE_MODE")
	in := bufio.NewReader(os.Stdin)
	asked := false // the last line printed was a control_request
	for {
		l, err := in.ReadBytes('\n')
		if len(l) > 0 {
			logf.Write(l)
			var msg struct {
				Type    string
				Request struct{ Subtype string }
			}
			json.Unmarshal(l, &msg)
			if msg.Type == "control_request" && msg.Request.Subtype == "initialize" {
				// FAKE_CLAUDE_INIT is the answer's file; with none, the CLI's
				// answer is lost, as a CLI that predates initialize loses it.
				if b, err := os.ReadFile(os.Getenv("FAKE_CLAUDE_INIT")); err == nil {
					os.Stdout.Write(b)
				}
				continue
			}
			switch {
			case (msg.Type != "user" && !asked) || mode == "hang":
			case mode == "crash":
				fmt.Fprint(os.Stderr, "boom")
				os.Exit(3)
			default:
				asked = false
				for len(out) > 0 {
					o := out[0]
					out = out[1:]
					os.Stdout.Write(o)
					if json.Unmarshal(o, &msg) == nil && (msg.Type == "result" || msg.Type == "control_request") {
						asked = msg.Type == "control_request"
						break
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	if mode == "hang" {
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

// run is one driver over the fake replaying testdata/<name>, and what it
// emitted.
type run struct {
	t      *testing.T
	d      session.Driver
	log    string
	mu     sync.Mutex
	events []session.Event
	ch     chan session.Event
}

func start(t *testing.T, name, mode string, from session.Origin) *run {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	capture, err := filepath.Abs(filepath.Join("testdata", name+".stdout.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	r := &run{t: t, log: filepath.Join(t.TempDir(), "fake.log"), ch: make(chan session.Event, 10000)}
	if _, set := os.LookupEnv(CommandEnv); !set {
		t.Setenv(CommandEnv, self)
	}
	t.Setenv("FAKE_CLAUDE", capture)
	t.Setenv("FAKE_CLAUDE_LOG", r.log)
	t.Setenv("FAKE_CLAUDE_MODE", mode)
	t.Setenv("GORACE", "atexit_sleep_ms=0") // a -race fake would sleep 1 s on exit
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := session.Config{Cwd: cwd, Model: "claude-sonnet-5-5", Effort: "low"}
	r.d, err = Provider{}.Start(context.Background(), cfg, from, func(e session.Event) {
		r.mu.Lock()
		r.events = append(r.events, e)
		r.mu.Unlock()
		r.ch <- e
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.close(5 * time.Second) })
	return r
}

// waitFor returns the first event, from now on, that ok accepts.
func (r *run) waitFor(what string, ok func(session.Event) bool) session.Event {
	r.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e := <-r.ch:
			if ok(e) {
				return e
			}
		case <-timeout:
			r.t.Fatalf("no %s", what)
		}
	}
}

// turn sends m and waits for its turn to end.
func (r *run) turn(m session.Message) session.Event {
	r.t.Helper()
	id, err := r.d.Send(context.Background(), m)
	if err != nil {
		r.t.Fatal(err)
	}
	return r.waitFor("end of "+id, func(e session.Event) bool {
		return e.Type == session.EventTurnCompleted && e.TurnID == id
	})
}

func (r *run) close(d time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	r.d.Close(ctx)
}

func (r *run) emitted() []session.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

// stdin is what the driver wrote, one decoded line each, after the
// fake's argument line, less its initialize request.
func (r *run) stdin() (args []string, lines []map[string]any) {
	r.t.Helper()
	b, err := os.ReadFile(r.log)
	if err != nil {
		r.t.Fatal(err)
	}
	all := strings.Split(strings.TrimSpace(string(b)), "\n")
	json.Unmarshal([]byte(all[0]), &args)
	for _, l := range all[1:] {
		var v map[string]any
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			r.t.Fatalf("%s: %v", l, err)
		}
		if req, _ := v["request"].(map[string]any); v["type"] == "control_request" && req["subtype"] == "initialize" {
			continue
		}
		lines = append(lines, v)
	}
	return args, lines
}

// prompts are the user messages in testdata/<name>.stdin.jsonl, the
// spike's turns.
func prompts(t *testing.T, name string) (out []session.Message, lines []map[string]any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".stdin.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var in struct {
			Type    string
			Message struct{ Content json.RawMessage }
		}
		json.Unmarshal([]byte(l), &in)
		if in.Type != "user" {
			continue
		}
		var v map[string]any
		json.Unmarshal([]byte(l), &v)
		lines = append(lines, v)
		m := session.Message{ID: fmt.Sprintf("turn-%d", len(out)+1)}
		if json.Unmarshal(in.Message.Content, &m.Text) != nil {
			var blocks []struct {
				Type, Text string
				Source     struct {
					MediaType string `json:"media_type"`
					Data      string
				}
			}
			json.Unmarshal(in.Message.Content, &blocks)
			for _, bl := range blocks {
				if bl.Type == "text" {
					m.Text = bl.Text
				} else {
					data, _ := base64.StdEncoding.DecodeString(bl.Source.Data)
					m.Images = append(m.Images, session.Image{MimeType: bl.Source.MediaType, Data: data})
				}
			}
		}
		out = append(out, m)
	}
	return out, lines
}

// replay drives r through testdata/<name>.stdin.jsonl, what the spike
// wrote: a user line is a turn, sent once the one before ended; an answer
// goes to the request it names once the driver opened it; interrupts and
// settings go as they come.
func (r *run) replay(name string) {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".stdin.jsonl"))
	if err != nil {
		r.t.Fatal(err)
	}
	msgs, _ := prompts(r.t, name)
	ctx := context.Background()
	turn := ""
	end := func() {
		if turn != "" {
			r.waitFor("end of "+turn, func(e session.Event) bool {
				return e.Type == session.EventTurnCompleted && e.TurnID == turn
			})
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var l struct {
			Type    string
			Request struct {
				Subtype, Model, Mode string
				Settings             struct{ EffortLevel string }
			}
			Response struct {
				RequestID string `json:"request_id"`
				Response  struct {
					Behavior, Message string
					UpdatedInput      struct{ Answers map[string]string }
				}
			}
		}
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			r.t.Fatal(err)
		}
		switch req := l.Request; {
		case l.Type == "user":
			end()
			if turn, err = r.d.Send(ctx, msgs[0]); err != nil {
				r.t.Fatal(err)
			}
			msgs = msgs[1:]
		case l.Type == "control_response" && l.Response.Response.Behavior == "":
			// An answer to a hook_callback, which the driver refuses itself.
		case l.Type == "control_response":
			id, resp := l.Response.RequestID, l.Response.Response
			e := r.waitFor("request "+id, func(e session.Event) bool {
				return (e.Type == session.EventRequestOpened || e.Type == session.EventInputRequested) && e.RequestID == id
			})
			switch {
			case e.Type == session.EventInputRequested:
				answers := map[string][]string{}
				for q, a := range resp.UpdatedInput.Answers {
					answers[q] = []string{a}
				}
				err = r.d.Answer(ctx, id, answers)
			default:
				err = r.d.Approve(ctx, id, session.Decision{Allow: resp.Behavior == "allow", Reason: resp.Message})
			}
		case req.Subtype == "interrupt":
			err = r.d.Interrupt(ctx)
		case req.Subtype == "set_model", req.Subtype == "apply_flag_settings", req.Subtype == "set_permission_mode":
			err = r.d.Set(ctx, session.Settings{Model: req.Model, Effort: req.Settings.EffortLevel, Mode: req.Mode})
		}
		if err != nil {
			r.t.Fatalf("%s: %v", line, err)
		}
	}
	end()
}

// TestFixtures replays every capture as the spike drove it and checks the
// events against testdata/<name>.events.jsonl.
func TestFixtures(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	paths, _ := filepath.Glob("testdata/*.stdout.jsonl")
	if len(paths) == 0 {
		t.Fatal("no captures")
	}
	for _, p := range paths {
		name := strings.TrimSuffix(filepath.Base(p), ".stdout.jsonl")
		t.Run(name, func(t *testing.T) {
			r := start(t, name, "", session.Origin{})
			r.replay(name)
			r.close(5 * time.Second)
			events := r.emitted()
			id := events[1].ResumeID // Start's own session.resume-id
			var got bytes.Buffer
			for _, e := range events {
				e.CreatedAt = ""
				b, err := json.Marshal(e)
				if err != nil {
					t.Fatal(err)
				}
				got.Write(bytes.ReplaceAll(b, []byte(id), []byte("SESSION")))
				got.WriteByte('\n')
			}
			golden := filepath.Join("testdata", name+".events.jsonl")
			if *update {
				if err := os.WriteFile(golden, got.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Bytes(), want) {
				t.Errorf("events differ from %s (go test -run TestFixtures -update to rewrite it):\n%s", golden, got.Bytes())
			}
		})
	}
}

// TestMultiTurn: two turns share one process and one session id, the
// one the driver chose and passed as --session-id.
func TestMultiTurn(t *testing.T) {
	r := start(t, "resume-1-start", "", session.Origin{})
	msgs, _ := prompts(t, "resume-1-start")
	if len(msgs) != 2 {
		t.Fatalf("prompts = %d", len(msgs))
	}
	first, second := r.turn(msgs[0]), r.turn(msgs[1])
	if first.State != session.TurnCompleted || second.State != session.TurnCompleted {
		t.Errorf("turn states = %q, %q", first.State, second.State)
	}
	// The spike resumed at the first turn's last assistant message.
	if first.Point != "07a45f3e-76ca-4492-9149-41725037db79" {
		t.Errorf("first point = %q", first.Point)
	}
	r.close(5 * time.Second)

	args, _ := r.stdin()
	i := slices.Index(args, "--session-id")
	if i < 0 {
		t.Fatalf("args = %q", args)
	}
	var ids []string
	exits := 0
	for _, e := range r.emitted() {
		switch e.Type {
		case session.EventResumeID:
			ids = append(ids, e.ResumeID)
		case session.EventExited:
			exits++
		}
	}
	for _, id := range ids {
		if id != args[i+1] {
			t.Errorf("resume ids = %q, want all %q", ids, args[i+1])
		}
	}
	if exits != 1 {
		t.Errorf("session.exited %d times", exits)
	}
}

// TestFork: a fork reports the CLI's new session id with its version and
// capabilities, from system/init.
func TestFork(t *testing.T) {
	r := start(t, "resume-3-fork", "", session.Origin{Resume: "40ab806d-5ff7-459a-926e-a263e6c244e4", Fork: true})
	msgs, _ := prompts(t, "resume-3-fork")
	r.turn(msgs[0])
	r.close(5 * time.Second)
	var ids []session.Event
	for _, e := range r.emitted() {
		if e.Type == session.EventResumeID {
			ids = append(ids, e)
		}
	}
	if len(ids) != 1 || ids[0].ResumeID == "40ab806d-5ff7-459a-926e-a263e6c244e4" || ids[0].Version != "2.1.314" || len(ids[0].Capabilities) == 0 {
		t.Errorf("resume-id events = %+v", ids)
	}
	args, _ := r.stdin()
	if !slices.Contains(args, "--fork-session") || slices.Contains(args, "--session-id") {
		t.Errorf("args = %q", args)
	}
}

func TestArgs(t *testing.T) {
	base := "-p --input-format stream-json --output-format stream-json --verbose --include-partial-messages --permission-prompt-tool stdio "
	for _, c := range []struct {
		cfg  session.Config
		from session.Origin
		want string
	}{
		{session.Config{}, session.Origin{}, "--session-id ID"},
		{session.Config{Model: "claude-opus-5-5", Effort: "high", Mode: "plan"}, session.Origin{},
			"--session-id ID --model claude-opus-5-5 --effort high --permission-mode plan"},
		{session.Config{}, session.Origin{Resume: "R"}, "--resume R"},
		{session.Config{}, session.Origin{Resume: "R", At: "U", Fork: true}, "--resume R --resume-session-at U --fork-session"},
	} {
		if got := strings.Join(args(c.cfg, c.from, "ID"), " "); got != base+c.want {
			t.Errorf("args(%+v, %+v) = %q", c.cfg, c.from, got)
		}
	}
}

// TestStdin: the user line is the spike's, plus the uuid that names the
// turn; a control request the driver does not handle gets an error.
func TestStdin(t *testing.T) {
	r := start(t, "image", "", session.Origin{})
	msgs, want := prompts(t, "image")
	r.turn(msgs[0])
	r.close(5 * time.Second)
	_, lines := r.stdin()
	want[0]["uuid"] = "turn-1"
	if !reflect.DeepEqual(lines[0], want[0]) {
		t.Errorf("user line = %v\nwant %v", lines[0], want[0])
	}

	r = start(t, "hooks", "", session.Origin{})
	msgs, _ = prompts(t, "hooks")
	r.turn(msgs[0])
	r.close(5 * time.Second)
	_, lines = r.stdin()
	b, _ := json.Marshal(lines)
	if !strings.Contains(string(b), `"error":"pitwall does not handle hook_callback"`) {
		t.Errorf("no error answer to hook_callback in %s", b)
	}
}

// TestTurnTiming: a tool call's item starts at its tool_use and ends at
// its result, and streamed text is not repeated by the finished line.
func TestTurnTiming(t *testing.T) {
	r := start(t, "interrupt-partial", "", session.Origin{})
	msgs, _ := prompts(t, "interrupt-partial")
	if end := r.turn(msgs[0]); end.State != session.TurnInterrupted {
		t.Errorf("interrupted turn state = %q", end.State)
	}
	r.close(5 * time.Second)
	text := ""
	for _, e := range r.emitted() {
		if e.Kind == session.KindAssistantText {
			text += e.Text
		}
	}
	if !strings.HasSuffix(text, "\n96") || strings.Count(text, "\n13\n") != 1 {
		t.Errorf("assistant text = %q", text)
	}

	r = start(t, "permission-mcp", "", session.Origin{})
	msgs, _ = prompts(t, "permission-mcp")
	r.turn(msgs[0])
	r.close(5 * time.Second)
	var calls []session.Event
	for _, e := range r.emitted() {
		if e.Tool != nil && e.Tool.ToolName == "Write" {
			calls = append(calls, e)
		}
	}
	if len(calls) != 2 || calls[0].Tool.Status != "running" || calls[1].Tool.Status != "completed" ||
		calls[0].CreatedAt == "" || calls[1].CreatedAt < calls[0].CreatedAt || !strings.HasPrefix(calls[1].Tool.Output, "File created") {
		t.Errorf("Write call events = %+v", calls)
	}
}

// TestCrash: a CLI that exits on its own fails the turn with its exit code
// and stderr, and the driver refuses sends after.
func TestCrash(t *testing.T) {
	r := start(t, "basic", "crash", session.Origin{})
	if _, err := r.d.Send(context.Background(), session.Message{Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	e := r.waitFor("error", func(e session.Event) bool { return e.Type == session.EventError })
	if e.Message != "Claude exited (code 3)\nboom" {
		t.Errorf("error = %q", e.Message)
	}
	x := r.waitFor("exit", func(e session.Event) bool { return e.Type == session.EventExited })
	if x.ExitCode == nil || *x.ExitCode != 3 {
		t.Errorf("exit code = %v", x.ExitCode)
	}
	if _, err := r.d.Send(context.Background(), session.Message{Text: "again"}); !errors.Is(err, session.ErrClosed) {
		t.Errorf("send after exit: %v", err)
	}
}

// TestCloseKills: a CLI that ignores the closed stdin is killed when
// Close's context ends, and nothing is emitted after Close returns.
func TestCloseKills(t *testing.T) {
	r := start(t, "basic", "hang", session.Origin{})
	if _, err := r.d.Send(context.Background(), session.Message{Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.Send(context.Background(), session.Message{Text: "too soon"}); !errors.Is(err, session.ErrBusy) {
		t.Errorf("second send: %v", err)
	}
	began := time.Now()
	r.close(200 * time.Millisecond)
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("Close took %v", d)
	}
	events := r.emitted()
	last := events[len(events)-1]
	if last.Type != session.EventExited || (runtime.GOOS != "windows" && last.ExitCode != nil) {
		t.Errorf("last event = %+v", last)
	}
	for _, e := range events {
		if e.Type == session.EventError {
			t.Errorf("a closed process reported %q", e.Message)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(r.emitted()); n != len(events) {
		t.Errorf("%d events after Close", n-len(events))
	}
}

// TestPath: with no PITWALL_CLAUDE_COMMAND the driver runs claude from
// PATH.
func TestPath(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := "claude"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(dir, exe), os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	dst.Close()

	t.Setenv(CommandEnv, "")
	t.Setenv("PATH", dir)
	r := start(t, "basic", "", session.Origin{})
	msgs, _ := prompts(t, "basic")
	if end := r.turn(msgs[0]); end.State != session.TurnCompleted {
		t.Errorf("turn = %+v", end)
	}
}

// controls are the control lines the driver wrote, by type.
func (r *run) controls(typ string) []map[string]any {
	_, lines := r.stdin()
	var out []map[string]any
	for _, l := range lines {
		if l["type"] == typ {
			out = append(out, l)
		}
	}
	return out
}

func (r *run) opened(what session.EventType) session.Event {
	r.t.Helper()
	return r.waitFor(string(what), func(e session.Event) bool { return e.Type == what })
}

// TestApprove: allow sends the asked input back, allow for the session
// adds the ask's rules for this session only, and a deny's reason is the
// tool result the model reads.
func TestApprove(t *testing.T) {
	r := start(t, "permission-stdio", "", session.Origin{})
	msgs, _ := prompts(t, "permission-stdio")
	ctx := context.Background()
	r.d.Send(ctx, msgs[0])
	write := r.opened(session.EventRequestOpened)
	if err := r.d.Approve(ctx, write.RequestID, session.Decision{Allow: true, ForSession: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Approve(ctx, write.RequestID, session.Decision{Allow: true}); err == nil {
		t.Error("a second answer to the same ask was written")
	}
	r.waitFor("end of turn 1", func(e session.Event) bool { return e.Type == session.EventTurnCompleted })
	r.d.Send(ctx, msgs[1])
	bash := r.opened(session.EventRequestOpened)
	if err := r.d.Approve(ctx, bash.RequestID, session.Decision{Reason: "Not in this repo."}); err != nil {
		t.Fatal(err)
	}
	result := r.waitFor("Bash result", func(e session.Event) bool { return e.Tool != nil && e.Tool.Status == "failed" })
	r.close(5 * time.Second)

	got := r.controls("control_response")
	b, _ := json.Marshal(got)
	want := `[{"response":{"request_id":"f6dae1ab-669a-4298-abf4-5873df1eb723","response":{"behavior":"allow","updatedInput":{"content":"hello\n","file_path":"/tmp/stream-json-scratch/notes.txt"}},"subtype":"success"},"type":"control_response"},` +
		`{"response":{"request_id":"efc1a10c-5f16-42d1-a10a-e58b641367f4","response":{"behavior":"deny","message":"Not in this repo."},"subtype":"success"},"type":"control_response"}]`
	if string(b) != want {
		t.Errorf("answers = %s\nwant %s", b, want)
	}
	// The fake replays the spike's own deny message as the tool result.
	if result.Tool.Output != "The pitwall user denied this command." {
		t.Errorf("deny result = %q", result.Tool.Output)
	}

	// Allow for the session on the Bash ask, whose suggestions hold a rule.
	r = start(t, "permission-stdio", "", session.Origin{})
	r.d.Send(ctx, msgs[0])
	r.d.Approve(ctx, r.opened(session.EventRequestOpened).RequestID, session.Decision{})
	r.waitFor("end of turn 1", func(e session.Event) bool { return e.Type == session.EventTurnCompleted })
	r.d.Send(ctx, msgs[1])
	r.d.Approve(ctx, r.opened(session.EventRequestOpened).RequestID, session.Decision{Allow: true, ForSession: true})
	r.close(5 * time.Second)
	got = r.controls("control_response")
	b, _ = json.Marshal(got[0]["response"])
	if !strings.Contains(string(b), `"message":"The pitwall user denied this."`) {
		t.Errorf("deny with no reason = %s", b)
	}
	b, _ = json.Marshal(got[1]["response"])
	if !strings.Contains(string(b), `"updatedPermissions":[{"behavior":"allow","destination":"session","rules":[{"ruleContent":"touch made-by-bash.txt","toolName":"Bash"}],"type":"addRules"}]`) {
		t.Errorf("allow for session = %s", b)
	}
}

func TestApproveAlwaysUsesLocalSettings(t *testing.T) {
	r := start(t, "permission-stdio", "", session.Origin{})
	msgs, _ := prompts(t, "permission-stdio")
	ctx := context.Background()
	r.d.Send(ctx, msgs[0])
	if err := r.d.Approve(ctx, r.opened(session.EventRequestOpened).RequestID, session.Decision{}); err != nil {
		t.Fatal(err)
	}
	r.waitFor("end of turn 1", func(e session.Event) bool { return e.Type == session.EventTurnCompleted })
	r.d.Send(ctx, msgs[1])
	id := r.opened(session.EventRequestOpened).RequestID
	d := r.d.(*driver)
	d.mu.Lock()
	pending := d.s.pending[id]
	original := pending.suggestions
	broad := json.RawMessage(`{"type":"addRules","behavior":"allow","destination":"userSettings","rules":[{"toolName":"Bash"}]}`)
	pending.suggestions = []json.RawMessage{broad}
	d.s.pending[id] = pending
	d.mu.Unlock()

	always := session.Decision{Allow: true, Always: true}
	if err := d.Approve(ctx, id, always); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("global suggestion: %v", err)
	}

	d.mu.Lock()
	pending.suggestions = append([]json.RawMessage{broad}, original...)
	d.s.pending[id] = pending
	d.mu.Unlock()
	if err := d.Approve(ctx, id, always); err != nil {
		t.Fatal(err)
	}
	r.close(5 * time.Second)
	got := r.controls("control_response")
	if len(got) != 2 {
		t.Fatalf("got %d permission responses, want 2", len(got))
	}
	b, _ := json.Marshal(got[1]["response"])
	if !strings.Contains(string(b), `"updatedPermissions":[{"behavior":"allow","destination":"localSettings","rules":[{"ruleContent":"touch made-by-bash.txt","toolName":"Bash"}],"type":"addRules"}]`) {
		t.Fatalf("allow always response = %s", b)
	}
}

// TestAnswer: AskUserQuestion's answer is its input plus the labels keyed
// by question text.
func TestAnswer(t *testing.T) {
	r := start(t, "ask-user-question", "", session.Origin{})
	msgs, _ := prompts(t, "ask-user-question")
	ctx := context.Background()
	r.d.Send(ctx, msgs[0])
	ask := r.opened(session.EventInputRequested)
	q := ask.Questions[0]
	if q.ID != "Which fruit do you prefer?" || len(q.Options) != 3 || q.Options[2].ID != "cherry" {
		t.Errorf("question = %+v", q)
	}
	if err := r.d.Answer(ctx, ask.RequestID, map[string][]string{q.ID: {"apple", "cherry"}}); err != nil {
		t.Fatal(err)
	}
	r.waitFor("end of turn", func(e session.Event) bool { return e.Type == session.EventTurnCompleted })
	r.close(5 * time.Second)
	b, _ := json.Marshal(r.controls("control_response")[0]["response"])
	if !strings.Contains(string(b), `"behavior":"allow","updatedInput":{"answers":{"Which fruit do you prefer?":"apple, cherry"},"questions":[{"header":"Fruit"`) {
		t.Errorf("answer = %s", b)
	}
}

// TestInterrupt: an interrupt during an ask withdraws the ask, ends the
// turn interrupted, and leaves the driver ready for the next turn. While
// idle it writes nothing.
func TestInterrupt(t *testing.T) {
	r := start(t, "interrupt-pending-permission", "", session.Origin{})
	msgs, _ := prompts(t, "interrupt-pending-permission")
	ctx := context.Background()
	if err := r.d.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	r.d.Send(ctx, msgs[0])
	ask := r.opened(session.EventRequestOpened)
	if err := r.d.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	r.waitFor("withdrawn ask", func(e session.Event) bool {
		return e.Type == session.EventRequestResolved && e.RequestID == ask.RequestID
	})
	end := r.waitFor("end of turn", func(e session.Event) bool { return e.Type == session.EventTurnCompleted })
	if end.State != session.TurnInterrupted {
		t.Errorf("turn = %+v", end)
	}
	var pe *session.ProviderError
	if err := r.d.Approve(ctx, ask.RequestID, session.Decision{Allow: true}); !errors.As(err, &pe) {
		t.Errorf("answer to a withdrawn ask: %v", err)
	}
	if _, err := r.d.Send(ctx, session.Message{Text: "still there?"}); err != nil {
		t.Errorf("send after the interrupt: %v", err)
	}
	r.close(5 * time.Second)
	b, _ := json.Marshal(r.controls("control_request"))
	if string(b) != `[{"request":{"subtype":"interrupt"},"request_id":"req_2","type":"control_request"}]` {
		t.Errorf("control requests = %s", b)
	}
}

// TestSet: each setting is its own control request, as the spike sent
// them.
func TestSet(t *testing.T) {
	r := start(t, "model-effort", "", session.Origin{})
	if err := r.d.Set(context.Background(), session.Settings{Model: "claude-opus-5-5", Effort: "medium", Mode: "plan"}); err != nil {
		t.Fatal(err)
	}
	r.close(5 * time.Second)
	b, _ := json.Marshal(r.controls("control_request"))
	want := `[{"request":{"model":"claude-opus-5-5","subtype":"set_model"},"request_id":"req_2","type":"control_request"},` +
		`{"request":{"settings":{"effortLevel":"medium"},"subtype":"apply_flag_settings"},"request_id":"req_3","type":"control_request"},` +
		`{"request":{"mode":"plan","subtype":"set_permission_mode"},"request_id":"req_4","type":"control_request"}]`
	if string(b) != want {
		t.Errorf("control requests = %s\nwant %s", b, want)
	}
	if err := r.d.Set(context.Background(), session.Settings{Mode: "default"}); !errors.Is(err, session.ErrClosed) {
		t.Errorf("set after close: %v", err)
	}
}

// TestSubagentLines: a subagent's lines name their Task call in
// parent_tool_use_id. Its calls and their ends go on that call; its text
// and calls stay out of the transcript.
func TestSubagentLines(t *testing.T) {
	s := newStream("s")
	var got []session.Event
	for _, l := range []string{
		`{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","content":[{"type":"tool_use","id":"task","name":"Task","input":{"subagent_type":"Explore"}}]}}`,
		`{"type":"stream_event","parent_tool_use_id":"task","api_message_id":"m2","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"looking"}}}`,
		`{"type":"assistant","parent_tool_use_id":"task","message":{"id":"m2","content":[{"type":"text","text":"looking"},{"type":"tool_use","id":"r","name":"Read","input":{}}]}}`,
		`{"type":"user","parent_tool_use_id":"task","message":{"content":[{"type":"tool_result","tool_use_id":"r","content":"x"}]}}`,
		`{"type":"assistant","parent_tool_use_id":"task","message":{"id":"m3","content":[{"type":"tool_use","id":"g","name":"Grep","input":{}}]}}`,
		`{"type":"user","parent_tool_use_id":null,"message":{"content":[{"type":"tool_result","tool_use_id":"task","content":"Found it."}]}}`,
	} {
		got = append(got, s.line([]byte(l))...)
	}
	if len(got) != 5 {
		t.Fatalf("%d events, want the Task call's start, three subagent updates and its end: %+v", len(got), got)
	}
	for _, e := range got {
		if e.ItemID != "task" {
			t.Fatalf("a subagent line reached the transcript: %+v", e)
		}
	}
	if tools := got[1].Tool.SubagentTools; !slices.Equal(tools, []string{"Read"}) {
		t.Fatalf("first update %v; a later call must not change an emitted event", tools)
	}
	if c := got[2].Tool.SubagentCalls; len(c) != 1 || c[0].Status != "completed" {
		t.Fatalf("Read's result did not end its call: %+v", c)
	}
	end := got[4].Tool
	if end.Status != "completed" || !slices.Equal(end.SubagentTools, []string{"Read", "Grep"}) || end.Output != "Found it." {
		t.Fatalf("end %+v", end)
	}
	if c := end.SubagentCalls; len(c) != 2 || c[0].Status != "completed" || c[1].Status != "running" || c[1].ToolName != "Grep" {
		t.Fatalf("end's calls %+v", c)
	}
}

func TestSkillText(t *testing.T) {
	s := &session.Skill{Provider: "claude", ID: "claude:skill:review", Name: "review"}
	for _, c := range []struct {
		text  string
		skill *session.Skill
		want  string
	}{
		{"fix it", nil, "fix it"},
		{"/compact keep the tests", nil, "/compact keep the tests"},
		{"fix it", s, "/review\nfix it"},
		{"/review", s, "/review"},
		{"/review the diff", s, "/review the diff"},
		{"/reviewer", s, "/review\n/reviewer"},
	} {
		if got := skillText(c.text, c.skill); got != c.want {
			t.Errorf("skillText(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func TestModeLimits(t *testing.T) {
	conf := t.TempDir()
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(conf, "settings.json"), []byte(`{"permissions":{"disableAutoMode":"disable"}}`), 0o600)
	os.WriteFile(filepath.Join(cwd, ".claude", "settings.local.json"), []byte(`{"permissions":{"disableBypassPermissionsMode":"disable"}}`), 0o600)

	limits := ModeLimits(conf, cwd)
	if limits["auto"] == "" || limits["bypassPermissions"] == "" {
		t.Fatalf("ModeLimits = %v, want both auto and bypassPermissions disabled", limits)
	}
	if _, err := (Provider{}).Start(context.Background(), session.Config{Cwd: cwd, Mode: "bypassPermissions", Env: []string{"CLAUDE_CONFIG_DIR=" + conf}}, session.Origin{}, func(session.Event) {}); err == nil {
		t.Fatal("Start with disabled bypassPermissions succeeded, want error")
	}
	if _, err := (Provider{}).Start(context.Background(), session.Config{Cwd: cwd, Mode: "auto", Env: []string{"CLAUDE_CONFIG_DIR=" + conf}}, session.Origin{}, func(session.Event) {}); err == nil {
		t.Fatal("Start with disabled auto succeeded, want error")
	}
	d := &driver{s: newStream("s")}
	d.s.conf, d.s.cwd = conf, cwd
	if err := d.Set(context.Background(), session.Settings{Mode: "bypassPermissions"}); err == nil {
		t.Fatal("Set with disabled bypassPermissions succeeded, want error")
	}
	if err := d.Set(context.Background(), session.Settings{Mode: "auto"}); err == nil {
		t.Fatal("Set with disabled auto succeeded, want error")
	}
}

func TestModeLimitsManagedSettings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "managed-settings.json")
	if err := os.WriteFile(p, []byte(`{"permissions":{"disableAutoMode":"disable","disableBypassPermissionsMode":"disable"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	limits := modeLimits("", "", []string{p})
	if limits["auto"] == "" || limits["bypassPermissions"] == "" {
		t.Fatalf("managed modes = %v, want both auto and bypassPermissions disabled", limits)
	}
}

func TestLiveModelCatalogAndSettingsModels(t *testing.T) {
	s := newStream("s")
	s.initID = "req_1"
	raw, err := os.ReadFile(filepath.Join("testdata", "basic.stdout.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	firstLine, _, _ := bytes.Cut(raw, []byte("\n"))
	s.line(firstLine)
	if len(s.models) == 0 {
		t.Fatal("initialize response models not captured")
	}
	var foundHaiku45, foundOpus bool
	for _, m := range s.models {
		if m.ID == "claude-haiku-4-5-20251001" {
			foundHaiku45 = true
			if m.FastMode || len(m.Efforts) != 0 {
				t.Fatalf("haiku-4-5 metadata = %+v, want no fastMode or efforts", m)
			}
		}
		if m.ID == "opus" {
			foundOpus = true
			if !m.FastMode || !m.Thinking || len(m.Efforts) == 0 {
				t.Fatalf("opus metadata = %+v, want fastMode, thinking, efforts", m)
			}
		}
	}
	if !foundHaiku45 || !foundOpus {
		t.Fatalf("expected opus and claude-haiku-4-5-20251001 in %+v", s.models)
	}

	conf := t.TempDir()
	cwd := t.TempDir()
	os.MkdirAll(filepath.Join(cwd, ".claude"), 0o755)
	os.WriteFile(filepath.Join(conf, "settings.json"), []byte(`{"model":"custom-claude-1","availableModels":["custom-claude-2"]}`), 0o600)
	os.WriteFile(filepath.Join(cwd, ".claude", "settings.json"), []byte(`{"availableModels":["project-claude-3"]}`), 0o600)
	custom := SettingsModels(conf, cwd)
	var ids []string
	for _, m := range custom {
		ids = append(ids, m.ID)
	}
	for _, want := range []string{"custom-claude-1", "custom-claude-2", "project-claude-3"} {
		if !slices.Contains(ids, want) {
			t.Fatalf("SettingsModels = %v, missing %q", ids, want)
		}
	}
}

func TestDangerousRemovalHook(t *testing.T) {
	for _, tc := range []struct {
		command string
		denied  bool
	}{{"rm -rf /", true}, {"rm -r build", false}} {
		s := newStream("session")
		s.line([]byte(fmt.Sprintf(`{"type":"control_request","request_id":"r","request":{"subtype":"hook_callback","callback_id":"%s","input":{"tool_input":{"command":%q},"permission_mode":"bypassPermissions"}}}`, rmHook, tc.command)))
		b, err := json.Marshal(s.reply)
		if err != nil || !bytes.Contains(b, []byte(`"subtype":"success"`)) || bytes.Contains(b, []byte(`"permissionDecision":"deny"`)) != tc.denied {
			t.Fatalf("%q: hook reply %s (%v)", tc.command, b, err)
		}
	}
}

func TestApprovalExtras(t *testing.T) {
	dir := t.TempDir()
	hookDir := filepath.Join(dir, ".git", "hooks")
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/feat\n"), 0o600)
	os.WriteFile(filepath.Join(hookDir, "pre-push"), []byte("#!/bin/sh\necho check\n"), 0o755)

	s := newStream("s")
	s.cwd = dir
	// Dangerous rm triggers fullAccessOverride.
	ev := s.line([]byte(`{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm -rf /"}}}`))
	if len(ev) != 1 || ev[0].FullAccessOverride != "dangerous_rm" {
		t.Fatalf("dangerous rm = %+v, want FullAccessOverride=dangerous_rm", ev)
	}
	// git push attaches structured pushHooks.
	ev = s.line([]byte(`{"type":"control_request","request_id":"r2","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"git push origin feat"}}}`))
	if len(ev) != 1 || ev[0].PushHooks == nil || ev[0].PushHooks.Branch != "feat" || len(ev[0].PushHooks.Files) != 1 {
		t.Fatalf("push hooks = %+v", ev)
	}
	// MCP elicitation becomes RequestMCPElicitation.
	ev = s.line([]byte(`{"type":"control_request","request_id":"r3","request":{"subtype":"elicitation","mcp_server_name":"github","message":"Authorize","mode":"form","requested_schema":{"type":"object"}}}`))
	if len(ev) != 1 || ev[0].RequestType != session.RequestMCPElicitation || ev[0].AppName != "github" || !bytes.Contains(ev[0].Request.Input, []byte(`"requestedSchema":{"type":"object"}`)) {
		t.Fatalf("elicitation = %+v", ev)
	}
}

func TestSpeedAndTraits(t *testing.T) {
	yes := true
	tr := &session.Traits{Thinking: &yes, ContextWindow: "1m", Ultracode: &yes}
	got := args(session.Config{Cwd: t.TempDir(), ServiceTier: "fast", Traits: tr}, session.Origin{}, "id-1")
	i := slices.Index(got, "--settings")
	if i < 0 || i+1 >= len(got) || !strings.Contains(got[i+1], `"fastMode":true`) || !strings.Contains(got[i+1], `"alwaysThinkingEnabled":true`) {
		t.Fatalf("args = %v, want --settings with fastMode and alwaysThinkingEnabled", got)
	}
	r := start(t, "model-effort", "", session.Origin{})
	if err := r.d.Set(context.Background(), session.Settings{ServiceTier: "fast", Traits: tr}); err != nil {
		t.Fatal(err)
	}
	r.close(5 * time.Second)
	b, _ := json.Marshal(r.controls("control_request"))
	if !strings.Contains(string(b), `"fastMode":true`) || !strings.Contains(string(b), `"ultracode":true`) {
		t.Fatalf("control requests = %s", b)
	}
}

func TestDocumentBlock(t *testing.T) {
	line := userLine(session.Message{
		ID:        "u1",
		Text:      "read pdf",
		Documents: []session.Document{{MimeType: "application/pdf", Name: "spec.pdf", Data: []byte("%PDF-1.4")}},
	})
	b, err := json.Marshal(line)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"type":"document"`) || !strings.Contains(string(b), `"media_type":"application/pdf"`) {
		t.Fatalf("userLine = %s, want PDF document block", b)
	}
}

func TestStopBackgroundTaskWaitsForResponse(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	d := &driver{
		stdin:  inW,
		emit:   func(session.Event) {},
		wake:   make(chan struct{}, 1),
		eof:    make(chan struct{}),
		exited: make(chan struct{}),
		done:   make(chan struct{}),
		s:      newStream("s1"),
	}
	go d.read(outR)
	defer func() {
		outW.Close()
		inW.Close()
		inR.Close()
		<-d.eof
	}()

	fmt.Fprintln(outW, `{"type":"system","subtype":"task_started","task_id":"bt-1","tool_use_id":"toolu_1","description":"bg","is_backgrounded":true,"task_type":"local_bash"}`)
	br := bufio.NewReader(inR)
	readReq := func() (reqID, taskID string) {
		t.Helper()
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read stdin: %v", err)
		}
		var req struct {
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string `json:"subtype"`
				TaskID  string `json:"task_id"`
			} `json:"request"`
		}
		if err := json.Unmarshal(line, &req); err != nil {
			t.Fatalf("unmarshal req %q: %v", line, err)
		}
		if req.Request.Subtype != "stop_task" {
			t.Fatalf("subtype = %q, want stop_task", req.Request.Subtype)
		}
		return req.RequestID, req.Request.TaskID
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		got := d.s.tasks["bt-1"]
		d.mu.Unlock()
		if got == "toolu_1" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	d.mu.Lock()
	gotTask := d.s.tasks["bt-1"]
	d.mu.Unlock()
	if gotTask != "toolu_1" {
		t.Fatalf("tasks[bt-1] = %q, want toolu_1", gotTask)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.StopBackgroundTask(context.Background(), "toolu_1")
	}()
	reqID, taskID := readReq()
	if taskID != "bt-1" {
		t.Fatalf("stop_task task_id = %q, want bt-1", taskID)
	}
	select {
	case err := <-errCh:
		t.Fatalf("StopBackgroundTask returned %v before control_response", err)
	case <-time.After(30 * time.Millisecond):
	}
	fmt.Fprintf(outW, `{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"task already finished"}}`+"\n", reqID)
	err := <-errCh
	if err == nil || !strings.Contains(err.Error(), "task already finished") {
		t.Fatalf("StopBackgroundTask error = %v, want task already finished", err)
	}

	go func() {
		errCh <- d.StopBackgroundTask(context.Background(), "bt-1")
	}()
	reqID, taskID = readReq()
	if taskID != "bt-1" {
		t.Fatalf("stop_task task_id = %q, want bt-1", taskID)
	}
	fmt.Fprintf(outW, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{}}}`+"\n", reqID)
	if err := <-errCh; err != nil {
		t.Fatalf("StopBackgroundTask success = %v, want nil", err)
	}

	// A CLI that never answers does not hold the caller.
	old := stopTaskWait
	stopTaskWait = 20 * time.Millisecond
	defer func() { stopTaskWait = old }()
	go func() {
		errCh <- d.StopBackgroundTask(context.Background(), "bt-1")
	}()
	readReq()
	if err := <-errCh; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("StopBackgroundTask with no answer = %v, want a deadline error", err)
	}
}

func TestBackgroundResultKeepsStartedTasks(t *testing.T) {
	s := newStream("s1")
	s.tasks = map[string]string{"bt-other": "toolu_other"}
	call := session.ToolCall{CallID: "toolu_1", ToolName: "Bash", Status: "completed"}
	s.finish(&call, block{}, json.RawMessage(`{"backgroundTaskId":"bt-1"}`))
	if s.tasks["bt-other"] != "toolu_other" || s.tasks["bt-1"] != "toolu_1" {
		t.Fatalf("tasks = %v, want both", s.tasks)
	}
}
