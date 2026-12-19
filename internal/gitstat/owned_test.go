package gitstat

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestOwned: MarkOwned marks one worktree, which Owned then finds by its
// path, also when git records the worktree's link as a relative path; a
// worktree made by hand and the main checkout are not owned. A mark that
// is a symlink, too large or for another path is neither written through
// nor taken, and an admin folder that is a symlink is refused.
func TestOwned(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(repo(t))
	if err != nil {
		t.Fatal(err)
	}
	feat, manual := filepath.Join(root, ".worktrees", "feat"), filepath.Join(root, ".worktrees", "manual")
	runGit(t, root, "worktree", "add", "--quiet", "-b", "feat", feat)
	runGit(t, root, "worktree", "add", "--quiet", "-b", "manual", manual)
	if err := MarkOwned(ctx, root, feat); err != nil {
		t.Fatal(err)
	}
	if !Owned(ctx, root, feat) || Owned(ctx, root, manual) || Owned(ctx, root, root) {
		t.Fatal("owned marks the wrong worktrees")
	}
	// worktree.useRelativePaths: gitdir names the worktree from the admin folder.
	admin, err := adminDir(ctx, root, feat)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(admin, filepath.Join(feat, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(admin, "gitdir"), []byte(rel+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !Owned(ctx, root, feat) {
		t.Fatal("a relative gitdir lost the mark")
	}
	if err := MarkOwned(ctx, root, feat); err != nil {
		t.Fatal("marking again:", err)
	}

	madmin, err := adminDir(ctx, root, manual)
	if err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(madmin, ownedMark)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// A regular mark for another path, or one over maxMark (that would
	// name this path once trimmed), is refused and left as it is.
	for _, body := range []string{feat + "\n", manual + "\n" + strings.Repeat(" ", maxMark)} {
		must(os.WriteFile(mark, []byte(body), 0o600))
		if err := MarkOwned(ctx, root, manual); err == nil {
			t.Fatalf("took a mark of %d bytes for another path", len(body))
		}
		if b, _ := os.ReadFile(mark); string(b) != body || Owned(ctx, root, manual) {
			t.Fatalf("mark %q", b)
		}
		must(os.Remove(mark))
	}

	// A mark that is a symlink to a file that names this path, elsewhere
	// or inside the admin folder (os.Root follows relative links), or a
	// dangling one: MarkOwned neither writes through it nor takes or
	// replaces it, and Owned does not read it.
	outside := filepath.Join(t.TempDir(), "outside")
	must(os.WriteFile(outside, []byte(manual+"\n"), 0o600))
	must(os.WriteFile(filepath.Join(madmin, "inside"), []byte(manual+"\n"), 0o600))
	if err := os.Symlink(outside, mark); err != nil {
		t.Skip("no symlinks:", err)
	}
	must(os.Remove(mark))
	for _, target := range []string{outside, "inside", "missing"} {
		must(os.Symlink(target, mark))
		if err := MarkOwned(ctx, root, manual); err == nil {
			t.Fatalf("took a mark that links to %s", target)
		}
		if Owned(ctx, root, manual) {
			t.Fatalf("a mark that links to %s counts", target)
		}
		if got, err := os.Readlink(mark); err != nil || got != target {
			t.Fatalf("the symlink to %s became %q %v", target, got, err)
		}
		must(os.Remove(mark))
	}
	if b, _ := os.ReadFile(outside); string(b) != manual+"\n" {
		t.Fatalf("the file the symlink names changed: %q", b)
	}
	if _, err := os.Lstat(filepath.Join(madmin, "missing")); !os.IsNotExist(err) {
		t.Fatalf("wrote through a dangling symlink: %v", err)
	}

	// The admin folder itself a symlink to a folder elsewhere: refused,
	// no mark lands there, and one put there does not count.
	away := filepath.Join(t.TempDir(), "admin")
	must(os.Rename(madmin, away))
	must(os.Symlink(away, madmin))
	if err := MarkOwned(ctx, root, manual); err == nil {
		t.Fatal("marked through a symlinked admin folder")
	}
	entries, err := os.ReadDir(away)
	must(err)
	if slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), ownedMark) }) {
		t.Fatal("a mark landed outside git's folder")
	}
	must(os.WriteFile(filepath.Join(away, ownedMark), []byte(manual+"\n"), 0o600))
	if Owned(ctx, root, manual) {
		t.Fatal("a symlinked admin folder counts")
	}
}

// TestMarkRace: a mark another writer publishes while MarkOwned writes
// its own is left as it is, and MarkOwned fails. Not parallel: the hook
// is the package's.
func TestMarkRace(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(repo(t))
	if err != nil {
		t.Fatal(err)
	}
	feat := filepath.Join(root, ".worktrees", "feat")
	runGit(t, root, "worktree", "add", "--quiet", "-b", "feat", feat)
	admin, err := adminDir(ctx, root, feat)
	if err != nil {
		t.Fatal(err)
	}
	mark, other := filepath.Join(admin, ownedMark), root+"\n"
	beforePublish = func() { os.WriteFile(mark, []byte(other), 0o600) }
	t.Cleanup(func() { beforePublish = func() {} })
	if err := MarkOwned(ctx, root, feat); err == nil {
		t.Fatal("replaced a mark published meanwhile")
	}
	if b, _ := os.ReadFile(mark); string(b) != other {
		t.Fatalf("the mark published meanwhile became %q", b)
	}
	// One that names the same path is MarkOwned's own outcome.
	other = feat + "\n"
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	if err := MarkOwned(ctx, root, feat); err != nil || !Owned(ctx, root, feat) {
		t.Fatal("a mark for the same path published meanwhile:", err)
	}
}

// TestMarkFitsWindowsPaths: a Windows path runs to 32,767 UTF-16 units,
// at most 3 bytes each in UTF-8, so any path MarkOwned writes, with its
// newline, is a mark readMark takes.
func TestMarkFitsWindowsPaths(t *testing.T) {
	if maxMark < 32767*3+1 {
		t.Fatalf("maxMark %d is under the longest Windows path", maxMark)
	}
}

// TestReadTreeState: the branch comes by its full name though a tag has
// the same short one, Unreached takes only that full name and counts no
// checkpoint, the key
// changes with staged content alone, and reading writes no index.
func TestReadTreeState(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	root := repo(t)
	feat := filepath.Join(root, ".worktrees", "feat")
	runGit(t, root, "worktree", "add", "--quiet", "-b", "feat", feat)
	runGit(t, root, "tag", "feat", "main")
	writeFile(t, feat, "work.txt", "w")
	commit(t, feat)

	st, err := ReadTreeState(ctx, feat)
	if err != nil {
		t.Fatal(err)
	}
	if st.BranchRef != "refs/heads/feat" || st.Branch != "feat" {
		t.Fatalf("branch %q %q", st.BranchRef, st.Branch)
	}
	if got, err := Unreached(ctx, root, st.Head, st.BranchRef); err != nil || len(got) != 1 || !strings.HasSuffix(got[0], "Test change") {
		t.Fatalf("unreached %q %v", got, err)
	}
	if _, err := Unreached(ctx, root, st.Head, "feat"); err == nil {
		t.Fatal("a short branch name was taken")
	}
	// Checkpoint and base refs go with the tab: they keep nothing.
	runGit(t, root, "update-ref", "refs/pitwall/turns/tab1/1", st.Head)
	runGit(t, root, "update-ref", "refs/pitwall/base/tab1", st.Head)
	if got, err := Unreached(ctx, root, st.Head, st.BranchRef); err != nil || len(got) != 1 {
		t.Fatalf("unreached with checkpoints %q %v", got, err)
	}
	runGit(t, root, "update-ref", "refs/pitwall/recovered/feat-1", st.Head)
	if got, err := Unreached(ctx, root, st.Head, st.BranchRef); err != nil || len(got) != 0 {
		t.Fatalf("unreached with a recovery ref %q %v", got, err)
	}
	runGit(t, root, "update-ref", "-d", "refs/pitwall/recovered/feat-1")

	// A staged change of the same size and time as the one before it.
	file := filepath.Join(feat, "file.txt")
	writeFile(t, feat, "file.txt", "AAAA\n")
	runGit(t, feat, "add", "file.txt")
	fi, _ := os.Stat(file)
	before, err := ReadTreeState(ctx, feat)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, feat, "file.txt", "BBBB\n")
	runGit(t, feat, "add", "file.txt")
	os.Chtimes(file, fi.ModTime(), fi.ModTime())
	after, err := ReadTreeState(ctx, feat)
	if err != nil {
		t.Fatal(err)
	}
	if before.Key == after.Key {
		t.Fatal("the key missed a staged change")
	}

	// A tracked file touched: git status would refresh the index and write it.
	runGit(t, feat, "add", "--all")
	runGit(t, feat, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-qm", "staged")
	index := strings.TrimSpace(runGit(t, feat, "rev-parse", "--git-path", "index"))
	if !filepath.IsAbs(index) {
		index = filepath.Join(feat, index)
	}
	later := time.Now().Add(time.Hour)
	os.Chtimes(file, later, later)
	old, _ := os.ReadFile(index)
	if _, err := ReadTreeState(ctx, feat); err != nil {
		t.Fatal(err)
	}
	if _, err := Status(ctx, feat); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(index); !bytes.Equal(old, now) {
		t.Fatal("reading the worktree wrote its index")
	}
}
