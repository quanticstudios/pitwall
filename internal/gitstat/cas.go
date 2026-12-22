package gitstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// ErrRefMoved is a compare-and-swap that found its ref at another commit
// than the one the client saw: nothing changed.
var ErrRefMoved = errors.New("the branch moved since you looked: nothing was deleted, look again")

// DeleteRefIf deletes ref in the repo r, whose top root holds (B3), only
// while it is at expected, which git checks under the ref's lock (B5). It
// runs through PinnedGit, so a repo replaced at its path or a planted .git
// is refused before git runs. A symbolic ref is deleted itself, never the
// branch it names.
func DeleteRefIf(ctx context.Context, root *os.Root, r pinned.Repo, ref, expected string) error {
	if expected == "" || !strings.HasPrefix(ref, "refs/") {
		return fmt.Errorf("delete %q needs a full ref and the commit it is at", ref)
	}
	var stderr bytes.Buffer
	cmd := PinnedGit(ctx, root, r, "update-ref", "--no-deref", "-d", ref, expected)
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil || exitCode(err) < 0 {
		return err // done, or git did not run: a refusal, a cancel
	}
	// why: git says why in words only; a ref at another commit is the stale case.
	now, rerr := PinnedGit(ctx, root, r, "rev-parse", "--verify", "--quiet", ref).Output()
	if rerr == nil && strings.TrimSpace(string(now)) != expected {
		return ErrRefMoved
	}
	return fmt.Errorf("git update-ref -d %s: %s: %w", ref, strings.TrimSpace(stderr.String()), err)
}

// RemoteDeletion is what DeleteRemoteBranchIf found, exactly one field
// set (deleteBranch.md, step 7 and its result model).
type RemoteDeletion struct {
	Deleted bool   // the remote has no such branch now
	Kept    string // the branch is on the remote: "moved", or git's words
	Unknown string // pitwall cannot say: git's words
}

// DeleteRemoteBranchIf deletes branch at url only while it is at
// expected: a push with a lease, its options before the URL, which the
// remote checks under its ref lock (B5), through PinnedGit in the repo r
// whose top root holds. The outcome is the porcelain status flag for the
// ref, never git's text, which can be translated: "-" is Deleted. Any
// other answer, a push that failed with no line for the ref included, is
// decided by what git ls-remote says the remote holds now.
//
// A non-nil error is a request pitwall stopped: an invalid name, a check
// that refused before the push, or B7's tripwire after it (then the
// deletion may also be set).
func DeleteRemoteBranchIf(ctx context.Context, root *os.Root, r pinned.Repo, url, branch, expected string) (RemoteDeletion, error) {
	if expected == "" || branch == "" || strings.HasPrefix(branch, "-") || strings.HasPrefix(url, "-") {
		return RemoteDeletion{}, fmt.Errorf("delete %q at %q needs a branch, a URL and the commit it is at", branch, RedactURL(url))
	}
	ref := "refs/heads/" + branch
	var out, stderr bytes.Buffer
	cmd := PinnedGit(ctx, root, r, "push", "--porcelain", "--force-with-lease="+ref+":"+expected, "--", url, ":"+ref)
	remoteEnv(cmd, url)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if stopped(err) {
		return RemoteDeletion{}, err
	}
	stop := tripped(err)
	if porcelainFlag(out.String(), ref) == "-" {
		return RemoteDeletion{Deleted: true}, stop
	}
	words := RedactURL(strings.TrimSpace(stderr.String() + "\n" + out.String()))
	var now bytes.Buffer
	ls := PinnedGit(ctx, root, r, "ls-remote", "--exit-code", "--", url, ref)
	remoteEnv(ls, url)
	ls.Stdout = &now
	lerr := ls.Run()
	if stopped(lerr) {
		return RemoteDeletion{}, lerr
	}
	stop = errors.Join(stop, tripped(lerr))
	switch at := refAt(now.String(), ref); {
	case exitCode(lerr) == 2, lerr == nil && at == "":
		return RemoteDeletion{Deleted: true}, stop // gone: deleted first by someone else, or this push's answer was lost
	case lerr != nil:
		return RemoteDeletion{Unknown: words}, stop
	case at == expected:
		return RemoteDeletion{Kept: words}, stop
	default:
		return RemoteDeletion{Kept: "moved"}, stop
	}
}

// refAt is the commit ls-remote's output has for exactly ref, "" for none:
// its pattern also matches the end of a longer ref, such as
// refs/heads/archive/refs/heads/fix for refs/heads/fix.
func refAt(out, ref string) string {
	for line := range strings.SplitSeq(out, "\n") {
		if at, name, _ := strings.Cut(line, "\t"); name == ref {
			return at
		}
	}
	return ""
}

// porcelainFlag is the status flag of push --porcelain's line for ref,
// "" when there is none. A line is flag, tab, from:to, tab, summary.
func porcelainFlag(out, ref string) string {
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.Split(line, "\t"); len(f) == 3 && len(f[0]) == 1 && strings.HasSuffix(f[1], ":"+ref) {
			return f[0]
		}
	}
	return ""
}

// stopped reports whether git did not run for err: a refusal before it,
// or a cancel.
func stopped(err error) bool {
	return err != nil && exitCode(err) < 0 && tripped(err) == nil
}

// tripped is B7's tripwire in err, nil for none.
func tripped(err error) error {
	switch {
	case errors.Is(err, ErrConfigChanged):
		return ErrConfigChanged
	case errors.Is(err, ErrConfigUnread):
		return ErrConfigUnread
	}
	return nil
}

// PushURLFor is the push URL of the remote of the repo r, whose top root
// holds, that pushes to the GitHub repository repo (owner/name), as git
// rewrites it. An error says why there is none: no remote pushes there,
// or the one that does also pushes elsewhere (deleteBranch.md, step 3).
func PushURLFor(ctx context.Context, root *os.Root, r pinned.Repo, repo string) (string, error) {
	out, err := PinnedGit(ctx, root, r, "remote").Output()
	if err != nil {
		return "", err
	}
	for name := range strings.FieldsSeq(string(out)) {
		urls, err := PinnedGit(ctx, root, r, "remote", "get-url", "--push", "--all", "--", name).Output()
		if err != nil {
			continue
		}
		list := strings.Split(strings.TrimSpace(string(urls)), "\n")
		if !slices.ContainsFunc(list, func(u string) bool { return isGitHubRepo(u, repo) }) {
			continue
		}
		if len(list) != 1 {
			return "", fmt.Errorf("no single push URL: remote %s pushes to %d URLs", name, len(list))
		}
		return list[0], nil
	}
	return "", fmt.Errorf("no single push URL: no remote pushes to github.com/%s", repo)
}

// isGitHubRepo reports whether the remote URL u is github.com's repo. An
// ssh alias host such as github.com-work counts only over ssh and as one
// label, which no public DNS name is: the person's ssh config maps it.
func isGitHubRepo(u, repo string) bool {
	host, path, _ := strings.Cut(strings.TrimPrefix(canonicalRemote(u), "https://"), "/")
	alias, isAlias := strings.CutPrefix(host, "github.com-")
	return (host == "github.com" || isAlias && alias != "" && !strings.Contains(alias, ".") && transport(u) == "ssh") && strings.EqualFold(path, repo)
}

// LiveDefault is the branch HEAD names in the repository at url, as that
// repository answers now, asked from a scratch repo (inScratch).
func LiveDefault(ctx context.Context, url string) (string, error) {
	return inScratch(ctx, func(root *os.Root, r pinned.Repo) (string, error) {
		cmd := PinnedGit(ctx, root, r, "ls-remote", "--symref", "--", url, "HEAD")
		remoteEnv(cmd, url)
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return symrefHead(string(out))
	})
}

// RemoteHasBranch reports whether the repository at url has branch now,
// asked from a scratch repo (inScratch).
func RemoteHasBranch(ctx context.Context, url, branch string) (bool, error) {
	return inScratch(ctx, func(root *os.Root, r pinned.Repo) (bool, error) {
		ref := "refs/heads/" + branch
		cmd := PinnedGit(ctx, root, r, "ls-remote", "--exit-code", "--", url, ref)
		remoteEnv(cmd, url)
		out, err := cmd.Output()
		if exitCode(err) == 2 {
			return false, nil
		}
		return err == nil && refAt(string(out), ref) != "", err
	})
}

// OnBranchOf reports whether the checkout at dir is on branch and has a
// remote that fetches from or pushes to the GitHub repository repo
// (owner/name), its URLs as git rewrites them; false when git cannot say.
func OnBranchOf(ctx context.Context, dir, repo, branch string) bool {
	if dir == "" {
		return false
	}
	if head, err := git(ctx, dir, "symbolic-ref", "--quiet", "HEAD"); err != nil || strings.TrimSpace(head) != "refs/heads/"+branch {
		return false
	}
	out, err := git(ctx, dir, "remote", "-v") // why: get-url's view, with insteadOf and pushInsteadOf applied
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(out, "\n") {
		if _, u, ok := strings.Cut(line, "\t"); ok && isGitHubRepo(strings.TrimSuffix(strings.TrimSuffix(u, " (fetch)"), " (push)"), repo) {
			return true
		}
	}
	return false
}

// DeleteRemoteBranch is DeleteRemoteBranchIf run from a scratch repo
// (inScratch), for a url read from a tab's repo.
func DeleteRemoteBranch(ctx context.Context, url, branch, expected string) (RemoteDeletion, error) {
	return inScratch(ctx, func(root *os.Root, r pinned.Repo) (RemoteDeletion, error) {
		return DeleteRemoteBranchIf(ctx, root, r, url, branch, expected)
	})
}

// inScratch runs f in a new empty repo of the daemon's own, removed after,
// so no config of a tab's repo, which its agent can change at any moment
// (an insteadOf to another repository over the same transport, a pushurl,
// a credential.<url>.helper), applies to a git that reaches a remote: only
// the person's global and system config does. A push that deletes a
// branch under a lease needs no objects.
func inScratch[T any](ctx context.Context, f func(*os.Root, pinned.Repo) (T, error)) (T, error) {
	var zero T
	dir, err := os.MkdirTemp("", "pitwall-remote-")
	if err != nil {
		return zero, err
	}
	defer os.RemoveAll(dir)
	if _, err := git(ctx, dir, "init", "-q"); err != nil {
		return zero, err
	}
	r, err := pinned.Trust(dir)
	if err != nil {
		return zero, err
	}
	root, err := r.Open()
	if err != nil {
		return zero, err
	}
	defer root.Close()
	return f(root, r)
}

// remoteEnv lets cmd reach url over url's own transport only, so neither
// a pushInsteadOf nor an insteadOf the repo gains moves it to another,
// and keeps git's words English, so the ones a client is shown are stable.
func remoteEnv(cmd *pinned.Cmd, url string) {
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL="+transport(url), "LC_ALL=C", "LANGUAGE=")
}

// transport is the name GIT_ALLOW_PROTOCOL knows url's transport by, ""
// (allow none) for git's <transport>::<address>, such as ext::.
func transport(url string) string {
	if i := strings.Index(url, "::"); i >= 0 && !strings.ContainsAny(url[:i], "/[@") {
		return ""
	}
	if scheme, _, ok := strings.Cut(url, "://"); ok {
		if scheme == "git+ssh" || scheme == "ssh+git" {
			return "ssh"
		}
		return scheme
	}
	// why: git reads host:path as ssh when the part before the colon has no slash; a drive letter is one character.
	if host, _, ok := strings.Cut(url, ":"); ok && len(host) > 1 && !strings.ContainsAny(host, `/\`) {
		return "ssh"
	}
	return "file"
}
