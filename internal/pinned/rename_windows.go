package pinned

import (
	"errors"
	"io/fs"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileRenameInformation is FILE_RENAME_INFORMATION with a one-character
// name; the name runs on past the struct.
type fileRenameInformation struct {
	ReplaceIfExists uint32 // a BOOLEAN in a DWORD-sized union
	RootDirectory   windows.Handle
	FileNameLength  uint32
	FileName        [1]uint16
}

// Windows' Defender and search indexer hold short-lived handles that make
// a rename fail with a sharing violation: retry this often, this far apart.
const (
	renameTries = 5
	renameGap   = 100 * time.Millisecond
)

// renameNoReplace opens name in from with DELETE access and renames that
// handle into to. Which call fails tells a thing in use from one pitwall
// may not touch: the open denied is refused at once; a sharing violation
// on the open, or either error on the rename (Windows reports a folder
// some process is in as access denied), is in use, retried, then conflict.
func renameNoReplace(from *os.File, name string, to *os.File, newName string) error {
	var err error
	for i := range renameTries {
		if i > 0 {
			time.Sleep(renameGap)
		}
		var inUse bool
		if inUse, err = renameOnce(from, name, to, newName); !inUse {
			return err
		}
	}
	return errors.Join(errorf("conflict", "%s is in use by another program", name), err)
}

func renameOnce(from *os.File, name string, to *os.File, newName string) (inUse bool, err error) {
	h, err := openAt(windows.Handle(from.Fd()), name, windows.DELETE|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES)
	switch {
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return false, errorf("refused", "pitwall may not move %s: access denied", name)
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return true, &os.LinkError{Op: "rename", Old: name, New: newName, Err: err}
	case err != nil:
		return false, &os.LinkError{Op: "rename", Old: name, New: newName, Err: err}
	}
	defer windows.CloseHandle(h)
	n, err := windows.UTF16FromString(newName)
	if err != nil {
		return false, err
	}
	n = n[:len(n)-1]
	buf := make([]byte, unsafe.Offsetof(fileRenameInformation{}.FileName)+uintptr(len(n))*2+2)
	info := (*fileRenameInformation)(unsafe.Pointer(&buf[0]))
	info.RootDirectory = windows.Handle(to.Fd())
	info.FileNameLength = uint32(len(n) * 2)
	copy(unsafe.Slice(&info.FileName[0], len(n)), n)
	// why: not SetFileInformationByHandle, which turns the name into a DOS
	// path under the current folder, so a name relative to RootDirectory
	// fails with ERROR_INVALID_PARAMETER. os.Root's rename calls this too.
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtSetInformationFile(h, &iosb, &buf[0], uint32(len(buf)), windows.FileRenameInformation)
	if st, ok := err.(windows.NTStatus); ok {
		err = st.Errno()
	}
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, windows.ERROR_ACCESS_DENIED), errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return true, &os.LinkError{Op: "rename", Old: name, New: newName, Err: err}
	case errors.Is(err, windows.ERROR_ALREADY_EXISTS), errors.Is(err, windows.ERROR_FILE_EXISTS):
		return false, &os.LinkError{Op: "rename", Old: name, New: newName, Err: fs.ErrExist}
	}
	return false, &os.LinkError{Op: "rename", Old: name, New: newName, Err: err}
}
