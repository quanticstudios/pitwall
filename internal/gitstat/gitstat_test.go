package gitstat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(context.Background(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func writeFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "add", "--all")
	runGit(t, dir, "-c", "user.name=Gitstat Test", "-c", "user.email=gitstat@example.invalid", "-c", "commit.gpgsign=false", "commit", "-m", "Test change")
}

// longTempDir is t.TempDir by the name git prints for it: on Windows the
// long form of %TEMP%'s 8.3 short names (RUNNER~1).
func longTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		long, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		return long
	}
	return dir
}

func repo(t *testing.T) string {
	t.Helper()
	dir := longTempDir(t)
	runGit(t, dir, "init", "--initial-branch=main")
	// why: Windows runners set core.autocrlf, so files git writes back come out with CRLF.
	runGit(t, dir, "config", "core.autocrlf", "false")
	writeFile(t, dir, "file.txt", "one\ntwo\nthree\n")
	writeFile(t, dir, ".gitignore", ".worktrees/\n")
	commit(t, dir)
	return dir
}

func checkStats(t *testing.T, dir string, want model.BranchStats) {
	t.Helper()
	got, err := Stats(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Stats = %+v, want %+v", got, want)
	}
}

func TestStats(t *testing.T) {
	parallel(t)
	dir := repo(t)
	checkStats(t, dir, model.BranchStats{MergeStatus: model.MergeUpToDate, Base: "refs/heads/main", DefaultBranch: "main"})
	runGit(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "file.txt", "one\nthree\nfour\nfive\n")
	commit(t, dir)
	writeFile(t, dir, "staged.txt", "staged\n")
	runGit(t, dir, "add", "staged.txt")
	writeFile(t, dir, "file.txt", "one\nfour\nfive\nsix\n")
	writeFile(t, dir, "untracked.txt", "not in git diff\n")
	// From the merge base to the work tree: file.txt +3/-2, staged.txt +1.
	checkStats(t, dir, model.BranchStats{Additions: 4, Deletions: 2, Ahead: 1, MergeStatus: model.MergeClean, Base: "refs/heads/main", DefaultBranch: "main"})
	// A default-branch commit is excluded from the merge-base diff.
	runGit(t, dir, "stash", "push", "--include-untracked")
	runGit(t, dir, "checkout", "main")
	writeFile(t, dir, "base.txt", "default only\n")
	commit(t, dir)
	runGit(t, dir, "checkout", "feature")
	checkStats(t, dir, model.BranchStats{Additions: 2, Deletions: 1, Ahead: 1, Behind: 1, MergeStatus: model.MergeClean, Base: "refs/heads/main", DefaultBranch: "main"})
	runGit(t, dir, "checkout", "main")
	runGit(t, dir, "branch", "behind", "HEAD~1")
	runGit(t, dir, "checkout", "behind")
	checkStats(t, dir, model.BranchStats{Behind: 1, MergeStatus: model.MergeClean, Base: "refs/heads/main", DefaultBranch: "main"})
}

// TestCompare: a branch pushed to an origin off GitHub gets its compare
// page; one on GitHub, or not pushed, gets none.
func TestCompare(t *testing.T) {
	parallel(t)
	dir := repo(t)
	runGit(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "file.txt", "feature\n")
	commit(t, dir)
	want := model.BranchStats{Additions: 1, Deletions: 3, Ahead: 1, MergeStatus: model.MergeClean, Base: "refs/heads/main", DefaultBranch: "main"}
	runGit(t, dir, "remote", "add", "origin", "git@gitlab.example.com:me/widgets.git")
	checkStats(t, dir, want) // not pushed
	runGit(t, dir, "update-ref", "refs/remotes/origin/feature", "HEAD")
	runGit(t, dir, "branch", "--set-upstream-to=origin/feature")
	want.Compare = "https://gitlab.example.com/me/widgets/-/compare/main...feature"
	want.Pushed = true
	checkStats(t, dir, want)
	runGit(t, dir, "remote", "set-url", "origin", "https://github.com/me/widgets.git")
	want.Compare = ""
	checkStats(t, dir, want)

	for remote, url := range map[string]string{
		"https://codeberg.org/me/widgets.git":             "https://codeberg.org/me/widgets/compare/main...feature",
		"http://git.lan:3000/me/widgets":                  "http://git.lan:3000/me/widgets/compare/main...feature",
		"ssh://git@gitea.example.com:2222/me/widgets.git": "https://gitea.example.com/me/widgets/compare/main...feature",
		"git@gitlab.com:group/sub/widgets.git":            "https://gitlab.com/group/sub/widgets/-/compare/main...feature",
		"forge.example.com:me/widgets":                    "https://forge.example.com/me/widgets/compare/main...feature",
		"/srv/git/widgets.git":                            "",
		`C:\repos\widgets`:                                "",
	} {
		if got := compareURL(remote, "main", "feature"); got != url {
			t.Errorf("compareURL(%q) = %q, want %q", remote, got, url)
		}
	}
}

func TestMergeConflict(t *testing.T) {
	parallel(t)
	dir := repo(t)
	runGit(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "file.txt", "feature\ntwo\nthree\n")
	commit(t, dir)
	runGit(t, dir, "checkout", "main")
	writeFile(t, dir, "file.txt", "main\ntwo\nthree\n")
	commit(t, dir)
	runGit(t, dir, "checkout", "feature")
	checkStats(t, dir, model.BranchStats{Additions: 1, Deletions: 1, Ahead: 1, Behind: 1, MergeStatus: model.MergeConflicts, Base: "refs/heads/main", DefaultBranch: "main"})
	if out := runGit(t, dir, "status", "--porcelain"); out != "" {
		t.Fatalf("merge-tree changed worktree: %s", out)
	}
}

func TestDefaultRef(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	dir := repo(t)
	runGit(t, dir, "checkout", "-b", "feature")
	for _, tc := range []struct {
		name, want string
		setup      func()
	}{
		{"main", "refs/heads/main", func() {}},
		{"master", "refs/heads/master", func() { runGit(t, dir, "branch", "-m", "main", "master") }},
		{"current", "refs/heads/feature", func() { runGit(t, dir, "branch", "-D", "master") }},
		{"remote main", "refs/remotes/origin/main", func() { runGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD") }},
		{"origin HEAD", "refs/remotes/origin/trunk", func() {
			runGit(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
			runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup()
			got, err := defaultRef(ctx, dir)
			if err != nil || got != tc.want {
				t.Fatalf("defaultRef = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	// Remote comparison wins over a diverged local default branch.
	runGit(t, dir, "branch", "trunk")
	writeFile(t, dir, "feature.txt", "feature\n")
	commit(t, dir)
	runGit(t, dir, "branch", "-f", "trunk", "HEAD")
	checkStats(t, dir, model.BranchStats{Additions: 1, Ahead: 1, MergeStatus: model.MergeClean, Base: "refs/remotes/origin/trunk", DefaultBranch: "trunk"})
}

func TestWorktrees(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	dir := repo(t)
	base := runGit(t, dir, "rev-parse", "HEAD")
	runGit(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "feature.txt", "feature only\n")
	commit(t, dir)
	path, branch, err := AddWorktree(ctx, dir, " Workspace 2 ", model.WorktreeFrom{})
	if err != nil {
		t.Fatal(err)
	}
	if branch != "workspace-2" || path != filepath.Join(dir, ".worktrees", "workspace-2") {
		t.Fatalf("AddWorktree = %q, %q", path, branch)
	}
	if got := runGit(t, path, "rev-parse", "HEAD"); got != base {
		t.Fatalf("new branch starts at %s, want %s", got, base)
	}
	trees, err := ListWorktrees(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(trees) != 2 || trees[1] != (Worktree{Path: path, Branch: branch, Head: base}) {
		t.Fatalf("ListWorktrees = %+v", trees)
	}
	if _, _, err := AddWorktree(ctx, dir, "Workspace 2", model.WorktreeFrom{}); err == nil {
		t.Fatal("duplicate worktree succeeded")
	}
	if _, _, err := AddWorktree(ctx, dir, " ../ ", model.WorktreeFrom{}); err == nil {
		t.Fatal("empty slug succeeded")
	}
	writeFile(t, path, "dirty.txt", "keep me\n")
	if err := RemoveWorktree(ctx, dir, path, true, false); err == nil {
		t.Fatal("dirty worktree removed")
	}
	if _, err := os.Stat(filepath.Join(path, "dirty.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(path, "dirty.txt")); err != nil {
		t.Fatal(err)
	}
	if err := RemoveWorktree(ctx, dir, path, false, false); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "show-ref", "--verify", "refs/heads/"+branch)
	path, branch, err = AddWorktree(ctx, dir, "delete me", model.WorktreeFrom{})
	if err != nil {
		t.Fatal(err)
	}
	if err := RemoveWorktree(ctx, dir, filepath.Join(".worktrees", branch), true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, dir, "show-ref", "--verify", "refs/heads/"+branch); err == nil {
		t.Fatal("branch kept")
	}
	trees, err = ListWorktrees(ctx, dir)
	if err != nil || len(trees) != 1 {
		t.Fatalf("ListWorktrees after removal = %+v, %v", trees, err)
	}
}

func TestDetachedWorktreePath(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	dir := repo(t)
	name := "with space\nwith newline"
	if runtime.GOOS == "windows" {
		name = "with space" // Windows file names cannot hold a newline
	}
	path := filepath.Join(longTempDir(t), name)
	runGit(t, dir, "worktree", "add", "--detach", path, "HEAD")
	trees, err := ListWorktrees(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(trees) != 2 || trees[1].Path != path || trees[1].Branch != "" || trees[1].Head == "" {
		t.Fatalf("detached worktree = %+v", trees)
	}
	if root, ok := RepoRoot(ctx, path); !ok || root != path {
		t.Fatalf("RepoRoot = %q, %v", root, ok)
	}
	if err := RemoveWorktree(ctx, dir, path, true, false); err != nil {
		t.Fatal(err)
	}
}

func TestBareRepoWorktrees(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	src := repo(t)
	dir := longTempDir(t)
	bare, main := filepath.Join(dir, "repo.git"), filepath.Join(dir, "main")
	runGit(t, dir, "clone", "--bare", src, bare)
	runGit(t, bare, "worktree", "add", main)
	trees, err := ListWorktrees(ctx, main)
	if err != nil {
		t.Fatal(err)
	}
	if len(trees) != 1 || trees[0].Path != main {
		t.Fatalf("ListWorktrees = %+v, want only %s", trees, main)
	}
}

func TestRepoRootAndErrors(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	dir := repo(t)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if root, ok := RepoRoot(ctx, sub); !ok || root != dir {
		t.Fatalf("RepoRoot = %q, %v", root, ok)
	}
	nonrepo := t.TempDir()
	if root, ok := RepoRoot(ctx, nonrepo); ok || root != "" {
		t.Fatalf("non-repo = %q, %v", root, ok)
	}
	if _, err := Stats(ctx, nonrepo); err == nil {
		t.Fatal("non-repo stats succeeded")
	}
	if _, err := ListWorktrees(ctx, nonrepo); err == nil {
		t.Fatal("non-repo list succeeded")
	}
	empty := t.TempDir()
	runGit(t, empty, "init", "--initial-branch=main")
	checkStats(t, empty, model.BranchStats{})
	if _, _, err := AddWorktree(ctx, empty, "new", model.WorktreeFrom{}); err == nil {
		t.Fatal("unborn worktree succeeded")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Stats(cancelled, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Stats = %v", err)
	}
}

func TestRemoveKeepsUnmergedBranch(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	dir := repo(t)
	path, branch, err := AddWorktree(ctx, dir, "unmerged", model.WorktreeFrom{})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "unmerged.txt", "keep this commit\n")
	commit(t, path)
	// Named another way than git names it, as a Windows 8.3 short name is.
	other := path
	if runtime.GOOS != "windows" {
		other = filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(path, other); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveWorktree(ctx, dir, other, true, false); !errors.Is(err, ErrBranchKept) {
		t.Fatalf("got %v, want ErrBranchKept", err)
	}
	runGit(t, dir, "show-ref", "--verify", "refs/heads/"+branch)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("worktree remains: %v", err)
	}
}

// Files' totals, untracked files left out, are Stats' totals: one diff from
// the merge base to the work tree, so a line changed in a commit and back
// in the work tree counts nowhere and a renamed file shows by its last name.
func TestFilesMatchStats(t *testing.T) {
	parallel(t)
	dir := repo(t)
	writeFile(t, dir, "gone.txt", "a\nb\n")
	writeFile(t, dir, "moved.txt", "1\n2\n3\n4\n5\n6\n7\n8\n")
	writeFile(t, dir, "churn.txt", "same\n")
	commit(t, dir)
	runGit(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "file.txt", "one\n2\nthree\nfour\n")
	writeFile(t, dir, "added.txt", "x\ny\n")
	writeFile(t, dir, "bin.dat", "\x00\x01")
	writeFile(t, dir, "churn.txt", "changed\n")
	runGit(t, dir, "mv", "moved.txt", "mid.txt")
	tab := runtime.GOOS != "windows" // Windows file names cannot hold a tab
	if tab {
		writeFile(t, dir, "tab\tname.txt", "t\n")
	}
	commit(t, dir)
	writeFile(t, dir, "added.txt", "x\n")
	writeFile(t, dir, "churn.txt", "same\n")
	runGit(t, dir, "mv", "mid.txt", "renamed.txt")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "new.txt", "u\nv\nw")

	ctx := context.Background()
	base, files, err := Files(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	stats, err := Stats(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if base != stats.Base || BranchName(base) != "main" {
		t.Fatalf("base = %q, Stats' %q, want refs/heads/main", base, stats.Base)
	}
	var add, del int
	got := map[string]FileStat{}
	for i, f := range files {
		got[f.Path] = f
		if f.Status == '?' {
			if i != len(files)-1 {
				t.Fatalf("untracked %s is not last: %+v", f.Path, files)
			}
			continue
		}
		add += f.Add
		del += f.Del
	}
	if add != stats.Additions || del != stats.Deletions {
		t.Fatalf("Files totals +%d -%d, Stats +%d -%d: %+v", add, del, stats.Additions, stats.Deletions, files)
	}
	want := map[string]FileStat{
		"file.txt":    {Path: "file.txt", Add: 2, Del: 1, Status: 'M'},
		"added.txt":   {Path: "added.txt", Add: 1, Status: 'A'},
		"bin.dat":     {Path: "bin.dat", Status: 'A'},
		"renamed.txt": {Path: "renamed.txt", Status: 'R'},
		"gone.txt":    {Path: "gone.txt", Del: 2, Status: 'D'},
		"new.txt":     {Path: "new.txt", Add: 3, Status: '?'},
	}
	if tab {
		want["tab\tname.txt"] = FileStat{Path: "tab\tname.txt", Add: 1, Status: 'A'}
	}
	if len(got) != len(want) {
		t.Fatalf("Files = %+v", files)
	}
	for p, w := range want {
		if got[p] != w {
			t.Errorf("%q = %+v, want %+v", p, got[p], w)
		}
	}
}

// An untracked symlink, or a file over 1 MiB, counts no lines.
func TestFilesUntrackedLimits(t *testing.T) {
	parallel(t)
	dir := repo(t)
	writeFile(t, dir, "big.txt", strings.Repeat("x\n", 600<<10))
	if err := os.Symlink("file.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Skip("no symlinks:", err)
	}
	_, files, err := Files(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Status != '?' || f.Add != 0 {
			t.Errorf("%+v, want untracked with no lines", f)
		}
	}
	if len(files) != 2 {
		t.Fatalf("Files = %+v", files)
	}
}

// TestChangedAndConflicts checks Changed splits a worktree's files into
// committed and uncommitted, untracked included, and Conflicts tells two
// branches touching one file apart from two that conflict in it.
func TestChangedAndConflicts(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	dir := repo(t)
	runGit(t, dir, "checkout", "-b", "a")
	writeFile(t, dir, "file.txt", "ONE\ntwo\nthree\n")
	commit(t, dir)
	writeFile(t, dir, "new.txt", "untracked\n")
	writeFile(t, dir, ".gitignore", ".worktrees/\nignored\n")
	c, err := Changed(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Committed, ",") != "file.txt" || strings.Join(c.Uncommitted, ",") != ".gitignore,new.txt" {
		t.Fatalf("Changed = %+v", c)
	}
	if c.Root == "" || c.Head != runGit(t, dir, "rev-parse", "HEAD") || !strings.HasSuffix(c.Common, ".git") {
		t.Fatalf("Changed = %+v", c)
	}
	a := c.Head

	runGit(t, dir, "checkout", "--quiet", "--force", "main")
	runGit(t, dir, "checkout", "-b", "b")
	writeFile(t, dir, "file.txt", "one\ntwo\nTHREE\n") // another line of the same file
	commit(t, dir)
	clean := runGit(t, dir, "rev-parse", "HEAD")
	runGit(t, dir, "checkout", "-b", "c", "main")
	writeFile(t, dir, "file.txt", "uno\ntwo\nthree\n") // a's line
	commit(t, dir)
	clash := runGit(t, dir, "rev-parse", "HEAD")

	if files, err := Conflicts(ctx, dir, a, clean); err != nil || files != nil {
		t.Fatalf("Conflicts(a, clean) = %q, %v", files, err)
	}
	if files, err := Conflicts(ctx, dir, a, clash); err != nil || strings.Join(files, ",") != "file.txt" {
		t.Fatalf("Conflicts(a, clash) = %q, %v", files, err)
	}
}

func TestMergeTreeCache(t *testing.T) {
	parallel(t)
	ctx := context.Background()
	dir := repo(t)
	runGit(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "file.txt", "feature\ntwo\nthree\n")
	commit(t, dir)
	runGit(t, dir, "checkout", "main")
	writeFile(t, dir, "file.txt", "main\ntwo\nthree\n")
	commit(t, dir)
	runGit(t, dir, "checkout", "feature")

	baseOID := runGit(t, dir, "rev-parse", "refs/heads/main")
	headOID := runGit(t, dir, "rev-parse", "HEAD")

	st, err := Stats(ctx, dir)
	if err != nil || st.MergeStatus != model.MergeConflicts {
		t.Fatalf("first Stats = %+v, %v", st, err)
	}
	// why: git and the code spell the common dir differently on Windows (slashes, 8.3 names), so find the entry by its commits
	var key mergeTreeKey
	mergeTreeCache.mu.Lock()
	for k := range mergeTreeCache.m {
		if k.baseOID == baseOID && k.headOID == headOID {
			key = k
		}
	}
	mergeTreeCache.mu.Unlock()
	cached, ok := lookupMergeTree(key)
	if !ok || cached != model.MergeConflicts {
		t.Fatalf("mergeTreeCache[%+v] = (%v, %v), want (MergeConflicts, true)", key, cached, ok)
	}
	// Second call hits the cache and returns the same status.
	st2, err := Stats(ctx, dir)
	if err != nil || st2.MergeStatus != model.MergeConflicts {
		t.Fatalf("cached Stats = %+v, %v", st2, err)
	}
}
