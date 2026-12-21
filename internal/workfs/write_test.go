package workfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// TestFSWriteParentSwapToGit: src swapped for a relative symlink to .git
// between its check and its open; every command answers conflict and
// .git is untouched (kept from bf0525bc).
func TestFSWriteParentSwapToGit(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "src", "config"), "mine\n")
	gitConfig, _ := os.ReadFile(filepath.Join(dir, ".git", "config"))
	src := filepath.Join(dir, "src")
	t.Cleanup(func() { afterCheck = nil })
	for name, run := range map[string]func() error{
		"write": func() error {
			_, err := r.Write(context.Background(), "src/config", "[core]\n\thooksPath = /tmp/evil\n")
			return err
		},
		"write new": func() error { _, err := r.Write(context.Background(), "src/new", "x"); return err },
		"read":      func() error { _, err := r.Read("src/config"); return err },
		"list":      func() error { _, err := r.List(context.Background(), "src", 0); return err },
	} {
		swapped := false
		afterCheck = func(part string) {
			if part == "src" && !swapped {
				swapped = true
				os.Rename(src, src+".away")
				os.Symlink(".git", src)
			}
		}
		err := run()
		afterCheck = nil
		if !swapped {
			t.Fatalf("%s: the swap did not run", name)
		}
		os.Remove(src)
		os.Rename(src+".away", src)
		if codeOf(err) != "conflict" {
			t.Errorf("%s after the swap: %v, want conflict", name, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".git", "config")); string(b) != string(gitConfig) {
		t.Errorf(".git/config is %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "new")); err == nil {
		t.Error("a write landed in .git")
	}
}

// TestFSWriteAgentConfigRefused: agent config is never written.
func TestFSWriteAgentConfigRefused(t *testing.T) {
	dir, r := repo(t, Guard{})
	for _, p := range []string{".claude/settings.json", "sub/.mcp.json", ".ENVRC", "a/.Codex/config.toml", ".gemini/x", ".pitwall/agents/x.md"} {
		if _, err := r.Write(context.Background(), p, "x"); codeOf(err) != "refused" {
			t.Errorf("Write(%q) = %v, want refused", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "sub")); err == nil {
		t.Error("a refused write made its folder")
	}
	write(t, filepath.Join(dir, ".claude", "notes.md"), "read me")
	if text, err := r.Read(".claude/notes.md"); err != nil || text != "read me" {
		t.Errorf("Read(.claude/notes.md) = %q, %v: reads are not refused", text, err)
	}
}

// TestFSWrite: new files and folders, a kept mode, a symlink and a hard
// link at the name refused, the size limit.
func TestFSWrite(t *testing.T) {
	dir, r := repo(t, Guard{})
	writeServed(t, r)
	if w, err := r.Write(context.Background(), "a/b/c.txt", "hi"); err != nil || w != "" {
		t.Fatalf("Write = %q, %v", w, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a", "b", "c.txt")); string(b) != "hi" {
		t.Fatalf("c.txt = %q", b)
	}
	os.Chmod(filepath.Join(dir, "a", "b", "c.txt"), 0o640)
	if _, err := r.Write(context.Background(), "a/b/c.txt", "again"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "a", "b", "c.txt")); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640 kept", fi.Mode().Perm())
	}
	os.Symlink("a/b/c.txt", filepath.Join(dir, "link"))
	if _, err := r.Write(context.Background(), "link", "x"); codeOf(err) != "invalid" {
		t.Errorf("Write over a symlink = %v, want invalid", err)
	}
	if err := os.Link(filepath.Join(dir, "a", "b", "c.txt"), filepath.Join(dir, "hard")); err == nil {
		if _, err := r.Write(context.Background(), "hard", "x"); codeOf(err) != "refused" {
			t.Errorf("Write over a hard link = %v, want refused", err)
		}
	}
	if _, err := r.Write(context.Background(), "big", strings.Repeat("a", MaxFileBytes+1)); codeOf(err) != "tooLarge" {
		t.Errorf("Write over the limit = %v, want tooLarge", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "big")); err == nil {
		t.Error("a write over the limit wrote")
	}
}

// TestFSWriteDurability: file flush, rename, folder flush, in that order;
// a failure before the rename leaves the old bytes and no temporary file;
// a failed folder flush answers ok with the warning.
func TestFSWriteDurability(t *testing.T) {
	dir, r := repo(t, Guard{})
	writeServed(t, r)
	write(t, filepath.Join(dir, "f"), "old")
	var steps []string
	f0, r0, d0 := syncFile, rename, syncDir
	t.Cleanup(func() { syncFile, rename, syncDir = f0, r0, d0 })
	syncFile = func(f *os.File) error { steps = append(steps, "file"); return f0(f) }
	rename = func(d *os.File, from, to string, w, o pinned.ID) error {
		steps = append(steps, "rename")
		return r0(d, from, to, w, o)
	}
	syncDir = func(d *os.Root) error { steps = append(steps, "folder"); return d0(d) }
	if w, err := r.Write(context.Background(), "f", "new"); err != nil || w != "" {
		t.Fatalf("Write = %q, %v", w, err)
	}
	if !slices.Equal(steps, []string{"file", "rename", "folder"}) {
		t.Fatalf("steps %v", steps)
	}
	syncFile = func(*os.File) error { return errors.New("disk on fire") }
	if _, err := r.Write(context.Background(), "f", "lost"); err == nil {
		t.Fatal("a failed flush answered ok")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "f")); string(b) != "new" {
		t.Fatalf("f = %q after a failed write, want new", b)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".pitwall-") {
			t.Fatalf("temporary file %s left", e.Name())
		}
	}
	syncFile = f0
	syncDir = func(*os.Root) error { return errors.New("no flush") }
	if w, err := r.Write(context.Background(), "f", "newer"); err != nil || w != FolderNotFlushed {
		t.Fatalf("Write with a failed folder flush = %q, %v; want ok with the warning", w, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "f")); string(b) != "newer" {
		t.Fatalf("f = %q", b)
	}
}

// TestFSWriteCanceled: a client gone before the commit point changes
// nothing and leaves no temporary file.
func TestFSWriteCanceled(t *testing.T) {
	dir, r := repo(t, Guard{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Write(ctx, "f", "x"); err == nil {
		t.Fatal("a canceled write answered ok")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != ".git" {
			t.Fatalf("%s left after a canceled write", e.Name())
		}
	}
}

// TestFSWriteNewFoldersFlushed: each folder Write makes is flushed into
// its parent; a failed flush there answers with the warning.
func TestFSWriteNewFoldersFlushed(t *testing.T) {
	_, r := repo(t, Guard{})
	writeServed(t, r)
	d0 := syncDir
	t.Cleanup(func() { syncDir = d0 })
	n := 0
	syncDir = func(d *os.Root) error { n++; return d0(d) }
	if w, err := r.Write(context.Background(), "a/b/f", "x"); err != nil || w != "" {
		t.Fatalf("Write = %q, %v", w, err)
	}
	if n != 3 { // the top for a, a for b, b for f
		t.Fatalf("%d folder flushes, want 3", n)
	}
	_, r = repo(t, Guard{})
	syncDir = func(d *os.Root) error {
		if n++; n == 1 {
			return errors.New("no flush")
		}
		return d0(d)
	}
	n = 0
	if w, err := r.Write(context.Background(), "c/f", "x"); err != nil || w != FolderNotFlushed {
		t.Fatalf("Write = %q, %v, want the warning", w, err)
	}
}

// writeServed skips off Linux, once Write has shown what it does there:
// a new file is made, and replacing it answers the refusal and keeps its
// bytes, since only Linux has the atomic swap.
func writeServed(t *testing.T, r *Root) {
	t.Helper()
	if runtime.GOOS == "linux" {
		return
	}
	if _, err := r.Write(context.Background(), "served", "old"); err != nil {
		t.Fatalf("a new file on %s: %v", runtime.GOOS, err)
	}
	if _, err := r.Write(context.Background(), "served", "new"); codeOf(err) != "unsupported" {
		t.Fatalf("a replace on %s = %v, want unsupported", runtime.GOOS, err)
	}
	if b, err := r.Read("served"); err != nil || b != "old" {
		t.Fatalf("served = %q, %v after a refused replace, want old", b, err)
	}
	t.Skip("fsWriteFile is served on Linux only")
}

// TestFSWriteFinalSwap: the file Write checked, or its temporary file, is
// swapped for a symlink or another file before the commit point. The write
// answers conflict, the swapped-in entry stays as it is, and the file
// outside the repo keeps its bytes.
func TestFSWriteFinalSwap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("fsWriteFile is served on Linux only")
	}
	outside := filepath.Join(t.TempDir(), "outside")
	write(t, outside, "outside")
	t.Cleanup(func() { beforeCommit = nil })
	for _, x := range []struct {
		name string
		swap func(dir, tmp string)
		old  bool // the file exists before the write
	}{
		{"final to symlink", func(dir, _ string) { os.Remove(filepath.Join(dir, "f")); os.Symlink(outside, filepath.Join(dir, "f")) }, true},
		{"final to another file", func(dir, _ string) {
			os.Rename(filepath.Join(dir, "f"), filepath.Join(dir, "f.old"))
			write(t, filepath.Join(dir, "f"), "agent")
		}, true},
		{"new file made meanwhile", func(dir, _ string) { write(t, filepath.Join(dir, "f"), "agent") }, false},
		{"temporary to symlink", func(dir, tmp string) {
			os.Remove(filepath.Join(dir, tmp))
			os.Symlink(outside, filepath.Join(dir, tmp))
		}, true},
	} {
		t.Run(x.name, func(t *testing.T) {
			dir, r := repo(t, Guard{})
			if x.old {
				write(t, filepath.Join(dir, "f"), "old")
			}
			beforeCommit = func(tmp string) { x.swap(dir, tmp) }
			if _, err := r.Write(context.Background(), "f", "new"); codeOf(err) != "conflict" {
				t.Fatalf("Write = %v, want conflict", err)
			}
			if b, _ := os.ReadFile(outside); string(b) != "outside" {
				t.Fatalf("outside = %q", b)
			}
			fi, err := os.Lstat(filepath.Join(dir, "f"))
			if err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "f"))
			switch x.name {
			case "final to symlink":
				if fi.Mode()&os.ModeSymlink == 0 {
					t.Fatal("the symlink was replaced")
				}
			case "temporary to symlink":
				if string(b) != "old" || !fi.Mode().IsRegular() {
					t.Fatalf("f = %q, %v; want the old bytes", b, fi.Mode())
				}
			default:
				if string(b) != "agent" {
					t.Fatalf("f = %q, want the agent's bytes", b)
				}
			}
		})
	}
}
