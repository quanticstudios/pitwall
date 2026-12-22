package flow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	managed "github.com/quanticstudios/pitwall/internal/session"
)

func at(m, s int) time.Time { return time.Date(2026, 10, 5, 10, m, s, 0, time.UTC) }

func read(t *testing.T, provider model.Provider, path string) Feed {
	t.Helper()
	s := newSession(provider, path, false, time.Time{})
	s.poll()
	return s.b.feed()
}

func checkCalls(t *testing.T, what string, got []Call, want []Call) {
	t.Helper()
	for i := range got {
		got[i].Time = time.Time{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s calls:\n got %+v\nwant %+v", what, got, want)
	}
}

func TestClaude(t *testing.T) {
	f := read(t, model.ProviderClaude, "testdata/claude/session.jsonl")
	if len(f.Turns) != 2 {
		t.Fatalf("turns = %+v", f.Turns)
	}
	t0, t1 := f.Turns[0], f.Turns[1]
	if t0.Prompt != "Fix the login bug" || !t0.Start.Equal(at(0, 0)) || !t0.End.Equal(at(2, 5)) || t0.Reply != "The e2e suite passes too." || t0.Errors() != 1 {
		t.Errorf("turn 0 = %+v", t0)
	}
	checkCalls(t, "turn 0", t0.Calls, []Call{
		{Tool: "Bash", Arg: "go test ./...", Failed: true},
		{Tool: "Read", Arg: "login.go"},
		{Tool: "TodoWrite"},
		{Tool: "Agent"},
		{Tool: "Agent"},
	})
	if !reflect.DeepEqual(t0.Subagents, []int{0, 1}) {
		t.Errorf("turn 0 subagents = %v", t0.Subagents)
	}
	if t1.Prompt != "Now add a regression test" || !t1.End.IsZero() {
		t.Errorf("turn 1 = %+v", t1)
	}
	checkCalls(t, "turn 1", t1.Calls, []Call{{Tool: "Grep", Arg: "func Login", Running: true}})
	if want := []Step{{"Find the bug", StepDone}, {"Fix it", StepActive}, {"Add a test", StepPending}}; !reflect.DeepEqual(f.Plan, want) {
		t.Errorf("plan = %+v", f.Plan)
	}
	if len(f.Subagents) != 2 {
		t.Fatalf("subagents = %+v", f.Subagents)
	}
	fg, bg := f.Subagents[0], f.Subagents[1]
	if fg.ID != "tu4" || fg.Name != "Search callers" || fg.Type != "Explore" || fg.Prompt != "Find all callers of Login." ||
		!fg.Start.Equal(at(0, 14)) || !fg.End.Equal(at(0, 40)) || fg.Latest != "Found 3 callers." || fg.Failed {
		t.Errorf("foreground = %+v", fg)
	}
	checkCalls(t, "foreground", fg.Calls, []Call{{Tool: "Grep", Arg: "Login("}})
	if bg.ID != "tu5" || bg.Type != "general-purpose" || !bg.End.Equal(at(2, 0)) || bg.Latest != "All e2e tests pass." {
		t.Errorf("background = %+v", bg)
	}
	checkCalls(t, "background", bg.Calls, []Call{{Tool: "Bash", Arg: "make e2e"}, {Tool: "SubagentHandback"}})
}

// The Task tools own the plan from the first TaskCreate after a TodoWrite,
// keyed by task id, until the next TodoWrite replaces it.
func TestClaudeTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write(t, path, `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"Plan it"}}
{"type":"assistant","timestamp":"2026-10-05T10:00:00Z","message":{"content":[{"type":"tool_use","id":"t","name":"TodoWrite","input":{"todos":[{"content":"Old","status":"pending"}]}}]}}
{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"content":[{"type":"tool_use","id":"a","name":"TaskCreate","input":{"subject":"One"}},{"type":"tool_use","id":"b","name":"TaskCreate","input":{"subject":"Two"}},{"type":"tool_use","id":"c","name":"TaskCreate","input":{"subject":"Three"}}]}}
{"type":"user","timestamp":"2026-10-05T10:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]},"toolUseResult":{"task":{"id":"7","subject":"One"}}}
{"type":"user","timestamp":"2026-10-05T10:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"ok"}]}}
{"type":"assistant","timestamp":"2026-10-05T10:00:03Z","message":{"content":[{"type":"tool_use","id":"d","name":"TaskUpdate","input":{"taskId":"7","status":"completed"}},{"type":"tool_use","id":"e","name":"TaskUpdate","input":{"taskId":"2","status":"in_progress"}},{"type":"tool_use","id":"f","name":"TaskUpdate","input":{"taskId":3,"status":"deleted"}}]}}
`)
	f := read(t, model.ProviderClaude, path)
	if want := []Step{{"One", StepDone}, {"Two", StepActive}}; !reflect.DeepEqual(f.Plan, want) {
		t.Errorf("plan = %+v", f.Plan)
	}
	appendFile(t, path, `{"type":"assistant","timestamp":"2026-10-05T10:00:04Z","message":{"content":[{"type":"tool_use","id":"g","name":"TodoWrite","input":{"todos":[{"content":"New","status":"in_progress"}]}},{"type":"tool_use","id":"h","name":"TaskUpdate","input":{"taskId":"2","status":"completed"}}]}}
`)
	f = read(t, model.ProviderClaude, path)
	if want := []Step{{"New", StepActive}}; !reflect.DeepEqual(f.Plan, want) {
		t.Errorf("plan after TodoWrite = %+v", f.Plan)
	}
}

func TestCodex(t *testing.T) {
	f := read(t, model.ProviderCodex, "testdata/codex/2026/10/05/rollout-2026-10-05T10-00-00-parent-thread.jsonl")
	if len(f.Turns) != 3 {
		t.Fatalf("turns = %+v", f.Turns)
	}
	t0, t1, t2 := f.Turns[0], f.Turns[1], f.Turns[2]
	if t0.Prompt != "Refactor the parser" || !t0.Start.Equal(at(0, 1)) || !t0.End.Equal(at(0, 41)) || t0.Reply != "Split the parser into two files." {
		t.Errorf("turn 0 = %+v", t0)
	}
	checkCalls(t, "turn 0", t0.Calls, []Call{
		{Tool: "update_plan"},
		{Tool: "exec_command", Arg: "rg parse", Failed: true},
		{Tool: "apply_patch", Arg: "parse.go"},
		{Tool: "exec", Arg: "go test ./...", Failed: true},
		{Tool: "spawn_agent"},
		{Tool: "wait_agent"},
	})
	if t1.Prompt != "Run it again" || !t1.End.Equal(at(1, 9)) {
		t.Errorf("turn 1 = %+v", t1)
	}
	checkCalls(t, "turn 1", t1.Calls, []Call{{Tool: "shell", Arg: "make run", Failed: true}})
	if t2.Prompt != "Check the logs" || !t2.End.IsZero() {
		t.Errorf("turn 2 = %+v", t2)
	}
	checkCalls(t, "turn 2", t2.Calls, []Call{{Tool: "shell", Arg: "tail -n 5 app.log", Running: true}})
	if want := []Step{{"Read the code", StepDone}, {"Split the parser", StepActive}, {"Run tests", StepPending}}; !reflect.DeepEqual(f.Plan, want) {
		t.Errorf("plan = %+v", f.Plan)
	}
	if len(f.Subagents) != 1 {
		t.Fatalf("subagents = %+v", f.Subagents)
	}
	s := f.Subagents[0]
	if s.ID != "c5" || s.Name != "docs_check" || s.Prompt != "Check the docs mention the new files." || !s.End.Equal(at(0, 30)) || s.Latest != "Docs are fine." {
		t.Errorf("subagent = %+v", s)
	}
	checkCalls(t, "subagent", s.Calls, []Call{{Tool: "exec", Arg: "rg parse docs/"}})
}

func TestPi(t *testing.T) {
	f := read(t, model.ProviderPi, "testdata/pi/2026-10-05T10-00-00-000Z_s1.jsonl")
	if len(f.Turns) != 2 || f.Plan != nil || f.Subagents != nil {
		t.Fatalf("feed = %+v", f)
	}
	t0, t1 := f.Turns[0], f.Turns[1]
	if t0.Prompt != "List the files" || !t0.End.Equal(at(0, 6)) || t0.Reply != "There is one file." {
		t.Errorf("turn 0 = %+v", t0)
	}
	checkCalls(t, "turn 0", t0.Calls, []Call{{Tool: "bash", Arg: "ls -la"}, {Tool: "read", Arg: "README.md", Failed: true}})
	if t1.Prompt != "Edit it" || !t1.End.IsZero() {
		t.Errorf("turn 1 = %+v", t1)
	}
	checkCalls(t, "turn 1", t1.Calls, []Call{{Tool: "edit", Arg: "a.go", Running: true}})
}

// The Gemini fixture follows chatRecordingService's format: a message is
// appended again whole when its tool calls finish, and tokens count once.
func TestGemini(t *testing.T) {
	f := read(t, model.ProviderGemini, "testdata/gemini/session-2026-10-05T10-00-3f2a9c1e.jsonl")
	if len(f.Turns) != 2 || f.Subagents != nil {
		t.Fatalf("feed = %+v", f)
	}
	t0, t1 := f.Turns[0], f.Turns[1]
	if t0.Prompt != "List the files" || !t0.End.Equal(at(0, 5)) || t0.Reply != "There is one file." {
		t.Errorf("turn 0 = %+v", t0)
	}
	checkCalls(t, "turn 0", t0.Calls, []Call{{Tool: "run_shell_command", Arg: "ls -la"}, {Tool: "read_file", Arg: "README.md", Failed: true}})
	if t1.Prompt != "Plan the edit" || !t1.End.IsZero() {
		t.Errorf("turn 1 = %+v", t1)
	}
	checkCalls(t, "turn 1", t1.Calls, []Call{{Tool: "write_todos"}, {Tool: "replace", Arg: "main.go", Running: true}})
	if want := []Step{{"Read main.go", StepDone}, {"Add the flag", StepActive}, {"Run the tests", StepPending}}; !reflect.DeepEqual(f.Plan, want) {
		t.Errorf("plan = %+v", f.Plan)
	}
	if got, want := f.Usage.Tokens(), (Tokens{Input: 1024 + 180, Output: 52 + 8, CacheRead: 4096 + 5120}); got != want {
		t.Errorf("usage = %+v, want %+v", got, want)
	}
}

func TestAntigravity(t *testing.T) {
	if !Reads(model.ProviderAntigravity) {
		t.Fatal("Reads(ProviderAntigravity) = false, want true")
	}
	f := read(t, model.ProviderAntigravity, "testdata/antigravity/brain/conv-main/.system_generated/logs/transcript_full.jsonl")
	if len(f.Turns) != 1 {
		t.Fatalf("turns = %+v", f.Turns)
	}
	t0 := f.Turns[0]
	if t0.Prompt != "Check notes.txt and run the check script." || !t0.Start.Equal(at(0, 0)) || !t0.End.Equal(at(0, 10)) ||
		t0.Reply != "Checked notes.txt and helper.go; check.sh exited 2." || t0.Errors() != 1 {
		t.Errorf("turn 0 = %+v", t0)
	}
	checkCalls(t, "turn 0", t0.Calls, []Call{
		{Tool: "read_file", Arg: "notes.txt"},
		{Tool: "run_command", Arg: "./check.sh", Failed: true},
		{Tool: "invoke_subagent"},
	})
	if len(f.Subagents) != 1 {
		t.Fatalf("subagents = %+v", f.Subagents)
	}
	sa := f.Subagents[0]
	if sa.Name != "Helper reader" || sa.Type != "research" || sa.Latest != "Helper looks fine." || sa.Running() {
		t.Errorf("subagent = %+v", sa)
	}
	checkCalls(t, "subagent", sa.Calls, []Call{{Tool: "read_file", Arg: "helper.go"}})
	wantModels := map[string]Tokens{
		"gemini-4-neon":    {Input: 2159, Output: 110, CacheRead: 6884},
		"claude-opus-5-5":  {Input: 1100, Output: 90, CacheRead: 18500},
		"gemini-3.8-flash": {Input: 400, Output: 35, CacheRead: 320},
	}
	if !reflect.DeepEqual(f.Usage.Models, wantModels) {
		t.Errorf("usage models:\n got %+v\nwant %+v", f.Usage.Models, wantModels)
	}
	if f.Usage.Model != "claude-opus-5-5" || f.Usage.Context != 10100 {
		t.Errorf("usage = %+v", f.Usage)
	}
	if _, ok := f.Usage.Cost(); ok {
		t.Error("Usage.Cost() = ok with unpriced gemini models, want false")
	}

	// Rewritten step dedupes in live Watch and CHECKPOINT clears context.
	b := newBuilder(model.ProviderAntigravity)
	var ag antigravity
	ag.line(b, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-05T10:00:01Z","model":"claude-opus-5-5-high","input_tokens":100,"cache_read_tokens":900,"output_tokens":10}`))
	ag.line(b, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-05T10:00:02Z","model":"claude-opus-5-5-high","input_tokens":100,"cache_read_tokens":900,"output_tokens":40}`))
	if got := b.usage.Models["claude-opus-5-5"]; got != (Tokens{Input: 100, Output: 40, CacheRead: 900}) || b.usage.Context != 1000 {
		t.Errorf("after rewritten step: %+v", b.usage)
	}
	ag.line(b, []byte(`{"step_index":2,"type":"CHECKPOINT","status":"DONE","created_at":"2026-10-05T10:00:03Z","input_tokens":100,"cache_read_tokens":900,"output_tokens":50}`))
	if b.usage.Context != 0 {
		t.Errorf("context after CHECKPOINT = %d, want 0", b.usage.Context)
	}
	if got := b.usage.Models["unknown model"]; got != (Tokens{Input: 100, Output: 50, CacheRead: 900}) {
		t.Errorf("CHECKPOINT tokens = %+v, want {Input:100 Output:50 CacheRead:900}", got)
	}
	if b.usage.Model != "claude-opus-5-5" {
		t.Errorf("active model after CHECKPOINT = %q, want claude-opus-5-5", b.usage.Model)
	}
}

// TestAntigravityWatchRewrite verifies that live Watch reparses same-inode
// rewrites with and without file growth.
func TestAntigravityWatchRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brain", "conv-w", ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	step := func(idx int, out int64) string {
		return `{"step_index":` + strconv.Itoa(idx) + `,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-05T10:00:01Z","model":"gemini-4-neon-high","input_tokens":100,"cache_read_tokens":0,"output_tokens":` + strconv.FormatInt(out, 10) + `}` + "\n"
	}
	t0 := time.Now().Add(-10 * time.Second)
	write(t, path, step(1, 10))
	if err := os.Chtimes(path, t0, t0); err != nil {
		t.Fatal(err)
	}
	s := newSession(model.ProviderAntigravity, path, false, time.Time{})
	s.poll()
	if got := s.b.feed().Usage.Tokens().Output; got != 10 {
		t.Fatalf("initial output = %d, want 10", got)
	}
	rewrite := func(data string, mtime time.Time) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(data); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	// Same-inode, same-size rewrite: 10 -> 20.
	rewrite(step(1, 20), t0.Add(time.Second))
	s.poll()
	if got := s.b.feed().Usage.Tokens().Output; got != 20 {
		t.Fatalf("same-size rewrite output = %d, want 20", got)
	}
	// Same-inode rewrite with growth: step 1 changes 20 -> 30 and step 2 adds 5.
	rewrite(step(1, 30)+step(2, 5), t0.Add(2*time.Second))
	s.poll()
	if got := s.b.feed().Usage.Tokens().Output; got != 35 {
		t.Fatalf("growing rewrite output = %d, want 35", got)
	}
}

func TestAntigravityWatchAcrossReadLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript_full.jsonl")
	first := "{\"step_index\":1,\"type\":\"PLANNER_RESPONSE\",\"model\":\"gemini-4-neon\",\"output_tokens\":123}\n"
	last := "{\"step_index\":2,\"type\":\"PLANNER_RESPONSE\",\"model\":\"gemini-4-neon\",\"output_tokens\":5}\n"
	write(t, path, first)
	s := newSession(model.ProviderAntigravity, path, false, time.Time{})
	check := func(want int64) {
		t.Helper()
		s.poll()
		if u := s.b.feed().Usage; u.Tokens().Output != want || u.Partial {
			t.Fatalf("output = %d, partial = %v, want %d and false", u.Tokens().Output, u.Partial, want)
		}
	}
	check(123)
	before := s.b
	padding := strings.Repeat(strings.Repeat(" ", 1023)+"\n", maxRead/1024)
	appendFile(t, path, padding+last)
	check(128)
	if s.b != before {
		t.Fatal("append replaced the builder")
	}

	first = strings.Replace(first, "123", "456", 1)
	write(t, path, first+padding+last)
	mtime := s.t.info.ModTime().Add(time.Second)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	check(461)
}

// TestAntigravityRevisionAddsToolCall verifies that an appended revision of an
// existing step_index that introduces tool calls records them and matches
// subsequent GENERIC results, while deduping already-recorded call IDs.
func TestAntigravityRevisionAddsToolCall(t *testing.T) {
	b := newBuilder(model.ProviderAntigravity)
	var ag antigravity
	ag.line(b, []byte(`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-10-05T10:00:00Z","content":"Read a.go"}`))
	// First write of step 1 has no tool calls yet.
	ag.line(b, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"RUNNING","created_at":"2026-10-05T10:00:01Z","model":"gemini-4-neon-high","input_tokens":100,"output_tokens":5}`))
	// Revision of step 1 supplies the first tool call.
	ag.line(b, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-05T10:00:02Z","model":"gemini-4-neon-high","input_tokens":100,"output_tokens":15,"tool_calls":[{"name":"read_file","args":{"Path":"/repo/a.go"}}]}`))
	// Second revision repeats call 0 and appends call 1.
	ag.line(b, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-05T10:00:02Z","model":"gemini-4-neon-high","input_tokens":100,"output_tokens":20,"tool_calls":[{"name":"read_file","args":{"Path":"/repo/a.go"}},{"name":"run_command","args":{"CommandLine":"go test"}}]}`))
	// GENERIC results for call 0 (ok) and call 1 (exit 1).
	ag.line(b, []byte(`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-10-05T10:00:03Z","content":"package a"}`))
	ag.line(b, []byte(`{"step_index":3,"type":"GENERIC","status":"DONE","created_at":"2026-10-05T10:00:04Z","content":"Command exited with code 1."}`))

	f := b.feed()
	if len(f.Turns) != 1 {
		t.Fatalf("turns = %+v", f.Turns)
	}
	checkCalls(t, "revised step", f.Turns[0].Calls, []Call{
		{Tool: "read_file", Arg: "a.go", Running: false, Failed: false},
		{Tool: "run_command", Arg: "go test", Running: false, Failed: true},
	})
}

// TestAntigravitySubagentCancellation verifies that agy's system cancellation
// message ends running subagents as failed even without a child final event.
func TestAntigravitySubagentCancellation(t *testing.T) {
	b := newBuilder(model.ProviderAntigravity)
	var ag antigravity
	ag.line(b, []byte(`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-10-05T10:00:00Z","content":"Run worker"}`))
	ag.line(b, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-05T10:00:01Z","model":"gemini-4-neon-high","input_tokens":100,"output_tokens":10,"tool_calls":[{"name":"invoke_subagent","args":{"Role":"Worker","TypeName":"research","Prompt":"Look up x"}}]}`))
	ag.line(b, []byte(`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-10-05T10:00:02Z","content":"Created the following subagent:\n{\"conversationId\":\"conv-child\"}"}`))
	if f := b.feed(); len(f.Subagents) != 1 || !f.Subagents[0].Running() {
		t.Fatalf("before cancel: subagents = %+v", f.Subagents)
	}
	ag.line(b, []byte(`{"step_index":3,"type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-10-05T10:00:05Z","content":"<SYSTEM_MESSAGE>\n[Message] timestamp=2026-10-05T10:00:05Z sender=system content=All your subagents and background tasks have been stopped.\n</SYSTEM_MESSAGE>"}`))
	f := b.feed()
	if len(f.Subagents) != 1 || f.Subagents[0].Running() || !f.Subagents[0].Failed || !f.Subagents[0].End.Equal(at(0, 5)) {
		t.Fatalf("after cancel: subagents = %+v", f.Subagents)
	}
}

func TestAntigravitySubagentCancellationBeforeResult(t *testing.T) {
	b := newBuilder(model.ProviderAntigravity)
	var ag antigravity
	ag.line(b, []byte(`{"step_index":0,"type":"USER_INPUT","created_at":"2026-10-05T10:00:00Z","content":"Run worker"}`))
	ag.line(b, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-10-05T10:00:01Z","tool_calls":[{"name":"invoke_subagent","args":{"Role":"Worker"}}]}`))
	ag.line(b, []byte(`{"step_index":2,"type":"SYSTEM_MESSAGE","created_at":"2026-10-05T10:00:02Z","content":"<SYSTEM_MESSAGE>\n[Message] sender=system content=All your subagents and background tasks have been stopped.\n</SYSTEM_MESSAGE>"}`))
	ag.line(b, []byte(`{"step_index":3,"type":"USER_INPUT","created_at":"2026-10-05T10:00:03Z","content":"Read a.go"}`))
	ag.line(b, []byte(`{"step_index":4,"type":"PLANNER_RESPONSE","created_at":"2026-10-05T10:00:04Z","tool_calls":[{"name":"read_file","args":{"Path":"/repo/a.go"}}]}`))
	ag.line(b, []byte(`{"step_index":5,"type":"GENERIC","status":"DONE","created_at":"2026-10-05T10:00:05Z","content":"package a"}`))

	f := b.feed()
	if len(f.Turns) != 2 || !f.Turns[0].End.Equal(at(0, 2)) {
		t.Fatalf("turns = %+v", f.Turns)
	}
	checkCalls(t, "canceled call", f.Turns[0].Calls, []Call{{Tool: "invoke_subagent", Failed: true}})
	checkCalls(t, "next call", f.Turns[1].Calls, []Call{{Tool: "read_file", Arg: "a.go"}})
}

func TestArg(t *testing.T) {
	for _, c := range []struct{ tool, input, want string }{
		{"Bash", `{"command":"  make\nsecond"}`, "make"},
		{"shell", `{"command":["bash","-lc","ls\nx"]}`, "ls"},
		{"Write", `{"file_path":"C:\\repo\\main.go"}`, "main.go"},
		{"Glob", `{"pattern":"**/*.go"}`, "**/*.go"},
		{"WebSearch", `{"query":"gio layout"}`, "gio layout"},
		{"WebFetch", `{"url":"https://example.com/a?b"}`, "example.com"},
		{"Bash", `{"command":"` + strings.Repeat("é", 200) + `"}`, strings.Repeat("é", 120)},
		{"mcp__x__y", `{"q":"1"}`, ""},
		{"Bash", `not json`, ""},
	} {
		b := newBuilder(model.ProviderClaude)
		b.call(time.Time{}, "", c.tool, arg(c.tool, []byte(c.input)))
		if got := b.turns[0].Calls[0].Arg; got != c.want {
			t.Errorf("%s %s: Arg = %q, want %q", c.tool, c.input, got, c.want)
		}
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, path, data string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(data); err != nil {
		t.Fatal(err)
	}
}

// Watch follows the file as it grows, holds a partial last line, tails a
// running subagent found by its meta.json, and starts over when the file
// is truncated.
func TestWatch(t *testing.T) {
	pollEvery = 5 * time.Millisecond
	defer func() { pollEvery = 500 * time.Millisecond }()
	src, err := os.ReadFile("testdata/claude/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(src), "\n")
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	subs := filepath.Join(dir, "s", "subagents")
	if err := os.MkdirAll(subs, 0o700); err != nil {
		t.Fatal(err)
	}
	meta, _ := os.ReadFile("testdata/claude/session/subagents/agent-fg1.meta.json")
	kid, _ := os.ReadFile("testdata/claude/session/subagents/agent-fg1.jsonl")
	kidLines := strings.SplitAfter(string(kid), "\n")
	write(t, filepath.Join(subs, "agent-fg1.meta.json"), string(meta))
	write(t, filepath.Join(subs, "agent-fg1.jsonl"), kidLines[0]+kidLines[1])

	feeds := make(chan Feed, 100)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	Watch(ctx, model.ProviderClaude, path, func(f Feed) { feeds <- f })
	wait := func(what string, ok func(Feed) bool) Feed {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case f := <-feeds:
				if ok(f) {
					return f
				}
			case <-deadline:
				t.Fatalf("no feed with %s", what)
			}
		}
	}
	wait("an empty feed for a missing file", func(f Feed) bool { return f.Provider == model.ProviderClaude && f.Turns == nil })

	// Up to the foreground spawn, then half of the next line.
	write(t, path, strings.Join(lines[:11], "")+lines[11][:20])
	f := wait("a running foreground subagent", func(f Feed) bool {
		return len(f.Subagents) == 1 && len(f.Subagents[0].Calls) == 1 && f.Subagents[0].Running()
	})
	if f.Subagents[0].Calls[0].Arg != "Login(" || len(f.Turns[0].Calls) != 4 {
		t.Fatalf("feed = %+v", f)
	}
	appendFile(t, filepath.Join(subs, "agent-fg1.jsonl"), kidLines[2]+kidLines[3])
	wait("the subagent's reply", func(f Feed) bool { return len(f.Subagents) == 1 && f.Subagents[0].Latest == "Found 3 callers." })

	appendFile(t, path, lines[11][20:]+strings.Join(lines[12:], ""))
	wait("the whole session", func(f Feed) bool { return len(f.Turns) == 2 && len(f.Subagents) == 2 })

	write(t, path, lines[1])
	wait("a fresh read after truncation", func(f Feed) bool { return len(f.Turns) == 1 && f.Turns[0].Calls == nil && f.Subagents == nil })

	cancel()
	time.Sleep(20 * time.Millisecond)
	appendFile(t, path, lines[3])
	time.Sleep(20 * time.Millisecond)
	select {
	case f := <-feeds:
		t.Fatalf("feed after cancel: %+v", f)
	default:
	}
}

// The first read takes the file's last 8 MiB, from the first whole line;
// each later poll reads at most 8 MiB more.
func TestReadLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.jsonl")
	filler := func(n int) string {
		var b strings.Builder
		for b.Len() < n {
			b.WriteString(`{"type":"filler","pad":"` + strings.Repeat("x", 100) + `"}` + "\n")
		}
		return b.String()
	}
	prompt := func(s string) string {
		return `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"` + s + `"}}` + "\n"
	}
	write(t, path, prompt("too early")+filler(maxRead+1000)+prompt("kept"))
	s := newSession(model.ProviderClaude, path, false, time.Time{})
	s.poll()
	if f := s.b.feed(); len(f.Turns) != 1 || f.Turns[0].Prompt != "kept" || !f.Usage.Partial {
		t.Fatalf("turns = %+v, usage partial %v", f.Turns, f.Usage.Partial)
	}
	appendFile(t, path, filler(maxRead+1000)+prompt("later"))
	s.poll()
	if n := len(s.b.feed().Turns); n != 1 {
		t.Fatalf("one poll read past 8 MiB: %d turns", n)
	}
	s.poll()
	if f := s.b.feed(); len(f.Turns) != 2 || f.Turns[1].Prompt != "later" {
		t.Fatalf("turns = %+v", f.Turns)
	}
}

// A partial line past 4 MiB is dropped, and reading resumes after its newline.
func TestLongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write(t, path, "")
	s := newSession(model.ProviderClaude, path, false, time.Time{})
	for range 3 {
		appendFile(t, path, strings.Repeat("y", 2<<20))
		s.poll()
		if len(s.t.part) > maxLine {
			t.Fatalf("holding %d bytes of one line", len(s.t.part))
		}
	}
	appendFile(t, path, "end of it\n"+`{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"next"}}`+"\n")
	s.poll()
	if f := s.b.feed(); len(f.Turns) != 1 || f.Turns[0].Prompt != "next" {
		t.Fatalf("turns = %+v", f.Turns)
	}
}

// Only the last maxTurns turns are kept, with no call ids of the dropped ones.
func TestTurnLimit(t *testing.T) {
	b := newBuilder(model.ProviderPi)
	for i := range maxTurns + 10 {
		b.prompt(at(0, 0), "p"+strconv.Itoa(i))
		b.call(at(0, 0), "c"+strconv.Itoa(i), "bash", "")
	}
	f := b.feed()
	if len(f.Turns) != maxTurns || f.Turns[0].Prompt != "p10" || len(b.calls) != maxTurns {
		t.Fatalf("%d turns from %q, %d call ids", len(f.Turns), f.Turns[0].Prompt, len(b.calls))
	}
	if b.result("c0", true) || !b.result("c59", true) || !b.feed().Turns[maxTurns-1].Calls[0].Failed {
		t.Fatal("results of dropped and kept calls")
	}
}

// Garbage, wrong types and unknown entries are skipped.
func TestBadInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.jsonl")
	write(t, path, "not json\n{}\n[1,2]\n{\"type\":\"user\",\"message\":{\"content\":5}}\n{\"type\":\"assistant\",\"message\":{\"content\":\"x\"}}\n"+
		"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call_output\",\"call_id\":\"nope\",\"output\":{\"success\":false}}}\n"+
		"{\"type\":\"message\",\"message\":{\"role\":\"toolResult\",\"toolCallId\":\"nope\"}}\n")
	for _, p := range []model.Provider{model.ProviderClaude, model.ProviderCodex, model.ProviderPi} {
		read(t, p, path)
	}
}

// A result that comes after its turn ended updates only the call; agent
// activity after an aborted turn starts a turn without a prompt.
func TestLateResults(t *testing.T) {
	for _, c := range []struct {
		provider model.Provider
		lines    string
	}{
		{model.ProviderClaude, `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"one"}}
{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"content":[{"type":"tool_use","id":"a","name":"Bash","input":{}}]}}
{"type":"system","subtype":"turn_duration","timestamp":"2026-10-05T10:00:02Z"}
{"type":"user","timestamp":"2026-10-05T10:00:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]}}
{"type":"user","timestamp":"2026-10-05T10:01:00Z","message":{"content":"two"}}
{"type":"assistant","timestamp":"2026-10-05T10:01:01Z","message":{"content":[{"type":"tool_use","id":"b","name":"Bash","input":{}}]}}
{"type":"user","timestamp":"2026-10-05T10:01:02Z","message":{"content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}
{"type":"user","timestamp":"2026-10-05T10:01:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"x","is_error":true}]}}
{"type":"assistant","timestamp":"2026-10-05T10:01:04Z","message":{"content":[{"type":"text","text":"later"}],"stop_reason":"end_turn"}}
`},
		{model.ProviderCodex, `{"timestamp":"2026-10-05T10:00:00Z","type":"event_msg","payload":{"type":"task_started"}}
{"timestamp":"2026-10-05T10:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"one"}]}}
{"timestamp":"2026-10-05T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"a","arguments":"{}"}}
{"timestamp":"2026-10-05T10:00:02Z","type":"event_msg","payload":{"type":"task_complete"}}
{"timestamp":"2026-10-05T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"a","output":"ok"}}
{"timestamp":"2026-10-05T10:01:00Z","type":"event_msg","payload":{"type":"task_started"}}
{"timestamp":"2026-10-05T10:01:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"two"}]}}
{"timestamp":"2026-10-05T10:01:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":"{}"}}
{"timestamp":"2026-10-05T10:01:02Z","type":"event_msg","payload":{"type":"turn_aborted"}}
{"timestamp":"2026-10-05T10:01:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"x"}}
{"timestamp":"2026-10-05T10:01:04Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"later"}]}}
{"timestamp":"2026-10-05T10:01:04Z","type":"event_msg","payload":{"type":"task_complete"}}
`},
		{model.ProviderPi, `{"type":"message","timestamp":"2026-10-05T10:00:00Z","message":{"role":"user","content":"one"}}
{"type":"message","timestamp":"2026-10-05T10:00:01Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"a","name":"bash","arguments":{}}],"stopReason":"toolUse"}}
{"type":"message","timestamp":"2026-10-05T10:00:02Z","message":{"role":"toolResult","toolCallId":"a"}}
{"type":"message","timestamp":"2026-10-05T10:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop"}}
{"type":"message","timestamp":"2026-10-05T10:00:03Z","message":{"role":"toolResult","toolCallId":"a"}}
{"type":"message","timestamp":"2026-10-05T10:01:00Z","message":{"role":"user","content":"two"}}
{"type":"message","timestamp":"2026-10-05T10:01:01Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"b","name":"bash","arguments":{}}],"stopReason":"toolUse"}}
{"type":"message","timestamp":"2026-10-05T10:01:02Z","message":{"role":"assistant","content":[],"stopReason":"aborted"}}
{"type":"message","timestamp":"2026-10-05T10:01:03Z","message":{"role":"toolResult","toolCallId":"b","isError":true}}
{"type":"message","timestamp":"2026-10-05T10:01:04Z","message":{"role":"assistant","content":[{"type":"text","text":"later"}],"stopReason":"stop"}}
`},
	} {
		path := filepath.Join(t.TempDir(), "s.jsonl")
		write(t, path, c.lines)
		f := read(t, c.provider, path)
		if len(f.Turns) != 3 {
			t.Errorf("%s: turns = %+v", c.provider, f.Turns)
			continue
		}
		one, two, three := f.Turns[0], f.Turns[1], f.Turns[2]
		if !one.End.Equal(at(0, 2)) || one.Calls[0].Running {
			t.Errorf("%s: turn one = %+v", c.provider, one)
		}
		if !two.End.Equal(at(1, 2)) || !two.Calls[0].Failed || two.Calls[0].Running {
			t.Errorf("%s: turn two = %+v", c.provider, two)
		}
		if three.Prompt != "" || three.Reply != "later" || !three.Start.Equal(at(1, 4)) {
			t.Errorf("%s: turn three = %+v", c.provider, three)
		}
	}
}

// A subagent's file that shows up after the parent recorded its end is
// read once, if it comes within lookFor.
func TestLateChildFile(t *testing.T) {
	pollEvery, lookFor = 5*time.Millisecond, 300*time.Millisecond
	defer func() { pollEvery, lookFor = 500*time.Millisecond, 30*time.Second }()
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	spawn := func(id, agent string) string {
		return `{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"Agent","input":{"description":"d"}}]}}
{"type":"user","timestamp":"2026-10-05T10:00:05Z","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"done"}]},"toolUseResult":{"agentId":"` + agent + `","status":"completed"}}
`
	}
	write(t, path, `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"go"}}`+"\n"+spawn("a", "soon")+spawn("b", "never"))
	subs := filepath.Join(dir, "s", "subagents")
	if err := os.MkdirAll(subs, 0o700); err != nil {
		t.Fatal(err)
	}
	child := `{"type":"assistant","timestamp":"2026-10-05T10:00:02Z","isSidechain":true,"message":{"content":[{"type":"tool_use","id":"k","name":"Bash","input":{"command":"ls"}}]}}` + "\n"
	feeds := make(chan Feed, 100)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	Watch(ctx, model.ProviderClaude, path, func(f Feed) { feeds <- f })
	<-feeds
	write(t, filepath.Join(subs, "agent-soon.jsonl"), child)
	deadline := time.After(5 * time.Second)
	for got := false; !got; {
		select {
		case f := <-feeds:
			got = len(f.Subagents) == 2 && len(f.Subagents[0].Calls) == 1
		case <-deadline:
			t.Fatal("the late file was not read")
		}
	}
	time.Sleep(2 * lookFor)
	write(t, filepath.Join(subs, "agent-never.jsonl"), child)
	appendFile(t, filepath.Join(subs, "agent-soon.jsonl"), child)
	time.Sleep(lookFor / 2)
	select {
	case f := <-feeds:
		t.Fatalf("a file read after the look ended: %+v", f.Subagents)
	default:
	}
}

// lateChildSession is a parent whose one subagent ended before its file
// appeared, and the path that file will have.
func lateChildSession(t *testing.T, look time.Duration) (*session, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	write(t, path, `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"go"}}
{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"content":[{"type":"tool_use","id":"a","name":"Agent","input":{"description":"d"}}]}}
{"type":"user","timestamp":"2026-10-05T10:00:05Z","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"done"}]},"toolUseResult":{"agentId":"x","status":"completed"}}
`)
	subs := filepath.Join(dir, "s", "subagents")
	if err := os.MkdirAll(subs, 0o700); err != nil {
		t.Fatal(err)
	}
	s := newSession(model.ProviderClaude, path, false, time.Time{})
	s.look = look
	return s, filepath.Join(subs, "agent-x.jsonl")
}

const lateChild = `{"type":"assistant","timestamp":"2026-10-05T10:00:02Z","isSidechain":true,"message":{"content":[{"type":"tool_use","id":"k","name":"Bash","input":{"command":"ls"}}]}}` + "\n"

// A file written after the look ended is not read, even when no poll ran
// between the end of the look and the write (ENG-4006).
func TestLateChildAfterLook(t *testing.T) {
	s, child := lateChildSession(t, 50*time.Millisecond)
	s.poll()
	time.Sleep(100 * time.Millisecond)
	write(t, child, lateChild)
	s.poll()
	if f := s.b.feed(); len(f.Subagents[0].Calls) != 0 {
		t.Fatalf("a file read after the look ended: %+v", f.Subagents)
	}
}

// A file written within the look is read, even when the first poll after
// the write comes after the look ended.
func TestLateChildPolledAfterLook(t *testing.T) {
	s, child := lateChildSession(t, 50*time.Millisecond)
	s.poll()
	write(t, child, lateChild)
	time.Sleep(100 * time.Millisecond)
	s.poll()
	if f := s.b.feed(); len(f.Subagents[0].Calls) != 1 {
		t.Fatalf("the late file was not read: %+v", f.Subagents)
	}
}

// A poll that finds the file created but not yet written does not count as
// its read: the lines written next are read (ENG-4006).
func TestLateChildEmptyFirstRead(t *testing.T) {
	s, child := lateChildSession(t, time.Minute)
	write(t, child, "")
	s.poll()
	write(t, child, lateChild)
	s.poll()
	if f := s.b.feed(); len(f.Subagents[0].Calls) != 1 {
		t.Fatalf("the late file was not read: %+v", f.Subagents)
	}
}

// A TaskCreate result that comes after a TodoWrite replaced the plan does
// not rename a newer task.
func TestStaleTaskCreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write(t, path, `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"go"}}
{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"content":[{"type":"tool_use","id":"a","name":"TaskCreate","input":{"subject":"Old"}},{"type":"tool_use","id":"t","name":"TodoWrite","input":{"todos":[]}},{"type":"tool_use","id":"b","name":"TaskCreate","input":{"subject":"New"}}]}}
{"type":"user","timestamp":"2026-10-05T10:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]},"toolUseResult":{"task":{"id":"9"}}}
{"type":"assistant","timestamp":"2026-10-05T10:00:03Z","message":{"content":[{"type":"tool_use","id":"c","name":"TaskUpdate","input":{"taskId":"1","status":"completed"}}]}}
`)
	if f := read(t, model.ProviderClaude, path); !reflect.DeepEqual(f.Plan, []Step{{"New", StepDone}}) {
		t.Errorf("plan = %+v", f.Plan)
	}
}

// A handback's result ends its subagent, never a newer turn of its file.
func TestLateHandback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write(t, path, `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"one"}}
{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"content":[{"type":"tool_use","id":"h","name":"SubagentHandback","input":{"message":"report"}}]}}
{"type":"user","timestamp":"2026-10-05T10:01:00Z","message":{"content":"two"}}
{"type":"assistant","timestamp":"2026-10-05T10:01:01Z","message":{"content":[{"type":"tool_use","id":"b","name":"Bash","input":{}}]}}
{"type":"user","timestamp":"2026-10-05T10:01:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"h","content":"ok"}]}}
`)
	s := newSession(model.ProviderClaude, path, false, time.Time{})
	s.poll()
	if f := s.b.feed(); len(f.Turns) != 2 || !f.Turns[1].End.IsZero() {
		t.Fatalf("turns = %+v", f.Turns)
	}
	sub := &sub{Subagent: Subagent{Start: at(0, 0)}, kid: s}
	if v := sub.view(); !v.End.Equal(at(1, 2)) || v.Latest != "report" {
		t.Errorf("subagent = %+v", v)
	}
}

// A forked Codex child's copy of its parent's turns, started before the
// spawn, neither ends the subagent nor adds calls, whatever their times.
func TestForkedChild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "child.jsonl")
	write(t, path, `{"timestamp":"2026-10-05T10:00:01Z","type":"event_msg","payload":{"type":"task_started"}}
{"timestamp":"2026-10-05T10:00:20Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"x","arguments":"{}"}}
{"timestamp":"2026-10-05T10:00:20Z","type":"event_msg","payload":{"type":"task_complete"}}
`)
	s := newSession(model.ProviderCodex, path, true, time.Time{})
	s.poll()
	sub := &sub{Subagent: Subagent{Start: at(0, 10)}, kid: s}
	if v := sub.view(); !v.Running() || len(v.Calls) != 0 {
		t.Errorf("subagent = %+v", v)
	}
}

// A Workflow call is a row for its run, and each agent it starts, found by
// the meta.json under subagents/workflows/<run id>/, a row after it. An
// agent still running when the run stops ends with it.
func TestClaudeWorkflow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	write(t, path, `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"scope it"}}
{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"content":[{"type":"tool_use","id":"wf","name":"Workflow","input":{"script":"export const meta = {}"}}],"stop_reason":"tool_use"}}
{"type":"user","timestamp":"2026-10-05T10:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"wf","content":"started"}]},"toolUseResult":{"status":"async_launched","taskId":"w1","taskType":"local_workflow","workflowName":"one-build-design","runId":"wf_1"}}
{"type":"assistant","timestamp":"2026-10-05T10:00:03Z","message":{"content":[{"type":"text","text":"Running."}],"stop_reason":"end_turn"}}
{"type":"user","timestamp":"2026-10-05T10:05:00Z","message":{"content":"<task-notification>\n<task-id>w1</task-id>\n<status>killed</status>\n</task-notification>"},"origin":{"kind":"task-notification"}}
`)
	run := filepath.Join(dir, "s", "subagents", "workflows", "wf_1")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	agent := func(id, label, ts, stop string) {
		write(t, filepath.Join(run, "agent-"+id+".meta.json"), `{"agentType":"general-purpose","description":"`+label+`","toolUseId":"wf","workflowPhase":"Investigate"}`)
		write(t, filepath.Join(run, "agent-"+id+".jsonl"), `{"type":"user","timestamp":"2026-10-05T10:0`+ts+`Z","isSidechain":true,"message":{"content":"look"}}
{"type":"assistant","timestamp":"2026-10-05T10:0`+ts+`Z","isSidechain":true,"message":{"content":[{"type":"tool_use","id":"g`+id+`","name":"Grep","input":{"pattern":"x"}}],"stop_reason":"tool_use"}}
{"type":"user","timestamp":"2026-10-05T10:0`+ts+`Z","isSidechain":true,"message":{"content":[{"type":"tool_result","tool_use_id":"g`+id+`","content":"ok"}]}}
{"type":"assistant","timestamp":"2026-10-05T10:0`+ts+`Z","isSidechain":true,"message":{"content":[{"type":"text","text":"done `+id+`"}],"stop_reason":"`+stop+`"}}
`)
	}
	agent("a1", "research:wallets@opus-5-5", "1:00", "end_turn")
	agent("a2", "research:routes@opus-5-5", "2:00", "tool_use")
	s := newSession(model.ProviderClaude, path, false, time.Time{})
	s.poll()
	f := s.b.feed()
	if len(f.Subagents) != 3 {
		t.Fatalf("subagents = %+v", f.Subagents)
	}
	w, a1, a2 := f.Subagents[0], f.Subagents[1], f.Subagents[2]
	if w.Name != "one-build-design" || w.Type != "workflow" || !w.End.Equal(at(5, 0)) {
		t.Errorf("workflow = %+v", w)
	}
	if a1.Name != "research:wallets@opus-5-5" || a1.Type != "general-purpose" || !a1.Start.Equal(at(1, 0)) || !a1.End.Equal(at(1, 0)) || a1.Latest != "done a1" {
		t.Errorf("finished agent = %+v", a1)
	}
	checkCalls(t, "finished agent", a1.Calls, []Call{{Tool: "Grep", Arg: "x"}})
	if !a2.Start.Equal(at(2, 0)) || !a2.End.Equal(at(5, 0)) {
		t.Errorf("stopped agent = %+v", a2)
	}
	if got := f.Turns[0].Subagents; !reflect.DeepEqual(got, []int{0, 1, 2}) {
		t.Errorf("turn subagents = %v", got)
	}
}

func TestSubagentModelCaptured(t *testing.T) {
	t.Run("claude", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.jsonl")
		write(t, path, `{"type":"user","timestamp":"2026-10-05T10:00:00Z","message":{"content":"check"}}
{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"content":[{"type":"tool_use","id":"sub1","name":"Agent","input":{"description":"Explore","subagent_type":"Explore","model":"sonnet","prompt":"look"}},{"type":"tool_use","id":"sub2","name":"Agent","input":{"description":"Inherited","subagent_type":"Explore","model":"inherit","prompt":"look"}}],"stop_reason":"tool_use"}}
`)
		f := read(t, model.ProviderClaude, path)
		if len(f.Subagents) != 2 || f.Subagents[0].Model != "sonnet" || f.Subagents[1].Model != "" {
			t.Fatalf("claude subagents = %+v, want [sonnet, \"\"]", f.Subagents)
		}
	})

	t.Run("codex", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		write(t, path, `{"timestamp":"2026-10-05T10:00:00Z","type":"event_msg","payload":{"type":"task_started"}}
{"timestamp":"2026-10-05T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","call_id":"c1","arguments":"{\"task_name\":\"auditor\",\"agent_type\":\"worker\",\"model\":\"gpt-5.4-mini\",\"message\":\"check\"}"}}
{"timestamp":"2026-10-05T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","call_id":"c2","arguments":"{\"task_name\":\"inherited\",\"agent_type\":\"worker\",\"model\":\"inherit\",\"message\":\"check\"}"}}
`)
		f := read(t, model.ProviderCodex, path)
		if len(f.Subagents) != 2 || f.Subagents[0].Model != "gpt-5.4-mini" || f.Subagents[1].Model != "" {
			t.Fatalf("codex subagents = %+v, want [gpt-5.4-mini, \"\"]", f.Subagents)
		}
	})

	t.Run("antigravity", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "transcript_full.jsonl")
		write(t, path, `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-10-05T10:00:00Z","content":"check"}
{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-05T10:00:01Z","model":"gemini-4-neon-high","tool_calls":[{"name":"invoke_subagent","args":{"Role":"Researcher","TypeName":"research","Model":"pro","Prompt":"scan"}},{"name":"invoke_subagent","args":{"Role":"Same","TypeName":"research","Model":"inherit","Prompt":"scan"}}]}
`)
		f := read(t, model.ProviderAntigravity, path)
		if len(f.Subagents) != 2 || f.Subagents[0].Model != "pro" || f.Subagents[1].Model != "" {
			t.Fatalf("antigravity subagents = %+v, want [pro, \"\"]", f.Subagents)
		}
	})

	t.Run("managed-chat", func(t *testing.T) {
		turnID := "t1"
		f := Chat(managed.Snapshot{
			Provider: model.ProviderAntigravity,
			Turns:    []managed.TurnSummary{{ID: turnID, RequestText: "check", StartedAt: "2026-10-05T10:00:00Z"}},
			Content: []managed.Item{
				{
					ID: "i1", Kind: managed.KindToolCall, TurnID: &turnID, CreatedAt: "2026-10-05T10:00:01Z",
					Tool: &managed.ToolCall{
						CallID: "c1", ToolName: "Agent", Status: "running",
						Input: json.RawMessage(`{"description":"Codebase Researcher","subagent_type":"research","model":"pro","prompt":"scan"}`),
					},
				},
				{
					ID: "i2", Kind: managed.KindToolCall, TurnID: &turnID, CreatedAt: "2026-10-05T10:00:02Z",
					Tool: &managed.ToolCall{
						CallID: "c2", ToolName: "Agent", Status: "running",
						Input: json.RawMessage(`{"description":"Same","subagent_type":"research","model":"inherit","prompt":"scan"}`),
					},
				},
			},
		})
		if len(f.Subagents) != 2 || f.Subagents[0].Model != "pro" || f.Subagents[1].Model != "" {
			t.Fatalf("managed chat subagents = %+v, want [pro, \"\"]", f.Subagents)
		}
	})

	t.Run("child-unknown-model", func(t *testing.T) {
		root := t.TempDir()
		parent := filepath.Join(root, "brain", "conv-main", ".system_generated", "logs", "transcript_full.jsonl")
		child := filepath.Join(root, "brain", "conv-sub", ".system_generated", "logs", "transcript_full.jsonl")
		for _, p := range []string{parent, child} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		write(t, parent, `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-10-05T10:00:00Z","content":"check"}
{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-05T10:00:01Z","model":"gemini-4-neon-high","tool_calls":[{"name":"invoke_subagent","args":{"Role":"Helper","TypeName":"research","Prompt":"scan"}}]}
{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-10-05T10:00:02Z","content":"Created the following subagent:\n{\n  \"conversationId\": \"conv-sub\"\n}"}
`)
		write(t, child, `{"step_index":0,"type":"CHECKPOINT","status":"DONE","created_at":"2026-10-05T10:00:03Z","input_tokens":100,"output_tokens":20}
`)
		f := read(t, model.ProviderAntigravity, parent)
		if len(f.Subagents) != 1 || f.Subagents[0].Model != "" {
			t.Fatalf("subagent with only unknown model usage = %+v, want empty Model", f.Subagents)
		}
	})
}
