//go:build unix

package devshot

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func tryLock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

const lockBusy = syscall.EWOULDBLOCK

func detach(cmd *exec.Cmd) {
	// Setsid creates the process group that childproc.Bound cancels.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func browserLock(dir string) error {
	owner, err := os.Readlink(filepath.Join(dir, "SingletonLock"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	suffix, local := strings.CutPrefix(owner, host+"-")
	pid, err := strconv.ParseInt(suffix, 10, 32)
	if local && err == nil && pid > 0 && errors.Is(syscall.Kill(int(pid), 0), syscall.ESRCH) {
		return nil
	}
	return errors.New("close the project browser before resetting")
}

func clearBrowserLock(dir string, pid int) {
	path := filepath.Join(dir, "SingletonLock")
	host, err := os.Hostname()
	if err != nil {
		return
	}
	if owner, err := os.Readlink(path); err == nil && owner == host+"-"+strconv.Itoa(pid) {
		os.Remove(path)
	}
}
