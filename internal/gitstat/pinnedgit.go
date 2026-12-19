package gitstat

import (
	"context"
	"errors"
	"os"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// PinnedGit is pinned.Git with every setting of the runner (B3): Env for
// r.Path (hooks off, no fsmonitor, no prompt, B7's program keys),
// WithCheck's deny check on args, and B7's tripwire for a git that
// reaches a remote.
func PinnedGit(ctx context.Context, root *os.Root, r pinned.Repo, args ...string) *pinned.Cmd {
	env, config, err := envConfig(ctx, r.Path, nil)
	if err == nil {
		err = allowed(ctx, args)
	}
	if err != nil {
		// why: pinned.Git refuses a nil environment, so the refusal carries err.
		cmd := pinned.Git(ctx, root, r, nil, args...)
		cmd.Err = err
		return cmd
	}
	cmd := pinned.Git(ctx, root, r, append(env, quiet...), args...)
	if reachesRemote(args) {
		run := runner{programs: repoPrograms(config)}
		cmd.AfterWait(func(err error) error { return errors.Join(run.tripwire(ctx, r.Path), err) })
	}
	return cmd
}
