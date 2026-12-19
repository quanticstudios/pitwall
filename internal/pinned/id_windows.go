package pinned

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileIDInfo is FILE_ID_INFO.
type fileIDInfo struct {
	VolumeSerialNumber uint64
	FileID             [16]byte
}

// fileAttributeTagInfo is FILE_ATTRIBUTE_TAG_INFO.
type fileAttributeTagInfo struct {
	FileAttributes uint32
	ReparseTag     uint32
}

// birthTimes: the 128-bit file ID is not reused while a handle holds it.
const birthTimes = false

// plain reports whether root holds a folder that is no reparse point:
// Root.OpenRoot follows a link that stays in the volume, so a junction
// swapped in after the Lstat would open its target. The caller compares
// IDs, never os.SameFile, whose 64-bit index is not unique on ReFS.
func plain(root *os.Root) bool {
	f, err := root.Open(".")
	if err != nil {
		return false
	}
	defer f.Close()
	var tag fileAttributeTagInfo
	if windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))) != nil {
		return false
	}
	return tag.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 && tag.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
}

func rawIDOf(f *os.File) (ID, error)                { return IDOf(f) }
func rawIDAt(dir *os.File, name string) (ID, error) { return IDAt(dir, name) }

// IDOf is the ID of the file f holds: its volume serial and 128-bit file
// ID. The 64-bit index os.SameFile uses is not unique on ReFS.
func IDOf(f *os.File) (ID, error) {
	return idOf(windows.Handle(f.Fd()))
}

func idOf(h windows.Handle) (ID, error) {
	var info fileIDInfo
	if err := windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return ID{}, &os.PathError{Op: "GetFileInformationByHandleEx", Path: "FileIdInfo", Err: err}
	}
	return ID{
		Dev: info.VolumeSerialNumber,
		Ino: [2]uint64{
			*(*uint64)(unsafe.Pointer(&info.FileID[0])),
			*(*uint64)(unsafe.Pointer(&info.FileID[8])),
		},
	}, nil
}

// IDAt is the ID of name in the folder dir holds, not following a link.
func IDAt(dir *os.File, name string) (ID, error) {
	h, err := openAt(windows.Handle(dir.Fd()), name, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE)
	if err != nil {
		return ID{}, &os.PathError{Op: "open", Path: name, Err: err}
	}
	defer windows.CloseHandle(h)
	return idOf(h)
}

// openAt opens name in the folder dir holds with access, the reparse point
// itself and not its target, sharing everything. Without
// FILE_OPEN_FOR_BACKUP_INTENT: with it, a caller whose token has
// SeBackupPrivilege or SeRestorePrivilege enabled, as an elevated CI
// runner may, gets the access past the file's DACL, so DELETE denied to
// the caller would still be granted. NtCreateFile opens a folder without it.
func openAt(dir windows.Handle, name string, access uint32) (windows.Handle, error) {
	ntName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: dir, ObjectName: ntName}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &oa, &iosb, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT,
		0, 0)
	if st, ok := err.(windows.NTStatus); ok {
		return 0, st.Errno()
	}
	return h, err
}

// links is how many names the file f holds has.
func links(f *os.File) (uint64, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, err
	}
	return uint64(info.NumberOfLinks), nil
}
