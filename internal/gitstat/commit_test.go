package gitstat

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestGitWrites walks the web protocol's git writes on a repository with a
// bare origin: branch, status, a commit of one path, a push that sets the
// upstream, a fast-forward pull, and the refusals: the default branch,
// a wrong expected branch, URL or head, a path out of the repository, and
// init inside a repository.
func TestGitWrites(t *testing.T) {
	ctx := context.Background()
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "T", "GIT_AUTHOR_EMAIL": "t@example.invalid", "GIT_COMMITTER_NAME": "T", "GIT_COMMITTER_EMAIL": "t@example.invalid"} {
		t.Setenv(k, v)
	}
	dir := repo(t)
	origin := filepath.Join(longTempDir(t), "origin.git")
	runGit(t, dir, "init", "--bare", "--initial-branch=main", origin)
	runGit(t, dir, "remote", "add", "origin", "file://user:secret@"+filepath.ToSlash(origin))
	runGit(t, dir, "push", "origin", "main")

	if err := Push(ctx, dir, PushOptions{Branch: "main"}); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("push of main: %v", err)
	}
	if err := SwitchBranch(ctx, dir, "--force", "", true); err == nil {
		t.Fatal("a branch named like a flag was made")
	}
	if err := SwitchBranch(ctx, dir, "fix", "main", true); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "file.txt", "changed\n")
	writeFile(t, dir, "other.txt", "left alone\n")
	s, err := ReadStatus(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Branch != "fix" || s.Detached || s.Default != "main" || strings.Contains(s.PushURL, "secret") || s.Remote != "origin" || len(s.Files) != 2 {
		t.Fatalf("status %+v", s)
	}
	if _, err := CommitPaths(ctx, dir, "main", "x", nil); err == nil {
		t.Fatal("commit on the wrong expected branch")
	}
	if _, err := CommitPaths(ctx, dir, "fix", "x", []string{"../out.txt"}); err == nil {
		t.Fatal("commit of a path outside the repository")
	}
	head, err := CommitPaths(ctx, dir, "fix", "Change file\n", []string{"file.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := ReadStatus(ctx, dir); s.Head != head || len(s.Files) != 1 || s.Files[0].Path != "other.txt" || s.Files[0].Index != "?" {
		t.Fatalf("after commit %+v", s)
	}
	if err := Push(ctx, dir, PushOptions{Branch: "fix", URL: "file://elsewhere"}); err == nil {
		t.Fatal("push to an unexpected URL")
	}
	if err := Push(ctx, dir, PushOptions{Branch: "fix", Head: "0000"}); err == nil {
		t.Fatal("push of an unexpected head")
	}
	runGit(t, dir, "config", "branch.fix.remote", "file:///elsewhere.git")
	if err := Push(ctx, dir, PushOptions{Branch: "fix"}); err == nil {
		t.Fatal("push to a branch's bare URL remote")
	}
	runGit(t, dir, "config", "--unset", "branch.fix.remote")
	if err := Push(ctx, dir, PushOptions{Branch: "fix", URL: s.PushURL, Head: head}); err != nil {
		t.Fatal(err)
	}
	if s, _ := ReadStatus(ctx, dir); s.Upstream != "origin/fix" || s.Ahead != 0 {
		t.Fatalf("after push %+v", s)
	}
	// Someone else pushes to fix; Pull fast-forwards.
	other := filepath.Join(longTempDir(t), "other")
	runGit(t, dir, "clone", "--branch", "fix", origin, other)
	writeFile(t, other, "file.txt", "theirs\n")
	commit(t, other)
	runGit(t, other, "push", "origin", "fix")
	if err := Pull(ctx, dir, "fix"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "file.txt")); string(b) != "theirs\n" {
		t.Fatalf("after pull file.txt = %q", b)
	}
	// Another remote's default branch is refused too.
	runGit(t, dir, "remote", "add", "up", origin)
	runGit(t, dir, "switch", "-q", "-c", "develop")
	runGit(t, dir, "config", "branch.develop.remote", "up")
	runGit(t, dir, "symbolic-ref", "refs/remotes/up/HEAD", "refs/remotes/up/develop")
	if err := Push(ctx, dir, PushOptions{Branch: "develop"}); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("push of up's default branch: %v", err)
	}
	if err := Init(ctx, filepath.Join(dir, "sub")); err == nil {
		t.Fatal("init inside a repository")
	}
	fresh := longTempDir(t)
	if err := Init(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if _, ok := RepoRoot(ctx, fresh); !ok {
		t.Fatal("init made no repository")
	}
}

func TestCheckPaths(t *testing.T) {
	dir := repo(t)
	outside := longTempDir(t)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		if err := CheckPaths(dir, []string{"link/x.txt"}); err == nil {
			t.Error("a path through a symlink out of the repository passed")
		}
	}
	for _, p := range []string{"", "/etc/passwd", "../x", "a/../../x"} {
		if err := CheckPaths(dir, []string{p}); err == nil {
			t.Errorf("%q passed", p)
		}
	}
	if err := CheckPaths(dir, []string{"file.txt", "gone/deleted.txt"}); err != nil {
		t.Error(err)
	}
}

func TestRefPage(t *testing.T) {
	refs := Refs{Local: []string{"main", "fix-a", "fix-b"}, Remote: []string{"origin/main", "origin/Fix-c"}}
	page, next := RefPage(refs, "FIX", 0, 2)
	if len(page) != 2 || page[0].Name != "fix-a" || next != 2 {
		t.Fatalf("first page %v, next %d", page, next)
	}
	page, next = RefPage(refs, "fix", next, 2)
	if len(page) != 1 || page[0] != (Ref{"origin/Fix-c", true}) || next != -1 {
		t.Fatalf("second page %v, next %d", page, next)
	}
	if page, next = RefPage(refs, "", 9, 2); len(page) != 0 || next != -1 {
		t.Fatalf("past the end %v %d", page, next)
	}
}
