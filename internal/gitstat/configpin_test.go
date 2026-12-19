package gitstat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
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

// TestGitConfigTripwire: a credential.<url>.helper, which no fixed name
// resets, added while a push runs makes the push answer ErrConfigChanged.
// It detects; it does not prevent.
func TestGitConfigTripwire(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	ctx := context.Background()
	r := newRunner(ctx, root)
	mustPlain(t, root, "config", "credential.https://example.invalid.helper", p.script("repo"))
	_, err := r.write(ctx, root, "", "push", "--", "https://example.invalid/x.git", "HEAD:refs/heads/x")
	if !errors.Is(err, ErrConfigChanged) {
		t.Fatalf("push = %v, want ErrConfigChanged", err)
	}
	// A read that reaches no remote has no tripwire.
	if _, err := r.git(ctx, root, "rev-parse", "HEAD"); err != nil {
		t.Fatalf("rev-parse = %v", err)
	}
}
