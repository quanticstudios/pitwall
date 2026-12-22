//go:build unix

// Package filelock locks a file between processes. The lock ends when the
// file is closed or its process exits.
package filelock

import (
	"errors"
	"os"
	"syscall"
)

// Try takes an exclusive flock on f without waiting; false means another
// process holds it.
func Try(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// Wait takes an exclusive flock on f, waiting for it.
func Wait(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }
