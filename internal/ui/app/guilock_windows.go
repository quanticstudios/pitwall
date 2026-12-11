//go:build windows

package app

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockGUIFile(f *os.File) error {
	var ol windows.Overlapped
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol)
}
