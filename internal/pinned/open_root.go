//go:build !linux

package pinned

import (
	"errors"
	"io/fs"
	"os"
)

// walk opens each element through its parent's os.Root. Each must be
// exactly a folder by Lstat: Go reports a symlink as ModeSymlink and a
// junction, mount point or other reparse point as ModeIrregular, so both
// are refused; and the folder opened must be the one checked (samePlain).
// A traverse-only element answers refused with the permission reason:
// opening a folder here needs read permission.
func walk(top string, parts []string, abs string) (*os.Root, error) {
	dir, err := os.OpenRoot(top)
	if err != nil {
		return nil, walkError(abs, top, err)
	}
	for _, part := range parts {
		fi, err := dir.Lstat(part)
		if err == nil && fi.Mode()&fs.ModeType != fs.ModeDir {
			err = notFolder(abs, part, fi.Mode())
		}
		if err != nil {
			dir.Close()
			return nil, walkError(abs, part, err)
		}
		checked(part)
		next, err := dir.OpenRoot(part)
		dir.Close()
		if errors.Is(err, fs.ErrNotExist) {
			return nil, changed(abs)
		}
		if err != nil {
			return nil, walkError(abs, part, err)
		}
		if !samePlain(next, fi) {
			next.Close()
			return nil, changed(abs)
		}
		dir = next
	}
	return dir, nil
}
