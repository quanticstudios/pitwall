package gitstat

import (
	"context"
	"fmt"
	"strings"
)

// maxCommits is how many commits BranchCommits lists.
const maxCommits = 200

// BranchCommits is worktree's commits since its merge base with base, the
// default branch when base is "", newest first, at most maxCommits, with
// their SHA, short SHA and subject. It follows first parents only, so a
// side branch merged in shows as its merge commit.
func BranchCommits(ctx context.Context, worktree, base string) ([]CommitSummary, error) {
	base, err := baseRef(ctx, worktree, base)
	if err != nil || base == "" {
		return nil, err
	}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return nil, notRepo(ctx, worktree)
	}
	mb, err := mergeBase(ctx, root, base)
	if err != nil {
		return nil, err
	}
	out, err := git(ctx, root, "log", "--no-color", "--first-parent", fmt.Sprintf("--max-count=%d", maxCommits), "--format=%H%x00%h%x00%s", mb+"..HEAD", "--")
	if err != nil {
		return nil, err
	}
	var cs []CommitSummary
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.SplitN(line, "\x00", 3); len(f) == 3 {
			cs = append(cs, CommitSummary{SHA: f[0], ShortSHA: f[1], Subject: f[2]})
		}
	}
	return cs, nil
}

// CommitDiff is commit rev's change from its first parent, a root
// commit's from nothing, in Diff's format.
func CommitDiff(ctx context.Context, worktree, rev string) (Patch, error) {
	var p Patch
	if rev == "" || strings.HasPrefix(rev, "-") {
		return p, fmt.Errorf("no commit %q", rev)
	}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return p, notRepo(ctx, worktree)
	}
	out, err := git(ctx, root, "-c", "core.quotePath=true", "show", "--format=", "--no-color", "--no-ext-diff", "--no-textconv",
		"--diff-merges=first-parent", "--src-prefix=a/", "--dst-prefix=b/", "-M", fmt.Sprintf("--unified=%d", fullContext), rev, "--")
	p.Root, p.Diff = root, []byte(out)
	return p, err
}
