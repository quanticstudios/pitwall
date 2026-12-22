package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/errlog"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// refusedCall is a Claude Code transcript's lines for a call with id that
// the hook at /h/gate.py refused at at.
func refusedCall(id, command string, at time.Time) string {
	ts := at.UTC().Format(time.RFC3339Nano)
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q}}]}}
{"type":"user","timestamp":%q,"cwd":"/home/u/repo","toolDenialKind":"permission-rule","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"is_error":true,"content":"PreToolUse:Bash hook error: [python3 /h/gate.py]: Blocked: load the git:commit skill first."}]}}
`, ts, id, command, ts, id)
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	must(t, err)
	_, err = f.WriteString(text)
	must(t, err)
	must(t, f.Close())
}

func refusalDaemon(t *testing.T, path string) (*Daemon, *errlog.Log) {
	t.Helper()
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Workspaces: []model.Workspace{{ID: "w", Name: "fix", Path: "/home/u/repo", Tabs: []model.Tab{{ID: "t", Layout: &layout.Node{Pane: "a"}}}, ActiveTab: "t"}},
		Panes:      []model.Pane{{ID: "a", WorkspaceID: "w", Cwd: "/home/u/repo"}},
	}
	o := f.options()
	o.Derive, o.SessionID = agent.Derive, agent.SessionID
	l, err := errlog.Open(path)
	must(t, err)
	o.Errors = l
	d, err := NewWith(o)
	must(t, err)
	t.Cleanup(d.refusalJobs.Wait)
	return d, l
}

// loggedRefusals waits for errors.jsonl to hold want refusals, and a
// moment for one too many.
func loggedRefusals(t *testing.T, path string, want int) []errlog.Event {
	t.Helper()
	read := func() (out []errlog.Event) {
		evs, err := errlog.Read(path, time.Time{})
		must(t, err)
		for _, e := range evs {
			if e.Kind == errlog.Refusal {
				out = append(out, e)
			}
		}
		return out
	}
	for start := time.Now(); len(read()) < want && time.Since(start) < 5*time.Second; time.Sleep(5 * time.Millisecond) {
	}
	time.Sleep(50 * time.Millisecond)
	got := read()
	if len(got) != want {
		t.Fatalf("%d refusals, want %d: %+v", len(got), want, got)
	}
	return got
}

// TestRefusalsLogged: a refused call reaches errors.jsonl once, a
// subagent's too, also when a new daemon resumes the session.
func TestRefusalsLogged(t *testing.T) {
	dir := t.TempDir()
	path, main := filepath.Join(dir, "errors.jsonl"), filepath.Join(dir, "p", "s1.jsonl")
	sub := filepath.Join(dir, "p", "s1", "subagents", "agent-ab12.jsonl")
	event := func(d *Daemon, ev, more string) {
		t.Helper()
		hookJSON(t, d, fmt.Sprintf(`{"session_id":"s1","transcript_path":%q,"cwd":"/home/u/repo","hook_event_name":%q,"tool_name":"Bash"%s}`, main, ev, more))
	}
	t0 := time.Now().Add(-time.Minute)
	d, l := refusalDaemon(t, path)
	event(d, "UserPromptSubmit", `,"prompt":"go"`)
	appendFile(t, main, refusedCall("toolu_1", "git commit -m 'TOKEN=hunter2hunter2'", t0))
	event(d, "PreToolUse", "")
	e := loggedRefusals(t, path, 1)[0]
	if e.Tool != "Bash" || e.Command != "git commit -m 'TOKEN=[redacted]'" || e.Hook != "gate.py" || e.Output != "Blocked: load the git:commit skill first." ||
		e.Call != "toolu_1" || e.Tab != "w" || e.Name != "fix" || e.Pane != "a" || e.Provider != "claude" || e.Cwd != "/home/u/repo" || !e.Turn.IsZero() || !e.T.Equal(t0.UTC().Truncate(time.Millisecond)) {
		t.Errorf("refusal %+v", e)
	}
	// The same file with nothing new, then a line still being written.
	event(d, "PreToolUse", "")
	half := refusedCall("toolu_2", "git commit -m two", t0.Add(time.Second))
	appendFile(t, main, half[:len(half)-20])
	event(d, "PreToolUse", "")
	loggedRefusals(t, path, 1)
	appendFile(t, main, half[len(half)-20:])
	event(d, "Stop", "")
	loggedRefusals(t, path, 2)

	// A subagent's hook names the main session's file and its own id. Its
	// last refusal has no hook after it: the main session's next one finds it.
	event(d, "PreToolUse", `,"agent_id":"ab12"`)
	appendFile(t, sub, refusedCall("toolu_3", "git commit -m three", t0.Add(2*time.Second)))
	event(d, "PostToolUse", "")
	loggedRefusals(t, path, 3)

	// A new daemon: what is logged stays logged once, and what happened
	// while none ran is found.
	l.Close(time.Second)
	appendFile(t, main, refusedCall("toolu_4", "git commit -m four", t0.Add(3*time.Second)))
	appendFile(t, sub, refusedCall("toolu_5", "git commit -m five", t0.Add(4*time.Second)))
	d, l = refusalDaemon(t, path)
	event(d, "SessionStart", `,"source":"resume"`)
	evs := loggedRefusals(t, path, 5)
	// A fork copies the lines into a file of its own.
	b, err := os.ReadFile(main)
	must(t, err)
	fork := filepath.Join(dir, "p", "s2.jsonl")
	appendFile(t, fork, string(b))
	hookJSON(t, d, fmt.Sprintf(`{"session_id":"s2","transcript_path":%q,"hook_event_name":"SessionStart","source":"resume"}`, fork))
	loggedRefusals(t, path, 5)
	l.Close(time.Second)
	if g := errlog.Groups(evs); len(g) != 1 || g[0].Count != 5 || g[0].Sig != "Refused by a hook: gate.py: Blocked: load the git:commit skill first." {
		t.Errorf("groups %+v", g)
	}
}

// TestRefusalsReadTail: the first look at a long transcript reads its
// end, and later ones only what it gained.
func TestRefusalsReadTail(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "s1.jsonl")
	filler := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + strings.Repeat("x", 1000) + `"}]}}` + "\n"
	now := time.Now()
	appendFile(t, main, refusedCall("old", "a", now.Add(-time.Hour))+strings.Repeat(filler, 5000)+refusedCall("new", "b", now))
	var r refusalScan
	scan := func(want string, most int64) {
		t.Helper()
		before, ids := r.read, ""
		for _, c := range r.scan(model.ProviderClaude, main, "", filepath.Join(dir, "errors.jsonl")) {
			ids += c.ID
		}
		if n := r.read - before; ids != want || n > most {
			t.Errorf("found %q and read %d bytes, want %q and at most %d", ids, n, want, most)
		}
	}
	scan("new", refusalTail)
	scan("", 0)
	line := refusedCall("next", "c", now)
	appendFile(t, main, line)
	scan("next", int64(len(line)))
	// A file written anew is read from its start again.
	must(t, os.WriteFile(main, []byte(line+refusedCall("again", "d", now)), 0o600))
	scan("again", refusalTail)
}

// TestRepeatedRefusal: refusals for one reason in a row flag the pane, and
// one found after a call that worked does not start a run.
func TestRepeatedRefusal(t *testing.T) {
	dir := t.TempDir()
	path, main := filepath.Join(dir, "errors.jsonl"), filepath.Join(dir, "s1.jsonl")
	d, l := refusalDaemon(t, path)
	defer l.Close(time.Second)
	event := func(ev string) {
		t.Helper()
		must(t, d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude,
			Payload: fmt.Appendf(nil, `{"session_id":"s1","transcript_path":%q,"hook_event_name":%q,"tool_name":"Bash","prompt":"go"}`, main, ev)}))
	}
	repeats := func(want int) {
		t.Helper()
		d.mu.Lock()
		defer d.mu.Unlock()
		if a := d.attended()[0]; a.Repeats != want || want > 0 && a.Repeating != "Refused by a hook: gate.py: Blocked: load the git:commit skill first." {
			t.Fatalf("repeats %d %q, want %d", a.Repeats, a.Repeating, want)
		}
	}
	event("UserPromptSubmit")
	n := 0
	refuse := func(times int, at time.Time) {
		t.Helper()
		for range times {
			n++
			appendFile(t, main, refusedCall(fmt.Sprint("toolu_", n), fmt.Sprint("git commit -m ", n), at))
		}
		event("PreToolUse")
		loggedRefusals(t, path, n)
	}
	refuse(repeatAfter-1, time.Now())
	repeats(0)
	refuse(1, time.Now())
	repeats(repeatAfter)
	late := time.Now()
	time.Sleep(2 * time.Millisecond) // a call in the same millisecond may be from after it
	event("PostToolUse")
	repeats(0)
	refuse(repeatAfter, late)
	repeats(0)
	// Nor does one from before this turn, as a resumed session's file has.
	refuse(repeatAfter, time.Now().Add(-time.Hour))
	repeats(0)
	refuse(repeatAfter, time.Now())
	repeats(repeatAfter)
}

// TestRefusalFoundAtStop: a refusal that only the turn's end finds keeps
// its turn, and one from before the turn has none.
func TestRefusalFoundAtStop(t *testing.T) {
	dir := t.TempDir()
	path, main := filepath.Join(dir, "errors.jsonl"), filepath.Join(dir, "s1.jsonl")
	d, l := refusalDaemon(t, path)
	event := func(ev string) {
		t.Helper()
		must(t, d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude,
			Payload: fmt.Appendf(nil, `{"session_id":"s1","transcript_path":%q,"hook_event_name":%q,"prompt":"go"}`, main, ev)}))
	}
	event("UserPromptSubmit")
	d.mu.Lock()
	turn := d.turns.Started("a")
	d.mu.Unlock()
	if turn.IsZero() {
		t.Fatal("no turn")
	}
	// Claude Code's times are cut to the millisecond, so this one reads as before the turn.
	appendFile(t, main, refusedCall("toolu_0", "a", turn.Add(-time.Minute))+refusedCall("toolu_1", "b", turn.Truncate(time.Millisecond)))
	event("Stop")
	evs := loggedRefusals(t, path, 2)
	if !evs[0].Turn.IsZero() || !evs[1].Turn.Equal(turn.Truncate(time.Millisecond)) {
		t.Errorf("turns %v and %v, want none and %v", evs[0].Turn, evs[1].Turn, turn)
	}
	d.refusalJobs.Wait()
	l.Close(time.Second)
}

// TestLateRefusalKeepsRun: a refusal from before the latest failure does
// not take the place of that failure's run.
func TestLateRefusalKeepsRun(t *testing.T) {
	d, l := refusalDaemon(t, filepath.Join(t.TempDir(), "errors.jsonl"))
	defer l.Close(time.Second)
	must(t, d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude,
		Payload: []byte(`{"session_id":"s1","hook_event_name":"UserPromptSubmit","prompt":"go"}`)}))
	d.mu.Lock()
	defer d.mu.Unlock()
	turn := d.turns.Started("a")
	at := func(ms int) time.Time { return turn.Add(time.Duration(ms) * time.Millisecond) }
	for range repeatAfter {
		d.noteFailure("a", "live", at(20))
	}
	d.noteRefusal("a", "refused", at(10))
	if r := d.repeats["a"]; r.sig != "live" || r.n != repeatAfter {
		t.Errorf("an earlier refusal replaced the run: %+v", r)
	}
	d.noteRefusal("a", "refused", at(30))
	if r := d.repeats["a"]; r.sig != "refused" || r.n != 1 {
		t.Errorf("a later refusal did not start a run: %+v", r)
	}
	// The session file cuts this one to the millisecond the run ended in.
	d.dropRepeat("a")
	d.noteRefusal("a", "refused", d.repeats["a"].since.Truncate(time.Millisecond))
	if r := d.repeats["a"]; r.n != 1 {
		t.Errorf("a refusal in the millisecond a run ended in is not counted: %+v", r)
	}
}

// TestRefusalsFromBeforeTheLog: a refusal older than a rotated log's first
// line, or than a log that cannot be read, may have been logged before.
func TestRefusalsFromBeforeTheLog(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	line := func(at time.Time) string {
		return fmt.Sprintf(`{"v":1,"t":%q,"kind":"command","command":"x"}`+"\n", at.Format(time.RFC3339Nano))
	}
	for name, tc := range map[string]struct {
		setup func(t *testing.T, path string)
		want  string
	}{
		"whole": {func(t *testing.T, path string) { appendFile(t, path, line(now.Add(-time.Hour))) }, "old new"},
		"rotated": {func(t *testing.T, path string) {
			appendFile(t, path+".1", line(now.Add(-time.Hour)))
			appendFile(t, path, line(now))
		}, "new"},
		"unreadable": {func(t *testing.T, path string) { appendFile(t, path, strings.Repeat("x", 2<<20)) }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path, main := filepath.Join(dir, "errors.jsonl"), filepath.Join(dir, "s1.jsonl")
			tc.setup(t, path)
			appendFile(t, main, refusedCall("old", "a", now.Add(-2*time.Hour))+refusedCall("new", "b", now.Add(-time.Minute)))
			var r refusalScan
			var ids []string
			for _, c := range r.scan(model.ProviderClaude, main, "", path) {
				ids = append(ids, c.ID)
			}
			if got := strings.Join(ids, " "); got != tc.want {
				t.Errorf("found %q, want %q", got, tc.want)
			}
		})
	}
}
