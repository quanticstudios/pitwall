// Package teardown runs the command that stops a worktree's services before removal.
package teardown

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/nowindow"
)

// Timeout is the maximum time a teardown command may run.
const Timeout = 2 * time.Minute

var errTimeout = errors.New("2 minute teardown limit reached")

// Run returns a notice with the command and its output tail. A repo command
// needs approval of its exact text. Skipping it still allows removal.
func Run(ctx context.Context, path string, s config.WorktreeSettings, ports model.PortBlock, approved string) (string, error) {
	if s.TeardownProblem != "" {
		return record(fmt.Sprintf("Teardown skipped for %s: cannot resolve %s: %s", path, config.WorktreeFile, s.TeardownProblem)), nil
	}
	if s.Teardown == "" {
		return "", nil
	}
	if s.TeardownFromRepo && approved != s.Teardown {
		return record(fmt.Sprintf("Teardown skipped for %s: %s needs approval each time. Would run: %q", path, config.WorktreeFile, s.Teardown)), nil
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return record(fmt.Sprintf("Teardown skipped for %s: folder is gone. Would run: %q", path, s.Teardown)), nil
	}
	out := &tail{}
	err := run(ctx, path, s.Teardown, ports, Timeout, errTimeout, out)
	notice := fmt.Sprintf("Teardown for %s: %q", path, s.Teardown)
	if len(out.data) > 0 {
		notice += fmt.Sprintf("\nOutput tail: %q", strings.TrimSpace(string(out.data)))
	}
	if err != nil {
		notice = record(notice + "\nTeardown failed: " + err.Error())
		return notice, fmt.Errorf("teardown failed; worktree kept: %s: %w\n%s", filepath.Base(path), err, notice)
	}
	return record(notice), nil
}

// SetupTimeout is the maximum time a worktree setup command may run.
const SetupTimeout = 15 * time.Minute

var errSetupTimeout = errors.New("15 minute setup limit reached")

// Setup runs a worktree's setup command in path with its port
// environment, as Run runs teardown, and returns the tail of its output.
// progress, when set, gets the tail as it grows, at most every 250 ms.
// Approving a repo's command is the caller's.
func Setup(ctx context.Context, path, command string, ports model.PortBlock, progress func(tail string)) (string, error) {
	out := &tail{progress: progress}
	err := run(ctx, path, command, ports, SetupTimeout, errSetupTimeout, out)
	return strings.TrimSpace(string(out.data)), err
}

// run runs command with sh in path, with ports' environment in place of
// the daemon's, until it exits, ctx ends or limit passes; out gets what it
// prints.
func run(ctx context.Context, path, command string, ports model.PortBlock, limit time.Duration, limitErr error, out *tail) error {
	ctx, cancel := context.WithTimeoutCause(ctx, limit, limitErr)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = path
	cmd.Env = append(minimalEnv(os.Environ()), ports.Env()...)
	nowindow.Set(cmd)
	childproc.Bound(cmd)
	treeKill(cmd)
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	if err != nil && cmd.Process != nil {
		_ = cmd.Cancel() // a failed command's children must not outlive it
	}
	if ctx.Err() != nil {
		err = ctx.Err()
		if errors.Is(context.Cause(ctx), limitErr) {
			err = fmt.Errorf("%w: %w", limitErr, err)
		}
	}
	return err
}

// keptEnv are the variables setup and teardown keep from the daemon's
// environment: what a shell and a toolchain need to start. Tokens and
// keys the daemon was started with stay out of code a branch can change.
var keptEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TERM", "TMPDIR",
	"XDG_RUNTIME_DIR", "SYSTEMROOT", "COMSPEC", "PATHEXT", "WINDIR", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP"}

// minimalEnv is env with only keptEnv's variables.
func minimalEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return !slices.Contains(keptEnv, strings.ToUpper(key))
	})
}

// tail keeps the last 8 KiB written. exec writes from one goroutine.
type tail struct {
	data     []byte
	progress func(string)
	sent     time.Time
}

func (t *tail) Write(p []byte) (int, error) {
	defer t.report()
	const limit = 8192
	n := len(p)
	if len(p) >= limit {
		t.data = append(t.data[:0], p[len(p)-limit:]...)
	} else {
		t.data = append(t.data[max(0, len(t.data)+len(p)-limit):], p...)
	}
	return n, nil
}

func (t *tail) report() {
	if t.progress == nil || time.Since(t.sent) < 250*time.Millisecond {
		return
	}
	t.sent = time.Now()
	t.progress(string(t.data))
}

// record keeps the full command and tail readable when the GUI notice wraps.
func record(notice string) string {
	path := filepath.Join(config.StateDir(), "teardown.log")
	f, err := logs.OpenFile(path, 1<<20)
	if err == nil {
		_, err = fmt.Fprintf(f, "%s\n%s\n\n", time.Now().Format(time.RFC3339), notice)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		return notice + "\nCannot write teardown log: " + err.Error()
	}
	return "Teardown log: " + path + "\n" + notice
}
