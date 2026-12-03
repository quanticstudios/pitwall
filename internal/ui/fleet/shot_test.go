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

	"github.com/quanticstudios/pitwall/internal/config"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// shot draws frames of the view at size dp and writes the last as
// name.png into $PITWALL_RENDER_DIR; it skips without it or a GPU. before
// runs ahead of each frame, for pointer moves.
func shot(t *testing.T, name string, size image.Point, v *View, f Frame, before func(r *input.Router, i int)) {
	t.Helper()
	shotIn(t, name, theme.Dark(), size, v, f, before)
}

// shotIn is shot in theme th.
func shotIn(t *testing.T, name string, th *theme.Theme, size image.Point, v *View, f Frame, before func(r *input.Router, i int)) {
	t.Helper()
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	img := render(t, th, size, v, f, before)
	out, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := png.Encode(out, img); err != nil {
		t.Fatal(err)
	}
}

// render draws frames of the view and returns the last; it skips without
// a GPU.
func render(t *testing.T, th *theme.Theme, size image.Point, v *View, f Frame, before func(r *input.Router, i int)) *image.RGBA {
	t.Helper()
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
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
	return img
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

// TestFleetShotLight draws Off and Live in aide-light.
func TestFleetShotLight(t *testing.T) {
	lc, _ := config.Builtin("aide-light")
	th, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	for m, name := range []string{"off", "live"} {
		shotIn(t, "fleet-light-"+name+"-1440", th, image.Pt(1440, 860), &View{Messages: graph.Messages(m), Selected: "w3"}, Fake(shotNow), nil)
	}
}

// TestArrowsStayOffLabels draws Live with and without messages: every lane
// label's and group header's pixels match, so no arrow paints over them.
func TestArrowsStayOffLabels(t *testing.T) {
	size := image.Pt(1440, 860)
	f := Fake(shotNow)
	with := &View{Messages: graph.MessagesLive, Selected: "w3"}
	a := render(t, theme.Dark(), size, with, f, nil)
	quiet := f
	quiet.Messages = nil
	b := render(t, theme.Dark(), size, &View{Messages: graph.MessagesLive, Selected: "w3"}, quiet, nil)
	type named struct {
		name string
		box  graph.Rect
	}
	var texts []named
	for _, lb := range with.d.Lanes {
		texts = append(texts, named{lb.Lane.ID, lb.Label.Box})
	}
	for _, h := range with.d.Headers {
		texts = append(texts, named{"header " + h.Text, h.Box})
	}
	for _, n := range texts {
		box := n.box
		r := image.Rect(with.origin.X+int(box.Min.X), with.origin.Y+int(box.Min.Y), with.origin.X+int(box.Max.X), with.origin.Y+int(box.Max.Y))
		diff := 0
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				p, q := a.RGBAAt(x, y), b.RGBAAt(x, y)
				if far(p.R, q.R) || far(p.G, q.G) || far(p.B, q.B) {
					diff++
				}
			}
		}
		if diff > 0 {
			t.Errorf("%s: %d text pixels change with the arrows drawn", n.name, diff)
		}
	}
}

// far reports a channel change larger than the GPU's antialiasing noise
// between two renders.
func far(a, b uint8) bool { return max(a, b)-min(a, b) > 48 }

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

// TestFleetShotInspector draws Fleet at 1440 with the inspector on the
// worker with a question, in dark and light, and on the respawned worker
// and the one with a crew.
func TestFleetShotInspector(t *testing.T) {
	lc, _ := config.Builtin("aide-light")
	light, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	f := inspected().f
	shotIn(t, "fleet-inspector-dark-1440", theme.Dark(), image.Pt(1440, 860), &View{Selected: "w3"}, f, nil)
	shotIn(t, "fleet-inspector-light-1440", light, image.Pt(1440, 860), &View{Selected: "w3"}, f, nil)
	f.Inspect.Question, f.Inspect.Options = "", nil
	shot(t, "fleet-inspector-respawned-1440", image.Pt(1440, 860), &View{Selected: "w5"}, f, nil)
	shot(t, "fleet-inspector-crew-1280", image.Pt(1280, 860), &View{Selected: "w4", Messages: graph.MessagesLive}, f, nil)
}
