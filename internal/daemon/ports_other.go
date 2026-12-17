//go:build !linux

package daemon

// procListening is false off Linux: the dial probe runs.
func procListening() (map[int]bool, bool) { return nil, false }
