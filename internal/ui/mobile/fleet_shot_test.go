//go:build !android

package mobile

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func lightTheme(t *testing.T) *theme.Theme {
	t.Helper()
	ct, ok := config.Builtin("aide-light")
	if !ok {
		t.Fatal("no aide-light theme")
	}
	th, err := theme.New(ct, config.Font{UISize: 12})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func TestFleetSheetSecondaryTextContrast(t *testing.T) {
	for _, th := range []*theme.Theme{theme.Dark(), lightTheme(t)} {
		if ratio := theme.Contrast(fleetSheetMuted(th), th.SurfaceElevated); ratio < theme.MinContrast {
			t.Errorf("secondary text contrast %.2f:1, want at least %.1f:1", ratio, theme.MinContrast)
		}
	}
}

// fleetShot renders a as the window does (zoomed) at w dp wide, 780 tall,
// at scale 2, to path.
func fleetShot(t *testing.T, a *App, w int, path string) {
	t.Helper()
	const scale = 2
	size := image.Pt(w*scale, 780*scale)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	for range 3 {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: fleetNow, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(size)}
		a.layoutFrame(gtx)
		r.Frame(&ops)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestFleetShots renders the phone's Fleet screen at 360 and 390 dp, dark
// and light: the list, the list with a worker that needs you, a worker's
// sheet, and the Tabs list of an older daemon with no Fleet bar, plus the
// Tabs list with the bar. It writes to PITWALL_FLEET_SHOTS for review.
func TestFleetShots(t *testing.T) {
	dir := os.Getenv("PITWALL_FLEET_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_FLEET_SHOTS to a folder to write the shots")
	}
	themes := map[string]*theme.Theme{"dark": theme.Dark(), "light": lightTheme(t)}
	for name, th := range themes {
		for _, w := range []int{360, 390} {
			shot := func(scene string, a *App) {
				fleetShot(t, a, w, filepath.Join(dir, scene+"-"+name+"-"+strconv.Itoa(w)+".png"))
			}
			a := fleetApp(th, fleetNow)
			_, w3, _ := findLane(a.fleetSnaps, "m1/w3")
			w3.Attention = graph.AttentionNone
			a.openFleet("")
			shot("fleet-list", a)

			a = fleetApp(th, fleetNow)
			a.openFleet("")
			shot("fleet-needs-you", a)

			a = fleetApp(th, fleetNow)
			a.openFleet("m1/w3")
			shot("fleet-sheet", a)

			a = fleetApp(th, fleetNow)
			a.openFleet("m1/w5")
			a.fleetUI.sheet.win = 1
			_, w5, _ := findLane(a.fleetSnaps, "m1/w5")
			w5.Crew = []graph.Crew{{ID: "m1/w5c", Name: "ENG-3534a", State: "working"}}
			shot("fleet-sheet-failed", a)

			a = fleetApp(th, fleetNow)
			shot("tabs-fleet-bar", a)

			a = fleetApp(th, fleetNow)
			a.links["m1"].hello.Fleet = false
			shot("tabs-old-server", a)

			// Multi-orchestrator shots: scoped to open tab (with Done, Idle, Merged,
			// Needs you, PR open + compact legend), scope menu open, and solo fallback.
			if w == 390 {
				m := multiFleetApp(th, fleetNow)
				m.showChat("m1", "p-oa")
				m.fleetUI.ret, m.fleetUI.retM = m.chat, m.chatM
				m.chat, m.chatM = nil, ""
				m.openFleet("")
				shot("fleet-tab-scoped", m)

				m.fleetUI.scopeOpen = true
				shot("fleet-scope-menu", m)

				solo := multiFleetApp(th, fleetNow)
				solo.showChat("m1", "p-solo")
				solo.fleetUI.ret, solo.fleetUI.retM = solo.chat, solo.chatM
				solo.chat, solo.chatM = nil, ""
				solo.openFleet("")
				shot("fleet-fallback-no-workers", solo)
			}
		}
	}
}
