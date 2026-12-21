package pinned

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"golang.org/x/sys/windows"
)

// nonblock is 0: Windows has no FIFO a file open waits on.
const nonblock = 0

// nofollow is 0: OpenFile's ID check refuses a link's target here.
const nofollow = 0

// Command returns name with args, to start in the folder dir holds.
// CreateProcess takes only a path, so Command holds every element of the
// folder's path open, without FILE_SHARE_DELETE, until Wait returns:
// Windows refuses to rename or delete a folder another handle holds that
// way, so the path cannot change under the child.
func Command(ctx context.Context, dir *os.File, name string, args ...string) *Cmd {
	path, chain, err := holdChain(dir)
	if err != nil {
		return failed(err)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = path
	childproc.Bound(cmd)
	return &Cmd{Cmd: cmd, release: []func(){func() {
		for _, h := range chain {
			windows.CloseHandle(h)
		}
	}}}
}

// holdChain opens each element of dir's final path from the volume root,
// each a plain folder and no reparse point, held without FILE_SHARE_DELETE,
// and checks that the last is dir.
func holdChain(dir *os.File) (string, []windows.Handle, error) {
	path, err := finalPath(windows.Handle(dir.Fd()))
	if err != nil {
		return "", nil, err
	}
	want, err := IDOf(dir)
	if err != nil {
		return "", nil, err
	}
	var chain []windows.Handle
	release := func() {
		for _, h := range chain {
			windows.CloseHandle(h)
		}
	}
	vol := filepath.VolumeName(path) + `\`
	p := vol
	parts := strings.Split(strings.TrimPrefix(path, vol), `\`)
	for i := -1; i < len(parts); i++ {
		if i >= 0 {
			if parts[i] == "" {
				continue
			}
			p = filepath.Join(p, parts[i])
		}
		h, err := holdOne(p)
		if err != nil {
			release()
			return "", nil, err
		}
		chain = append(chain, h)
	}
	got, err := idOf(chain[len(chain)-1])
	if err != nil || got != want {
		release()
		return "", nil, changed(path)
	}
	return path, chain, nil
}

// holdOne opens the folder at p, itself and not a reparse point's target,
// for traverse: an open asking only for attributes takes no part in
// sharing, so it would not stop a rename.
func holdOne(p string) (windows.Handle, error) {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(u, windows.FILE_TRAVERSE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, walkError(p, p, err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		windows.CloseHandle(h)
		return 0, errorf("invalid", "%s is not a plain folder", p)
	}
	return h, nil
}

// finalPath is the DOS path of the file h holds, without the \\?\ prefix.
func finalPath(h windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0) // FILE_NAME_NORMALIZED|VOLUME_NAME_DOS, both 0
	if err != nil {
		return "", err
	}
	p := windows.UTF16ToString(buf[:n])
	if rest, ok := strings.CutPrefix(p, `\\?\UNC\`); ok {
		return `\\` + rest, nil
	}
	return strings.TrimPrefix(p, `\\?\`), nil
}

// LimitMemory does nothing on Windows yet.
// shortcut: no JOB_OBJECT_LIMIT_PROCESS_MEMORY, so callers must not rely on a cap here; set it on childproc's job when a Windows caller needs one.
func LimitMemory(*Cmd, uint64) {}
