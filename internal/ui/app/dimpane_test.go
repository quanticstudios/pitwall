package app

import (
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
	"github.com/quanticstudios/pitwall/internal/vt"
)

type dimShotBackend struct {
	*limitBackend
	grids map[string]*vt.Grid
}

func (b *dimShotBackend) Frame(pane string) (vt.Grid, vt.Modes, bool) {
	if g, ok := b.grids[pane]; ok {
		return *g, vt.Modes{}, true
	}
	return b.limitBackend.Frame(pane)
}

func makeDimGrid(extra string) vt.Grid {
	em := vt.New(56, 32, io.Discard)
	em.Write([]byte(
		"\x1b[1;32muser@box\x1b[0m:\x1b[1;34m~/pitwall\x1b[0m$ go test ./internal/ui/app\r\n" +
			"\x1b[1;37m=== RUN   TestDimInactivePanesSplitShot\x1b[0m\r\n" +
			"\x1b[32mok  \x1b[0m\tgithub.com/quanticstudios/pitwall/internal/ui/app\t0.42s\r\n" +
			"\x1b[1;33mwarn\x1b[0m \x1b[1;31merr\x1b[0m \x1b[1;36minfo\x1b[0m \x1b[1;35mplan\x1b[0m\r\n" +
			"\x1b[7m  ACTIVE STATUS BAR  \x1b[0m\r\n" +
			extra,
	))
	return em.Snapshot()
}

// meanLuma returns the mean perceptual brightness (0..255) over r.
func meanLuma(img *image.RGBA, r image.Rectangle) float64 {
	r = r.Intersect(img.Bounds())
	if r.Empty() {
		return 0
	}
	var sum float64
	var n int
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := img.RGBAAt(x, y)
			sum += 0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)
			n++
		}
	}
	return sum / float64(n)
}

// rectDiff returns the mean per-channel absolute difference between a and b over r.
func rectDiff(a, b *image.RGBA, r image.Rectangle) float64 {
	r = r.Intersect(a.Bounds()).Intersect(b.Bounds())
	if r.Empty() {
		return 0
	}
	var sum float64
	var n int
	absDiff := func(x, y uint8) float64 {
		if x > y {
			return float64(x - y)
		}
		return float64(y - x)
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			ca, cb := a.RGBAAt(x, y), b.RGBAAt(x, y)
			sum += (absDiff(ca.R, cb.R) + absDiff(ca.G, cb.G) + absDiff(ca.B, cb.B)) / 3
			n++
		}
	}
	return sum / float64(n)
}

func maybeWritePNG(t *testing.T, dir, name string, img *image.RGBA) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestDimInactivePanesSplitShot renders splits offscreen and checks that
// dim_inactive_panes veils unfocused panes in dark and light themes, leaves
// single and zoomed panes clear, moves the veil on focus change, and still
// repaints live output inside dimmed panes. Set PITWALL_DIM_SHOTS to write PNGs.
func TestDimInactivePanesSplitShot(t *testing.T) {
	shotDir := os.Getenv("PITWALL_DIM_SHOTS")
	old := findAide
	findAide = func() []string { return nil }
	t.Cleanup(func() { findAide = old })

	size := image.Pt(1120, 640)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()

	newSplit := func(th *theme.Theme, dim bool, root *layout.Node, mixed bool) (*ui, *dimShotBackend, *input.Router, *time.Time) {
		g1, g2 := makeDimGrid(""), makeDimGrid("")
		lb := &limitBackend{FakeBackend: NewFakeBackend(), snap: sizeChat()}
		lb.snap.Provider = model.ProviderClaude
		b := &dimShotBackend{
			limitBackend: lb,
			grids:        map[string]*vt.Grid{"p1": &g1, "p2": &g2},
		}
		b.st.Workspaces = append(b.st.Workspaces, model.Workspace{
			ID: "wdim", SessionID: "s1", Name: "dim-panes", Label: "Dim panes",
			Path: t.TempDir(), Branch: "eng-3439-dim-panes",
			Tabs:      []model.Tab{{ID: "td", Title: "Dim panes", Layout: root}},
			ActiveTab: "td",
		})
		s1 := &b.st.Sessions[slices.IndexFunc(b.st.Sessions, func(s model.Session) bool { return s.ID == "s1" })]
		s1.Order = append([]string{"wdim"}, s1.Order...)
		p1 := model.Pane{ID: "p1", WorkspaceID: "wdim"}
		if mixed {
			p1.Provider = model.ProviderClaude
			p1.Transcript = "/tmp/s.jsonl"
		}
		b.st.Panes = append(b.st.Panes, p1, model.Pane{ID: "p2", WorkspaceID: "wdim"})

		u := &ui{b: b, th: th, panes: map[string]*paneUI{}, nav: nav{keys: aide}}
		u.cfg.Font.UISize, u.cfg.Font.ChatSize = 13, 13
		u.cfg.PaneGap, u.cfg.PaneMargin = config.DefaultPaneGap, config.DefaultPaneMargin
		u.cfg.DimInactivePanes = dim
		u.cfg.Chat.Claude = mixed
		u.cfg.Chat.ToolCalls, u.cfg.Chat.Width = config.ToolsAll, config.ChatComfortable
		st := b.State()
		u.nav.sync(&st)
		u.nav.selectWorkspace(&st, "wdim", "")
		u.nav.setFocus("p1")
		var r input.Router
		now := time.Now()
		return u, b, &r, &now
	}

	render := func(u *ui, r *input.Router, now *time.Time) *image.RGBA {
		var ops op.Ops
		for range 4 {
			ops.Reset()
			*now = now.Add(100 * time.Millisecond)
			u.layout(gl.Context{
				Ops: &ops, Source: r.Source(),
				Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: gl.Exact(size),
				Now:         *now,
			})
			r.Frame(&ops)
		}
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		out := image.NewRGBA(image.Rectangle{Max: size})
		if err := win.Screenshot(out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	splitRoot := func() *layout.Node {
		return &layout.Node{
			Dir:      layout.Horizontal,
			Ratios:   []float64{0.5, 0.5},
			Children: []*layout.Node{{Pane: "p1"}, {Pane: "p2"}},
		}
	}

	// 1. Dark theme: off vs on, focus switch, live output repaint while dimmed.
	dark := theme.Dark()
	uOff, _, rOff, nowOff := newSplit(dark, false, splitRoot(), false)
	imgOff := render(uOff, rOff, nowOff)
	maybeWritePNG(t, shotDir, "split-dark-off", imgOff)

	uOn, bOn, rOn, nowOn := newSplit(dark, true, splitRoot(), false)
	imgOn := render(uOn, rOn, nowOn)
	maybeWritePNG(t, shotDir, "split-dark-on", imgOn)

	// Sample the text region inside each pane (inset away from borders).
	p1Sample := uOn.panes["p1"].rect.Inset(8)
	p1Sample.Max.Y = min(p1Sample.Max.Y, p1Sample.Min.Y+140)
	p2Sample := uOn.panes["p2"].rect.Inset(8)
	p2Sample.Max.Y = min(p2Sample.Max.Y, p2Sample.Min.Y+140)

	if d := rectDiff(imgOff, imgOn, p1Sample); d > 1.0 {
		t.Errorf("focused pane changed when dim_inactive_panes turned on: diff=%.2f", d)
	}
	if d := rectDiff(imgOff, imgOn, p2Sample); d < 2.0 {
		t.Errorf("unfocused pane barely changed with dim_inactive_panes on: diff=%.2f", d)
	}
	l1, l2 := meanLuma(imgOn, p1Sample), meanLuma(imgOn, p2Sample)
	if l2 >= l1 {
		t.Errorf("dark split: unfocused pane luma %.2f not dimmer than focused %.2f", l2, l1)
	}

	// Live output in the dimmed pane still repaints.
	updated := makeDimGrid("\x1b[1;37mLIVE OUTPUT LINE 1\x1b[0m\r\n\x1b[1;32mLIVE OUTPUT LINE 2\x1b[0m\r\n\x1b[7m  NEW STREAMING DATA  \x1b[0m\r\n")
	*bOn.grids["p2"] = updated
	imgLive := render(uOn, rOn, nowOn)
	if d := rectDiff(imgOn, imgLive, p2Sample); d < 1.0 {
		t.Errorf("dimmed pane did not repaint live output: diff=%.2f", d)
	}

	// Switching focus moves the veil from p2 to p1.
	*bOn.grids["p2"] = makeDimGrid("")
	uOn.nav.setFocus("p2")
	imgSwapped := render(uOn, rOn, nowOn)
	l1s, l2s := meanLuma(imgSwapped, p1Sample), meanLuma(imgSwapped, p2Sample)
	if l1s >= l2s {
		t.Errorf("after focus switch: unfocused p1 luma %.2f not dimmer than focused p2 %.2f", l1s, l2s)
	}

	// 2. Light theme: unfocused pane is visibly veiled too.
	lc, _ := config.Builtin("aide-light")
	light, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	uLightOff, _, rLO, nowLO := newSplit(light, false, splitRoot(), false)
	imgLightOff := render(uLightOff, rLO, nowLO)
	uLightOn, _, rLN, nowLN := newSplit(light, true, splitRoot(), false)
	imgLightOn := render(uLightOn, rLN, nowLN)
	maybeWritePNG(t, shotDir, "split-light-on", imgLightOn)

	p1Light := uLightOn.panes["p1"].rect.Inset(8)
	p1Light.Max.Y = min(p1Light.Max.Y, p1Light.Min.Y+140)
	p2Light := uLightOn.panes["p2"].rect.Inset(8)
	p2Light.Max.Y = min(p2Light.Max.Y, p2Light.Min.Y+140)
	if d := rectDiff(imgLightOff, imgLightOn, p1Light); d > 1.0 {
		t.Errorf("light focused pane changed with dim on: diff=%.2f", d)
	}
	if d := rectDiff(imgLightOff, imgLightOn, p2Light); d < 2.0 {
		t.Errorf("light unfocused pane barely changed with dim on: diff=%.2f", d)
	}

	// 3. Single pane is never dimmed (even with PaneMargin > 0 so sole == false).
	uSingleOff, _, rSO, nowSO := newSplit(dark, false, layout.Leaf("p1"), false)
	imgSingleOff := render(uSingleOff, rSO, nowSO)
	uSingleOn, _, rSN, nowSN := newSplit(dark, true, layout.Leaf("p1"), false)
	imgSingleOn := render(uSingleOn, rSN, nowSN)
	maybeWritePNG(t, shotDir, "single-dark-on", imgSingleOn)

	singleSample := uSingleOn.panes["p1"].rect.Inset(8)
	singleSample.Max.Y = min(singleSample.Max.Y, singleSample.Min.Y+140)
	if d := rectDiff(imgSingleOff, imgSingleOn, singleSample); d > 0.5 {
		t.Errorf("single pane was dimmed: diff=%.2f", d)
	}

	// 4. Zoomed split pane is a single visible pane and is never dimmed.
	uZoomOff, _, rZO, nowZO := newSplit(dark, false, splitRoot(), false)
	uZoomOff.nav.zoom = "p1"
	imgZoomOff := render(uZoomOff, rZO, nowZO)
	uZoomOn, _, rZN, nowZN := newSplit(dark, true, splitRoot(), false)
	uZoomOn.nav.zoom = "p1"
	imgZoomOn := render(uZoomOn, rZN, nowZN)
	zoomSample := uZoomOn.panes["p1"].rect.Inset(8)
	zoomSample.Max.Y = min(zoomSample.Max.Y, zoomSample.Min.Y+140)
	if d := rectDiff(imgZoomOff, imgZoomOn, zoomSample); d > 0.5 {
		t.Errorf("zoomed pane was dimmed: diff=%.2f", d)
	}

	// 5. Mixed split (pane chat + terminal): unfocused pane chat is veiled when terminal is focused.
	uMixOff, _, rMO, nowMO := newSplit(dark, false, splitRoot(), true)
	uMixOff.nav.setFocus("p2")
	imgMixOff := render(uMixOff, rMO, nowMO)
	uMixOn, _, rMN, nowMN := newSplit(dark, true, splitRoot(), true)
	uMixOn.nav.setFocus("p2")
	imgMixOn := render(uMixOn, rMN, nowMN)
	maybeWritePNG(t, shotDir, "split-mixed-dark-on", imgMixOn)

	chatSample := uMixOn.panes["p1"].rect.Inset(12)
	if d := rectDiff(imgMixOff, imgMixOn, chatSample); d < 1.5 {
		t.Errorf("unfocused pane chat was not veiled: diff=%.2f", d)
	}
}
