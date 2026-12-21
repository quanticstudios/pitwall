//go:build windows

package devshot

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func tryLock(f *os.File) error {
	var ol windows.Overlapped
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
}

const lockBusy = windows.ERROR_LOCK_VIOLATION

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// Chromium holds lockfile without FILE_SHARE_DELETE, so only a stale one deletes.
func browserLock(dir string) error {
	err := os.Remove(filepath.Join(dir, "lockfile"))
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.New("close the project browser before resetting")
}

// Windows removes Chromium's delete-on-close lockfile when the process exits.
func clearBrowserLock(string, int) {}
