//go:build !linux && !darwin && !windows

package pinned

import "os"

func renameNoReplace(*os.File, string, *os.File, string) error {
	return errorf("unsupported", "pitwall moves without replacing only on Linux, macOS and Windows")
}
