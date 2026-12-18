//go:build !linux

package devshot

import "os/exec"

// shortcut: only Linux has a parent-death signal; elsewhere a pitwall that
// dies without cleanup leaves the browser running. Use a kqueue watcher or
// a Windows job object if that matters.
func dieWithParent(*exec.Cmd) {}
