package claude

import (
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/session"
)

// Claude Code writes what a background command prints to
// <tmp>/claude-<uid>/<project>/<session>/tasks/<task>.output and tells the
// chat only that the command started and ended. The path is never taken from
// text, as a command can print any path: tmp comes from the environment
// Claude runs with, project from the chat's folder, and the session and task
// ids from the fields of Claude's own JSON. Claude Code refuses a claude-<uid>
// folder that is a link or another user's. taskFile.read opens each folder
// from the one before it and refuses a link anywhere below tmp, a file with a
// second name and another user's file, so what is read is the file Claude
// made for that task.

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
	tmp, path string        // path is relative to tmp
	off       int64         // only follow uses it and tail
	tail      []byte        // the last bytes read, up to tailKeep, which end at off
	ended     bool          // the command ended: one more read is the last
	done      chan struct{} // closed once follow ends; nil before it starts
}

// tailKeep is how much of what was read is compared with the file at the
// next read, to tell a file that grew from one written anew.
// shortcut: a new file that repeats those bytes in that place reads as one
// that grew; compare more if a user's output does.
const tailKeep = 1 << 10

// readTask is taskFile.read; a var for tests.
var readTask = (*taskFile).read

// read is what the file gained since the last read, at most its newest
// outputKeep bytes, and whether that is the first of it; "" for nothing new
// and for a file that is missing, unreadable or not Claude's own.
func (f *taskFile) read() (text string, first bool) {
	dir, err := os.OpenRoot(f.tmp)
	if err != nil {
		return "", false
	}
	defer func() { dir.Close() }()
	folders, name := filepath.Split(f.path)
	for part := range strings.SplitSeq(filepath.Clean(folders), string(filepath.Separator)) {
		next, err := pinned.OpenDir(dir, part)
		if err != nil {
			return "", false
		}
		dir.Close()
		dir = next
	}
	file, _, links, err := pinned.OpenFile(dir, name)
	if err != nil {
		return "", false
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || links != 1 || !ownFile(file) {
		return "", false
	}
	if f.off > 0 {
		was := make([]byte, len(f.tail))
		n, err := file.ReadAt(was, f.off-int64(len(was)))
		if err != nil && err != io.EOF {
			return "", false
		}
		if st.Size() < f.off || !bytes.Equal(was[:n], f.tail) {
			f.off = 0 // it was emptied or replaced
		}
	}
	if st.Size() == f.off {
		return "", false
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
	first, skipped := f.off == 0, from > f.off
	f.off = from + int64(len(b))
	if first || skipped {
		f.tail = nil
	}
	f.tail = append(f.tail, b[max(0, len(b)-tailKeep):]...)
	f.tail = bytes.Clone(f.tail[max(0, len(f.tail)-tailKeep):])
	if skipped {
		return wholeStart(string(b)), first
	}
	return string(b), first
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

// taskOutput is call id with text, which f gained, nothing when that is
// nothing or f is no longer the call's file. The last read ends its reading.
func (s *stream) taskOutput(id string, f *taskFile, text string, first, last bool) []session.Event {
	if s.outs[id] != f {
		return nil
	}
	var out []session.Event
	if text != "" {
		out = s.grow(id, text, first)
	}
	if last {
		delete(s.outs, id)
		delete(s.bg, id)
	}
	return out
}

// follow reports what the background command of call id prints until it or
// the chat ends, then closes f.done. Each command has its own, and it reads
// without d.mu, so a file system that hangs holds up nothing else.
func (d *driver) follow(id string, f *taskFile) {
	defer close(f.done)
	t := time.NewTicker(taskPoll)
	defer t.Stop()
	for eof := false; ; {
		select {
		case <-d.eof:
			eof = true // no notice can come now, so this read is the last
		case <-t.C:
		}
		d.mu.Lock()
		last := eof || f.ended
		d.mu.Unlock()
		text, first := readTask(f)
		d.mu.Lock()
		evs := d.s.taskOutput(id, f, text, first, last)
		if !d.dead {
			for _, e := range evs {
				d.post(e)
			}
		}
		gone := d.s.outs[id] != f
		d.mu.Unlock()
		if gone {
			return
		}
	}
}

// lastReadWait is how long the chat's end waits for the last reads.
const lastReadWait = 250 * time.Millisecond

// awaitFollow waits for every follow to end, but not for a file system that
// hangs. Call it once d.eof is closed.
func (d *driver) awaitFollow() {
	d.mu.Lock()
	outs := maps.Clone(d.s.outs)
	d.mu.Unlock()
	timeout := time.After(lastReadWait)
	for _, f := range outs {
		select {
		case <-f.done:
		case <-timeout:
			return
		}
	}
}
