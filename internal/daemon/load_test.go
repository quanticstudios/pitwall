package daemon

import (
	"errors"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func TestParseProcStat(t *testing.T) {
	// Standard 10-field Linux /proc/stat line: guest and guest_nice are
	// already counted inside user and nice and must not be added twice.
	raw := "cpu  100 10 40 800 50 5 5 10 99 88\ncpu0 50 5 20 400 25 2 3 5 50 44\n"
	got, ok := parseProcStat(raw)
	if !ok {
		t.Fatal("parseProcStat returned ok=false")
	}
	// idle = 800 + 50 = 850; nonIdle = 100 + 10 + 40 + 5 + 5 + 10 = 170; total = 1020
	if got.idle != 850 || got.total != 1020 {
		t.Fatalf("got %+v, want {total:1020 idle:850}", got)
	}

	// Minimal 4-field line (user nice system idle).
	min, ok := parseProcStat("cpu 20 0 30 50\n")
	if !ok || min.idle != 50 || min.total != 100 {
		t.Fatalf("minimal: got %+v ok=%v, want {total:100 idle:50}", min, ok)
	}

	// Missing or malformed cpu line.
	for _, bad := range []string{"", "intr 123\n", "cpu 1 2 3\n", "cpu a b c d\n"} {
		if _, ok := parseProcStat(bad); ok {
			t.Errorf("parseProcStat(%q) = ok, want false", bad)
		}
	}
}

func TestCPUBusyPercent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		prev, cur cpuTicks
		want      int
	}{
		{"half busy", cpuTicks{1000, 800}, cpuTicks{1200, 900}, 50},
		{"idle", cpuTicks{1000, 800}, cpuTicks{1200, 1000}, 0},
		{"pegged", cpuTicks{1000, 800}, cpuTicks{1200, 800}, 100},
		{"94.7% stays 94", cpuTicks{0, 0}, cpuTicks{1000, 53}, 94},
		{"95.0% hits 95", cpuTicks{0, 0}, cpuTicks{1000, 50}, 95},
		{"no advance", cpuTicks{1000, 800}, cpuTicks{1000, 800}, -1},
		{"counter wrap", cpuTicks{1000, 800}, cpuTicks{500, 400}, -1},
		{"idle jitter clamped", cpuTicks{1000, 800}, cpuTicks{1100, 790}, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cpuBusyPercent(tc.prev, tc.cur); got != tc.want {
				t.Errorf("cpuBusyPercent = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestParseProcMeminfo(t *testing.T) {
	// Standard MemAvailable path.
	raw := "MemTotal:       16000000 kB\nMemFree:         1000000 kB\nMemAvailable:    4000000 kB\nBuffers:          500000 kB\nCached:          2000000 kB\n"
	if got := parseProcMeminfo(raw); got != 75 {
		t.Fatalf("MemAvailable path = %d, want 75", got)
	}

	// Fallback when MemAvailable is absent: MemFree + Buffers + Cached + SReclaimable.
	fallback := "MemTotal:       1000000 kB\nMemFree:         100000 kB\nBuffers:          50000 kB\nCached:          100000 kB\nSReclaimable:     50000 kB\n"
	if got := parseProcMeminfo(fallback); got != 70 {
		t.Fatalf("fallback path = %d, want 70", got)
	}

	// Over 90% memory used (90.3% must still trigger >90 warning).
	high := "MemTotal: 1000000 kB\nMemAvailable: 70000 kB\n"
	if got := parseProcMeminfo(high); got != 93 {
		t.Fatalf("high mem = %d, want 93", got)
	}
	justOver := "MemTotal: 1000 kB\nMemAvailable: 97 kB\n" // 90.3% used
	if got := parseProcMeminfo(justOver); got <= model.LoadMemWarn {
		t.Fatalf("90.3%% used = %d, want > %d", got, model.LoadMemWarn)
	}
	exact90 := "MemTotal: 1000 kB\nMemAvailable: 100 kB\n" // 90.0% used
	if got := parseProcMeminfo(exact90); got != 90 {
		t.Fatalf("90.0%% used = %d, want 90", got)
	}

	// MemAvailable greater than MemTotal clamps to 0.
	clamped := "MemTotal: 1000 kB\nMemAvailable: 2000 kB\n"
	if got := parseProcMeminfo(clamped); got != 0 {
		t.Fatalf("clamped = %d, want 0", got)
	}

	// Missing or zero MemTotal returns -1.
	for _, bad := range []string{"", "MemTotal: 0 kB\n", "MemAvailable: 100 kB\n"} {
		if got := parseProcMeminfo(bad); got != -1 {
			t.Errorf("parseProcMeminfo(%q) = %d, want -1", bad, got)
		}
	}
}

func TestDiskFreePercent(t *testing.T) {
	for _, tc := range []struct {
		blocks, bavail uint64
		want           int
	}{
		{0, 0, -1},
		{1000, 0, 0},
		{1000, 40, 4},
		{1000, 48, 4}, // 4.8% free stays under 5% warning threshold
		{1000, 50, 5},
		{1000, 1000, 100},
		{1000, 1200, 100},
	} {
		if got := diskFreePercent(tc.blocks, tc.bavail); got != tc.want {
			t.Errorf("diskFreePercent(%d, %d) = %d, want %d", tc.blocks, tc.bavail, got, tc.want)
		}
	}
}

func TestLoadSampler(t *testing.T) {
	stats := []string{
		"cpu  100 0 0 900 0 0 0 0 0 0\n",
		"cpu  198 0 0 902 0 0 0 0 0 0\n", // 98% busy
		"cpu  296 0 0 904 0 0 0 0 0 0\n", // 98% busy
	}
	step := 0
	s := newLoadSampler(
		func() (string, error) {
			v := stats[min(step, len(stats)-1)]
			step++
			return v, nil
		},
		func() (string, error) { return "MemTotal: 1000 kB\nMemAvailable: 80 kB\n", nil },
		func() int { return 3 },
	)
	t0 := time.Unix(1_700_000_000, 0)
	first, err := s.sample(t0)
	if err != nil {
		t.Fatal(err)
	}
	// First sample establishes CPU baseline (-1), reports Mem and DiskFree immediately.
	if first.CPU != -1 || first.Mem != 92 || first.DiskFree != 3 || first.CPUPegged {
		t.Fatalf("first sample = %+v, want CPU=-1 Mem=92 DiskFree=3 CPUPegged=false", first)
	}
	second, err := s.sample(t0.Add(5 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if second.CPU != 98 || second.CPUPegged {
		t.Fatalf("second sample = %+v, want CPU=98 CPUPegged=false", second)
	}
	third, err := s.sample(t0.Add(65 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if third.CPU != 98 || !third.CPUPegged {
		t.Fatalf("third sample = %+v, want CPU=98 CPUPegged=true", third)
	}
}

func TestDaemonLoadLoop(t *testing.T) {
	var n atomic.Int32
	f := &fakes{statsCalls: map[string]int{}}
	d, sock, stop := runDaemon(t, f, func(o *Options) {
		o.LoadInterval = 15 * time.Millisecond
		o.LoadSample = func(time.Time) (model.MachineLoad, error) {
			k := int(n.Add(1))
			if k == 1 {
				return model.MachineLoad{CPU: 25, Mem: 50, DiskFree: 40}, nil
			}
			return model.MachineLoad{CPU: min(97, 90+k), Mem: 93, DiskFree: 3, CPUPegged: true}, nil
		}
	})
	defer stop()

	gui := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	load := gui.waitLoad("overloaded load", func(l *model.MachineLoad) bool {
		return l != nil && l.Mem == 93 && l.CPUPegged && l.DiskFree == 3
	})
	if load.CPU < 92 {
		t.Fatalf("got Load %+v, want CPU>=92", load)
	}
	// Clear any pending save from firstSession, then verify further load ticks
	// neither schedule a save nor bump State.Version.
	d.mu.Lock()
	d.savePending = false
	beforeVer := d.st.Version
	d.mu.Unlock()
	beforeTicks := n.Load()
	waitUntil(t, "more load ticks", func() bool { return n.Load() >= beforeTicks+3 })
	d.mu.Lock()
	afterVer, pending := d.st.Version, d.savePending
	d.mu.Unlock()
	if afterVer != beforeVer {
		t.Fatalf("load ticks bumped Version %d -> %d", beforeVer, afterVer)
	}
	if pending {
		t.Fatal("load ticks scheduled state.json save")
	}
}

func TestDaemonLoadClearsOnError(t *testing.T) {
	var fail atomic.Bool
	f := &fakes{statsCalls: map[string]int{}}
	_, sock, stop := runDaemon(t, f, func(o *Options) {
		o.LoadInterval = 15 * time.Millisecond
		o.LoadSample = func(time.Time) (model.MachineLoad, error) {
			if fail.Load() {
				return model.MachineLoad{CPU: -1, Mem: -1, DiskFree: -1}, errors.New("proc unavailable")
			}
			return model.MachineLoad{CPU: 30, Mem: 93, DiskFree: 40}, nil
		}
	})
	defer stop()

	gui := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	gui.waitLoad("initial load", func(l *model.MachineLoad) bool { return l != nil && l.Mem == 93 })
	fail.Store(true)
	gui.waitLoad("cleared load", func(l *model.MachineLoad) bool { return l == nil })
}

// waitLoad waits for a State.Load ok accepts, from a StateMsg or a LoadMsg.
func (c *testClient) waitLoad(what string, ok func(*model.MachineLoad) bool) *model.MachineLoad {
	c.t.Helper()
	var got *model.MachineLoad
	c.waitFor(what, func(m any) bool {
		switch m := m.(type) {
		case proto.StateMsg:
			got = m.State.Load
		case proto.LoadMsg:
			got = m.Load
		default:
			return false
		}
		return ok(got)
	})
	return got
}

// TestDaemonLoadMsgByLevel checks load-only ticks reach a GUI at LoadMsgLevel
// as LoadMsg alone, and one below it as StateMsg, as before.
func TestDaemonLoadMsgByLevel(t *testing.T) {
	var n atomic.Int64
	f := &fakes{statsCalls: map[string]int{}}
	_, sock, stop := runDaemon(t, f, func(o *Options) {
		o.LoadInterval = 15 * time.Millisecond
		o.LoadSample = func(time.Time) (model.MachineLoad, error) {
			return model.MachineLoad{CPU: 10, Mem: 20, DiskFree: 30, Seq: uint64(n.Add(1))}, nil
		}
	})
	defer stop()

	old := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.LoadMsgLevel - 1, Kind: "gui"})
	gui := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	gui.waitState("first state", func(model.State) bool { return true })
	first := gui.waitFor("a LoadMsg", func(m any) bool { _, ok := m.(proto.LoadMsg); return ok }).(proto.LoadMsg).Load.Seq
	states := 0
	gui.waitFor("three more LoadMsg", func(m any) bool {
		switch m := m.(type) {
		case proto.StateMsg:
			states++
		case proto.LoadMsg:
			return m.Load.Seq >= first+3
		}
		return false
	})
	if states != 0 {
		t.Errorf("a GUI at LoadMsgLevel got %d StateMsg for load-only ticks", states)
	}
	var seen uint64
	old.waitFor("older GUI's StateMsg load ticks", func(m any) bool {
		switch m := m.(type) {
		case proto.LoadMsg:
			t.Fatal("a GUI below LoadMsgLevel got a LoadMsg")
		case proto.StateMsg:
			if l := m.State.Load; l != nil {
				if seen == 0 {
					seen = l.Seq
				}
				return l.Seq >= seen+3
			}
		}
		return false
	})
}

// Hold the writer until the whole burst is queued, as on a slow GUI.
func loadBurst(t *testing.T, queue func(*Daemon, *client)) []any {
	t.Helper()
	d := fromState((&fakes{}).options(), model.State{})
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	b.SetReadDeadline(time.Now().Add(5 * time.Second))
	c := &client{conn: proto.NewConn(a), nc: a, level: proto.Level, wake: make(chan struct{}, 1)}
	d.clients[c] = struct{}{}
	queue(d, c)
	done := make(chan struct{})
	defer close(done)
	go d.writeLoop(c, done)
	gui := proto.NewConn(b)
	var got []any
	for {
		m, err := gui.Recv()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, m)
		// Once the first message arrives the writer has taken the batch.
		if len(got) == 1 {
			c.queue(proto.Error{Message: "after"})
		}
		if _, ok := m.(proto.Error); ok {
			return got[:len(got)-1]
		}
	}
}

func TestLoadMsgCoalesces(t *testing.T) {
	got := loadBurst(t, func(d *Daemon, c *client) {
		for seq := uint64(1); seq <= 3; seq++ {
			d.setLoad(model.MachineLoad{Seq: seq})
		}
	})
	if len(got) != 1 {
		t.Fatalf("got %d messages, want newest load alone", len(got))
	}
	if m, ok := got[0].(proto.LoadMsg); !ok || m.Load == nil || m.Load.Seq != 3 {
		t.Fatalf("got %T, want sample 3", got[0])
	}
}

func TestLoadMsgAcrossSync(t *testing.T) {
	got := loadBurst(t, func(d *Daemon, c *client) {
		d.setLoad(model.MachineLoad{Seq: 1})
		c.queue(proto.Sync{})
		d.setLoad(model.MachineLoad{Seq: 2})
		c.queue(proto.Sync{})
		d.setLoad(model.MachineLoad{Seq: 3})
	})
	if len(got) != 2 {
		t.Fatalf("got %d messages, want two Sync replies", len(got))
	}
	for i, m := range got {
		if s, ok := m.(proto.StateMsg); !ok || s.State.Load == nil || s.State.Load.Seq != 3 {
			t.Fatalf("reply %d: got %T, want StateMsg with sample 3", i, m)
		}
	}
}

func TestLoadMsgBehindStateDropped(t *testing.T) {
	got := loadBurst(t, func(d *Daemon, c *client) {
		d.setLoad(model.MachineLoad{Seq: 1})
		c.push(func() { c.state = true })
		d.setLoad(model.MachineLoad{Seq: 2})
	})
	if len(got) != 1 {
		t.Fatalf("got %d messages, want only the StateMsg", len(got))
	}
	if s, ok := got[0].(proto.StateMsg); !ok || s.State.Load == nil || s.State.Load.Seq != 2 {
		t.Fatalf("first message %#v, want a StateMsg with Load Seq 2", got[0])
	}
}

type loadObserver struct {
	follower
	changes int
}

func (s *loadObserver) LoadChanged() { s.changes++ }

func TestSidebarLoadOnlyWakesOnAggregateChanges(t *testing.T) {
	d := &Daemon{}
	sink := &loadObserver{}
	h := chatHub{d}
	h.WatchList(sink, true)
	load := model.MachineLoad{CPU: 10, Mem: 20, DiskFree: 30, Seq: 1}
	d.setLoad(load)
	load.Seq++
	d.setLoad(load)
	load.Detail = &model.MachineLoadDetail{PerCore: []int{20, 0}}
	d.setLoad(load)
	if sink.changes != 1 {
		t.Fatalf("sequence and detail changes woke the sidebar %d times, want one initial wake", sink.changes)
	}
	if latest := h.SidebarLoad(); latest.Seq != 2 || d.st.Load.Detail == nil {
		t.Fatalf("latest sample was not stored: %+v", d.st.Load)
	}
	for i, change := range []func(){
		func() { load.CPU++ },
		func() { load.Mem++ },
		func() { load.DiskFree++ },
		func() { load.CPUPegged = true },
		func() { load = model.MachineLoad{CPU: -1, Mem: -1, DiskFree: -1} },
	} {
		change()
		d.setLoad(load)
		if got, want := sink.changes, i+2; got != want {
			t.Errorf("aggregate change %d woke the sidebar %d times, want %d", i, got, want)
		}
	}
	d.setLoad(load)
	if sink.changes != 6 {
		t.Fatalf("repeated unavailable sample woke the sidebar: %d wakes", sink.changes)
	}
}

func TestDaemonLoadUnknownWhenNilSampler(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	_, sock, stop := runDaemon(t, f, func(o *Options) { o.LoadSample = nil })
	defer stop()
	gui := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	st := gui.waitState("initial", func(model.State) bool { return true })
	if st.Load != nil {
		t.Fatalf("got Load %+v with nil sampler, want nil", st.Load)
	}
}

func TestDefaultLoadSamplerLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		if defaultLoadSampler() != nil {
			t.Fatal("non-linux defaultLoadSampler should be nil")
		}
		return
	}
	fn := defaultLoadSampler()
	if fn == nil {
		t.Fatal("linux defaultLoadSampler is nil")
	}
	first, err := fn(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if first.Mem < 0 || first.Mem > 100 || first.DiskFree < 0 || first.DiskFree > 100 {
		t.Fatalf("unexpected linux sample: %+v", first)
	}
	if first.Detail == nil || first.Detail.MemTotalBytes == 0 || first.Detail.DiskTotalBytes == 0 {
		t.Fatalf("expected memory and disk totals in Detail: %+v", first.Detail)
	}
}

func TestLoadSamplerDetail(t *testing.T) {
	stats := []string{
		"cpu  100 0 0 900 0 0 0 0\ncpu0 50 0 0 450 0 0 0 0\ncpu1 50 0 0 450 0 0 0 0\n",
		"cpu  160 0 0 940 0 0 0 0\ncpu0 100 0 0 450 0 0 0 0\ncpu1 60 0 0 490 0 0 0 0\n",
	}
	step := 0
	s := &loadSampler{
		readStat: func() (string, error) {
			v := stats[min(step, len(stats)-1)]
			step++
			return v, nil
		},
		readMeminfo: func() (string, error) {
			return "MemTotal: 16777216 kB\nMemAvailable: 8388608 kB\nSwapTotal: 4194304 kB\nSwapFree: 3145728 kB\n", nil
		},
		readDisk: func() diskUsage {
			return diskUsage{freePct: 45, usedBytes: 550 << 30, totalBytes: 1000 << 30, mount: "/"}
		},
		readLoadavg: func() (string, error) { return "1.25 0.90 0.75 2/300 42\n", nil },
		readProcs: func(owners map[int]paneLoadOwner, threads int) []model.LoadUser {
			if threads != 2 {
				t.Errorf("threads = %d, want 2", threads)
			}
			return []model.LoadUser{{Kind: model.LoadUserTab, WorkspaceID: "w1", Name: "api-server", Agent: "claude", CPUPct: 40}}
		},
	}
	t0 := time.Unix(1_700_000_000, 0)
	first, err := s.sample(t0)
	if err != nil {
		t.Fatal(err)
	}
	if first.Seq != 1 || first.Detail == nil {
		t.Fatalf("first sample = %+v", first)
	}
	second, err := s.sample(t0.Add(5 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if second.Seq != 2 || second.CPU != 60 || second.Detail == nil {
		t.Fatalf("second sample = %+v", second)
	}
	d := second.Detail
	if len(d.PerCore) != 2 || d.PerCore[0] != 100 || d.PerCore[1] != 20 {
		t.Fatalf("PerCore = %v, want [100 20]", d.PerCore)
	}
	if d.MemTotalBytes != 16<<30 || d.MemUsedBytes != 8<<30 || d.SwapTotalBytes != 4<<30 || d.SwapUsedBytes != 1<<30 {
		t.Fatalf("mem/swap bytes = %+v", d)
	}
	if d.DiskUsedBytes != 550<<30 || d.DiskTotalBytes != 1000<<30 || d.DiskMount != "/" {
		t.Fatalf("disk bytes = %+v", d)
	}
	if d.LoadAvg != [3]float64{1.25, 0.9, 0.75} {
		t.Fatalf("LoadAvg = %v", d.LoadAvg)
	}
	if len(d.TopUsers) != 1 || d.TopUsers[0].WorkspaceID != "w1" {
		t.Fatalf("TopUsers = %+v", d.TopUsers)
	}
}

func TestDaemonLoadDetailWireAndPaneOwners(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	d, sock, stop := runDaemon(t, f, func(o *Options) {
		o.LoadInterval = 15 * time.Millisecond
		o.LoadSample = func(time.Time) (model.MachineLoad, error) {
			return model.MachineLoad{
				CPU:      42,
				Mem:      64,
				DiskFree: 35,
				Seq:      7,
				Detail: &model.MachineLoadDetail{
					PerCore:        []int{50, 34},
					LoadAvg:        [3]float64{2.1, 1.8, 1.4},
					MemUsedBytes:   20 << 30,
					MemTotalBytes:  32 << 30,
					SwapUsedBytes:  1 << 30,
					SwapTotalBytes: 8 << 30,
					DiskUsedBytes:  650 << 30,
					DiskTotalBytes: 1000 << 30,
					DiskMount:      "/",
					TopUsers: []model.LoadUser{
						{Kind: model.LoadUserTab, WorkspaceID: "w1", PaneID: "p1", Name: "api", Agent: "claude", CPUPct: 24.5, MemBytes: 2 << 30},
					},
				},
			}, nil
		}
	})
	defer stop()

	gui := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	load := gui.waitLoad("load detail", func(l *model.MachineLoad) bool {
		return l != nil && l.HasDetail() && l.Seq == 7
	})
	det := load.Detail
	if len(det.PerCore) != 2 || det.PerCore[0] != 50 || det.MemTotalBytes != 32<<30 || len(det.TopUsers) != 1 || det.TopUsers[0].Agent != "claude" {
		t.Fatalf("wire Detail = %+v", det)
	}

	// Verify paneLoadOwners resolves a pane's session ID to its tab and agent.
	d.mu.Lock()
	var paneID, wsID string
	for _, p := range d.st.Panes {
		paneID, wsID = p.ID, p.WorkspaceID
		break
	}
	if paneID == "" {
		d.mu.Unlock()
		t.Fatal("daemon has no pane")
	}
	d.st.Workspaces[0].Name = "my-tab"
	d.st.Workspaces[0].NameSet = true
	d.st.Panes[0].Provider = model.ProviderClaude
	if d.live.det == nil {
		d.live.det = map[string]*detected{}
	}
	d.live.det[paneID] = &detected{sid: 4242}
	d.mu.Unlock()

	owners := d.paneLoadOwners()
	got, ok := owners[4242]
	if !ok || got.paneID != paneID || got.workspaceID != wsID || got.tabName != "my-tab" || got.agent != "claude" {
		t.Fatalf("paneLoadOwners[4242] = %+v (ok=%v)", got, ok)
	}
}
