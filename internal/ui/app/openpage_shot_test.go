package app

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
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestPageDialogShots draws the dialog for a page from box into
// $PITWALL_SHOTS, dark and light, with a plain URL and one that tries to
// pass for another; it skips when unset.
func TestPageDialogShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("PITWALL_SHOTS is not set")
	}
	win, err := headless.NewWindow(1000, 640)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	lt, _ := config.Builtin("aide-light")
	light, _ := theme.New(lt, config.Font{})
	for name, th := range map[string]*theme.Theme{"dark": theme.Dark(), "light": light} {
		for kind, url := range map[string]string{
			"login":   "https://example.com/login/device?user_code=" + "WXYZ-" + "0000&client=demo",
			"hostile": "https://example.com@ex\u0430mple.net/\u202elmth.nigol?next=https://example.com/login/device/with/a/long/path/that/wraps",
		} {
			u := &ui{b: NewFakeBackend(), th: th, panes: map[string]*paneUI{}, nav: nav{keys: conventional}}
			st := u.b.State()
			u.nav.sync(&st)
			u.page = pageAsk{host: "box", msg: proto.OpenPage{Pane: "p", ID: "1", URL: url}}
			var ops op.Ops
			at := time.Now()
			for range 4 {
				at = at.Add(300 * time.Millisecond) // past the fade-in
				ops.Reset()
				u.layout(gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1000, 640)), Now: at})
			}
			if u.modal.kind != modalOpenPage {
				t.Fatalf("dialog %v", u.modal.kind)
			}
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, 1000, 640))
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(dir, "page-"+kind+"-"+name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
	}
}
