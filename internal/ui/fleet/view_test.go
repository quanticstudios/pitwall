package fleet

import (
	"image"
	"image/color"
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
		case "w3": // 38 of 30 min: as far toward Pushed as it goes
			want := d.StageX(graph.StageWorking) + 0.85*(d.StageX(graph.StagePushed)-d.StageX(graph.StageWorking))
			if !ok || x != want {
				t.Errorf("w3 train at %v %v, want %v", x, ok, want)
			}
		case "w5":
			if !ok || x != d.StageX(graph.StageCI) {
				t.Errorf("w5 train at %v, want CI %v", x, d.StageX(graph.StageCI))
			}
		}
	}
	lanes := map[string]*graph.Lane{}
	for _, l := range f.Graph.Lanes() {
		lanes[l.ID] = l
	}
	for id, want := range map[string]string{"w3": "38/30m · asks", "w5": "2nd red · respawn", "w6": "checks green", "w4": "110/120m"} {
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
	h.size = image.Pt(800, 860)
	h.v.Messages = graph.MessagesLive
	h.frame(0)
	h.frame(time.Millisecond)
	railX := func() int { return h.v.origin.X + int(h.v.d.Rails[0].X) }
	if x := railX(); x < h.size.X {
		t.Fatalf("rail at %d is already in an 800 wide view", x)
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
	if got := meta(&l); got != "agent error" {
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
	th, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		c    color.NRGBA
	}{{"yellow", th.Yellow}, {"red", th.Red}, {"green", th.Green}, {"purple", th.Purple}, {"blue", th.Blue}} {
		if got := theme.Contrast(ink(th, c.c), th.Bg); got < theme.MinContrast {
			t.Errorf("%s label at %.2f:1 on the light map", c.name, got)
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
