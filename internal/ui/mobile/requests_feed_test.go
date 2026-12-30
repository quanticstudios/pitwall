//go:build !android

package mobile

import (
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// feedRig drives the feed with a clock of its own.
type feedRig struct {
	a     *App
	r     input.Router
	ops   op.Ops
	now   time.Time
	size  image.Point
	scale float32
	text  float32
	ticks int
}

func newFeedRig(t *testing.T) *feedRig {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	g := &feedRig{a: proposalAgentsApp(Theme(), now), now: now, size: image.Pt(360, 780), scale: 1, text: 1}
	g.a.w, g.a.ui = new(app.Window), make(chan func(), 16)
	for _, l := range g.a.links {
		l.conn = new(phone.Conn)
	}
	old := tick
	tick = func() { g.ticks++ }
	t.Cleanup(func() { tick = old })
	return g
}

// frame draws the feed after d more.
func (g *feedRig) frame(d time.Duration) {
	g.now = g.now.Add(d)
	g.ops.Reset()
	g.a.layoutFrame(layout.Context{Ops: &g.ops, Source: g.r.Source(), Now: g.now,
		Metric: unit.Metric{PxPerDp: g.scale, PxPerSp: g.scale * g.text}, Constraints: layout.Exact(g.size)})
	g.r.Frame(&g.ops)
}

func (g *feedRig) finger(k pointer.Kind, at f32.Point, when time.Duration) {
	g.r.Queue(pointer.Event{Kind: k, Source: pointer.Touch, PointerID: 1, Position: at, Time: when})
	g.frame(8 * time.Millisecond)
}

// node is where the control named label is.
func (g *feedRig) node(t *testing.T, label string) image.Rectangle {
	t.Helper()
	for _, n := range g.r.AppendSemantics(nil) {
		if n.Desc.Label == label {
			return n.Desc.Bounds
		}
	}
	t.Fatalf("no %q on screen", label)
	return image.Rectangle{}
}

func (g *feedRig) has(label string) bool { return slices.Contains(labels(&g.r), label) }

// Allow turns green and sends at once, folds away and closes the gap, stays
// out while the agent has not moved on, and comes back with the reason if the
// call fails.
func TestAllowFoldsAndComesBack(t *testing.T) {
	g := newFeedRig(t)
	key := phone.NS("d", "p-billing")
	g.frame(0)
	g.frame(0)
	before := g.node(t, "since-you-left").Min.Y
	c := g.a.triage.card(key)
	c.allow.Click()
	g.frame(0)
	if !c.sent || g.ticks != 1 {
		t.Fatalf("after Allow: sent %v, %d ticks, want sent and 1", c.sent, g.ticks)
	}
	g.frame(100 * time.Millisecond)
	if k, _ := c.okay.Eval(g.now); k < 0.5 || g.node(t, "since-you-left").Min.Y != before {
		t.Fatalf("100ms in: green %v and the rows below moved, want green before the fold", k)
	}
	g.frame(50 * time.Millisecond)
	g.frame(80 * time.Millisecond)
	mid := g.node(t, "since-you-left").Min.Y
	if mid >= before {
		t.Fatalf("the row below stays at %d while the card folds", mid)
	}
	g.frame(500 * time.Millisecond)
	g.frame(0)
	if g.has("Allow") || g.has("billing") {
		t.Fatal("the answered card is still in the feed")
	}
	g.a.dock.busy = nil
	g.a.requestFailed("d", g.a.fleet.TabsOf("d")[0], errors.New("the box said no"))
	g.frame(16 * time.Millisecond)
	g.frame(500 * time.Millisecond)
	if !g.has("The box said no") {
		t.Fatal("no reason for the failure")
	}
	if got := g.node(t, "since-you-left").Min.Y; got <= before {
		t.Fatalf("the row below is at %d, want under %d with the card and its reason back", got, before)
	}
}

// A quick flick never allows a command; a swipe past the commit point does.
func TestFlickDoesNotAllow(t *testing.T) {
	g := newFeedRig(t)
	g.frame(0)
	g.frame(0)
	c := g.a.triage.card(phone.NS("d", "p-billing"))
	y := float32(g.node(t, "Allow").Min.Y - 40)
	swipe := func(at time.Duration, xs ...float32) {
		g.finger(pointer.Press, f32.Pt(xs[0], y), at)
		for _, x := range xs {
			at += 8 * time.Millisecond
			g.finger(pointer.Move, f32.Pt(x, y), at)
		}
		g.finger(pointer.Release, f32.Pt(xs[len(xs)-1], y), at)
		g.frame(0)
	}
	swipe(0, 60, 90, 120)
	if c.sent || c.drag.v < 1000 {
		t.Fatalf("a flick at %v px/s: sent %v, want fast and not sent", c.drag.v, c.sent)
	}
	g.frame(time.Second)
	swipe(2*time.Second, 60, 120, 180, 240)
	if !c.sent {
		t.Fatal("a swipe past the commit point did not allow")
	}
}

// An answer the agent never took does not stay hidden.
func TestAllowUnansweredReturns(t *testing.T) {
	g := newFeedRig(t)
	g.frame(0)
	c := g.a.triage.card(phone.NS("d", "p-billing"))
	c.allow.Click()
	for range 8 {
		g.frame(100 * time.Millisecond)
	}
	if g.has("Allow") {
		t.Fatal("the card did not fold")
	}
	g.a.dock.busy = nil // the call ended well
	g.frame(0)
	g.frame(settleFor)
	g.frame(time.Second)
	if !g.has("Allow") || c.sent {
		t.Fatal("a request the agent still asks stays hidden")
	}
}

// Once the machine moves the tab on, the feed shows it in its new group.
func TestAllowedAgentMovesOn(t *testing.T) {
	g := newFeedRig(t)
	g.frame(0)
	g.a.triage.card(phone.NS("d", "p-billing")).allow.Click()
	g.frame(0)
	tabs := slices.Clone(g.a.fleet.TabsOf("d"))
	tabs[0].State, tabs[0].Answer, tabs[0].At = "working", false, tabs[0].At+1
	g.a.fleet.Set("d", tabs)
	g.a.refresh()
	g.frame(16 * time.Millisecond)
	if !g.has("billing") || g.a.triage.cards[phone.NS("d", "p-billing")] == nil {
		t.Fatal("the card vanished before it folded")
	}
	for range 8 {
		g.frame(100 * time.Millisecond)
	}
	if !g.has("billing") || g.has("Allow") {
		t.Fatalf("billing is not a working row: %q", labels(&g.r))
	}
}

// Reply opens a stopped agent's chat.
func TestStoppedReply(t *testing.T) {
	g := newFeedRig(t)
	g.frame(0)
	g.a.triage.card(phone.NS("d", "p-away")).openBtn.Click()
	g.frame(0)
	if g.a.chat == nil || g.a.chat.pane != "p-away" {
		t.Fatal("Reply did not open p-away")
	}
}

// swipeRig is one swiped box, 300px wide at 1px per dp.
type swipeRig struct {
	s   swipe
	r   input.Router
	now time.Time
	got int
}

func (g *swipeRig) frame(d time.Duration) float32 {
	g.now = g.now.Add(d)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Now: g.now, Source: g.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	if v := g.s.update(gtx, g, 300); v != 0 {
		g.got = v
	}
	area := clip.Rect(image.Rect(0, 0, 300, 100)).Push(&ops)
	event.Op(&ops, g)
	area.Pop()
	x := g.s.x.Get(gtx)
	g.r.Frame(&ops)
	return x
}

func (g *swipeRig) finger(k pointer.Kind, x float32, at time.Duration) float32 {
	g.r.Queue(pointer.Event{Kind: k, Source: pointer.Touch, PointerID: 1, Position: f32.Pt(x, 50), Time: at})
	return g.frame(0)
}

// A swipe follows the finger 1:1 past the slop, ticks once at the commit
// point, keeps the finger's speed, and can be caught on its way home.
func TestSwipeFollowsAndThrows(t *testing.T) {
	ticks, old := 0, tick
	tick = func() { ticks++ }
	defer func() { tick = old }()
	ms := time.Millisecond

	g := &swipeRig{now: time.Unix(100, 0)}
	g.frame(0)
	g.finger(pointer.Press, 100, 0)
	if x := g.finger(pointer.Move, 108, 10*ms); x != 0 {
		t.Errorf("inside the slop: %v, want 0", x)
	}
	if x := g.finger(pointer.Move, 150, 20*ms); x != 40 {
		t.Errorf("50px in: %v, want 40", x)
	}
	if x := g.finger(pointer.Move, 170, 30*ms); x != 60 {
		t.Errorf("70px in: %v, want 60", x)
	}
	// Held still, then lifted: short of the commit point, so it goes home.
	g.finger(pointer.Release, 170, 300*ms)
	if g.got != 0 || ticks != 0 {
		t.Fatalf("a short swipe: verdict %d, %d ticks", g.got, ticks)
	}
	x := g.frame(40 * ms)
	if x <= 0 || x >= 60 {
		t.Fatalf("40ms after lifting: %v, want between 0 and 60", x)
	}
	// Caught midway it stops there, then follows the finger again.
	if got := g.finger(pointer.Press, 100, 400*ms); got != x {
		t.Errorf("caught at %v, want %v", got, x)
	}
	if got := g.finger(pointer.Move, 130, 410*ms); got != x+20 {
		t.Errorf("moved on to %v, want %v", got, x+20)
	}
	g.finger(pointer.Move, 230, 420*ms)
	g.finger(pointer.Move, 200, 430*ms)
	g.finger(pointer.Move, 240, 440*ms)
	if ticks != 1 {
		t.Errorf("%d ticks past the commit point, want 1", ticks)
	}
	g.finger(pointer.Release, 240, 600*ms)
	if g.got != 1 {
		t.Errorf("verdict %d past the commit point, want 1", g.got)
	}

	// A short, fast flick is thrown past the commit point.
	g = &swipeRig{now: time.Unix(100, 0)}
	g.frame(0)
	g.finger(pointer.Press, 200, 0)
	g.finger(pointer.Move, 180, 10*ms)
	g.finger(pointer.Move, 160, 20*ms)
	g.finger(pointer.Release, 160, 22*ms)
	if g.got != -1 || g.s.v != -2000 {
		t.Errorf("a flick left: verdict %d at %v px/s, want -1 at -2000", g.got, g.s.v)
	}
	g.s.fly(g.now, -1, 300)
	if x := g.frame(300 * ms); x > -300 {
		t.Errorf("flown to %v, want off the card's 300px", x)
	}
}

// TestRequestShots renders the feed and its moves into PITWALL_SHOTS.
func TestRequestShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS to render the feed")
	}
	win, err := headless.NewWindow(720, 1560)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	rig := func(text float32) *feedRig {
		g := newFeedRig(t)
		attachShotFixtureIcons(t, g.a, map[string]string{"arke": "api", "billing": "pitwall", "away": "cart", "race": "cart", "polish": "pitwall"})
		g.size, g.scale, g.text = image.Pt(720, 1560), 2, text
		g.frame(0)
		g.frame(0)
		return g
	}
	shot := func(g *feedRig, name string) {
		t.Helper()
		if err := win.Frame(&g.ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rectangle{Max: g.size})
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	shot(rig(1), "feed")
	shot(rig(2), "feed-200")

	g := rig(1)
	tabs := slices.Clone(g.a.fleet.TabsOf("d"))
	tabs[0].Requests = []remote.Request{{ID: "r", Kind: "approval", Tool: "Bash", Command: "for f in $(git ls-files '*.go'); do gofmt -l \"$f\"; done && go test -race -count=20 ./internal/ui/mobile/... ./internal/ui/anim/... ./internal/phone/... && echo finished"}}
	g.a.fleet.Set("d", tabs)
	g.a.refresh()
	g.frame(0)
	shot(g, "feed-long")

	g = rig(1)
	g.a.triage.card(phone.NS("d", "p-billing")).allow.Click()
	g.frame(0)
	for _, at := range []struct {
		d    time.Duration
		name string
	}{{60, "allow-060"}, {60, "allow-120"}, {20, "allow-140"}, {60, "allow-200"}, {60, "allow-260"}, {300, "allow-560"}} {
		g.frame(at.d * time.Millisecond)
		shot(g, at.name)
	}

	g = rig(1)
	mid := func(name string) f32.Point {
		b := g.node(t, name)
		return f32.Pt(300, float32(b.Min.Y+20))
	}
	at := mid("Allow").Sub(f32.Pt(0, 100))
	g.finger(pointer.Press, at, 0)
	for i := range 6 {
		g.finger(pointer.Move, at.Add(f32.Pt(float32(i+1)*50, 0)), time.Duration(i+1)*8*time.Millisecond)
	}
	shot(g, "swipe-right")
	g.finger(pointer.Release, at.Add(f32.Pt(300, 0)), 50*time.Millisecond)
	g.frame(30 * time.Millisecond)
	shot(g, "swipe-right-fly")
	g.frame(60 * time.Millisecond)
	g.frame(60 * time.Millisecond)
	shot(g, "swipe-right-fold")

	g = rig(1)
	g.finger(pointer.Press, at, 0)
	g.finger(pointer.Move, at.Sub(f32.Pt(100, 0)), 8*time.Millisecond)
	g.finger(pointer.Move, at.Sub(f32.Pt(200, 0)), 16*time.Millisecond)
	shot(g, "swipe-left")

	g = rig(1)
	g.a.triage.card(phone.NS("d", "p-billing")).allow.Click()
	g.frame(0)
	g.frame(200 * time.Millisecond)
	g.a.dock.busy = nil
	g.a.requestFailed("d", g.a.fleet.TabsOf("d")[0], errors.New("desktop did not answer in time"))
	g.frame(16 * time.Millisecond)
	g.frame(600 * time.Millisecond)
	shot(g, "failed")
}
