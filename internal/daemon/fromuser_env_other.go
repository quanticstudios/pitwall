//go:build !linux

package daemon

// startedIn needs another process's environment, which only Linux shows.
func startedIn(int, []string) bool { return false }
