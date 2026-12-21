package workfs

import (
	"os"

	"golang.org/x/sys/unix"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// exchange swaps tmp and base atomically, so base is never missing, then
// checks both by ID; anything but want at tmp and written at base is
// swapped back and answers conflict.
func exchange(dir *os.File, tmp, base string, written, want pinned.ID) error {
	fd := int(dir.Fd())
	if err := unix.Renameat2(fd, tmp, fd, base, unix.RENAME_EXCHANGE); err != nil {
		if err == unix.ENOENT {
			return errorf("conflict", "%s went away while pitwall wrote it", base)
		}
		return &os.LinkError{Op: "rename", Old: tmp, New: base, Err: err}
	}
	old, err1 := pinned.IDAt(dir, tmp)
	put, err2 := pinned.IDAt(dir, base)
	if err1 == nil && err2 == nil && old == want && put == written {
		return nil
	}
	if err := unix.Renameat2(fd, tmp, fd, base, unix.RENAME_EXCHANGE); err != nil {
		return stuck{errorf("conflict", "%s changed while pitwall wrote it, and putting it back failed: it is at %s", base, tmp)}
	}
	return errorf("conflict", "%s changed while pitwall wrote it", base)
}
