package devshot

import (
	"os/exec"
	"syscall"
)

// dieWithParent has the kernel kill the browser when pitwall dies, as on a
// crash or a SIGKILL, which runs no cleanup. Its helpers follow it.
func dieWithParent(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}
