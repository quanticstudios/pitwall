package clone

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// source is a bare repo and its ssh URL, served by a fake ssh that runs
// git-upload-pack locally. The fixture holds a nested folder, an
// executable file, a binary file and a symlink.
func source(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	src := t.TempDir()
	git(t, src, "init", "--initial-branch=main")
	for name, body := range map[string]string{"a.txt": "a\n", "sub/deep/b.txt": "b\n", "run.sh": "#!/bin/sh\n", "bin.dat": "\x00\x01\x02\xff"} {
		p := filepath.Join(src, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		mode := os.FileMode(0o644)
		if name == "run.sh" {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.txt", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	git(t, src, "add", "--all")
	git(t, src, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-m", "x")
	bare := filepath.Join(t.TempDir(), "r.git")
	git(t, src, "clone", "--bare", src, bare)
	bin := t.TempDir()
	ssh := filepath.Join(bin, "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nfor a; do last=$a; done\nexec sh -c \"$last\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", ssh)
	return "ssh://git@example.invalid" + bare
}

func openStage(t *testing.T) (*Stage, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clones")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, dir
}

// workspace is a folder and its root, opened as webTrust opens a tab's.
func workspace(t *testing.T, dir string) *os.Root {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	root, _, err := pinned.Open(real)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func codeOf(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	return ""
}

func empty(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("%s holds %v (%v), want nothing", dir, entries, err)
	}
}

func hook(t *testing.T, p *func(string), f func(string)) {
	*p = f
	t.Cleanup(func() { *p = nil })
}

func run(s *Stage, ws *os.Root, rel, url string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return s.Run(ctx, ws, rel, url, func(string, int) {})
}

// TestClonePublishedContents: the clone lands at path with every kind of
// entry the fixture has, git sees no change, and the staging folder in the
// state folder is gone (Sol cl-s1, rename path).
func TestClonePublishedContents(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "deps"), 0o755)
	warning, err := run(s, workspace(t, dir), "deps/r", url)
	if err != nil || warning != "" {
		t.Fatalf("Run = %q, %v", warning, err)
	}
	repo := filepath.Join(dir, "deps", "r")
	if out := git(t, repo, "status", "--porcelain"); out != "" {
		t.Errorf("git status: %q", out)
	}
	if out := git(t, repo, "ls-files", "-s", "run.sh", "link"); !strings.Contains(out, "100755") || !strings.Contains(out, "120000") {
		t.Errorf("ls-files -s: %q", out)
	}
	if fi, err := os.Stat(filepath.Join(repo, "run.sh")); err != nil || fi.Mode()&0o100 == 0 {
		t.Errorf("run.sh: %v, %v", fi, err)
	}
	if target, err := os.Readlink(filepath.Join(repo, "link")); err != nil || target != "a.txt" {
		t.Errorf("link: %q, %v", target, err)
	}
	for key, want := range map[string]string{"core.filemode": "true", "core.symlinks": "true", "core.ignorecase": "false"} {
		if got := git(t, repo, "config", "--get", key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	empty(t, clones)
}

// TestCloneProbeSetsConfig: what the destination's probe found goes into
// the published repo's config, whatever git found in the state folder.
func TestCloneProbeSetsConfig(t *testing.T) {
	url := source(t)
	s, _ := openStage(t)
	probeFor = func(*os.Root) ([][2]string, error) {
		return [][2]string{{"core.filemode", "false"}, {"core.symlinks", "true"}, {"core.ignorecase", "true"}}, nil
	}
	t.Cleanup(func() { probeFor = probe })
	dir := t.TempDir()
	if _, err := run(s, workspace(t, dir), "r", url); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"core.filemode": "false", "core.ignorecase": "true"} {
		if got := git(t, filepath.Join(dir, "r"), "config", "--get", key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

// TestCloneStagingPrivate: the staging folder is in the state folder, not
// the workspace; a symlink planted in the workspace under a staging-like
// name is never touched (C9).
func TestCloneStagingPrivate(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, ".pitwall-clone-x")); err != nil {
		t.Fatal(err)
	}
	stages := make(chan string, 1)
	hook(t, &afterStage, func(stage string) { stages <- stage })
	if _, err := run(s, workspace(t, dir), "r", url); err != nil {
		t.Fatal(err)
	}
	if stage := <-stages; filepath.Dir(stage) != clones {
		t.Errorf("staged at %s, want in %s", stage, clones)
	}
	if target, err := os.Readlink(filepath.Join(dir, ".pitwall-clone-x")); err != nil || target != outside {
		t.Errorf("the planted link: %q, %v", target, err)
	}
	empty(t, outside)
}

// TestCloneStagingSwapBeforeExec: the staging folder's name becomes a
// symlink after pitwall opened it and before git starts; git still clones
// into the opened folder, and the clone is published from it (C1, C8: the
// path comes over a channel).
func TestCloneStagingSwapBeforeExec(t *testing.T) {
	url := source(t)
	s, _ := openStage(t)
	elsewhere := t.TempDir()
	stages := make(chan string, 1)
	hook(t, &afterStage, func(stage string) {
		if err := os.Rename(stage, stage+"-moved"); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(elsewhere, stage); err != nil {
			t.Error(err)
		}
		stages <- stage
	})
	dir := t.TempDir()
	if _, err := run(s, workspace(t, dir), "r", url); err != nil {
		t.Fatal(err)
	}
	<-stages
	if _, err := os.Stat(filepath.Join(dir, "r", "a.txt")); err != nil {
		t.Errorf("not published: %v", err)
	}
	empty(t, elsewhere)
}

// TestCloneCleanupKeepsReplacement: the destination name becomes an empty
// folder, or a regular file, while git runs; it survives and the clone
// answers conflict, leaving nothing of its own (C4, C6).
func TestCloneCleanupKeepsReplacement(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	for _, mk := range []func(string) error{
		func(p string) error { return os.Mkdir(p, 0o755) },
		func(p string) error { return os.WriteFile(p, []byte("mine"), 0o644) },
	} {
		dir := t.TempDir()
		dest := filepath.Join(dir, "r")
		hook(t, &afterStage, func(string) {
			if err := mk(dest); err != nil {
				t.Error(err)
			}
		})
		_, err := run(s, workspace(t, dir), "r", url)
		if codeOf(err) != "conflict" {
			t.Errorf("Run = %v, want conflict", err)
		}
		fi, err := os.Lstat(dest)
		if err != nil {
			t.Fatalf("the replacement is gone: %v", err)
		}
		if fi.IsDir() {
			empty(t, dest)
		} else if b, _ := os.ReadFile(dest); string(b) != "mine" {
			t.Errorf("the file holds %q", b)
		}
		empty(t, clones)
	}
}

// TestClonePublishNoReplace: a rename that cannot refuse to replace
// answers unsupported and leaves nothing (C6).
func TestClonePublishNoReplace(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	rename = func(*os.File, string, *os.File, string) error {
		return &Error{"unsupported", "no RENAME_NOREPLACE here"}
	}
	t.Cleanup(func() { rename = pinned.RenameNoReplace })
	dir := t.TempDir()
	if _, err := run(s, workspace(t, dir), "r", url); codeOf(err) != "unsupported" {
		t.Errorf("Run = %v, want unsupported", err)
	}
	empty(t, dir)
	empty(t, clones)
}

// TestClonePublishEXDEV: a rename that answers EXDEV, whatever the
// devices say (C10), answers unsupported until the copy path is built, and
// leaves nothing. On Linux, a workspace on another tmpfs gives a real
// EXDEV too.
func TestClonePublishEXDEV(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	rename = func(*os.File, string, *os.File, string) error {
		return &os.LinkError{Op: "rename", Old: "repo", New: "r", Err: syscall.EXDEV}
	}
	dir := t.TempDir()
	_, err := run(s, workspace(t, dir), "r", url)
	rename = pinned.RenameNoReplace
	if codeOf(err) != "unsupported" || !strings.Contains(err.Error(), "file system") {
		t.Errorf("Run = %v, want unsupported naming the file systems", err)
	}
	empty(t, dir)
	empty(t, clones)
	if runtime.GOOS != "linux" {
		return
	}
	shm, err := os.MkdirTemp("/dev/shm", "pitwall-clone-test")
	if err != nil {
		t.Skip("no /dev/shm")
	}
	t.Cleanup(func() { os.RemoveAll(shm) })
	if sameDevice(shm, clones) {
		return
	}
	if _, err := run(s, workspace(t, shm), "r", url); codeOf(err) != "unsupported" {
		t.Errorf("Run across file systems = %v, want unsupported", err)
	}
	empty(t, shm)
	empty(t, clones)
}

// TestClonePublishParentSwap: the destination's parent is renamed after
// the walk; the clone lands in the folder pitwall opened, now at its new
// name, and nothing appears at the old path (Opus clone 4).
func TestClonePublishParentSwap(t *testing.T) {
	url := source(t)
	s, _ := openStage(t)
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "deps"), 0o755)
	hook(t, &beforePublish, func(string) {
		if err := os.Rename(filepath.Join(dir, "deps"), filepath.Join(dir, "moved")); err != nil {
			t.Error(err)
		}
		if err := os.Mkdir(filepath.Join(dir, "deps"), 0o755); err != nil {
			t.Error(err)
		}
	})
	if _, err := run(s, workspace(t, dir), "deps/r", url); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "moved", "r", "a.txt")); err != nil {
		t.Errorf("not in the opened parent: %v", err)
	}
	empty(t, filepath.Join(dir, "deps"))
}

// TestCloneCancelAt: a cancel during staging or just before the final
// rename leaves nothing and answers the error; one just after it keeps the
// clone and answers ok (Sol cl-s2).
func TestCloneCancelAt(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	for _, at := range []*func(string){&afterStage, &beforePublish, &afterPublish} {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		hook(t, at, func(string) { cancel() })
		_, err := s.Run(ctx, workspace(t, dir), "r", url, func(string, int) {})
		cancel()
		*at = nil
		if at == &afterPublish {
			if err != nil {
				t.Errorf("cancelled after publication: %v, want ok", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "r", "a.txt")); err != nil {
				t.Errorf("the published clone is gone: %v", err)
			}
		} else {
			if err == nil {
				t.Error("a cancelled clone answered ok")
			}
			empty(t, dir)
		}
		empty(t, clones)
	}
}

// TestCloneTimeoutCleansUp: an ssh that never answers is killed at the
// deadline, with its child; the answer is timeout and nothing is left
// (C2, C3).
func TestCloneTimeoutCleansUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	bin := t.TempDir()
	pidFile := filepath.Join(bin, "pid")
	ssh := filepath.Join(bin, "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nsleep 600 &\necho $! > "+pidFile+"\nwait\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", ssh)
	s, clones := openStage(t)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := s.Run(ctx, workspace(t, dir), "r", "ssh://example.invalid/r.git", func(string, int) {})
	if codeOf(err) != "timeout" || time.Since(start) > 10*time.Second {
		t.Errorf("Run = %v after %s, want timeout", err, time.Since(start))
	}
	empty(t, dir)
	empty(t, clones)
	b, _ := os.ReadFile(pidFile)
	var pid int
	for _, c := range strings.TrimSpace(string(b)) {
		pid = pid*10 + int(c-'0')
	}
	if pid > 0 && killIfAlive(pid) {
		t.Errorf("ssh's child %d outlived the deadline", pid)
	}
}

// TestCloneRecoverAt: a staging folder a killed daemon left in the state
// folder is removed at the next start, and a second start changes nothing
// (Sol cl-s2, staging rows).
func TestCloneRecoverAt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clones")
	if err := os.MkdirAll(filepath.Join(dir, "c-left", "repo", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "c-left", "repo", "a.txt"), []byte("x"), 0o600)
	outside := t.TempDir()
	os.Symlink(outside, filepath.Join(dir, "c-link"))
	os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600)
	for range 2 {
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		empty(t, dir)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Errorf("the sweep followed a link: %v", err)
	}
}

// TestClonePermissionDenied: a parent the daemon may not write in answers
// refused and leaves nothing; after chmod the same clone succeeds.
func TestClonePermissionDenied(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix modes and a user that is not root")
	}
	url := source(t)
	s, clones := openStage(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if _, err := run(s, workspace(t, dir), "r", url); codeOf(err) != "refused" {
		t.Errorf("Run = %v, want refused", err)
	}
	empty(t, dir)
	empty(t, clones)
	os.Chmod(dir, 0o755)
	if _, err := run(s, workspace(t, dir), "r", url); err != nil {
		t.Errorf("after chmod: %v", err)
	}
}

// TestCloneRequest: what path and url may be, and where the parent must be.
func TestCloneRequest(t *testing.T) {
	s, clones := openStage(t)
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "real"), 0o755)
	os.Symlink(t.TempDir(), filepath.Join(dir, "link"))
	os.Mkdir(filepath.Join(dir, "taken"), 0o755)
	ws := workspace(t, dir)
	for _, c := range []struct{ path, url, code string }{
		{"", "https://example.com/o/r", "invalid"},
		{".", "https://example.com/o/r", "invalid"},
		{"../r", "https://example.com/o/r", "invalid"},
		{"/abs/r", "https://example.com/o/r", "invalid"},
		{"a//r", "https://example.com/o/r", "invalid"},
		{`a\r`, "https://example.com/o/r", "invalid"},
		{".git/r", "https://example.com/o/r", "invalid"},
		{"real/.GIT", "https://example.com/o/r", "invalid"},
		{"r", "file:///etc", "invalid"},
		{"missing/r", "https://example.com/o/r", "not-found"},
		{"link/r", "https://example.com/o/r", "invalid"},
		{"taken", "https://example.com/o/r", "conflict"},
	} {
		if _, err := run(s, ws, c.path, c.url); codeOf(err) != c.code {
			t.Errorf("Run(%q, %q) = %v, want %s", c.path, c.url, err, c.code)
		}
	}
	empty(t, clones)
}

// TestCloneHandlesReleased: failing, refused and successful clones leave
// the process's open files where they were (B8).
func TestCloneHandlesReleased(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("counts /proc/self/fd")
	}
	url := source(t)
	s, _ := openStage(t)
	count := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	dir := t.TempDir()
	ws := workspace(t, dir)
	run(s, ws, "warm", url)
	before := count()
	for i := range 20 {
		run(s, ws, "warm", url)                       // conflict
		run(s, ws, "r", "ssh://example.invalid/nope") // provider
		run(s, ws, "missing/r", url)                  // not-found
		run(s, ws, "ok"+string(rune('a'+i)), url)     // published
	}
	if after := count(); after > before+2 {
		t.Errorf("open files went from %d to %d", before, after)
	}
}
