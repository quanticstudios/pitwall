package daemon

import (
	"errors"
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
	st := gui.waitState("overloaded load", func(s model.State) bool {
		return s.Load != nil && s.Load.Mem == 93 && s.Load.CPUPegged && s.Load.DiskFree == 3
	})
	if st.Load.CPU < 92 {
		t.Fatalf("got Load %+v, want CPU>=92", st.Load)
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
	gui.waitState("initial load", func(s model.State) bool { return s.Load != nil && s.Load.Mem == 93 })
	fail.Store(true)
	gui.waitState("cleared load", func(s model.State) bool { return s.Load == nil })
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
}
