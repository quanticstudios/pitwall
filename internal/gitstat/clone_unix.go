//go:build unix

package gitstat

import "os/exec"

// noTerminal starts cmd in a session of its own, so git, ssh and any
// credential helper have no controlling terminal to prompt on, whatever
// started the daemon (C3). The session's id is the group childproc.Bound
// kills, so Setpgid, which a session leader cannot call, goes.
func noTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr.Setpgid = false
	cmd.SysProcAttr.Setsid = true
}
