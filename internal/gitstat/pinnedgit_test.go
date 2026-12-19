package gitstat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// TestPinnedGitGuarded: git through PinnedGit keeps the runner's settings,
// so neither a repo's fsmonitor nor its hooks run, and WithCheck's deny
// check sees the argv first (B3).
func TestPinnedGitGuarded(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	mustPlain(t, root, "config", "core.fsmonitor", p.script("fsmonitor"))
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+p.script("hook")+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := pinned.Trust(root)
	if err != nil {
		t.Fatal(err)
	}
	top, err := r.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer top.Close()
	ctx := context.Background()
	for _, args := range [][]string{{"status"}, {"commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := PinnedGit(ctx, top, r, args...).Output(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if ran := p.ran(); len(ran) > 0 {
		t.Fatalf("ran %v through PinnedGit", ran)
	}
	deny := errors.New("denied")
	var saw []string
	ctx = WithCheck(ctx, func(argv []string) error { saw = argv; return deny })
	if err := PinnedGit(ctx, top, r, "status").Run(); !errors.Is(err, deny) || !slices.Equal(saw, []string{"git", "status"}) {
		t.Fatalf("a denied git = %v after %v, want the check's error", err, saw)
	}
}

// pinnedRepo trusts root and opens it, as a web handler does.
func pinnedRepo(t *testing.T, root string) (*os.Root, pinned.Repo) {
	t.Helper()
	r, err := pinned.Trust(root)
	if err != nil {
		t.Fatal(err)
	}
	top, err := r.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { top.Close() })
	return top, r
}

func codeOf(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	return ""
}

// TestPinnedGitChecksFirst: PinnedGit checks the deny rule and the pinned
// git folders before any git runs, its config reads included. A .git
// planted to lead to a repo whose config git cannot parse answers the
// pinned refusal, not that config's error, and a denied argv answers the
// deny check's error.
func TestPinnedGitChecksFirst(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	top, r := pinnedRepo(t, root)
	other := filepath.Join(p.dir, "other")
	mustPlain(t, p.dir, "init", "-q", other)
	if err := os.WriteFile(filepath.Join(other, ".git", "config"), []byte("[[[ not a config\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, ".git"), filepath.Join(p.dir, "moved.git")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := PinnedGit(ctx, top, r, "status").Run(); codeOf(err) != "refused" {
		t.Fatalf("PinnedGit through a planted .git = %v, want the pinned refusal", err)
	}
	deny := errors.New("denied")
	ctx = WithCheck(ctx, func([]string) error { return deny })
	if err := PinnedGit(ctx, top, r, "status").Run(); !errors.Is(err, deny) {
		t.Fatalf("a denied PinnedGit = %v, want the deny check's error first", err)
	}
}

// TestPinnedGitRunnerFlags: PinnedGit keeps the runner's flags. show gets
// --no-textconv, so the person's own textconv driver does not run,
// and credential.interactive is never.
func TestPinnedGitRunnerFlags(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "[diff \"probe\"]\n\ttextconv = "+p.script("textconv")+"\n")
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("* diff=probe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "f"), []byte("1\n"), 0o644)
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "one")
	os.WriteFile(filepath.Join(root, "f"), []byte("2\n"), 0o644)
	mustPlain(t, root, "commit", "-q", "-am", "two")
	p.ran()
	top, r := pinnedRepo(t, root)
	ctx := context.Background()
	if out, err := PinnedGit(ctx, top, r, "show", "HEAD").Output(); err != nil {
		t.Fatalf("show: %v %s", err, out)
	}
	if ran := p.ran(); len(ran) > 0 {
		t.Fatalf("ran %v through PinnedGit show", ran)
	}
	out, err := PinnedGit(ctx, top, r, "config", "--get", "credential.interactive").Output()
	if err != nil || strings.TrimSpace(string(out)) != "never" {
		t.Fatalf("credential.interactive = %q, %v, want never", out, err)
	}
}
