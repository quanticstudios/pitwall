package gitstat

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CommitSummary is one entry in the history reachable from HEAD.
type CommitSummary struct {
	SHA        string    `json:"sha"`
	ShortSHA   string    `json:"shortSha"`
	Subject    string    `json:"subject"`
	AuthoredAt time.Time `json:"authoredAt"`
	Relative   string    `json:"relative"`
}

// GitCommits reads the newest limit entries in worktree's history and reports
// whether more are available.
func GitCommits(ctx context.Context, dir string, limit int) ([]CommitSummary, bool, error) {
	root, ok := RepoRoot(ctx, dir)
	if !ok {
		return nil, false, notRepo(ctx, dir)
	}
	r := newRunner(ctx, root)
	head, err := headWith(ctx, r, root)
	if err != nil {
		if exitCode(err) == 128 {
			// An unborn branch has no history.
			if _, symErr := r.git(ctx, root, "symbolic-ref", "-q", "HEAD"); symErr == nil {
				return []CommitSummary{}, false, nil
			}
		}
		return nil, false, err
	}
	out, err := boundedGit(ctx, r, root, maxDiffOutput, "log", "-z", "--no-notes", "--no-show-signature",
		"--format=%H%x00%h%x00%at%x00%ar%x00%s", "--max-count="+strconv.Itoa(limit+1), head, "--")
	if err != nil {
		return nil, false, err
	}
	records := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(records)%5 != 0 {
		return nil, false, fmt.Errorf("unexpected git log output")
	}
	commits := make([]CommitSummary, 0, min(len(records)/5, limit))
	for i := 0; i < len(records) && len(commits) < limit; i += 5 {
		stamp, err := strconv.ParseInt(records[i+2], 10, 64)
		if err != nil {
			return nil, false, err
		}
		commits = append(commits, CommitSummary{SHA: records[i], ShortSHA: records[i+1],
			AuthoredAt: time.Unix(stamp, 0).UTC(), Relative: records[i+3], Subject: records[i+4]})
	}
	return commits, len(records)/5 > limit, nil
}
