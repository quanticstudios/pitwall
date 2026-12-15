package daemon

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func linkWorktreeFile(root *os.Root, src, dst string) error {
	// On Windows, Root.Symlink in Go 1.27 cannot create a usable link
	// to an absolute directory outside the root. Let os.Symlink create
	// the reparse point at the worktree root, then move it by handle.
	// This keeps destination traversal rooted and the move exclusive.
	parent, err := root.Open(filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer parent.Close()
	top, err := root.Open(".")
	if err != nil {
		return err
	}
	defer top.Close()

	staged := ".pitwall-link-" + rand.Text()
	if err := os.Symlink(src, filepath.Join(root.Name(), staged)); err != nil {
		return err
	}
	defer root.Remove(staged)

	name, err := windows.NewNTUnicodeString(staged)
	if err != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(top.Fd()),
		ObjectName:    name,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var link windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&link, windows.DELETE|windows.SYNCHRONIZE, &attrs, &status, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	runtime.KeepAlive(top)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(link)

	base, err := windows.UTF16FromString(filepath.Base(dst))
	if err != nil {
		return err
	}
	// FILE_RENAME_INFORMATION with ReplaceIfExists false. The name
	// contains one path component and its byte length excludes the NUL.
	info := struct {
		ReplaceIfExists uint8
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [256]uint16
	}{RootDirectory: windows.Handle(parent.Fd())}
	if len(base) > len(info.FileName) {
		return windows.ERROR_FILENAME_EXCED_RANGE
	}
	info.FileNameLength = uint32((len(base) - 1) * 2)
	copy(info.FileName[:], base)
	err = windows.NtSetInformationFile(link, &status, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), windows.FileRenameInformation)
	runtime.KeepAlive(parent)
	return err
}
