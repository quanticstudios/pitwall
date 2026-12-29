//go:build unix

package clone

import (
	"syscall"
	"time"
)

// sameDevice reports whether a and b are on one device, or either fails.
func sameDevice(a, b string) bool {
	var sa, sb syscall.Stat_t
	return syscall.Stat(a, &sa) != nil || syscall.Stat(b, &sb) != nil || sa.Dev == sb.Dev
}

// killIfAlive kills pid and reports whether it was still running.
func killIfAlive(pid int) bool {
	// A killed grandchild keeps its PID until its new parent reaps it.
	deadline := time.Now().Add(time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
