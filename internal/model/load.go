package model

import "time"

// Overload warning thresholds and strip settings for a machine's load reading.
const (
	LoadYellow       = 80          // percent at or above which CPU, memory or disk used turns yellow
	LoadCPUWarn      = 95          // CPU use percent considered pegged
	LoadCPUWindow    = time.Minute // how long CPU must stay pegged to warn
	LoadMemWarn      = 90          // memory use percent above which to warn
	LoadDiskFreeWarn = 5           // free disk percent below which to warn
	LoadHistoryLen   = 60          // readings kept per machine (5 minutes at 5 seconds each)
)

// LoadLevel is the visual severity of one load metric.
type LoadLevel uint8

const (
	LoadNormal   LoadLevel = iota // neutral gray
	LoadCaution                   // yellow, 80% and up
	LoadCritical                  // red, at the overload warning limit
)

// LoadUserKind classifies a top CPU user in MachineLoadDetail.
type LoadUserKind uint8

const (
	LoadUserOther  LoadUserKind = iota // everything else
	LoadUserTab                        // process tree owned by a pitwall tab
	LoadUserAgent                      // coding agent running outside pitwall
	LoadUserApp                        // desktop app or user service
	LoadUserSystem                     // kernel threads and system services
)

// LoadUser is one top CPU user on a machine, grouped by pitwall tab or agent
// where possible. It never carries command-line arguments.
type LoadUser struct {
	Kind        LoadUserKind
	Name        string  // fallback tab title, repo, app name or "System"
	Agent       string  // agent name when known ("claude", "codex"...)
	WorkspaceID string  // pitwall tab id for LoadUserTab, "" otherwise
	PaneID      string  // pitwall pane id for LoadUserTab, "" otherwise
	CPUPct      float64 // busy percent of the whole machine (0 to 100)
	MemBytes    uint64  // resident memory in bytes
}

// MachineLoadDetail holds the extra readings shown in a machine's hover card.
// Older daemons leave MachineLoad.Detail nil.
type MachineLoadDetail struct {
	PerCore        []int      // busy percent (0 to 100) per logical CPU
	LoadAvg        [3]float64 // 1, 5 and 15 minute load averages
	MemUsedBytes   uint64
	MemTotalBytes  uint64
	SwapUsedBytes  uint64
	SwapTotalBytes uint64
	DiskUsedBytes  uint64
	DiskTotalBytes uint64
	DiskMount      string     // mount point measured ("/" or home directory)
	TopUsers       []LoadUser // busiest CPU users first
}

// MachineLoad is a daemon's latest reading of its machine: CPU use, memory
// use and free disk space as whole percents (0 to 100), or -1 when a metric
// is unknown. CPUPegged is true once CPU use has stayed at or above
// LoadCPUWarn for LoadCPUWindow.
type MachineLoad struct {
	CPU       int
	Mem       int
	DiskFree  int
	CPUPegged bool
	Seq       uint64             // increments on each sample tick; 0 from older daemons
	Detail    *MachineLoadDetail // nil from older daemons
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

// HasDetail reports whether l carries hover card detail from a daemon at
// MachineLoadDetailLevel or newer.
func (l *MachineLoad) HasDetail() bool {
	if l == nil || l.Detail == nil {
		return false
	}
	d := l.Detail
	return len(d.PerCore) > 0 || d.MemTotalBytes > 0 || d.DiskTotalBytes > 0 || len(d.TopUsers) > 0
}

// DiskUsed returns disk used as a whole percent (0 to 100), or -1 when free
// disk space is unknown.
func (l *MachineLoad) DiskUsed() int {
	if l == nil || l.DiskFree < 0 {
		return -1
	}
	return max(0, min(100, 100-l.DiskFree))
}

// CPULevel returns the color level of l's CPU reading: red when pegged at the
// warning limit, yellow from 80%, neutral gray below.
func (l *MachineLoad) CPULevel() LoadLevel {
	if l == nil || l.CPU < 0 {
		return LoadNormal
	}
	if l.CPUPegged {
		return LoadCritical
	}
	if l.CPU >= LoadYellow {
		return LoadCaution
	}
	return LoadNormal
}

// MemLevel returns the color level of l's memory reading: red over 90%, yellow
// from 80%, neutral gray below.
func (l *MachineLoad) MemLevel() LoadLevel {
	if l == nil || l.Mem < 0 {
		return LoadNormal
	}
	if l.Mem > LoadMemWarn {
		return LoadCritical
	}
	if l.Mem >= LoadYellow {
		return LoadCaution
	}
	return LoadNormal
}

// DiskLevel returns the color level of l's disk used reading: red when free
// disk drops under 5% (over 95% used), yellow from 80% used, neutral gray below.
func (l *MachineLoad) DiskLevel() LoadLevel {
	if l == nil || l.DiskFree < 0 {
		return LoadNormal
	}
	if l.DiskFree < LoadDiskFreeWarn {
		return LoadCritical
	}
	if l.DiskUsed() >= LoadYellow {
		return LoadCaution
	}
	return LoadNormal
}

// LoadRing keeps the last LoadHistoryLen CPU readings (0 to 100) for one
// machine, oldest first.
type LoadRing struct {
	vals  [LoadHistoryLen]int
	head  int
	count int
}

// Push adds one CPU reading, clamped to 0..100. Negative values are ignored.
func (r *LoadRing) Push(cpu int) {
	if cpu < 0 {
		return
	}
	r.vals[r.head] = min(100, cpu)
	r.head = (r.head + 1) % LoadHistoryLen
	if r.count < LoadHistoryLen {
		r.count++
	}
}

// Len reports how many readings are stored, up to LoadHistoryLen.
func (r *LoadRing) Len() int { return r.count }

// Values appends the stored readings in chronological order (oldest first) to
// dst and returns the result.
func (r *LoadRing) Values(dst []int) []int {
	if r.count == 0 {
		return dst[:0]
	}
	start := (r.head - r.count + LoadHistoryLen) % LoadHistoryLen
	out := dst[:0]
	for i := range r.count {
		out = append(out, r.vals[(start+i)%LoadHistoryLen])
	}
	return out
}

// Reset drops all stored readings.
func (r *LoadRing) Reset() {
	r.head, r.count = 0, 0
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
