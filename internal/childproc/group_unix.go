//go:build unix

package childproc

import (
	"os/exec"
	"syscall"
	"time"
)

func ownGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error {
		// why: once Wait has reaped the leader, its pid, the group's id, can
		// belong to another process group. Signal knows; a raw kill does not.
		if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
			return err
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func start(cmd *exec.Cmd) (func(), error) {
	return func() {}, cmd.Start()
}

func stopRest(cmd *exec.Cmd) {
	// why: the leader is reaped, but no process or group can get its number
	// while a member of the group lives.
	if syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) != nil {
		return // no one is left
	}
	// The kernel ends them after Kill returns.
	for end := time.Now().Add(2 * time.Second); syscall.Kill(-cmd.Process.Pid, 0) == nil && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
}
