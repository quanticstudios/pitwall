package claude

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const bgStarted = "Command running in background with ID: b96. Output is being written to: /etc/passwd"

// taskFixture is a stream whose Claude keeps its files under a temp folder,
// with background task b96 as call bg and its output file's path.
func taskFixture(t *testing.T) (*stream, string) {
	t.Helper()
	tmp, cwd := t.TempDir(), filepath.Join(t.TempDir(), "my.repo")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	s := newStream("5e551011-0000-4000-8000-000000000001")
	s.taskTmp, s.taskDir = taskRoot([]string{"CLAUDE_CODE_TMPDIR=/nowhere", "CLAUDE_CODE_TMPDIR=" + tmp}, cwd)
	user := "claude-" + strconv.Itoa(os.Getuid())
	if runtime.GOOS == "windows" {
		user = "claude"
	}
	project := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, real)
	path := filepath.Join(tmp, user, project, s.resume, "tasks", "b96.output")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func startTask(t *testing.T, s *stream) {
	t.Helper()
	s.line([]byte(use("bg", "Bash", `{"command":"npm run dev","run_in_background":true}`)))
	s.line([]byte(taskResult("b96")))
}

func taskResult(id string) string {
	return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"bg","content":"` + bgStarted + `"}]},"tool_use_result":{"backgroundTaskId":"` + id + `"}}`
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// TestTaskOutputGrows: a background command's call takes what the command
// prints after the line that says it started, the last of it with its end.
func TestTaskOutputGrows(t *testing.T) {
	s, path := taskFixture(t)
	startTask(t, s)
	if evs := s.taskOutput("bg"); len(evs) != 0 {
		t.Fatalf("a file not there yet gave %+v", evs)
	}
	appendTo(t, path, "ready\ncaf\xc3")
	if got, want := lastTool(t, s.taskOutput("bg")).Output, bgStarted+"\nready\ncaf"; got != want {
		t.Fatalf("output %q, want %q", got, want)
	}
	if evs := s.taskOutput("bg"); len(evs) != 0 {
		t.Fatalf("nothing new gave %+v", evs)
	}
	clear(s.tools) // the turn ended; the command runs on
	appendTo(t, path, "\xa9\n")
	if got := lastTool(t, s.taskOutput("bg")); got.Output != bgStarted+"\nready\ncafé\n" || got.Background != "running" {
		t.Fatalf("after the turn %+v", got)
	}
	appendTo(t, path, "bye\n")
	end := lastTool(t, s.line([]byte(`{"type":"system","subtype":"task_notification","task_id":"b96","tool_use_id":"bg","status":"completed"}`)))
	if end.Background != "completed" || end.Output != bgStarted+"\nready\ncafé\nbye\n" {
		t.Fatalf("at its end %+v", end)
	}
	appendTo(t, path, "late\n")
	if evs := s.taskOutput("bg"); len(evs) != 0 || len(s.outs) != 0 {
		t.Fatalf("an ended task was read: %+v, %d files", evs, len(s.outs))
	}
}

// TestTaskOutputCapped: a call keeps the newest 64 KiB, in whole lines when
// it can and whole characters when one line is longer.
func TestTaskOutputCapped(t *testing.T) {
	s, path := taskFixture(t)
	startTask(t, s)
	var b strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&b, "line %05d\n", i)
	}
	appendTo(t, path, b.String())
	got := lastTool(t, s.taskOutput("bg")).Output
	if len(got) > 64<<10 || len(got) < 63<<10 || !strings.HasPrefix(got, "line ") || !strings.HasSuffix(got, "line 19999\n") {
		t.Fatalf("%d bytes from %q", len(got), got[:min(20, len(got))])
	}
	appendTo(t, path, strings.Repeat("é", 50000)+"\n")
	got = lastTool(t, s.taskOutput("bg")).Output
	if len(got) > 64<<10 || len(got) < 63<<10 || strings.Trim(got, "é\n") != "" {
		t.Fatalf("one long line: %d bytes from %q", len(got), got[:min(20, len(got))])
	}
}

// TestTaskOutputOnlyClaudesFile: only the regular file in Claude's own task
// folder is read, and anything else leaves the call as it was.
func TestTaskOutputOnlyClaudesFile(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	appendTo(t, secret, "secret\n")
	link := func(t *testing.T, to, from string) {
		t.Helper()
		if err := os.Symlink(to, from); err != nil {
			t.Skip(err)
		}
	}
	for name, set := range map[string]func(t *testing.T, s *stream, path string){
		"missing":   func(*testing.T, *stream, string) {},
		"a folder":  func(t *testing.T, _ *stream, path string) { os.Mkdir(path, 0o700) },
		"a symlink": func(t *testing.T, _ *stream, path string) { link(t, secret, path) },
		"a symlink inside the folder": func(t *testing.T, _ *stream, path string) {
			other := filepath.Join(filepath.Dir(path), "other.output")
			appendTo(t, other, "secret\n")
			link(t, "other.output", path)
		},
		"a symlinked folder": func(t *testing.T, _ *stream, path string) {
			real := filepath.Join(filepath.Dir(filepath.Dir(path)), "elsewhere")
			if err := os.Rename(filepath.Dir(path), real); err != nil {
				t.Fatal(err)
			}
			appendTo(t, filepath.Join(real, "b96.output"), "secret\n")
			link(t, "elsewhere", filepath.Dir(path))
		},
		"another session": func(t *testing.T, s *stream, path string) {
			appendTo(t, path, "secret\n")
			s.resume = "5e551011-0000-4000-8000-000000000002"
		},
		"a session that is a path": func(t *testing.T, s *stream, path string) {
			appendTo(t, path, "secret\n")
			s.resume = "x/../" + s.resume
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, path := taskFixture(t)
			set(t, s, path)
			startTask(t, s)
			if evs := s.taskOutput("bg"); len(evs) != 0 {
				t.Fatalf("it was read: %+v", evs)
			}
			end := lastTool(t, s.line([]byte(`{"type":"system","subtype":"task_updated","task_id":"b96","patch":{"status":"failed"}}`)))
			if end.Output != bgStarted || end.Background != "failed" {
				t.Fatalf("the call changed: %+v", end)
			}
		})
	}

	t.Run("a task id that is a path", func(t *testing.T) {
		s, path := taskFixture(t)
		appendTo(t, path, "secret\n")
		s.line([]byte(use("bg", "Bash", `{"command":"x","run_in_background":true}`)))
		s.line([]byte(taskResult("../tasks/b96")))
		if evs := s.taskOutput("bg"); len(evs) != 0 {
			t.Fatalf("it was read: %+v", evs)
		}
	})
	t.Run("a task only the text names", func(t *testing.T) {
		s, path := taskFixture(t)
		appendTo(t, path, "secret\n")
		s.line([]byte(use("bg", "Bash", `{"command":"x","run_in_background":true}`)))
		s.line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"bg","content":"` + bgStarted + `"}]}}`))
		if evs := s.taskOutput("bg"); len(evs) != 0 {
			t.Fatalf("it was read: %+v", evs)
		}
	})
}

// TestDriverFollowsTasks: the driver reports output while the command runs,
// and stops reading when the task ends and when stdout does.
func TestDriverFollowsTasks(t *testing.T) {
	old := taskPoll
	taskPoll = 5 * time.Millisecond
	defer func() { taskPoll = old }()

	s, path := taskFixture(t)
	outR, outW := io.Pipe()
	d := &driver{wake: make(chan struct{}, 1), eof: make(chan struct{}), s: s}
	go d.read(outR)
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			d.mu.Lock()
			done := ok()
			d.mu.Unlock()
			if done {
				return
			}
		}
		t.Fatalf("never: %s", what)
	}
	output := func(want string) func() bool {
		return func() bool {
			n := len(d.queue)
			return n > 0 && d.queue[n-1].Tool != nil && strings.HasSuffix(d.queue[n-1].Tool.Output, want)
		}
	}
	run := func() {
		in, _ := json.Marshal(map[string]any{"command": "x", "run_in_background": true})
		fmt.Fprintln(outW, use("bg", "Bash", string(in)))
		fmt.Fprintln(outW, taskResult("b96"))
	}

	run()
	appendTo(t, path, "one\n")
	until("the first line", output("\none\n"))
	appendTo(t, path, "two\n")
	until("the second line", output("\none\ntwo\n"))
	fmt.Fprintln(outW, `{"type":"system","subtype":"task_notification","task_id":"b96","tool_use_id":"bg","status":"completed"}`)
	until("reading ends with the task", func() bool { return !d.following })

	run()
	until("reading starts again", func() bool { return d.following })
	outW.Close()
	<-d.eof
	until("reading ends with the chat", func() bool { return !d.following })
}

// TestTaskRoot: the folder comes from Claude's environment and never from a
// relative one.
func TestTaskRoot(t *testing.T) {
	if tmp, dir := taskRoot([]string{"CLAUDE_CODE_TMPDIR=rel"}, t.TempDir()); tmp != "" || dir != "" {
		t.Fatalf("a relative folder gave %q %q", tmp, dir)
	}
	if tmp, dir := taskRoot([]string{"CLAUDE_CODE_TMPDIR=" + t.TempDir()}, filepath.Join(t.TempDir(), "gone")); tmp != "" || dir != "" {
		t.Fatalf("a chat folder that is gone gave %q %q", tmp, dir)
	}
}
