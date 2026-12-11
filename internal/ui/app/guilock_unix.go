//go:build unix

package app

import (
	"os"
	"syscall"
)

func lockGUIFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
}
