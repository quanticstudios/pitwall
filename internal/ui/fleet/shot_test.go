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
	"github.com/quanticstudios/pitwall/internal/model"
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

// fakeThreeNoPlan is three hand-started workers with no fleet plan: one
// waiting on a prompt in a local-only master repo and two working on main.
func fakeThreeNoPlan(now time.Time) Frame {
	m := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	w1 := fakeLane{"w1", "", "eng-3620-promo", "master", model.ProviderClaude, "claude-opus-5-5", "high", model.LaneNeedsYou, graph.StageWorking, graph.AttentionNeedsYou, m(42), m(42), 0, 18, 4}.lane(now)
	w2 := fakeLane{"w2", "", "eng-3617-wire", "eng-3617-wire", model.ProviderAntigravity, "gemini-4-neon", "xhigh", model.LaneWorking, graph.StageWorking, 0, m(28), m(28), 0, 94, 11}.lane(now)
	w3 := fakeLane{"w3", "", "fix-669-review", "fix-669-review", model.ProviderAntigravity, "gemini-4-neon", "high", model.LaneWorking, graph.StageWorking, 0, m(15), m(15), 0, 32, 6}.lane(now)
	g := graph.Graph{
		Orchestrators: []graph.Orchestrator{{ID: FakeOrchestrator, Name: "pitwall", Provider: model.ProviderClaude, Workers: 3}},
		Repos: []graph.Repo{
			{Root: "/src/promo", Base: "master", Groups: []graph.Group{{Name: graph.OwnGroup, Lanes: []*graph.Lane{w1}}}},
			{Root: "/src/pitwall", Base: "main", Groups: []graph.Group{{Name: graph.OwnGroup, Lanes: []*graph.Lane{w2, w3}}}},
		},
	}
	msgs := []graph.Message{
		{From: graph.NodeYou, To: "w2", At: now.Add(-m(4)), Kind: "answer", Delivered: true},
	}
	return Frame{
		Graph:    g,
		Messages: msgs,
		Now:      now,
		Last:     &Post{At: now.Add(-m(4)), From: "you", To: "eng-3617-wire", Text: "Yes, I trust this folder"},
	}
}

// TestFleetShotSizes draws 3 workers (no plan, Off and Live) and 12 workers
// at 1440x900, in dark and light.
func TestFleetShotSizes(t *testing.T) {
	lc, _ := config.Builtin("aide-light")
	light, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	size := image.Pt(1440, 900)
	three := fakeThreeNoPlan(shotNow)
	twelve := FakeMany(shotNow, 12)
	for _, tc := range []struct {
		name string
		th   *theme.Theme
	}{{"dark", theme.Dark()}, {"light", light}} {
		shotIn(t, "fleet-3-workers-"+tc.name+"-1440x900", tc.th, size, &View{Messages: graph.MessagesOff}, three, nil)
		shotIn(t, "fleet-3-workers-live-"+tc.name+"-1440x900", tc.th, size, &View{Messages: graph.MessagesLive}, three, nil)
		shotIn(t, "fleet-12-workers-"+tc.name+"-1440x900", tc.th, size, &View{Messages: graph.MessagesOff}, twelve, nil)
	}
	shotIn(t, "fleet-3-workers-narrow-live-dark-1043x520", theme.Dark(), image.Pt(1043, 520), &View{Messages: graph.MessagesLive}, three, nil)

	// Multi-orchestrator All view (like all-orchestrators.png, colors.png and current-state.png)
	// showing aligned pills, brackets, fallback dropdown, done check-ring, idle, stalled amber ring,
	// stage + state durations, and the map legend.
	m := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	p1 := fakeLane{"p1", "", "eng-3620-promo", "master", model.ProviderClaude, "claude-opus-5-5", "high", model.LaneDone, graph.StageWorking, 0, m(42), m(18), 0, 18, 4}.lane(shotNow)
	p2 := fakeLane{"p2", "", "eng-3617-wire", "eng-3617-wire", model.ProviderAntigravity, "gemini-4-neon", "xhigh", model.LaneWorking, graph.StageWorking, 0, m(28), m(28), 0, 94, 11}.lane(shotNow)
	p2.StateSince, p2.StateFor = shotNow.Add(-m(8)), m(8)
	p3 := fakeLane{"p3", "", "eng-3622-fleet-view", "eng-3622-fleet-view", model.ProviderAntigravity, "gemini-4-neon", "xhigh", model.LaneNeedsYou, graph.StageWorking, graph.AttentionNeedsYou, m(15), m(15), 0, 32, 6}.lane(shotNow)
	p3.StateSince, p3.StateFor = shotNow.Add(-m(3)), m(3)
	for _, l := range []*graph.Lane{p1, p2, p3} {
		l.Owner = "orch-pitwall"
	}
	a1 := fakeLane{"a1", "", "eng-3624-agents-list", "eng-3624-agents-list", model.ProviderCodex, "gpt-6-2-sol", "high", model.LaneIdle, graph.StagePushed, 0, m(22), m(22), 0, 41, 3}.lane(shotNow)
	a1.StateSince, a1.StateFor = shotNow.Add(-m(12)), m(12)
	a2 := fakeLane{"a2", "", "eng-3625-harness-picker", "eng-3625-harness-picker", model.ProviderClaude, "claude-opus-5-5", "high", model.LaneWorking, graph.StagePushed, 0, m(19), m(19), 0, 64, 8}.lane(shotNow)
	a2.StateSince, a2.StateFor = shotNow.Add(-m(5)), m(5)
	a3 := fakeLane{"a3", "", "eng-3627-code-panel", "eng-3627-code-panel", model.ProviderCodex, "gpt-6-2-sol", "high", model.LaneIdle, graph.StageWorking, 0, m(35), m(35), 0, 12, 2}.lane(shotNow)
	a3.StateSince, a3.StateFor = shotNow.Add(-m(4)), m(4)
	a4 := fakeLane{"a4", "", "eng-3628-t3code-gaps", "eng-3628-t3code-gaps", model.ProviderClaude, "claude-opus-5-5", "high", model.LaneWorking, graph.StageWorking, 0, m(11), m(11), 0, 27, 5}.lane(shotNow)
	a4.StateSince, a4.StateFor = shotNow.Add(-m(11)), m(11)
	for _, l := range []*graph.Lane{a1, a2, a3, a4} {
		l.Owner = "orch-arke"
	}
	multi := Frame{
		Graph: graph.Graph{
			Orchestrators: []graph.Orchestrator{
				{ID: "orch-pitwall", Name: "pitwall", Provider: model.ProviderClaude, Workers: 3},
				{ID: "orch-arke", Name: "arke", Provider: model.ProviderClaude, Workers: 4},
			},
			Repos: []graph.Repo{
				{Root: "/src/promo", Base: "master", Groups: []graph.Group{{Name: graph.OwnGroup, Lanes: []*graph.Lane{p1}}}},
				{Root: "/src/pitwall", Base: "main", Groups: []graph.Group{{Name: graph.OwnGroup, Lanes: []*graph.Lane{p2, p3}}}},
				{Root: "/src/arke", Base: "main", Groups: []graph.Group{{Name: graph.OwnGroup, Lanes: []*graph.Lane{a1, a2, a3, a4}}}},
			},
		},
		Now: shotNow,
	}
	shotIn(t, "fleet-multi-orch-live-dark-1440x900", theme.Dark(), size, &View{Messages: graph.MessagesLive, FallbackAll: true}, multi, nil)
	shotIn(t, "fleet-multi-orch-live-light-1440x900", light, size, &View{Messages: graph.MessagesLive, FallbackAll: true}, multi, nil)
}
