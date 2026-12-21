//go:build unix

package clone

import (
	"os"

	"golang.org/x/sys/unix"
)

// rmdirAt removes name in parent only if it is an empty folder.
func rmdirAt(parent *os.Root, name string) error {
	d, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	if err := unix.Unlinkat(int(d.Fd()), name, unix.AT_REMOVEDIR); err != nil {
		return &os.PathError{Op: "rmdir", Path: name, Err: err}
	}
	return nil
}
