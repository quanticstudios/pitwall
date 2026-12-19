package gitstat

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrRefMoved is a compare-and-swap that found its ref at another commit
// than the one the client saw: nothing changed.
var ErrRefMoved = errors.New("the branch moved since you looked: nothing was deleted, look again")

// DeleteRefIf deletes ref in the repository at dir only while it is at
// expected, which git checks under the ref's lock (B5). A symbolic ref is
// deleted itself, never the branch it names.
func DeleteRefIf(ctx context.Context, dir, ref, expected string) error {
	if expected == "" || !strings.HasPrefix(ref, "refs/") {
		return fmt.Errorf("delete %q needs a full ref and the commit it is at", ref)
	}
	root, err := root(ctx, dir, false)
	if err != nil {
		return err
	}
	r := newRunner(ctx, root)
	if _, err := r.write(ctx, root, "", "update-ref", "--no-deref", "-d", ref, expected); err != nil {
		// why: git says why in words only; a ref at another commit is the stale case.
		if now, rerr := r.git(ctx, root, "rev-parse", "--verify", "--quiet", ref); rerr == nil && strings.TrimSpace(now) != expected {
			return ErrRefMoved
		}
		return err
	}
	return nil
}

// DeleteRemoteBranchIf deletes branch at url only while it is at
// expected: a push with a lease, its options before the URL, which the
// remote checks (B5). It runs through the guard's runner, like Push.
func DeleteRemoteBranchIf(ctx context.Context, dir, url, branch, expected string) error {
	if expected == "" || branch == "" || strings.HasPrefix(branch, "-") || strings.HasPrefix(url, "-") {
		return fmt.Errorf("delete %q at %q needs a branch, a URL and the commit it is at", branch, RedactURL(url))
	}
	root, err := root(ctx, dir, false)
	if err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	r := newRunner(ctx, root)
	out, err := r.write(ctx, root, "", "push", "--porcelain", "--force-with-lease="+ref+":"+expected, "--", url, ":"+ref)
	// why: the porcelain line "!\t(delete):<ref>\t[rejected] (stale info)" is the stale case; the exit code mixes it with every other failure.
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.Split(line, "\t"); len(f) == 3 && f[0] == "!" && strings.HasSuffix(f[1], ":"+ref) && strings.Contains(f[2], "stale info") {
			return ErrRefMoved
		}
	}
	return err
}
