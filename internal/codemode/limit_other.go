//go:build !linux && !windows

package codemode

// shortcut: macOS ignores RLIMIT_DATA and RLIMIT_AS for mmap, so only the
// heap sampler and the stack cap bound a script; add a limit if one appears.
func limitMemory() error { return nil }
