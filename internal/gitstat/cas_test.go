package gitstat

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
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
	ctx := context.Background()
	first := revParse(t, root, "HEAD")
	mustPlain(t, root, "branch", "fix")
	mustPlain(t, root, "commit", "-q", "--allow-empty", "-m", "second")
	mustPlain(t, root, "branch", "-f", "fix", "HEAD")
	if err := DeleteRefIf(ctx, root, "refs/heads/fix", first); !errors.Is(err, ErrRefMoved) {
		t.Fatalf("delete of a moved ref = %v, want ErrRefMoved", err)
	}
	if revParse(t, root, "refs/heads/fix") == "" {
		t.Fatal("the moved ref was deleted")
	}
	if err := DeleteRefIf(ctx, root, "refs/heads/fix", revParse(t, root, "HEAD")); err != nil {
		t.Fatal(err)
	}
	if revParse(t, root, "refs/heads/fix") != "" {
		t.Fatal("the ref is still there")
	}
}

// TestDeleteRemoteBranchIfMoved: a remote branch someone pushed to since
// is not deleted; one still at the expected commit is (B5).
func TestDeleteRemoteBranchIfMoved(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	ctx := context.Background()
	origin := filepath.Join(p.dir, "origin.git")
	mustPlain(t, p.dir, "init", "-q", "--bare", origin)
	first := revParse(t, root, "HEAD")
	mustPlain(t, root, "push", "-q", origin, "HEAD:refs/heads/fix")
	mustPlain(t, root, "commit", "-q", "--allow-empty", "-m", "second")
	mustPlain(t, root, "push", "-q", origin, "HEAD:refs/heads/fix")
	if err := DeleteRemoteBranchIf(ctx, root, origin, "fix", first); !errors.Is(err, ErrRefMoved) {
		t.Fatalf("delete of a moved remote branch = %v, want ErrRefMoved", err)
	}
	if revParse(t, origin, "refs/heads/fix") == "" {
		t.Fatal("the moved remote branch was deleted")
	}
	if err := DeleteRemoteBranchIf(ctx, root, origin, "fix", revParse(t, root, "HEAD")); err != nil {
		t.Fatal(err)
	}
	if revParse(t, origin, "refs/heads/fix") != "" {
		t.Fatal("the remote branch is still there")
	}
	if err := DeleteRemoteBranchIf(ctx, root, origin, "-x", first); err == nil {
		t.Fatal("a branch name that reads as an option was taken")
	}
}

// TestDeleteRefIfSymbolic: a branch made a symbolic ref to another at the
// same commit is deleted itself, never the branch it points to.
func TestDeleteRefIfSymbolic(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	head := revParse(t, root, "HEAD")
	mustPlain(t, root, "branch", "keep")
	mustPlain(t, root, "symbolic-ref", "refs/heads/topic", "refs/heads/keep")
	DeleteRefIf(context.Background(), root, "refs/heads/topic", head)
	if revParse(t, root, "refs/heads/keep") != head {
		t.Fatal("deleting topic deleted the branch it points to")
	}
}
