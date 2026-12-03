package sidebar

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// shot draws frames of draw at size dp, scale times, and writes the last
// as name.png into $PITWALL_RENDER_DIR; it skips without it or a GPU.
func shot(t *testing.T, name string, size image.Point, scale float32, frames int, now func(i int) time.Time, draw func(gtx layout.Context, r *input.Router, i int)) {
	t.Helper()
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	px := image.Pt(int(float32(size.X)*scale), int(float32(size.Y)*scale))
	win, err := headless.NewWindow(px.X, px.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	for i := range frames {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(px), Now: now(i)}
		paint.Fill(gtx.Ops, theme.Dark().Sidebar)
		draw(gtx, &r, i)
		r.Frame(&ops)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: px})
	if err := win.Screenshot(img); err != nil {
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

// TestScopeMenuShot draws the board with its Scope menu open.
func TestScopeMenuShot(t *testing.T) {
	h := newBoardHarness(3)
	h.s.bd.open = true
	shot(t, "board-scope-menu", image.Pt(800, 600), 1, 3, func(int) time.Time { return h.now.Add(time.Second) }, func(gtx layout.Context, _ *input.Router, _ int) {
		h.s.Board(gtx, theme.Dark(), &h.st, BoardOptions{})
	})
}
