//go:build unix

package claude

import (
	"os"
	"syscall"
)

// ownFile reports whether f is a file of the user pitwall runs as.
func ownFile(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Getuid())
}
