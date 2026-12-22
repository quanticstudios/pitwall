// Package filelock locks a file between processes. The lock ends when the
// file is closed or its process exits.
package filelock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockRange is the byte LockFileEx locks: far past the pid the daemon writes
// at the start of its lock file, because a Windows lock also blocks reads.
var lockRange = windows.Overlapped{OffsetHigh: 1}

func lockFile(f *os.File, flags uint32) error {
	ol := lockRange
	return windows.LockFileEx(windows.Handle(f.Fd()), flags|windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol)
}

// Try takes an exclusive lock on f without waiting; false means another
// process holds it.
func Try(f *os.File) (bool, error) {
	err := lockFile(f, windows.LOCKFILE_FAIL_IMMEDIATELY)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

// Wait takes an exclusive lock on f, waiting for it.
func Wait(f *os.File) error { return lockFile(f, 0) }
