package codex

import (
	"bufio"
	"bytes"
	"context"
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

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/testenv"
)

var update = flag.Bool("update", false, "rewrite testdata/*.events.json from the driver's output")

func TestMain(m *testing.M) {
	if script := os.Getenv("PITWALL_CODEX_FAKE"); script != "" {
		os.Exit(fakeServer(script))
	}
	testenv.Main(m)
}

// fakeServer plays a transcript as `codex app-server` would. Each line is
// one step: {"in": msg} reads a line and checks it is msg ("$CWD" stands
// for PITWALL_CODEX_FAKE_CWD), {"out": msg} writes msg, {"await": name}
// waits for that file in the runs folder, {"exit": code, "stderr": text}
// ends the process. Exit lines split the transcript into sections; the
// nth process started plays the nth, counted by run-* files in
// PITWALL_CODEX_FAKE_RUNS. A section without an exit runs until stdin ends.
func fakeServer(script string) int {
	runs := os.Getenv("PITWALL_CODEX_FAKE_RUNS")
	started, _ := filepath.Glob(filepath.Join(runs, "run-*"))
	run := len(started)
	os.WriteFile(filepath.Join(runs, fmt.Sprintf("run-%d", run)), nil, 0o600)
	b, err := os.ReadFile(script)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	cwd, _ := json.Marshal(os.Getenv("PITWALL_CODEX_FAKE_CWD"))
	b = bytes.ReplaceAll(b, []byte("$CWD"), cwd[1:len(cwd)-1])
	in := bufio.NewReader(os.Stdin)
	section := 0
	for line := range bytes.Lines(b) {
		var step struct {
			In, Out json.RawMessage
			Await   string
			Exit    *int
			Stderr  string
		}
		if err := json.Unmarshal(line, &step); err != nil {
			fmt.Fprintln(os.Stderr, "bad step:", err)
			return 2
		}
		if section < run {
			if step.Exit != nil {
				section++
			}
			continue
		}
		switch {
		case step.In != nil:
			got, _ := in.ReadBytes('\n')
			var g, w any
			if json.Unmarshal(got, &g) != nil || json.Unmarshal(step.In, &w) != nil || !reflect.DeepEqual(g, w) {
				fmt.Fprintf(os.Stderr, "got %s want %s\n", bytes.TrimSpace(got), step.In)
				return 3
			}
		case step.Out != nil:
			var out bytes.Buffer
			json.Compact(&out, step.Out)
			os.Stdout.Write(append(out.Bytes(), '\n'))
		case step.Await != "":
			for {
				if _, err := os.Stat(filepath.Join(runs, step.Await)); err == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		case step.Exit != nil:
			fmt.Fprint(os.Stderr, step.Stderr)
			return *step.Exit
		}
	}
	io.Copy(io.Discard, in)
	return 0
}

// recorder keeps what a driver emits.
type recorder struct {
	mu     sync.Mutex
	events []session.Event
}

func (r *recorder) emit(e session.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *recorder) all() []session.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]session.Event(nil), r.events...)
}

func (r *recorder) waitFor(t *testing.T, typ session.EventType) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		for _, e := range r.all() {
			if e.Type == typ {
				return
			}
		}
	}
	t.Fatalf("no %s event in %v", typ, r.all())
}

// start runs the driver against the fake server playing testdata/name.
func start(t *testing.T, name string, cfg session.Config) (session.Driver, *recorder, string) {
	t.Helper()
	return startFrom(t, name, cfg, session.Origin{})
}

// startFrom is start with the driver started from `from`.
func startFrom(t *testing.T, name string, cfg session.Config, from session.Origin) (session.Driver, *recorder, string) {
	t.Helper()
	now = func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) }
	script, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	runs := t.TempDir()
	t.Setenv("PITWALL_CODEX_COMMAND", os.Args[0])
	cfg.ID, cfg.Provider, cfg.Cwd = "c1", model.ProviderCodex, t.TempDir()
	// The fake's settings ride in Config.Env, which only the process sees.
	cfg.Env = []string{"PITWALL_CODEX_FAKE=" + script, "PITWALL_CODEX_FAKE_RUNS=" + runs, "PITWALL_CODEX_FAKE_CWD=" + cfg.Cwd}
	rec := &recorder{}
	d, err := Provider{}.Start(context.Background(), cfg, from, rec.emit)
	if err != nil {
		t.Fatal(err)
	}
	return d, rec, runs
}

// golden compares events with testdata/name, or rewrites it with -update.
func golden(t *testing.T, name string, events []session.Event) {
	t.Helper()
	got, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("events differ from %s (go test -update rewrites it):\n%s", path, got)
	}
}

// fold reduces events into a chat snapshot, as the chat loop will.
func fold(t *testing.T, events []session.Event) session.Snapshot {
	t.Helper()
	s := session.Snapshot{SessionID: "c1", Provider: model.ProviderCodex, SessionState: session.StateReady}
	var seq int64
	for _, e := range events {
		for _, d := range session.Reduce(s, e) {
			seq++
			d.Version, d.SessionID, d.Seq = session.DeltaVersion, "c1", seq
			n, err := session.Apply(&s, seq-1, d)
			if err != nil {
				t.Fatalf("%s: %v", e.Type, err)
			}
			s = n
		}
	}
	return s
}

func TestTurn(t *testing.T) {
	d, rec, runs := start(t, "turn.jsonl", session.Config{Model: "gpt-6.1-sol", Effort: "high"})
	ctx := context.Background()
	id, err := d.Send(ctx, session.Message{ID: "u1", Text: "List the files", Images: []session.Image{{MimeType: "image/png", Data: []byte("png")}}})
	if err != nil || id != "turn_1" {
		t.Fatalf("Send = %q, %v; want turn_1", id, err)
	}
	if _, err := d.Send(ctx, session.Message{Text: "again"}); !errors.Is(err, session.ErrBusy) {
		t.Errorf("Send during a turn = %v, want ErrBusy", err)
	}
	os.WriteFile(filepath.Join(runs, "go"), nil, 0o600)
	rec.waitFor(t, session.EventTurnCompleted)
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	events := rec.all()
	golden(t, "turn.events.json", events)

	s := fold(t, events)
	if len(s.Turns) != 1 || s.Turns[0].State != session.TurnCompleted {
		t.Errorf("turns = %+v, want turn_1 completed", s.Turns)
	}
	var kinds []string
	for _, it := range s.Content {
		kinds = append(kinds, string(it.Kind)+":"+it.Phase)
	}
	if want := "reasoning-summary-text: assistant-text:commentary tool-call: tool-call: assistant-text:final_answer"; strings.Join(kinds, " ") != want {
		t.Errorf("content = %s, want %s", strings.Join(kinds, " "), want)
	}
	if s.Usage == nil || s.Usage.InputTokens != 1200 {
		t.Errorf("usage = %+v, want 1200 input tokens", s.Usage)
	}
}

func TestCrashRestarts(t *testing.T) {
	d, rec, runs := start(t, "crash.jsonl", session.Config{Mode: "bypassPermissions"})
	ctx := context.Background()
	if id, err := d.Send(ctx, session.Message{ID: "u1", Text: "Work"}); err != nil || id != "turn_1" {
		t.Fatalf("Send = %q, %v; want turn_1", id, err)
	}
	rec.waitFor(t, session.EventExited)
	crashed := fold(t, rec.all())
	if crashed.SessionState != session.StateError || crashed.Turns[0].State != session.TurnFailed {
		t.Errorf("after the crash: state %s, turn %+v; want error and a failed turn", crashed.SessionState, crashed.Turns[0])
	}
	if crashed.LastError == nil || !strings.Contains(*crashed.LastError, "panicked: boom") {
		t.Errorf("lastError = %v, want the stderr tail", crashed.LastError)
	}

	// The next send starts a server that resumes the thread.
	if id, err := d.Send(ctx, session.Message{ID: "u2", Text: "Again"}); err != nil || id != "turn_2" {
		t.Fatalf("Send after the crash = %q, %v; want turn_2", id, err)
	}
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if started, _ := filepath.Glob(filepath.Join(runs, "run-*")); len(started) != 2 {
		t.Errorf("%d servers started, want 2", len(started))
	}
	golden(t, "crash.events.json", rec.all())
}

func TestCrashLoopRefused(t *testing.T) {
	d, rec, runs := start(t, "crashloop.jsonl", session.Config{})
	defer d.Close(context.Background())
	rec.waitFor(t, session.EventExited)
	for i := range maxRestarts {
		if _, err := d.Send(context.Background(), session.Message{Text: "x"}); !errors.Is(err, session.ErrClosed) {
			t.Fatalf("send %d = %v, want ErrClosed from a server that dies at once", i, err)
		}
	}
	var pe *session.ProviderError
	if _, err := d.Send(context.Background(), session.Message{Text: "x"}); !errors.As(err, &pe) || pe.Op != "restart" {
		t.Fatalf("send after %d crashes = %v, want a refused restart", maxRestarts, err)
	}
	if started, _ := filepath.Glob(filepath.Join(runs, "run-*")); len(started) != 1+maxRestarts {
		t.Errorf("%d servers started, want %d", len(started), 1+maxRestarts)
	}
}

// waitN waits until n events of typ arrived.
func (r *recorder) waitN(t *testing.T, typ session.EventType, n int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		got := 0
		for _, e := range r.all() {
			if e.Type == typ {
				got++
			}
		}
		if got >= n {
			return
		}
	}
	t.Fatalf("fewer than %d %s events in %v", n, typ, r.all())
}

// TestRequests answers each request kind, refuses an unknown one, and
// interrupts a turn with an approval open; the next turn still runs.
func TestRequests(t *testing.T) {
	ids, old := 0, newID
	newID = func() string { ids++; return fmt.Sprintf("req-%d", ids) }
	t.Cleanup(func() { newID = old })
	d, rec, _ := start(t, "approvals.jsonl", session.Config{})
	ctx := context.Background()
	if _, err := d.Send(ctx, session.Message{ID: "u1", Text: "Clean up"}); err != nil {
		t.Fatal(err)
	}
	rec.waitN(t, session.EventRequestOpened, 2)
	rec.waitFor(t, session.EventInputRequested)
	if err := d.Answer(ctx, "req-1", map[string][]string{"q1": {"Yes"}}); err == nil {
		t.Error("Answer on an approval succeeded, want an error")
	}
	if err := d.Approve(ctx, "req-1", session.Decision{Allow: true, ForSession: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.Approve(ctx, "req-1", session.Decision{Allow: true}); err == nil {
		t.Error("a second answer succeeded, want an error")
	}
	if err := d.Approve(ctx, "req-2", session.Decision{Reason: "keep the package name"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Answer(ctx, "req-3", map[string][]string{"q1": {"Yes"}}); err != nil {
		t.Fatal(err)
	}
	rec.waitN(t, session.EventRequestOpened, 3)
	if err := d.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	rec.waitFor(t, session.EventTurnCompleted)
	if err := d.Steer(ctx, session.Message{Text: "late"}); !errors.Is(err, session.ErrIdle) {
		t.Errorf("Steer while idle = %v, want ErrIdle", err)
	}
	if err := d.Interrupt(ctx); err != nil {
		t.Errorf("Interrupt while idle = %v, want a no-op", err)
	}
	if id, err := d.Send(ctx, session.Message{ID: "u2", Text: "Go on"}); err != nil || id != "turn_2" {
		t.Fatalf("Send after the interrupt = %q, %v; want turn_2", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 2)
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	events := rec.all()
	golden(t, "approvals.events.json", events)

	s := fold(t, events)
	if len(s.PendingApprovals) != 0 || len(s.PendingUserInputs) != 0 {
		t.Errorf("pending after the turns: %+v %+v, want none", s.PendingApprovals, s.PendingUserInputs)
	}
	if len(s.Turns) != 2 || s.Turns[0].State != session.TurnInterrupted || s.Turns[1].State != session.TurnCompleted {
		t.Errorf("turns = %+v, want turn_1 interrupted and turn_2 completed", s.Turns)
	}
	var plan *session.ToolCall
	for _, it := range s.Content {
		if it.ID == "plan-turn_1" {
			plan = it.Tool
		}
	}
	if plan == nil || len(plan.Tasks) != 2 || plan.Tasks[0].Status != "completed" {
		t.Errorf("plan = %+v, want two completed tasks", plan)
	}
	if !slices.ContainsFunc(events, func(e session.Event) bool {
		return e.Type == session.EventError && strings.Contains(e.Message, "item/tool/call")
	}) {
		t.Error("no error event for the refused item/tool/call")
	}
}

// TestFork: a fork opens the thread with thread/fork through the chosen
// turn, reports the new thread's id, and runs turns on it. Codex cannot
// cut a thread in place, so a point without a fork is refused.
func TestFork(t *testing.T) {
	d, rec, _ := startFrom(t, "fork.jsonl", session.Config{}, session.Origin{Resume: "thr_1", At: "turn_1", Fork: true})
	defer d.Close(context.Background())
	if id, err := d.Send(context.Background(), session.Message{ID: "u2", Text: "Again"}); err != nil || id != "turn_3" {
		t.Fatalf("Send = %q, %v; want turn_3", id, err)
	}
	rec.waitFor(t, session.EventTurnCompleted)
	var ids []string
	for _, e := range rec.all() {
		if e.Type == session.EventResumeID {
			ids = append(ids, e.ResumeID)
		}
	}
	if !slices.Equal(ids, []string{"thr_2"}) {
		t.Errorf("resume ids %q, want the fork's thr_2", ids)
	}
	if _, err := (Provider{}).Start(context.Background(), session.Config{}, session.Origin{Resume: "thr_1", At: "turn_1"}, func(session.Event) {}); !errors.Is(err, session.ErrUnsupported) {
		t.Errorf("a point without a fork: %v, want ErrUnsupported", err)
	}
}

// TestSkillInput: a skill is an input item ahead of the text, and refuses
// to steer, as aide's Codex backend does.
func TestSkillInput(t *testing.T) {
	m := session.Message{Text: "ship it", Skill: &session.Skill{Provider: "codex", ID: "codex:skill:ab12", Name: "release", Path: "/skills/release/SKILL.md"}}
	want := []map[string]string{{"type": "skill", "name": "release", "path": "/skills/release/SKILL.md"}, {"type": "text", "text": "ship it"}}
	if got, err := input(m); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("input = %v (err=%v), want %v", got, err, want)
	}
	if err := (&driver{}).Steer(context.Background(), m); !errors.Is(err, session.ErrUnsupported) {
		t.Errorf("steer a skill: %v", err)
	}
}

// TestNotifyCompactionResetsContext checks that Codex app-server's
// contextCompaction item and thread/compacted notification clear
// ContextTokens while preserving totals and MaxTokens, and that a later
// thread/tokenUsage/updated restores the count.
func TestNotifyCompactionResetsContext(t *testing.T) {
	now = func() time.Time { return time.Date(2026, 11, 22, 16, 0, 0, 0, time.UTC) }
	d := &driver{
		events:   make(chan session.Event, 32),
		thread:   "thr_1",
		model:    "gpt-6.2-sol",
		tools:    map[string]*session.ToolCall{},
		phases:   map[string]string{},
		streamed: map[string]bool{},
		unknown:  map[string]bool{},
	}
	drain := func() []session.Event {
		var es []session.Event
		for {
			select {
			case e := <-d.events:
				es = append(es, e)
			default:
				return es
			}
		}
	}

	d.notify("thread/tokenUsage/updated", json.RawMessage(`{"threadId":"thr_1","turnId":"turn_1","tokenUsage":{"total":{"inputTokens":220000,"cachedInputTokens":150000,"outputTokens":4000,"totalTokens":224000},"last":{"inputTokens":220000,"cachedInputTokens":150000,"outputTokens":4000,"totalTokens":224000},"modelContextWindow":258400}}`))
	s := fold(t, drain())
	if u := s.Usage; u == nil || u.ContextTokens == nil || *u.ContextTokens != 224000 || u.MaxTokens == nil || *u.MaxTokens != 258400 {
		t.Fatalf("before compact: %+v", u)
	}

	d.notify("item/completed", json.RawMessage(`{"item":{"type":"contextCompaction","id":"cmp_1"}}`))
	es := drain()
	for _, e := range es {
		s = foldOn(t, s, e)
	}
	if u := s.Usage; u == nil || u.ContextTokens != nil || u.MaxTokens == nil || *u.MaxTokens != 258400 || u.InputTokens != 220000 {
		t.Fatalf("after contextCompaction: %+v", u)
	}
	if len(s.Content) != 1 || s.Content[0].Phase != session.PhaseCompact {
		t.Fatalf("content %+v: want compaction divider", s.Content)
	}

	// Next tokenUsage/updated restores ContextTokens; deprecated
	// thread/compacted clears it too (ignoring other threads).
	d.notify("thread/tokenUsage/updated", json.RawMessage(`{"threadId":"thr_1","turnId":"turn_2","tokenUsage":{"total":{"inputTokens":240000,"cachedInputTokens":150000,"outputTokens":4500,"totalTokens":244500},"last":{"inputTokens":20000,"cachedInputTokens":0,"outputTokens":500,"totalTokens":20500},"modelContextWindow":258400}}`))
	d.notify("thread/compacted", json.RawMessage(`{"threadId":"thr_other","turnId":"turn_9"}`))
	for _, e := range drain() {
		s = foldOn(t, s, e)
	}
	if u := s.Usage; u == nil || u.ContextTokens == nil || *u.ContextTokens != 20500 {
		t.Fatalf("after turn_2 + other thread compacted: %+v", u)
	}
	d.notify("thread/compacted", json.RawMessage(`{"threadId":"thr_1","turnId":"turn_2"}`))
	for _, e := range drain() {
		s = foldOn(t, s, e)
	}
	if u := s.Usage; u == nil || u.ContextTokens != nil || u.MaxTokens == nil || *u.MaxTokens != 258400 {
		t.Fatalf("after thread/compacted: %+v", u)
	}
}

func foldOn(t *testing.T, s session.Snapshot, e session.Event) session.Snapshot {
	t.Helper()
	seq := s.Revision
	for _, d := range session.Reduce(s, e) {
		seq++
		d.Version, d.SessionID, d.Seq, d.Revision = session.DeltaVersion, s.SessionID, seq, seq
		n, err := session.Apply(&s, seq-1, d)
		if err != nil {
			t.Fatalf("%s: %v", e.Type, err)
		}
		s = n
	}
	return s
}

// TestSkillsList: the chat's / menu is app-server's skills/list for its
// folder, without a turned-off skill or a name twice, a plugin's and
// Codex's own marked so, and is read again on skills/changed.
func TestSkillsList(t *testing.T) {
	d, rec, runs := start(t, "skills.jsonl", session.Config{})
	lists := func() [][]session.Command {
		var out [][]session.Command
		for _, e := range rec.all() {
			if e.Type == session.EventCommands {
				out = append(out, e.Commands)
			}
		}
		return out
	}
	wait := func(n int) [][]session.Command {
		for deadline := time.Now().Add(10 * time.Second); len(lists()) < n && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		}
		return lists()
	}
	want := []session.Command{
		{Name: "release", Description: "Cut a release", Source: "project"},
		{Name: "pages:write-page", Description: "Write a page", Source: "plugin", Path: "/home/user/.codex/plugins/cache/m/pages/1/skills/write-page/SKILL.md"},
		{Name: "imagegen", Description: "Generate images", Source: "system", Path: "/home/user/.codex/skills/.system/imagegen/SKILL.md"},
	}
	l := wait(1)
	if len(l) != 1 || len(l[0]) != 3 || !strings.HasSuffix(l[0][0].Path, "/.agents/skills/release/SKILL.md") {
		t.Fatalf("first list %+v", l)
	}
	want[0].Path = l[0][0].Path
	if !slices.EqualFunc(l[0], want, session.Command.Equal) {
		t.Fatalf("first list %+v", l)
	}
	os.WriteFile(filepath.Join(runs, "changed"), nil, 0o600)
	if l := wait(2); len(l) != 2 || len(l[1]) != 1 || l[1][0].Name != "added" {
		t.Fatalf("after skills/changed %+v", l)
	}
	if err := d.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSet(t *testing.T) {
	d, rec, _ := start(t, "set.jsonl", session.Config{Model: "gpt-6.1-sol"})
	ctx := context.Background()
	if err := d.Set(ctx, session.Settings{Model: "gpt-6.2-sol", Effort: "medium", Mode: "bypassPermissions"}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if id, err := d.Send(ctx, session.Message{ID: "u1", Text: "Go"}); err != nil || id != "turn_1" {
		t.Fatalf("Send 1 = %q, %v; want turn_1", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 1)

	if err := d.Set(ctx, session.Settings{Mode: "plan"}); err != nil {
		t.Fatalf("Set plan: %v", err)
	}
	if id, err := d.Send(ctx, session.Message{ID: "u2", Text: "Check"}); err != nil || id != "turn_2" {
		t.Fatalf("Send 2 = %q, %v; want turn_2", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 2)

	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Set(ctx, session.Settings{Model: "gpt-6.1-sol"}); !errors.Is(err, session.ErrClosed) {
		t.Errorf("Set after Close = %v, want ErrClosed", err)
	}
}

func TestPlanMode(t *testing.T) {
	d, rec, _ := start(t, "plan.jsonl", session.Config{Model: "gpt-6.1-sol", Effort: "high", Mode: "plan"})
	ctx := context.Background()
	if id, err := d.Send(ctx, session.Message{ID: "u1", Text: "Design it"}); err != nil || id != "turn_1" {
		t.Fatalf("Send 1 = %q, %v; want turn_1", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 1)

	beforeApprove := fold(t, rec.all())
	if beforeApprove.PlanApproval == nil || beforeApprove.PlanApproval.Detail == nil || *beforeApprove.PlanApproval.Detail != "1. Read code\n2. Ship fix" {
		t.Fatalf("PlanApproval = %+v, want pending plan approval with plan text", beforeApprove.PlanApproval)
	}
	if err := d.Approve(ctx, beforeApprove.PlanApproval.ID, session.Decision{Allow: true}); err != nil {
		t.Fatalf("Approve plan: %v", err)
	}

	if err := d.Set(ctx, session.Settings{Mode: "acceptEdits"}); err != nil {
		t.Fatalf("Set acceptEdits: %v", err)
	}
	if id, err := d.Send(ctx, session.Message{ID: "u2", Text: "Implement it"}); err != nil || id != "turn_2" {
		t.Fatalf("Send 2 = %q, %v; want turn_2", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 2)
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	s := fold(t, rec.all())
	if s.PlanApproval != nil {
		t.Fatalf("PlanApproval after approve = %+v, want nil", s.PlanApproval)
	}
	found := false
	for _, it := range s.Content {
		if it.ID == "plan_1" && it.Text == "1. Read code\n2. Ship fix" {
			found = true
		}
	}
	if !found {
		t.Fatalf("plan item missing or wrong in content: %+v", s.Content)
	}
}

func TestPermissionModes(t *testing.T) {
	d, rec, _ := start(t, "modes.jsonl", session.Config{Mode: "default"})
	ctx := context.Background()
	if err := d.Set(ctx, session.Settings{Mode: "auto"}); err != nil {
		t.Fatalf("Set auto: %v", err)
	}
	if id, err := d.Send(ctx, session.Message{ID: "u1", Text: "auto"}); err != nil || id != "turn_1" {
		t.Fatalf("Send 1 = %q, %v", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 1)

	if err := d.Set(ctx, session.Settings{Mode: "bypassPermissions"}); err != nil {
		t.Fatalf("Set bypass: %v", err)
	}
	if id, err := d.Send(ctx, session.Message{ID: "u2", Text: "full"}); err != nil || id != "turn_2" {
		t.Fatalf("Send 2 = %q, %v", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 2)

	if err := d.Set(ctx, session.Settings{Mode: "acceptEdits"}); err != nil {
		t.Fatalf("Set acceptEdits: %v", err)
	}
	if id, err := d.Send(ctx, session.Message{ID: "u3", Text: "edits"}); err != nil || id != "turn_3" {
		t.Fatalf("Send 3 = %q, %v", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 3)

	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalsExtra(t *testing.T) {
	d, rec, _ := start(t, "approvals_extra.jsonl", session.Config{})
	ctx := context.Background()
	if _, err := d.Send(ctx, session.Message{ID: "u1", Text: "go"}); err != nil {
		t.Fatal(err)
	}
	waitOpen := func(n int) session.Event {
		rec.waitN(t, session.EventRequestOpened, n)
		got := 0
		for _, e := range rec.all() {
			if e.Type == session.EventRequestOpened {
				got++
				if got == n {
					return e
				}
			}
		}
		t.Fatal("unreachable")
		return session.Event{}
	}
	e1 := waitOpen(1)
	if e1.RequestType != session.RequestPermission {
		t.Fatalf("req 1 type = %q, want %q", e1.RequestType, session.RequestPermission)
	}
	if err := d.Approve(ctx, e1.RequestID, session.Decision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	e2 := waitOpen(2)
	if e2.RequestType != session.RequestMCPElicitation || e2.AppName != "docs" {
		t.Fatalf("req 2 = %+v, want mcp-elicitation docs", e2)
	}
	if err := d.Approve(ctx, e2.RequestID, session.Decision{Allow: true, Content: json.RawMessage(`{"color":"blue","confirm":true}`)}); err != nil {
		t.Fatal(err)
	}
	e3 := waitOpen(3)
	if err := d.Approve(ctx, e3.RequestID, session.Decision{Cancel: true}); err != nil {
		t.Fatal(err)
	}
	rec.waitN(t, session.EventTurnCompleted, 1)
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestServiceTier(t *testing.T) {
	d, rec, _ := start(t, "service_tier.jsonl", session.Config{Traits: &session.Traits{ContextWindow: "1m"}})
	ctx := context.Background()
	if err := d.Set(ctx, session.Settings{ServiceTier: "fast"}); err != nil {
		t.Fatalf("Set serviceTier: %v", err)
	}
	if id, err := d.Send(ctx, session.Message{ID: "u1", Text: "fast"}); err != nil || id != "turn_1" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	rec.waitN(t, session.EventTurnCompleted, 1)
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestExplicitDefaultModeCompatibility(t *testing.T) {
	ap, rev, sb, sp := modePolicy("default")
	if ap != "on-request" || rev != "" || sb != "workspace-write" || sp["type"] != "workspaceWrite" {
		t.Fatalf("modePolicy(default) = (%q, %q, %q, %v), want on-request/workspace-write", ap, rev, sb, sp)
	}
	ap, rev, sb, sp = modePolicy("readOnly")
	if ap != "untrusted" || rev != "user" || sb != "read-only" || sp["type"] != "readOnly" {
		t.Fatalf("modePolicy(readOnly) = (%q, %q, %q, %v)", ap, rev, sb, sp)
	}
}

func TestAlwaysApprovalUnsupported(t *testing.T) {
	d, rec, _ := start(t, "approvals_extra.jsonl", session.Config{})
	ctx := context.Background()
	if _, err := d.Send(ctx, session.Message{ID: "u1", Text: "go"}); err != nil {
		t.Fatal(err)
	}
	rec.waitN(t, session.EventRequestOpened, 1)
	var reqID string
	for _, e := range rec.all() {
		if e.Type == session.EventRequestOpened {
			reqID = e.RequestID
			break
		}
	}
	if err := d.Approve(ctx, reqID, session.Decision{Allow: true, Always: true}); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("Approve(Always) = %v, want ErrUnsupported", err)
	}
	// Request must remain pending after unsupported decision.
	if err := d.Approve(ctx, reqID, session.Decision{Allow: true}); err != nil {
		t.Fatalf("follow-up Approve after ErrUnsupported: %v", err)
	}
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPermissionCancelInterruptsTurn(t *testing.T) {
	d, rec, _ := start(t, "permission_cancel.jsonl", session.Config{})
	ctx := context.Background()
	if _, err := d.Send(ctx, session.Message{ID: "u1", Text: "go"}); err != nil {
		t.Fatal(err)
	}
	rec.waitN(t, session.EventRequestOpened, 1)
	var reqID string
	for _, e := range rec.all() {
		if e.Type == session.EventRequestOpened {
			reqID = e.RequestID
			break
		}
	}
	if err := d.Approve(ctx, reqID, session.Decision{Cancel: true}); err != nil {
		t.Fatalf("Approve(Cancel): %v", err)
	}
	rec.waitN(t, session.EventTurnCompleted, 1)
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestTraitsUnsupported(t *testing.T) {
	yes := true
	if _, err := (Provider{}).Start(context.Background(), session.Config{Traits: &session.Traits{CyberAccessProgram: &yes}}, session.Origin{}, func(session.Event) {}); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("Start with traits = %v, want ErrUnsupported", err)
	}
	d := &driver{requests: map[string]request{}}
	if err := d.Set(context.Background(), session.Settings{Traits: &session.Traits{Thinking: &yes}}); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("Set with traits = %v, want ErrUnsupported", err)
	}
}

func TestDocumentInputExtraction(t *testing.T) {
	in, err := input(session.Message{
		Text: "review",
		Documents: []session.Document{{
			MimeType: "text/plain",
			Name:     "notes.txt",
			Path:     "/tmp/notes.txt",
			Data:     []byte("line one\nline two"),
		}},
	})
	if err != nil || len(in) == 0 || !strings.Contains(in[0]["text"], "line one\nline two") {
		t.Fatalf("input text = %v (err=%v), want extracted plain-text document content", in, err)
	}
}

func TestCompactAndGoalRPCs(t *testing.T) {
	d, events, dir := startFrom(t, "compact_goal.jsonl", session.Config{}, session.Origin{Resume: "thr_cg"})
	ctx := context.Background()
	comp, ok := any(d).(interface {
		Compact(context.Context, string) error
	})
	if !ok {
		t.Fatal("codex driver does not implement Compact")
	}
	gs, ok := any(d).(interface {
		SetGoal(context.Context, string) error
	})
	if !ok {
		t.Fatal("codex driver does not implement SetGoal")
	}
	// Non-empty instructions are not supported by thread/compact/start.
	if err := comp.Compact(ctx, "keep tests"); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("Compact with instructions = %v, want ErrUnsupported", err)
	}
	finished := make(chan error, 1)
	go func() { finished <- comp.Compact(ctx, "") }()
	events.waitN(t, session.EventTurnStarted, 1)
	select {
	case err := <-finished:
		t.Fatalf("Compact returned at acknowledgement: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	if err := os.WriteFile(filepath.Join(dir, "finish-compaction"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("Compact: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("compaction completion did not unblock Compact")
	}
	if err := gs.SetGoal(ctx, "Keep tests green"); err != nil {
		t.Fatalf("SetGoal: %v", err)
	}
	if err := gs.SetGoal(ctx, ""); err != nil {
		t.Fatalf("SetGoal clear: %v", err)
	}
	events.waitN(t, session.EventGoal, 3)
	var goals []string
	for _, event := range events.all() {
		if event.Type == session.EventGoal {
			goals = append(goals, event.Goal)
		}
	}
	if !slices.Equal(goals, []string{"From the resumed thread", "Updated by Codex", ""}) {
		t.Fatalf("goal notifications = %q", goals)
	}
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCompactAndGoalUnsupportedOnOlderCodex(t *testing.T) {
	d, _, _ := start(t, "compact_goal_unsupported.jsonl", session.Config{})
	ctx := context.Background()
	comp, ok := any(d).(interface {
		Compact(context.Context, string) error
	})
	if !ok {
		t.Fatal("codex driver does not implement Compact")
	}
	gs, ok := any(d).(interface {
		SetGoal(context.Context, string) error
	})
	if !ok {
		t.Fatal("codex driver does not implement SetGoal")
	}
	if err := comp.Compact(ctx, ""); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("Compact on older Codex = %v, want ErrUnsupported", err)
	}
	if err := gs.SetGoal(ctx, "Keep tests green"); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("SetGoal on older Codex = %v, want ErrUnsupported", err)
	}
	if err := gs.SetGoal(ctx, ""); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("SetGoal clear on older Codex = %v, want ErrUnsupported", err)
	}
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPDFExtractionAndMissingPdftotext(t *testing.T) {
	d, rec, _ := start(t, "pdf_extract.jsonl", session.Config{})
	ctx := context.Background()
	pdf := session.Document{MimeType: "application/pdf", Name: "spec.pdf", Data: []byte("%PDF-1.4\nbody")}

	// Missing pdftotext must fail clearly instead of silently dropping the PDF.
	t.Setenv("PATH", t.TempDir())
	if _, err := d.Send(ctx, session.Message{ID: "u1", Text: "read", Documents: []session.Document{pdf}}); err == nil || !errors.Is(err, session.ErrUnsupported) || !strings.Contains(err.Error(), "pdftotext") {
		t.Fatalf("Send without pdftotext = %v, want ErrUnsupported mentioning pdftotext", err)
	}

	// With pdftotext on PATH, extracted text is included in turn/start input.
	binDir := t.TempDir()
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(filepath.Join(binDir, "pdftotext.cmd"), []byte("@echo off\r\necho Extracted PDF body\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(filepath.Join(binDir, "pdftotext"), []byte("#!/bin/sh\ncat >/dev/null\nprintf 'Extracted PDF body\\n'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir)
	if _, err := d.Send(ctx, session.Message{ID: "u2", Text: "read", Documents: []session.Document{pdf}}); err != nil {
		t.Fatalf("Send with pdftotext: %v", err)
	}
	rec.waitN(t, session.EventTurnCompleted, 1)
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
