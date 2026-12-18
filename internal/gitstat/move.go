package gitstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// moveStep runs before each step of MoveChanges that writes; tests make
// one fail.
var moveStep = func(step string) error { return nil }

// stashIdentity signs the stash commits MoveChanges makes, which git
// refuses to write in a repository with no user configured.
var stashIdentity = []string{"GIT_AUTHOR_NAME=pitwall", "GIT_AUTHOR_EMAIL=pitwall@localhost", "GIT_COMMITTER_NAME=pitwall", "GIT_COMMITTER_EMAIL=pitwall@localhost"}

// MoveChanges carries the uncommitted changes of the checkout at from
// (staged, unstaged and untracked files, binary and renamed ones included;
// ignored files stay) into tree, a clean worktree of the same repository
// at from's HEAD, and then leaves from clean.
//
// It checks that tree shows what from shows, entry by entry in git status
// and byte by byte, before it touches from. It cleans from with git stash,
// so from's changes also stay in that stash entry, whose commit it
// returns ("" when there was nothing to move). It refuses, changing
// nothing, a conflict or an operation in progress, a changed submodule, a
// repository inside an untracked folder, and a tree that is not clean or
// at another commit. On any error before from is cleaned, from is as it
// was and tree is back at its HEAD.
func MoveChanges(ctx context.Context, from, tree string) (stash string, err error) {
	if samePath(from, tree) {
		return "", errors.New("move to worktree: the worktree is the same folder as the checkout")
	}
	pre, err := moveStatus(ctx, from)
	if err != nil {
		return "", err
	}
	if err := movable(ctx, from, pre); err != nil {
		return "", err
	}
	headFrom, err := Head(ctx, from)
	if err != nil {
		return "", err
	}
	if headTree, err := Head(ctx, tree); err != nil {
		return "", err
	} else if headTree != headFrom {
		return "", fmt.Errorf("move to worktree: the worktree's HEAD %.12s is not the checkout's HEAD %.12s", headTree, headFrom)
	}
	if st, err := moveStatus(ctx, tree); err != nil {
		return "", err
	} else if slices.ContainsFunc(st, func(e moveEntry) bool {
		// A [worktrees] copy of one of from's untracked files may be there already.
		return e.kind != '?' || !slices.ContainsFunc(pre, func(p moveEntry) bool { return p.rec == e.rec })
	}) {
		return "", errors.New("move to worktree: the worktree already has changes")
	}
	if len(pre) == 0 {
		return "", nil
	}
	if err := carry(ctx, from, tree, pre); err != nil {
		return "", moveCleanup(ctx, tree, err)
	}
	return cleanFrom(ctx, from, tree)
}

// moveEntry is one record of git status --porcelain=v2: the record as git
// wrote it, with the path it names and, for an untracked one, its kind.
type moveEntry struct {
	rec, path string
	kind      byte // '1', '2', 'u' or '?'
	sub       string
}

// moveStatus is git status of dir as moveEntry records, every untracked
// file listed on its own and submodules never ignored.
func moveStatus(ctx context.Context, dir string) ([]moveEntry, error) {
	out, err := git(ctx, dir, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return nil, err
	}
	var es []moveEntry
	recs := strings.Split(out, "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if r == "" {
			continue
		}
		e := moveEntry{rec: r, kind: r[0]}
		var f []string
		switch e.kind {
		case '1':
			f = strings.SplitN(r, " ", 9)
		case '2':
			if f = strings.SplitN(r, " ", 10); i+1 < len(recs) {
				i++
				e.rec += "\x00" + recs[i] // the path it was renamed from
			}
		case 'u':
			f = strings.SplitN(r, " ", 11)
		case '?':
			e.path = r[2:]
		default:
			continue // '!' (ignored) and '#' headers are not asked for
		}
		if len(f) > 2 {
			e.sub, e.path = f[2], f[len(f)-1]
		}
		es = append(es, e)
	}
	return es, nil
}

// movable refuses what MoveChanges cannot carry without losing state.
func movable(ctx context.Context, dir string, es []moveEntry) error {
	for _, e := range es {
		switch {
		case e.kind == 'u':
			return fmt.Errorf("move to worktree: %s has a merge conflict; resolve it first", e.path)
		case e.sub != "" && e.sub[0] == 'S':
			return fmt.Errorf("move to worktree: submodule %s has changes; commit or reset them first", e.path)
		case e.kind == '?' && strings.HasSuffix(e.path, "/"):
			return fmt.Errorf("move to worktree: %s is another git repository inside this one; move or commit it first", e.path)
		case slices.ContainsFunc(strings.Split(e.path, "/"), func(s string) bool { return strings.EqualFold(s, ".git") }):
			return fmt.Errorf("move to worktree: %s is under a .git folder", e.path)
		}
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		p, err := git(ctx, dir, "rev-parse", "--git-path", name)
		if err != nil {
			return err
		}
		if p = strings.TrimSpace(p); !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("move to worktree: a merge, rebase, cherry-pick or revert is in progress in %s (%s); finish or abort it first", dir, name)
		}
	}
	return nil
}

// carry writes from's changes in es into tree and checks the result.
func carry(ctx context.Context, from, tree string, es []moveEntry) error {
	// git stash create records the index and the tracked files without
	// changing anything; apply --index puts both back in tree.
	sha, err := gitWith(ctx, from, stashIdentity, "", "stash", "create")
	if err != nil {
		return err
	}
	if sha = strings.TrimSpace(sha); sha != "" {
		if err := moveStep("apply"); err != nil {
			return err
		}
		if _, err := gitWith(ctx, tree, stashIdentity, "", "stash", "apply", "--index", "-q", sha); err != nil {
			return err
		}
	}
	if err := moveStep("copy"); err != nil {
		return err
	}
	for _, e := range es {
		if e.kind == '?' {
			if err := copyUntracked(from, tree, e.path); err != nil {
				return err
			}
		}
	}
	if err := moveStep("verify"); err != nil {
		return err
	}
	return movedSame(ctx, from, tree, es)
}

// copyUntracked copies the untracked file rel of from into tree, keeping
// its mode, or the link a symlink holds. A file tree has already (from
// [worktrees] copy or link) must hold the same bytes.
func copyUntracked(from, tree, rel string) error {
	src, dst := filepath.Join(from, filepath.FromSlash(rel)), filepath.Join(tree, filepath.FromSlash(rel))
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		if same, err := sameFile(src, dst); err != nil || !same {
			return fmt.Errorf("move to worktree: %s is in the worktree already, with other contents", rel)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		to, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(to, dst)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, fi.Mode().Perm())
}

// sameFile is whether a and b are the same link, or hold the same bytes.
func sameFile(a, b string) (bool, error) {
	la, errA := os.Readlink(a)
	lb, errB := os.Readlink(b)
	if errA == nil || errB == nil {
		return errA == nil && errB == nil && la == lb, nil
	}
	ba, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	bb, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ba, bb), nil
}

// movedSame checks that tree's git status is pre, from's at the start,
// that from's still is, and that each changed path holds the same bytes
// in both.
func movedSame(ctx context.Context, from, tree string, pre []moveEntry) error {
	for _, dir := range []string{tree, from} {
		st, err := moveStatus(ctx, dir)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(st, pre, func(a, b moveEntry) bool { return a.rec == b.rec }) {
			if dir == from {
				return errors.New("move to worktree: files changed in the checkout during the move; try again once the agent is idle")
			}
			return errors.New("move to worktree: the worktree does not show the same changes as the checkout")
		}
	}
	for _, e := range pre {
		a, b := filepath.Join(from, filepath.FromSlash(e.path)), filepath.Join(tree, filepath.FromSlash(e.path))
		_, errA := os.Lstat(a)
		_, errB := os.Lstat(b)
		if errA != nil || errB != nil {
			if errors.Is(errA, fs.ErrNotExist) && errors.Is(errB, fs.ErrNotExist) {
				continue // deleted in both
			}
			return fmt.Errorf("move to worktree: %s differs in the worktree", e.path)
		}
		if same, err := sameFile(a, b); err != nil || !same {
			return fmt.Errorf("move to worktree: %s differs in the worktree", e.path)
		}
	}
	return nil
}

// cleanFrom stashes from's changes, untracked files included, which
// leaves it clean and keeps a copy, and returns the stash entry's commit.
func cleanFrom(ctx context.Context, from, tree string) (string, error) {
	if err := moveStep("clean"); err != nil {
		return "", moveCleanup(ctx, tree, err)
	}
	msg := "pitwall: moved to " + tree
	if _, err := gitWith(ctx, from, stashIdentity, "", "stash", "push", "-q", "--include-untracked", "-m", msg); err != nil {
		return "", fmt.Errorf("move to worktree: the changes are in %s, but %s still has them: %w", tree, from, err)
	}
	sha, err := git(ctx, from, "rev-parse", "-q", "--verify", "refs/stash")
	if err != nil {
		return "", fmt.Errorf("move to worktree: the changes are in %s; find %s's copy in git stash list: %w", tree, from, err)
	}
	return strings.TrimSpace(sha), nil
}

// moveCleanup resets tree after err stopped a move before from changed:
// tree is the fresh worktree the caller made for the move.
func moveCleanup(ctx context.Context, tree string, err error) error {
	_, rerr := git(ctx, tree, "reset", "-q", "--hard", "HEAD")
	_, cerr := git(ctx, tree, "clean", "-q", "-f", "-d")
	return errors.Join(err, rerr, cerr)
}

// samePath is whether a and b name one folder, symlinks resolved.
func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
