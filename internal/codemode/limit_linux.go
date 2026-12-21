package codemode

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// limitMemory stops the kernel from mapping more than maxMapped bytes of
// data beyond what the process holds now, so one large native allocation
// fails instead of reaching for the machine's memory. A lower limit the
// user set stays.
func limitMemory() error {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(b)) {
		if kb, ok := strings.CutPrefix(line, "VmData:"); ok {
			n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(kb), " kB"), 10, 64)
			if err != nil {
				return err
			}
			var lim syscall.Rlimit
			if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &lim); err != nil {
				return err
			}
			lim.Cur = min(n<<10+maxMapped, lim.Cur, lim.Max)
			return syscall.Setrlimit(syscall.RLIMIT_DATA, &lim)
		}
	}
	return errors.New("no VmData in /proc/self/status")
}
