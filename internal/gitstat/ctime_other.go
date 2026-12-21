//go:build !linux && !darwin

package gitstat

import (
	"io/fs"
	"time"
)

// changeTime is unknown here: every file is hashed.
func changeTime(fs.FileInfo) (time.Time, bool) { return time.Time{}, false }
