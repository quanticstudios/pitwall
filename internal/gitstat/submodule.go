package gitstat

import (
	"context"
	"strings"
)

// InitSubmodules checks out the submodules of a new worktree, with
// --recursive for their own. Command's guard covers every git it starts.
func InitSubmodules(ctx context.Context, dir string, recursive bool) error {
	// --checkout overrides a submodule.<name>.update command in the repo's config.
	args := []string{"submodule", "update", "--init", "--checkout"}
	if recursive {
		args = append(args, "--recursive")
	}
	_, err := git(ctx, dir, args...)
	return err
}

func isCommitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}
