//go:build !linux && !darwin && !windows

package gitstat

import (
	"io/fs"
	"os"
	"time"
)

// changeTime is unknown here, zero: every file is hashed, and none read
// is proved unchanged, so each counts as changed.
func changeTime(*os.File, fs.FileInfo) time.Time { return time.Time{} }
