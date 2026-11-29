//go:build linux

package daemon

import (
	"os"
	"time"

	"golang.org/x/sys/unix"

	"github.com/quanticstudios/pitwall/internal/model"
)

// defaultLoadSampler reads Linux /proc/stat, /proc/meminfo and statfs on "/"
// and the user's home directory, reporting the lower free disk percent of the
// two.
func defaultLoadSampler() func(time.Time) (model.MachineLoad, error) {
	s := newLoadSampler(
		func() (string, error) {
			b, err := os.ReadFile("/proc/stat")
			return string(b), err
		},
		func() (string, error) {
			b, err := os.ReadFile("/proc/meminfo")
			return string(b), err
		},
		linuxDiskFree,
	)
	return s.sample
}

func linuxDiskFree() int {
	paths := []string{"/"}
	if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
		paths = append(paths, home)
	}
	best := -1
	for _, p := range paths {
		var st unix.Statfs_t
		if err := unix.Statfs(p, &st); err != nil {
			continue
		}
		pct := diskFreePercent(uint64(st.Blocks), uint64(st.Bavail))
		if pct >= 0 && (best < 0 || pct < best) {
			best = pct
		}
	}
	return best
}
