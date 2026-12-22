package claude

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/session"
)

// Claude Code writes what a background command prints to
// <tmp>/claude-<uid>/<project>/<session>/tasks/<task>.output and tells the
// chat only that the command started and ended. The path is never taken from
// text, as a command can print any path: tmp comes from the environment
// Claude runs with, project from the chat's folder, and the session and task
// ids from the fields of Claude's own JSON. Claude Code refuses a claude-<uid>
// folder that is a link or another user's, and taskFile.read refuses a link
// anywhere below tmp, so what is read is the file Claude made for that task.

// taskPoll is how often a running background command's output is read; a var
// for tests.
var taskPoll = time.Second

var (
	taskName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	notAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)
)

// taskRoot is the temp folder of a Claude Code started with env in cwd, and
// the project's folder in it; both "" when there is no telling.
// shortcut: a CLAUDE_CODE_TMPDIR set only in Claude's settings.json, and a
// cwd over 200 characters, whose folder Claude Code shortens, show no live
// output; read them when a user has one.
func taskRoot(env []string, cwd string) (tmp, dir string) {
	tmp = os.TempDir()
	if runtime.GOOS == "darwin" {
		tmp = "/tmp"
	}
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "CLAUDE_CODE_TMPDIR="); ok && v != "" {
			tmp = v
		}
	}
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil || !filepath.IsAbs(real) || !filepath.IsAbs(tmp) {
		return "", ""
	}
	user := "claude-" + strconv.Itoa(os.Getuid())
	if runtime.GOOS == "windows" {
		user = "claude"
	}
	return tmp, filepath.Join(user, notAlnum.ReplaceAllString(real, "-"))
}

// taskFile is a background command's output file and how far it was read.
type taskFile struct {
	tmp, path string // path is relative to tmp
	off       int64
}

// read is what the file gained since the last read, at most its newest
// outputKeep bytes; "" for nothing new and for a file that is missing,
// unreadable or not Claude's own.
func (f *taskFile) read() string {
	root, err := os.OpenRoot(f.tmp)
	if err != nil {
		return ""
	}
	defer root.Close()
	// why: os.Root still follows links that stay below tmp.
	var at string
	var want os.FileInfo
	for name := range strings.SplitSeq(f.path, string(filepath.Separator)) {
		at = filepath.Join(at, name)
		if want, err = root.Lstat(at); err != nil || want.Mode()&fs.ModeSymlink != 0 {
			return ""
		}
	}
	// O_NONBLOCK: a FIFO there must not hold the read open.
	file, err := root.OpenFile(f.path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(want, st) || st.Size() <= f.off {
		return ""
	}
	from := max(f.off, st.Size()-outputKeep)
	b := make([]byte, st.Size()-from)
	n, _ := file.ReadAt(b, from)
	b = b[:n]
	// A character still being written waits for the next read.
	for i := 1; i <= min(utf8.UTFMax, len(b)); i++ {
		if last := b[len(b)-i:]; utf8.RuneStart(last[0]) {
			if !utf8.FullRune(last) {
				b = b[:len(b)-i]
			}
			break
		}
	}
	f.off = from + int64(len(b))
	return string(b)
}

// followTask starts reading the output of task, which call id runs in the
// background.
func (s *stream) followTask(id, task string) {
	if s.taskTmp == "" || !taskName.MatchString(task) || !taskName.MatchString(s.resume) {
		return
	}
	if s.outs == nil {
		s.outs = map[string]*taskFile{}
	}
	s.outs[id] = &taskFile{tmp: s.taskTmp, path: filepath.Join(s.taskDir, s.resume, "tasks", task+".output")}
}

// taskOutput is call id with what its background command printed since the
// last read, nothing when that is nothing.
func (s *stream) taskOutput(id string) []session.Event {
	f, ok := s.outs[id]
	if !ok {
		return nil
	}
	first := f.off == 0
	text := f.read()
	if text == "" {
		return nil
	}
	return s.grow(id, text, first)
}

// follow reports what background commands print until none runs or the chat
// ends.
func (d *driver) follow() {
	t := time.NewTicker(taskPoll)
	defer t.Stop()
	for {
		select {
		case <-d.eof:
		case <-t.C:
		}
		d.mu.Lock()
		if len(d.s.outs) == 0 || d.closing || d.ended() {
			d.following = false
			d.mu.Unlock()
			return
		}
		for id := range d.s.outs {
			for _, e := range d.s.taskOutput(id) {
				d.post(e)
			}
		}
		d.mu.Unlock()
	}
}

// ended reports whether stdout was read to its end.
func (d *driver) ended() bool {
	select {
	case <-d.eof:
		return true
	default:
		return false
	}
}
