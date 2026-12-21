package pinned

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// statx is unix.Statx; a var so tests can fake a file system's answer.
var statx = unix.Statx

// walk opens every element but the last with O_PATH, which needs only
// search permission, so a repo behind a traverse-only folder is served.
// The last element is opened for reading.
func walk(top string, parts []string, abs string, ids *[]ID) (*os.Root, error) {
	flags := unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	if len(parts) == 0 {
		flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC
	}
	fd, err := unix.Open(top, flags, 0)
	if err != nil {
		return nil, walkError(abs, top, err)
	}
	for i, part := range parts {
		want, mode, err := statID(fd, part, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil && mode&unix.S_IFMT != unix.S_IFDIR {
			err = notFolder(abs, part, modeOf(mode))
		}
		if err != nil {
			unix.Close(fd)
			return nil, walkError(abs, part, err)
		}
		checked(part)
		flags := unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i == len(parts)-1 {
			flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		}
		next, err := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOENT) {
			return nil, changed(abs)
		}
		if err != nil {
			return nil, walkError(abs, part, err)
		}
		// why: the whole ID, birth time included, so an inode reused between the check and the open is refused.
		got, _, err := statID(next, "", unix.AT_EMPTY_PATH)
		opened(part, &got)
		if err != nil || got != want {
			unix.Close(next)
			if e := outOf(err); e != nil {
				return nil, e
			}
			return nil, changed(abs)
		}
		if ids != nil {
			*ids = append(*ids, got)
		}
		fd = next
	}
	defer unix.Close(fd)
	// why: os.Root opens only by path. /proc/self/fd/N reopens the very
	// folder fd holds, whatever its path leads to now; the IDs are compared.
	root, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return nil, walkError(abs, abs, err)
	}
	want, _, err := statID(fd, "", unix.AT_EMPTY_PATH)
	var got ID
	f, err2 := root.Open(".")
	if err2 == nil {
		got, _, err2 = statID(int(f.Fd()), "", unix.AT_EMPTY_PATH)
		f.Close()
	}
	if err != nil || err2 != nil || got != want {
		root.Close()
		if e := cmp.Or(outOf(err), outOf(err2)); e != nil {
			return nil, e
		}
		return nil, changed(abs)
	}
	return root, nil
}

func modeOf(mode uint32) os.FileMode {
	switch mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return os.ModeSymlink
	case unix.S_IFREG:
		return 0
	}
	return os.ModeIrregular
}

// noBirthTimes, set by WithoutBirthTimes, drops every birth time.
var noBirthTimes atomic.Bool

// WithoutBirthTimes is for other packages' tests: until restore runs,
// every file system reads as one with no birth time (NFS, many FUSE).
func WithoutBirthTimes() (restore func()) {
	noBirthTimes.Store(true)
	return func() { noBirthTimes.Store(false) }
}

// birthTimes: an ID here needs the birth time.
const birthTimes = true

// IDOf is the ID of the file f holds.
func IDOf(f *os.File) (ID, error) {
	id, _, err := statID(int(f.Fd()), "", unix.AT_EMPTY_PATH)
	return needBirth(id, err)
}

// IDAt is the ID of name in the folder dir holds, not following a link.
func IDAt(dir *os.File, name string) (ID, error) {
	id, _, err := statID(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW)
	return needBirth(id, err)
}

// statID is the ID and mode of name at fd, its birth time 0 when the file
// system reports none.
func statID(fd int, name string, flags int) (ID, uint32, error) {
	var st unix.Statx_t
	if err := statx(fd, name, flags, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st); err != nil {
		return ID{}, 0, &os.PathError{Op: "statx", Path: name, Err: err}
	}
	id := ID{Dev: unix.Mkdev(st.Dev_major, st.Dev_minor), Ino: [2]uint64{st.Ino}}
	if st.Mask&unix.STATX_BTIME != 0 && !noBirthTimes.Load() {
		id.Birth = st.Btime.Sec*1e9 + int64(st.Btime.Nsec)
	}
	return id, uint32(st.Mode), nil
}

// links is how many names the file f holds has.
func links(f *os.File) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return 0, err
	}
	return uint64(st.Nlink), nil
}

// plain: Lstat refused links, and a folder on Linux is no reparse point.
func plain(*os.Root) bool { return true }

// rawIDOf is IDOf with no birth time required.
func rawIDOf(f *os.File) (ID, error) {
	id, _, err := statID(int(f.Fd()), "", unix.AT_EMPTY_PATH)
	return id, err
}

// rawIDAt is IDAt with no birth time required.
func rawIDAt(dir *os.File, name string) (ID, error) {
	id, _, err := statID(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW)
	return id, err
}
