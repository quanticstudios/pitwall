package gitstat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
