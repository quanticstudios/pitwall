package codemode

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// limitMemory stops the kernel from mapping more than maxMapped bytes of
// data beyond what the process holds now, so one large native allocation
// fails instead of reaching for the machine's memory.
func limitMemory() {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return
	}
	for line := range strings.Lines(string(b)) {
		if kb, ok := strings.CutPrefix(line, "VmData:"); ok {
			n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(kb), " kB"), 10, 64)
			if err != nil {
				return
			}
			var lim syscall.Rlimit
			if syscall.Getrlimit(syscall.RLIMIT_DATA, &lim) == nil {
				lim.Cur = min(n<<10+maxMapped, lim.Max)
				syscall.Setrlimit(syscall.RLIMIT_DATA, &lim)
			}
			return
		}
	}
}
