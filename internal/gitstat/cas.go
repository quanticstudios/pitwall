package gitstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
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
	ls.Stdout = &now
	lerr := ls.Run()
	if stopped(lerr) {
		return RemoteDeletion{}, lerr
	}
	stop = errors.Join(stop, tripped(lerr))
	switch at, _, _ := strings.Cut(strings.TrimSpace(now.String()), "\t"); {
	case exitCode(lerr) == 2:
		return RemoteDeletion{Deleted: true}, stop // gone: deleted first by someone else, or this push's answer was lost
	case lerr != nil:
		return RemoteDeletion{Unknown: words}, stop
	case at == expected:
		return RemoteDeletion{Kept: words}, stop
	default:
		return RemoteDeletion{Kept: "moved"}, stop
	}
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
