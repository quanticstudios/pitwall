package sidebar

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func loadTestState(load *model.MachineLoad) model.State {
	return model.State{
		Sessions: []model.Session{{ID: "s1", Name: "work"}},
		Workspaces: []model.Workspace{
			{ID: "w1", SessionID: "s1", Name: "api-server", NameSet: true},
			{ID: "w2", SessionID: "s1", Name: "sidebar-ui", NameSet: true},
		},
		Panes: []model.Pane{
			{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
			{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderCodex},
		},
		Activities: []model.Activity{
			{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateWorking},
		},
		Load: load,
	}
}

func sampleLoadDetail(overloaded bool) *model.MachineLoadDetail {
	gb := func(v float64) uint64 { return uint64(v * float64(uint64(1)<<30)) }
	cores := []int{69, 45, 57, 64, 57, 54, 37, 70, 12, 24, 31, 18, 42, 29, 15, 38}
	memUsed := gb(18.4)
	swapUsed := gb(1.2)
	avg := [3]float64{4.2, 3.8, 3.1}
	users := []model.LoadUser{
		{Kind: model.LoadUserTab, WorkspaceID: "w1", PaneID: "p1", Name: "fallback-name", Agent: "claude", CPUPct: 28.4, MemBytes: gb(3.2)},
		{Kind: model.LoadUserTab, WorkspaceID: "w2", PaneID: "p2", Name: "sidebar-ui", Agent: "codex", CPUPct: 14.2, MemBytes: gb(1.4)},
		{Kind: model.LoadUserAgent, Name: "sector", Agent: "claude", CPUPct: 6.5, MemBytes: uint64(820 << 20)},
		{Kind: model.LoadUserApp, Name: "Chromium", CPUPct: 4.1, MemBytes: gb(2.5)},
		{Kind: model.LoadUserSystem, Name: "System", CPUPct: 1.8, MemBytes: uint64(640 << 20)},
	}
	if overloaded {
		cores = []int{98, 97, 99, 95, 96, 98, 94, 99, 92, 97, 96, 98, 95, 99, 94, 97}
		memUsed = gb(29.8)
		swapUsed = gb(6.9)
		avg = [3]float64{18.4, 15.2, 11.7}
		users[0].CPUPct = 58.0
		users[1].CPUPct = 27.5
	}
	return &model.MachineLoadDetail{
		PerCore:        cores,
		LoadAvg:        avg,
		MemUsedBytes:   memUsed,
		MemTotalBytes:  32 << 30,
		SwapUsedBytes:  swapUsed,
		SwapTotalBytes: 8 << 30,
		DiskUsedBytes:  481 << 30,
		DiskTotalBytes: 929 << 30,
		DiskMount:      "/",
		TopUsers:       users,
	}
}

func demoTraceHistory(base, amp float64, cur int, pegged, spike bool) []int {
	pts := make([]int, model.LoadHistoryLen)
	for i := range pts {
		x := math.Sin(float64(i)*12.9898+base) * 43758.5453
		noise := x - math.Floor(x)
		v := base + math.Sin(float64(i)/6)*amp*0.6 + (noise-0.5)*amp
		if spike && i > 22 && i < 27 {
			v += 22
		}
		if pegged && i >= 44 {
			v = 95 + noise*4
		}
		pts[i] = max(0, min(100, int(math.Round(v))))
	}
	for i := 50; i < len(pts); i++ {
		f := float64(i-49) / 10
		pts[i] = max(0, min(100, int(math.Round(float64(pts[i])+float64(cur-pts[i])*f))))
	}
	pts[len(pts)-1] = cur
	return pts
}

func collectSemantics(r *input.Router) []string {
	var out []string
	var walk func([]input.SemanticNode)
	walk = func(nodes []input.SemanticNode) {
		for _, n := range nodes {
			out = append(out, n.Desc.Label)
			walk(n.Children)
		}
	}
	walk(r.AppendSemantics(nil))
	return out
}

func TestSidebarLoadHiddenWhenUnknown(t *testing.T) {
	st := loadTestState(nil) // older peer or non-Linux
	var s Sidebar
	got := labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s1", "w1") }, 288, time.Now())
	for _, bad := range []string{"cpu, 5 min", "mem", "disk used", "This machine"} {
		if slices.Contains(got, bad) {
			t.Errorf("nil load showed %q in %q", bad, got)
		}
	}
}

func TestSidebarLoadSingleAndMultiHost(t *testing.T) {
	now := time.Now()
	st := loadTestState(&model.MachineLoad{CPU: 24, Mem: 61, DiskFree: 42})
	var s Sidebar
	got := labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s1", "w1") }, 288, now)
	for _, want := range []string{"cpu, 5 min", "mem", "disk used", "local", "24%", "61%", "58%"} {
		if !slices.Contains(got, want) {
			t.Errorf("single machine missing %q in %q", want, got)
		}
	}

	// Multi-host: local and box connected (box overloaded), old peer sends nil
	// (omitted), gpu is offline and shows "not connected" without stale numbers.
	s = Sidebar{
		Hosts: []HostInfo{
			{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 18, Mem: 52, DiskFree: 48}},
			{Name: "box", Up: true, Load: &model.MachineLoad{CPU: 97, Mem: 94, DiskFree: 3, CPUPegged: true}},
			{Name: "old", Up: true},
			{Name: "gpu", Up: false, Load: &model.MachineLoad{CPU: 99, Mem: 99, DiskFree: 1, CPUPegged: true}},
		},
	}
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s1", "w1") }, 288, now)
	for _, want := range []string{"cpu, 5 min", "local", "18%", "52%", "box", "97%", "94%", "CPU 97% · Mem 94% · Disk 3% free", "gpu", "not connected"} {
		if !slices.Contains(got, want) {
			t.Errorf("multi-host missing %q in %q", want, got)
		}
	}
	for _, bad := range []string{"99%", "1%"} {
		if slices.Contains(got, bad) {
			t.Errorf("offline host load leaked %q in %q", bad, got)
		}
	}
}

func TestSidebarLoadHistoryRing(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	var s Sidebar
	var r input.Router
	var ops op.Ops
	draw := func(st *model.State, now time.Time) {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(288, 600)), Now: now}
		s.Layout(gtx, theme.Dark(), st, "s1", "w1")
		r.Frame(&ops)
	}

	// Push 70 samples with incrementing Seq; duplicate frames with same Seq do not double-push.
	for i := range 70 {
		st := loadTestState(&model.MachineLoad{CPU: i, Mem: 50, DiskFree: 50, Seq: uint64(i + 1)})
		draw(&st, t0.Add(time.Duration(i)*5*time.Second))
		draw(&st, t0.Add(time.Duration(i)*5*time.Second+16*time.Millisecond)) // repaint at 60fps
	}
	got := s.loadHistoryValues("")
	if len(got) != model.LoadHistoryLen {
		t.Fatalf("history len = %d, want %d", len(got), model.LoadHistoryLen)
	}
	if got[0] != 10 || got[len(got)-1] != 69 {
		t.Fatalf("history bounds = [%d..%d], want [10..69]", got[0], got[len(got)-1])
	}

	// Older peer (Seq == 0) records on 5s ticks even when CPU stays flat.
	s = Sidebar{}
	stOld := loadTestState(&model.MachineLoad{CPU: 12, Mem: 40, DiskFree: 60})
	draw(&stOld, t0)
	draw(&stOld, t0.Add(1*time.Second)) // too soon: no push
	draw(&stOld, t0.Add(5*time.Second)) // 5s elapsed: push
	if got := s.loadHistoryValues(""); len(got) != 2 || got[0] != 12 || got[1] != 12 {
		t.Fatalf("older peer history = %v, want [12 12]", got)
	}
}

func TestSidebarLoadSettingModes(t *testing.T) {
	now := time.Now()
	healthy := loadTestState(&model.MachineLoad{CPU: 15, Mem: 50, DiskFree: 50, Seq: 1})
	hot := loadTestState(&model.MachineLoad{CPU: 97, Mem: 93, DiskFree: 50, CPUPegged: true, Seq: 2})

	// "off": no strip and no warning card even when overloaded.
	s := Sidebar{MachineLoad: config.MachineLoadOff}
	got := labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &hot, "s1", "w1") }, 288, now)
	for _, bad := range []string{"cpu, 5 min", "local", "97%", "Memory 93%"} {
		if slices.Contains(got, bad) {
			t.Errorf("machine_load=off showed %q in %q", bad, got)
		}
	}

	// "warn": hidden while healthy, still records history, shows when overloaded, hides again when clear.
	s = Sidebar{MachineLoad: config.MachineLoadWarn}
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &healthy, "s1", "w1") }, 288, now)
	if slices.Contains(got, "cpu, 5 min") {
		t.Fatalf("machine_load=warn showed strip when healthy: %q", got)
	}
	if hist := s.loadHistoryValues(""); len(hist) != 1 || hist[0] != 15 {
		t.Fatalf("machine_load=warn did not record background history: %v", hist)
	}
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &hot, "s1", "w1") }, 288, now.Add(5*time.Second))
	for _, want := range []string{"cpu, 5 min", "97%", "93%"} {
		if !slices.Contains(got, want) {
			t.Errorf("machine_load=warn missing %q when overloaded: %q", want, got)
		}
	}
	clearSt := loadTestState(&model.MachineLoad{CPU: 20, Mem: 50, DiskFree: 50, Seq: 3})
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &clearSt, "s1", "w1") }, 288, now.Add(10*time.Second))
	if slices.Contains(got, "cpu, 5 min") {
		t.Fatalf("machine_load=warn stayed visible after overload cleared: %q", got)
	}
}

func TestSidebarLoadRightClickHide(t *testing.T) {
	now := time.Now()
	st := loadTestState(&model.MachineLoad{CPU: 20, Mem: 50, DiskFree: 50, Seq: 1})
	var s Sidebar
	var r input.Router
	var ops op.Ops
	render := func() ([]string, []Event) {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(288, 600)), Now: now}
		_, evs := s.Layout(gtx, theme.Dark(), &st, "s1", "w1")
		r.Frame(&ops)
		return collectSemantics(&r), evs
	}

	render()
	if s.loadStripPos.Empty() {
		t.Fatal("missing loadStripPos")
	}
	center := f32.Pt(float32(s.loadStripPos.Min.X+s.loadStripPos.Dx()/2), float32(s.loadStripPos.Min.Y+s.loadStripPos.Dy()/2))
	r.Queue(
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonSecondary, Position: center, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Buttons: pointer.ButtonSecondary, Position: center, Source: pointer.Mouse},
	)
	got, _ := render()
	if !s.loadMenuOpen || !slices.Contains(got, "Hide machine load") {
		t.Fatalf("right-click did not open Hide machine load menu: open=%v labels=%q", s.loadMenuOpen, got)
	}

	s.loadHideBtn.Click()
	_, evs := render()
	if !slices.Contains(evs, Event(SetMachineLoad{Mode: config.MachineLoadOff})) {
		t.Fatalf("clicking Hide machine load emitted %#v, want SetMachineLoad{off}", evs)
	}
}

func TestSidebarLoadHoverCardAndOlderPeer(t *testing.T) {
	anim.SetReduced(true)
	t.Cleanup(func() { anim.SetReduced(false) })

	t0 := time.Unix(1_700_000_000, 0)
	st := loadTestState(&model.MachineLoad{CPU: 58, Mem: 58, DiskFree: 48, Seq: 1, Detail: sampleLoadDetail(false)})
	// Rename tab w1 to prove the hover card resolves live tab titles from State.
	st.Workspaces[0].Name = "eng-3452-live"

	s := Sidebar{
		Window: image.Pt(700, 640),
		Hosts: []HostInfo{
			{Up: true, Sessions: []string{"s1"}, Load: st.Load},
			{Name: "old", Up: true, Load: &model.MachineLoad{CPU: 30, Mem: 40, DiskFree: 60}}, // Level 107: no Detail
		},
	}
	var r input.Router
	var ops op.Ops
	render := func(now time.Time) []string {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(288, 640)), Now: now}
		s.Layout(gtx, theme.Dark(), &st, "s1", "w1")
		r.Frame(&ops)
		return collectSemantics(&r)
	}

	render(t0)
	// Hover local row (has Detail): opens card after hover delay.
	localRect, ok := s.loadRowRect("")
	if !ok {
		t.Fatal("missing local load row rect")
	}
	pt := f32.Pt(float32(localRect.Min.X+20), float32(localRect.Min.Y+localRect.Dy()/2))
	r.Queue(pointer.Event{Kind: pointer.Move, Position: pt, Source: pointer.Mouse})
	render(t0)
	got := render(t0.Add(loadHoverDelay + time.Millisecond))
	for _, want := range []string{"CPU, 5 min", "Cores", "Memory", "18.4 / 32.0 GB", "Swap", "1.2 / 8.0 GB", "Disk", "481 / 929 GB", "Top CPU", "eng-3452-live", "Chromium"} {
		if !slices.Contains(got, want) {
			t.Errorf("hover card missing %q in %q", want, got)
		}
	}
	if slices.Contains(got, "fallback-name") {
		t.Errorf("hover card used stale fallback name instead of live tab title: %q", got)
	}

	// Hover older peer ("old", Detail == nil): card stays closed.
	oldRect, ok := s.loadRowRect("old")
	if !ok {
		t.Fatal("missing old host load row rect")
	}
	oldPt := f32.Pt(float32(oldRect.Min.X+20), float32(oldRect.Min.Y+oldRect.Dy()/2))
	r.Queue(pointer.Event{Kind: pointer.Move, Position: oldPt, Source: pointer.Mouse})
	render(t0.Add(loadHoverDelay + time.Second))
	got = render(t0.Add(loadHoverDelay + 2*time.Second))
	if slices.Contains(got, "Top CPU") {
		t.Fatalf("older peer without Detail opened hover card: %q", got)
	}

	// Focusing local row (clicking it) opens the card immediately without hover.
	r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(10, 10), Source: pointer.Mouse})
	render(t0.Add(3 * time.Second))
	s.loadRowButton("").Click()
	got = render(t0.Add(3 * time.Second))
	if !slices.Contains(got, "Top CPU") || !slices.Contains(got, "eng-3452-live") {
		t.Fatalf("focusing local row did not open hover card: %q", got)
	}
}

func TestSidebarLoadWarningDismissAndClear(t *testing.T) {
	now := time.Now()
	st := loadTestState(&model.MachineLoad{CPU: 30, Mem: 92, DiskFree: 40})
	var s Sidebar
	var r input.Router
	var ops op.Ops
	render := func() []string {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(288, 600)), Now: now}
		s.Layout(gtx, theme.Dark(), &st, "s1", "w1")
		r.Frame(&ops)
		return collectSemantics(&r)
	}

	got := render()
	if !slices.Contains(got, "Memory 92%") {
		t.Fatalf("expected warning Memory 92%% in %q", got)
	}

	// Click the dismiss button using its recorded rect.
	pos, ok := s.loadDismissRect("")
	if !ok {
		t.Fatal("missing dismiss button rect")
	}
	center := f32.Pt(float32(pos.Min.X+pos.Dx()/2), float32(pos.Min.Y+pos.Dy()/2))
	r.Queue(
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: center, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Buttons: pointer.ButtonPrimary, Position: center, Source: pointer.Mouse},
	)
	got = render()
	if slices.Contains(got, "Memory 92%") {
		t.Fatalf("warning still shown after dismiss: %q", got)
	}

	// Changing percent while still over 90% stays dismissed.
	st.Load = &model.MachineLoad{CPU: 35, Mem: 95, DiskFree: 40}
	got = render()
	if slices.Contains(got, "Memory 95%") {
		t.Fatalf("warning reappeared while still overloaded: %q", got)
	}

	// A new condition (disk under 5%) shows even while memory is dismissed.
	st.Load = &model.MachineLoad{CPU: 35, Mem: 95, DiskFree: 3}
	got = render()
	if !slices.Contains(got, "Disk 3% free") {
		t.Fatalf("new disk warning did not show while mem dismissed: %q", got)
	}
	if slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "Memory 95%") }) {
		t.Fatalf("dismissed memory warning leaked into disk warning: %q", got)
	}

	// Memory drops back below threshold: dismissal clears.
	st.Load = &model.MachineLoad{CPU: 35, Mem: 80, DiskFree: 40}
	got = render()
	if slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "Memory") || strings.Contains(l, "Disk 3%") }) {
		t.Fatalf("warning shown after clear: %q", got)
	}

	// Memory crosses 90% again: warning comes back.
	st.Load = &model.MachineLoad{CPU: 35, Mem: 91, DiskFree: 40}
	got = render()
	if !slices.Contains(got, "Memory 91%") {
		t.Fatalf("warning did not reappear after clearing and re-triggering: %q", got)
	}

	// Dismissing after a new condition trips between draw and click dismisses
	// only the condition the user saw (memory), leaving the new disk warning.
	pos, ok = s.loadDismissRect("")
	if !ok {
		t.Fatal("missing dismiss button rect")
	}
	center = f32.Pt(float32(pos.Min.X+pos.Dx()/2), float32(pos.Min.Y+pos.Dy()/2))
	st.Load = &model.MachineLoad{CPU: 35, Mem: 91, DiskFree: 2}
	r.Queue(
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: center, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Buttons: pointer.ButtonPrimary, Position: center, Source: pointer.Mouse},
	)
	got = render()
	if !slices.Contains(got, "Disk 2% free") {
		t.Fatalf("concurrent disk warning was silently dismissed: %q", got)
	}
	if slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "Memory 91%") }) {
		t.Fatalf("seen memory warning was not dismissed: %q", got)
	}

	// When Rev caches the session view, a fresh nil Load must clear the footer
	// instead of falling back to the cached view's stale Load.
	s.Rev = 1
	st.Load = &model.MachineLoad{CPU: 20, Mem: 50, DiskFree: 50}
	_ = render()
	st.Load = nil
	got = render()
	if slices.Contains(got, "cpu, 5 min") || slices.Contains(got, "50%") {
		t.Fatalf("stale cached load showed after nil update: %q", got)
	}
}

func TestSidebarLoadCompactAtSmallHeight(t *testing.T) {
	now := time.Now()
	st := loadTestState(&model.MachineLoad{CPU: 98, Mem: 94, DiskFree: 3, CPUPegged: true})
	s := Sidebar{
		HideSessions: true,
		Hosts: []HostInfo{
			{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 98, Mem: 94, DiskFree: 3, CPUPegged: true}},
			{Name: "box", Up: true, Load: &model.MachineLoad{CPU: 96, Mem: 92, DiskFree: 4, CPUPegged: true}},
			{Name: "gpu", Up: true, Load: &model.MachineLoad{CPU: 99, Mem: 95, DiskFree: 2, CPUPegged: true}},
			{Name: "dev", Up: true, Load: &model.MachineLoad{CPU: 97, Mem: 91, DiskFree: 1, CPUPegged: true}},
		},
	}
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(288, 360)), Now: now}
	s.Layout(gtx, theme.Dark(), &st, "s1", "w1")
	r.Frame(&ops)
	got := collectSemantics(&r)
	for _, want := range []string{"api-server", "Add folder"} {
		if !slices.Contains(got, want) {
			t.Errorf("360dp sidebar lost %q: %q", want, got)
		}
	}
	if !slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "more warning") }) {
		t.Errorf("expected capped warning overflow note at 360dp: %q", got)
	}
}

// TestMachineLoadTracesShot renders offscreen PNGs of the Traces strip (normal,
// overloaded, offline, dark and light) and the sector-style hover card beside
// the sidebar, verifying visible pixels and writing PNGs when PITWALL_SHOTS is set.
func TestMachineLoadTracesShot(t *testing.T) {
	anim.SetReduced(true)
	t.Cleanup(func() { anim.SetReduced(false) })

	lightCfg, _ := config.Builtin("aide-light")
	lightTheme, _ := theme.New(lightCfg, config.Font{})
	now := time.Now()
	shotDir := os.Getenv("PITWALL_SHOTS")

	cases := []struct {
		name      string
		w, h      int
		th        *theme.Theme
		st        model.State
		setup     func() Sidebar
		focusHost string
		checkCard bool
	}{
		{
			name: "traces-normal-dark",
			w:    288, h: 640,
			th: theme.Dark(),
			st: loadTestState(&model.MachineLoad{CPU: 2, Mem: 54, DiskFree: 42, Seq: 60}),
			setup: func() Sidebar {
				sb := Sidebar{
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 2, Mem: 54, DiskFree: 42, Seq: 60}},
						{Name: "box", SSH: "me@box", Color: "purple", Up: true, Latency: 28 * time.Millisecond, Load: &model.MachineLoad{CPU: 58, Mem: 34, DiskFree: 45, Seq: 60}},
					},
				}
				sb.seedLoadHistory("", demoTraceHistory(6, 5, 2, false, true), 60, now)
				sb.seedLoadHistory("box", demoTraceHistory(44, 18, 58, false, false), 60, now)
				return sb
			},
		},
		{
			name: "traces-overloaded-dark",
			w:    288, h: 640,
			th: theme.Dark(),
			st: loadTestState(&model.MachineLoad{CPU: 2, Mem: 84, DiskFree: 42, Seq: 60}),
			setup: func() Sidebar {
				sb := Sidebar{
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 2, Mem: 84, DiskFree: 42, Seq: 60}},
						{Name: "box", SSH: "me@box", Color: "purple", Up: true, Latency: 28 * time.Millisecond, Load: &model.MachineLoad{CPU: 97, Mem: 93, DiskFree: 14, CPUPegged: true, Seq: 60}},
					},
				}
				sb.seedLoadHistory("", demoTraceHistory(6, 5, 2, false, true), 60, now)
				sb.seedLoadHistory("box", demoTraceHistory(44, 18, 97, true, false), 60, now)
				return sb
			},
		},
		{
			name: "traces-offline-dark",
			w:    288, h: 640,
			th: theme.Dark(),
			st: loadTestState(&model.MachineLoad{CPU: 2, Mem: 54, DiskFree: 42, Seq: 60}),
			setup: func() Sidebar {
				sb := Sidebar{
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 2, Mem: 54, DiskFree: 42, Seq: 60}},
						{Name: "box", SSH: "me@box", Color: "purple", Up: false},
					},
				}
				sb.seedLoadHistory("", demoTraceHistory(6, 5, 2, false, true), 60, now)
				return sb
			},
		},
		{
			name: "traces-normal-light",
			w:    288, h: 640,
			th: lightTheme,
			st: loadTestState(&model.MachineLoad{CPU: 14, Mem: 54, DiskFree: 42, Seq: 60}),
			setup: func() Sidebar {
				sb := Sidebar{
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 14, Mem: 54, DiskFree: 42, Seq: 60}},
						{Name: "box", SSH: "me@box", Color: "purple", Up: true, Latency: 28 * time.Millisecond, Load: &model.MachineLoad{CPU: 84, Mem: 34, DiskFree: 45, Seq: 60}},
					},
				}
				sb.seedLoadHistory("", demoTraceHistory(12, 8, 14, false, true), 60, now)
				sb.seedLoadHistory("box", demoTraceHistory(55, 20, 84, false, false), 60, now)
				return sb
			},
		},
		{
			name: "traces-card-dark",
			w:    660, h: 640,
			th:        theme.Dark(),
			st:        loadTestState(&model.MachineLoad{CPU: 2, Mem: 54, DiskFree: 42, Seq: 60, Detail: sampleLoadDetail(false)}),
			focusHost: "box",
			checkCard: true,
			setup: func() Sidebar {
				sb := Sidebar{
					Window:       image.Pt(660, 640),
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 2, Mem: 54, DiskFree: 42, Seq: 60, Detail: sampleLoadDetail(false)}},
						{Name: "box", SSH: "me@box", Color: "purple", Up: true, Latency: 28 * time.Millisecond, Load: &model.MachineLoad{CPU: 58, Mem: 58, DiskFree: 48, Seq: 60, Detail: sampleLoadDetail(false)}},
					},
				}
				sb.seedLoadHistory("", demoTraceHistory(6, 5, 2, false, true), 60, now)
				sb.seedLoadHistory("box", demoTraceHistory(44, 18, 58, false, false), 60, now)
				return sb
			},
		},
		{
			name: "traces-card-overloaded-dark",
			w:    660, h: 640,
			th:        theme.Dark(),
			st:        loadTestState(&model.MachineLoad{CPU: 2, Mem: 54, DiskFree: 42, Seq: 60, Detail: sampleLoadDetail(false)}),
			focusHost: "box",
			checkCard: true,
			setup: func() Sidebar {
				sb := Sidebar{
					Window:       image.Pt(660, 640),
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 2, Mem: 54, DiskFree: 42, Seq: 60, Detail: sampleLoadDetail(false)}},
						{Name: "box", SSH: "me@box", Color: "purple", Up: true, Latency: 28 * time.Millisecond, Load: &model.MachineLoad{CPU: 97, Mem: 93, DiskFree: 48, CPUPegged: true, Seq: 60, Detail: sampleLoadDetail(true)}},
					},
				}
				sb.seedLoadHistory("", demoTraceHistory(6, 5, 2, false, true), 60, now)
				sb.seedLoadHistory("box", demoTraceHistory(44, 18, 97, true, false), 60, now)
				return sb
			},
		},
		{
			name: "traces-card-light",
			w:    660, h: 640,
			th:        lightTheme,
			st:        loadTestState(&model.MachineLoad{CPU: 14, Mem: 54, DiskFree: 42, Seq: 60, Detail: sampleLoadDetail(false)}),
			focusHost: "box",
			checkCard: true,
			setup: func() Sidebar {
				sb := Sidebar{
					Window:       image.Pt(660, 640),
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 14, Mem: 54, DiskFree: 42, Seq: 60, Detail: sampleLoadDetail(false)}},
						{Name: "box", SSH: "me@box", Color: "purple", Up: true, Latency: 28 * time.Millisecond, Load: &model.MachineLoad{CPU: 58, Mem: 58, DiskFree: 48, Seq: 60, Detail: sampleLoadDetail(false)}},
					},
				}
				sb.seedLoadHistory("", demoTraceHistory(12, 8, 14, false, true), 60, now)
				sb.seedLoadHistory("box", demoTraceHistory(44, 18, 58, false, false), 60, now)
				return sb
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			win, err := headless.NewWindow(tc.w, tc.h)
			if err != nil {
				t.Skip("no headless GPU:", err)
			}
			defer win.Release()

			sb := tc.setup()
			var ops op.Ops
			var r input.Router
			for frame := range 3 {
				if frame == 1 && tc.checkCard {
					sb.loadFocusKey = loadRowToken(tc.focusHost)
				}
				ops.Reset()
				gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(tc.w, tc.h)), Now: now}
				// Paint canvas background for wider card shots.
				if tc.w > 288 {
					paint.FillShape(gtx.Ops, tc.th.Bg, clip.Rect{Max: image.Pt(tc.w, tc.h)}.Op())
				}
				sb.Layout(gtx, tc.th, &tc.st, "s1", "w1")
				r.Frame(&ops)
			}
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, tc.w, tc.h))
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			// Verify the Traces strip rendered distinct pixels in the footer band.
			nonBg := 0
			for y := tc.h - 140; y < tc.h-44; y++ {
				for x := 8; x < 280; x++ {
					c := img.RGBAAt(x, y)
					if c.R != tc.th.Sidebar.R || c.G != tc.th.Sidebar.G || c.B != tc.th.Sidebar.B {
						nonBg++
					}
				}
			}
			if nonBg < 100 {
				t.Fatalf("expected visible traces pixels in footer band, got %d", nonBg)
			}
			// For card shots, verify the floating hover card rendered pixels right of the sidebar.
			if tc.checkCard {
				cardPx := 0
				for y := 80; y < tc.h-10; y++ {
					for x := 294; x < tc.w-10; x++ {
						c := img.RGBAAt(x, y)
						if c.R != tc.th.Bg.R || c.G != tc.th.Bg.G || c.B != tc.th.Bg.B {
							cardPx++
						}
					}
				}
				if cardPx < 2000 {
					t.Fatalf("expected visible hover card pixels right of sidebar, got %d", cardPx)
				}
			}
			if shotDir != "" {
				if err := os.MkdirAll(shotDir, 0o755); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(filepath.Join(shotDir, tc.name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, img); err != nil {
					f.Close()
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
