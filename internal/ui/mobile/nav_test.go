//go:build !android

package mobile

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
)

// navRig is an app on its list, with a clock and a finger.
type navRig struct {
	*App
	r   input.Router
	now time.Time
}

func newNavRig(t *testing.T) *navRig {
	t.Helper()
	now := time.Date(2026, 12, 30, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui, a.focused = new(app.Window), make(chan func(), 256), true
	for _, m := range a.fleet.Machines {
		a.fleet.Client(m.ID).Server = ":"
	}
	g := &navRig{App: a, now: now}
	g.frame(0)
	return g
}

func (g *navRig) frame(after time.Duration) {
	g.now = g.now.Add(after)
	runShellFrame(g.App, &g.r, g.now)
}

func (g *navRig) open(tab string) {
	g.openChat(phone.NS("b", tab))
	for i := range 30 {
		g.chat.data.Entries = append(g.chat.data.Entries, flow.Entry{Seq: int64(i + 1), Kind: flow.EntryUser, Text: fmt.Sprintf("Prompt %d.", i)})
	}
	g.frame(0)
}

func (g *navRig) settle() {
	for range 40 {
		g.frame(16 * time.Millisecond)
	}
}

// touch moves the finger and draws a frame 16ms later.
func (g *navRig) touch(kind pointer.Kind, x, y float32) {
	g.now = g.now.Add(16 * time.Millisecond)
	g.r.Queue(pointer.Event{Kind: kind, Source: pointer.Touch, PointerID: 1, Position: f32.Pt(x, y), Time: time.Duration(g.now.UnixNano())})
	g.frame(0)
}

func (g *navRig) x() float32 { x, _ := g.nav.x.Eval(g.now); return x }

// TestChatPushTurnsAround: Back midway through a chat's way in lets go of
// the chat at once, keeps its draft, and moves back from where it was.
func TestChatPushTurnsAround(t *testing.T) {
	g := newNavRig(t)
	g.open("race")
	if x := g.x(); x != 0 {
		t.Fatalf("the chat starts at %v, want off screen", x)
	}
	g.frame(50 * time.Millisecond)
	mid := g.x()
	if mid < 0.1 || mid > 0.95 || !g.nav.other.ok {
		t.Fatalf("50ms in the chat is at %v, list kept %v", mid, g.nav.other.ok)
	}
	g.chat.cmp.ed.SetText("unsent")
	g.r.Queue(key.Event{Name: key.NameBack, State: key.Press})
	g.frame(0)
	if g.chat != nil || g.links["b"].watching != "" {
		t.Fatalf("Back left the chat %v, watching %q", g.chat, g.links["b"].watching)
	}
	g.frame(0)
	if x := g.x(); x != mid {
		t.Fatalf("the way back starts at %v, want %v", x, mid)
	}
	g.settle()
	if x := g.x(); x != 0 || g.nav.other.ok {
		t.Fatalf("at rest at %v, chat still drawn %v", x, g.nav.other.ok)
	}
	g.open("race")
	if got := g.chat.cmp.ed.Text(); got != "unsent" {
		t.Fatalf("draft %q", got)
	}
}

// TestEdgeDrag: the chat follows a finger from the left edge 1:1, and goes
// to the end the finger projects to.
func TestEdgeDrag(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps []float32
		hold  time.Duration
		stays bool
	}{
		{"short and slow", []float32{20, 60, 100}, 200 * time.Millisecond, true},
		{"past the middle", []float32{20, 120, 220}, 200 * time.Millisecond, false},
		{"short and thrown", []float32{20, 40, 60}, 0, false},
		{"thrown back", []float32{20, 250, 250, 250, 250, 220, 190}, 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newNavRig(t)
			g.open("race")
			g.settle()
			g.touch(pointer.Press, 10, 400)
			for _, x := range c.steps {
				g.touch(pointer.Move, x, 402)
				if got, want := (1-g.x())*360, x-c.steps[0]; got < want-1 || got > want+1 {
					t.Fatalf("finger at %v: the chat is at %v, want %v", x, got, want)
				}
			}
			if g.chat == nil || !g.nav.other.ok {
				t.Fatal("no list under the dragged chat")
			}
			g.now = g.now.Add(c.hold)
			g.touch(pointer.Release, c.steps[len(c.steps)-1], 402)
			if (g.chat != nil) != c.stays {
				t.Fatalf("chat open %v, want %v", g.chat != nil, c.stays)
			}
			g.settle()
			if x := g.x(); (x == 1) != c.stays || g.nav.other.ok {
				t.Fatalf("at rest at %v", x)
			}
		})
	}
}

// TestEdgeDragLeavesTheRest: on the edge, a drag down still scrolls the
// chat, and a tap still presses Back.
func TestEdgeDragLeavesTheRest(t *testing.T) {
	g := newNavRig(t)
	g.open("race")
	g.settle()
	g.touch(pointer.Press, 18, 300)
	for y := float32(310); y <= 400; y += 15 {
		g.touch(pointer.Move, 18+(y-300)/5, y)
	}
	g.touch(pointer.Move, 200, 400) // the scroll has the finger now
	if x := g.x(); x != 1 || !g.chat.list.Position.BeforeEnd {
		t.Fatalf("drag down: chat at %v, scrolled %v", x, g.chat.list.Position.BeforeEnd)
	}
	g.touch(pointer.Release, 200, 400)

	var back image.Rectangle
	for _, n := range g.r.AppendSemantics(nil) {
		if n.Desc.Label == "Back" && back.Empty() {
			back = n.Desc.Bounds
		}
	}
	if back.Empty() || back.Min.X >= 23 {
		t.Fatalf("Back at %v", back)
	}
	y := float32(back.Min.Y+back.Max.Y) / 2
	g.touch(pointer.Press, 20, y)
	g.touch(pointer.Move, 25, y+1) // a finger is never still
	g.touch(pointer.Release, 25, y+1)
	if g.chat != nil {
		t.Fatal("a tap on Back in the edge did not close the chat")
	}
}

// TestInputGoesToTheScreenComingIn: a row takes a tap while the chat over it
// still slides away, and the list takes none while a chat comes in.
func TestInputGoesToTheScreenComingIn(t *testing.T) {
	g := newNavRig(t)
	var row image.Rectangle
	for _, n := range g.r.AppendSemantics(nil) {
		if n.Desc.Label == "Search" {
			row = n.Desc.Bounds
		}
	}
	if row.Empty() {
		t.Fatal("no Search button")
	}
	at := f32.Pt(float32(row.Min.X+row.Max.X)/2, float32(row.Min.Y+row.Max.Y)/2)
	g.open("race")
	g.touch(pointer.Press, at.X, at.Y)
	g.touch(pointer.Release, at.X, at.Y)
	g.settle()
	g.closeChat()
	g.frame(0)
	if g.list.searching {
		t.Fatal("the list took a tap on its way out")
	}
	g.frame(70 * time.Millisecond)
	if !g.nav.other.ok {
		t.Fatal("the chat was gone at 70ms")
	}
	off := (g.x()) * 90
	g.touch(pointer.Press, at.X-off, at.Y)
	g.touch(pointer.Release, at.X-off, at.Y)
	if !g.list.searching {
		t.Fatal("the leaving chat blocked the list")
	}
}

// TestFileAndTerminalPush: both slide over the chat and drag back to it, and
// reduced motion goes straight there.
func TestFileAndTerminalPush(t *testing.T) {
	for name, open := range map[string]func(*App){
		"file":   func(a *App) { a.reader.v, a.reader.machine = &mdview.View{Invalidate: func() {}}, "b" },
		"screen": func(a *App) { a.chat.scr.show() },
	} {
		t.Run(name, func(t *testing.T) {
			g := newNavRig(t)
			g.open("race")
			g.settle()
			open(g.App)
			g.frame(0)
			if at := g.nav.at; at.depth != 2 || g.x() != 0 || g.nav.otherAt.depth != 1 {
				t.Fatalf("at %+v over %+v, x %v", at, g.nav.otherAt, g.x())
			}
			g.settle()
			g.touch(pointer.Press, 5, 400)
			for _, x := range []float32{20, 120, 240} {
				g.touch(pointer.Move, x, 400)
			}
			if g.nav.otherAt.depth != 1 || !g.nav.other.ok {
				t.Fatal("no chat under the drag")
			}
			g.touch(pointer.Release, 240, 400)
			if g.place().depth != 1 {
				t.Fatalf("dragged back to %+v, want the chat", g.place())
			}
			g.settle()

			anim.SetReduced(true)
			defer anim.SetReduced(false)
			g.closeChat()
			g.frame(0)
			g.frame(0)
			if g.x() != 0 || g.nav.other.ok {
				t.Fatalf("reduced motion still moves: x %v", g.x())
			}
		})
	}
}

// TestNavShots renders the moves at a few times into PITWALL_SHOTS.
func TestNavShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS to render the screen moves")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const scale = 2
	size := image.Pt(360*scale, 780*scale)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	for _, text := range []float32{1, 2} {
		g := newNavRig(t)
		shot := func(name string, after time.Duration) {
			t.Helper()
			g.now = g.now.Add(after)
			var ops op.Ops
			g.layoutFrame(layout.Context{Ops: &ops, Source: g.r.Source(), Now: g.now,
				Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale * text}, Constraints: layout.Exact(size)})
			g.r.Frame(&ops)
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rectangle{Max: size})
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-text%d.png", name, int(text*100))))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
		}
		shot("list", 0)
		g.openChat(phone.NS("b", "race"))
		g.chat.data.Entries = demoEntries()
		shot("open-000", 0)
		shot("open-050", 50*time.Millisecond)
		shot("open-100", 50*time.Millisecond)
		shot("open-300", 200*time.Millisecond)
		drag := func(kind pointer.Kind, x float32) {
			g.r.Queue(pointer.Event{Kind: kind, Source: pointer.Touch, PointerID: 1, Position: f32.Pt(x*scale, 800), Time: time.Duration(g.now.UnixNano())})
		}
		drag(pointer.Press, 5)
		shot("drag-press", 16*time.Millisecond)
		drag(pointer.Move, 20)
		shot("drag-020", 16*time.Millisecond)
		drag(pointer.Move, 200)
		shot("drag-200", 300*time.Millisecond)
		drag(pointer.Release, 200)
		shot("close-000", 300*time.Millisecond)
		shot("close-050", 50*time.Millisecond)
		shot("close-300", 250*time.Millisecond)
	}
}

// TestAChatOpensWithoutAHitch: its text waits for the slide to end, and a
// chat opened again starts from what it showed, laid out already.
func TestAChatOpensWithoutAHitch(t *testing.T) {
	g := newNavRig(t)
	text := func(seq int64, s string) flow.Entry { return flow.Entry{Seq: seq, Kind: flow.EntryUser, Text: s} }
	send := func(name string, es ...flow.Entry) {
		g.chatEvent("b", phone.Event{Name: name, Pane: g.chat.pane, Entries: phone.Entries{Entries: es}})
	}
	g.openChat(phone.NS("b", "race"))
	send("reset", text(1, "See [cart.go](cart.go)."), text(2, "Two."))
	send("entries", text(3, "Three."))
	if len(g.chat.data.Entries) != 0 {
		t.Fatal("text landed before the slide began")
	}
	g.settle()
	if n := len(g.chat.data.Entries); n != 3 {
		t.Fatalf("%d entries after the slide, want 3", n)
	}
	first, second := g.chat.entryRows[1], g.chat.entryRows[2]
	if first == nil || second == nil {
		t.Fatal("no rows laid out")
	}
	g.chat.data.Pending = []*phone.Pending{{Text: "half sent"}}

	g.closeChat()
	g.settle()
	g.openChat(phone.NS("b", "race"))
	if len(g.chat.data.Entries) != 3 || len(g.chat.data.Pending) != 0 {
		t.Fatalf("opened again with %d entries, %d pending", len(g.chat.data.Entries), len(g.chat.data.Pending))
	}
	g.settle()
	first.doc.Follow("cart.go")
	if g.chat.tapped != "cart.go" {
		t.Error("a link in a chat opened again goes nowhere")
	}
	send("reset", text(1, "See [cart.go](cart.go)."), text(2, "Changed."), text(3, "Three."))
	if g.chat.entryRows[1] != first || g.chat.entryRows[2] == second {
		t.Error("the same text was laid out again, or changed text was not")
	}

	send("reset")
	g.closeChat()
	g.settle()
	g.openChat(phone.NS("b", "race"))
	if n := len(g.chat.data.Entries); n != 0 {
		t.Errorf("a cleared chat opens with %d old entries", n)
	}

	g.chat.data.Entries = []flow.Entry{text(1, "One.")}
	for i := range maxLogs + 2 {
		g.chat.pane = fmt.Sprint("p", i)
		g.keepLog()
	}
	if len(g.logs) != maxLogs {
		t.Errorf("keeps %d chats, want %d", len(g.logs), maxLogs)
	}
}

// TestAKeptChatWaitsForItsReset: until the computer says what is new, a chat
// opened again asks for no older page and places no worker's report.
func TestAKeptChatWaitsForItsReset(t *testing.T) {
	prompts := func(from, to int64) (es []flow.Entry) {
		for i := from; i <= to; i++ {
			es = append(es, flow.Entry{Seq: i, Kind: flow.EntryUser, Text: fmt.Sprint("Prompt ", i)})
		}
		return es
	}
	r := model.Report{Tab: "kept-chat", Turn: 77}
	var done func(error)
	var page []flow.Entry
	env := chatEnv{Open: true, Tab: remote.Tab{Reports: []model.Report{r}},
		Do: func(f func(context.Context, chatAPI) error, d func(error)) {
			f(context.Background(), olderAPI{page: &page})
			done = d
		}}
	c := newChat("p")
	c.data.Entries, c.data.More, c.kept = prompts(101, 160), true, true
	c.older(env)
	c.reportsMark(env)
	if _, placed := reportSeqs[r.Key()]; done != nil || placed {
		t.Fatal("asked for a page or placed a report before the reset")
	}
	c.reset(phone.Entries{Entries: prompts(181, 240), More: true})
	c.reportsMark(env)
	if len(c.reps.under[240]) != 1 {
		t.Error("the report is not under the newest entry")
	}
	page = prompts(121, 180)
	c.older(env)
	c.reset(phone.Entries{Entries: prompts(301, 360), More: true})
	done(nil)
	if first := c.data.First(); first != 301 || c.loading {
		t.Errorf("a page asked for before the reset went in: starts at %d", first)
	}
}

type olderAPI struct {
	chatAPI
	page *[]flow.Entry
}

func (o olderAPI) Older(context.Context, string, int64) ([]flow.Entry, bool, error) {
	return *o.page, true, nil
}
