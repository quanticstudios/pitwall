package gitstat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// gitIdentity sets the author and committer the writes commit as.
func gitIdentity(t *testing.T) {
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "T", "GIT_AUTHOR_EMAIL": "t@example.invalid", "GIT_COMMITTER_NAME": "T", "GIT_COMMITTER_EMAIL": "t@example.invalid"} {
		t.Setenv(k, v)
	}
}

// withOrigin is repo with a bare origin that has main.
func withOrigin(t *testing.T) (dir, origin string) {
	dir = repo(t)
	origin = filepath.Join(longTempDir(t), "origin.git")
	runGit(t, dir, "init", "--bare", "--initial-branch=main", origin)
	runGit(t, dir, "remote", "add", "origin", origin)
	runGit(t, dir, "push", "origin", "main")
	return dir, origin
}

// TestPushDefaultIsLive: Push asks the remote for its default branch, so
// a stale or missing local origin/HEAD does not let a push to it through,
// a remote whose HEAD names no branch or that has a second push URL gets
// no push, and a push that is not a fast-forward fails rather than forces.
func TestPushDefaultIsLive(t *testing.T) {
	gitIdentity(t)
	ctx := context.Background()
	dir, origin := withOrigin(t)
	runGit(t, dir, "remote", "set-head", "origin", "main")
	runGit(t, dir, "switch", "-q", "-c", "trunk")
	runGit(t, dir, "push", "-q", "origin", "trunk")
	runGit(t, origin, "symbolic-ref", "HEAD", "refs/heads/trunk")
	if err := Push(ctx, dir, PushOptions{Branch: "trunk"}); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("push of trunk with a stale origin/HEAD: %v", err)
	}
	runGit(t, dir, "remote", "set-head", "origin", "--delete")
	if err := Push(ctx, dir, PushOptions{Branch: "trunk"}); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("push of trunk with no origin/HEAD: %v", err)
	}

	runGit(t, dir, "switch", "-q", "-c", "fix")
	writeFile(t, dir, "file.txt", "mine\n")
	commit(t, dir)
	if err := Push(ctx, dir, PushOptions{Branch: "fix"}); err != nil {
		t.Fatal(err)
	}
	pushed := runGit(t, origin, "rev-parse", "refs/heads/fix")
	runGit(t, dir, "reset", "-q", "--hard", "HEAD~")
	writeFile(t, dir, "file.txt", "rewritten\n")
	commit(t, dir)
	if err := Push(ctx, dir, PushOptions{Branch: "fix"}); err == nil {
		t.Fatal("a push that is not a fast-forward went through")
	}
	if got := runGit(t, origin, "rev-parse", "refs/heads/fix"); got != pushed {
		t.Fatalf("origin's fix moved from %s to %s", pushed, got)
	}

	second := filepath.Join(longTempDir(t), "second.git")
	runGit(t, dir, "init", "--bare", "--initial-branch=fix", second)
	runGit(t, dir, "remote", "set-url", "--add", "--push", "origin", origin)
	runGit(t, dir, "remote", "set-url", "--add", "--push", "origin", second)
	if err := Push(ctx, dir, PushOptions{Branch: "fix"}); err == nil || !strings.Contains(err.Error(), "more than one push URL") {
		t.Fatalf("push to a remote with two push URLs: %v", err)
	}
	if out := runGit(t, second, "for-each-ref"); out != "" {
		t.Fatalf("the second push URL got %q", out)
	}
	runGit(t, dir, "config", "--unset-all", "remote.origin.pushurl")

	runGit(t, origin, "update-ref", "--no-deref", "HEAD", pushed)
	if err := Push(ctx, dir, PushOptions{Branch: "fix"}); err == nil || !strings.Contains(err.Error(), "cannot tell the default branch") {
		t.Fatalf("push to a remote whose HEAD names no branch: %v", err)
	}
}

// TestDashArgs: a base, a path and a message that start with a dash are
// data, never git's flags.
func TestDashArgs(t *testing.T) {
	gitIdentity(t)
	ctx := context.Background()
	dir := repo(t)
	head := runGit(t, dir, "rev-parse", "HEAD")
	for _, base := range []string{"--orphan", "-f"} {
		if err := SwitchBranch(ctx, dir, "x", base, true); err == nil {
			t.Fatalf("base %q made a branch", base)
		}
	}
	if err := SwitchBranch(ctx, dir, "fix", "", true); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "--all", "a\n")
	writeFile(t, dir, "-p.txt", "p\n")
	writeFile(t, dir, "other.txt", "left alone\n")
	if err := StageFiles(ctx, dir, []string{"--all", "-p.txt"}, false); err != nil {
		t.Fatal(err)
	}
	got, err := CommitPaths(ctx, dir, "fix", "--amend\n", []string{"--all", "-p.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if parent := runGit(t, dir, "rev-parse", got+"~"); parent != head {
		t.Fatalf("commit's parent %s, want %s: --amend was read as a flag", parent, head)
	}
	if msg := runGit(t, dir, "log", "-1", "--format=%B"); msg != "--amend" {
		t.Fatalf("message %q", msg)
	}
	if files := runGit(t, dir, "show", "--name-only", "--format=", "HEAD"); files != "--all\n-p.txt" {
		t.Fatalf("committed %q", files)
	}
}

// TestWithCheck: the check sees each write's exact command line, and its
// refusal stops the write and comes back as it is.
func TestWithCheck(t *testing.T) {
	gitIdentity(t)
	dir := repo(t)
	writeFile(t, dir, "a.txt", "a\n")
	writeFile(t, dir, "secret.env", "s\n")
	var seen [][]string
	refusal := errors.New("refused")
	ctx := WithCheck(context.Background(), func(argv []string) error {
		seen = append(seen, argv)
		if slices.Contains(argv, "secret.env") {
			return refusal
		}
		return nil
	})
	if err := StageFiles(ctx, dir, []string{"a.txt"}, false); err != nil {
		t.Fatal(err)
	}
	if err := StageFiles(ctx, dir, []string{"a.txt"}, true); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "file.txt", "edited\n")
	if _, err := CommitPaths(ctx, dir, "main", "m", []string{"file.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := StageFiles(ctx, dir, []string{"secret.env"}, false); err != refusal {
		t.Fatalf("stage of a refused path: %v", err)
	}
	if _, err := CommitPaths(ctx, dir, "main", "m", []string{"secret.env"}); err != refusal {
		t.Fatalf("commit of a refused path: %v", err)
	}
	commit := []string{"git", "commit", "--file=-", "--only", "--", "file.txt"}
	want := [][]string{
		{"git", "add", "-A", "--", "a.txt"},
		{"git", "restore", "--staged", "--", "a.txt"},
		commit, commit,
		{"git", "add", "-A", "--", "secret.env"},
		{"git", "commit", "--file=-", "--only", "--", "secret.env"},
	}
	if !slices.EqualFunc(seen, want, slices.Equal) {
		t.Fatalf("seen %q\nwant %q", seen, want)
	}
	if out := runGit(t, dir, "status", "--porcelain", "--", "secret.env"); out != "?? secret.env" {
		t.Fatalf("secret.env after the refusal: %q", out)
	}
}

// TestPushAsksNoOne: a remote that wants a password gets no askpass, from
// the environment or config, and a credential helper that hangs does not
// hold Push past its deadline.
func TestPushAsksNoOne(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh scripts")
	}
	gitIdentity(t)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(hs.Close)
	bin := longTempDir(t)
	asked := filepath.Join(bin, "asked")
	askpass := filepath.Join(bin, "askpass")
	os.WriteFile(askpass, []byte("#!/bin/sh\ntouch "+asked+"\necho x\n"), 0o700)
	global := filepath.Join(bin, "gitconfig")
	os.WriteFile(global, []byte("[core]\n\taskPass = "+askpass+"\n"), 0o600)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS", askpass)
	dir := repo(t)
	runGit(t, dir, "remote", "add", "origin", hs.URL+"/r.git")
	runGit(t, dir, "switch", "-q", "-c", "fix")
	if err := Push(context.Background(), dir, PushOptions{Branch: "fix"}); err == nil {
		t.Fatal("push to a remote that wants a password")
	}
	if _, err := os.Stat(asked); err == nil {
		t.Fatal("an askpass program ran")
	}
	// start's fetchBase and pr fetch ask no one either; "github.com" in the path makes it a GitHub origin.
	runGit(t, dir, "remote", "set-url", "origin", hs.URL+"/github.com/r.git")
	if _, err := FetchBase(context.Background(), dir, "main"); err == nil {
		t.Fatal("fetchBase from a remote that wants a password")
	}
	if _, _, err := AddWorktree(context.Background(), dir, "pr", model.WorktreeFrom{Kind: model.FromPR, PR: 3}); err == nil {
		t.Fatal("pr fetch from a remote that wants a password")
	}
	if _, err := os.Stat(asked); err == nil {
		t.Fatal("an askpass program ran for a fetch")
	}

	os.WriteFile(global, []byte("[credential]\n\thelper = \"!f() { sleep 30 & sleep 30; }; f\"\n"), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	Push(ctx, dir, PushOptions{Branch: "fix"})
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Push took %v with a hanging credential helper", d)
	}
}

// TestCommitKeepsIndex: a selective commit git refuses, here because the
// branch is locked, leaves a partly staged file staged as it was, an
// intent-to-add entry in place and a file something else staged while it
// ran staged; made, it commits the file as on disk and leaves them so.
func TestCommitKeepsIndex(t *testing.T) {
	gitIdentity(t)
	dir := repo(t)
	runGit(t, dir, "switch", "-q", "-c", "fix")
	writeFile(t, dir, "file.txt", "staged\n")
	runGit(t, dir, "add", "file.txt")
	writeFile(t, dir, "file.txt", "on disk\n")
	writeFile(t, dir, "planned.txt", "later\n")
	runGit(t, dir, "add", "--intent-to-add", "planned.txt")
	writeFile(t, dir, "other.txt", "theirs\n")
	before := runGit(t, dir, "ls-files", "--stage", "--", "file.txt", "planned.txt")
	// Something else stages other.txt just before git commit runs (the
	// check meets the commit's arguments twice, the second time right
	// before it starts), and the branch's lock makes git refuse it.
	lock := filepath.Join(dir, ".git", "refs", "heads", "fix.lock")
	commits := 0
	ctx := WithCheck(context.Background(), func(argv []string) error {
		if argv[1] == "commit" {
			if commits++; commits == 2 {
				runGit(t, dir, "add", "other.txt")
				writeFile(t, dir, ".git/refs/heads/fix.lock", "")
			}
		}
		return nil
	})
	if _, err := CommitPaths(ctx, dir, "fix", "file\n", []string{"file.txt"}); err == nil {
		t.Fatal("a commit on a locked branch went through")
	}
	os.Remove(lock)
	if after := runGit(t, dir, "ls-files", "--stage", "--", "file.txt", "planned.txt"); after != before {
		t.Fatalf("index went from %q to %q", before, after)
	}
	if st := runGit(t, dir, "status", "--porcelain"); !strings.Contains(st, "MM file.txt") || !strings.Contains(st, " A planned.txt") || !strings.Contains(st, "A  other.txt") {
		t.Fatalf("status %q, want file.txt partly staged, planned.txt intent-to-add, other.txt staged", st)
	}

	// Made, the commit takes ./file.txt as on disk and leaves the rest staged.
	if _, err := CommitPaths(context.Background(), dir, "fix", "file\n", []string{"./file.txt"}); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, dir, "show", "--name-only", "--format=", "HEAD"); got != "file.txt" {
		t.Fatalf("committed %q", got)
	}
	if st := runGit(t, dir, "status", "--porcelain"); !strings.Contains(st, "A  other.txt") || !strings.Contains(st, " A planned.txt") {
		t.Fatalf("status after the commit %q", st)
	}
}

// TestCommitTwoStep: a new file is committed in the two steps the web
// serves, gitStage and then gitCommit with paths, and the rest of the
// index stays as it was (deleteBranch.md, Sol db-s9).
func TestCommitTwoStep(t *testing.T) {
	gitIdentity(t)
	dir := repo(t)
	writeFile(t, dir, "file.txt", "staged\n")
	runGit(t, dir, "add", "file.txt")
	writeFile(t, dir, "new.txt", "new\n")
	if _, err := CommitPaths(context.Background(), dir, "main", "m\n", []string{"new.txt"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a new file before gitStage: %v, want invalid", err)
	}
	if err := StageFiles(context.Background(), dir, []string{"new.txt"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := CommitPaths(context.Background(), dir, "main", "Add new\n", []string{"new.txt"}); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, dir, "show", "--name-only", "--format=", "HEAD"); got != "new.txt" {
		t.Fatalf("committed %q, want new.txt alone", got)
	}
	if st := runGit(t, dir, "status", "--porcelain"); !strings.Contains(st, "M  file.txt") {
		t.Fatalf("status %q, want file.txt still staged", st)
	}
}

// TestCommitRefusesPaths: a blank message, a folder, a new file under a
// replaced file, an untracked or ignored file, a file a sparse checkout
// skips and a file in a merge conflict are invalid, and nothing is
// written; a deletion git rm staged commits.
func TestCommitRefusesPaths(t *testing.T) {
	gitIdentity(t)
	dir := repo(t)
	os.Mkdir(filepath.Join(dir, "dir"), 0o755)
	writeFile(t, dir, "dir/f.txt", "one\n")
	writeFile(t, dir, "far.txt", "far\n")
	writeFile(t, dir, "node", "one\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-q", "-m", "files")
	// node has staged content, and on disk a folder took its place.
	writeFile(t, dir, "node", "staged\n")
	runGit(t, dir, "add", "node")
	os.Remove(filepath.Join(dir, "node"))
	os.Mkdir(filepath.Join(dir, "node"), 0o755)
	writeFile(t, dir, "node/new.txt", "new\n")
	// dir/f.txt has staged content, and the folder is gone from disk.
	writeFile(t, dir, "dir/f.txt", "staged\n")
	runGit(t, dir, "add", "dir/f.txt")
	os.RemoveAll(filepath.Join(dir, "dir"))
	runGit(t, dir, "update-index", "--skip-worktree", "far.txt")
	writeFile(t, dir, "file.txt", "changed\n")
	writeFile(t, dir, "untracked.txt", "u\n")
	writeFile(t, dir, "ignored.log", "x\n")
	writeFile(t, dir, ".git/info/exclude", "*.log\n")
	// conflict.txt has only a stage-2 entry, as one side of a conflict.
	writeFile(t, dir, "conflict.txt", "c\n")
	info := exec.Command("git", "update-index", "--index-info")
	info.Dir, info.Stdin = dir, strings.NewReader("100644 "+runGit(t, dir, "hash-object", "-w", "conflict.txt")+" 2\tconflict.txt\n")
	if out, err := info.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	head, index := runGit(t, dir, "rev-parse", "HEAD"), runGit(t, dir, "ls-files", "--stage")
	for _, c := range []struct {
		msg   string
		paths []string
	}{
		{"   \n", []string{"file.txt"}},
		{"m\n", []string{"dir"}},
		{"m\n", []string{"node/new.txt"}},
		{"m\n", []string{"file.txt", "untracked.txt"}},
		{"m\n", []string{"ignored.log"}},
		{"m\n", []string{"file.txt", "far.txt"}},
		{"m\n", []string{"file.txt", "conflict.txt"}},
	} {
		if _, err := CommitPaths(context.Background(), dir, "main", c.msg, c.paths); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: %v, want invalid", c.paths, err)
		}
		if runGit(t, dir, "rev-parse", "HEAD") != head || runGit(t, dir, "ls-files", "--stage") != index {
			t.Fatalf("%q changed HEAD or the index", c.paths)
		}
	}

	// A deletion git rm staged commits.
	runGit(t, dir, "update-index", "--force-remove", "conflict.txt")
	runGit(t, dir, "update-index", "--no-skip-worktree", "far.txt")
	runGit(t, dir, "rm", "-q", "far.txt")
	if _, err := CommitPaths(context.Background(), dir, "main", "gone\n", []string{"far.txt"}); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, dir, "show", "--name-status", "--format=", "HEAD"); got != "D\tfar.txt" {
		t.Fatalf("committed %q", got)
	}
}

// TestFetchBaseMapsNothingElse: fetchBase updates refs/remotes/origin's
// branch only, even when remote.origin.fetch maps it into a local branch.
func TestFetchBaseMapsNothingElse(t *testing.T) {
	gitIdentity(t)
	ctx := context.Background()
	dir, _ := withOrigin(t)
	runGit(t, dir, "config", "--add", "remote.origin.fetch", "+refs/heads/*:refs/heads/mirror/*")
	ref, err := FetchBase(ctx, dir, "main")
	if err != nil || ref != "refs/remotes/origin/main" {
		t.Fatalf("FetchBase = %q, %v", ref, err)
	}
	if out := runGit(t, dir, "for-each-ref", "refs/heads/mirror"); out != "" {
		t.Fatalf("fetchBase updated a local branch: %q", out)
	}
}

// TestGitWrites walks the web protocol's git writes on a repository with a
// bare origin: branch, status, a commit of one path, a push that sets the
// upstream, a fast-forward pull, and the refusals: the default branch,
// a wrong expected branch, URL or head, a path out of the repository, and
// init inside a repository.
func TestGitWrites(t *testing.T) {
	ctx := context.Background()
	gitIdentity(t)
	dir, origin := withOrigin(t)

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
	// Exercise credential redaction without using a credentialed file URL
	// for transport. Git for Windows treats its authority as a UNC host.
	runGit(t, dir, "remote", "set-url", "--push", "origin", "https://user:secret@example.invalid/origin.git")
	redacted, err := ReadStatus(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if redacted.PushURL != "https://example.invalid/origin.git" {
		t.Fatalf("redacted push URL = %q", redacted.PushURL)
	}
	runGit(t, dir, "config", "--unset", "remote.origin.pushurl")

	s, err := ReadStatus(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Branch != "fix" || s.Detached || s.Default != "main" || s.PushURL != origin || s.Remote != "origin" || len(s.Files) != 2 {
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
	parallel(t)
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
	parallel(t)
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
