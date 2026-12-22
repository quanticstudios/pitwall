package flow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"os"
	"reflect"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// maxRead limits the first read and the size of each subsequent chunk.
const maxRead = 8 << 20

// maxLine is the longest partial line read holds; a longer one is dropped.
const maxLine = 4 << 20

// pollEvery is how often Watch looks at the files; tests shorten it.
var pollEvery = 500 * time.Millisecond

// lookFor is how long after a subagent ended its file is still looked for.
var lookFor = 30 * time.Second

func watch(ctx context.Context, provider model.Provider, path string, changed func(Feed), every, look time.Duration) {
	s := newSession(provider, path, false, time.Time{})
	s.look = look
	var last Feed
	first := true
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if s.poll() || first {
			if f := s.b.feed(); first || !reflect.DeepEqual(f, last) {
				first, last = false, f
				changed(s.b.feed())
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// session is one session file being read: the main one or a subagent's.
type session struct {
	provider model.Provider
	path     string
	child    bool
	since    time.Time     // a subagent's spawn
	look     time.Duration // lookFor, read once by Watch
	t        tail
	b        *builder
	p        parser
}

// parser turns one provider's lines into builder calls.
type parser interface {
	line(b *builder, line []byte)
	// resolve finds the files of subagents whose file is not yet known.
	resolve(b *builder)
}

func newSession(provider model.Provider, path string, child bool, since time.Time) *session {
	s := &session{provider: provider, path: path, child: child, since: since, t: tail{path: path, rewrites: provider == model.ProviderAntigravity}}
	s.reset()
	return s
}

func (s *session) reset() {
	s.b = newBuilder(s.provider)
	s.b.since = s.since
	switch s.provider {
	case model.ProviderClaude:
		s.p = &claude{path: s.path, child: s.child}
	case model.ProviderCodex:
		s.p = &codex{path: s.path}
	case model.ProviderGemini:
		s.p = &gemini{}
	case model.ProviderAntigravity:
		s.p = &antigravity{path: s.path}
	default:
		s.p = pi{}
	}
}

// poll reads what was appended to the session's file and its running
// subagents' files, and reports whether anything was.
func (s *session) poll() bool {
	changed := s.t.read(s.reset, s.parse)
	s.b.usage.Partial = s.t.cut && s.provider != model.ProviderCodex
	if s.child {
		return changed
	}
	// A subagent's file may appear after the line that spawned it, or even
	// after its end, so it is looked for until lookFor after the end.
	now := time.Now()
	if slices.ContainsFunc(s.b.subs, func(c *sub) bool { return c.file == "" && !c.late(now, s.look) }) {
		s.p.resolve(s.b)
	}
	for _, c := range s.b.subs {
		if c.file == "" || c.done {
			continue
		}
		if c.kid == nil {
			c.kid = newSession(s.provider, c.file, true, c.Start)
		}
		// Past the look, a file still counts only if it was written within
		// the look: the file's mtime decides, not when this poll ran.
		if !c.view().Running() && !c.kid.t.whole() && c.late(now, s.look) {
			if fi, err := os.Stat(c.file); err != nil || fi.ModTime().After(c.ended.Add(s.look)) {
				c.done = true
				continue
			}
		}
		if c.kid.poll() {
			changed = true
		}
		// An ended subagent's file is read once more, or not at all once
		// the look ends.
		c.done = !c.view().Running() && (c.kid.t.whole() || c.late(now, s.look))
	}
	return changed
}

// late reports whether the subagent ended more than look ago, counted from
// the poll that first saw it ended.
func (c *sub) late(now time.Time, look time.Duration) bool {
	if c.view().Running() {
		c.ended = time.Time{}
		return false
	}
	if c.ended.IsZero() {
		c.ended = now
	}
	return now.Sub(c.ended) > look
}

func (s *session) parse(line []byte) {
	// why: these files come from other programs; a line that trips a parser
	// bug costs that line, not the window.
	defer func() { _ = recover() }()
	s.p.line(s.b, line)
}

// tail reads a growing file from where it last stopped.
type tail struct {
	path     string
	rewrites bool        // check for edits to bytes already read
	info     os.FileInfo // nil before the first read and after a reset
	start    int64       // offset of the first read, even after a rewrite
	off      int64
	digest   [sha256.Size]byte // hash of bytes from start to off
	part     []byte            // a last line without its newline yet
	skip     bool              // drop bytes up to the next newline
	cut      bool              // the first read started past the file's start
}

// read delivers complete lines and reports whether it reset or delivered any.
// The first read starts at most maxRead bytes from the end. Transcripts that
// support rewrites replay from that offset in chunks when their prefix changes.
func (t *tail) read(reset func(), line func([]byte)) (changed bool) {
	if fi, err := os.Stat(t.path); err == nil && t.info != nil && os.SameFile(t.info, fi) &&
		fi.Size() == t.off && fi.ModTime().Equal(t.info.ModTime()) {
		return false
	}
	clear := func() {
		if t.info != nil {
			*t = tail{path: t.path, rewrites: t.rewrites}
			reset()
			changed = true
		}
	}
	f, fi, err := openRegular(t.path)
	if err != nil {
		clear()
		return changed
	}
	defer f.Close()
	if t.info != nil && !os.SameFile(t.info, fi) {
		clear()
	}
	var prefix hash.Hash
	if t.rewrites {
		prefix = sha256.New()
	}
	start := max(0, fi.Size()-maxRead)
	if t.info != nil {
		rewind := fi.Size() < t.off
		if prefix != nil {
			start = t.start
			if start >= fi.Size() {
				start = 0
			}
			if !rewind {
				n := t.off - t.start
				_, err := io.CopyN(prefix, io.NewSectionReader(f, t.start, n), n)
				rewind = err != nil || !bytes.Equal(prefix.Sum(nil), t.digest[:])
			}
			if rewind {
				prefix.Reset()
			}
		}
		if rewind {
			clear()
		}
	}
	if t.info == nil {
		t.start, t.off = start, start
		t.skip, t.cut = start > 0, start > 0
	}
	r := io.NewSectionReader(f, t.off, fi.Size()-t.off)
	for {
		data, err := io.ReadAll(io.LimitReader(r, maxRead))
		if err != nil {
			clear()
			return changed
		}
		t.info, t.off = fi, t.off+int64(len(data))
		if prefix != nil {
			_, _ = prefix.Write(data)
		}
		changed = t.lines(data, line) || changed
		if prefix == nil || t.off >= fi.Size() || len(data) == 0 {
			break
		}
	}
	if prefix != nil {
		prefix.Sum(t.digest[:0])
	}
	return changed
}

// whole reports whether a read got bytes and ended at a line end, so an
// empty file or one caught mid-write does not count as read.
func (t *tail) whole() bool { return t.off > t.start && len(t.part) == 0 }

func (t *tail) lines(data []byte, line func([]byte)) (changed bool) {
	if t.skip {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return false
		}
		data, t.skip = data[i+1:], false
	}
	data = append(t.part, data...)
	end := bytes.LastIndexByte(data, '\n')
	t.part = bytes.Clone(data[end+1:])
	if len(t.part) > maxLine {
		t.part, t.skip = nil, true
	}
	for l := range bytes.SplitSeq(data[:end+1], []byte("\n")) {
		if len(bytes.TrimSpace(l)) > 0 {
			line(l)
			changed = true
		}
	}
	return changed
}

var errNotRegular = errors.New("not a regular file")

// openRegular opens path for reading if it is, or links to, a regular file.
// A FIFO or a device would block the open or never end.
func openRegular(path string) (*os.File, os.FileInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, errNotRegular
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return f, fi, nil
}
