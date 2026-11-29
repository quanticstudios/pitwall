package daemon

import (
	"context"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
)

// loadPoll is how often the daemon samples CPU, memory and free disk on its
// machine.
const loadPoll = 5 * time.Second

// loadErrs caps sampler error logs to one line a minute.
var loadErrs = logs.Limiter{Every: time.Minute}

// cpuTicks is the aggregate CPU counter pair from the first line of /proc/stat.
type cpuTicks struct {
	total uint64
	idle  uint64
}

// parseProcStat parses the aggregate "cpu ..." line from Linux /proc/stat.
// Fields after steal (guest, guest_nice) are already included in user and nice.
func parseProcStat(data string) (cpuTicks, bool) {
	for line := range strings.Lines(data) {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "cpu" {
			continue
		}
		if len(fields) < 5 {
			return cpuTicks{}, false
		}
		var vals [8]uint64
		n := min(len(fields)-1, len(vals))
		for i := range n {
			v, err := strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				return cpuTicks{}, false
			}
			vals[i] = v
		}
		// user(0) nice(1) system(2) idle(3) iowait(4) irq(5) softirq(6) steal(7)
		idle := vals[3] + vals[4]
		nonIdle := vals[0] + vals[1] + vals[2] + vals[5] + vals[6] + vals[7]
		return cpuTicks{total: idle + nonIdle, idle: idle}, true
	}
	return cpuTicks{}, false
}

// cpuBusyPercent computes whole busy percent (0..100) between two /proc/stat
// readings, or -1 if total did not advance. Truncating toward zero ensures
// values below LoadCPUWarn (such as 94.7%) do not round up into a warning.
func cpuBusyPercent(prev, cur cpuTicks) int {
	if cur.total <= prev.total {
		return -1
	}
	dTotal := cur.total - prev.total
	var dIdle uint64
	if cur.idle > prev.idle {
		dIdle = min(cur.idle-prev.idle, dTotal)
	}
	busy := dTotal - dIdle
	pct := int(float64(busy) * 100 / float64(dTotal))
	return max(0, min(100, pct))
}

// parseProcMeminfo returns memory use as a whole percent (0..100) from Linux
// /proc/meminfo, or -1 if MemTotal is missing or zero. Prefers MemAvailable
// and falls back to MemFree + Buffers + Cached + SReclaimable. Any measured
// share strictly above LoadMemWarn reports at least LoadMemWarn+1 so rounding
// does not hide an overload.
func parseProcMeminfo(data string) int {
	var total, avail, free, buffers, cached, reclaim uint64
	var hasTotal, hasAvail bool
	for line := range strings.Lines(data) {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "MemTotal":
			total, hasTotal = v, true
		case "MemAvailable":
			avail, hasAvail = v, true
		case "MemFree":
			free = v
		case "Buffers":
			buffers = v
		case "Cached":
			cached = v
		case "SReclaimable":
			reclaim = v
		}
	}
	if !hasTotal || total == 0 {
		return -1
	}
	if !hasAvail {
		avail = free + buffers + cached + reclaim
	}
	used := uint64(0)
	if total > avail {
		used = total - avail
	}
	usedPct := float64(used) * 100 / float64(total)
	pct := int(math.Round(usedPct))
	if usedPct > float64(model.LoadMemWarn) && pct <= model.LoadMemWarn {
		pct = model.LoadMemWarn + 1
	}
	return max(0, min(100, pct))
}

// diskFreePercent returns free space available to unprivileged users as a whole
// percent (0..100), or -1 if total blocks is zero. Truncating toward zero
// ensures values below LoadDiskFreeWarn (such as 4.8%) still trigger a warning.
func diskFreePercent(blocks, bavail uint64) int {
	if blocks == 0 {
		return -1
	}
	avail := min(bavail, blocks)
	pct := int(float64(avail) * 100 / float64(blocks))
	return max(0, min(100, pct))
}

// loadSampler keeps CPU counter state and sustained-CPU tracking across ticks.
type loadSampler struct {
	readStat    func() (string, error)
	readMeminfo func() (string, error)
	readDisk    func() int

	hasCPU  bool
	prevCPU cpuTicks
	tracker model.LoadTracker
}

func newLoadSampler(readStat, readMeminfo func() (string, error), readDisk func() int) *loadSampler {
	return &loadSampler{readStat: readStat, readMeminfo: readMeminfo, readDisk: readDisk}
}

func (s *loadSampler) sample(now time.Time) (model.MachineLoad, error) {
	cpu := -1
	var firstErr error
	if s.readStat != nil {
		if raw, err := s.readStat(); err == nil {
			if cur, ok := parseProcStat(raw); ok {
				if s.hasCPU {
					cpu = cpuBusyPercent(s.prevCPU, cur)
				}
				s.prevCPU, s.hasCPU = cur, true
			}
		} else {
			firstErr = err
		}
	}
	mem := -1
	if s.readMeminfo != nil {
		if raw, err := s.readMeminfo(); err == nil {
			mem = parseProcMeminfo(raw)
		} else if firstErr == nil {
			firstErr = err
		}
	}
	disk := -1
	if s.readDisk != nil {
		disk = s.readDisk()
	}
	load := s.tracker.Update(cpu, mem, disk, now)
	if !load.HasData() && firstErr != nil {
		return model.MachineLoad{CPU: -1, Mem: -1, DiskFree: -1}, firstErr
	}
	return load, nil
}

// loadLoop samples the machine every LoadInterval (default loadPoll) until ctx
// ends and pushes updated load values to GUI clients without saving state.json.
func (d *Daemon) loadLoop(ctx context.Context) {
	iv := d.o.LoadInterval
	if iv <= 0 {
		iv = loadPoll
	}
	sampleOnce := func() {
		load, err := d.o.LoadSample(time.Now())
		if err != nil {
			if ok, held := loadErrs.Allow("load", time.Now()); ok {
				log.Printf("machine load: %q%s", err, heldNote(held))
			}
			d.setLoad(model.MachineLoad{CPU: -1, Mem: -1, DiskFree: -1})
			return
		}
		d.setLoad(load)
	}
	sampleOnce()
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sampleOnce()
		}
	}
}

// setLoad stores load in d.st.Load and wakes GUI clients when the reading
// changed. It skips d.changed so load ticks never rewrite state.json or bump
// State.Version.
func (d *Daemon) setLoad(load model.MachineLoad) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing {
		return
	}
	if !load.HasData() {
		if d.st.Load == nil {
			return
		}
		d.st.Load = nil
	} else {
		if d.st.Load != nil && *d.st.Load == load {
			return
		}
		v := load
		d.st.Load = &v
	}
	for c := range d.clients {
		c.push(func() { c.state = true })
	}
}
