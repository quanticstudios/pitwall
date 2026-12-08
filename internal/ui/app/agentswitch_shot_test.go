package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestAgentSwitcherShots draws the agent switcher held open, dark and
// light, over the fake state's agent tabs in three sessions, w9 on box. It
// checks the card covers the window's centre, and with PITWALL_SHOTS set
// writes the PNGs.
func TestAgentSwitcherShots(t *testing.T) {
	win, err := headless.NewWindow(1280, 800)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	t.Cleanup(func() { shownHost = "" })
	lt, _ := config.Builtin("aide-light")
	light, _ := theme.New(lt, config.Font{})
	for _, tc := range []struct {
		name string
		th   *theme.Theme
	}{{"dark", theme.Dark()}, {"light", light}} {
		fb := NewFakeBackend()
		now := time.Now()
		for i, id := range []string{"w1b", "w9", "w3", "w4", "w10", "w6"} {
			for j := range fb.st.Workspaces {
				if fb.st.Workspaces[j].ID == id {
					fb.st.Workspaces[j].FocusedAt = now.Add(-time.Duration(i) * time.Minute)
				}
			}
		}
		st := fb.State()
		u := &ui{b: FakeShared{fb, "w9"}, th: tc.th, panes: map[string]*paneUI{}, nav: nav{keys: conventional}}
		u.nav.sync(&st)
		u.nav.selectWorkspace(&st, "w1b", "")
		u.nav.key(&st, press(key.NameTab, key.ModCtrl))
		u.nav.key(&st, press(key.NameTab, key.ModCtrl)) // on w3, the list at once
		if !u.nav.agents.visible(now) {
			t.Fatal("the list does not show after a second Tab")
		}
		var ops op.Ops
		at := now
		for range 3 {
			at = at.Add(300 * time.Millisecond) // past the fade-in
			ops.Reset()
			gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1280, 800)), Now: at}
			u.layout(gtx)
		}
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		// The card's surface, not the dimmed window, is at the centre.
		if r, g, b, _ := img.At(640, 400).RGBA(); [3]uint32{r >> 8, g >> 8, b >> 8} == [3]uint32{} {
			t.Errorf("%s: the centre is black", tc.name)
		}
		dir := os.Getenv("PITWALL_SHOTS")
		if dir == "" {
			continue
		}
		f, err := os.Create(filepath.Join(dir, "agent-switcher-"+tc.name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}
