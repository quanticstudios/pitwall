package gitstat

import (
	"io/fs"
	"os"
	"syscall"
	"time"
)

// changeTime is fi's ctime, which no tool sets back; zero when fi has
// none. f, the file fi describes if open, is not needed here.
func changeTime(_ *os.File, fi fs.FileInfo) time.Time {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}
	}
	return time.Unix(st.Ctimespec.Sec, st.Ctimespec.Nsec)
}
