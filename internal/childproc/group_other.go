//go:build !unix && !windows

package childproc

import "os/exec"

func ownGroup(*exec.Cmd) {}

func start(cmd *exec.Cmd) (func(), error) {
	return func() {}, cmd.Start()
}

func stopRest(*exec.Cmd) {}
