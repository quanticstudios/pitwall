//go:build !windows

package daemon

import "os"

func linkWorktreeFile(root *os.Root, src, dst string) error {
	return root.Symlink(src, dst)
}
