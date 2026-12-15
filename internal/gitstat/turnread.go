package gitstat

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
)

// CheckpointBounds returns retained checkpoint commits and their turn ends
// for one tab. A missing end is possible for older or interrupted turns.
func CheckpointBounds(ctx context.Context, worktree, ws string) (map[string]string, error) {
	prefix, err := turnsRef(ws)
	if err != nil {
		return nil, err
	}
	r := newRunner(ctx, worktree)
	out, err := r.git(ctx, worktree, "for-each-ref", "--format=%(refname) %(objectname)", prefix)
	if err != nil {
		return nil, err
	}
	ends := make(map[int]string)
	starts := make(map[int]string)
	latest, legacyEnd := 0, ""
	for line := range strings.SplitSeq(out, "\n") {
		ref, rev, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		name := strings.TrimPrefix(ref, prefix)
		if name == "end" {
			legacyEnd = rev
			continue
		}
		number, end := strings.CutSuffix(name, "-end")
		n, err := strconv.Atoi(number)
		if err != nil || n < 1 {
			continue
		}
		if end {
			ends[n] = rev
		} else {
			starts[n] = rev
			latest = max(latest, n)
		}
	}
	if ends[latest] == "" {
		ends[latest] = legacyEnd
	}
	bounds := make(map[string]string, len(starts))
	for n, rev := range starts {
		bounds[rev] = ends[n]
	}
	return bounds, nil
}

// ReadCheckpointDiff returns a bounded patch and its metadata. Empty
// endpoints mean the current files, including untracked files.
func ReadCheckpointDiff(ctx context.Context, worktree, a, b string, opts DiffOptions) (string, []DiffFile, error) {
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return "", nil, notRepo(ctx, worktree)
	}
	r := newRunner(ctx, root)
	if a == "" || b == "" {
		if err := refuseRepoFilter(ctx, root); err != nil {
			return "", nil, err
		}
		now, err := snapshotWith(ctx, r, root)
		if err != nil {
			return "", nil, err
		}
		a, b = cmp.Or(a, now), cmp.Or(b, now)
	}
	for _, rev := range []string{a, b} {
		if !fullGitOID(rev) {
			return "", nil, fmt.Errorf("invalid checkpoint object id")
		}
	}
	command := []string{"diff-tree", "-r"}
	patch, _, err := readComparison(ctx, r, root, opts, false, command, a, b)
	if err != nil {
		return "", nil, err
	}
	_, files, err := readComparison(ctx, r, root, opts, true, command, a, b)
	return patch, files, err
}

func fullGitOID(rev string) bool {
	return (len(rev) == 40 || len(rev) == 64) && strings.Trim(rev, "0123456789abcdefABCDEF") == ""
}
