package gitstat

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// ReadTreeStatePinned is ReadTreeState for a web removal (README B3, B7):
// each git is PinnedGit in the tree root holds, and none runs a filter or
// a diff driver, so no status and no diff-files, whose refresh hashes
// files through the repo's clean filters. Staged changes come from
// diff-index --cached, untracked files from ls-files --others, and
// unstaged ones from comparing each index entry with its file, read
// through root: one whose size, type, mtime or ctime differs, or whose
// mtime is as new as the index's, is hashed as git hashes it without
// filters. A checked-out submodule counts as changed. A file
// a clean filter rewrites (LFS, eol) that changed on disk since checkout
// counts as changed. Key stays empty.
func ReadTreeStatePinned(ctx context.Context, root *os.Root, r pinned.Repo) (TreeState, error) {
	var s TreeState
	run := func(args ...string) (string, error) {
		out, err := PinnedGit(ctx, root, r, args...).Output()
		return string(out), err
	}
	head, err := run("rev-parse", "--verify", "HEAD")
	if err != nil {
		return s, err
	}
	s.Head = strings.TrimSpace(head)
	// The full name: --short gives heads/x when a tag x exists too.
	if b, err := run("symbolic-ref", "--quiet", "HEAD"); err == nil {
		s.BranchRef = strings.TrimSpace(b)
		s.Branch = strings.TrimPrefix(s.BranchRef, "refs/heads/")
	} else if pinnedError(err) {
		return s, err
	}
	staged, err := run("diff-index", "--cached", "--name-only", "-z", "--no-renames", "--ignore-submodules=dirty", "HEAD")
	if err != nil {
		return s, err
	}
	untracked, err := run("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return s, err
	}
	index, err := run("ls-files", "-v", "--stage", "--debug", "-z")
	if err != nil {
		return s, err
	}
	since, err := indexTime(r)
	if err != nil {
		return s, err
	}
	changed := map[string]bool{}
	for _, list := range []string{staged, untracked} {
		for name := range strings.SplitSeq(list, "\x00") {
			if name != "" {
				changed[name] = true
			}
		}
	}
	entries, err := parseIndex(index)
	if err != nil {
		return s, err
	}
	for _, e := range entries {
		if !changed[e.path] && e.modified(root, since) {
			changed[e.path] = true
		}
	}
	for name := range changed {
		s.Changed = append(s.Changed, name)
	}
	slices.Sort(s.Changed)
	return s, nil
}

// pinnedError reports whether err is pinned's refusal or conflict, not
// git's own exit status.
func pinnedError(err error) bool {
	var pe *pinned.Error
	return errors.As(err, &pe)
}

// indexTime is the modification time of r's index, read through its
// admin folder's handle; zero when there is none yet.
func indexTime(r pinned.Repo) (time.Time, error) {
	admin, id, err := pinned.Open(r.GitDir)
	if err != nil {
		return time.Time{}, err
	}
	defer admin.Close()
	if id != r.GitDirID {
		return time.Time{}, errors.New("the tree's git folder is not the one it was trusted with")
	}
	fi, err := admin.Lstat("index")
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return fi.ModTime(), nil
}

// indexEntry is one line of ls-files -v --stage --debug.
type indexEntry struct {
	tag   byte // H cached; S skip-worktree; lower case: assume unchanged
	mode  string
	oid   string
	stage string
	path  string
	mtime time.Time
	ctime time.Time
	size  int64
}

// parseIndex reads ls-files -v --stage --debug -z: each entry is
// "<tag> <mode> <oid> <stage>\t<path>\0" and five debug lines.
func parseIndex(out string) ([]indexEntry, error) {
	var es []indexEntry
	for out != "" {
		hdr, rest, ok := strings.Cut(out, "\x00")
		if !ok {
			return nil, fmt.Errorf("ls-files: an entry without its end: %q", hdr)
		}
		meta, path, ok := strings.Cut(hdr, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 || len(f[0]) != 1 {
			return nil, fmt.Errorf("ls-files: %q", hdr)
		}
		e := indexEntry{tag: f[0][0], mode: f[1], oid: f[2], stage: f[3], path: path}
		for range 5 {
			line, after, ok := strings.Cut(rest, "\n")
			if !ok {
				return nil, fmt.Errorf("ls-files: %s: short debug lines", path)
			}
			rest = after
			line = strings.TrimSpace(line)
			for name, t := range map[string]*time.Time{"mtime: ": &e.mtime, "ctime: ": &e.ctime} {
				v, ok := strings.CutPrefix(line, name)
				if !ok {
					continue
				}
				sec, nsec, _ := strings.Cut(v, ":")
				a, err1 := strconv.ParseInt(sec, 10, 64)
				b, err2 := strconv.ParseInt(nsec, 10, 64)
				if err1 != nil || err2 != nil {
					return nil, fmt.Errorf("ls-files: %s: %s%q", path, name, v)
				}
				*t = time.Unix(a, b)
			}
			if v, ok := strings.CutPrefix(line, "size: "); ok {
				n, _, _ := strings.Cut(v, "\t")
				size, err := strconv.ParseInt(n, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("ls-files: %s: size %q", path, v)
				}
				e.size = size
			}
		}
		es = append(es, e)
		out = rest
	}
	return es, nil
}

// modified reports whether e's file in root differs from the index, as
// git status would tell without running a filter. A file pitwall cannot
// read counts as changed.
func (e indexEntry) modified(root *os.Root, since time.Time) bool {
	switch {
	case e.tag == 'S' || e.tag >= 'a' && e.tag <= 'z':
		return false // skip-worktree or assume-unchanged: git status skips them too
	case e.stage != "0":
		return true // unmerged
	case e.mode == "040000":
		return false // a sparse directory
	case e.mode == "160000":
		// A checked-out submodule: its commits are not read here, and its
		// repo is in the tree's admin folder, which the purge deletes.
		_, err := root.Lstat(e.path + "/.git")
		return err == nil
	}
	fi, err := root.Lstat(e.path)
	if err != nil {
		return true
	}
	link := e.mode == "120000"
	switch {
	case link != (fi.Mode().Type() == fs.ModeSymlink):
		return true
	case !link && !fi.Mode().IsRegular():
		return true
	case !link && (e.mode == "100755") != (fi.Mode().Perm()&0o100 != 0):
		return true
	case fi.Size() == e.size && fi.ModTime().Equal(e.mtime) && e.mtime.Before(since) && sameCtime(fi, e.ctime):
		return false // stat matches and is older than the index: not racy
	}
	h := newObjectHash(e.oid)
	if h == nil {
		return true
	}
	if link {
		target, err := root.Readlink(e.path)
		if err != nil {
			return true
		}
		fmt.Fprintf(h, "blob %d\x00%s", len(target), target)
	} else {
		f, err := root.OpenFile(e.path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return true
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			return true
		}
		fmt.Fprintf(h, "blob %d\x00", st.Size())
		if n, err := io.Copy(h, io.LimitReader(f, st.Size())); err != nil || n != st.Size() {
			return true
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)) != e.oid
}

// sameCtime reports whether fi's ctime is the one the index recorded: a
// same-size edit with its mtime set back still changes ctime.
func sameCtime(fi fs.FileInfo, ctime time.Time) bool {
	c, ok := changeTime(fi)
	return ok && c.Equal(ctime)
}

// newObjectHash is the hash of the repo's object format, told by the
// length of an object id; nil for neither.
func newObjectHash(oid string) hash.Hash {
	switch len(oid) {
	case 40:
		return sha1.New()
	case 64:
		return sha256.New()
	}
	return nil
}

// UnreachedPinned is Unreached with PinnedGit in the main checkout root
// holds (README B3).
func UnreachedPinned(ctx context.Context, root *os.Root, r pinned.Repo, head, except string) ([]string, error) {
	args, err := unreachedArgs(head, except)
	if err != nil {
		return nil, err
	}
	out, err := PinnedGit(ctx, root, r, args...).Output()
	if err != nil {
		return nil, err
	}
	return commitLines(string(out)), nil
}
