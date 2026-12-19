package pinned

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// renameat2 is unix.Renameat2; a var for tests.
var renameat2 = unix.Renameat2

func renameNoReplace(from *os.File, name string, to *os.File, newName string) error {
	err := renameat2(int(from.Fd()), name, int(to.Fd()), newName, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		return errorf("unsupported", "this file system cannot move %s without replacing what may be at %s (no RENAME_NOREPLACE)", name, newName)
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: name, New: newName, Err: err}
	}
	return nil
}
