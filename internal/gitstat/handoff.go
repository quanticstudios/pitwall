package gitstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/childproc"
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

// Handoff is the git half of a chat that moves to another machine
// (threads PG-13): the commits its folder has over Base, as a git bundle,
// and what is not committed, as a binary patch against Head. Ignored
// files stay behind.
type Handoff struct {
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head"`
	Base   string `json:"base,omitempty"`
	Bundle []byte `json:"bundle,omitempty"`
	Patch  []byte `json:"patch,omitempty"`
}

// ErrHandoffSize means the bundle and patch together pass the limit.
var ErrHandoffSize = errors.New("the commits and changes are over the handoff limit")

// ExportHandoff reads dir's Handoff: its commits since the merge base with
// its upstream, else its default branch, and its tracked and untracked
// changes. Bundle and Patch together stay under limit bytes.
func ExportHandoff(ctx context.Context, dir string, limit int) (Handoff, error) {
	var h Handoff
	r := newRunner(ctx, dir)
	head, err := r.git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return h, err
	}
	h.Head = strings.TrimSpace(head)
	if b, err := r.git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		h.Branch = strings.TrimSpace(b)
	}
	base, err := r.git(ctx, dir, "rev-parse", "--verify", "--quiet", "@{upstream}")
	if err != nil {
		base, err = defaultRefWith(ctx, r, dir)
		if err != nil {
			return h, err
		}
	}
	if base = strings.TrimSpace(base); base != "" {
		if mb, err := r.git(ctx, dir, "merge-base", h.Head, base); err == nil {
			h.Base = strings.TrimSpace(mb)
		}
	}
	room := &capped{limit: limit}
	if h.Head != h.Base {
		args := []string{"bundle", "create", "--quiet", "-", "HEAD"}
		if h.Base != "" {
			args = append(args, "^"+h.Base)
		}
		if err := r.stream(ctx, dir, nil, room, args...); err != nil {
			return h, err
		}
		h.Bundle = bytes.Clone(room.Bytes())
		room.Reset()
		room.limit -= len(h.Bundle)
	}
	// A copy of the index takes the untracked files too, so one diff
	// against HEAD holds every change, deletions and binaries included.
	// The guard turns a repo's own clean filter off, so staging with one
	// set would put the plain text of a file it encrypts in the patch.
	if err := refuseRepoFilter(ctx, dir); err != nil {
		return h, err
	}
	top, err := r.git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return h, err
	}
	dir = strings.TrimSpace(top)
	idx, err := r.git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return h, err
	}
	tmp, err := os.CreateTemp("", "pitwall-handoff-index-")
	if err != nil {
		return h, err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if data, err := os.ReadFile(strings.TrimSpace(idx)); err == nil {
		if err := os.WriteFile(tmp.Name(), data, 0o600); err != nil {
			return h, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return h, err
	} else {
		os.Remove(tmp.Name()) // git makes a new index
	}
	env := []string{"GIT_INDEX_FILE=" + tmp.Name()}
	if err := unflagWith(ctx, r, dir, env); err != nil {
		return h, err
	}
	if err := addAllWith(ctx, r, dir, env); err != nil {
		return h, err
	}
	if err := r.stream(ctx, dir, env, room, "diff", "--cached", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--no-color", h.Head, "--"); err != nil {
		return h, err
	}
	h.Patch = room.Bytes()
	return h, nil
}

// ApplyHandoff puts h's commits into the repo at root and applies its
// patch in the worktree at path, which add makes from a commit. A patch
// that does not apply leaves the worktree, whose path comes back with the
// error.
func ApplyHandoff(ctx context.Context, root string, h Handoff, add func(head string) (path string, err error)) (string, error) {
	if !isCommitID(h.Head) || h.Base != "" && !isCommitID(h.Base) {
		return "", fmt.Errorf("head and base must be full commit ids")
	}
	if len(h.Bundle) > 0 {
		f, err := os.CreateTemp("", "pitwall-handoff-*.bundle")
		if err != nil {
			return "", err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(h.Bundle)
		if err := errors.Join(err, f.Close()); err != nil {
			return "", err
		}
		ref := "refs/pitwall/handoff/" + h.Head
		if _, err := git(ctx, root, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", f.Name(), "+HEAD:"+ref); err != nil {
			return "", fmt.Errorf("the commits do not apply here; fetch the base branch first: %w", err)
		}
		defer git(context.WithoutCancel(ctx), root, "update-ref", "-d", ref)
	}
	if out, err := git(ctx, root, "rev-parse", "--verify", "--quiet", h.Head+"^{commit}"); err != nil || strings.TrimSpace(out) != h.Head {
		return "", fmt.Errorf("commit %s is not in this repository", h.Head)
	}
	path, err := add(h.Head)
	if err != nil {
		return "", err
	}
	if len(h.Patch) > 0 {
		if _, err := gitWith(ctx, path, nil, string(h.Patch), "apply", "--binary", "--whitespace=nowarn", "-"); err != nil {
			return path, fmt.Errorf("the uncommitted changes do not apply: %w", err)
		}
	}
	return path, nil
}

func isCommitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

// capped is a buffer that refuses to grow past limit.
type capped struct {
	bytes.Buffer
	limit int
	full  bool
}

func (b *capped) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		b.full = true
		return 0, ErrHandoffSize
	}
	return b.Buffer.Write(p)
}

// stream runs git with args and env added, its stdout into out. r comes
// from newRunner.
func (r runner) stream(ctx context.Context, dir string, env []string, out *capped, args ...string) error {
	cmd := commandWithEnv(ctx, dir, append(slices.Clone(r.env), env...), r.err, args...)
	childproc.Bound(cmd)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	err := cmd.Run()
	if out.full {
		return ErrHandoffSize
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return err
}
