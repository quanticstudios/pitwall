package daemon

import (
	"cmp"
	"context"
	"log"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// loadPoll is how often the daemon samples CPU, memory and free disk on its
// machine.
const loadPoll = 5 * time.Second

// loadErrs caps sampler error logs to one line a minute.
var loadErrs = logs.Limiter{Every: time.Minute}

// cpuTicks is one CPU counter pair from Linux /proc/stat.
type cpuTicks struct {
	total uint64
	idle  uint64
}

// parseProcStat parses the aggregate "cpu ..." line from Linux /proc/stat.
// Fields after steal (guest, guest_nice) are already included in user and nice.
func parseProcStat(data string) (cpuTicks, bool) {
	all, _, ok := parseProcStatAll(data)
	return all, ok
}

// Adapted from sector: sample/cpu_linux.go

// parseProcStatAll parses the aggregate "cpu" line and every "cpuN" line from
// Linux /proc/stat, indexed by logical CPU number.
func parseProcStatAll(data string) (all cpuTicks, per []cpuTicks, ok bool) {
	parseFields := func(fields []string) (cpuTicks, bool) {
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
	for line := range strings.Lines(data) {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "cpu") {
			continue
		}
		if fields[0] == "cpu" {
			t, valid := parseFields(fields)
			if !valid {
				return cpuTicks{}, nil, false
			}
			all, ok = t, true
			continue
		}
		idx, err := strconv.Atoi(fields[0][3:])
		if err != nil || idx < 0 {
			continue
		}
		t, valid := parseFields(fields)
		if !valid {
			continue
		}
		for len(per) <= idx {
			per = append(per, cpuTicks{})
		}
		per[idx] = t
	}
	return all, per, ok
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
// /proc/meminfo, or -1 if MemTotal is missing or zero.
func parseProcMeminfo(data string) int {
	pct, _, _, _, _ := parseProcMeminfoDetail(data)
	return pct
}

// Adapted from sector: sample/sample_linux.go

// parseProcMeminfoDetail returns memory use percent (0..100 or -1) plus memory
// and swap used and total in bytes from Linux /proc/meminfo. Prefers
// MemAvailable and falls back to MemFree + Buffers + Cached + SReclaimable. Any
// measured share strictly above LoadMemWarn reports at least LoadMemWarn+1 so
// rounding does not hide an overload.
func parseProcMeminfoDetail(data string) (pct int, usedBytes, totalBytes, swapUsedBytes, swapTotalBytes uint64) {
	var total, avail, free, buffers, cached, reclaim, swapTotal, swapFree uint64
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
		case "SwapTotal":
			swapTotal = v
		case "SwapFree":
			swapFree = v
		}
	}
	if !hasTotal || total == 0 {
		return -1, 0, 0, 0, 0
	}
	if !hasAvail {
		avail = free + buffers + cached + reclaim
	}
	used := uint64(0)
	if total > avail {
		used = total - avail
	}
	usedPct := float64(used) * 100 / float64(total)
	pct = int(math.Round(usedPct))
	if usedPct > float64(model.LoadMemWarn) && pct <= model.LoadMemWarn {
		pct = model.LoadMemWarn + 1
	}
	swapUsed := uint64(0)
	if swapTotal > swapFree {
		swapUsed = swapTotal - swapFree
	}
	return max(0, min(100, pct)), used * 1024, total * 1024, swapUsed * 1024, swapTotal * 1024
}

// Adapted from sector: sample/sample_linux.go

// parseProcLoadavg parses the 1, 5 and 15 minute load averages from /proc/loadavg.
func parseProcLoadavg(data string) [3]float64 {
	var out [3]float64
	for i, f := range strings.Fields(data) {
		if i == 3 {
			break
		}
		out[i], _ = strconv.ParseFloat(f, 64)
	}
	return out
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

// diskUsage is one filesystem reading for MachineLoad and its hover card.
type diskUsage struct {
	freePct    int
	usedBytes  uint64
	totalBytes uint64
	mount      string
}

// paneLoadOwner identifies the pitwall tab owning a PTY session id.
type paneLoadOwner struct {
	paneID      string
	workspaceID string
	tabName     string
	agent       string
}

// loadSampler keeps CPU counter state, sustained-CPU tracking and optional
// detail readers across ticks.
type loadSampler struct {
	readStat    func() (string, error)
	readMeminfo func() (string, error)
	readDisk    func() diskUsage
	readLoadavg func() (string, error)
	readProcs   func(owners map[int]paneLoadOwner, threads int) []model.LoadUser
	owners      func() map[int]paneLoadOwner

	hasCPU  bool
	prevCPU cpuTicks
	prevPer []cpuTicks
	tracker model.LoadTracker
	seq     uint64
}

func newLoadSampler(readStat, readMeminfo func() (string, error), readDisk func() int) *loadSampler {
	var diskFn func() diskUsage
	if readDisk != nil {
		diskFn = func() diskUsage { return diskUsage{freePct: readDisk()} }
	}
	return &loadSampler{readStat: readStat, readMeminfo: readMeminfo, readDisk: diskFn}
}

func (s *loadSampler) sample(now time.Time) (model.MachineLoad, error) {
	cpu := -1
	var perCore []int
	threads := 0
	var firstErr error
	if s.readStat != nil {
		if raw, err := s.readStat(); err == nil {
			if all, per, ok := parseProcStatAll(raw); ok {
				threads = len(per)
				if s.hasCPU {
					cpu = cpuBusyPercent(s.prevCPU, all)
					if len(per) > 0 && len(s.prevPer) > 0 {
						perCore = make([]int, len(per))
						for i := range per {
							if i < len(s.prevPer) {
								if p := cpuBusyPercent(s.prevPer[i], per[i]); p >= 0 {
									perCore[i] = p
								}
							}
						}
					}
				}
				s.prevCPU, s.prevPer, s.hasCPU = all, per, true
			}
		} else {
			firstErr = err
		}
	}
	mem := -1
	var memUsed, memTotal, swapUsed, swapTotal uint64
	if s.readMeminfo != nil {
		if raw, err := s.readMeminfo(); err == nil {
			mem, memUsed, memTotal, swapUsed, swapTotal = parseProcMeminfoDetail(raw)
		} else if firstErr == nil {
			firstErr = err
		}
	}
	du := diskUsage{freePct: -1}
	if s.readDisk != nil {
		du = s.readDisk()
	}
	load := s.tracker.Update(cpu, mem, du.freePct, now)
	if !load.HasData() && firstErr != nil {
		return model.MachineLoad{CPU: -1, Mem: -1, DiskFree: -1}, firstErr
	}
	s.seq++
	load.Seq = s.seq

	var loadAvg [3]float64
	if s.readLoadavg != nil {
		if raw, err := s.readLoadavg(); err == nil {
			loadAvg = parseProcLoadavg(raw)
		}
	}
	var topUsers []model.LoadUser
	if s.readProcs != nil {
		var owners map[int]paneLoadOwner
		if s.owners != nil {
			owners = s.owners()
		}
		if threads == 0 {
			threads = runtime.NumCPU()
		}
		topUsers = s.readProcs(owners, threads)
	}
	d := &model.MachineLoadDetail{
		PerCore:        perCore,
		LoadAvg:        loadAvg,
		MemUsedBytes:   memUsed,
		MemTotalBytes:  memTotal,
		SwapUsedBytes:  swapUsed,
		SwapTotalBytes: swapTotal,
		DiskUsedBytes:  du.usedBytes,
		DiskTotalBytes: du.totalBytes,
		DiskMount:      du.mount,
		TopUsers:       topUsers,
	}
	if len(d.PerCore) > 0 || d.MemTotalBytes > 0 || d.DiskTotalBytes > 0 || len(d.TopUsers) > 0 {
		load.Detail = d
	}
	return load, nil
}

// paneLoadOwners snapshots live panes mapped by their PTY session id so the
// load process scanner can group processes by pitwall tab.
func (d *Daemon) paneLoadOwners() map[int]paneLoadOwner {
	type unresolved struct {
		fg    int
		p     foregrounder
		owner paneLoadOwner
	}
	d.mu.Lock()
	wsTitle := make(map[string]string, len(d.st.Workspaces))
	for _, ws := range d.st.Workspaces {
		title := cmp.Or(ws.Label, ws.Name)
		if ws.NameSet {
			title = ws.Name
		}
		wsTitle[ws.ID] = title
	}
	paneAgent := map[string]string{}
	for _, a := range d.st.Activities {
		if a.PaneID != "" && a.Provider != "" {
			paneAgent[a.PaneID] = string(a.Provider)
		}
	}
	out := make(map[int]paneLoadOwner, len(d.st.Panes))
	var need []unresolved
	for _, sp := range d.st.Panes {
		if sp.Exited {
			continue
		}
		ag := string(sp.Provider)
		if ag == "" {
			ag = paneAgent[sp.ID]
		}
		o := paneLoadOwner{
			paneID:      sp.ID,
			workspaceID: sp.WorkspaceID,
			tabName:     wsTitle[sp.WorkspaceID],
			agent:       ag,
		}
		if det := d.live.det[sp.ID]; det != nil && det.sid > 0 {
			out[det.sid] = o
			continue
		}
		fg := d.live.fg[sp.ID]
		f, _ := d.panes[sp.ID].(foregrounder)
		if fg > 0 || f != nil {
			need = append(need, unresolved{fg: fg, p: f, owner: o})
		}
	}
	d.mu.Unlock()
	for _, u := range need {
		fg := u.fg
		if fg <= 0 && u.p != nil {
			fg = u.p.Foreground()
		}
		if fg > 0 {
			if sid := sessionOf(fg); sid > 0 {
				out[sid] = u.owner
			}
		}
	}
	return out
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

func loadDetailEqual(a, b *model.MachineLoadDetail) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.LoadAvg == b.LoadAvg &&
		a.MemUsedBytes == b.MemUsedBytes &&
		a.MemTotalBytes == b.MemTotalBytes &&
		a.SwapUsedBytes == b.SwapUsedBytes &&
		a.SwapTotalBytes == b.SwapTotalBytes &&
		a.DiskUsedBytes == b.DiskUsedBytes &&
		a.DiskTotalBytes == b.DiskTotalBytes &&
		a.DiskMount == b.DiskMount &&
		slices.Equal(a.PerCore, b.PerCore) &&
		slices.Equal(a.TopUsers, b.TopUsers)
}

func loadMetricsEqual(a, b *model.MachineLoad) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.CPU == b.CPU &&
		a.Mem == b.Mem &&
		a.DiskFree == b.DiskFree &&
		a.CPUPegged == b.CPUPegged
}

func loadEqual(a, b *model.MachineLoad) bool {
	return loadMetricsEqual(a, b) && (a == nil || a.Seq == b.Seq && loadDetailEqual(a.Detail, b.Detail))
}

// setLoad stores load in d.st.Load and sends it to GUI clients when the
// reading changed: a proto.LoadMsg to one at LoadLevel, a whole StateMsg to
// an older one. Stored values are never mutated in place so d.snapshot can share
// the pointer safely. It skips d.changed so load ticks never rewrite state.json
// or bump State.Version.
func (d *Daemon) setLoad(load model.MachineLoad) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing {
		return
	}
	var next *model.MachineLoad
	if load.HasData() {
		next = &load
	}
	prev := d.st.Load
	if loadEqual(prev, next) {
		return
	}
	d.st.Load = next
	for c := range d.clients {
		if c.level < proto.LoadLevel {
			c.push(func() { c.state = true })
			continue
		}
		c.push(func() {
			if c.state {
				return // the pending StateMsg carries the new Load
			}
			for i, m := range c.msgs {
				if _, ok := m.(proto.LoadMsg); ok {
					c.msgs[i] = proto.LoadMsg{Load: next} // a slow GUI gets the newest, never a backlog
					return
				}
			}
			c.msgs = append(c.msgs, proto.LoadMsg{Load: next})
		})
	}
	if loadMetricsEqual(prev, next) {
		return
	}
	for s := range d.listSinks {
		if sink, ok := s.(interface{ LoadChanged() }); ok {
			sink.LoadChanged()
		}
	}
}
