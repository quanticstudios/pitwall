package fleet

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// shot draws frames of the view at size dp and writes the last as
// name.png into $PITWALL_RENDER_DIR; it skips without it or a GPU. before
// runs ahead of each frame, for pointer moves.
func shot(t *testing.T, name string, size image.Point, v *View, f Frame, before func(r *input.Router, i int)) {
	t.Helper()
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	th := theme.Dark()
	var r input.Router
	var ops op.Ops
	for i := range 4 {
		if before != nil {
			before(&r, i)
		}
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(size), Now: f.Now.Add(time.Duration(i) * time.Second)}
		v.Layout(gtx, th, f)
		r.Frame(&ops)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := png.Encode(out, img); err != nil {
		t.Fatal(err)
	}
}

var shotNow = time.Date(2026, 12, 3, 14, 40, 0, 0, time.Local)

// TestFleetShots draws the mockup's fleet at three widths in each
// Messages mode.
func TestFleetShots(t *testing.T) {
	for _, w := range []int{1280, 1440, 1920} {
		for m, name := range []string{"off", "live", "today"} {
			v := &View{Messages: graph.Messages(m), Selected: "w3"}
			shot(t, "fleet-"+name+"-"+strconv.Itoa(w), image.Pt(w, 860), v, Fake(shotNow), nil)
		}
	}
}

// TestFleetShotMany draws 24 workers, scrolled, and a hover card.
func TestFleetShotMany(t *testing.T) {
	v := &View{}
	shot(t, "fleet-24-workers", image.Pt(1440, 900), v, FakeMany(shotNow, 24), nil)
	v = &View{scroll: 900}
	shot(t, "fleet-24-workers-scrolled", image.Pt(1440, 900), v, FakeMany(shotNow, 24), nil)
}

// TestFleetShotHover draws the hover card with a crew, and a long label.
func TestFleetShotHover(t *testing.T) {
	v := &View{}
	f := Fake(shotNow)
	shot(t, "fleet-hover-crew", image.Pt(1440, 860), v, f, func(r *input.Router, i int) {
		lb, _, ok := v.lane(f.Graph, "w4")
		if !ok {
			return
		}
		p := f32.Pt(float32(v.origin.X)+lb.Label.Box.Min.X+40+float32(i), float32(v.origin.Y)+lb.Y)
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: time.Duration(i+1) * time.Second})
	})
	long := Fake(shotNow)
	l := long.Graph.Repos[0].Groups[0].Lanes[2]
	l.Title = "Wide tables scroll sideways in every pane, chat reply and markdown reader without wrapping the cells"
	l.Ticket = "ENG-35330000"
	shot(t, "fleet-long-label", image.Pt(1280, 860), &View{}, long, nil)
}
