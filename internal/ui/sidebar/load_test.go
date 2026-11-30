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

func collectSemanticBounds(r *input.Router) map[string]image.Rectangle {
	out := map[string]image.Rectangle{}
	var walk func([]input.SemanticNode)
	walk = func(nodes []input.SemanticNode) {
		for _, n := range nodes {
			if n.Desc.Label != "" {
				out[n.Desc.Label] = n.Desc.Bounds
			}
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
	for _, bad := range []string{"cpu", "5 min", "mem", "disk", "This machine"} {
		if slices.Contains(got, bad) {
			t.Errorf("nil load showed %q in %q", bad, got)
		}
	}

	// Multi-host where no machine has reported load data yet keeps the strip hidden.
	s = Sidebar{
		Hosts: []HostInfo{
			{Up: true, Sessions: []string{"s1"}},
			{Name: "ci", Up: true},
		},
	}
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s1", "w1") }, 288, time.Now())
	for _, bad := range []string{"cpu", "5 min", "mem", "disk", "update pitwall for load"} {
		if slices.Contains(got, bad) {
			t.Errorf("multi-host without any load data showed %q in %q", bad, got)
		}
	}
}

func TestSidebarLoadSingleAndMultiHost(t *testing.T) {
	now := time.Now()
	st := loadTestState(&model.MachineLoad{CPU: 24, Mem: 61, DiskFree: 42})
	var s Sidebar
	got := labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s1", "w1") }, 288, now)
	for _, want := range []string{"cpu", "5 min", "mem", "disk", "local", "24%", "61%", "58%"} {
		if !slices.Contains(got, want) {
			t.Errorf("single machine missing %q in %q", want, got)
		}
	}

	// Multi-host: local and box connected (box overloaded), old peer sends nil
	// ("update pitwall for load"), and offline gpu is omitted completely.
	s = Sidebar{
		Hosts: []HostInfo{
			{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 18, Mem: 52, DiskFree: 48}},
			{Name: "box", Up: true, Load: &model.MachineLoad{CPU: 97, Mem: 94, DiskFree: 3, CPUPegged: true}},
			{Name: "old", Up: true},
			{Name: "gpu", Up: false, Load: &model.MachineLoad{CPU: 99, Mem: 99, DiskFree: 1, CPUPegged: true}},
		},
	}
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s1", "w1") }, 288, now)
	for _, want := range []string{"cpu", "5 min", "mem", "disk", "local", "18%", "52%", "box", "97%", "94%", "CPU 97% · Mem 94% · Disk 3% free", "old", "update pitwall for load"} {
		if !slices.Contains(got, want) {
			t.Errorf("multi-host missing %q in %q", want, got)
		}
	}
	for _, bad := range []string{"not connected", "99%", "1%"} {
		if slices.Contains(got, bad) {
			t.Errorf("offline host leaked %q in %q", bad, got)
		}
	}
	if _, ok := s.loadRowRect("gpu"); ok {
		t.Errorf("offline host gpu should not have a load row")
	}

	// Column headers ("cpu", "mem", "disk") must fit their value boxes without clipping.
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(240, 40)}}
	th := theme.Dark()
	cols := loadColumns(gtx, 240-2*gtx.Dp(12)-2*gtx.Dp(4))
	for _, h := range []struct {
		text string
		w    int
	}{{"cpu", cols.cpu.valW}, {"mem", cols.mem.valW}, {"disk", cols.disk.valW}} {
		dims := label(gtx, th, medium(th.MonoFont), th.Sp(9), th.TextQuiet, h.text)
		if dims.Size.X > h.w {
			t.Errorf("header %q width %d exceeds value box width %d", h.text, dims.Size.X, h.w)
		}
	}
}

func TestLoadColumnsAndRowPairing(t *testing.T) {
	// At a 280dp sidebar (px=8, rowPad=4 -> inner width 256dp), column gutters
	// are 12dp, each metric column puts its right-aligned value box 3dp before
	// its graph, CPU trace takes the remaining width (45dp), and bars are 26dp.
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(280, 600)),
	}
	const (
		px     = 8
		rowPad = 4
		stripW = 280 - 2*px
		innerW = stripW - 2*rowPad
		rowH   = 24
		headH  = 12
	)
	cols := loadColumns(gtx, innerW)

	if cols.gap != 12 {
		t.Fatalf("gap = %d, want 12", cols.gap)
	}
	if cols.pairGap != 3 {
		t.Fatalf("pairGap = %d, want 3", cols.pairGap)
	}
	if got := cols.cpuX - cols.nameW; got != 12 {
		t.Errorf("name->cpu gap = %d, want 12", got)
	}
	if got := cols.memX - (cols.cpuX + cols.cpuW); got != 12 {
		t.Errorf("cpu->mem gap = %d, want 12", got)
	}
	if got := cols.diskX - (cols.memX + cols.memW); got != 12 {
		t.Errorf("mem->disk gap = %d, want 12", got)
	}
	if cols.diskX+cols.diskW != innerW {
		t.Errorf("right edge = %d, want %d", cols.diskX+cols.diskW, innerW)
	}

	for _, tc := range []struct {
		name       string
		colX, colW int
		p          loadPair
		wantValW   int
		wantGraphW int
	}{
		{"cpu", cols.cpuX, cols.cpuW, cols.cpu, 26, 45},
		{"mem", cols.memX, cols.memW, cols.mem, 25, 26},
		{"disk", cols.diskX, cols.diskW, cols.disk, 25, 26},
	} {
		if tc.p.valX != tc.colX {
			t.Errorf("%s valX = %d, want %d", tc.name, tc.p.valX, tc.colX)
		}
		if tc.p.valW != tc.wantValW {
			t.Errorf("%s valW = %d, want %d", tc.name, tc.p.valW, tc.wantValW)
		}
		if gap := tc.p.graphX - (tc.p.valX + tc.p.valW); gap != 3 {
			t.Errorf("%s value->graph gap = %d, want 3", tc.name, gap)
		}
		if tc.p.graphW != tc.wantGraphW {
			t.Errorf("%s graphW = %d, want %d", tc.name, tc.p.graphW, tc.wantGraphW)
		}
		if tc.p.graphX+tc.p.graphW != tc.colX+tc.colW {
			t.Errorf("%s graph right edge = %d, want %d", tc.name, tc.p.graphX+tc.p.graphW, tc.colX+tc.colW)
		}
	}

	// Render header and a row (CPU 9%, mem 57%, disk 58% used) and verify each
	// header starts at its column left edge and each right-aligned value ends
	// 3dp left of its own graph.
	var s Sidebar
	th := theme.Dark()
	m := machineLoad{
		key:   "",
		name:  "local",
		title: "This machine",
		load:  &model.MachineLoad{CPU: 9, Mem: 57, DiskFree: 42, Seq: 1},
	}
	var r input.Router
	ops.Reset()
	hgtx := layout.Context{
		Ops:         &ops,
		Source:      r.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(stripW, headH+2+rowH)),
	}
	ho := op.Offset(image.Pt(rowPad, 0)).Push(hgtx.Ops)
	s.loadHeaderRow(hgtx, th, cols, headH)
	ho.Pop()
	ro := op.Offset(image.Pt(0, headH+2)).Push(hgtx.Ops)
	rg := hgtx
	rg.Constraints = layout.Exact(image.Pt(stripW, rowH))
	s.loadTraceRow(rg, th, cols, rowPad, m)
	ro.Pop()
	r.Frame(&ops)

	measureW := func(txt string, sp unit.Sp, maxW int) int {
		var mo op.Ops
		mg := layout.Context{
			Ops:         &mo,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(maxW, rowH)},
		}
		return label(mg, th, medium(th.MonoFont), sp, th.Fg, txt).Size.X
	}

	bounds := collectSemanticBounds(&r)
	// Each column header right-aligns to its value box's right edge so it lines
	// up with the numbers below; "5 min" left-aligns at the CPU trace's start.
	for _, tc := range []struct {
		header string
		p      loadPair
	}{
		{"cpu", cols.cpu},
		{"mem", cols.mem},
		{"disk", cols.disk},
	} {
		b, ok := bounds[tc.header]
		if !ok {
			t.Fatalf("missing header %q in %v", tc.header, bounds)
		}
		textW := measureW(tc.header, th.Sp(9), tc.p.valW)
		if textW > tc.p.valW {
			t.Errorf("header %q width %d exceeds value box %d", tc.header, textW, tc.p.valW)
		}
		gotRight := b.Min.X + textW
		wantRight := rowPad + tc.p.valX + tc.p.valW
		if gotRight != wantRight {
			t.Errorf("header %q right edge = %d (Min.X=%d + textW=%d), want %d (value box right edge)", tc.header, gotRight, b.Min.X, textW, wantRight)
		}
		if b.Min.X < rowPad+tc.p.valX {
			t.Errorf("header %q Min.X = %d overflows left of column %d", tc.header, b.Min.X, rowPad+tc.p.valX)
		}
	}
	if b, ok := bounds["5 min"]; !ok {
		t.Fatalf(`missing header "5 min" in %v`, bounds)
	} else {
		if wantX := rowPad + cols.cpu.graphX; b.Min.X != wantX {
			t.Errorf(`header "5 min" Min.X = %d, want %d (trace start)`, b.Min.X, wantX)
		}
		if w5 := measureW("5 min", th.Sp(9), cols.cpu.graphW); w5 > cols.cpu.graphW {
			t.Errorf(`header "5 min" width %d exceeds trace width %d`, w5, cols.cpu.graphW)
		}
	}

	// "100%" must fit in the CPU value box (26dp) and bar value box (25dp) without clipping.
	if w100 := measureW("100%", th.Sp(10), 100); w100 > cols.cpu.valW {
		t.Errorf(`CPU "100%%" width %d exceeds cpu.valW %d`, w100, cols.cpu.valW)
	}
	if w100 := measureW("100%", th.Sp(9.5), 100); w100 > cols.mem.valW {
		t.Errorf(`bar "100%%" width %d exceeds mem.valW %d`, w100, cols.mem.valW)
	}

	for _, tc := range []struct {
		name  string
		label string
		sp    unit.Sp
		p     loadPair
	}{
		{"cpu", "9%", th.Sp(10), cols.cpu},
		{"mem", "57%", th.Sp(9.5), cols.mem},
		{"disk", "58%", th.Sp(9.5), cols.disk},
	} {
		b, ok := bounds[tc.label]
		if !ok {
			t.Fatalf("missing value %q in %v", tc.label, bounds)
		}
		textW := measureW(tc.label, tc.sp, tc.p.valW)
		// widget.Label's semantic bounds keep the box width (valW) when shifted
		// right by hrow, so Min.X is the text's left edge and Min.X+textW is its
		// right edge.
		gotRight := b.Min.X + textW
		wantRight := rowPad + tc.p.valX + tc.p.valW
		graphLeft := rowPad + tc.p.graphX
		if gotRight != wantRight {
			t.Errorf("%s value %q right edge = %d (Min.X=%d + textW=%d), want %d", tc.name, tc.label, gotRight, b.Min.X, textW, wantRight)
		}
		if gap := graphLeft - gotRight; gap != 3 {
			t.Errorf("%s value->graph gap = %d, want 3 (val right=%d, graph left=%d)", tc.name, gap, gotRight, graphLeft)
		}
		if b.Min.X < rowPad+tc.p.valX {
			t.Errorf("%s value %q Min.X = %d overflows left of column %d", tc.name, tc.label, b.Min.X, rowPad+tc.p.valX)
		}
	}

	// Verify rendered pixels when headless GPU is available: column gutters
	// (12dp) stay pure sidebar background and each bar's leftmost pixel sits
	// 3dp right of its value box.
	win, err := headless.NewWindow(stripW, headH+2+rowH)
	if err != nil {
		return
	}
	defer win.Release()
	var renderOps op.Ops
	paint.FillShape(&renderOps, th.Sidebar, clip.Rect{Max: image.Pt(stripW, headH+2+rowH)}.Op())
	hgtx = layout.Context{
		Ops:         &renderOps,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(stripW, headH+2+rowH)),
	}
	ho = op.Offset(image.Pt(rowPad, 0)).Push(hgtx.Ops)
	s.loadHeaderRow(hgtx, th, cols, headH)
	ho.Pop()
	ro = op.Offset(image.Pt(0, headH+2)).Push(hgtx.Ops)
	rg = hgtx
	rg.Constraints = layout.Exact(image.Pt(stripW, rowH))
	s.loadTraceRow(rg, th, cols, rowPad, m)
	ro.Pop()
	if err := win.Frame(&renderOps); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, stripW, headH+2+rowH))
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	rowTop := headH + 2
	isBg := func(x, y int) bool {
		c := img.RGBAAt(x, y)
		return c.R == th.Sidebar.R && c.G == th.Sidebar.G && c.B == th.Sidebar.B
	}
	// Column gutters between CPU->mem and mem->disk must be 12px of clean background.
	for _, g := range []struct {
		name   string
		x0, x1 int
	}{
		{"cpu->mem", rowPad + cols.cpuX + cols.cpuW, rowPad + cols.memX},
		{"mem->disk", rowPad + cols.memX + cols.memW, rowPad + cols.diskX},
	} {
		if g.x1-g.x0 != 12 {
			t.Fatalf("%s gutter width = %d, want 12", g.name, g.x1-g.x0)
		}
		for x := g.x0; x < g.x1; x++ {
			for y := rowTop; y < rowTop+rowH; y++ {
				if !isBg(x, y) {
					t.Errorf("%s gutter painted non-bg pixel at (%d,%d)", g.name, x, y)
					break
				}
			}
		}
	}
	// Each pair's 3px gap between value box and graph must be clean background,
	// and each graph must paint pixels starting at graphX.
	barMidY := rowTop + rowH/2
	for _, tc := range []struct {
		name  string
		p     loadPair
		isBar bool
	}{
		{"cpu", cols.cpu, false},
		{"mem", cols.mem, true},
		{"disk", cols.disk, true},
	} {
		gapStart := rowPad + tc.p.valX + tc.p.valW
		gapEnd := rowPad + tc.p.graphX
		for x := gapStart; x < gapEnd; x++ {
			for y := rowTop; y < rowTop+rowH; y++ {
				if !isBg(x, y) {
					t.Errorf("%s pair gap painted non-bg pixel at (%d,%d)", tc.name, x, y)
					break
				}
			}
		}
		if tc.isBar {
			if isBg(gapEnd, barMidY) {
				t.Errorf("%s bar missing pixel at graphX=%d, y=%d", tc.name, gapEnd, barMidY)
			}
		} else {
			painted := false
			for x := gapEnd; x < gapEnd+tc.p.graphW && !painted; x++ {
				for y := rowTop; y < rowTop+rowH; y++ {
					if !isBg(x, y) {
						painted = true
						break
					}
				}
			}
			if !painted {
				t.Errorf("cpu trace painted no pixels in [%d..%d)", gapEnd, gapEnd+tc.p.graphW)
			}
		}
	}
}

func TestSidebarLoadConnectedHostWithoutLoad(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	st := loadTestState(&model.MachineLoad{CPU: 12, Mem: 44, DiskFree: 58, Seq: 1})
	s := Sidebar{
		Window: image.Pt(700, 600),
		Hosts: []HostInfo{
			{Up: true, Sessions: []string{"s1"}, Load: st.Load},
			{Name: "ci", SSH: "me@ci", Color: "teal", Up: true},
		},
	}
	var r input.Router
	var ops op.Ops
	render := func(now time.Time) []string {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(288, 600)), Now: now}
		s.Layout(gtx, theme.Dark(), &st, "s1", "w1")
		r.Frame(&ops)
		return collectSemantics(&r)
	}

	got := render(t0)
	for _, want := range []string{"local", "12%", "ci", "update pitwall for load"} {
		if !slices.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	rect, ok := s.loadRowRect("ci")
	if !ok {
		t.Fatal("missing row rect for connected nil-load host ci")
	}
	center := f32.Pt(float32(rect.Min.X+rect.Dx()/2), float32(rect.Min.Y+rect.Dy()/2))
	r.Queue(pointer.Event{Kind: pointer.Move, Position: center, Source: pointer.Mouse})
	_ = render(t0.Add(10 * time.Millisecond))
	got = render(t0.Add(loadHoverDelay + 50*time.Millisecond))
	if key, active := s.loadCardActive(); active {
		t.Fatalf("nil-load host ci opened hover card for %q", key)
	}
	if slices.Contains(got, "Update pitwall on ci for per-process detail") {
		t.Fatalf("nil-load host ci should not open a card: %q", got)
	}

	// If the only host with load data goes offline, the strip hides instead of
	// staying up with only "update pitwall for load" rows, and resets its ring.
	s.Hosts[0].Up = false
	got = render(t0.Add(time.Second))
	for _, bad := range []string{"cpu", "5 min", "update pitwall for load"} {
		if slices.Contains(got, bad) {
			t.Fatalf("strip stayed visible with no Up host having load data: leaked %q in %q", bad, got)
		}
	}
	if _, ok := s.loadRowRect("ci"); ok || !s.loadStripPos.Empty() {
		t.Fatalf("strip rect should be empty when no Up host has load data: strip=%v", s.loadStripPos)
	}
	if hist := s.loadHistoryValues(""); len(hist) != 0 {
		t.Fatalf("offline host history was not reset: %v", hist)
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
	for _, bad := range []string{"cpu", "5 min", "local", "97%", "Memory 93%"} {
		if slices.Contains(got, bad) {
			t.Errorf("machine_load=off showed %q in %q", bad, got)
		}
	}

	// "warn": hidden while healthy, still records history, shows when overloaded, hides again when clear.
	s = Sidebar{MachineLoad: config.MachineLoadWarn}
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &healthy, "s1", "w1") }, 288, now)
	if slices.Contains(got, "5 min") {
		t.Fatalf("machine_load=warn showed strip when healthy: %q", got)
	}
	if hist := s.loadHistoryValues(""); len(hist) != 1 || hist[0] != 15 {
		t.Fatalf("machine_load=warn did not record background history: %v", hist)
	}
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &hot, "s1", "w1") }, 288, now.Add(5*time.Second))
	for _, want := range []string{"cpu", "5 min", "97%", "93%"} {
		if !slices.Contains(got, want) {
			t.Errorf("machine_load=warn missing %q when overloaded: %q", want, got)
		}
	}
	clearSt := loadTestState(&model.MachineLoad{CPU: 20, Mem: 50, DiskFree: 50, Seq: 3})
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &clearSt, "s1", "w1") }, 288, now.Add(10*time.Second))
	if slices.Contains(got, "5 min") {
		t.Fatalf("machine_load=warn stayed visible after overload cleared: %q", got)
	}

	// Seq==0 wakeup runs only when the strip is visible, not while warn mode
	// hides it (idle sidebar falls back to the 10s timestamp timer).
	t0 := time.Unix(1_700_000_000, 0)
	idleWake := func(mode string, load *model.MachineLoad) (time.Duration, bool) {
		st := loadTestState(load)
		st.Activities = nil
		sb := Sidebar{MachineLoad: mode}
		var r input.Router
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(288, 600)), Now: t0}
		sb.Layout(gtx, theme.Dark(), &st, "s1", "w1")
		r.Frame(&ops)
		wake, ok := r.WakeupTime()
		return wake.Sub(t0), ok
	}
	if dt, ok := idleWake(config.MachineLoadWarn, &model.MachineLoad{CPU: 15, Mem: 50, DiskFree: 50}); !ok || dt != 10*time.Second {
		t.Fatalf("warn mode healthy Seq==0 wakeup = (%v, %v), want (10s, true)", dt, ok)
	}
	if dt, ok := idleWake(config.MachineLoadAlways, &model.MachineLoad{CPU: 15, Mem: 50, DiskFree: 50}); !ok || dt != loadSampleEvery {
		t.Fatalf("always mode Seq==0 wakeup = (%v, %v), want (%v, true)", dt, ok, loadSampleEvery)
	}
	if dt, ok := idleWake(config.MachineLoadWarn, &model.MachineLoad{CPU: 97, Mem: 50, DiskFree: 50, CPUPegged: true}); !ok || dt != loadSampleEvery {
		t.Fatalf("warn mode overloaded Seq==0 wakeup = (%v, %v), want (%v, true)", dt, ok, loadSampleEvery)
	}
	if dt, ok := idleWake(config.MachineLoadAlways, &model.MachineLoad{CPU: 15, Mem: 50, DiskFree: 50, Seq: 1}); !ok || dt != 10*time.Second {
		t.Fatalf("always mode Seq!=0 wakeup = (%v, %v), want (10s, true)", dt, ok)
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

	// Hover older peer ("old", Detail == nil): opens a summary card with CPU
	// trace, mem and disk from what we have, plus a quiet update hint.
	oldRect, ok := s.loadRowRect("old")
	if !ok {
		t.Fatal("missing old host load row rect")
	}
	oldPt := f32.Pt(float32(oldRect.Min.X+20), float32(oldRect.Min.Y+oldRect.Dy()/2))
	r.Queue(pointer.Event{Kind: pointer.Move, Position: oldPt, Source: pointer.Mouse})
	render(t0.Add(loadHoverDelay + time.Second))
	got = render(t0.Add(loadHoverDelay + 2*time.Second))
	for _, want := range []string{"old", "CPU, 5 min", "30%", "Memory", "40%", "Disk", "Update pitwall on old for per-process detail"} {
		if !slices.Contains(got, want) {
			t.Errorf("older peer summary card missing %q in %q", want, got)
		}
	}
	for _, bad := range []string{"Cores", "Top CPU", "Swap"} {
		if slices.Contains(got, bad) {
			t.Errorf("older peer without Detail should not show %q in %q", bad, got)
		}
	}

	// Clicking older peer opens its summary card via focus too.
	r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(10, 10), Source: pointer.Mouse})
	render(t0.Add(3 * time.Second))
	s.loadRowButton("old").Click()
	got = render(t0.Add(3 * time.Second))
	if !slices.Contains(got, "Update pitwall on old for per-process detail") {
		t.Fatalf("focusing older peer row did not open summary card: %q", got)
	}

	// Focusing local row (clicking it) opens the detail card immediately without hover.
	s.loadRowButton("").Click()
	got = render(t0.Add(3 * time.Second))
	if !slices.Contains(got, "Top CPU") || !slices.Contains(got, "eng-3452-live") {
		t.Fatalf("focusing local row did not open hover card: %q", got)
	}
}

func TestLoadTraceScaleAndYMapping(t *testing.T) {
	cases := []struct {
		pts       []int
		wantScale int
	}{
		{nil, 10},
		{[]int{0}, 10},
		{[]int{2}, 10},
		{[]int{1, 2, 4, 2, 7}, 10},
		{[]int{2, 8, 12, 15}, 20},
		{[]int{10, 16, 40}, 50},
		{[]int{10, 41, 60}, 100},
		{[]int{95, 100}, 100},
	}
	for _, tc := range cases {
		if got := loadTraceScale(tc.pts); got != tc.wantScale {
			t.Errorf("loadTraceScale(%v) = %d, want %d", tc.pts, got, tc.wantScale)
		}
	}

	// At 2% CPU inside an 18dp sparkline (padTop=2, plotH=14), autoscaling lifts
	// the trace to 20% of plot height (2.8px above baseline) instead of hugging
	// the bottom (0.28px on a fixed 0..100 axis), and keeps 95% out of scale.
	scale := loadTraceScale([]int{1, 2, 3, 2})
	if model.LoadCPUWarn <= scale {
		t.Fatalf("low-load scale %d unexpectedly includes 95%% warning rule", scale)
	}
	y0 := loadTraceY(0, scale, 2, 14)
	y2 := loadTraceY(2, scale, 2, 14)
	y5 := loadTraceY(5, scale, 2, 14)
	if lift := y0 - y2; lift < 2.5 {
		t.Fatalf("2%% CPU lift above baseline = %.2fpx (y0=%.2f y2=%.2f), want >= 2.5px", lift, y0, y2)
	}
	if !(y5 < y2 && y2 < y0) {
		t.Fatalf("y mapping not strictly decreasing with CPU: y0=%.2f y2=%.2f y5=%.2f", y0, y2, y5)
	}

	// Span labels honestly reflect sparse rings and reach "5m ago" when full.
	for _, tc := range []struct {
		n    int
		want string
	}{
		{0, ""},
		{1, ""},
		{2, "5s ago"},
		{7, "30s ago"},
		{13, "1m ago"},
		{15, "1m 10s ago"},
		{model.LoadHistoryLen, "5m ago"},
	} {
		if got := loadSpanLabel(tc.n); got != tc.want {
			t.Errorf("loadSpanLabel(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
	// Row sparkline points stay right-aligned on the 5-minute timeline without
	// re-spacing as samples arrive, and stay right of minX.
	const minX, maxX float32 = 16, 75
	pts2 := loadSparkPoints([]int{2, 4}, minX, maxX, 10, 2, 14)
	pts3 := loadSparkPoints([]int{2, 4, 3}, minX, maxX, 10, 2, 14)
	step := (maxX - minX) / float32(model.LoadHistoryLen-1)
	if math.Abs(float64(pts2[1].X-maxX)) > 0.01 || math.Abs(float64((pts2[1].X-pts2[0].X)-step)) > 0.01 {
		t.Fatalf("2-sample sparkline x = %v, want right-aligned with step %.3f", pts2, step)
	}
	if math.Abs(float64((pts3[2].X-pts3[1].X)-(pts2[1].X-pts2[0].X))) > 0.01 {
		t.Fatalf("3-sample sparkline re-spaced samples: 2pt=%v 3pt=%v", pts2, pts3)
	}
	if pts2[0].X < maxX-2*step {
		t.Fatalf("2-sample sparkline spread across full width: x0=%.2f maxX=%.2f", pts2[0].X, maxX)
	}
	full := make([]int, model.LoadHistoryLen)
	ptsFull := loadSparkPoints(full, minX, maxX, 10, 2, 14)
	if math.Abs(float64(ptsFull[0].X-minX)) > 0.01 || math.Abs(float64(ptsFull[len(ptsFull)-1].X-maxX)) > 0.01 {
		t.Fatalf("full 5m sparkline bounds = [%.2f..%.2f], want [%.2f..%.2f]", ptsFull[0].X, ptsFull[len(ptsFull)-1].X, minX, maxX)
	}

	// Row sparkline draws a quiet max label when autoscale hides the 95% rule,
	// omits it at 100% scale, and skips it if the box is too narrow.
	sparkLabels := func(pts []int, w int) []string {
		var r input.Router
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(w, 18))}
		th := theme.Dark()
		drawLoadSpark(gtx, th, pts, model.LoadNormal, w, 18, th.Sidebar)
		r.Frame(&ops)
		return collectSemantics(&r)
	}
	if got := sparkLabels([]int{1, 2, 4}, 78); !slices.Contains(got, "10%") {
		t.Errorf("autoscaled sparkline missing max label 10%% in %q", got)
	}
	if got := sparkLabels([]int{10, 25, 30}, 78); !slices.Contains(got, "50%") {
		t.Errorf("autoscaled sparkline missing max label 50%% in %q", got)
	}
	if got := sparkLabels([]int{20, 60}, 78); slices.Contains(got, "100%") {
		t.Errorf("100%% scale sparkline should rely on 95%% rule instead of max label: %q", got)
	}
	if got := sparkLabels([]int{1, 2, 4}, 16); slices.Contains(got, "10%") {
		t.Errorf("narrow sparkline should omit max label to avoid collision: %q", got)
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
	if slices.Contains(got, "5 min") || slices.Contains(got, "50%") {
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
			name: "traces-card-old-peer-dark",
			w:    660, h: 640,
			th:        theme.Dark(),
			st:        loadTestState(&model.MachineLoad{CPU: 2, Mem: 53, DiskFree: 42, Seq: 60, Detail: sampleLoadDetail(false)}),
			focusHost: "box",
			checkCard: true,
			setup: func() Sidebar {
				sb := Sidebar{
					Window:       image.Pt(660, 640),
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 2, Mem: 53, DiskFree: 42, Seq: 60, Detail: sampleLoadDetail(false)}},
						{Name: "box", SSH: "me@box", Color: "purple", Up: true, Latency: 28 * time.Millisecond, Load: &model.MachineLoad{CPU: 2, Mem: 21, DiskFree: 52}},
						{Name: "ci", SSH: "me@ci", Color: "teal", Up: true},
						{Name: "laptop", SSH: "me@laptop", Up: false},
					},
				}
				sb.seedLoadHistory("", []int{4, 3, 2, 3, 2, 1, 2}, 60, now)
				sb.seedLoadHistory("box", []int{2, 3, 2, 1, 2}, 0, now)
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
