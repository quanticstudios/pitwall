package workfs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// Search limits (fs.md). Vars for tests.
var (
	maxSearchFiles = 20000
	maxSearchBytes = 64 << 20
	MaxSearchReply = 2 << 20 // a search's whole reply, encoded
	searchTimeout  = 10 * time.Second
	listingMemory  = uint64(2 << 30) // git ls-files' address space, on Linux
)

// untracked: the listing takes untracked files only where its memory has a
// bound a test can see. macOS accepts RLIMIT_AS and does not enforce it,
// so it lists tracked files only; Windows has no bound yet and is not
// served.
var untracked = runtime.GOOS == "linux"

// Match is one line that holds the query.
type Match struct {
	Path string `json:"path"` // slash-separated, from the repo top
	Line int    `json:"line"` // from 1
	Text string `json:"text"` // the line, at most 500 bytes around the match
}

// Matches is a search's answer.
type Matches struct {
	Matches           []Match
	TruncatedBy       string // "", files, bytes, matches, reply, deadline or memory
	Skipped           int    // listed files not searched: unopenable, binary, too large or a refused name
	UntrackedSearched bool
}

// Search finds query, plain text and case-sensitive, in the files below
// folder p that git lists: tracked, and untracked but not ignored where
// untracked is set. Each listed name is opened through the root's handle,
// so a listing of another tree can only name files that fail to open, or
// the file of that name here. A bound pitwall sets ends it with what it
// found and TruncatedBy; ctx ending (the client left) answers ctx's error.
//
// overhead is the encoded size of the reply around its matches: the
// matches fill at most MaxSearchReply less that.
func (r *Root) Search(ctx context.Context, p, query string, limit, overhead int) (Matches, error) {
	if query == "" || len(query) > 1024 || strings.ContainsAny(query, "\r\n") {
		return Matches{}, errorf("invalid", "fsSearchContent needs a query of one line, at most 1024 bytes")
	}
	parts, err := split(p, true, false)
	if err != nil {
		return Matches{}, err
	}
	lctx, cancel := context.WithTimeout(ctx, searchTimeout) // from the first element's open
	defer cancel()
	dir, err := r.openDir(parts, false)
	if err != nil {
		return Matches{}, err
	}
	dir.Close()
	out := Matches{Matches: []Match{}, UntrackedSearched: untracked}
	limit = limitOrDefault(limit, 100, 1000)
	room := MaxSearchReply - overhead
	args := []string{"ls-files", "-z", "--cached"}
	if untracked {
		args = append(args, "--others", "--exclude-standard")
	}
	if len(parts) > 0 {
		args = append(args, "--", ":(literal)"+strings.Join(parts, "/")+"/")
	}
	cmd := gitstat.PinnedGit(lctx, r.root, r.repo, args...)
	if cmd.Err != nil {
		cmd.Close()
		return deadlineOr(ctx, lctx, out, osErr(cmd.Err, "git"))
	}
	if untracked {
		pinned.LimitMemory(cmd, listingMemory)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cmd.Close()
		return Matches{}, osErr(err, "the listing")
	}
	var stderr bytes.Buffer
	cmd.Stderr = &limitedBuffer{&stderr, 4 << 10}
	if err := cmd.Start(); err != nil {
		return deadlineOr(ctx, lctx, out, osErr(err, "git"))
	}
	stopped := false
	stop := func(by string) {
		out.TruncatedBy, stopped = by, true
		cancel()
	}
	read, size, files := 0, 0, 0
	names := bufio.NewReaderSize(stdout, 8192)
	for !stopped {
		name, err := nextName(names)
		if err != nil {
			break
		}
		if searched != nil {
			searched(name)
		}
		if lctx.Err() != nil {
			stop("deadline")
			break
		}
		if files++; files > maxSearchFiles {
			stop("files")
			break
		}
		if name == "" {
			out.Skipped++ // over the path limit
			continue
		}
		parts, err := split(name, false, false)
		if err != nil {
			out.Skipped++ // never in a reply or an error: it may be another tree's
			continue
		}
		f, err := r.openFile(parts)
		if Code(err) == "busy" {
			cancel()
			cmd.Wait()
			return Matches{}, err
		}
		if err != nil {
			out.Skipped++
			continue
		}
		st, err := f.Stat()
		if Code(osErr(err, name)) == "busy" {
			f.Close()
			cancel()
			cmd.Wait()
			return Matches{}, osErr(err, name)
		}
		if err != nil || st.Size() > int64(MaxFileBytes) {
			f.Close()
			out.Skipped++
			continue
		}
		left := maxSearchBytes - read
		if st.Size() > int64(left) {
			f.Close()
			stop("bytes")
			break
		}
		b, err := io.ReadAll(io.LimitReader(f, int64(left)))
		f.Close()
		if err != nil && Code(osErr(err, name)) == "busy" {
			cancel()
			cmd.Wait()
			return Matches{}, osErr(err, name) // a gap would look like no match
		}
		read += len(b)
		if err != nil || bytes.IndexByte(b, 0) >= 0 {
			out.Skipped++
			continue
		}
		for ln, line := range strings.Split(string(b), "\n") {
			at := strings.Index(line, query)
			if at < 0 {
				continue
			}
			from := max(0, at-200)
			text := strings.ToValidUTF8(line[from:min(len(line), from+500)], "")
			m := Match{Path: name, Line: ln + 1, Text: strings.TrimRight(text, "\r")}
			enc, _ := json.Marshal(m)
			if len(out.Matches) == limit {
				stop("matches")
				break
			}
			if size+len(enc)+1 > room {
				stop("reply")
				break
			}
			size += len(enc) + 1
			out.Matches = append(out.Matches, m)
		}
	}
	werr := cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return Matches{}, ctx.Err() // the client left: nothing is sent
	case stopped && pinnedConflict(werr):
		return Matches{}, werr // the git folder moved while git listed
	case stopped:
		return out, nil
	case lctx.Err() != nil:
		out.TruncatedBy = "deadline"
		return out, nil
	case werr != nil && outOfMemory(werr, stderr.String()):
		out.TruncatedBy = "memory"
		return out, nil
	case werr != nil:
		var pe *pinned.Error
		if errors.As(werr, &pe) {
			return Matches{}, werr
		}
		// why: git's text can name another tree's files (fs.md), so only its exit status is sent.
		return Matches{}, errorf("provider", "git could not list the repo's files (%v)", unwrap(werr))
	}
	return out, nil
}

// searched, for tests, runs as each listed name is taken.
var searched func(name string)

// deadlineOr is err from starting git, or the deadline's truncation.
func deadlineOr(ctx, lctx context.Context, out Matches, err error) (Matches, error) {
	switch {
	case ctx.Err() != nil:
		return Matches{}, ctx.Err()
	case lctx.Err() != nil:
		out.TruncatedBy = "deadline"
		return out, nil
	}
	return Matches{}, err
}

// nextName is the next NUL-ended name of a listing, "" for one over
// maxPath, whose rest is read past.
func nextName(r *bufio.Reader) (string, error) {
	var name []byte
	long := false
	for {
		chunk, err := r.ReadSlice(0)
		if !long {
			name = append(name, chunk...)
			if len(name) > maxPath+1 {
				long, name = true, nil
			}
		}
		switch {
		case err == nil && long:
			return "", nil
		case err == nil:
			return string(name[:len(name)-1]), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		}
		return "", err
	}
}

// outOfMemory reports whether git ended for want of memory: it says so,
// or the helper could not exec it under the cap, or the kernel killed it.
func outOfMemory(err error, stderr string) bool {
	s := strings.ToLower(stderr)
	if strings.Contains(s, "out of memory") || strings.Contains(s, "cannot allocate memory") {
		return true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return ws.Signal() == syscall.SIGSEGV || ws.Signal() == syscall.SIGABRT || ws.Signal() == syscall.SIGBUS
		}
	}
	return false
}

func pinnedConflict(err error) bool {
	var pe *pinned.Error
	return errors.As(err, &pe) && pe.Code() == "conflict"
}

// limitedBuffer keeps the first n bytes written to it.
type limitedBuffer struct {
	b *bytes.Buffer
	n int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.n - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
