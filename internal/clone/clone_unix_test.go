//go:build unix

package clone

import "syscall"

// sameDevice reports whether a and b are on one device, or either fails.
func sameDevice(a, b string) bool {
	var sa, sb syscall.Stat_t
	return syscall.Stat(a, &sa) != nil || syscall.Stat(b, &sb) != nil || sa.Dev == sb.Dev
}

// killIfAlive kills pid and reports whether it was still running.
func killIfAlive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	syscall.Kill(pid, syscall.SIGKILL)
	return true
}
