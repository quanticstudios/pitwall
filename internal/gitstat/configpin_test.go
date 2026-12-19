package gitstat

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// pinRepo is a repo, with a commit, whose config gets keys after the
// runner's scan; the person's global config names probe-global for them.
func pinRepo(t *testing.T, p *probes, global string) string {
	t.Helper()
	isolate(t, p.dir, global)
	root := filepath.Join(p.dir, "repo")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	mustPlain(t, root, "init", "-q")
	mustPlain(t, root, "commit", "-q", "--allow-empty", "-m", "first")
	return root
}

// TestGitConfigFixedKeys: a program-valued key with a fixed name that the
// repo sets after the runner read its config, as an agent could between
// the scan and git's own read, does not run: every run sets those keys on
// the command line from the person's config.
func TestGitConfigFixedKeys(t *testing.T) {
	p := newProbes(t)
	global := p.script("global")
	root := pinRepo(t, p, "[core]\n\tsshCommand = "+global+"\n")
	ctx := context.Background()
	r := newRunner(ctx, root)
	for _, key := range []string{"core.sshCommand", "core.askPass", "core.gitProxy", "core.alternateRefsCommand", "gpg.program", "gpg.ssh.program", "gpg.x509.program", "gpg.ssh.defaultKeyCommand"} {
		mustPlain(t, root, "config", key, p.script("repo"))
	}
	r.gitWith(ctx, root, quiet, "", "ls-remote", "--", "ssh://git@example.invalid/x.git")
	if ran := p.ran(); !slices.Equal(ran, []string{"global"}) {
		t.Fatalf("ran %v, want only the person's ssh command", ran)
	}
	for key, want := range map[string]string{"core.sshcommand": global, "core.askpass": "", "gpg.program": "gpg", "gpg.ssh.program": "ssh-keygen"} {
		if got, err := r.git(ctx, root, "config", "--get", key); err != nil || got != want+"\n" {
			t.Errorf("%s = %q, %v, want %q", key, got, err, want)
		}
	}
}

// TestGitProxyFirstMatch: with a gitProxy of the person's for one host,
// one the repo adds for another host does not run: git takes the first
// match, so the repo's runs unless the variable switches them all off.
func TestGitProxyFirstMatch(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "[core]\n\tgitProxy = "+p.script("global")+" for only.invalid\n")
	ctx := context.Background()
	r := newRunner(ctx, root)
	mustPlain(t, root, "config", "--add", "core.gitProxy", p.script("repo")+" for example.invalid")
	r.gitWith(ctx, root, quiet, "", "ls-remote", "--", "git://example.invalid/x.git")
	if ran := p.ran(); slices.Contains(ran, "repo") {
		t.Fatalf("ran %v: the repo's proxy ran", ran)
	}
}

// TestGitProxyPersonal: the person's own core.gitProxy for every host
// still runs, from their global config; one the repo adds does not.
func TestGitProxyPersonal(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "[core]\n\tgitProxy = "+p.script("global")+"\n")
	ctx := context.Background()
	r := newRunner(ctx, root)
	mustPlain(t, root, "config", "--add", "core.gitProxy", p.script("repo")+" for example.invalid")
	r.gitWith(ctx, root, quiet, "", "ls-remote", "--", "git://example.invalid/x.git")
	if ran := p.ran(); !slices.Equal(ran, []string{"global"}) {
		t.Fatalf("ran %v, want only the person's proxy", ran)
	}
}

// TestGitCredentialHelperReset: a credential helper the repo adds after
// the scan does not run; the person's does.
func TestGitCredentialHelperReset(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "[credential]\n\thelper = "+p.script("global")+"\n")
	ctx := context.Background()
	r := newRunner(ctx, root)
	mustPlain(t, root, "config", "--add", "credential.helper", p.script("repo"))
	r.gitWith(ctx, root, quiet, "protocol=https\nhost=example.invalid\n\n", "credential", "fill")
	if ran := p.ran(); !slices.Equal(ran, []string{"global"}) {
		t.Fatalf("ran %v, want only the person's helper", ran)
	}
}

// receivePack is a git-receive-pack that first runs edit, a shell line,
// as an agent writing .git/config while a push runs would: the push
// itself succeeds.
func receivePack(t *testing.T, p *probes, edit string) string {
	t.Helper()
	path := filepath.Join(p.dir, "receive-pack")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+edit+"\nexec git-receive-pack \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// captureLog sends the log package's output to a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// TestGitConfigTripwire: a key that names a program, added to the repo's
// config while an otherwise successful push runs, makes the push answer
// ErrConfigChanged and is logged: credential.<url>.helper, which no fixed
// name resets, and core.fsmonitor, which the command line overrides. It
// holds for a runner from newRunner and for the package's plain gitWith,
// whose zero runner the pull request fetch uses. It detects; it does not
// prevent.
func TestGitConfigTripwire(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	remote := filepath.Join(p.dir, "remote.git")
	mustPlain(t, p.dir, "init", "-q", "--bare", remote)
	cfg := filepath.Join(root, ".git", "config")
	ctx := context.Background()
	for i, c := range []struct {
		key  string
		push func(args ...string) error
	}{
		{"credential.https://example.invalid.helper", func(args ...string) error { _, err := newRunner(ctx, root).write(ctx, root, "", args...); return err }},
		{"core.fsmonitor", func(args ...string) error { _, err := gitWith(ctx, root, quiet, "", args...); return err }},
	} {
		logged := captureLog(t)
		rp := receivePack(t, p, "git config -f '"+cfg+"' "+c.key+" "+p.script("repo"))
		err := c.push("push", "--receive-pack="+rp, "--", remote, "HEAD:refs/heads/x"+strconv.Itoa(i))
		if !errors.Is(err, ErrConfigChanged) {
			t.Fatalf("push while %s was added = %v, want ErrConfigChanged", c.key, err)
		}
		if out := plainOut(t, remote, "rev-parse", "refs/heads/x"+strconv.Itoa(i)); out == "" {
			t.Fatalf("the push of %s did not land", c.key)
		}
		if !strings.Contains(logged.String(), strings.ToLower(c.key)) {
			t.Fatalf("the tripwire did not log %s: %q", c.key, logged.String())
		}
		mustPlain(t, root, "config", "--unset", c.key)
	}
	// A read that reaches no remote has no tripwire.
	if _, err := newRunner(ctx, root).git(ctx, root, "rev-parse", "HEAD"); err != nil {
		t.Fatalf("rev-parse = %v", err)
	}
}

// TestGitConfigTripwireUnread: a config the rescan cannot read is not
// taken for clean: the push answers ErrConfigUnread. The rescan reads a
// conditional include whatever its condition, so one that never holds,
// of a file git cannot parse, fails the rescan alone.
func TestGitConfigTripwireUnread(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	remote := filepath.Join(p.dir, "remote.git")
	mustPlain(t, p.dir, "init", "-q", "--bare", remote)
	bad := filepath.Join(p.dir, "bad.config")
	if err := os.WriteFile(bad, []byte("[[[\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rp := receivePack(t, p, "git config -f '"+filepath.Join(root, ".git", "config")+"' includeIf.onbranch:no-such-branch.path '"+bad+"'")
	ctx := context.Background()
	_, err := newRunner(ctx, root).write(ctx, root, "", "push", "--receive-pack="+rp, "--", remote, "HEAD:refs/heads/x")
	if !errors.Is(err, ErrConfigUnread) {
		t.Fatalf("push = %v, want ErrConfigUnread", err)
	}
}

// TestGitConfigTripwireDeadline: the rescan after a push keeps the
// request's context, so a config read that blocks (an include of a FIFO
// an agent planted) ends with the request instead of holding it.
func TestGitConfigTripwireDeadline(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	remote := filepath.Join(p.dir, "remote.git")
	mustPlain(t, p.dir, "init", "-q", "--bare", remote)
	fifo := filepath.Join(p.dir, "fifo")
	if err := mkfifo(fifo); err != nil {
		t.Skipf("no FIFOs here: %v", err)
	}
	rp := receivePack(t, p, "git config -f '"+filepath.Join(root, ".git", "config")+"' include.path '"+fifo+"'")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := newRunner(ctx, root).write(ctx, root, "", "push", "--receive-pack="+rp, "--", remote, "HEAD:refs/heads/x")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a push whose rescan never finished answered ok")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the rescan held the push past its context")
	}
}

// plainOut is git args' stdout in dir, "" if it failed.
func plainOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
