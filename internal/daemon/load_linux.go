//go:build linux

package daemon

import (
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/quanticstudios/pitwall/internal/model"
)

// newLinuxLoadSampler builds a loadSampler reading Linux /proc/stat,
// /proc/meminfo, /proc/loadavg, /proc/<pid> and statfs on "/" and home.
func newLinuxLoadSampler() *loadSampler {
	procs := newLoadProcScanner()
	sampler := &loadSampler{
		readStat: func() (string, error) {
			b, err := os.ReadFile(filepath.Join(procRoot, "stat"))
			return string(b), err
		},
		readMeminfo: func() (string, error) {
			b, err := os.ReadFile(filepath.Join(procRoot, "meminfo"))
			return string(b), err
		},
		readDisk: linuxDiskUsage,
		readLoadavg: func() (string, error) {
			b, err := os.ReadFile(filepath.Join(procRoot, "loadavg"))
			return string(b), err
		},
		readProcs: procs.scan,
	}
	procs.sampler = sampler
	return sampler
}

// defaultLoadSampler reads Linux /proc/stat, /proc/meminfo, /proc/loadavg,
// /proc/<pid> and statfs on "/" and the user's home directory, reporting the
// lower free disk percent of the two.
func defaultLoadSampler() func(time.Time) (model.MachineLoad, error) {
	return newLinuxLoadSampler().sample
}

// Adapted from sector: sample/disk_linux.go

func linuxDiskUsage() diskUsage {
	paths := []string{"/"}
	if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
		paths = append(paths, home)
	}
	best := diskUsage{freePct: -1}
	for _, p := range paths {
		var st unix.Statfs_t
		if err := unix.Statfs(p, &st); err != nil {
			continue
		}
		pct := diskFreePercent(uint64(st.Blocks), uint64(st.Bavail))
		if pct < 0 {
			continue
		}
		if best.freePct < 0 || pct < best.freePct {
			bs := uint64(st.Frsize)
			if bs == 0 {
				bs = uint64(st.Bsize)
			}
			blocks := uint64(st.Blocks)
			avail := min(uint64(st.Bavail), blocks)
			best = diskUsage{
				freePct:    pct,
				usedBytes:  (blocks - avail) * bs,
				totalBytes: blocks * bs,
				mount:      p,
			}
		}
	}
	return best
}
