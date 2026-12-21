//go:build !linux

package workfs

import (
	"os"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// exchange: fsWriteFile is served on Linux only, which has an atomic swap.
func exchange(*os.File, string, string, pinned.ID, pinned.ID) error {
	return errorf("unsupported", "pitwall writes a tab's files on Linux only in this release")
}
