package workfs

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestFSIgnored: the listing has the files git ignores that a clone may
// bring, and leaves out tracked and untracked ones, wholly ignored
// folders, links, and names a clone refuses.
func TestFSIgnored(t *testing.T) {
	if !untracked {
		t.Skip("untracked files are listed on Linux only")
	}
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, ".gitignore"), ".env*\nnode_modules/\n*.log\n.claude/\n")
	write(t, filepath.Join(dir, ".env"), "A=1\n")
	write(t, filepath.Join(dir, "app/.env.local"), "B")
	write(t, filepath.Join(dir, "app/main.go"), "package app\n")
	git(t, dir, "add", "app/main.go")
	write(t, filepath.Join(dir, ".envrc"), "run me")
	write(t, filepath.Join(dir, "node_modules/x/index.js"), "x")
	write(t, filepath.Join(dir, ".claude/settings.json"), "{}")
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link.log")); err != nil {
		t.Fatal(err)
	}
	l, err := r.Ignored(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []IgnoredFile{{".env", 4}, {"app/.env.local", 1}}; !slices.Equal(l.Files, want) || l.Skipped != 2 || l.Truncated {
		t.Fatalf("listed %+v, want %v and 2 skipped", l, want)
	}
	if l, err := r.Ignored(context.Background(), 1); err != nil || len(l.Files) != 1 || !l.Truncated {
		t.Fatalf("limit 1: %+v %v", l, err)
	}
}
