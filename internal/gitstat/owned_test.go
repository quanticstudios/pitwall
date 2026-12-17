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

	// A mark that is a symlink to a file elsewhere: MarkOwned neither
	// writes through it nor takes it, and Owned does not read it.
	outside := filepath.Join(t.TempDir(), "outside")
	must(os.WriteFile(outside, []byte("keep me\n"), 0o600))
	if err := os.Symlink(outside, mark); err != nil {
		t.Skip("no symlinks:", err)
	}
	if err := MarkOwned(ctx, root, manual); err == nil {
		t.Fatal("marked through a symlink")
	}
	if b, _ := os.ReadFile(outside); string(b) != "keep me\n" {
		t.Fatalf("the file the symlink names changed: %q", b)
	}
	if Owned(ctx, root, manual) {
		t.Fatal("a symlinked mark counts")
	}
	must(os.Remove(mark))

	// The admin folder itself a symlink to a folder elsewhere: refused,
	// and no mark lands there.
	away := filepath.Join(t.TempDir(), "admin")
	must(os.Rename(madmin, away))
	must(os.Symlink(away, madmin))
	if err := MarkOwned(ctx, root, manual); err == nil {
		t.Fatal("marked through a symlinked admin folder")
	}
	if _, err := os.Lstat(filepath.Join(away, ownedMark)); !os.IsNotExist(err) {
		t.Fatalf("a mark landed outside git's folder: %v", err)
	}
	if entries, _ := os.ReadDir(away); slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), ownedMark) }) {
		t.Fatal("a temporary mark landed outside git's folder")
	}
	if Owned(ctx, root, manual) {
		t.Fatal("a symlinked admin folder counts")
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
