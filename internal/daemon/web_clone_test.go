package daemon

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// cloneDaemon is trustDaemon with a clones folder, and web clients with
// and without the git.write token.
func cloneDaemon(t *testing.T) (d *Daemon, gui *testClient, write, read *wsClient, welcome map[string]any) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the daemon's socket tests run on Unix")
	}
	clones := filepath.Join(t.TempDir(), "clones")
	d, sock, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.Chats = t.TempDir()
		o.Clones = clones
		o.RepoRoot, o.Branch = gitstat.RepoRoot, gitBranch
	})
	t.Cleanup(stop)
	gui = dial(t, sock, "gui")
	gui.waitState("first session", func(s model.State) bool { return len(s.Workspaces) == 1 })
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil }, Chats: webHub{chatHub{d}, model.OriginWeb}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	addr := strings.TrimPrefix(hs.URL, "http://")
	write, welcome = dialWebToken(t, addr, gitWriteToken)
	read = dialWeb(t, addr, "arke")
	return d, gui, write, read, welcome
}

// cloneSource is an ssh URL of a bare one-commit repo, which a fake ssh
// in GIT_SSH_COMMAND serves with a local git-upload-pack.
func cloneSource(t *testing.T) string {
	t.Helper()
	src := realRepo(t)
	bare := filepath.Join(t.TempDir(), "r.git")
	if out, err := exec.Command("git", "clone", "--bare", src, bare).CombinedOutput(); err != nil {
		t.Fatalf("clone --bare: %v %s", err, out)
	}
	ssh := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nfor a; do last=$a; done\nexec sh -c \"$last\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", ssh)
	return "ssh://git@example.invalid" + bare
}

// TestCloneCapabilities: gitClone is in welcome exactly where it is
// served: on Linux, to a connection with git.write.
func TestCloneCapabilities(t *testing.T) {
	_, _, _, read, welcome := cloneDaemon(t)
	if got := slices.Contains(welcome["capabilities"].([]any), any("gitClone")); got != (runtime.GOOS == "linux") {
		t.Errorf("welcome with git.write offers gitClone: %v on %s", got, runtime.GOOS)
	}
	r := read.call(map[string]any{"type": "gitClone", "sessionId": "x", "url": "https://example.com/o/r", "path": "r"})
	if want := map[bool]string{true: "refused", false: "unsupported"}[runtime.GOOS == "linux"]; r["code"] != want {
		t.Errorf("gitClone without git.write: %v, want %s", r, want)
	}
}

// TestCloneDaemonGate: through the daemon's gate, a chat in a trusted repo
// top clones into it, with progress; a tab a web start made in a folder
// no local tab trusts is refused, and so is a trusted tab whose folder was
// swapped for another (C7, Opus X5).
func TestCloneDaemonGate(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("gitClone is served on Linux only")
	}
	url := cloneSource(t)
	d, gui, c, _, _ := cloneDaemon(t)
	repo := realRepo(t)
	localTab(t, gui, d, repo)
	chat := startIn(t, c, map[string]any{"dir": repo})
	r := c.call(map[string]any{"type": "gitClone", "sessionId": chat, "url": url, "path": "deps"})
	if r["ok"] != true || at(r, "data.path") != "deps" {
		t.Fatalf("gitClone: %v", r)
	}
	if _, err := os.Stat(filepath.Join(repo, "deps", ".git")); err != nil {
		t.Errorf("no clone in the repo: %v", err)
	}
	c.wait(map[string]any{"type": "gitCloneProgress"})
	if r := c.call(map[string]any{"type": "gitClone", "sessionId": chat, "url": url, "path": "deps"}); r["code"] != "conflict" {
		t.Errorf("a second clone at the same path: %v, want conflict", r)
	}

	untrusted := realRepo(t)
	other := startIn(t, c, map[string]any{"dir": untrusted})
	if r := c.call(map[string]any{"type": "gitClone", "sessionId": other, "url": url, "path": "deps"}); r["code"] != "refused" {
		t.Errorf("gitClone in a web tab's folder: %v, want refused", r)
	}
	if _, err := os.Lstat(filepath.Join(untrusted, "deps")); err == nil {
		t.Error("the untrusted folder got a clone")
	}

	// The trusted folder is swapped for another repo at the same path.
	if err := os.Rename(repo, repo+"-moved"); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if r := c.call(map[string]any{"type": "gitClone", "sessionId": chat, "url": url, "path": "again"}); r["code"] != "refused" {
		t.Errorf("gitClone after the folder was swapped: %v, want refused", r)
	}
	if _, err := os.Lstat(filepath.Join(repo, "again")); err == nil {
		t.Error("the swapped-in folder got a clone")
	}
	entries, _ := os.ReadDir(filepath.Join(filepath.Dir(d.o.Clones), "clones"))
	if len(entries) != 0 {
		t.Errorf("the clones folder holds %v", entries)
	}
}
