package claude

import (
	"context"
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
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/session"
)

const taskEnd = `{"type":"system","subtype":"task_notification","task_id":"b96","tool_use_id":"bg","status":"completed"}`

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

// pollTask is one read of call bg's file, as follow does it.
func pollTask(s *stream) []session.Event {
	f := s.outs["bg"]
	if f == nil {
		return nil
	}
	text, first := f.read()
	return s.taskOutput("bg", f, text, first, f.ended)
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
// prints after the line that says it started, the last of it after its end.
func TestTaskOutputGrows(t *testing.T) {
	s, path := taskFixture(t)
	startTask(t, s)
	if evs := pollTask(s); len(evs) != 0 {
		t.Fatalf("a file not there yet gave %+v", evs)
	}
	appendTo(t, path, "ready\ncaf\xc3")
	if got, want := lastTool(t, pollTask(s)).Output, bgStarted+"\nready\ncaf"; got != want {
		t.Fatalf("output %q, want %q", got, want)
	}
	if evs := pollTask(s); len(evs) != 0 {
		t.Fatalf("nothing new gave %+v", evs)
	}
	clear(s.tools) // the turn ended; the command runs on
	appendTo(t, path, "\xa9\n")
	if got := lastTool(t, pollTask(s)); got.Output != bgStarted+"\nready\ncafé\n" || got.Background != "running" {
		t.Fatalf("after the turn %+v", got)
	}
	appendTo(t, path, "bye\n")
	if end := lastTool(t, s.line([]byte(taskEnd))); end.Background != "completed" {
		t.Fatalf("at its end %+v", end)
	}
	if evs := s.line([]byte(strings.Replace(taskEnd, "completed", "running", 1))); len(evs) != 0 {
		t.Fatalf("an ended task changed state: %+v", evs)
	}
	if end := lastTool(t, pollTask(s)); end.Background != "completed" || end.Output != bgStarted+"\nready\ncafé\nbye\n" {
		t.Fatalf("after its end %+v", end)
	}
	appendTo(t, path, "late\n")
	if evs := pollTask(s); len(evs) != 0 || len(s.outs) != 0 {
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
	got := lastTool(t, pollTask(s)).Output
	if len(got) > 64<<10 || len(got) < 63<<10 || !strings.HasPrefix(got, "line ") || !strings.HasSuffix(got, "line 19999\n") {
		t.Fatalf("%d bytes from %q", len(got), got[:min(20, len(got))])
	}
	appendTo(t, path, strings.Repeat("é", 50000)+"\n")
	got = lastTool(t, pollTask(s)).Output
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
		"a hard link": func(t *testing.T, _ *stream, path string) {
			other := filepath.Join(filepath.Dir(path), "other.output")
			appendTo(t, other, "secret\n")
			if err := os.Link(other, path); err != nil {
				t.Skip(err)
			}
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
			if evs := pollTask(s); len(evs) != 0 {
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
		if evs := pollTask(s); len(evs) != 0 {
			t.Fatalf("it was read: %+v", evs)
		}
	})
	t.Run("a task only the text names", func(t *testing.T) {
		s, path := taskFixture(t)
		appendTo(t, path, "secret\n")
		s.line([]byte(use("bg", "Bash", `{"command":"x","run_in_background":true}`)))
		s.line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"bg","content":"` + bgStarted + `"}]}}`))
		if evs := pollTask(s); len(evs) != 0 {
			t.Fatalf("it was read: %+v", evs)
		}
	})
}

// TestTaskOutputWholeCharacters: a first read that starts inside a character
// leaves the rest of that character out.
func TestTaskOutputWholeCharacters(t *testing.T) {
	s, path := taskFixture(t)
	startTask(t, s)
	appendTo(t, path, strings.Repeat("é", 50000)+"\xc3")
	got := lastTool(t, pollTask(s)).Output
	if len(got) < 63<<10 || !utf8.ValidString(got) {
		t.Fatalf("%d bytes from %q", len(got), got[:min(20, len(got))])
	}
}

// TestTaskOutputShorterFile: a file that got shorter is read from its start,
// on a line of its own.
func TestTaskOutputShorterFile(t *testing.T) {
	s, path := taskFixture(t)
	startTask(t, s)
	appendTo(t, path, "a long first line")
	pollTask(s)
	if err := os.WriteFile(path, []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := lastTool(t, pollTask(s)).Output, bgStarted+"\na long first line\nnew\n"; got != want {
		t.Fatalf("output %q, want %q", got, want)
	}
}

// TestTaskOutputRewrittenFile: a file whose text before the last read's end
// is not what was read is read from its start, whatever its length.
func TestTaskOutputRewrittenFile(t *testing.T) {
	inPlace := func(t *testing.T, path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		set  func(t *testing.T, path, text string)
		text string
	}{
		"replaced by one of the same length": {func(t *testing.T, path, text string) {
			inPlace(t, path+".new", text)
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		}, "two\n"},
		"emptied and filled to the same length": {inPlace, "two\n"},
		"emptied and grown past the last read":  {inPlace, "two\nthree\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s, path := taskFixture(t)
			startTask(t, s)
			appendTo(t, path, "one\n")
			pollTask(s)
			tc.set(t, path, tc.text)
			evs := pollTask(s)
			if len(evs) == 0 {
				t.Fatal("no update")
			}
			if got, want := lastTool(t, evs).Output, bgStarted+"\none\n"+tc.text; got != want {
				t.Fatalf("output %q, want %q", got, want)
			}
			appendTo(t, path, "more\n")
			if got, want := lastTool(t, pollTask(s)).Output, bgStarted+"\none\n"+tc.text+"more\n"; got != want {
				t.Fatalf("after it grew %q, want %q", got, want)
			}
		})
	}
}

// TestTaskOutputSwappedFolder: a folder that becomes a link while it is
// read never gives another folder's file.
func TestTaskOutputSwappedFolder(t *testing.T) {
	s, path := taskFixture(t)
	startTask(t, s)
	tasks := filepath.Dir(path)
	session := filepath.Dir(tasks)
	other := filepath.Join(session, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	appendTo(t, path, "mine\n")
	appendTo(t, filepath.Join(other, "b96.output"), "secret\n")
	link, away := filepath.Join(session, "link"), filepath.Join(session, "away")
	if err := os.Symlink("other", link); err != nil {
		t.Skip(err)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			os.Rename(tasks, away)
			os.Rename(link, tasks)
			os.Rename(tasks, link)
			os.Rename(away, tasks)
		}
	}()
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); {
		s.outs["bg"].off = 0
		if evs := pollTask(s); len(evs) > 0 && strings.Contains(lastTool(t, evs).Output, "secret") {
			t.Error("another folder's file was read")
			break
		}
	}
	close(stop)
	<-stopped
}

// followed is a driver that reads what the test writes to the pipe, polls
// fast, and has call bg's task running, with that task's output file.
func followed(t *testing.T) (*driver, *io.PipeWriter, string) {
	t.Helper()
	old := taskPoll
	taskPoll = 5 * time.Millisecond
	s, path := taskFixture(t)
	outR, outW := io.Pipe()
	d := &driver{wake: make(chan struct{}, 1), eof: make(chan struct{}), s: s}
	go d.read(outR)
	t.Cleanup(func() {
		outW.Close()
		until(t, d, "reading ends with the chat", func() bool { return !following(d) })
		taskPoll = old
	})
	runTask(outW)
	return d, outW, path
}

func runTask(w io.Writer) {
	fmt.Fprintln(w, use("bg", "Bash", `{"command":"x","run_in_background":true}`))
	fmt.Fprintln(w, taskResult("b96"))
}

func following(d *driver) bool { return len(d.s.outs) > 0 }

// until waits for ok, which it calls with d.mu held.
func until(t *testing.T, d *driver, what string, ok func() bool) {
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

// lastCall is the newest call d queued; d.mu is held.
func lastCall(d *driver) session.ToolCall {
	for i := len(d.queue) - 1; i >= 0; i-- {
		if t := d.queue[i].Tool; t != nil {
			return *t
		}
	}
	return session.ToolCall{}
}

// TestDriverFollowsTasks: the driver reports output while the command runs,
// and stops reading when the task ends.
func TestDriverFollowsTasks(t *testing.T) {
	d, outW, path := followed(t)
	output := func(want string) func() bool {
		return func() bool { return strings.HasSuffix(lastCall(d).Output, want) }
	}
	appendTo(t, path, "one\n")
	until(t, d, "the first line", output("\none\n"))
	appendTo(t, path, "two\n")
	until(t, d, "the second line", output("\none\ntwo\n"))
	fmt.Fprintln(outW, taskEnd)
	until(t, d, "reading ends with the task", func() bool { return !following(d) })
	runTask(outW)
	until(t, d, "reading starts again", func() bool { return following(d) })
}

// TestDriverLastReadAtEOF: what a command printed since the last poll is
// kept when Claude's output ends without a notice.
func TestDriverLastReadAtEOF(t *testing.T) {
	d, outW, path := followed(t)
	until(t, d, "reading starts", func() bool { return following(d) })
	d.mu.Lock() // no poll can finish between the write and the end
	appendTo(t, path, "last words\n")
	outW.Close()
	<-d.eof
	d.mu.Unlock()
	until(t, d, "reading ends with the chat", func() bool { return !following(d) })
	if got := lastCall(d).Output; !strings.HasSuffix(got, "\nlast words\n") {
		t.Fatalf("output %q", got)
	}
}

// TestDriverStopEndsFollowing: a stop that succeeds ends the reading with no
// notice, and nothing after it says the task runs.
func TestDriverStopEndsFollowing(t *testing.T) {
	d, outW, path := followed(t)
	inR, inW := io.Pipe()
	defer inR.Close()
	d.stdin = inW
	until(t, d, "reading starts", func() bool { return following(d) })
	stopped := make(chan error, 1)
	go func() { stopped <- d.StopBackgroundTask(t.Context(), "bg") }()
	var req struct {
		ID string `json:"request_id"`
	}
	if err := json.NewDecoder(inR).Decode(&req); err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, inR)
	fmt.Fprintf(outW, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{}}}`+"\n", req.ID)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	n := len(d.queue)
	d.mu.Unlock()
	appendTo(t, path, "bye\n")
	until(t, d, "reading ends with the stop", func() bool { return !following(d) })
	d.mu.Lock()
	defer d.mu.Unlock()
	if got := lastCall(d); got.Background != "killed" {
		t.Fatalf("after the stop %+v", got)
	}
	for _, e := range d.queue[n:] {
		if e.Tool != nil && e.Tool.Background != "killed" {
			t.Fatalf("a stopped task went back to %q", e.Tool.Background)
		}
	}
}

// TestDriverCallIDUsedAgain: a new background call with the id of one that
// ended is the call a stop reaches, and the old task touches it no more.
func TestDriverCallIDUsedAgain(t *testing.T) {
	d, outW, path := followed(t)
	until(t, d, "reading starts", func() bool { return following(d) })
	appendTo(t, path, "old words\n")
	fmt.Fprintln(outW, taskEnd)
	fmt.Fprintln(outW, use("bg", "Bash", `{"command":"y","run_in_background":true}`))
	fmt.Fprintln(outW, taskResult("b97"))
	fmt.Fprintln(outW, `{"type":"system","subtype":"task_updated","task_id":"b96","patch":{"status":"killed"}}`)
	fmt.Fprintln(outW, `{"type":"system","subtype":"status"}`) // read once the line before it was handled
	d.mu.Lock()
	got := lastCall(d)
	d.mu.Unlock()
	if got.Background != "running" || strings.Contains(got.Output, "old words") {
		t.Fatalf("the new call %+v", got)
	}
	inR, inW := io.Pipe()
	defer inR.Close()
	d.stdin = inW
	dec := json.NewDecoder(inR)
	for range 20 { // a map's order picked the task
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan error, 1)
		go func() { stopped <- d.StopBackgroundTask(ctx, "bg") }()
		var req struct {
			Request struct {
				TaskID string `json:"task_id"`
			} `json:"request"`
		}
		if err := dec.Decode(&req); err != nil {
			t.Fatal(err)
		}
		cancel()
		<-stopped
		if req.Request.TaskID != "b97" {
			t.Fatalf("the stop went to task %q", req.Request.TaskID)
		}
	}
}

// TestDriverSlowFile: a file system that hangs holds up neither the driver's
// lock nor the chat's end.
func TestDriverSlowFile(t *testing.T) {
	hung, free := make(chan struct{}, 1), make(chan struct{})
	old := readTask
	readTask = func(*taskFile) (string, bool) {
		select {
		case hung <- struct{}{}:
		default:
		}
		<-free
		return "late", true
	}
	d, outW, _ := followed(t)
	t.Cleanup(func() { // before followed's, which waits for follow
		close(free)
		until(t, d, "reading ends", func() bool { return !following(d) })
		readTask = old
		if strings.Contains(lastCall(d).Output, "late") {
			t.Error("output was posted after the chat's end")
		}
	})
	<-hung
	for end := time.Now().Add(2 * time.Second); !d.mu.TryLock(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			panic("a read holds the driver's lock") // the cleanup would wait for that lock
		}
	}
	d.mu.Unlock()
	fmt.Fprintln(outW, taskEnd)
	until(t, d, "the end shows", func() bool { return lastCall(d).Background == "completed" })
	outW.Close()
	<-d.eof
	start := time.Now()
	d.awaitFollow()
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the chat's end waited %v", took)
	}
	d.mu.Lock()
	d.dead = true // as wait does next
	d.mu.Unlock()
}

// TestDriverSlowFileAlone: a file that hangs costs no other task its output,
// the last of it at the chat's end included.
func TestDriverSlowFileAlone(t *testing.T) {
	hung, free := make(chan struct{}, 1), make(chan struct{})
	old := readTask
	readTask = func(f *taskFile) (string, bool) {
		if filepath.Base(f.path) != "b96.output" {
			return old(f)
		}
		select {
		case hung <- struct{}{}:
		default:
		}
		<-free
		return "", false
	}
	d, outW, path := followed(t)
	t.Cleanup(func() { // before followed's, which waits for follow
		close(free)
		outW.Close()
		until(t, d, "reading ends", func() bool { return !following(d) })
		readTask = old
	})
	<-hung
	other := strings.NewReplacer(`"bg"`, `"bg2"`, "b96", "b97")
	fmt.Fprintln(outW, other.Replace(use("bg", "Bash", `{"command":"y","run_in_background":true}`)))
	fmt.Fprintln(outW, other.Replace(taskResult("b96")))
	path = filepath.Join(filepath.Dir(path), "b97.output")
	appendTo(t, path, "one\n")
	until(t, d, "the other task's output", func() bool { return strings.HasSuffix(lastCall(d).Output, "\none\n") })
	d.mu.Lock() // no poll can finish between the write and the end
	appendTo(t, path, "last words\n")
	outW.Close()
	<-d.eof
	d.mu.Unlock()
	d.awaitFollow()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dead = true // as wait does next
	if got := lastCall(d); got.CallID != "bg2" || !strings.HasSuffix(got.Output, "\none\nlast words\n") {
		t.Fatalf("at the chat's end %+v", got)
	}
}

// TestOwnFile: another user's file is not this user's.
func TestOwnFile(t *testing.T) {
	other := "/"
	if runtime.GOOS == "windows" {
		other = filepath.Join(os.Getenv("SystemRoot"), "System32", "ntdll.dll") // TrustedInstaller's
	} else if os.Getuid() == 0 {
		t.Skip("needs a file of another user")
	}
	mine := filepath.Join(t.TempDir(), "mine")
	appendTo(t, mine, "x")
	for path, want := range map[string]bool{other: false, mine: true} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := ownFile(f); got != want {
			t.Errorf("%s is own: %v, want %v", path, got, want)
		}
		f.Close()
	}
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
