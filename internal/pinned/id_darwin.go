package pinned

import (
	"os"

	"golang.org/x/sys/unix"
)

// birthTimes: an ID here needs the birth time.
const birthTimes = true

// plain: Lstat refused links, and a folder on macOS is no reparse point.
func plain(*os.Root) bool { return true }

// IDOf is the ID of the file f holds.
func IDOf(f *os.File) (ID, error) { return needBirth(rawIDOf(f)) }

// IDAt is the ID of name in the folder dir holds, not following a link.
func IDAt(dir *os.File, name string) (ID, error) { return needBirth(rawIDAt(dir, name)) }

func rawIDOf(f *os.File) (ID, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return ID{}, &os.PathError{Op: "fstat", Path: f.Name(), Err: err}
	}
	return idOf(&st), nil
}

func rawIDAt(dir *os.File, name string) (ID, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return ID{}, &os.PathError{Op: "fstatat", Path: name, Err: err}
	}
	return idOf(&st), nil
}

// idOf: APFS object IDs are not reused; the birth time covers HFS+.
func idOf(st *unix.Stat_t) ID {
	return ID{Dev: uint64(st.Dev), Ino: [2]uint64{st.Ino}, Birth: st.Btim.Sec*1e9 + st.Btim.Nsec}
}

// links is how many names the file f holds has.
func links(f *os.File) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return 0, err
	}
	return uint64(st.Nlink), nil
}
