package daemon

import (
	"bufio"
	"cmp"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/errlog"
	"github.com/quanticstudios/pitwall/internal/model"
)

const (
	// refusalTail is how much of a session file's end the first look at it
	// reads: a resumed session's can run to hundreds of megabytes.
	refusalTail = 2 << 20
	// refusalIdle is how long a file that stopped growing is still looked
	// at. One that grows again later is read from its tail.
	refusalIdle = time.Hour
)

// refusalScan finds the calls hooks refused. No hook reports one, so each
// hook event of an agent looks at what its session's files gained since
// the last look. The zero value works.
type refusalScan struct {
	mu    sync.Mutex // held while files are read and what they gave is logged; take it before d.mu, never after
	files map[string]*refusalFile
	// seen are the ids of the calls already logged, errors.jsonl's from
	// earlier daemons too; nil until that was read. A call from before
	// after may have been logged in a file since rotated away.
	// shortcut: seen keeps an id for each refusal until the daemon stops; drop those from before after if that grows.
	seen  map[string]bool
	after time.Time
	read  int64 // bytes of session files read, for tests
}

// refusalFile is one session file as far as it was read.
type refusalFile struct {
	session string // the main session's file, for a subagent's
	off     int64  // just past the last whole line read; -1 before the first look
	grew    time.Time
	calls   agent.Refusals
}

// scan returns the refusals not logged yet in the session whose file is
// main, its subagents' included, oldest first. sub is the file of the
// subagent whose hook this is, "" for none, and logPath is errors.jsonl.
// Callers hold r.mu.
func (r *refusalScan) scan(provider model.Provider, main, sub, logPath string) []agent.Refusal {
	now := time.Now()
	if r.seen == nil {
		r.load(logPath, now)
	}
	if r.add(main, main, now) && provider == model.ProviderClaude {
		// Subagents that ran before this daemon started.
		dir := agent.SubagentDir(main)
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if fi, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".jsonl") && now.Sub(fi.ModTime()) < refusalIdle {
				r.add(filepath.Join(dir, e.Name()), main, now)
			}
		}
	}
	if sub != "" {
		r.add(sub, main, now)
	}
	var out []agent.Refusal
	for path, f := range r.files {
		if f.session == main {
			// why: a subagent's last refusal is followed by no hook of its own, so every look covers them all.
			for _, c := range r.gained(path, f, provider, now) {
				if c.At.IsZero() {
					c.At = now
				}
				if c.ID == "" || r.seen[c.ID] || c.At.Before(r.after) {
					continue
				}
				r.seen[c.ID] = true
				out = append(out, c)
			}
		}
		if now.Sub(f.grew) > refusalIdle {
			delete(r.files, path)
		}
	}
	slices.SortStableFunc(out, func(a, b agent.Refusal) int { return a.At.Compare(b.At) })
	return out
}

// load reads which calls errors.jsonl already has.
func (r *refusalScan) load(path string, now time.Time) {
	r.seen, r.files = map[string]bool{}, map[string]*refusalFile{}
	evs, err := errlog.Read(path, time.Time{})
	if err != nil {
		log.Printf("errors log: %q; refusals from before now are not logged", err)
		r.after = now
		return
	}
	for _, e := range evs {
		if e.Call != "" {
			r.seen[e.Call] = true
		}
	}
	if _, err := os.Stat(path + ".1"); err == nil && len(evs) > 0 {
		r.after = evs[0].T
	}
}

// add starts watching the file at path, and reports whether it is new.
func (r *refusalScan) add(path, session string, now time.Time) bool {
	if r.files[path] != nil {
		return false
	}
	r.files[path] = &refusalFile{session: session, off: -1, grew: now}
	return true
}

// gained reads the whole lines f has past f.off.
func (r *refusalScan) gained(path string, f *refusalFile, provider model.Provider, now time.Time) []agent.Refusal {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == f.off {
		return nil
	}
	fd, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer fd.Close()
	size, cut := fi.Size(), false
	if f.off < 0 || size < f.off { // the first look, or a file written anew
		f.off, f.calls = max(0, size-refusalTail), agent.Refusals{}
		cut = f.off > 0
	}
	f.grew = now
	var out []agent.Refusal
	br := bufio.NewReaderSize(io.NewSectionReader(fd, f.off, size-f.off), 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		r.read += int64(len(line))
		if err != nil {
			return out // the rest of a line still being written comes next time
		}
		f.off += int64(len(line))
		if cut { // the line the tail starts in
			cut = false
			continue
		}
		out = append(out, f.calls.Line(provider, line)...)
	}
}

// logRefusals logs the calls hooks refused in the session a hook event of
// pane, in tab, names. turn is when the turn the event was in started, as
// a Stop has ended it by now. It reads files, so callers do not hold d.mu.
func (d *Daemon) logRefusals(pane, tab string, provider model.Provider, main, sub string, turn time.Time) {
	// Held through the logging, so a later scan's refusals are noted later.
	d.refusals.mu.Lock()
	defer d.refusals.mu.Unlock()
	for _, c := range d.refusals.scan(provider, main, sub, d.o.Errors.Path()) {
		d.mu.Lock()
		cwd := c.Cwd
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 {
			cwd = cmp.Or(cwd, d.where(&d.st.Panes[i]).Cwd)
		}
		e := errlog.Trim(errlog.Event{T: c.At, Pane: pane, Provider: string(provider), Kind: errlog.Refusal, Tool: c.Tool,
			Command: c.Command, Output: c.Reason, Cwd: cwd, Hook: c.Hook, Call: c.ID})
		if inTurn(c.At, turn) {
			e.Turn = turn
		}
		d.logError(tab, e)
		d.noteRefusal(pane, errlog.Signature(e), c.At)
		d.mu.Unlock()
	}
}
