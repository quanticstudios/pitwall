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
// are refused; and the folder opened must have the ID checked through its
// parent, and be no reparse point (plain).
// A traverse-only element answers refused with the permission reason:
// opening a folder here needs read permission.
func walk(top string, parts []string, abs string, ids *[]ID) (*os.Root, error) {
	dir, err := os.OpenRoot(top)
	if err != nil {
		return nil, walkError(abs, top, err)
	}
	for _, part := range parts {
		fi, err := dir.Lstat(part)
		if err == nil && fi.Mode()&fs.ModeType != fs.ModeDir {
			err = notFolder(abs, part, fi.Mode())
		}
		var want ID
		if err == nil {
			want, err = rawIDIn(dir, part)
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
		got, err := rawRootID(next)
		opened(part, &got)
		if err != nil || got != want || !plain(next) {
			next.Close()
			return nil, changed(abs)
		}
		if ids != nil {
			*ids = append(*ids, got)
		}
		dir = next
	}
	return dir, nil
}

// rawIDIn is the ID of name in the folder root holds, not following a
// link, with no birth time required (needBirth).
func rawIDIn(root *os.Root, name string) (ID, error) {
	d, err := root.Open(".")
	if err != nil {
		return ID{}, err
	}
	defer d.Close()
	return rawIDAt(d, name)
}

// rawRootID is RootID with no birth time required.
func rawRootID(root *os.Root) (ID, error) {
	f, err := root.Open(".")
	if err != nil {
		return ID{}, err
	}
	defer f.Close()
	return rawIDOf(f)
}
