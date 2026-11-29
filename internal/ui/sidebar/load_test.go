package sidebar

import (
	"image"
	"image/png"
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
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func loadTestState(load *model.MachineLoad) model.State {
	return model.State{
		Sessions: []model.Session{{ID: "s1", Name: "work"}},
		Workspaces: []model.Workspace{
			{ID: "w1", SessionID: "s1", Name: "api-server"},
			{ID: "w2", SessionID: "s1", Name: "sidebar-ui"},
		},
		Panes: []model.Pane{
			{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
		},
		Activities: []model.Activity{
			{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateWorking},
		},
		Load: load,
	}
}

func TestSidebarLoadHiddenWhenUnknown(t *testing.T) {
	st := loadTestState(nil) // older peer or non-Linux
	var s Sidebar
	got := labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s1", "w1") }, 288, time.Now())
	for _, bad := range []string{"CPU", "Mem", "Disk", "This machine"} {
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
	for _, want := range []string{"CPU", "24%", "Mem", "61%", "Disk", "42%", "free"} {
		if !slices.Contains(got, want) {
			t.Errorf("single machine missing %q in %q", want, got)
		}
	}

	// Multi-host: local and box connected (box overloaded), old peer sends nil,
	// gpu is offline and must not show load or warnings.
	s = Sidebar{
		Hosts: []HostInfo{
			{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 18, Mem: 52, DiskFree: 48}},
			{Name: "box", Up: true, Load: &model.MachineLoad{CPU: 97, Mem: 94, DiskFree: 3, CPUPegged: true}},
			{Name: "old", Up: true},
			{Name: "gpu", Up: false, Load: &model.MachineLoad{CPU: 99, Mem: 99, DiskFree: 1, CPUPegged: true}},
		},
	}
	got = labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s1", "w1") }, 288, now)
	for _, want := range []string{"local", "18%", "52%", "48%", "box", "97%", "94%", "3%", "CPU 97% · Mem 94% · Disk 3% free"} {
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
	if slices.Contains(got, "CPU") || slices.Contains(got, "50%") {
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
	var got []string
	var walk func([]input.SemanticNode)
	walk = func(nodes []input.SemanticNode) {
		for _, n := range nodes {
			got = append(got, n.Desc.Label)
			walk(n.Children)
		}
	}
	walk(r.AppendSemantics(nil))
	for _, want := range []string{"api-server", "Add folder"} {
		if !slices.Contains(got, want) {
			t.Errorf("360dp sidebar lost %q: %q", want, got)
		}
	}
	if !slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "more warning") }) {
		t.Errorf("expected capped warning overflow note at 360dp: %q", got)
	}
}

// TestMachineLoadWarningShot renders the sidebar offscreen with machine load
// and an active overload warning (single-host and multi-host, dark and light),
// verifies the warning card draws distinct pixels, and writes PNGs when
// PITWALL_SHOTS is set.
func TestMachineLoadWarningShot(t *testing.T) {
	const w, h = 288, 640
	win, err := headless.NewWindow(w, h)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()

	lightCfg, _ := config.Builtin("aide-light")
	lightTheme, _ := theme.New(lightCfg, config.Font{})

	now := time.Now()
	cases := []struct {
		name string
		th   *theme.Theme
		st   model.State
		sb   func() Sidebar
	}{
		{
			name: "load-warning-dark",
			th:   theme.Dark(),
			st:   loadTestState(&model.MachineLoad{CPU: 97, Mem: 93, DiskFree: 42, CPUPegged: true}),
			sb:   func() Sidebar { return Sidebar{} },
		},
		{
			name: "load-warning-multi-dark",
			th:   theme.Dark(),
			st:   loadTestState(&model.MachineLoad{CPU: 24, Mem: 61, DiskFree: 42}),
			sb: func() Sidebar {
				return Sidebar{
					HideSessions: true,
					Hosts: []HostInfo{
						{Up: true, Sessions: []string{"s1"}, Load: &model.MachineLoad{CPU: 24, Mem: 61, DiskFree: 42}},
						{Name: "box", SSH: "me@box", Up: true, Latency: 28 * time.Millisecond, Load: &model.MachineLoad{CPU: 98, Mem: 94, DiskFree: 3, CPUPegged: true}},
						{Name: "old", SSH: "old", Up: true},
					},
				}
			},
		},
		{
			name: "load-warning-light",
			th:   lightTheme,
			st:   loadTestState(&model.MachineLoad{CPU: 22, Mem: 93, DiskFree: 42}),
			sb:   func() Sidebar { return Sidebar{} },
		},
	}

	shotDir := os.Getenv("PITWALL_SHOTS")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sb := tc.sb()
			var ops op.Ops
			var r input.Router
			for range 2 {
				ops.Reset()
				gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(w, h)), Now: now}
				sb.Layout(gtx, tc.th, &tc.st, "s1", "w1")
				r.Frame(&ops)
			}
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			// Verify the footer warning card rendered non-sidebar pixels in the
			// bottom band of the sidebar.
			nonBg := 0
			for y := h - 140; y < h-44; y++ {
				for x := 8; x < w-8; x++ {
					c := img.RGBAAt(x, y)
					if c.R != tc.th.Sidebar.R || c.G != tc.th.Sidebar.G || c.B != tc.th.Sidebar.B {
						nonBg++
					}
				}
			}
			if nonBg < 100 {
				t.Fatalf("expected visible load warning pixels in footer band, got %d", nonBg)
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
