package pinned

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// statx is unix.Statx; a var so tests can fake a file system's answer.
var statx = unix.Statx

// walk opens every element but the last with O_PATH, which needs only
// search permission, so a repo behind a traverse-only folder is served.
// The last element is opened for reading.
func walk(top string, parts []string, abs string) (*os.Root, error) {
	flags := unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	if len(parts) == 0 {
		flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC
	}
	fd, err := unix.Open(top, flags, 0)
	if err != nil {
		return nil, walkError(abs, top, err)
	}
	for i, part := range parts {
		var st unix.Stat_t
		err := unix.Fstatat(fd, part, &st, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil && st.Mode&unix.S_IFMT != unix.S_IFDIR {
			err = notFolder(abs, part, modeOf(st.Mode))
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
		var got unix.Stat_t
		if err := unix.Fstat(next, &got); err != nil || got.Dev != st.Dev || got.Ino != st.Ino {
			unix.Close(next)
			return nil, changed(abs)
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
	var want, got unix.Stat_t
	f, err := root.Open(".")
	if err == nil {
		err = unix.Fstat(int(f.Fd()), &got)
		f.Close()
	}
	if err != nil || unix.Fstat(fd, &want) != nil || got.Dev != want.Dev || got.Ino != want.Ino {
		root.Close()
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

// IDOf is the ID of the file f holds.
func IDOf(f *os.File) (ID, error) {
	return idAt(int(f.Fd()), "", unix.AT_EMPTY_PATH)
}

// IDAt is the ID of name in the folder dir holds, not following a link.
func IDAt(dir *os.File, name string) (ID, error) {
	return idAt(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW)
}

func idAt(fd int, name string, flags int) (ID, error) {
	var st unix.Statx_t
	if err := statx(fd, name, flags, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st); err != nil {
		return ID{}, &os.PathError{Op: "statx", Path: name, Err: err}
	}
	if st.Mask&unix.STATX_BTIME == 0 {
		return ID{}, errorf("unsupported", "this file system reports no birth time, so pitwall cannot tell this folder from one made later at its path")
	}
	return ID{
		Dev:   unix.Mkdev(st.Dev_major, st.Dev_minor),
		Ino:   [2]uint64{st.Ino},
		Birth: st.Btime.Sec*1e9 + int64(st.Btime.Nsec),
	}, nil
}

// links is how many names the file f holds has.
func links(f *os.File) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return 0, err
	}
	return uint64(st.Nlink), nil
}
