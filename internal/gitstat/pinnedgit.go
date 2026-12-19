package gitstat

import (
	"context"
	"errors"
	"os"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// PinnedGit is pinned.Git with every setting of the runner (B3): first
// WithCheck's deny check on args and r.Check, then Env read from r's
// pinned folders (hooks off, no fsmonitor, no prompt, B7's program keys),
// the runner's flags (guardArgs), and B7's tripwire for a git that
// reaches a remote.
func PinnedGit(ctx context.Context, root *os.Root, r pinned.Repo, args ...string) *pinned.Cmd {
	err := allowed(ctx, args)
	if err == nil {
		err = r.Check(root)
	}
	var env []string
	var config []configEntry
	pin := r.GitEnv(nil)
	if err == nil {
		env, config, err = envConfigFor(ctx, r.Path, nil, pin)
	}
	if err != nil {
		cmd := pinned.Git(ctx, root, r, nil, args...) // why: pinned.Git refuses a nil environment, so the refusal carries err.
		cmd.Err = err
		return cmd
	}
	cmd := pinned.Git(ctx, root, r, append(env, quiet...), guardArgs(args)...)
	if reachesRemote(args) {
		run := runner{programs: repoPrograms(config), pin: pin}
		cmd.AfterWait(func(err error) error {
			if pinnedConflict(err) {
				return err // the git folder moved: a rescan would read the other one
			}
			return errors.Join(run.tripwire(ctx, r.Path), err)
		})
	}
	return cmd
}

// pinnedConflict reports whether err is pinned.Git's check after the run.
func pinnedConflict(err error) bool {
	var e *pinned.Error
	return errors.As(err, &e) && e.Code() == "conflict"
}
