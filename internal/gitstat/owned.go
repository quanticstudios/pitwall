package gitstat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ownedMark is the file in a linked worktree's admin folder
// (<common dir>/worktrees/<id>/) that says pitwall made the worktree, and
// where. git deletes the folder, and the mark, with the worktree.
const ownedMark = "pitwall-owned"

// adminDir is the admin folder of root's linked worktree at path, both
// with symlinks resolved. It reads the files git keeps, so nothing runs
// inside path.
func adminDir(ctx context.Context, root, path string) (string, error) {
	common, err := git(ctx, root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(gitPath(strings.TrimSpace(common)), "worktrees")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name(), "gitdir"))
		if err != nil {
			continue
		}
		link := gitPath(strings.TrimSpace(string(b)))
		if !filepath.IsAbs(link) { // worktree.useRelativePaths: relative to the admin folder, as git reads it
			link = filepath.Join(dir, e.Name(), link)
		}
		tree, err := filepath.EvalSymlinks(filepath.Dir(link))
		if err == nil && tree == path {
			return filepath.Join(dir, e.Name()), nil
		}
	}
	return "", fmt.Errorf("%s is not a worktree of %s", path, root)
}

// canonical is root and path with symlinks resolved.
func canonical(root, path string) (string, string, error) {
	r, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	p, err := filepath.EvalSymlinks(path)
	return r, p, err
}

// beforePublish runs between writing a mark and publishing it: a test's
// window for another writer.
var beforePublish = func() {}

// MarkOwned records that pitwall made root's worktree at path. It
// writes only inside git's admin folder for the worktree, never through
// a symlink, takes a mark already there only when it names path, and
// never replaces one.
func MarkOwned(ctx context.Context, root, path string) error {
	root, path, err := canonical(root, path)
	if err != nil {
		return err
	}
	r, err := openAdmin(ctx, root, path)
	if err != nil {
		return err
	}
	defer r.Close()
	switch mark, err := readMark(r); {
	case err == nil && mark == path:
		return nil
	case err == nil || !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("the %s in git's folder for %s is not pitwall's mark for it (%v)", ownedMark, path, err)
	}
	// Whole or not at all: a new name with O_EXCL, linked into place,
	// which fails where a rename would replace a mark made meanwhile.
	tmp := ownedMark + "-" + rand.Text()
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer r.Remove(tmp)
	_, err = f.WriteString(path + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	beforePublish()
	if err := r.Link(tmp, ownedMark); err != nil {
		if mark, rerr := readMark(r); rerr == nil && mark == path {
			return nil // another MarkOwned for path won
		}
		return err
	}
	return nil
}

// openAdmin opens git's admin folder for root's worktree at path through
// an os.Root at git's common folder: worktrees and the worktree's folder
// in it must be real folders, and nothing it opens leaves the common
// folder.
func openAdmin(ctx context.Context, root, path string) (*os.Root, error) {
	dir, err := adminDir(ctx, root, path)
	if err != nil {
		return nil, err
	}
	common := filepath.Dir(filepath.Dir(dir)) // adminDir joins <common>/worktrees/<name>
	rel := filepath.Join("worktrees", filepath.Base(dir))
	c, err := os.OpenRoot(common)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	for _, p := range []string{"worktrees", rel} {
		if fi, err := c.Lstat(p); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("%s is not a folder in %s", p, common)
		}
	}
	return c.OpenRoot(rel)
}

// maxMark bounds the mark readMark reads: a path and a newline. A
// Windows path runs to 32,767 UTF-16 units, 3 bytes each at most in UTF-8.
const maxMark = 128 << 10

// readMark is the path the ownedMark file in r names. It reads the
// handle it opened: a regular file of at most maxMark bytes, never a
// FIFO's wait, and the same file Lstat found under the name, so never a
// symlink's target (os.Root follows links that stay inside it). Only a
// mark with nothing at its name is fs.ErrNotExist.
func readMark(r *os.Root) (string, error) {
	lfi, err := r.Lstat(ownedMark)
	if err != nil {
		return "", err
	}
	if !lfi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a plain file", ownedMark)
	}
	f, err := r.OpenFile(ownedMark, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("%s changed as it was read: %v", ownedMark, err) // %v: not ErrNotExist
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !os.SameFile(fi, lfi) {
		return "", fmt.Errorf("%s changed as it was read", ownedMark)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxMark+1))
	switch {
	case err != nil:
		return "", err
	case len(b) > maxMark:
		return "", fmt.Errorf("%s is over %d bytes", ownedMark, maxMark)
	}
	return strings.TrimSpace(string(b)), nil
}

// Owned reports whether root's worktree at path carries MarkOwned's mark
// for that same path. A folder git does not list as root's worktree is
// not owned.
func Owned(ctx context.Context, root, path string) bool {
	root, path, err := canonical(root, path)
	if err != nil {
		return false
	}
	r, err := openAdmin(ctx, root, path)
	if err != nil {
		return false
	}
	defer r.Close()
	mark, err := readMark(r)
	return err == nil && mark == path
}

// TreeState is a worktree's HEAD, branch and changes, with Key, a hash
// that changes whenever any of them, the staged content, or a changed
// file's size or time, do.
type TreeState struct {
	Head      string
	BranchRef string // refs/heads/<branch>; "" when HEAD is detached
	Branch    string // BranchRef without refs/heads/
	Changed   []string
	Key       string
}

// noLocks keeps git from refreshing the index as it reads: reading a
// worktree writes nothing (git-status "BACKGROUND REFRESH").
var noLocks = []string{"GIT_OPTIONAL_LOCKS=0"}

// ReadTreeState reads the worktree at path.
func ReadTreeState(ctx context.Context, path string) (TreeState, error) {
	var s TreeState
	r := newRunner(ctx, path)
	head, err := r.git(ctx, path, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return s, err
	}
	s.Head = strings.TrimSpace(head)
	// The full name: --short gives heads/x when a tag x exists too.
	if b, err := r.git(ctx, path, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		s.BranchRef = strings.TrimSpace(b)
		s.Branch = strings.TrimPrefix(s.BranchRef, "refs/heads/")
	}
	out, err := r.gitWith(ctx, path, noLocks, "", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=dirty")
	if err != nil {
		return s, err
	}
	index, err := r.gitWith(ctx, path, noLocks, "", "ls-files", "--stage", "-z")
	if err != nil {
		return s, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", s.Head, s.BranchRef, index, out)
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		name := e[3:]
		s.Changed = append(s.Changed, name)
		if e[0] == 'R' || e[0] == 'C' {
			i++ // the name it was renamed or copied from
		}
		if fi, err := os.Lstat(filepath.Join(path, gitPath(name))); err == nil {
			fmt.Fprintf(h, "%s\x00%d\x00%d\x00", name, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	s.Key = hex.EncodeToString(h.Sum(nil))
	return s, nil
}

// Unreached lists, as "<id> <subject>", up to 50 commits of head that no
// ref of root reaches, with ref except (a full name, refs/heads/<branch>)
// left out when set: what removing a worktree at head, and deleting
// branch except, would leave behind. Checkpoint and base refs do not
// count: closing the worktree's tab deletes them.
func Unreached(ctx context.Context, root, head, except string) ([]string, error) {
	args, err := unreachedArgs(head, except)
	if err != nil {
		return nil, err
	}
	out, err := git(ctx, root, args...)
	if err != nil {
		return nil, err
	}
	return commitLines(out), nil
}

func unreachedArgs(head, except string) ([]string, error) {
	if !isCommitID(head) {
		return nil, fmt.Errorf("head %q is not a commit id", head)
	}
	if except != "" && !strings.HasPrefix(except, "refs/heads/") {
		return nil, fmt.Errorf("%q is not a full branch ref", except)
	}
	args := []string{"log", "--format=%H %s", "--max-count=50", head, "--not"}
	if except != "" {
		args = append(args, "--exclude="+except)
	}
	return append(args, "--exclude=refs/pitwall/turns/*", "--exclude=refs/pitwall/base/*", "--single-worktree", "--all"), nil
}

func commitLines(out string) []string {
	var commits []string
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(line); line != "" {
			commits = append(commits, line)
		}
	}
	return commits
}

// KeepCommits points refs/pitwall/recovered/<name>-<head> at head, so
// the commits Unreached lists stay in root after their worktree goes.
func KeepCommits(ctx context.Context, root, name, head string) (string, error) {
	if !isCommitID(head) {
		return "", fmt.Errorf("head %q is not a commit id", head)
	}
	ref := "refs/pitwall/recovered/" + Slug(name) + "-" + head[:12]
	_, err := git(ctx, root, "update-ref", ref, head)
	return ref, err
}
