package clone

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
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

// ws is a workspace: its trusted path and its root.
type ws struct {
	top  string
	root *os.Root
}

// workspace is a folder and its root, opened as webTrust opens a tab's.
func workspace(t *testing.T, dir string) ws {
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
	return ws{real, root}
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

func run(s *Stage, w ws, rel, url string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return s.Run(ctx, w.top, w.root, rel, url, func(string, int) {})
}

// exdev makes the first rename, the staging folder's, answer EXDEV, as a
// bind mount of the same file system does (C10), so Run takes the copy
// path.
func exdev(t *testing.T) {
	rename = func(*os.File, string, *os.File, string) error {
		return &os.LinkError{Op: "rename", Old: "repo", New: "r", Err: syscall.EXDEV}
	}
	t.Cleanup(func() { rename = pinned.RenameNoReplace })
}

// published checks the clone at repo: every kind of entry the fixture
// has, with its mode, and git sees no change (Sol cl-s1, cl-s7).
func published(t *testing.T, repo string) {
	t.Helper()
	if out := git(t, repo, "status", "--porcelain"); out != "" {
		t.Errorf("git status: %q", out)
	}
	if out := git(t, repo, "ls-files", "-s", "run.sh", "link", "a.txt"); !strings.Contains(out, "100755") || !strings.Contains(out, "120000") || !strings.Contains(out, "100644") {
		t.Errorf("ls-files -s: %q", out)
	}
	if fi, err := os.Stat(filepath.Join(repo, "run.sh")); err != nil || fi.Mode()&0o100 == 0 {
		t.Errorf("run.sh: %v, %v", fi, err)
	}
	if target, err := os.Readlink(filepath.Join(repo, "link")); err != nil || target != "a.txt" {
		t.Errorf("link: %q, %v", target, err)
	}
	if b, err := os.ReadFile(filepath.Join(repo, "bin.dat")); err != nil || string(b) != "\x00\x01\x02\xff" {
		t.Errorf("bin.dat: %q, %v", b, err)
	}
	for key, want := range map[string]string{"core.filemode": "true", "core.symlinks": "true", "core.ignorecase": "false"} {
		if got := git(t, repo, "config", "--type=bool", "--default", want, "--get", key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

// noCopies checks that dir holds no copy folder.
func noCopies(t *testing.T, dir string) {
	t.Helper()
	if m, _ := filepath.Glob(filepath.Join(dir, ".pitwall-clone-*")); len(m) != 0 {
		t.Errorf("copy folders left: %v", m)
	}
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
	published(t, filepath.Join(dir, "deps", "r"))
	empty(t, clones)
}

// TestClonePublishEXDEV: a rename that answers EXDEV, whatever the devices
// say (C10), takes the copy path and publishes the same repo, leaving no
// copy folder and no record. Then for real: a workspace on another tmpfs
// (/dev/shm), and, where CI mounted one, a bind mount of the state
// folder's own file system (PITWALL_TEST_BIND), whose rename answers EXDEV
// with equal devices.
func TestClonePublishEXDEV(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	exdev(t)
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "deps"), 0o755)
	if w, err := run(s, workspace(t, dir), "deps/r", url); err != nil || w != "" {
		t.Fatalf("Run = %q, %v", w, err)
	}
	published(t, filepath.Join(dir, "deps", "r"))
	noCopies(t, filepath.Join(dir, "deps"))
	empty(t, clones)
	rename = pinned.RenameNoReplace
	if runtime.GOOS != "linux" {
		return
	}
	for _, c := range []struct {
		dir  string
		same bool
	}{{"/dev/shm", false}, {os.Getenv("PITWALL_TEST_BIND"), true}} {
		if c.dir == "" {
			if os.Getenv("GITHUB_ACTIONS") == "true" {
				t.Error("CI must mount PITWALL_TEST_BIND (.github/workflows/ci.yml)")
			}
			continue
		}
		top, err := os.MkdirTemp(c.dir, "pitwall-clone-test")
		if err != nil {
			t.Errorf("%s: %v", c.dir, err)
			continue
		}
		t.Cleanup(func() { os.RemoveAll(top) })
		if sameDevice(top, clones) != c.same {
			t.Errorf("%s and %s: same device %v, want %v", top, clones, !c.same, c.same)
			continue
		}
		if _, err := run(s, workspace(t, top), "r", url); err != nil {
			t.Errorf("Run into %s: %v", top, err)
			continue
		}
		published(t, filepath.Join(top, "r"))
		noCopies(t, top)
		empty(t, clones)
	}
}

// TestCloneProbeSetsConfig: on the copy path, what the probe of the
// destination found goes into the published repo's config, whatever git
// found in the state folder.
func TestCloneProbeSetsConfig(t *testing.T) {
	url := source(t)
	s, _ := openStage(t)
	exdev(t)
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

// replacements make something at p that is not pitwall's: an empty
// folder, a file, a symlink.
var replacements = []struct {
	kind string
	make func(p string) error
	same func(p string) bool
}{
	{"an empty folder", func(p string) error { return os.Mkdir(p, 0o755) }, func(p string) bool {
		e, err := os.ReadDir(p)
		return err == nil && len(e) == 0
	}},
	{"a file", func(p string) error { return os.WriteFile(p, []byte("mine"), 0o644) }, func(p string) bool {
		b, err := os.ReadFile(p)
		return err == nil && string(b) == "mine"
	}},
	{"a symlink", func(p string) error { return os.Symlink("/nowhere", p) }, func(p string) bool {
		target, err := os.Readlink(p)
		return err == nil && target == "/nowhere"
	}},
}

// TestCloneCleanupKeepsReplacement: the destination name, or on the copy
// path the copy folder's own name, becomes an empty folder, a file or a
// symlink while the clone runs; the replacement survives, and the clone
// answers conflict and publishes nothing (C4, C6).
func TestCloneCleanupKeepsReplacement(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	for _, r := range replacements {
		dir := t.TempDir()
		dest := filepath.Join(dir, "r")
		hook(t, &afterStage, func(string) {
			if err := r.make(dest); err != nil {
				t.Error(err)
			}
		})
		if _, err := run(s, workspace(t, dir), "r", url); codeOf(err) != "conflict" {
			t.Errorf("%s at the destination: Run = %v, want conflict", r.kind, err)
		}
		if !r.same(dest) {
			t.Errorf("%s at the destination did not survive", r.kind)
		}
		empty(t, clones)
	}
	afterStage = nil
	exdev(t)
	for _, r := range replacements {
		dir := t.TempDir()
		var copyDir string
		hook(t, &afterMkdir, func(at string) {
			if copyDir != "" {
				return
			}
			copyDir = filepath.Join(dir, strings.Split(at, "/")[0])
			if err := os.Rename(copyDir, filepath.Join(dir, "moved")); err != nil {
				t.Error(err)
			}
			if err := r.make(copyDir); err != nil {
				t.Error(err)
			}
		})
		if _, err := run(s, workspace(t, dir), "r", url); codeOf(err) != "conflict" {
			t.Errorf("%s at the copy folder: Run = %v, want conflict", r.kind, err)
		}
		if !r.same(copyDir) {
			t.Errorf("%s at the copy folder did not survive", r.kind)
		}
		if _, err := os.Lstat(filepath.Join(dir, "r")); !os.IsNotExist(err) {
			t.Errorf("%s at the copy folder: something was published: %v", r.kind, err)
		}
		empty(t, clones)
	}
}

// TestCloneCopySwap: on the copy path, a folder the copy made is swapped
// for a symlink to a folder outside; the copy fails and nothing lands
// outside, nor at the destination (C9).
func TestCloneCopySwap(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	exdev(t)
	dir, outside, aside := t.TempDir(), t.TempDir(), t.TempDir()
	hook(t, &afterMkdir, func(at string) {
		if path.Base(at) != "sub" {
			return
		}
		p := filepath.Join(dir, filepath.FromSlash(at))
		if err := os.Rename(p, filepath.Join(aside, "sub")); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(outside, p); err != nil {
			t.Error(err)
		}
	})
	if _, err := run(s, workspace(t, dir), "r", url); codeOf(err) != "conflict" {
		t.Errorf("Run = %v, want conflict", err)
	}
	empty(t, outside)
	empty(t, dir)
	empty(t, clones)
}

// TestCloneCaseCollision: two names the destination's file system takes
// for one collide in the copy: conflict, and nothing is left. A Linux
// runner has no case-insensitive folder, so the second name is made in the
// copy folder before the copy reaches it.
func TestCloneCaseCollision(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	exdev(t)
	dir := t.TempDir()
	hook(t, &afterMkdir, func(at string) {
		if path.Base(at) == ".git" {
			os.WriteFile(filepath.Join(dir, path.Dir(at), "a.txt"), []byte("A.TXT"), 0o644)
		}
	})
	_, err := run(s, workspace(t, dir), "r", url)
	if codeOf(err) != "conflict" || !strings.Contains(err.Error(), "collide") {
		t.Errorf("Run = %v, want conflict naming the collision", err)
	}
	empty(t, dir)
	empty(t, clones)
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

// TestCloneCancelAt: a cancel during staging, during the copy, or just
// before either path's final rename leaves nothing and answers the error;
// one just after it keeps the clone and answers ok (Sol cl-s2).
func TestCloneCancelAt(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	for _, c := range []struct {
		name string
		at   *func(string)
		copy bool
	}{
		{"staging", &afterStage, false},
		{"before the rename", &beforePublish, false},
		{"after the rename", &afterPublish, false},
		{"during the copy", &afterMkdir, true},
		{"before the copy's rename", &beforeCommit, true},
		{"after the copy's rename", &afterPublish, true},
	} {
		if c.copy {
			exdev(t)
		}
		dir := t.TempDir()
		w := workspace(t, dir)
		ctx, cancel := context.WithCancel(context.Background())
		hook(t, c.at, func(string) { cancel() })
		_, err := s.Run(ctx, w.top, w.root, "r", url, func(string, int) {})
		cancel()
		*c.at = nil
		rename = pinned.RenameNoReplace
		if c.at == &afterPublish {
			if err != nil {
				t.Errorf("%s: %v, want ok", c.name, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "r", "a.txt")); err != nil {
				t.Errorf("%s: the published clone is gone: %v", c.name, err)
			}
			noCopies(t, dir)
		} else {
			if err == nil {
				t.Errorf("%s: a cancelled clone answered ok", c.name)
			}
			empty(t, dir)
		}
		empty(t, clones)
	}
}

// TestCloneTimeoutCleansUp: an ssh that never answers is killed at the
// deadline, with its child, the clone's grandchild; the answer is timeout
// and nothing is left (C2, C3, Sol cl-s5: no survivors).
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
	w := workspace(t, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := s.Run(ctx, w.top, w.root, "r", "ssh://example.invalid/r.git", func(string, int) {})
	if codeOf(err) != "timeout" || time.Since(start) > 10*time.Second {
		t.Errorf("Run = %v after %s, want timeout", err, time.Since(start))
	}
	empty(t, dir)
	empty(t, clones)
	b, _ := os.ReadFile(pidFile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid <= 0 {
		t.Fatalf("the fake ssh never started its child: %q", b)
	}
	if killIfAlive(pid) {
		t.Errorf("ssh's child %d outlived the deadline", pid)
	}
}

// TestCloneStageLink: a symlink planted at the clones folder's name is
// refused at start, and the folder it points to keeps its contents
// (review: the sweep followed it).
func TestCloneStageLink(t *testing.T) {
	state, target := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(target, "sentinel"), []byte("keep"), 0o600)
	if err := os.Symlink(target, filepath.Join(state, "clones")); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(filepath.Join(state, "clones")); err == nil {
		s.Close()
		t.Error("Open took a symlinked clones folder")
	}
	if b, err := os.ReadFile(filepath.Join(target, "sentinel")); err != nil || string(b) != "keep" {
		t.Errorf("the link's target lost its sentinel: %q, %v", b, err)
	}
}

// crashCopy leaves what a daemon killed in the copy path leaves at stop:
// the record, and the copy folder in dir's parent rel with what was copied
// so far, or, with published, the copy renamed onto rel. It answers the
// copy folder's name.
func crashCopy(t *testing.T, clones string, w ws, rel string, published bool) string {
	t.Helper()
	s, err := Open(clones)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	parent, err := walk(w.root, strings.Split(path.Dir(rel), "/")[:strings.Count(rel, "/")])
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	c, err := s.beginCopy(w.top, strings.TrimSuffix(path.Dir(rel), "."), parent)
	if err != nil {
		t.Fatal(err)
	}
	defer c.dir.Close()
	if err := c.dir.WriteFile("half", []byte("copied"), 0o644); err != nil {
		t.Fatal(err)
	}
	if published {
		to, _ := parent.Open(".")
		defer to.Close()
		if err := pinned.MoveAside(to, c.rec.Name, to, path.Base(rel), c.rec.ID); err != nil {
			t.Fatal(err)
		}
	}
	return c.rec.Name
}

// TestCloneCopyLeftover: a daemon killed during the copy leaves a record
// and a copy folder; the next start removes exactly that folder, through
// its parent and IDs, and keeps a .pitwall-clone- folder an agent made
// with no record (C11).
func TestCloneCopyLeftover(t *testing.T) {
	clones := filepath.Join(t.TempDir(), "clones")
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "deps"), 0o755)
	w := workspace(t, dir)
	name := crashCopy(t, clones, w, "deps/r", false)
	agents := filepath.Join(dir, "deps", ".pitwall-clone-agent")
	os.Mkdir(agents, 0o755)
	os.WriteFile(filepath.Join(agents, "mine"), []byte("x"), 0o644)
	s, err := Open(clones)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := os.Lstat(filepath.Join(dir, "deps", name)); !os.IsNotExist(err) {
		t.Errorf("the copy folder is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agents, "mine")); err != nil {
		t.Errorf("the agent's folder lost its file: %v", err)
	}
	empty(t, clones)
}

// TestCloneRecoverAt: the daemon is killed at each row of clone.md's
// recovery table; the next start leaves exactly what the row says, and a
// second start changes nothing (Sol cl-s2, cl-s7).
func TestCloneRecoverAt(t *testing.T) {
	clones := filepath.Join(t.TempDir(), "clones")
	dir := t.TempDir()
	w := workspace(t, dir)
	// staging (git running), and after publication before the staging
	// folder is gone: a c- folder in the clones folder; a link there is
	// removed, not followed.
	if err := os.MkdirAll(filepath.Join(clones, "c-left", "repo", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(clones, "c-left", "repo", "a.txt"), []byte("x"), 0o600)
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600)
	os.Symlink(outside, filepath.Join(clones, "c-link"))
	// the copy path before its final rename: removed.
	copying := crashCopy(t, clones, w, "a", false)
	// after the final rename, before the record is deleted: kept.
	crashCopy(t, clones, w, "b", true)
	// a record whose folder an agent replaced since: kept.
	swapped := crashCopy(t, clones, w, "c", false)
	os.Rename(filepath.Join(dir, swapped), filepath.Join(dir, "elsewhere"))
	os.Mkdir(filepath.Join(dir, swapped), 0o755)
	os.WriteFile(filepath.Join(dir, swapped, "agent"), []byte("x"), 0o644)
	for i := range 2 {
		s, err := Open(clones)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		empty(t, clones)
		if _, err := os.Lstat(filepath.Join(dir, copying)); !os.IsNotExist(err) {
			t.Errorf("start %d: the interrupted copy is still there: %v", i, err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "b", "half")); err != nil || string(b) != "copied" {
			t.Errorf("start %d: the published copy: %q, %v", i, b, err)
		}
		if _, err := os.Stat(filepath.Join(dir, swapped, "agent")); err != nil {
			t.Errorf("start %d: the replacement lost its file: %v", i, err)
		}
		if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
			t.Errorf("start %d: the sweep followed a link: %v", i, err)
		}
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

// TestCloneHandlesReleased: 200 failing and 200 cancelled clones leave
// the process's open files and children where they were (README B8).
func TestCloneHandlesReleased(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("counts /proc/self/fd and /proc/self/task/*/children")
	}
	url := source(t)
	s, _ := openStage(t)
	fds := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	children := func() int {
		n := 0
		tasks, _ := filepath.Glob("/proc/self/task/*/children")
		for _, f := range tasks {
			b, _ := os.ReadFile(f)
			n += len(strings.Fields(string(b)))
		}
		return n
	}
	dir := t.TempDir()
	w := workspace(t, dir)
	run(s, w, "warm", url)
	fd0, ch0 := fds(), children()
	for i := range 200 {
		if _, err := run(s, w, "r", "ssh://example.invalid/nope"); err == nil { // git fails: provider
			t.Fatal("cloned a missing repo")
		}
		at := &afterStage // cancelled before git starts, then after git ends
		if i%2 == 1 {
			at = &beforePublish
		}
		ctx, cancel := context.WithCancel(context.Background())
		*at = func(string) { cancel() }
		_, err := s.Run(ctx, w.top, w.root, "r", url, func(string, int) {})
		*at = nil
		cancel()
		if err == nil {
			t.Fatal("a cancelled clone answered ok")
		}
	}
	if fd, ch := fds(), children(); fd != fd0 || ch != ch0 {
		t.Errorf("open files %d to %d, children %d to %d", fd0, fd, ch0, ch)
	}
	if _, err := os.Lstat(filepath.Join(dir, "r")); !os.IsNotExist(err) {
		t.Errorf("a failed clone left r: %v", err)
	}
}
