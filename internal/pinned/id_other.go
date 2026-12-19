//go:build !linux && !darwin && !windows

package pinned

import "os"

var errNoID = errorf("unsupported", "pitwall binds folder identities only on Linux, macOS and Windows")

func samePlain(root *os.Root, fi os.FileInfo) bool {
	st, err := root.Stat(".")
	return err == nil && os.SameFile(fi, st)
}

// IDOf is unsupported here.
func IDOf(*os.File) (ID, error) { return ID{}, errNoID }

// IDAt is unsupported here.
func IDAt(*os.File, string) (ID, error) { return ID{}, errNoID }

func links(*os.File) (uint64, error) { return 0, errNoID }
