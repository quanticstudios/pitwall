// Package childproc bounds background commands and their descendants.
package childproc

import (
	"os/exec"
	"time"
)

// Bound makes cancelling cmd stop its descendants too, where the platform
// allows, and stops a descendant that keeps a pipe open from holding Wait
// past one second. cmd must come from exec.CommandContext.
func Bound(cmd *exec.Cmd) {
	ownGroup(cmd)
	cmd.WaitDelay = time.Second
}

// Start starts cmd as cmd.Start does, with its descendants bound to it
// where Bound alone cannot: on Windows cmd starts suspended, joins a job
// object with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, then runs, and its
// Cancel terminates the job, so a cancel stops its descendants and a
// daemon that dies takes them with it. Call release once Wait returns.
// Call Bound first.
func Start(cmd *exec.Cmd) (release func(), err error) {
	return start(cmd)
}

// StopRest kills what cmd left running in its group (its job on Windows)
// once cmd itself has ended, which its Cancel refuses to do on Unix. Call
// it after Wait and before Start's release. A descendant that made a
// session or group of its own escapes it on Unix.
func StopRest(cmd *exec.Cmd) { stopRest(cmd) }
