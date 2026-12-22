package gitstat

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCloneURL(t *testing.T) {
	for _, u := range []string{
		"https://github.com/o/r", "https://example.com:8443/group/sub/r.git",
		"ssh://git@github.com/o/r", "ssh://example.com:2222/g/r.git", "git@github.com:o/r.git", "github.com-work:o/r", "git@example.com:/srv/git/r.git",
	} {
		if err := CloneURL(u); err != nil {
			t.Errorf("CloneURL(%q) = %v, want nil", u, err)
		}
	}
	for _, u := range []string{
		"", "http://github.com/o/r", "ssh://git:pw@github.com/o/r", "ssh://-oProxyCommand=x/r", "ssh://-u@h/r",
		"-oProxyCommand=x:r", "c:repo", "git@github.com:", "h::r", "git+ssh://h/r", "ssh://h/", "file:///etc",
		"ext::sh -c touch% /tmp/x", "/srv/repo", "https://user:tok@github.com/o/r", "https://github.com/",
		"https://github.com/o/r?x=1", "https://github.com/o/r#main", "https://github.com/o/r\n", "https:///o/r",
	} {
		if CloneURL(u) == nil {
			t.Errorf("CloneURL(%q) = nil, want an error", u)
		}
	}
}

func TestReadProgress(t *testing.T) {
	stream := "Cloning into 'repo'...\nremote: Counting objects:  50% (1/2)\rremote: Counting objects: 100% (2/2), done.\n" +
		"Receiving objects:   1% (1/100)\rReceiving objects:   3% (3/100)\rReceiving objects:  10% (10/100)\rReceiving objects: 100% (100/100), done.\n" +
		"remote: <script>evil</script>: 50%\nfatal: repository 'https://example.com/x/' not found\n"
	var got []string
	last := readProgress(strings.NewReader(stream), func(phase string, percent int) {
		got = append(got, fmt.Sprint(phase, " ", percent))
	})
	want := []string{"Counting objects 50", "Counting objects 100", "Receiving objects 1", "Receiving objects 10", "Receiving objects 100"}
	if !slices.Equal(got, want) {
		t.Errorf("progress %q, want %q", got, want)
	}
	if last != "fatal: repository 'https://example.com/x/' not found" {
		t.Errorf("last line %q", last)
	}
}

// serveRepo serves a bare clone of a one-commit repo over https with git
// http-backend, git's smart protocol, and trusts its certificate in git
// for the test. With user set, it asks for that user and password.
func serveRepo(t *testing.T, user, password string) *httptest.Server {
	t.Helper()
	src := repo(t)
	bare := filepath.Join(t.TempDir(), "r.git")
	runGit(t, src, "clone", "--bare", src, bare)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{Path: gitPath, Args: []string{"http-backend"},
		Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(bare), "GIT_HTTP_EXPORT_ALL=1"}}
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); user != "" && (u != user || p != password) {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(hs.Close)
	trustServer(t, hs)
	return hs
}

// trustServer makes git trust hs's test certificate, and on Windows keeps
// the checkout's line endings as the repo has them.
func trustServer(t *testing.T, hs *httptest.Server) {
	t.Helper()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: hs.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", ca)
	if runtime.GOOS == "windows" {
		// why: Git for Windows defaults to schannel, which trusts only the
		// Windows store and ignores the CA file; OpenSSL reads it.
		t.Setenv("GIT_CONFIG_KEY_0", "http.sslBackend")
		t.Setenv("GIT_CONFIG_VALUE_0", "openssl")
		// why: the runner's git sets core.autocrlf=true, a person's own
		// choice that a clone honours, so the test turns it off for itself.
		t.Setenv("GIT_CONFIG_KEY_1", "core.autocrlf")
		t.Setenv("GIT_CONFIG_VALUE_1", "false")
		t.Setenv("GIT_CONFIG_COUNT", "2")
	}
}

// TestClone, TestCloneHTTPSLocal in clone.md: a clone from a local git
// http-backend over https succeeds, and nothing switches its transport.
func TestClone(t *testing.T) {
	hs := serveRepo(t, "", "")
	dir := t.TempDir()
	if err := cloneIn(t, context.Background(), dir, hs.URL+"/r.git", "r", func(string, int) {}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "r", "file.txt")); err != nil || string(b) != "one\ntwo\nthree\n" {
		t.Fatalf("file.txt = %q, %v", b, err)
	}
	// A scheme in capitals, which CloneURL takes, clones too.
	if err := cloneIn(t, context.Background(), dir, "HTTPS"+strings.TrimPrefix(hs.URL, "https")+"/r.git", "caps", func(string, int) {}); err != nil {
		t.Fatalf("clone of an HTTPS:// URL: %v", err)
	}
	if err := cloneIn(t, context.Background(), dir, hs.URL+"/missing.git", "m", func(string, int) {}); err == nil {
		t.Fatal("cloned a missing repo")
	}
	if _, err := os.Stat(filepath.Join(dir, "m")); !os.IsNotExist(err) {
		t.Errorf("a failed clone left %v", err)
	}
	if err := cloneIn(t, context.Background(), dir, "file://"+dir, "f", func(string, int) {}); err == nil {
		t.Fatal("cloned a file:// URL")
	}
	// A config that rewrites an https URL to a local path, and allows file://,
	// still cannot switch the transport.
	local := repo(t)
	global := filepath.Join(t.TempDir(), "gitconfig")
	writeFile(t, filepath.Dir(global), "gitconfig", "[url \"file://"+filepath.ToSlash(local)+"\"]\n\tinsteadOf = https://example.invalid/r\n[protocol \"file\"]\n\tallow = always\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	if err := cloneIn(t, context.Background(), dir, "https://example.invalid/r", "i", func(string, int) {}); err == nil {
		t.Fatal("an insteadOf rewrite cloned a local path")
	}
	// Nor can it switch an https URL to ssh, which an ssh clone allows.
	writeFile(t, filepath.Dir(global), "gitconfig", "[url \"ssh://git@example.invalid/\"]\n\tinsteadOf = https://example.invalid/\n")
	err := cloneIn(t, context.Background(), dir, "https://example.invalid/r", "s", func(string, int) {})
	if err == nil || !strings.Contains(err.Error(), "transport 'ssh' not allowed") {
		t.Fatalf("an insteadOf rewrite to ssh: %v, want git's refusal of ssh", err)
	}
}

// TestCloneCommand: https and ssh, and nothing that could wait on a person:
// no askpass, no terminal prompt, no interactive credential helper, ssh in
// batch mode.
func TestCloneCommand(t *testing.T) {
	for _, u := range []string{"https://example.com/o/r", "HTTPS://example.com/o/r", "Https://example.com/o/r", "ssh://git@example.com/o/r", "git@example.com:o/r.git"} {
		cmd, err := cloneCommand(context.Background(), openDir(t, t.TempDir()), u, "r")
		if err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		// why: on Windows the unrun command holds the folder's path open,
		// which fails TempDir's removal.
		t.Cleanup(cmd.Close)
		args := strings.Join(cmd.Args, " ")
		transport, other := "ssh", "https"
		if strings.HasPrefix(strings.ToLower(u), "https:") {
			transport, other = other, transport
		}
		want := u
		if scheme, rest, ok := strings.Cut(u, "://"); ok {
			want = strings.ToLower(scheme) + "://" + rest // git matches the scheme as given
		}
		for _, want := range []string{"protocol.allow=never", "protocol." + transport + ".allow=always", "credential.interactive=never", "-- " + want + " r"} {
			if !strings.Contains(args, want) {
				t.Errorf("%s: args %q lack %q", u, args, want)
			}
		}
		if strings.Contains(args, "protocol."+other) {
			t.Errorf("%s: args %q allow %s too", u, args, other)
		}
		env := map[string]string{}
		for _, kv := range cmd.Env {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v // the last one wins, as in exec
		}
		for k, want := range map[string]string{
			"GIT_ALLOW_PROTOCOL": transport, "GIT_ASKPASS": "", "SSH_ASKPASS": "", "GIT_TERMINAL_PROMPT": "0",
			"SSH_ASKPASS_REQUIRE": "never", "GIT_SSH_COMMAND": "ssh -o BatchMode=yes",
		} {
			if got, ok := env[k]; !ok || got != want {
				t.Errorf("%s: %s=%q (set %v), want %q", u, k, got, ok, want)
			}
		}
	}
	if _, err := cloneCommand(context.Background(), openDir(t, t.TempDir()), "file:///srv/r", "r"); err == nil {
		t.Error("cloneCommand took a file URL")
	}
}

// TestReadProgressLongLine: a stderr line far over any buffer neither stops
// the reading, which would block git on its pipe, nor hides what follows.
func TestReadProgressLongLine(t *testing.T) {
	r, w := io.Pipe()
	wrote := make(chan error, 1)
	go func() {
		_, err := io.WriteString(w, strings.Repeat("x", 1<<20)+"\rReceiving objects:  50% (1/2)\n"+strings.Repeat("y", 200<<10)+"\nfatal: boom\n")
		w.Close()
		wrote <- err
	}()
	var got []int
	last := readProgress(r, func(_ string, n int) { got = append(got, n) })
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the writer is still blocked")
	}
	if last != "fatal: boom" || !slices.Equal(got, []int{50}) {
		t.Errorf("last %q, progress %v", last, got)
	}
}

// TestRelay: a progress that blocks never blocks post; once it frees up it
// gets the newest step, and stop waits for it.
func TestRelay(t *testing.T) {
	release := make(chan struct{})
	var got []int
	post, stop := relay(func(_ string, n int) {
		<-release
		got = append(got, n)
	})
	posted := make(chan struct{})
	go func() {
		for i := range 1000 {
			post("Receiving objects", i)
		}
		close(posted)
	}()
	select {
	case <-posted:
	case <-time.After(5 * time.Second):
		t.Fatal("post blocked on a stuck progress")
	}
	close(release)
	stop()
	if len(got) == 0 || got[len(got)-1] != 999 || len(got) > 3 {
		t.Errorf("delivered %v, want a few steps ending at 999", got)
	}
}

// TestCloneTimeout: a server that never answers holds the clone only until
// its context ends.
func TestCloneTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	err = cloneIn(t, ctx, dir, "https://"+ln.Addr().String()+"/r.git", "r", func(string, int) {})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 6*time.Second {
		t.Fatalf("Clone = %v after %s, want the deadline within a few seconds", err, time.Since(start))
	}
}

// TestCloneAuthFailsWithoutPrompt: a server that asks for a password fails
// the clone; no askpass program the environment names runs.
func TestCloneAuthFailsWithoutPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("askpass scripts are shell scripts")
	}
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(hs.Close)
	trustServer(t, hs)
	bin := t.TempDir()
	asked := filepath.Join(bin, "asked")
	askpass := filepath.Join(bin, "askpass")
	if err := os.WriteFile(askpass, []byte("#!/bin/sh\ntouch "+asked+"\necho secret\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(bin, "gitconfig")
	writeFile(t, bin, "gitconfig", "[core]\n\taskPass = "+askpass+"\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS", askpass)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err := cloneIn(t, ctx, dir, hs.URL+"/r.git", "r", func(string, int) {})
	if err == nil || ctx.Err() != nil {
		t.Fatalf("Clone = %v (context %v), want a prompt-free failure", err, ctx.Err())
	}
	if _, err := os.Stat(asked); err == nil {
		t.Error("an askpass program ran")
	}
	// The same environment does reach askpass in a plain git clone.
	plain := exec.CommandContext(ctx, "git", "clone", "--", hs.URL+"/r.git", filepath.Join(dir, "plain"))
	plain.Run()
	if _, err := os.Stat(asked); err != nil {
		t.Errorf("a plain git clone did not run askpass either, so this test checks nothing: %v", err)
	}
}

// cloneIn is Clone in the folder dir names, through a handle of it.
func cloneIn(t *testing.T, ctx context.Context, dir, source, dest string, progress func(string, int)) error {
	t.Helper()
	return Clone(ctx, openDir(t, dir), source, dest, progress)
}

func openDir(t *testing.T, dir string) *os.File {
	t.Helper()
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// fakeSSH is an ssh on disk that logs its arguments to the file it
// answers and runs the command git gives it, git-upload-pack of a local
// path, whatever the host.
func fakeSSH(t *testing.T) (program, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	bin := t.TempDir()
	log = filepath.Join(bin, "args")
	program = filepath.Join(bin, "fake-ssh")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\nfor a; do last=$a; done\nexec sh -c \"$last\"\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return program, log
}

// bareRepo is a bare clone of repo(t), for ssh:// URLs that name its path.
func bareRepo(t *testing.T) string {
	t.Helper()
	src := repo(t)
	bare := filepath.Join(t.TempDir(), "r.git")
	runGit(t, src, "clone", "--bare", src, bare)
	return bare
}

// TestCloneSSHEndToEnd: an ssh clone runs the person's ssh, here from
// GIT_SSH_COMMAND in the daemon's environment, with BatchMode=yes after
// their own arguments, and clones (C3, C12, Opus cl-1).
func TestCloneSSHEndToEnd(t *testing.T) {
	ssh, log := fakeSSH(t)
	bare := bareRepo(t)
	t.Setenv("GIT_SSH_COMMAND", ssh+" -o User=person")
	dir := t.TempDir()
	if err := cloneIn(t, context.Background(), dir, "ssh://git@example.invalid"+bare, "r", func(string, int) {}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "r", "file.txt")); err != nil || string(b) != "one\ntwo\nthree\n" {
		t.Fatalf("file.txt = %q, %v", b, err)
	}
	args, _ := os.ReadFile(log)
	if !strings.HasPrefix(string(args), "-o User=person -o BatchMode=yes ") {
		t.Errorf("ssh ran with %q, want the person's arguments, then -o BatchMode=yes", args)
	}
}

// TestCloneKeepsSSHCommand: a global core.sshCommand, with its own -i
// file, is the ssh a clone runs, with BatchMode=yes appended; it beats
// GIT_SSH_COMMAND in the daemon's environment, and a repo's own
// core.sshCommand is never read: there is no repo in the clone's folder,
// and none above it counts (C12, Opus cl-4, X2).
func TestCloneKeepsSSHCommand(t *testing.T) {
	ssh, log := fakeSSH(t)
	bare := bareRepo(t)
	home := t.TempDir()
	writeFile(t, home, "gitconfig", "[core]\n\tsshCommand = "+ssh+" -i /keys/id_work\n")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_SSH_COMMAND", "/nonexistent/ssh")
	// The clone's folder sits in a repo whose config names another ssh.
	outer := repo(t)
	runGit(t, outer, "config", "core.sshCommand", "/nonexistent/repo-ssh")
	dir := filepath.Join(outer, "stage")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := cloneIn(t, context.Background(), dir, "git@example.invalid:"+bare, "r", func(string, int) {}); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(log)
	if !strings.HasPrefix(string(args), "-i /keys/id_work -o BatchMode=yes ") {
		t.Errorf("ssh ran with %q, want the global command's arguments, then -o BatchMode=yes", args)
	}
}

// TestCloneStartsInHandle: git clones into the folder the handle holds,
// even when its path names another folder by the time git starts (C1).
func TestCloneStartsInHandle(t *testing.T) {
	ssh, _ := fakeSSH(t)
	t.Setenv("GIT_SSH_COMMAND", ssh)
	bare := bareRepo(t)
	base := t.TempDir()
	stage := filepath.Join(base, "stage")
	elsewhere := filepath.Join(base, "elsewhere")
	for _, d := range []string{stage, elsewhere} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f := openDir(t, stage)
	if err := os.Rename(stage, filepath.Join(base, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, stage); err != nil {
		t.Fatal(err)
	}
	if err := Clone(context.Background(), f, "ssh://h.invalid"+bare, "r", func(string, int) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "moved", "r", "file.txt")); err != nil {
		t.Errorf("the clone is not in the held folder: %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("the clone reached the symlink's target: %v", entries)
	}
}

// TestCloneHelperHangs: a configured credential helper that never answers
// is killed with git at the deadline, and nothing it started survives
// (C3, Sol cl-s5).
func TestCloneHelperHangs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the helper is a shell script")
	}
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(hs.Close)
	trustServer(t, hs)
	bin := t.TempDir()
	pidFile := filepath.Join(bin, "pid")
	helper := filepath.Join(bin, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nsleep 600 &\necho $! > "+pidFile+"\nwait\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, bin, "gitconfig", "[credential]\n\thelper = "+helper+"\n")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(bin, "gitconfig"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err := cloneIn(t, ctx, t.TempDir(), hs.URL+"/r.git", "r", func(string, int) {})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Fatalf("Clone = %v after %s, want the deadline", err, time.Since(start))
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the helper never ran, so this test checks nothing: %v", err)
	}
	var pid int
	fmt.Sscan(string(b), &pid)
	time.Sleep(100 * time.Millisecond)
	if p, err := os.FindProcess(pid); err == nil && p.Signal(syscall.Signal(0)) == nil {
		p.Kill()
		t.Errorf("the helper's child %d outlived the deadline", pid)
	}
}

// TestCloneCredentialHelper: a configured credential helper that answers,
// as one that honours credential.interactive=never does, gets the clone
// through a server that asks for a password (clone.md's prompt matrix).
func TestCloneCredentialHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the helper is a shell function")
	}
	hs := serveRepo(t, "u", "p")
	bin := t.TempDir()
	writeFile(t, bin, "gitconfig", "[credential]\n\thelper = \"!f() { echo username=u; echo password=p; }; f\"\n")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(bin, "gitconfig"))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	if err := cloneIn(t, ctx, dir, hs.URL+"/r.git", "r", func(string, int) {}); err != nil {
		t.Fatalf("Clone with a helper that answers: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "r", "file.txt")); err != nil {
		t.Error(err)
	}
}
