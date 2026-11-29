package model

import "time"

// Overload warning thresholds for a machine's load reading.
const (
	LoadCPUWarn      = 95          // CPU use percent considered pegged
	LoadCPUWindow    = time.Minute // how long CPU must stay pegged to warn
	LoadMemWarn      = 90          // memory use percent above which to warn
	LoadDiskFreeWarn = 5           // free disk percent below which to warn
)

// MachineLoad is a daemon's latest reading of its machine: CPU use, memory
// use and free disk space as whole percents (0 to 100), or -1 when a metric
// is unknown. CPUPegged is true once CPU use has stayed at or above
// LoadCPUWarn for LoadCPUWindow.
type MachineLoad struct {
	CPU       int
	Mem       int
	DiskFree  int
	CPUPegged bool
}

// LoadAlert is a bitmask of overload conditions active on a machine.
type LoadAlert uint8

const (
	LoadAlertCPU LoadAlert = 1 << iota
	LoadAlertMem
	LoadAlertDisk
)

// HasData reports whether l holds at least one known metric. A nil reading
// (older daemon or unsupported OS) has none.
func (l *MachineLoad) HasData() bool {
	return l != nil && (l.CPU >= 0 || l.Mem >= 0 || l.DiskFree >= 0)
}

// Alerts returns the overload conditions currently tripped in l.
func (l *MachineLoad) Alerts() LoadAlert {
	if l == nil {
		return 0
	}
	var a LoadAlert
	if l.CPUPegged {
		a |= LoadAlertCPU
	}
	if l.Mem > LoadMemWarn {
		a |= LoadAlertMem
	}
	if l.DiskFree >= 0 && l.DiskFree < LoadDiskFreeWarn {
		a |= LoadAlertDisk
	}
	return a
}

// LoadTracker turns periodic CPU, memory and disk readings into a
// MachineLoad, tracking whether CPU has stayed pegged for LoadCPUWindow.
type LoadTracker struct {
	cpuHighSince time.Time
}

// Update records a reading taken at now and returns the resulting MachineLoad.
func (t *LoadTracker) Update(cpu, mem, diskFree int, now time.Time) MachineLoad {
	pegged := false
	if cpu >= LoadCPUWarn {
		if t.cpuHighSince.IsZero() || now.Before(t.cpuHighSince) {
			t.cpuHighSince = now
		}
		pegged = now.Sub(t.cpuHighSince) >= LoadCPUWindow
	} else {
		t.cpuHighSince = time.Time{}
	}
	return MachineLoad{
		CPU:       cpu,
		Mem:       mem,
		DiskFree:  diskFree,
		CPUPegged: pegged,
	}
}
