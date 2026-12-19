package gitstat

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", ref).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// TestDeleteRefIfMoved: a local ref that moved since the client saw it is
// not deleted; one still at the expected commit is (B5).
func TestDeleteRefIfMoved(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	top, r := pinnedRepo(t, root)
	ctx := context.Background()
	first := revParse(t, root, "HEAD")
	mustPlain(t, root, "branch", "fix")
	mustPlain(t, root, "commit", "-q", "--allow-empty", "-m", "second")
	mustPlain(t, root, "branch", "-f", "fix", "HEAD")
	if err := DeleteRefIf(ctx, top, r, "refs/heads/fix", first); !errors.Is(err, ErrRefMoved) {
		t.Fatalf("delete of a moved ref = %v, want ErrRefMoved", err)
	}
	if revParse(t, root, "refs/heads/fix") == "" {
		t.Fatal("the moved ref was deleted")
	}
	if err := DeleteRefIf(ctx, top, r, "refs/heads/fix", revParse(t, root, "HEAD")); err != nil {
		t.Fatal(err)
	}
	if revParse(t, root, "refs/heads/fix") != "" {
		t.Fatal("the ref is still there")
	}
}

// TestDeleteRefIfReplacedRepo: a repo replaced at its trusted path by a
// clone with the same branch at the same commit keeps that branch: the
// compare-and-swap protects the repo, not only the ref's value.
func TestDeleteRefIfReplacedRepo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an open folder cannot be renamed on Windows")
	}
	p := newProbes(t)
	root := pinRepo(t, p, "")
	mustPlain(t, root, "branch", "fix")
	head := revParse(t, root, "HEAD")
	top, r := pinnedRepo(t, root)
	clone := filepath.Join(p.dir, "clone")
	mustPlain(t, p.dir, "clone", "-q", root, clone)
	mustPlain(t, clone, "branch", "fix", head)
	if err := os.Rename(root, root+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(clone, root); err != nil {
		t.Fatal(err)
	}
	if err := DeleteRefIf(context.Background(), top, r, "refs/heads/fix", head); codeOf(err) != "refused" {
		t.Fatalf("delete in a replaced repo = %v, want refused", err)
	}
	if revParse(t, root, "refs/heads/fix") != head {
		t.Fatal("the replacement's branch was deleted")
	}
}

// remoteBranch is a bare origin with branch fix pushed at the root's
// HEAD, and that commit.
func remoteBranch(t *testing.T, p *probes, root string) (string, string) {
	t.Helper()
	origin := filepath.Join(p.dir, "origin.git")
	mustPlain(t, p.dir, "init", "-q", "--bare", origin)
	mustPlain(t, root, "push", "-q", origin, "HEAD:refs/heads/fix")
	return origin, revParse(t, root, "HEAD")
}

// TestDeleteRemoteBranchIfMoved: a remote branch someone pushed to since
// is kept as moved; one still at the expected commit is deleted (B5).
func TestDeleteRemoteBranchIfMoved(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	top, r := pinnedRepo(t, root)
	ctx := context.Background()
	origin, first := remoteBranch(t, p, root)
	mustPlain(t, root, "commit", "-q", "--allow-empty", "-m", "second")
	mustPlain(t, root, "push", "-q", origin, "HEAD:refs/heads/fix")
	if got, err := DeleteRemoteBranchIf(ctx, top, r, origin, "fix", first); err != nil || got != (RemoteDeletion{Kept: "moved"}) {
		t.Fatalf("delete of a moved remote branch = %+v, %v, want kept: moved", got, err)
	}
	if revParse(t, origin, "refs/heads/fix") == "" {
		t.Fatal("the moved remote branch was deleted")
	}
	if got, err := DeleteRemoteBranchIf(ctx, top, r, origin, "fix", revParse(t, root, "HEAD")); err != nil || !got.Deleted {
		t.Fatalf("delete = %+v, %v, want deleted", got, err)
	}
	if revParse(t, origin, "refs/heads/fix") != "" {
		t.Fatal("the remote branch is still there")
	}
	if _, err := DeleteRemoteBranchIf(ctx, top, r, origin, "-x", first); err == nil {
		t.Fatal("a branch name that reads as an option was taken")
	}
}

// TestDeleteRemoteBranchOutcomes: every answer but the "-" flag is
// decided by what the remote holds afterwards, not by git's words. A
// branch someone deleted first is deleted; a refusal for another reason
// keeps it with git's words; a remote that cannot be reached is unknown.
func TestDeleteRemoteBranchOutcomes(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	top, r := pinnedRepo(t, root)
	ctx := context.Background()
	origin, head := remoteBranch(t, p, root)
	mustPlain(t, origin, "config", "receive.denyDeletes", "true")
	got, err := DeleteRemoteBranchIf(ctx, top, r, origin, "fix", head)
	if err != nil || got.Deleted || got.Unknown != "" || got.Kept == "" || got.Kept == "moved" {
		t.Fatalf("a refused deletion = %+v, %v, want kept with git's words", got, err)
	}
	mustPlain(t, origin, "config", "receive.denyDeletes", "false")
	mustPlain(t, origin, "update-ref", "-d", "refs/heads/fix")
	if got, err := DeleteRemoteBranchIf(ctx, top, r, origin, "fix", head); err != nil || got != (RemoteDeletion{Deleted: true}) {
		t.Fatalf("a branch deleted first = %+v, %v, want deleted", got, err)
	}
	if got, err := DeleteRemoteBranchIf(ctx, top, r, filepath.Join(p.dir, "missing.git"), "fix", head); err != nil || got.Unknown == "" {
		t.Fatalf("an unreachable remote = %+v, %v, want unknown", got, err)
	}
}

// TestDeleteRefIfSymbolic: a branch made a symbolic ref to another at the
// same commit is deleted itself, never the branch it points to.
func TestDeleteRefIfSymbolic(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	top, r := pinnedRepo(t, root)
	head := revParse(t, root, "HEAD")
	mustPlain(t, root, "branch", "keep")
	mustPlain(t, root, "symbolic-ref", "refs/heads/topic", "refs/heads/keep")
	if err := DeleteRefIf(context.Background(), top, r, "refs/heads/topic", head); err != nil {
		t.Fatalf("delete of a symbolic ref = %v", err)
	}
	if revParse(t, root, "refs/heads/topic") != "" {
		t.Fatal("the symbolic ref is still there")
	}
	if revParse(t, root, "refs/heads/keep") != head {
		t.Fatal("deleting topic deleted the branch it points to")
	}
}
