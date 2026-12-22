//go:build unix

package claude

import (
	"os"
	"syscall"
)

// ownFile reports whether fi is a file of the user pitwall runs as.
func ownFile(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Getuid())
}
