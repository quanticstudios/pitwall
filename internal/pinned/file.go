package pinned

import (
	"errors"
	"io/fs"
	"os"
)

// OpenDir opens name, a folder in the folder dir holds, as Open's walk
// does one element: exactly a folder by Lstat, and the folder opened is
// the one checked. A link or a file there answers invalid; a swap between
// the check and the open, conflict; a missing name, Lstat's error.
func OpenDir(dir *os.Root, name string) (*os.Root, error) {
	fi, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if fi.Mode().Type() != fs.ModeDir {
		return nil, notFolder(name, name, fi.Mode())
	}
	want, err := rawIDOfName(dir, name)
	if err != nil {
		return nil, err
	}
	checked(name)
	next, err := dir.OpenRoot(name)
	if err != nil {
		return nil, changed(name)
	}
	got, err := rawIDOfName(next, ".")
	if err != nil || got != want || !plain(next) {
		next.Close()
		return nil, changed(name)
	}
	return next, nil
}

// OpenFile opens name, a regular file in the folder dir holds, for
// reading: never through a link, never waiting on a FIFO, and only the
// file Lstat saw there, compared by ID. It answers the file, its ID and
// how many names it has. A name that is no regular file answers invalid;
// one swapped between the check and the open, conflict.
func OpenFile(dir *os.Root, name string) (*os.File, ID, uint64, error) {
	fi, err := dir.Lstat(name)
	if err != nil {
		return nil, ID{}, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, ID{}, 0, errorf("invalid", "%s is not a regular file", name)
	}
	want, err := rawIDOfName(dir, name)
	if err != nil {
		return nil, ID{}, 0, err
	}
	checked(name)
	f, err := dir.OpenFile(name, os.O_RDONLY|nonblock|nofollow, 0)
	if err != nil {
		return nil, ID{}, 0, changed(name)
	}
	st, err := f.Stat()
	got, idErr := rawIDOf(f)
	n, nErr := links(f)
	if err = errors.Join(err, idErr, nErr); err != nil || !st.Mode().IsRegular() || got != want {
		f.Close()
		return nil, ID{}, 0, changed(name)
	}
	return f, got, n, nil
}

// rawIDOfName is the ID of name in the folder root holds, not following a
// link, with no birth time required: a file's ID is compared only while
// pitwall holds it.
func rawIDOfName(root *os.Root, name string) (ID, error) {
	d, err := root.Open(".")
	if err != nil {
		return ID{}, err
	}
	defer d.Close()
	if name == "." {
		return rawIDOf(d)
	}
	return rawIDAt(d, name)
}
