package gitstat

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// moveRepo is a repo with a tracked text file, binary file and a file to
// rename, and a fresh worktree of its HEAD to move changes into.
func moveRepo(t *testing.T) (from, tree string) {
	t.Helper()
	from = repo(t)
	if err := os.WriteFile(filepath.Join(from, "logo.bin"), []byte{0, 1, 2, 0xff, 0}, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, from, "old.txt", "rename me\n")
	commit(t, from)
	tree = filepath.Join(from, ".worktrees", "moved")
	runGit(t, from, "worktree", "add", "-q", "-b", "moved", tree, "HEAD")
	return from, tree
}

// dirty gives from every kind of change MoveChanges carries: staged,
// unstaged, both on one file, a staged rename, a binary edit, a deletion
// and untracked files.
func dirty(t *testing.T, from string) {
	t.Helper()
	writeFile(t, from, "file.txt", "one\nstaged\n")
	runGit(t, from, "add", "file.txt")
	writeFile(t, from, "file.txt", "one\nstaged\nunstaged\n")
	runGit(t, from, "mv", "old.txt", "new.txt")
	if err := os.WriteFile(filepath.Join(from, "logo.bin"), []byte{0, 9, 9, 0xfe, 0, 7}, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, from, "notes.md", "untracked\n")
	if err := os.MkdirAll(filepath.Join(from, "deep", "er"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "deep", "er", "blob.bin"), []byte{0, 0, 1}, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMoveChangesCarriesEverything(t *testing.T) {
	from, tree := moveRepo(t)
	dirty(t, from)
	before := runGit(t, from, "status", "--porcelain=v2", "--untracked-files=all")
	staged := runGit(t, from, "diff", "--cached", "--binary", "-M")
	unstaged := runGit(t, from, "diff", "--binary")

	stash, err := MoveChanges(context.Background(), from, tree)
	if err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, tree, "status", "--porcelain=v2", "--untracked-files=all"); got != before {
		t.Errorf("tree status:\n%s\nwant:\n%s", got, before)
	}
	if got := runGit(t, tree, "diff", "--cached", "--binary", "-M"); got != staged {
		t.Errorf("staged changes differ:\n%s\nwant:\n%s", got, staged)
	}
	if got := runGit(t, tree, "diff", "--binary"); got != unstaged {
		t.Errorf("unstaged changes differ:\n%s\nwant:\n%s", got, unstaged)
	}
	for name, want := range map[string]string{"notes.md": "untracked\n", "deep/er/blob.bin": "\x00\x00\x01", "logo.bin": "\x00\x09\x09\xfe\x00\x07", "new.txt": "rename me\n"} {
		if got := readFile(t, tree, name); got != want {
			t.Errorf("%s in tree = %q, want %q", name, got, want)
		}
	}
	if got := runGit(t, from, "status", "--porcelain", "--untracked-files=all"); got != "" {
		t.Errorf("from is not clean:\n%s", got)
	}
	// The original's changes stay in the stash entry, untracked files too.
	if stash == "" || runGit(t, from, "rev-parse", "refs/stash") != stash {
		t.Fatalf("stash = %q, refs/stash = %q", stash, runGit(t, from, "rev-parse", "refs/stash"))
	}
	if got := runGit(t, from, "show", stash+"^3:notes.md"); got != "untracked" {
		t.Errorf("stash keeps notes.md as %q", got)
	}
}

func TestMoveChangesNothingToMove(t *testing.T) {
	parallel(t)
	from, tree := moveRepo(t)
	stash, err := MoveChanges(context.Background(), from, tree)
	if err != nil || stash != "" {
		t.Fatalf("MoveChanges = %q, %v; want no stash, no error", stash, err)
	}
}

func TestMoveChangesUntrackedOnly(t *testing.T) {
	parallel(t)
	from, tree := moveRepo(t)
	writeFile(t, from, "only.txt", "new\n")
	if _, err := MoveChanges(context.Background(), from, tree); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, tree, "only.txt"); got != "new\n" {
		t.Errorf("only.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(from, "only.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("only.txt still in from: %v", err)
	}
}

// TestMoveChangesFailureMidway fails each step after the first write to
// tree: from keeps every change, and tree is back to its HEAD.
func TestMoveChangesFailureMidway(t *testing.T) {
	for _, step := range []string{"copy", "verify", "clean"} {
		t.Run(step, func(t *testing.T) {
			from, tree := moveRepo(t)
			dirty(t, from)
			before := runGit(t, from, "status", "--porcelain=v2", "--untracked-files=all")
			saved := moveStep
			t.Cleanup(func() { moveStep = saved })
			boom := errors.New("injected")
			moveStep = func(s string) error {
				if s == step {
					return boom
				}
				return nil
			}
			if _, err := MoveChanges(context.Background(), from, tree); !errors.Is(err, boom) {
				t.Fatalf("MoveChanges error = %v, want the injected one", err)
			}
			if got := runGit(t, from, "status", "--porcelain=v2", "--untracked-files=all"); got != before {
				t.Errorf("from changed:\n%s\nwant:\n%s", got, before)
			}
			if got := readFile(t, from, "notes.md"); got != "untracked\n" {
				t.Errorf("from's notes.md = %q", got)
			}
			if got := runGit(t, tree, "status", "--porcelain", "--untracked-files=all"); got != "" {
				t.Errorf("tree not reset:\n%s", got)
			}
			if out, _ := git(context.Background(), from, "rev-parse", "-q", "--verify", "refs/stash"); strings.TrimSpace(out) != "" {
				t.Errorf("a failed move left a stash entry %s", out)
			}
		})
	}
}

func TestMoveChangesRefuses(t *testing.T) {
	parallel(t)
	cases := map[string]struct {
		setup func(t *testing.T, from, tree string)
		want  string
	}{
		"conflict": {func(t *testing.T, from, _ string) {
			runGit(t, from, "checkout", "-q", "-b", "side")
			writeFile(t, from, "file.txt", "side\n")
			commit(t, from)
			runGit(t, from, "checkout", "-q", "main")
			writeFile(t, from, "file.txt", "main\n")
			commit(t, from)
			git(context.Background(), from, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "merge", "side") // conflicts
		}, "merge conflict"},
		"nested repository": {func(t *testing.T, from, _ string) {
			nested := filepath.Join(from, "vendor", "lib")
			if err := os.MkdirAll(nested, 0o700); err != nil {
				t.Fatal(err)
			}
			runGit(t, nested, "init", "-q")
			writeFile(t, nested, "x.txt", "x\n")
		}, "another git repository"},
		"submodule change": {func(t *testing.T, from, _ string) {
			sub := repo(t)
			runGit(t, from, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
			commit(t, from)
			runGit(t, filepath.Join(from, "sub"), "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "moved on")
		}, "submodule sub has changes"},
		"same folder": {func(t *testing.T, from, tree string) {}, "same folder"},
		"rebase in progress": {func(t *testing.T, from, _ string) {
			p := runGit(t, from, "rev-parse", "--git-path", "rebase-merge")
			if !filepath.IsAbs(p) {
				p = filepath.Join(from, p)
			}
			if err := os.MkdirAll(p, 0o700); err != nil {
				t.Fatal(err)
			}
		}, "in progress"},
		"different HEAD": {func(t *testing.T, from, tree string) {
			writeFile(t, tree, "file.txt", "ahead\n")
			commit(t, tree)
		}, "is not the checkout's HEAD"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			parallel(t)
			from, tree := moveRepo(t)
			c.setup(t, from, tree)
			writeFile(t, from, "keep.txt", "keep\n")
			to := tree
			if name == "same folder" {
				to = from
			}
			before := runGit(t, from, "status", "--porcelain=v2", "--untracked-files=all")
			_, err := MoveChanges(context.Background(), from, to)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("MoveChanges error = %v, want one about %q", err, c.want)
			}
			if got := runGit(t, from, "status", "--porcelain=v2", "--untracked-files=all"); got != before {
				t.Errorf("from changed:\n%s\nwant:\n%s", got, before)
			}
		})
	}
}

// TestMoveChangesPreparedCopy carries an untracked file that [worktrees]
// copy put in the worktree already, and refuses a worktree with changes
// of its own.
func TestMoveChangesPreparedCopy(t *testing.T) {
	parallel(t)
	from, tree := moveRepo(t)
	writeFile(t, from, ".env", "KEY=1\n")
	writeFile(t, tree, ".env", "KEY=1\n")
	if _, err := MoveChanges(context.Background(), from, tree); err != nil {
		t.Fatal(err)
	}
	from, tree = moveRepo(t)
	writeFile(t, from, ".env", "KEY=1\n")
	writeFile(t, tree, "stray.txt", "x\n")
	if _, err := MoveChanges(context.Background(), from, tree); err == nil || !strings.Contains(err.Error(), "already has changes") {
		t.Fatalf("MoveChanges = %v, want a refusal of the changed worktree", err)
	}
	if got := readFile(t, from, ".env"); got != "KEY=1\n" {
		t.Errorf("from's .env = %q", got)
	}
}

func TestMoveChangesKeepsExecutableBit(t *testing.T) {
	parallel(t)
	from, tree := moveRepo(t)
	if err := os.WriteFile(filepath.Join(from, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := MoveChanges(context.Background(), from, tree); err != nil {
		t.Fatal(err)
	}
	a, err := os.Stat(filepath.Join(tree, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if b := []byte(readFile(t, tree, "run.sh")); !bytes.Equal(b, []byte("#!/bin/sh\n")) {
		t.Errorf("run.sh = %q", b)
	}
	if want := os.FileMode(0o755); a.Mode().Perm()&0o100 != want&0o100 && os.PathSeparator == '/' {
		t.Errorf("run.sh mode %v lost its executable bit", a.Mode())
	}
}
