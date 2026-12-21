//go:build unix

package pinned

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"golang.org/x/sys/unix"
)

// ExecInArg is the first argument of the helper that starts Command's
// children: pitwall __exec-in <path> <args...>, with the folder as fd 3.
const ExecInArg = "__exec-in"

// nonblock opens a file without waiting on a FIFO's writer.
const nonblock = unix.O_NONBLOCK

// nofollow makes an open of a symlink fail.
const nofollow = unix.O_NOFOLLOW

// why: in init, so every binary that links pinned, its test binaries too,
// is the helper, and the helper runs before any other package's main.
func init() {
	if len(os.Args) > 2 && os.Args[1] == ExecInArg {
		execIn(os.Args[2], os.Args[2:])
	}
}

// execIn moves to the folder fd 3 holds, closes it and becomes path.
func execIn(path string, argv []string) {
	if err := unix.Fchdir(3); err != nil {
		fmt.Fprintln(os.Stderr, "pitwall __exec-in: fchdir:", err)
		os.Exit(127)
	}
	unix.Close(3)
	err := unix.Exec(path, argv, os.Environ())
	fmt.Fprintln(os.Stderr, "pitwall __exec-in:", err)
	os.Exit(127)
}

// Command returns name with args, to start in the folder dir holds,
// whatever its path leads to by then: the child is this binary's
// __exec-in helper with dir as fd 3, which calls fchdir(3), closes it and
// execs name. Its first folder only is pinned: see Git.
func Command(ctx context.Context, dir *os.File, name string, args ...string) *Cmd {
	self, err := os.Executable()
	if err != nil {
		return failed(err)
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return failed(err)
	}
	cmd := exec.CommandContext(ctx, self, append([]string{ExecInArg, path}, args...)...)
	cmd.ExtraFiles = []*os.File{dir}
	childproc.Bound(cmd)
	return &Cmd{Cmd: cmd}
}
