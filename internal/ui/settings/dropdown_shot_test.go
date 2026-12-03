package settings

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestDropdownShot draws the Machine load dropdown open into
// $PITWALL_RENDER_DIR; it skips without it.
func TestDropdownShot(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	var p Page
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	p.th = theme.Dark()
	p.dd = "pick:sidebar.machine_load"
	w := p.dropdown("sidebar", "machine_load", []string{config.MachineLoadOff, config.MachineLoadWarn, config.MachineLoadAlways},
		[]string{"Off", "When busy", "Always"}, config.MachineLoadWarn)
	size := image.Pt(320, 220)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var ops op.Ops
	for range 2 {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(size), Now: time.Unix(1e9, 0)}
		paint.Fill(gtx.Ops, p.th.Surface)
		o := op.Offset(image.Pt(40, 30)).Push(gtx.Ops)
		w(gtx)
		o.Pop()
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "settings-dropdown.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
