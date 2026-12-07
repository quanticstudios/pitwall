package fleet

import (
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// harness drives a View headless at 1 px per dp.
type harness struct {
	v    *View
	f    Frame
	r    input.Router
	ops  op.Ops
	th   *theme.Theme
	now  time.Time
	size image.Point
	res  Result
}

func newHarness(f Frame) *harness {
	return &harness{v: &View{}, f: f, th: theme.Dark(), now: f.Now, size: image.Pt(1440, 860)}
}

func (h *harness) frame(dt time.Duration) {
	h.now = h.now.Add(dt)
	h.ops.Reset()
	gtx := layout.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(h.size), Now: h.now}
	h.res = h.v.Layout(gtx, h.th, h.f)
	h.r.Frame(&h.ops)
}

func (h *harness) move(p f32.Point) {
	h.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
}

func (h *harness) click(p f32.Point) {
	h.r.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
	)
}

func TestFleetScopeDropdown(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.f.Orchestrators = []graph.Orchestrator{{ID: "one", Name: "One"}, {ID: "two", Name: "Two"}}
	h.frame(0)
	h.frame(0)
	h.click(f32.Pt(137, 26))
	h.frame(time.Millisecond)
	h.frame(time.Second)
	if h.v.Scope != "" || !h.v.scopeOpen {
		t.Fatalf("opened scope %q, dropdown open %v", h.v.Scope, h.v.scopeOpen)
	}
	h.key(key.NameDownArrow)
	h.frame(time.Millisecond)
	h.key(key.NameDownArrow)
	h.frame(time.Millisecond)
	h.key(key.NameReturn)
	h.frame(time.Millisecond)
	if h.v.Scope != "two" || h.v.scopeOpen {
		t.Fatalf("picked scope %q, dropdown open %v", h.v.Scope, h.v.scopeOpen)
	}
	h.frame(time.Millisecond)
	h.click(f32.Pt(137, 26))
	h.frame(time.Millisecond)
	h.frame(time.Second)
	if !h.v.scopeOpen {
		t.Fatal("the scope dropdown did not reopen")
	}
	h.key(key.NameEscape)
	h.frame(time.Millisecond)
	if h.v.scopeOpen || h.res.Close {
		t.Fatalf("after Esc, dropdown open %v, close Fleet %v", h.v.scopeOpen, h.res.Close)
	}
}

// lanePt is the view point on lane id's line, past its start.
func (h *harness) lanePt(t *testing.T, id string) f32.Point {
	t.Helper()
	lb, _, ok := h.v.lane(h.f.Graph, id)
	if !ok {
		t.Fatalf("lane %s not laid out", id)
	}
	return f32.Pt(float32(h.v.origin.X)+lb.Path[0].X+60, float32(h.v.origin.Y)+lb.Y)
}

func TestHoverOpensCardAfterDelay(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	h.move(h.lanePt(t, "w4"))
	h.frame(time.Millisecond)
	if h.res.Hover.Kind != graph.HitLane || h.res.Hover.Lane.ID != "w4" {
		t.Fatalf("hover = %+v, want lane w4", h.res.Hover)
	}
	if h.v.hover.Shown() != "" {
		t.Fatal("card opened before its delay")
	}
	h.frame(600 * time.Millisecond)
	if h.v.hover.Shown() != "w4" {
		t.Fatalf("card = %q after the delay, want w4", h.v.hover.Shown())
	}
	// On to another lane while open: the card follows at once.
	h.move(h.lanePt(t, "w5"))
	h.frame(time.Millisecond)
	if h.v.hover.Shown() != "w5" {
		t.Fatalf("card = %q, want it to move to w5", h.v.hover.Shown())
	}
}

func TestClickSelectsWorkerNotQueued(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	h.click(h.lanePt(t, "w5"))
	h.frame(time.Millisecond)
	if h.res.Picked != "w5" || h.v.Selected != "w5" {
		t.Fatalf("picked %q, selected %q; want w5", h.res.Picked, h.v.Selected)
	}
	h.click(h.lanePt(t, FakeOrchestrator+"/q1"))
	h.frame(time.Millisecond)
	if h.res.Picked != "" || h.v.Selected != "w5" {
		t.Fatalf("a queued lane was selected: picked %q, selected %q", h.res.Picked, h.v.Selected)
	}
}

func TestMKeyTogglesOffAndLive(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	if h.v.Messages != graph.MessagesOff || len(h.v.d.Nodes) != 0 {
		t.Fatalf("default Messages = %v with %d nodes, want Off and none", h.v.Messages, len(h.v.d.Nodes))
	}
	h.click(h.lanePt(t, "w5")) // focus
	h.frame(time.Millisecond)
	h.frame(time.Millisecond)
	press := func() {
		h.r.Queue(key.Event{Name: "M", State: key.Press})
		h.frame(time.Millisecond)
	}
	press()
	if h.v.Messages != graph.MessagesLive {
		t.Fatalf("after M: %v, want Live", h.v.Messages)
	}
	h.frame(time.Millisecond)
	if len(h.v.d.Nodes) == 0 {
		t.Fatal("Live shows no node column")
	}
	press()
	if h.v.Messages != graph.MessagesOff {
		t.Fatalf("after M again: %v, want Off", h.v.Messages)
	}
}

func TestDropdownPicksToday(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	trigger := f32.Pt(float32(h.v.ddRect.Min.X+h.v.ddRect.Max.X)/2, float32(barH)/2)
	h.click(trigger)
	h.frame(time.Millisecond)
	if !h.v.ddOpen {
		t.Fatal("the trigger did not open the dropdown")
	}
	h.frame(time.Second) // past the pop-in
	// Rows start under the trigger: 14 below the bar's middle, 4 gap, 4 pad, 30 a row.
	row := f32.Pt(trigger.X, float32(barH)/2+14+4+4+2*30+15)
	h.click(row)
	h.frame(time.Millisecond)
	if h.v.Messages != graph.MessagesToday || h.v.ddOpen {
		t.Fatalf("Messages = %v, open %v; want Today and closed", h.v.Messages, h.v.ddOpen)
	}
}

func TestScrollStaysInRange(t *testing.T) {
	h := newHarness(FakeMany(shotNow, 24))
	h.frame(0)
	h.frame(0) // the scroll range comes from the last frame's map
	p := f32.Pt(200, 300)
	h.move(p)
	h.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: p, Scroll: f32.Pt(0, 1e6)})
	h.frame(time.Millisecond)
	h.frame(time.Millisecond)
	viewH := float32(h.v.mapRect.Dy())
	full := graph.Layout(h.f.Graph, graph.Options{Width: mapMaxW}).Height
	if h.v.scroll <= 0 || h.v.scroll > full-viewH+1 {
		t.Fatalf("scroll %v, want in (0, %v]", h.v.scroll, full-viewH)
	}
	// Only lanes in view are laid out, and the last one is.
	lanes := h.f.Graph.Lanes()
	last := lanes[len(lanes)-1]
	if _, _, ok := h.v.lane(h.f.Graph, last.ID); !ok {
		t.Fatal("the last lane is not drawn at the bottom")
	}
	if _, _, ok := h.v.lane(h.f.Graph, lanes[0].ID); ok {
		t.Fatal("the first lane is still laid out scrolled away")
	}
}

func TestTrainAndText(t *testing.T) {
	f := Fake(shotNow)
	d := graph.Layout(f.Graph, graph.Options{Width: 1000})
	for _, lb := range d.Lanes {
		x, ok := TrainX(&d, lb)
		switch lb.Lane.ID {
		case "w1", "w7", FakeOrchestrator + "/q1":
			if ok {
				t.Errorf("%s has a train at %v, want none", lb.Lane.ID, x)
			}
		case "w3", "w4":
			want := d.StageX(graph.StageWorking)
			if !ok || x != want {
				t.Errorf("%s train at %v %v, want Working %v", lb.Lane.ID, x, ok, want)
			}
		case "w5", "w6":
			want := d.StageX(graph.StageCI)
			if !ok || x != want {
				t.Errorf("%s train at %v %v, want CI %v", lb.Lane.ID, x, ok, want)
			}
		}
	}
	// Every active stage sits directly on its stage column and agrees with StateText.
	for _, tc := range []struct {
		stage graph.Stage
		state model.LaneState
		want  string
	}{
		{graph.StageClaimed, model.LaneIdle, "Claimed"},
		{graph.StageWorking, model.LaneWorking, "Working"},
		{graph.StagePushed, model.LaneWorking, "Pushed"},
		{graph.StagePR, model.LanePROpen, "PR open"},
		{graph.StageCI, model.LaneCI, "CI"},
	} {
		g := graph.Graph{Repos: []graph.Repo{{Root: "/r", Base: "main", Groups: []graph.Group{{
			Name:  graph.OwnGroup,
			Lanes: []*graph.Lane{{ID: "x", Workspace: "x", Stage: tc.stage, State: tc.state, Land: graph.LandRail}},
		}}}}}
		dd := graph.Layout(g, graph.Options{Width: 1000})
		lb := dd.Lanes[0]
		if x, ok := TrainX(&dd, lb); !ok || x != dd.StageX(tc.stage) {
			t.Errorf("stage %v: train at %v %v, want column %v", tc.stage, x, ok, dd.StageX(tc.stage))
		}
		if got := StateText(lb.Lane); got != tc.want {
			t.Errorf("stage %v: StateText = %q, want %q", tc.stage, got, tc.want)
		}
	}
	lanes := map[string]*graph.Lane{}
	for _, l := range f.Graph.Lanes() {
		lanes[l.ID] = l
	}
	for id, want := range map[string]string{"w3": "needs you 3m", "w5": "Respawned", "w6": "checks green", "w4": "working 110m"} {
		if got := meta(lanes[id]); got != want {
			t.Errorf("meta(%s) = %q, want %q", id, got, want)
		}
	}
	first := *lanes["w5"]
	first.Escalated = false
	if got := meta(&first); got != "CI failed" {
		t.Errorf("a first red reads %q, want CI failed", got)
	}
	if got := DriverText(lanes["w5"]); got != "Sol xhigh → Opus high" {
		t.Errorf("DriverText = %q", got)
	}
	for id, want := range map[string]string{"w3": "In group PR #652 into main", "w4": "Next PR, stacked on #651", "w6": "PR #653 into main"} {
		if got := Lands(lanes[id], "main"); got != want {
			t.Errorf("Lands(%s) = %q, want %q", id, got, want)
		}
	}
}

func TestSplit(t *testing.T) {
	path := []graph.Point{{X: 0, Y: 10}, {X: 100, Y: 10}, {X: 140, Y: 50}}
	b, a := split(path, 120)
	if len(b) != 3 || b[2] != (graph.Point{X: 120, Y: 30}) || a[0] != b[2] || a[len(a)-1] != path[2] {
		t.Fatalf("split = %v | %v", b, a)
	}
}

// BenchmarkFrame24 draws a 24-worker frame with Messages on Today.
func BenchmarkFrame24(b *testing.B) { benchFrame24(b, false) }

// BenchmarkFrame24Inspector is BenchmarkFrame24 with a worker selected and
// the inspector beside the map.
func BenchmarkFrame24Inspector(b *testing.B) { benchFrame24(b, true) }

func benchFrame24(b *testing.B, inspect bool) {
	f := FakeMany(shotNow, 24)
	v := &View{Messages: graph.MessagesToday}
	if inspect {
		v.Selected = f.Graph.Lanes()[0].ID
		f.Inspect = Inspect{Question: "Scroll or wrap?", Options: []crew.Option{{Label: "Scroll"}, {Label: "Wrap"}},
			Messages: []Post{{At: shotNow, From: "pitwall", To: "ENG-1", Text: "Past the timebox."}}, Presets: []string{"Opus high", "Sol xhigh"}}
	}
	th := theme.Dark()
	var r input.Router
	var ops op.Ops
	b.ReportAllocs()
	for b.Loop() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1440, 900)), Now: f.Now}
		v.Layout(gtx, th, f)
		r.Frame(&ops)
	}
}

// laneOf is lane id of f.
func laneOf(t *testing.T, f Frame, id string) *graph.Lane {
	t.Helper()
	for _, l := range f.Graph.Lanes() {
		if l.ID == id {
			return l
		}
	}
	t.Fatalf("no lane %s", id)
	return nil
}

func TestMKeyWorksWithoutClick(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	h.frame(time.Millisecond)
	h.r.Queue(key.Event{Name: "M", State: key.Press})
	h.frame(time.Millisecond)
	if h.v.Messages != graph.MessagesLive {
		t.Fatalf("M on a just opened map: %v, want Live", h.v.Messages)
	}
}

func TestClickOnGroupJoinSelectsItsLane(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	w1, _, _ := h.v.lane(h.f.Graph, "w1")
	w2, _, _ := h.v.lane(h.f.Graph, "w2")
	// Past halfway down w1's diagonal into #652, inside w2's row and short of the ring.
	a, b := w1.Path[len(w1.Path)-2], w1.Path[len(w1.Path)-1]
	q := graph.Point{X: a.X + 0.6*(b.X-a.X), Y: a.Y + 0.6*(b.Y-a.Y)}
	if q.Y <= w2.Y-graph.Pitch/2 {
		t.Fatalf("probe %v is not in w2's row at %v", q, w2.Y)
	}
	h.click(f32.Pt(float32(h.v.origin.X)+q.X, float32(h.v.origin.Y)+q.Y))
	h.frame(time.Millisecond)
	if h.v.Selected != "w1" {
		t.Fatalf("a click on w1's join selected %q", h.v.Selected)
	}
}

func TestNarrowMapPansToRail(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.size = image.Pt(640, 860)
	h.v.Messages = graph.MessagesLive
	h.frame(0)
	h.frame(time.Millisecond)
	railX := func() int { return h.v.origin.X + int(h.v.d.Rails[0].X) }
	if x := railX(); x < h.size.X {
		t.Fatalf("rail at %d is already in a 640 wide view", x)
	}
	p := f32.Pt(400, 400)
	h.move(p)
	h.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: p, Scroll: f32.Pt(1e6, 0)})
	h.frame(time.Millisecond)
	h.frame(time.Millisecond)
	if x := railX(); x < 0 || x >= h.size.X {
		t.Fatalf("rail at %d after panning right, want inside 0..%d", x, h.size.X)
	}
	if right := h.v.origin.X + int(h.v.d.Width); right != h.size.X {
		t.Errorf("map's right edge at %d, want the view's %d", right, h.size.X)
	}
	// Drawing and hits share the transform: a click on w5 still picks it.
	h.click(h.lanePt(t, "w5"))
	h.frame(time.Millisecond)
	if h.v.Selected != "w5" {
		t.Fatalf("after panning a click on w5 selected %q", h.v.Selected)
	}
}

func TestDoneWithoutPushStaysDashed(t *testing.T) {
	f := Fake(shotNow)
	l := laneOf(t, f, "w7")
	l.Stage, l.State, l.Land, l.Ring = graph.StageWorking, model.LaneDone, graph.LandRail, nil
	d := graph.Layout(f.Graph, graph.Options{Width: 1000})
	for _, lb := range d.Lanes {
		if lb.Lane != l {
			continue
		}
		if x, end := solidX(&d, lb), lb.Path[len(lb.Path)-1].X; x != d.StageX(graph.StageWorking) || x >= end {
			t.Fatalf("a finished turn with no push is solid to %v (rail %v), want Working %v", x, end, d.StageX(graph.StageWorking))
		}
		return
	}
	t.Fatal("w7 not laid out")
}

func TestAgentErrorIsNotCIFailed(t *testing.T) {
	l := *laneOf(t, Fake(shotNow), "w6") // checks green
	l.State, l.Attention = model.LaneFailed, graph.AttentionFailed
	if got := meta(&l); got != "failed · agent error" {
		t.Fatalf("an agent error on a green PR reads %q", got)
	}
}

func TestSecondaryPressDoesNotSelect(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	p := h.lanePt(t, "w4")
	h.r.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonSecondary, Position: p},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p},
	)
	h.frame(time.Millisecond)
	if h.v.Selected != "" || h.res.Picked != "" {
		t.Fatalf("a secondary click selected %q", h.v.Selected)
	}
	// A primary press that moves off the lane before release picks nothing.
	h.r.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(p.X, 20)},
	)
	h.frame(time.Millisecond)
	if h.v.Selected != "" {
		t.Fatalf("a press dragged off the lane selected %q", h.v.Selected)
	}
}

func TestLongTitleKeepsFewWidths(t *testing.T) {
	f := Fake(shotNow)
	l := laneOf(t, f, "w3")
	l.Title = strings.Repeat("Wide tables scroll sideways ", 36)
	h := newHarness(f)
	h.frame(0)
	if n := len(h.v.widths); n > 200 {
		t.Fatalf("%d widths cached for one long title", n)
	}
	l.Title = "Short"
	h.frame(time.Millisecond)
	for k := range h.v.widths {
		if strings.HasPrefix(k, "Wide tables") {
			t.Fatalf("the old title's prefix %q is still cached", k)
		}
	}
}

// laneBox is lane l's box in d.
func laneBox(t *testing.T, d *graph.Diagram, l *graph.Lane) graph.LaneBox {
	t.Helper()
	for _, lb := range d.Lanes {
		if lb.Lane == l {
			return lb
		}
	}
	t.Fatalf("%s not laid out", l.ID)
	return graph.LaneBox{}
}

// stackedPending is the fake fleet with w4's own PR #655 stacked on #651,
// its CI running.
func stackedPending(t *testing.T) Frame {
	t.Helper()
	f := Fake(shotNow)
	w4 := laneOf(t, f, "w4")
	w4.Ring.PR, w4.Ring.State, w4.Ring.CI = 655, model.PROpen, model.CheckPending
	w4.Stage, w4.State = graph.StageCI, model.LaneCI
	return f
}

func TestStackedHatchHits(t *testing.T) {
	for _, w := range []float32{640, 1440} {
		f := stackedPending(t)
		d := graph.Layout(f.Graph, graph.Options{Width: w})
		lb := laneBox(t, &d, laneOf(t, f, "w4"))
		if _, to, ok := pendingRun(&d, lb); !ok || to < d.StageX(graph.StageCI) {
			t.Fatalf("%v: w4 has no hatch to CI", w)
		}
		if h := d.Hit(graph.Point{X: d.StageX(graph.StageCI) - 25, Y: lb.Y}); h.Kind != graph.HitLane || h.Lane.ID != "w4" {
			t.Errorf("%v: the hatch 25 dp left of CI hit %v %v, want w4", w, h.Kind, h.Lane)
		}
		if end := lb.Path[len(lb.Path)-1].X; end != d.StageX(graph.StagePR) {
			t.Errorf("%v: w4's route ends at %v, want its ring at PR", w, end)
		}
	}
}

func TestPlannedStackedHatchDoesNotHit(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	d := &h.v.d
	lb := laneBox(t, d, laneOf(t, h.f, "w4"))
	p := f32.Pt(float32(h.v.origin.X)+d.StageX(graph.StageCI)-25, float32(h.v.origin.Y)+lb.Y)
	h.move(p)
	h.frame(time.Millisecond)
	if h.res.Hover.Kind != graph.HitNone {
		t.Errorf("hover beside planned PR = %+v, want no hit", h.res.Hover)
	}
	h.click(p)
	h.frame(time.Millisecond)
	if h.res.Picked != "" {
		t.Errorf("click beside planned PR picked %q, want no pick", h.res.Picked)
	}
}

// near reports colors within the GPU's antialiasing noise.
func near(a color.RGBA, b color.NRGBA) bool {
	return !far(a.R, b.R) && !far(a.G, b.G) && !far(a.B, b.B)
}

// TestLargeTextKeepsStackedHatch renders w4's hatch at 640 dp with 32 sp
// text in both themes: the status text's halo leaves the hatch's fill
// showing between PR and CI, where the halos of its own text and of the
// row above once erased it.
func TestLargeTextKeepsStackedHatch(t *testing.T) {
	lc, _ := config.Builtin("aide-light")
	light, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range []*theme.Theme{theme.Dark(), light} {
		th.TextSize = 32
		f := stackedPending(t)
		v := &View{}
		img := render(t, th, image.Pt(640, 860), v, f, nil)
		lb := laneBox(t, &v.d, laneOf(t, f, "w4"))
		fill := theme.Mix(th.Bg, th.Blue, 0.30)
		x0 := max(v.origin.X+int(v.d.StageX(graph.StagePR))+16, 0)
		x1 := min(v.origin.X+int(v.d.StageX(graph.StageCI))-12, 640)
		y := v.origin.Y + int(lb.Y)
		if x1-x0 < 20 {
			t.Fatalf("the hatch is off screen: %d to %d", x0, x1)
		}
		n := 0
		for x := x0; x < x1; x++ {
			for dy := -2; dy <= 2; dy++ {
				if near(img.RGBAAt(x, y+dy), fill) {
					n++
				}
			}
		}
		if n < (x1-x0)*5/8 { // the fill shows between the stripes, about a sixth
			t.Errorf("bg %v: %d of %d hatch pixels show its fill", th.Bg, n, (x1-x0)*5)
		}
	}
}

func TestOwnPendingPRIsHatched(t *testing.T) {
	f := Fake(shotNow)
	l := laneOf(t, f, "w6")
	l.Ring.CI = model.CheckPending
	// w4's own PR stacks on #651: its route stops at its ring at PR.
	w4 := laneOf(t, f, "w4")
	w4.Ring.PR, w4.Ring.State, w4.Ring.CI = 655, model.PROpen, model.CheckPending
	w4.Stage, w4.State = graph.StageCI, model.LaneCI
	d := graph.Layout(f.Graph, graph.Options{Width: 1000})
	for _, l := range []*graph.Lane{l, w4} {
		from, to, ok := pendingRun(&d, laneBox(t, &d, l))
		if !ok || from != d.StageX(graph.StagePR) || to < d.StageX(graph.StageCI) {
			t.Errorf("%s pending own PR: hatch %v to %v %v, want PR to CI", l.ID, from, to, ok)
		}
	}
	g := Fake(shotNow)
	gd := graph.Layout(g.Graph, graph.Options{Width: 1000})
	if _, _, ok := pendingRun(&gd, laneBox(t, &gd, laneOf(t, g, "w6"))); ok {
		t.Error("green checks are hatched")
	}
}

func TestDonePushedWithoutPRStopsAtPushed(t *testing.T) {
	f := Fake(shotNow)
	l := laneOf(t, f, "w6")
	l.Stage, l.State, l.Land, l.Ring = graph.StagePushed, model.LaneDone, graph.LandRail, nil
	d := graph.Layout(f.Graph, graph.Options{Width: 1000})
	if x := solidX(&d, laneBox(t, &d, l)); x != d.StageX(graph.StagePushed) {
		t.Fatalf("a finished pushed lane with no PR is solid to %v, want Pushed %v", x, d.StageX(graph.StagePushed))
	}
	// A group lane's push is in its group's PR: solid to the ring, as A+.
	w1 := laneOf(t, f, "w1")
	lb := laneBox(t, &d, w1)
	if x := solidX(&d, lb); x != lb.Path[len(lb.Path)-1].X {
		t.Errorf("a pushed group lane is solid to %v, want its ring", x)
	}
}

func TestLabelBeatsNearbyDiagonal(t *testing.T) {
	f := Fake(shotNow)
	// w2 rides straight into #652 between w1's and w3's diagonals; a long
	// title runs its label up to w1's.
	laneOf(t, f, "w2").Title = strings.Repeat("Copy a table as Markdown ", 6)
	d := graph.Layout(f.Graph, graph.Options{Width: 1000})
	lb := laneBox(t, &d, laneOf(t, f, "w2"))
	// The label's top right corner, about 7 dp from w1's diagonal.
	p := graph.Point{X: lb.Label.Box.Max.X - 1, Y: lb.Label.Box.Min.Y + 1}
	if h := d.Hit(p); h.Kind != graph.HitLane || h.Lane.ID != "w2" {
		got := ""
		if h.Lane != nil {
			got = h.Lane.ID
		}
		t.Fatalf("a click on the end of w2's label hit %v %q", h.Kind, got)
	}
}

func TestReleaseOutsideMapDoesNotSelect(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.size = image.Pt(1440, 400) // short enough to scroll
	h.frame(0)
	lb, _, _ := h.v.lane(h.f.Graph, "w1")
	// Scroll w1's line to 2 px under the map's top edge.
	h.v.scroll = lb.Y - 2
	h.frame(time.Millisecond)
	press := f32.Pt(h.lanePt(t, "w1").X, float32(h.v.mapRect.Min.Y)+2)
	release := f32.Pt(press.X, float32(h.v.mapRect.Min.Y)-2)
	if h.v.workerAt(press.Round()) != "w1" || h.v.workerAt(release.Round()) != "w1" {
		t.Fatalf("w1 not under both the press and the release")
	}
	h.r.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: press},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: release},
	)
	h.frame(time.Millisecond)
	if h.v.Selected != "" {
		t.Fatalf("a release over the bar selected %q", h.v.Selected)
	}
}

func TestStepRevealsAcross(t *testing.T) {
	f := Fake(shotNow)
	// w1 is newly claimed with a short label: its train and text sit at Claimed.
	w1 := laneOf(t, f, "w1")
	w1.Stage, w1.State, w1.Title, w1.Driver = graph.StageClaimed, model.LaneWorking, "", graph.Driver{}
	h := newHarness(f)
	h.size = image.Pt(640, 860)
	h.v.Messages = graph.MessagesLive
	h.frame(0)
	// Pan right to the rail, then step to w1.
	h.v.panX = 1e6
	h.v.Selected = ""
	h.frame(time.Millisecond)
	h.r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press})
	h.frame(time.Millisecond)
	h.frame(time.Millisecond)
	lb, _, ok := h.v.lane(f.Graph, "w1")
	if h.v.Selected != "w1" || !ok {
		t.Fatalf("Down selected %q", h.v.Selected)
	}
	x0, x1 := float32(h.v.origin.X)+lb.Label.Box.Min.X, float32(h.v.origin.X)+lb.Label.Box.Max.X
	if x1 <= 0 || x0 >= float32(h.size.X) {
		t.Fatalf("w1's label at %v..%v, outside the %d wide view", x0, x1, h.size.X)
	}
}

func TestLiveExpiryWakes(t *testing.T) {
	f := Fake(shotNow)
	f.Messages = []graph.Message{{From: FakeOrchestrator, To: "w4", At: shotNow.Add(-graph.LiveWindow + time.Second), Kind: "brief", Delivered: true}}
	h := newHarness(f)
	h.v.Messages = graph.MessagesLive
	h.frame(0)
	at, ok := h.r.WakeupTime()
	if !ok || at.After(h.now.Add(time.Second)) {
		t.Fatalf("wakeup %v %v, want by %v when the arrow leaves Live", at, ok, h.now.Add(time.Second))
	}
	// The wakeup lands on the window's edge: that idle frame drops the
	// arrow and asks for no wakeup at 0.
	edge := f.Messages[0].At.Add(graph.LiveWindow)
	if e := graph.Edges(f.Messages, graph.MessagesLive, edge, ""); len(e) != 0 {
		t.Errorf("at the window's edge Live keeps %+v", e)
	}
	if d := nextChange(f.Messages, graph.MessagesLive, edge); d != 0 {
		t.Errorf("at the window's edge the next change is %v, want none", d)
	}
	grey := f.Messages[0].At.Add(10 * time.Minute)
	if e := graph.Edges(f.Messages, graph.MessagesLive, grey, ""); len(e) != 1 || edgeColor(h.th, e[0], grey) != theme.Mix(h.th.Bg, h.th.Fg, 0.35) {
		t.Errorf("at its grey wakeup the arrow is not grey: %+v", e)
	}
	if d := nextChange(f.Messages, graph.MessagesToday, shotNow); d != 0 {
		t.Errorf("Today waits %v for a long grey arrow, want nothing", d)
	}
}

func TestUpDownStepWorkers(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	press := func(name key.Name) {
		h.r.Queue(key.Event{Name: name, State: key.Press})
		h.frame(time.Millisecond)
	}
	for _, want := range []string{"w1", "w2", "w3", "w5"} { // q1 is queued
		press(key.NameDownArrow)
		if h.v.Selected != want || h.res.Picked != want {
			t.Fatalf("Down selected %q (picked %q), want %s", h.v.Selected, h.res.Picked, want)
		}
	}
	press(key.NameUpArrow)
	if h.v.Selected != "w3" {
		t.Fatalf("Up selected %q, want w3", h.v.Selected)
	}

	m := newHarness(FakeMany(shotNow, 24))
	m.frame(0)
	m.r.Queue(key.Event{Name: key.NameUpArrow, State: key.Press})
	m.frame(time.Millisecond)
	m.frame(time.Millisecond)
	lanes := m.f.Graph.Lanes()
	last := lanes[len(lanes)-2].ID // the last is queued
	lb, _, ok := m.v.lane(m.f.Graph, last)
	if m.v.Selected != last || !ok {
		t.Fatalf("Up from none selected %q, want %s laid out", m.v.Selected, last)
	}
	if y := float32(m.v.origin.Y) + lb.Y; y < float32(m.v.mapRect.Min.Y) || y > float32(m.v.mapRect.Max.Y) {
		t.Fatalf("selected lane at y %v, outside the map %v", y, m.v.mapRect)
	}
}

// cardH is lane id's card height in px at maxH.
func cardH(t *testing.T, f Frame, l *graph.Lane, maxH int) int {
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: f.Now}
	th := theme.Dark()
	return cardBody(gtx, th, th.SurfaceElevated, f, l, "main", 300, maxH)
}

func TestCardFitsShortWindow(t *testing.T) {
	f := Fake(shotNow)
	var items []crew.Item
	for i := range 16 {
		items = append(items, crew.Item{Key: "s" + string(rune('a'+i)), Name: "Subagent", State: model.LaneWorking, Start: shotNow})
	}
	f.Crew["w4"] = items
	l := laneOf(t, f, "w4")
	if h := cardH(t, f, l, 390); h > 390 {
		t.Fatalf("a 16 crew card is %d px in 390", h)
	}
	if h := cardH(t, f, l, 2000); h < 16*20 {
		t.Fatalf("with room the card is %d px, want every crew lane", h)
	}
}

func TestQueuedCardWithoutWaits(t *testing.T) {
	f := Fake(shotNow)
	q := *laneOf(t, f, FakeOrchestrator+"/q1")
	with := cardH(t, f, &q, 2000)
	q.WaitsFor = nil
	if without := cardH(t, f, &q, 2000); with-without != 22 {
		t.Fatalf("card %d px with a wait and %d without, want one row less", with, without)
	}
}

func TestLabelInkReadsOnLight(t *testing.T) {
	lc, _ := config.Builtin("aide-light")
	light, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range []*theme.Theme{theme.Dark(), light} {
		for _, c := range []struct {
			name string
			c    color.NRGBA
		}{
			{"working", th.StateWorking}, {"pr-open", th.StatePROpen}, {"needs-you", th.StateNeedsYou},
			{"failed", th.StateFailed}, {"done", th.StateDone}, {"idle", th.StateIdle}, {"stalled", th.StateStalled}, {"merged", th.StateMerged},
		} {
			if got := theme.Contrast(ink(th, c.c), th.Bg); got < theme.MinContrast {
				t.Errorf("%s label at %.2f:1 on bg %v", c.name, got, th.Bg)
			}
		}
	}
}

// TestLargeHeaderKeepsFirstRoute renders 40 sp text at 1440 dp: the
// group header's mask stops above w1's line under it.
func TestLargeHeaderKeepsFirstRoute(t *testing.T) {
	th := theme.Dark()
	th.TextSize = 40
	f := Fake(shotNow)
	v := &View{Messages: graph.MessagesOff}
	img := render(t, th, image.Pt(1440, 860), v, f, nil)
	w1 := laneOf(t, f, "w1")
	lb := laneBox(t, &v.d, w1)
	col := laneColor(th, w1)
	x0, y := v.origin.X+int(lb.Path[0].X)+20, v.origin.Y+int(lb.Y)
	n := 0
	for x := x0; x < x0+190; x++ {
		for dy := -1; dy <= 1; dy++ {
			if near(img.RGBAAt(x, y+dy), col) {
				n++
			}
		}
	}
	if n < 190 {
		t.Errorf("%d of %d pixels of w1's line under its header show", n, 190*3)
	}
}

func TestNeedsYouDrawsYellowLineAndHead(t *testing.T) {
	th := theme.Dark()
	f := fakeThreeNoPlan(shotNow)
	v := &View{Messages: graph.MessagesOff}
	img := render(t, th, image.Pt(1440, 900), v, f, nil)
	need := laneOf(t, f, "w1")
	work := laneOf(t, f, "w2")
	if got := laneColor(th, need); got != th.StateNeedsYou {
		t.Fatalf("needs-you laneColor = %v, want StateNeedsYou %v", got, th.StateNeedsYou)
	}
	if th.StateNeedsYou == th.StateWorking {
		t.Fatal("needs-you and working state tokens must differ")
	}
	lb := laneBox(t, &v.d, need)
	tx, ok := TrainX(&v.d, lb)
	if !ok || tx != v.d.StageX(graph.StageWorking) {
		t.Fatalf("needs-you head at %v %v, want Working %v", tx, ok, v.d.StageX(graph.StageWorking))
	}
	y := v.origin.Y + int(lb.Y)
	midX := v.origin.X + int((lb.Path[0].X+tx)/2)
	if p := img.RGBAAt(midX, y); !near(p, th.StateNeedsYou) {
		t.Errorf("needs-you line pixel at (%d,%d) = %v, want yellow %v", midX, y, p, th.StateNeedsYou)
	}
	// Head ring perimeter sits 6dp right of the center (away from the centered ! glyph).
	headX := v.origin.X + int(tx) + 6
	if p := img.RGBAAt(headX, y); !near(p, th.StateNeedsYou) {
		t.Errorf("needs-you head pixel at (%d,%d) = %v, want yellow %v", headX, y, p, th.StateNeedsYou)
	}
	// Working worker uses StateWorking, not bright neon Blue.
	wlb := laneBox(t, &v.d, work)
	wtx, _ := TrainX(&v.d, wlb)
	wMidX := v.origin.X + int((wlb.Path[0].X+wtx)/2)
	if p := img.RGBAAt(wMidX, v.origin.Y+int(wlb.Y)); !near(p, th.StateWorking) {
		t.Errorf("working line pixel = %v, want StateWorking %v", p, th.StateWorking)
	}
}

func TestCenteredAndScrollableLayout(t *testing.T) {
	// 3 workers at 1440x900: centered horizontally and vertically, columns spread to mapMaxW.
	h := newHarness(fakeThreeNoPlan(shotNow))
	h.size = image.Pt(1440, 900)
	h.frame(0)
	if h.v.d.Width != mapMaxW {
		t.Errorf("map width = %v, want %v", h.v.d.Width, mapMaxW)
	}
	leftVis := h.v.origin.X + int(h.v.d.StageX(graph.StageClaimed)-26)
	rightVis := h.size.X - (h.v.origin.X + int(h.v.d.StageX(graph.StageMerged)+24))
	if d := leftVis - rightVis; d < -3 || d > 3 {
		t.Errorf("horizontal margins left=%d right=%d, want centered", leftVis, rightVis)
	}
	topGap := h.v.origin.Y - h.v.mapRect.Min.Y
	botGap := h.v.mapRect.Max.Y - (h.v.origin.Y + int(h.v.d.Height))
	if topGap <= 100 || topGap-botGap < -3 || topGap-botGap > 3 {
		t.Errorf("vertical margins top=%d bottom=%d, want centered", topGap, botGap)
	}

	// 12 workers at 1440x900: taller than the viewport, starts at top and scrolls.
	tall := newHarness(FakeMany(shotNow, 12))
	tall.size = image.Pt(1440, 900)
	tall.frame(0)
	if tall.v.origin.Y != tall.v.mapRect.Min.Y {
		t.Errorf("overflowing map starts at y=%d, want map top %d", tall.v.origin.Y, tall.v.mapRect.Min.Y)
	}
	tall.frame(0)
	p := f32.Pt(400, 400)
	tall.move(p)
	tall.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: p, Scroll: f32.Pt(0, 200)})
	tall.frame(time.Millisecond)
	tall.frame(time.Millisecond)
	if tall.v.scroll <= 0 || tall.v.origin.Y >= tall.v.mapRect.Min.Y {
		t.Errorf("after scroll: scroll=%v origin.Y=%d mapTop=%d", tall.v.scroll, tall.v.origin.Y, tall.v.mapRect.Min.Y)
	}
}

func TestWorkerAddRemoveAnimates(t *testing.T) {
	prev := anim.Reduced()
	anim.SetReduced(false)
	t.Cleanup(func() { anim.SetReduced(prev) })

	screenY := func(h *harness, id string) float32 {
		lb := laneBox(t, &h.v.d, laneOf(t, h.f, id))
		return float32(h.v.origin.Y) + lb.Y
	}
	h := newHarness(fakeThreeNoPlan(shotNow))
	h.size = image.Pt(1440, 900)
	h.frame(0)
	yBefore := screenY(h, "w2")

	// Add a worker at the top of the second repo so w2 shifts down while the map re-centers up.
	added := fakeThreeNoPlan(shotNow)
	extra := fakeLane{"w0", "ENG-3625", "Add worker smoothly", "eng-3625-smooth", model.ProviderCodex, "gpt-6-2-sol", "high", model.LaneWorking, graph.StageWorking, 0, 5 * time.Minute, 5 * time.Minute, 0, 3, 1}.lane(shotNow)
	r1 := &added.Graph.Repos[1].Groups[0]
	r1.Lanes = append([]*graph.Lane{extra}, r1.Lanes...)
	h.f = added

	h.frame(time.Millisecond)
	yStart := screenY(h, "w2")
	if d := yStart - yBefore; d < -1 || d > 1 {
		t.Fatalf("w2 jumped immediately from %v to %v on add", yBefore, yStart)
	}
	if _, ok := h.r.WakeupTime(); !ok {
		t.Fatal("adding a worker scheduled no animation frame")
	}
	h.frame(anim.Slide / 2)
	yMid := screenY(h, "w2")
	h.frame(anim.Slide)
	yEnd := screenY(h, "w2")
	if !(yMid > yBefore && yMid < yEnd) {
		t.Fatalf("w2 motion not smooth: before=%v mid=%v end=%v", yBefore, yMid, yEnd)
	}

	// Remove the added worker: w2 glides back to yBefore without jumping.
	h.f = fakeThreeNoPlan(shotNow)
	h.frame(time.Millisecond)
	if d := screenY(h, "w2") - yEnd; d < -1 || d > 1 {
		t.Fatalf("w2 jumped immediately on remove: got %v, want near %v", screenY(h, "w2"), yEnd)
	}
	h.frame(anim.Slide)
	if d := screenY(h, "w2") - yBefore; d < -1 || d > 1 {
		t.Fatalf("w2 settled at %v after remove, want %v", screenY(h, "w2"), yBefore)
	}

	// Under reduce_motion, rows land at their target immediately.
	anim.SetReduced(true)
	h.f = added
	h.frame(time.Millisecond)
	if d := screenY(h, "w2") - yEnd; d < -1 || d > 1 {
		t.Fatalf("reduce_motion: w2 at %v, want immediate %v", screenY(h, "w2"), yEnd)
	}
}

func TestEdgeLabels(t *testing.T) {
	for _, tc := range []struct {
		e    graph.Edge
		want string
	}{
		{graph.Edge{Kind: "answer", Count: 1}, "reply"},
		{graph.Edge{Kind: "form", Count: 2}, "reply ×2"},
		{graph.Edge{Kind: "ask", Count: 1}, "asks"},
		{graph.Edge{Kind: "ci", Count: 2}, "CI ×2"},
		{graph.Edge{Kind: "nudge", Count: 1}, "nudge"},
		{graph.Edge{Kind: "escalation", Count: 1}, "respawn"},
		{graph.Edge{Kind: "brief", Count: 1}, "brief"},
		{graph.Edge{Kind: "status", Count: 1, All: true}, "to all"},
		{graph.Edge{Kind: "send", Count: 1}, "sent"},
	} {
		if got := edgeLabel(tc.e); got != tc.want {
			t.Errorf("edgeLabel(%+v) = %q, want %q", tc.e, got, tc.want)
		}
	}
}

func TestElapsedClockAdvancesAndSchedulesMinuteTimer(t *testing.T) {
	prev := anim.Reduced()
	anim.SetReduced(true) // isolate the minute timer from working-head ticks
	t.Cleanup(func() { anim.SetReduced(prev) })

	f := fakeThreeNoPlan(shotNow)
	w2 := laneOf(t, f, "w2")
	w2.Elapsed = 28*time.Minute + 15*time.Second
	w2.Start = shotNow.Add(-w2.Elapsed)
	h := newHarness(f)
	h.frame(0)

	wake, ok := h.r.WakeupTime()
	if !ok || wake.IsZero() {
		t.Fatalf("minute timer wakeup = %v %v, want non-zero future time (never every frame)", wake, ok)
	}
	if got, want := wake.Sub(h.now), 45*time.Second; got != want {
		t.Fatalf("next minute tick in %v, want %v", got, want)
	}
	if got := metaAt(w2, h.v.clock); got != "working 28m" {
		t.Fatalf("initial meta = %q, want working 28m", got)
	}

	// Advancing past the minute boundary advances the map text and inspector meter.
	h.frame(45 * time.Second)
	if got := metaAt(w2, h.v.clock); got != "working 29m" {
		t.Errorf("after +45s meta = %q, want working 29m", got)
	}
	if left, _ := MeterText(w2, h.now); left != "29 min, no timebox" {
		t.Errorf("after +45s MeterText = %q, want 29 min, no timebox", left)
	}
	h.frame(2 * time.Minute)
	if got := metaAt(w2, h.v.clock); got != "working 31m" {
		t.Errorf("after +2m45s meta = %q, want working 31m", got)
	}
	if wake, ok := h.r.WakeupTime(); !ok || wake.IsZero() || wake.Sub(h.now) > time.Minute {
		t.Errorf("follow-up minute timer = %v %v (delta %v), want in (0, 1m]", wake, ok, wake.Sub(h.now))
	}

	// A finished worker stays frozen when the clock moves.
	done := laneOf(t, Fake(shotNow), "w1")
	if got := laneElapsed(done, 5*time.Minute); got != done.Elapsed {
		t.Errorf("done worker elapsed moved to %v, want frozen %v", got, done.Elapsed)
	}
}

func TestStageChangeMovesHead(t *testing.T) {
	prev := anim.Reduced()
	anim.SetReduced(false)
	t.Cleanup(func() { anim.SetReduced(prev) })

	f := fakeThreeNoPlan(shotNow)
	h := newHarness(f)
	h.size = image.Pt(1440, 900)
	h.frame(0)
	xWork := h.v.d.StageX(graph.StageWorking)
	xPush := h.v.d.StageX(graph.StagePushed)
	xPR := h.v.d.StageX(graph.StagePR)

	headX := func() float32 {
		lb := laneBox(t, &h.v.d, laneOf(t, h.f, "w2"))
		x, ok := h.v.trainPos(&h.v.d, lb)
		if !ok {
			t.Fatal("w2 lost its head")
		}
		return x
	}
	if got := headX(); got != xWork {
		t.Fatalf("initial head at %v, want Working %v", got, xWork)
	}

	laneOf(t, h.f, "w2").Stage = graph.StagePushed
	h.frame(time.Millisecond)
	if got := headX(); got != xWork {
		t.Fatalf("head jumped immediately to %v on stage change, want start at %v", got, xWork)
	}
	h.frame(anim.Slide / 2)
	mid := headX()
	if !(mid > xWork && mid < xPush) {
		t.Fatalf("mid-transition head at %v, want between %v and %v", mid, xWork, xPush)
	}
	h.frame(anim.Slide)
	if got := headX(); got != xPush {
		t.Fatalf("settled head at %v, want Pushed %v", got, xPush)
	}
	if len(h.v.trainX) != 0 {
		t.Errorf("trainX not cleared after settling: %+v", h.v.trainX)
	}

	anim.SetReduced(true)
	laneOf(t, h.f, "w2").Stage = graph.StagePR
	h.frame(time.Millisecond)
	if got := headX(); got != xPR {
		t.Fatalf("reduce_motion head at %v, want immediate PR %v", got, xPR)
	}
}

func TestWorkingHeadActivityAndReduceMotion(t *testing.T) {
	prev := anim.Reduced()
	t.Cleanup(func() { anim.SetReduced(prev) })

	// Only actively working and pending-CI lanes show live head activity; idle/stalled lines differ.
	idle := &graph.Lane{ID: "i", State: model.LaneIdle, Stage: graph.StageWorking}
	work := &graph.Lane{ID: "w", State: model.LaneWorking, Stage: graph.StageWorking}
	need := &graph.Lane{ID: "n", State: model.LaneNeedsYou, Stage: graph.StageWorking, Attention: graph.AttentionNeedsYou}
	if !workingHead(work) || workingHead(idle) || workingHead(need) {
		t.Fatalf("workingHead(work=%v, idle=%v, need=%v)", workingHead(work), workingHead(idle), workingHead(need))
	}
	if trainGlyph(idle) != glyphIdle || trainGlyph(work) != glyphWorking {
		t.Fatalf("glyphs idle=%q work=%q, want distinct idle and working glyphs", trainGlyph(idle), trainGlyph(work))
	}

	anim.SetReduced(false)
	h := newHarness(fakeThreeNoPlan(shotNow))
	h.frame(0)
	wake, ok := h.r.WakeupTime()
	if !ok || wake.IsZero() {
		t.Fatalf("working head wakeup = %v %v, want timed future wakeup (never every frame)", wake, ok)
	}
	if got := wake.Sub(h.now); got < time.Second || got != workTick {
		t.Fatalf("working head wakeup delta = %v, want %v (>= 1s)", got, workTick)
	}
	if workSpinAngle(shotNow) == workSpinAngle(shotNow.Add(time.Second)) {
		t.Error("spinner angle did not advance over 1s")
	}

	// Render two moments 1s apart: working head (w2) changes pixels, needs-you head (w1) stays still.
	headDiff := func(a, b *image.RGBA, f Frame, v *View, id string) int {
		lb := laneBox(t, &v.d, laneOf(t, f, id))
		tx, _ := TrainX(&v.d, lb)
		cx, cy := v.origin.X+int(tx), v.origin.Y+int(lb.Y)
		diff := 0
		for y := cy - 10; y <= cy+10; y++ {
			for x := cx - 10; x <= cx+10; x++ {
				p, q := a.RGBAAt(x, y), b.RGBAAt(x, y)
				if far(p.R, q.R) || far(p.G, q.G) || far(p.B, q.B) {
					diff++
				}
			}
		}
		return diff
	}
	f0 := fakeThreeNoPlan(shotNow)
	f1 := fakeThreeNoPlan(shotNow.Add(time.Second))
	v0, v1 := &View{}, &View{}
	img0 := render(t, theme.Dark(), image.Pt(1440, 900), v0, f0, nil)
	img1 := render(t, theme.Dark(), image.Pt(1440, 900), v1, f1, nil)
	if d := headDiff(img0, img1, f0, v0, "w2"); d == 0 {
		t.Error("working head pixels did not change between t0 and t0+1s")
	}
	if d := headDiff(img0, img1, f0, v0, "w1"); d != 0 {
		t.Errorf("needs-you head changed %d pixels, want static", d)
	}

	// Under reduce_motion: no spinner/pulse wakeup, only the minute timer, and static working head pixels.
	anim.SetReduced(true)
	if workSpinAngle(shotNow.Add(time.Second)) != 0 || workPulseAlpha(shotNow.Add(time.Second)) != 0 {
		t.Error("reduce_motion did not zero spinner angle and pulse alpha")
	}
	hr := newHarness(fakeThreeNoPlan(shotNow))
	hr.frame(0)
	if wake, ok := hr.r.WakeupTime(); !ok || wake.IsZero() || wake.Sub(hr.now) <= time.Second || wake.Sub(hr.now) > time.Minute {
		t.Fatalf("reduce_motion wakeup = %v %v (delta %v), want minute timer only", wake, ok, wake.Sub(hr.now))
	}
	vr0, vr1 := &View{}, &View{}
	rimg0 := render(t, theme.Dark(), image.Pt(1440, 900), vr0, f0, nil)
	rimg1 := render(t, theme.Dark(), image.Pt(1440, 900), vr1, f1, nil)
	if d := headDiff(rimg0, rimg1, f0, vr0, "w2"); d != 0 {
		t.Errorf("reduce_motion working head changed %d pixels, want static", d)
	}
}

func TestLeftPillsStayVisible(t *testing.T) {
	for _, size := range []image.Point{
		{1043, 386},
		{991, 800},
		{1028, 860},
		{1151, 900},
		{1440, 900},
		{1920, 900},
	} {
		for _, mode := range []graph.Messages{graph.MessagesLive, graph.MessagesToday} {
			h := newHarness(fakeThreeNoPlan(shotNow))
			h.size = size
			h.v.Messages = mode
			h.frame(0)
			if len(h.v.d.Nodes) == 0 {
				t.Fatalf("%v mode %v: expected message pills", size, mode)
			}
			for _, n := range h.v.d.Nodes {
				left := h.v.origin.X + int(n.Box.Min.X)
				right := h.v.origin.X + int(n.Box.Max.X)
				if left < 0 || right > h.v.mapRect.Dx() {
					t.Errorf("%v mode %v: pill %s at x=%d..%d clipped outside 0..%d", size, mode, n.ID, left, right, h.v.mapRect.Dx())
				}
			}
		}
	}

	// Revealing a lane near the left from a panned narrow view brings the pills back into view.
	f := fakeThreeNoPlan(shotNow)
	w1 := laneOf(t, f, "w1")
	w1.Stage, w1.Title, w1.Driver = graph.StageClaimed, "", graph.Driver{}
	h := newHarness(f)
	h.size = image.Pt(400, 860) // narrow enough that w1's label leaves the view when panned
	h.v.Messages = graph.MessagesLive
	h.frame(0)
	h.v.panX = 1e6
	h.frame(time.Millisecond)
	h.r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press})
	h.frame(time.Millisecond)
	h.frame(time.Millisecond)
	for _, n := range h.v.d.Nodes {
		if left := h.v.origin.X + int(n.Box.Min.X); left < 0 {
			t.Errorf("after reveal, pill %s clipped at left=%d", n.ID, left)
		}
	}
}

func TestScopeFallbackLabelAndClear(t *testing.T) {
	choices := []graph.Orchestrator{{ID: "one", Name: "One"}, {ID: "two", Name: "Two"}}
	if sel, lab := scopeChoice("", true, choices); sel != 0 || lab != "All (no workers here)" {
		t.Fatalf("fallback label = (%d, %q), want (0, All (no workers here))", sel, lab)
	}
	if sel, lab := scopeChoice("", false, choices); sel != 0 || lab != "All orchestrators" {
		t.Fatalf("explicit all label = (%d, %q), want (0, All orchestrators)", sel, lab)
	}
	if sel, lab := scopeChoice("two", true, choices); sel != 2 || lab != "Two" {
		t.Fatalf("scoped label = (%d, %q), want (2, Two)", sel, lab)
	}

	h := newHarness(Fake(shotNow))
	h.f.Orchestrators = choices
	h.v.Scope = ""
	h.v.FallbackAll = true
	h.frame(0)
	h.frame(0)
	// Opening the scope menu and picking All orchestrators clears FallbackAll.
	h.click(f32.Pt(137, 26))
	h.frame(time.Millisecond)
	h.frame(time.Second)
	h.key(key.NameReturn)
	h.frame(time.Millisecond)
	if h.v.Scope != "" || h.v.FallbackAll {
		t.Fatalf("after picking All: scope=%q fallback=%v, want empty and false", h.v.Scope, h.v.FallbackAll)
	}
}

func TestStatePaletteAndMapLegend(t *testing.T) {
	th := theme.Dark()
	// Every state maps to its distinct design-derived theme token.
	for _, tc := range []struct {
		name string
		lane *graph.Lane
		want color.NRGBA
	}{
		{"working", &graph.Lane{State: model.LaneWorking, Stage: graph.StageWorking}, th.StateWorking},
		{"pr-open", &graph.Lane{State: model.LanePROpen, Stage: graph.StagePR}, th.StatePROpen},
		{"needs-you", &graph.Lane{State: model.LaneNeedsYou, Stage: graph.StageWorking, Attention: graph.AttentionNeedsYou}, th.StateNeedsYou},
		{"failed", &graph.Lane{State: model.LaneFailed, Stage: graph.StageCI, Attention: graph.AttentionFailed}, th.StateFailed},
		{"done", &graph.Lane{State: model.LaneDone, Stage: graph.StageWorking}, th.StateDone},
		{"idle", &graph.Lane{State: model.LaneIdle, Stage: graph.StageWorking, StateFor: 4 * time.Minute}, th.StateIdle},
		{"stalled", &graph.Lane{State: model.LaneIdle, Stage: graph.StagePushed, StateFor: 12 * time.Minute}, th.StateStalled},
		{"merged", &graph.Lane{State: model.LaneMerged, Stage: graph.StageMerged}, th.StateMerged},
	} {
		if got := laneColor(th, tc.lane); got != tc.want {
			t.Errorf("%s laneColor = %v, want %v", tc.name, got, tc.want)
		}
	}
	if th.StateStalled == th.StateNeedsYou || th.StateStalled == th.StateIdle || th.StateStalled == th.StateFailed {
		t.Fatalf("stalled token %v must differ from needs-you %v, idle %v, and failed %v", th.StateStalled, th.StateNeedsYou, th.StateIdle, th.StateFailed)
	}
	if th.StateDone == th.StateIdle || th.StateDone == th.StateMerged {
		t.Fatalf("done token must differ from idle and merged: done=%v idle=%v merged=%v", th.StateDone, th.StateIdle, th.StateMerged)
	}
	if th.StateDone.G <= th.StateDone.R || th.StateDone.G <= th.StateDone.B {
		t.Fatalf("done token %v should be green", th.StateDone)
	}

	// Map structure legend has all five design items.
	syms := legendSymbols(th, Fake(shotNow).Graph)
	var symLabels []string
	for _, s := range syms {
		symLabels = append(symLabels, s.label)
	}
	wantSyms := []string{"Travelled, in its state", "To go", "Stack PR", "Single PR", "main"}
	if strings.Join(symLabels, "|") != strings.Join(wantSyms, "|") {
		t.Fatalf("map legend symbols = %v, want %v", symLabels, wantSyms)
	}

	// Every active state shown on Fake(shotNow) appears in the state legend,
	// with Pushed/Done using a green check ring distinct from Merged's solid green bar.
	stItems := legendStates(th, Fake(shotNow).Graph)
	stByLabel := map[string]legendItem{}
	for _, it := range stItems {
		stByLabel[it.label] = it
	}
	for _, want := range []string{"Working", "CI", "PR open", "Needs you", "Failed", "Pushed", "Merged", "Queued"} {
		if _, ok := stByLabel[want]; !ok {
			t.Errorf("Fake(shotNow) legend missing state %q; got %v", want, stItems)
		}
	}
	if p := stByLabel["Pushed"]; p.kind != legendCheckRing || p.col != th.StateDone {
		t.Errorf("Pushed legend item = %+v, want check-ring in StateDone", p)
	}
	if m := stByLabel["Merged"]; m.kind != legendSwatch || m.col != th.StateMerged {
		t.Errorf("Merged legend item = %+v, want swatch in StateMerged", m)
	}

	// Done, Idle, and Stalled states appear when present on the map, and absent states do not.
	g := graph.Graph{Repos: []graph.Repo{{Root: "/r", Base: "master", Groups: []graph.Group{{
		Name: graph.OwnGroup,
		Lanes: []*graph.Lane{
			{ID: "d", State: model.LaneDone, Stage: graph.StageWorking},
			{ID: "i", State: model.LaneIdle, Stage: graph.StageWorking, StateFor: 4 * time.Minute},
			{ID: "s", State: model.LaneIdle, Stage: graph.StagePushed, StateFor: 12 * time.Minute},
		},
	}}}}}
	doneIdle := legendStates(th, g)
	var labels []string
	for _, it := range doneIdle {
		labels = append(labels, it.label)
	}
	if strings.Join(labels, "|") != "Done|Idle|Stalled" {
		t.Errorf("Done+Idle+Stalled legend states = %v, want [Done Idle Stalled]", labels)
	} else {
		if doneIdle[0].kind != legendCheckRing || doneIdle[0].col != th.StateDone {
			t.Errorf("Done legend item = %+v, want check-ring in StateDone", doneIdle[0])
		}
		if doneIdle[1].kind != legendSwatch || doneIdle[1].col != th.StateIdle {
			t.Errorf("Idle legend item = %+v, want swatch in StateIdle", doneIdle[1])
		}
		if doneIdle[2].kind != legendRing || doneIdle[2].col != th.StateStalled {
			t.Errorf("Stalled legend item = %+v, want amber ring in StateStalled", doneIdle[2])
		}
	}
	if syms := legendSymbols(th, g); syms[len(syms)-1].label != "master" {
		t.Errorf("single master repo legend rail = %q, want master", syms[len(syms)-1].label)
	}
}

func TestHeadLabelsStateDurationAndStallTransition(t *testing.T) {
	prev := anim.Reduced()
	anim.SetReduced(true)
	t.Cleanup(func() { anim.SetReduced(prev) })

	for _, tc := range []struct {
		name string
		lane *graph.Lane
		want string
	}{
		{"working", &graph.Lane{Stage: graph.StageWorking, State: model.LaneWorking, StateFor: 8 * time.Minute}, "working 8m"},
		{"idle", &graph.Lane{Stage: graph.StageWorking, State: model.LaneIdle, StateFor: 4 * time.Minute}, "idle 4m"},
		{"stalled", &graph.Lane{Stage: graph.StageWorking, State: model.LaneIdle, StateFor: 12 * time.Minute}, "stalled 12m"},
		{"needs-you", &graph.Lane{Stage: graph.StageWorking, State: model.LaneNeedsYou, Attention: graph.AttentionNeedsYou, StateFor: 3 * time.Minute}, "needs you 3m"},
		{"done", &graph.Lane{Stage: graph.StageWorking, State: model.LaneDone}, "done"},
		{"pushed-idle", &graph.Lane{Stage: graph.StagePushed, State: model.LaneIdle, StateFor: 6 * time.Minute}, "pushed · idle 6m"},
		{"pushed-stalled", &graph.Lane{Stage: graph.StagePushed, State: model.LaneIdle, StateFor: 12 * time.Minute}, "pushed · stalled 12m"},
		{"pushed-working", &graph.Lane{Stage: graph.StagePushed, State: model.LaneWorking, StateFor: 5 * time.Minute}, "pushed · working 5m"},
		{"pushed-done", &graph.Lane{Stage: graph.StagePushed, State: model.LaneDone}, "pushed · done"},
		{"claimed-idle", &graph.Lane{Stage: graph.StageClaimed, State: model.LaneIdle, StateFor: 2 * time.Minute}, "claimed · idle 2m"},
	} {
		if got := meta(tc.lane); got != tc.want {
			t.Errorf("%s: meta = %q, want %q", tc.name, got, tc.want)
		}
	}

	// An idle worker crossing StallAfter on the live minute timer flips from
	// grey idle to amber stalled while total elapsed stays in MeterText.
	f := fakeThreeNoPlan(shotNow)
	w := laneOf(t, f, "w2")
	w.Stage = graph.StagePushed
	w.State = model.LaneIdle
	w.Start, w.Elapsed = shotNow.Add(-25*time.Minute), 25*time.Minute
	w.StateSince, w.StateFor = shotNow.Add(-9*time.Minute-30*time.Second), 9*time.Minute+30*time.Second
	h := newHarness(f)
	h.frame(0)
	if got := metaAt(w, h.v.clock); got != "pushed · idle 9m" {
		t.Fatalf("before stall: meta = %q, want pushed · idle 9m", got)
	}
	if got := laneColorAt(h.th, w, h.v.clock); got != h.th.StateIdle {
		t.Fatalf("before stall: color = %v, want StateIdle %v", got, h.th.StateIdle)
	}
	if _, ok := TrainX(&h.v.d, laneBox(t, &h.v.d, w)); !ok {
		t.Fatal("idle worker must have a head")
	}

	h.frame(30 * time.Second)
	if got := metaAt(w, h.v.clock); got != "pushed · stalled 10m" {
		t.Fatalf("after +30s: meta = %q, want pushed · stalled 10m", got)
	}
	if got := laneColorAt(h.th, w, h.v.clock); got != h.th.StateStalled {
		t.Fatalf("after +30s: color = %v, want StateStalled %v", got, h.th.StateStalled)
	}
	if left, _ := MeterText(w, h.now); left != "25 min, no timebox" {
		t.Errorf("total elapsed in inspector = %q, want 25 min, no timebox", left)
	}

	// An actively working worker at CI keeps its current state and duration visible.
	ciWork := &graph.Lane{Stage: graph.StageCI, State: model.LaneWorking, StateFor: 6 * time.Minute, Ring: &graph.Ring{PR: 10, CI: model.CheckPass}}
	if got := meta(ciWork); got != "checks green · working 6m" {
		t.Errorf("working after green CI: meta = %q, want checks green · working 6m", got)
	}
	ciPend := &graph.Lane{Stage: graph.StageCI, State: model.LaneWorking, StateFor: 4 * time.Minute, Ring: &graph.Ring{PR: 10, CI: model.CheckPending}}
	if got := meta(ciPend); got != "CI · working 4m" {
		t.Errorf("working during pending CI: meta = %q, want CI · working 4m", got)
	}
}

func TestSameNamedStacksAndContiguousOwnerBrackets(t *testing.T) {
	prev := anim.Reduced()
	anim.SetReduced(false)
	t.Cleanup(func() { anim.SetReduced(prev) })

	r1 := &graph.Ring{Branch: "fleet/shared", Base: "main", PR: 101, State: model.PROpen, Group: true}
	r2 := &graph.Ring{Branch: "fleet/shared", Base: "main", PR: 102, State: model.PROpen, Group: true}
	g := graph.Graph{
		Orchestrators: []graph.Orchestrator{
			{ID: "orch-a", Name: "alpha"},
			{ID: "orch-b", Name: "beta"},
		},
		Repos: []graph.Repo{
			{
				Root: "/src/repo1", Base: "main",
				Groups: []graph.Group{
					{Name: "fleet/shared", Ring: r1, Lanes: []*graph.Lane{{ID: "a1", Workspace: "a1", Owner: "orch-a", Stage: graph.StageWorking, State: model.LaneWorking, Land: graph.LandGroup, Ring: r1}}},
					{Name: "fleet/shared", Ring: r2, Lanes: []*graph.Lane{{ID: "b1", Workspace: "b1", Owner: "orch-b", Stage: graph.StageWorking, State: model.LaneWorking, Land: graph.LandGroup, Ring: r2}}},
				},
			},
			{
				Root: "/src/repo2", Base: "main",
				Groups: []graph.Group{
					{Name: graph.OwnGroup, Lanes: []*graph.Lane{{ID: "a2", Workspace: "a2", Owner: "orch-a", Stage: graph.StageWorking, State: model.LaneWorking, Land: graph.LandRail}}},
				},
			},
		},
	}
	h := newHarness(Frame{Graph: g, Now: shotNow})
	h.v.Messages = graph.MessagesLive
	h.frame(0)
	h.frame(time.Millisecond)
	if len(h.v.motion.ringY) != 2 {
		t.Fatalf("same-named stacks produced %d ring keys, want 2 distinct keys", len(h.v.motion.ringY))
	}
	for k, av := range h.v.motion.ringY {
		if _, moving := av.Eval(h.now); moving {
			t.Errorf("stable same-named stack ring %q restarted animation", k)
		}
	}
	// Non-contiguous rows for orch-a (separated by orch-b) produce 2 bracket runs,
	// so orch-a's bracket never wraps orch-b's row.
	if runs := h.v.ownerSpan["orch-a"]; len(runs) != 2 {
		t.Fatalf("orch-a bracket runs = %v, want 2 separate runs", runs)
	}
}

func TestDoneStackWorkersRenderHeadLabelAndDistinctLineColor(t *testing.T) {
	latteCfg, ok := config.Builtin("catppuccin-latte")
	if !ok {
		t.Fatal("missing catppuccin-latte builtin")
	}
	latte, err := theme.New(latteCfg, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	rgbDist := func(a, b color.RGBA) float64 {
		dr := float64(a.R) - float64(b.R)
		dg := float64(a.G) - float64(b.G)
		db := float64(a.B) - float64(b.B)
		return math.Sqrt(dr*dr + dg*dg + db*db)
	}
	for _, tc := range []struct {
		name string
		th   *theme.Theme
	}{{"aide-dark", theme.Dark()}, {"catppuccin-latte", latte}} {
		t.Run(tc.name, func(t *testing.T) {
			f := Fake(shotNow)
			// w1 is done at Working (like ENG-3531 in the 12-worker demo); w2 stays done at Pushed.
			laneOf(t, f, "w1").Stage = graph.StageWorking
			v := &View{}
			img := render(t, tc.th, image.Pt(1440, 860), v, f, nil)

			for _, id := range []string{"w1", "w2"} {
				lb := laneBox(t, &v.d, laneOf(t, f, id))
				hx := v.origin.X + int(v.d.StageX(lb.Lane.Stage))
				hy := v.origin.Y + int(lb.Y)
				// A done check ring extends to radius ~9.5 dp, past a bare 7 dp line (half-width 3.5).
				ringPx := 0
				for dx := -3; dx <= 3; dx++ {
					for _, dy := range []int{-9, -8, 8, 9} {
						if near(img.RGBAAt(hx+dx, hy+dy), tc.th.StateDone) {
							ringPx++
						}
					}
				}
				if ringPx < 4 {
					t.Errorf("%s (%v): missing done check-ring head at (%d,%d): %d ring pixels", id, lb.Lane.Stage, hx, hy, ringPx)
				}
				// Label text sits to the right of the check ring (x+17..x+65), drawn in ink(th, StateDone).
				// Sample above/below the 7 dp horizontal line (|dy| >= 4) so a bare solid line cannot satisfy this.
				wantInk := ink(tc.th, tc.th.StateDone)
				labelPx := 0
				for x := hx + 17; x <= hx+80; x++ {
					for _, dy := range []int{-7, -6, -5, -4, 4, 5, 6, 7} {
						if near(img.RGBAAt(x, hy+dy), wantInk) {
							labelPx++
						}
					}
				}
				if labelPx < 8 {
					t.Errorf("%s (%v): missing done label right of head: %d ink pixels outside line", id, lb.Lane.Stage, labelPx)
				}
			}

			// Done line (w1) and merged line (w7) must differ visibly in both dark and latte.
			w1 := laneBox(t, &v.d, laneOf(t, f, "w1"))
			w7 := laneBox(t, &v.d, laneOf(t, f, "w7"))
			midX := v.origin.X + int((v.d.StageX(graph.StageClaimed)+v.d.StageX(graph.StageWorking))/2)
			donePx := img.RGBAAt(midX, v.origin.Y+int(w1.Y))
			mergedPx := img.RGBAAt(midX, v.origin.Y+int(w7.Y))
			if !near(donePx, tc.th.StateDone) {
				t.Errorf("done line pixel = %v, want StateDone %v", donePx, tc.th.StateDone)
			}
			if !near(mergedPx, tc.th.StateMerged) {
				t.Errorf("merged line pixel = %v, want StateMerged %v", mergedPx, tc.th.StateMerged)
			}
			if d := rgbDist(donePx, mergedPx); d < 50 {
				t.Errorf("done pixel %v too close to merged pixel %v: RGB dist %.1f, want >= 50", donePx, mergedPx, d)
			}
		})
	}
}

func TestEveryWorkerLaneHasHeadAndLabel(t *testing.T) {
	assertEveryLane := func(t *testing.T, name string, g graph.Graph, width float32) {
		t.Helper()
		d := graph.Layout(g, graph.Options{Width: width})
		if len(d.Lanes) == 0 {
			t.Fatalf("%s: no lanes laid out", name)
		}
		for _, lb := range d.Lanes {
			l := lb.Lane
			tx, hasTrain := TrainX(&d, lb)
			head := laneHead(&d, lb, tx, hasTrain, 0)
			if l.Queued {
				if head.kind != headNone {
					t.Errorf("%s/%s: queued lane got head kind %v, want headNone", name, l.ID, head.kind)
				}
				continue
			}
			if head.kind == headNone {
				t.Errorf("%s/%s (land=%v stage=%v state=%v): missing head", name, l.ID, l.Land, l.Stage, l.State)
			}
			if strings.TrimSpace(head.label) == "" {
				t.Errorf("%s/%s (land=%v stage=%v state=%v): empty head label", name, l.ID, l.Land, l.Stage, l.State)
			}
			end := lb.Path[len(lb.Path)-1]
			switch {
			case l.Stage == graph.StageMerged:
				if head.kind != headMerged || head.at != end || !strings.HasPrefix(head.label, "merged") {
					t.Errorf("%s/%s: merged head = %+v, want headMerged at %v", name, l.ID, head, end)
				}
			case finished(l):
				wantX := min(d.StageX(l.Stage), end.X)
				wantAt := pathPoint(lb.Path, wantX)
				wantLabel := map[graph.Stage]string{
					graph.StageClaimed: "claimed · done",
					graph.StageWorking: "done",
					graph.StagePushed:  "pushed · done",
				}[l.Stage]
				if head.kind != headDone || head.at != wantAt || (wantLabel != "" && head.label != wantLabel) {
					t.Errorf("%s/%s: done head = %+v, want headDone at %v with %q", name, l.ID, head, wantAt, wantLabel)
				}
			default:
				wantAt := pathPoint(lb.Path, tx)
				if (head.kind != headTrain && head.kind != headStalled) || head.at != wantAt {
					t.Errorf("%s/%s: active head = %+v, want train/stalled at %v", name, l.ID, head, wantAt)
				}
			}
		}
	}

	// 1. 3-worker fixture (no fleet plan).
	assertEveryLane(t, "3-workers", fakeThreeNoPlan(shotNow).Graph, 1440)

	// 2. 7-worker mockup fixture (includes LandGroup done workers at StagePushed, LandOwn before ring, merged, queued).
	assertEveryLane(t, "7-workers-fake", Fake(shotNow).Graph, 1440)

	// 3. 12-worker fixture as-is, plus with done stack members across Claimed/Working/Pushed and a started queued task.
	twelve := FakeMany(shotNow, 12)
	assertEveryLane(t, "12-workers", twelve.Graph, 1440)

	twelveDone := FakeMany(shotNow, 12)
	lanes12 := twelveDone.Graph.Lanes()
	lanes12[0].State, lanes12[0].Stage = model.LaneDone, graph.StageWorking
	lanes12[1].State, lanes12[1].Stage = model.LaneDone, graph.StagePushed
	lanes12[3].State, lanes12[3].Stage = model.LaneDone, graph.StageClaimed
	// Convert queued task q4 into a started worker before its stack ring, then test idle, working, and done.
	for _, l := range lanes12 {
		if l.Queued {
			l.Queued = false
			l.Workspace = l.ID
			l.Stage = graph.StageClaimed
			l.State = model.LaneIdle
			break
		}
	}
	assertEveryLane(t, "12-workers-done-and-started", twelveDone.Graph, 1440)

	// 4. Built via graph.Build: stack members (done at Claimed/Working/Pushed, active, idle, stalled),
	//    queued tasks that started (in stack and standalone), and workers before a planned stack ring.
	now := shotNow
	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "fleet", UsedAt: now}},
		Workspaces: []model.Workspace{
			{ID: "orch", SessionID: "s1", Name: "orch", NameSet: true, RepoRoot: "/src/repo", Branch: "main"},
			{ID: "g-done-work", SessionID: "s1", Parent: "orch", Name: "g-done-work", NameSet: true, RepoRoot: "/src/repo", Branch: "b1"},
			{ID: "g-done-push", SessionID: "s1", Parent: "orch", Name: "g-done-push", NameSet: true, RepoRoot: "/src/repo", Branch: "b2"},
			{ID: "g-started-idle", SessionID: "s1", Parent: "orch", Name: "g-started-idle", NameSet: true, RepoRoot: "/src/repo", Branch: "b3"},
			{ID: "g-started-done", SessionID: "s1", Parent: "orch", Name: "g-started-done", NameSet: true, RepoRoot: "/src/repo", Branch: "b4"},
			{ID: "own-base", SessionID: "s1", Parent: "orch", Name: "own-base", NameSet: true, RepoRoot: "/src/repo", Branch: "b5"},
			{ID: "own-before-ring", SessionID: "s1", Parent: "orch", Name: "own-before-ring", NameSet: true, RepoRoot: "/src/repo", Branch: "b6"},
			{ID: "solo-done", SessionID: "s1", Parent: "orch", Name: "solo-done", NameSet: true, RepoRoot: "/src/repo", Branch: "b7"},
			{ID: "solo-merged", SessionID: "s1", Parent: "orch", Name: "solo-merged", NameSet: true, RepoRoot: "/src/repo", Branch: "b8"},
		},
		Panes: []model.Pane{
			{ID: "porch", WorkspaceID: "orch", Provider: model.ProviderClaude},
			{ID: "p1", WorkspaceID: "g-done-work", Provider: model.ProviderCodex},
			{ID: "p2", WorkspaceID: "g-done-push", Provider: model.ProviderCodex},
			{ID: "p3", WorkspaceID: "g-started-idle", Provider: model.ProviderClaude},
			{ID: "p4", WorkspaceID: "g-started-done", Provider: model.ProviderClaude},
			{ID: "p5", WorkspaceID: "own-base", Provider: model.ProviderClaude},
			{ID: "p6", WorkspaceID: "own-before-ring", Provider: model.ProviderCodex},
			{ID: "p7", WorkspaceID: "solo-done", Provider: model.ProviderCodex},
			{ID: "p8", WorkspaceID: "solo-merged", Provider: model.ProviderCodex},
		},
		Activities: []model.Activity{
			{PaneID: "porch", WorkspaceID: "orch", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
			{PaneID: "p1", WorkspaceID: "g-done-work", Provider: model.ProviderCodex, State: model.StateCompleted, UpdatedAt: now},
			{PaneID: "p2", WorkspaceID: "g-done-push", Provider: model.ProviderCodex, State: model.StateCompleted, UpdatedAt: now},
			// g-started-idle has no activity yet (queued task just claimed).
			{PaneID: "p4", WorkspaceID: "g-started-done", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: now},
			{PaneID: "p5", WorkspaceID: "own-base", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
			{PaneID: "p6", WorkspaceID: "own-before-ring", Provider: model.ProviderCodex, State: model.StateCompleted, UpdatedAt: now},
			{PaneID: "p7", WorkspaceID: "solo-done", Provider: model.ProviderCodex, State: model.StateCompleted, UpdatedAt: now},
			{PaneID: "p8", WorkspaceID: "solo-merged", Provider: model.ProviderCodex, State: model.StateCompleted, UpdatedAt: now},
		},
		Stats: map[string]model.BranchStats{
			"g-done-push":     {Pushed: true, DefaultBranch: "main"},
			"own-before-ring": {Pushed: true, DefaultBranch: "main"},
			"solo-done":       {DefaultBranch: "main"},
		},
		PRs: map[string]model.PR{
			"own-base":    {Number: 701, State: model.PROpen, Base: "main"},
			"solo-merged": {Number: 702, State: model.PRMerged, Base: "main"},
		},
		Fleet: map[string]model.FleetPlan{
			"orch": {
				Stacks: []model.FleetStack{{Name: "chat-tables", Branch: "fleet/chat-tables", Base: "main", PR: 652,
					Pull: &model.PR{Number: 652, State: model.PROpen, Base: "main"}}},
				Tasks: []model.FleetTask{
					{ID: "t1", Ticket: "ENG-1", Stack: "chat-tables", Workspace: "g-done-work"},
					{ID: "t2", Ticket: "ENG-2", Stack: "chat-tables", Workspace: "g-done-push"},
					{ID: "t3", Ticket: "ENG-3", Stack: "chat-tables", Workspace: "g-started-idle"},
					{ID: "t4", Ticket: "ENG-4", Stack: "chat-tables", Onto: "b3", Workspace: "g-started-done"},
					{ID: "t5", Ticket: "ENG-5", Workspace: "own-base"},
					{ID: "t6", Ticket: "ENG-6", Onto: "b5", Workspace: "own-before-ring"},
					{ID: "t7", Ticket: "ENG-7", Stack: "chat-tables", Onto: "b4"}, // still queued
				},
			},
		},
	}
	built := graph.Build(graph.Input{State: st, Now: now})
	assertEveryLane(t, "graph-build-matrix", built, 1440)

	// 5. Tall group stack at MinWidth where StagePushed lies on the diagonal bend: head sits on lb.Path.
	tallRing := &graph.Ring{Branch: "fleet/tall", Base: "main", PR: 800, State: model.PROpen, Group: true}
	var tallLanes []*graph.Lane
	for i := range 7 {
		l := fakeLane{
			id: "tw" + string(rune('0'+i)), ticket: "ENG-90" + string(rune('0'+i)), title: "Tall stack lane",
			branch: "tall-" + string(rune('0'+i)), agent: model.ProviderCodex, model: "gpt-6-2-sol",
			state: model.LaneDone, stage: graph.StagePushed,
		}.lane(now)
		l.Land, l.Ring = graph.LandGroup, tallRing
		tallLanes = append(tallLanes, l)
	}
	tallGraph := graph.Graph{Repos: []graph.Repo{{Root: "/src/tall", Base: "main", Groups: []graph.Group{{
		Name: "fleet/tall", Ring: tallRing, Lanes: tallLanes,
	}}}}}
	assertEveryLane(t, "tall-group-stack-narrow", tallGraph, graph.MinWidth)
	tallDiag := graph.Layout(tallGraph, graph.Options{Width: graph.MinWidth})
	outer := tallDiag.Lanes[6]
	outerHead := laneHead(&tallDiag, outer, 0, false, 0)
	if outerHead.at.Y == outer.Y {
		t.Errorf("expected outer lane at MinWidth to place StagePushed head on diagonal bend, got flat Y=%v", outerHead.at.Y)
	}
}
