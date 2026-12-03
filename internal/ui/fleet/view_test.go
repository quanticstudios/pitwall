package fleet

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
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
	for id, want := range map[string]string{"w3": "38/30m · asks", "w5": "CI failed", "w6": "checks green", "w4": "110/120m"} {
		if got := meta(lanes[id]); got != want {
			t.Errorf("meta(%s) = %q, want %q", id, got, want)
		}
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
