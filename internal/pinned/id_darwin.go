package pinned

import (
	"os"

	"golang.org/x/sys/unix"
)

// samePlain reports whether root holds the folder fi describes.
func samePlain(root *os.Root, fi os.FileInfo) bool {
	st, err := root.Stat(".")
	return err == nil && os.SameFile(fi, st)
}

// IDOf is the ID of the file f holds.
func IDOf(f *os.File) (ID, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return ID{}, &os.PathError{Op: "fstat", Path: f.Name(), Err: err}
	}
	return idOf(&st)
}

// IDAt is the ID of name in the folder dir holds, not following a link.
func IDAt(dir *os.File, name string) (ID, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return ID{}, &os.PathError{Op: "fstatat", Path: name, Err: err}
	}
	return idOf(&st)
}

// idOf: APFS object IDs are not reused; the birth time covers HFS+.
func idOf(st *unix.Stat_t) (ID, error) {
	if st.Btim.Sec == 0 && st.Btim.Nsec == 0 {
		return ID{}, errorf("unsupported", "this file system reports no birth time, so pitwall cannot tell this folder from one made later at its path")
	}
	return ID{Dev: uint64(st.Dev), Ino: [2]uint64{st.Ino}, Birth: st.Btim.Sec*1e9 + st.Btim.Nsec}, nil
}

// links is how many names the file f holds has.
func links(f *os.File) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return 0, err
	}
	return uint64(st.Nlink), nil
}
