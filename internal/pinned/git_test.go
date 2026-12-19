package pinned

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func isolateGit(t *testing.T) {
	t.Helper()
	home := tempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo makes a repo with one commit at dir/name.
func newRepo(t *testing.T, dir, name string) string {
	t.Helper()
	repo := filepath.Join(dir, name)
	mkdir(t, repo)
	gitT(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, name+".txt"), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", ".")
	gitT(t, repo, "commit", "-q", "-m", name)
	return repo
}

// runGit runs pinned.Git in repo r and returns its stdout.
func runGit(t *testing.T, r Repo, args ...string) (string, error) {
	t.Helper()
	root, err := r.Open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	cmd := Git(context.Background(), root, r, os.Environ(), args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err = cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func TestTrustMainCheckout(t *testing.T) {
	isolateGit(t)
	repo := newRepo(t, tempDir(t), "a")
	r, err := Trust(repo)
	if err != nil {
		t.Fatal(err)
	}
	if r.Path != repo || r.GitDir != filepath.Join(repo, ".git") || r.CommonDir != r.GitDir || r.GitDirID != r.CommonDirID || r.ID.IsZero() {
		t.Fatalf("Trust = %+v", r)
	}
	if out, err := runGit(t, r, "rev-parse", "--show-toplevel"); err != nil || out != repo {
		t.Fatalf("rev-parse = %q, %v", out, err)
	}
}

func TestTrustLinkedWorktree(t *testing.T) {
	isolateGit(t)
	dir := tempDir(t)
	repo := newRepo(t, dir, "a")
	tree := filepath.Join(dir, "tree")
	gitT(t, repo, "worktree", "add", "-q", "-b", "side", tree)
	r, err := Trust(tree)
	if err != nil {
		t.Fatal(err)
	}
	if r.CommonDir != filepath.Join(repo, ".git") || !strings.HasPrefix(r.GitDir, filepath.Join(repo, ".git", "worktrees")) {
		t.Fatalf("Trust = %+v", r)
	}
	if out, err := runGit(t, r, "rev-parse", "--abbrev-ref", "HEAD"); err != nil || out != "side" {
		t.Fatalf("rev-parse = %q, %v", out, err)
	}
}

// TestTrustResolvedOnce: a tab whose folder is reached through a symlink
// is trusted at the resolved path, and the walk of that path never goes
// through a link again. A link added later on the stored path is refused.
func TestTrustResolvedOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	isolateGit(t)
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "var", "home"))
	repo := newRepo(t, filepath.Join(dir, "var", "home"), "a")
	if err := os.Symlink(filepath.Join(dir, "var", "home"), filepath.Join(dir, "home")); err != nil {
		t.Fatal(err)
	}
	r, err := Trust(filepath.Join(dir, "home", "a"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Path != repo {
		t.Fatalf("Path = %s, want the resolved %s", r.Path, repo)
	}
	os.Rename(filepath.Join(dir, "var"), filepath.Join(dir, "var2"))
	if err := os.Symlink(filepath.Join(dir, "var2"), filepath.Join(dir, "var")); err != nil {
		t.Fatal(err)
	}
	if root, err := r.Open(); err == nil {
		root.Close()
		t.Fatal("the stored path was walked through a link added later")
	}
}

// TestPinnedGitDirFile: .git replaced by a gitfile that points at another
// repo is refused, and git does not run.
func TestPinnedGitDirFile(t *testing.T) {
	isolateGit(t)
	dir := tempDir(t)
	repo, other := newRepo(t, dir, "a"), newRepo(t, dir, "b")
	r, err := Trust(repo)
	if err != nil {
		t.Fatal(err)
	}
	// The handle is opened before the swap: Git checks .git itself.
	root, err := r.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(filepath.Join(repo, ".git"), filepath.Join(dir, "a.git")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := Git(context.Background(), root, r, os.Environ(), "log", "--format=%s")
	cmd.Stdout = &out
	if err := cmd.Run(); code(err) != "refused" || out.Len() > 0 {
		t.Fatalf("git through a planted gitfile = %q, %v, want refused", out.String(), err)
	}
	if out, err := runGit(t, r, "log", "--format=%s"); code(err) != "refused" {
		t.Fatalf("git through a planted gitfile = %q, %v, want refused", out, err)
	}
}

// TestPinnedGitDirLinkedRedirect: a linked worktree's gitfile rewritten to
// another repo's worktree admin folder is refused.
func TestPinnedGitDirLinkedRedirect(t *testing.T) {
	isolateGit(t)
	dir := tempDir(t)
	repo, other := newRepo(t, dir, "a"), newRepo(t, dir, "b")
	tree := filepath.Join(dir, "tree")
	gitT(t, repo, "worktree", "add", "-q", "-b", "side", tree)
	gitT(t, other, "worktree", "add", "-q", "-b", "side", filepath.Join(dir, "tree-b"))
	r, err := Trust(tree)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+filepath.Join(other, ".git", "worktrees", "tree-b")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runGit(t, r, "log", "--format=%s"); code(err) != "refused" {
		t.Fatalf("git through a redirected gitfile = %q, %v, want refused", out, err)
	}
}

// TestPinnedGitDirHardLink: a gitfile with a second link, which an agent
// could rewrite through a name pitwall does not check, is refused.
func TestPinnedGitDirHardLink(t *testing.T) {
	isolateGit(t)
	dir := tempDir(t)
	repo := newRepo(t, dir, "a")
	tree := filepath.Join(dir, "tree")
	gitT(t, repo, "worktree", "add", "-q", "-b", "side", tree)
	r, err := Trust(tree)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(tree, ".git"), filepath.Join(dir, "alias")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	if _, err := runGit(t, r, "status"); code(err) != "refused" {
		t.Fatalf("git with a hard-linked gitfile = %v, want refused", err)
	}
	if _, err := Trust(tree); code(err) != "refused" {
		t.Fatalf("Trust of a hard-linked gitfile = %v, want refused", err)
	}
}

// TestPinnedGitDirSymlink: .git replaced by a symlink to another repo's
// git folder is refused.
func TestPinnedGitDirSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	isolateGit(t)
	dir := tempDir(t)
	repo, other := newRepo(t, dir, "a"), newRepo(t, dir, "b")
	r, err := Trust(repo)
	if err != nil {
		t.Fatal(err)
	}
	os.Rename(filepath.Join(repo, ".git"), filepath.Join(dir, "a.git"))
	if err := os.Symlink(filepath.Join(other, ".git"), filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	if out, err := runGit(t, r, "log", "--format=%s"); code(err) != "refused" {
		t.Fatalf("git through a .git symlink = %q, %v, want refused", out, err)
	}
	if _, err := Trust(repo); err == nil {
		t.Fatal("Trust followed a .git symlink")
	}
}

// TestPinnedCoreWorktree: a core.worktree the repo's config plants has no
// effect, since GIT_WORK_TREE overrides it.
func TestPinnedCoreWorktree(t *testing.T) {
	isolateGit(t)
	dir := tempDir(t)
	repo, other := newRepo(t, dir, "a"), newRepo(t, dir, "b")
	r, err := Trust(repo)
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "config", "core.worktree", other)
	if out, err := runGit(t, r, "rev-parse", "--show-toplevel"); err != nil || out != repo {
		t.Fatalf("rev-parse = %q, %v, want %s", out, err, repo)
	}
	if out, err := runGit(t, r, "ls-files"); err != nil || out != "a.txt" {
		t.Fatalf("ls-files = %q, %v, want a.txt", out, err)
	}
}

// TestPinnedGitDirSwappedDuringRun: a .git swapped while git runs, and
// left swapped, turns the run's success into conflict.
func TestPinnedGitDirSwappedDuringRun(t *testing.T) {
	isolateGit(t)
	repo := newRepo(t, tempDir(t), "a")
	r, err := Trust(repo)
	if err != nil {
		t.Fatal(err)
	}
	// A shell alias runs inside the git run, at the top of the work tree.
	_, err = runGit(t, r, "-c", "alias.swap=!mv .git .git-old && cp -R .git-old .git", "swap")
	if code(err) != "conflict" {
		t.Fatalf("a run that swapped .git = %v, want conflict", err)
	}
}

// TestCommandPinsFolder: the child starts in the folder the handle holds,
// even after its path was moved and something else put there.
func TestCommandPinsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an open folder cannot be renamed on Windows; TestPinnedShareMode covers it")
	}
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "a"))
	os.WriteFile(filepath.Join(dir, "a", "mark"), []byte("pinned"), 0o644)
	f := openDir(t, filepath.Join(dir, "a"))
	os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "moved"))
	mkdir(t, filepath.Join(dir, "a"))
	os.WriteFile(filepath.Join(dir, "a", "mark"), []byte("swapped"), 0o644)
	cmd := Command(context.Background(), f, "cat", "mark")
	out, err := cmd.Output()
	if err != nil || string(out) != "pinned" {
		t.Fatalf("cat mark = %q, %v, want pinned", out, err)
	}
}

// TestRepoIDRecloneSameInode: a repo removed and cloned again at its path
// is not the repo pitwall trusted, even when the new top got the old inode.
func TestRepoIDRecloneSameInode(t *testing.T) {
	isolateGit(t)
	dir := tempDir(t)
	repo := newRepo(t, dir, "a")
	r, err := Trust(repo)
	if err != nil {
		t.Fatal(err)
	}
	var ino uint64
	for range 20 {
		os.RemoveAll(repo)
		newRepo(t, dir, "a")
		_, id, err := Open(repo)
		if err != nil {
			t.Fatal(err)
		}
		if ino = id.Ino[0]; ino == r.ID.Ino[0] {
			break
		}
	}
	if ino != r.ID.Ino[0] {
		t.Log("the file system gave the new top another inode; the fake in TestPinnedIDBirthTime covers reuse")
	}
	if err := r.Verify(); code(err) != "refused" {
		t.Fatalf("Verify of a recloned repo = %v, want refused", err)
	}
}

// TestHandlesReleased: 200 failing and 200 cancelled runs of each building
// block leave the process's handle and child counts where they started.
func TestHandlesReleased(t *testing.T) {
	isolateGit(t)
	dir := tempDir(t)
	repo := newRepo(t, dir, "a")
	r, err := Trust(repo)
	if err != nil {
		t.Fatal(err)
	}
	// One warm-up of each, so lazily opened handles (the executable, DLLs) count as the baseline.
	runGit(t, r, "status")
	Open(filepath.Join(dir, "missing"))
	start := openFDs(t)
	for i := range 200 {
		if root, _, err := Open(filepath.Join(dir, "missing")); err == nil {
			root.Close()
		}
		if _, err := runGit(t, r, "no-such-command"); err == nil {
			t.Fatal("a failing git succeeded")
		}
		ctx, cancel := context.WithCancel(context.Background())
		root, err := r.Open()
		if err != nil {
			t.Fatal(err)
		}
		cmd := Git(ctx, root, r, os.Environ(), "-c", "alias.wait=!sleep 5", "wait")
		if i%2 == 0 {
			cancel()
		} else {
			time.AfterFunc(time.Millisecond, cancel)
		}
		cmd.Run()
		root.Close()
		cancel()
		if top, _, err := Open(dir); err == nil {
			if d, err := top.Open("."); err == nil {
				RenameNoReplace(d, "missing", d, "other")
				d.Close()
			}
			top.Close()
		}
	}
	if got := openFDs(t); got > start {
		t.Fatalf("%d handles open after the runs, %d before", got, start)
	}
	if n := children(t); n != 0 {
		t.Fatalf("%d children left after the runs", n)
	}
}

// TestPinnedGitStoredPathsReplaced: the common dir moved with the gitfile
// following it, and another folder put at its old path, keeps every ID
// the gitfile reaches; git runs on the stored paths, so it is refused.
func TestPinnedGitStoredPathsReplaced(t *testing.T) {
	isolateGit(t)
	dir := tempDir(t)
	repo := newRepo(t, dir, "a")
	tree := filepath.Join(dir, "tree")
	gitT(t, repo, "worktree", "add", "-q", "-b", "side", tree)
	r, err := Trust(tree)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(repo, ".git-moved")
	if err := os.Rename(filepath.Join(repo, ".git"), moved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+filepath.Join(moved, "worktrees", "tree")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	newRepo(t, dir, "b")
	if err := os.Rename(filepath.Join(dir, "b", ".git"), filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	if out, err := runGit(t, r, "log", "--format=%s"); code(err) != "refused" {
		t.Fatalf("git with its stored common dir replaced = %q, %v, want refused", out, err)
	}
}

// TestGitNeedsGuardEnv: Git without the guard's environment does not run.
func TestGitNeedsGuardEnv(t *testing.T) {
	isolateGit(t)
	r, err := Trust(newRepo(t, tempDir(t), "a"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := r.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := Git(context.Background(), root, r, nil, "status").Run(); code(err) != "invalid" {
		t.Fatalf("Git with no environment = %v, want invalid", err)
	}
}
