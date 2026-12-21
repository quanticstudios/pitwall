//go:build !unix

package clone

func sameDevice(a, b string) bool { return true }

func killIfAlive(pid int) bool { return false }
