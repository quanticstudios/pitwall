package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// [worktrees] has port defaults and nothing to copy; a repo's own file
// wins key by key, and a path outside the repo is reported and dropped.
func TestLoadWorktrees(t *testing.T) {
	dir, repo := t.TempDir(), t.TempDir()
	cfg := write(t, dir, "config.toml", "")
	got, probs := LoadWorktrees(cfg, repo)
	if want := (WorktreeSettings{PortBase: 3000, PortStep: 10}); !reflect.DeepEqual(got, want) || probs != nil {
		t.Fatalf("defaults %+v %v, want %+v", got, probs, want)
	}

	write(t, dir, "config.toml", `[worktrees]
port_base = 4000
copy = [".env"]
setup = "make"
teardown = "make stop"
`)
	write(t, filepath.Join(repo, ".pitwall"), "worktree.toml", `link = ["node_modules", "../secrets"]
setup = "pnpm install"
teardown = "pnpm stop"
`)
	got, probs = LoadWorktrees(cfg, repo)
	want := WorktreeSettings{PortBase: 4000, PortStep: 10, Copy: []string{".env"}, Link: []string{"node_modules"}, Setup: "pnpm install", SetupFromRepo: true, Teardown: "pnpm stop", TeardownFromRepo: true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("repo over user: %+v, want %+v", got, want)
	}
	if m := msgs(probs); !strings.Contains(m, `.pitwall/worktree.toml:1: link: "../secrets" is not a path inside the repo`) {
		t.Errorf("problems %q", m)
	}

	// The user's own setup stays theirs when the repo's file sets none.
	write(t, filepath.Join(repo, ".pitwall"), "worktree.toml", `link = ["node_modules"]`)
	if got, _ = LoadWorktrees(cfg, repo); got.Setup != "make" || got.SetupFromRepo || got.Teardown != "make stop" || got.TeardownFromRepo {
		t.Errorf("user setup: %+v", got)
	}

	s, probs := LoadFile(write(t, dir, "config.toml", "[worktrees]\nport_step = 2.5\nport_base = 80\n"))
	if s.Worktrees.PortBase != 3000 || s.Worktrees.PortStep != 10 || len(probs) != 2 {
		t.Errorf("bad numbers: %+v %v", s.Worktrees, msgs(probs))
	}
}

func TestLoadWorktreesSparseCheckout(t *testing.T) {
	dir, repo := t.TempDir(), t.TempDir()
	cfg := write(t, dir, "config.toml", `[worktrees]
sparse_checkout = ["apps/default"]
`)
	// User config applies when the repo file is absent.
	got, probs := LoadWorktrees(cfg, repo)
	if !reflect.DeepEqual(got.SparseCheckout, []string{"apps/default"}) || probs != nil {
		t.Fatalf("user config: %+v %v", got.SparseCheckout, probs)
	}

	// Repo config wins over user config, accepts cone and no-cone patterns, and drops bad ones.
	write(t, filepath.Join(repo, ".pitwall"), "worktree.toml", `sparse_checkout = ["apps/web", "/docs/*.md", "!apps/web/big", "", "../outside", "a\nb"]
`)
	got, probs = LoadWorktrees(cfg, repo)
	want := []string{"apps/web", "/docs/*.md", "!apps/web/big"}
	if !reflect.DeepEqual(got.SparseCheckout, want) {
		t.Errorf("repo sparse_checkout = %q, want %q", got.SparseCheckout, want)
	}
	m := msgs(probs)
	for _, sub := range []string{`sparse_checkout: "" is empty`, `sparse_checkout: "../outside" cannot contain ..`, `contains a line break`} {
		if !strings.Contains(m, sub) {
			t.Errorf("problems %q missing %q", m, sub)
		}
	}

	// An explicit empty list in the repo file turns off user sparse_checkout.
	write(t, filepath.Join(repo, ".pitwall"), "worktree.toml", "sparse_checkout = []\n")
	got, probs = LoadWorktrees(cfg, repo)
	if len(got.SparseCheckout) != 0 || probs != nil {
		t.Errorf("empty override: %+v %v", got.SparseCheckout, probs)
	}
}
