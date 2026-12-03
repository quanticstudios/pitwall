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
	trigger := f32.Pt(float32(h.size.X)-18-float32(ddW)/2, float32(barH)/2)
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
func BenchmarkFrame24(b *testing.B) {
	f := FakeMany(shotNow, 24)
	v := &View{Messages: graph.MessagesToday}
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

func TestOwnPendingPRIsHatched(t *testing.T) {
	f := Fake(shotNow)
	l := laneOf(t, f, "w6")
	l.Ring.CI = model.CheckPending
	d := graph.Layout(f.Graph, graph.Options{Width: 1000})
	for _, lb := range d.Lanes {
		if lb.Lane == l {
			from, ok := pendingFrom(&d, l)
			if !ok || from != d.StageX(graph.StagePR) || solidX(&d, lb) <= from {
				t.Fatalf("pending own PR: hatch from %v %v, solid to %v; want PR to the train", from, ok, solidX(&d, lb))
			}
		}
	}
	if _, ok := pendingFrom(&d, laneOf(t, Fake(shotNow), "w6")); ok {
		t.Error("green checks are hatched")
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
