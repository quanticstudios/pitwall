//go:build !android

package mobile

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

// moveRig draws a chat frame by frame on a clock of its own.
type moveRig struct {
	c    *chatView
	env  chatEnv
	r    input.Router
	ops  op.Ops
	now  time.Time
	size image.Point
	m    unit.Metric
}

func newMoveRig(entries ...flow.Entry) *moveRig {
	_, env := chatShotBase()
	c := newChat("p1")
	c.reset(phone.Entries{Entries: entries, Model: "claude-opus-5-5"})
	env.Tab.State, env.Tab.Label, env.Tab.Spinner = "completed", "Done", ""
	return &moveRig{c: &c, env: env, now: env.Now, size: image.Pt(360, 780), m: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
}

func (g *moveRig) frame(after time.Duration) {
	g.now = g.now.Add(after)
	g.env.Now = g.now
	g.ops.Reset()
	g.c.layout(layout.Context{Ops: &g.ops, Source: g.r.Source(), Now: g.now, Metric: g.m, Constraints: layout.Exact(g.size)}, Theme(), g.env)
	g.r.Frame(&g.ops)
}

// top is the first node on screen whose label starts with s.
func (g *moveRig) top(t *testing.T, s string) int {
	t.Helper()
	for _, n := range g.r.AppendSemantics(nil) {
		if strings.HasPrefix(n.Desc.Label, s) {
			return n.Desc.Bounds.Min.Y
		}
	}
	t.Fatalf("no %q on screen in %q", s, labels(&g.r))
	return 0
}

func moveEntries(before int) []flow.Entry {
	var es []flow.Entry
	for i := range before {
		es = append(es, flow.Entry{Seq: int64(i + 1), Kind: flow.EntryUser, Text: fmt.Sprintf("Message %d", i)})
	}
	return append(es,
		flow.Entry{Seq: 101, Kind: flow.EntryTool, Tool: "Bash", Arg: "go test", Done: true, Out: strings.Repeat("a line of output\n", 80)},
		flow.Entry{Seq: 102, Kind: flow.EntryTool, Tool: "Read", Arg: "cart.go", Done: true, Out: "package cart"},
		flow.Entry{Seq: 103, Kind: flow.EntryAssistant, Text: "Found it."})
}

// A tapped row stays where it is on the screen while it opens, more of it
// shows, and it shuts, in a chat longer and in one shorter than the view.
func TestOpenRowHoldsItsPlace(t *testing.T) {
	defer anim.SetReduced(false)
	for _, reduced := range []bool{false, true} {
		for _, before := range []int{0, 30} {
			t.Run(fmt.Sprintf("reduced %v, %d before", reduced, before), func(t *testing.T) {
				anim.SetReduced(reduced)
				g := newMoveRig(moveEntries(before)...)
				g.frame(0)
				g.frame(0)
				hold := func(what, label string, click func()) {
					t.Helper()
					want := g.top(t, label)
					click()
					for i := range 30 {
						g.frame(16 * time.Millisecond)
						if got := g.top(t, label); got != want {
							t.Fatalf("%s, frame %d: %q at %d, want %d", what, i, label, got, want)
						}
					}
				}
				hold("open the work", "Worked", g.c.work(101).click.Click)
				hold("open a call", "Bash", g.c.row(101).click.Click)
				if !g.c.list.Position.BeforeEnd {
					t.Error("the open call's output is not under the view")
				}
				hold("show all", "Bash", g.c.row(101).moreOut.Click)
				hold("shut the call", "Bash", g.c.row(101).click.Click)
				hold("shut the work", "Worked", g.c.work(101).click.Click)
				if n := len(g.c.rows); n != before+2 {
					t.Errorf("%d rows once shut, want %d", n, before+2)
				}
				if g.c.folding || g.c.unfold != nil {
					t.Error("a move did not end")
				}
			})
		}
	}
}

// A sent message grows into its place at the end once, and keeps its move
// when its entry takes over.
func TestSentMessageRises(t *testing.T) {
	g := newMoveRig(moveEntries(30)...)
	g.frame(0)
	g.frame(0)
	p := g.c.data.Send("Run it again")
	g.c.data.Sent(p, 1, g.env.Tab, g.now)
	g.frame(16 * time.Millisecond)
	start := g.top(t, "Worked")
	g.frame(60 * time.Millisecond)
	mid := g.top(t, "Worked")
	g.c.add(phone.Entries{Entries: []flow.Entry{{Seq: 104, Kind: flow.EntryUser, Text: "Run it again"}}})
	g.frame(0)
	if got := g.top(t, "Worked"); got != mid {
		t.Errorf("the entry moved the chat from %d to %d", mid, got)
	}
	g.frame(time.Second)
	end := g.top(t, "Worked")
	if !(start > mid && mid > end) {
		t.Errorf("the chat went %d, %d, %d, want up", start, mid, end)
	}
	if g.c.riseAt(g.now) != -1 {
		t.Error("still rising after a second")
	}
}

// A turn that ends says Done for a while, then what the tab list says.
func TestHeaderSettles(t *testing.T) {
	g := newMoveRig(moveEntries(0)...)
	g.env.Tab.State = "working"
	g.frame(0)
	g.env.Tab.State, g.env.Tab.Seen = "completed", true
	g.frame(0)
	if g.c.head.word != "Done" || g.c.head.fin.To() != 1 {
		t.Errorf("at the end: %q, ring to %v", g.c.head.word, g.c.head.fin.To())
	}
	g.frame(doneFor)
	if g.c.head.word != "Claude Code" || g.c.head.mark != markNone {
		t.Errorf("settled: %q, mark %v", g.c.head.word, g.c.head.mark)
	}
}

// Latest message is in the header's menu while the chat is scrolled up.
func TestMenuLatestMessage(t *testing.T) {
	g := newMoveRig(moveEntries(30)...)
	g.frame(0)
	g.c.list.Position = layout.Position{First: 2, BeforeEnd: true}
	g.c.menu.more.Click()
	g.frame(0)
	g.top(t, "Latest message")
	g.c.menu.latest.Click()
	g.frame(0)
	g.frame(0)
	if g.c.list.Position.BeforeEnd || g.c.menu.open {
		t.Error("Latest message did not go to the end")
	}
}

// TestChatMoveShots renders the chat and its moves to PITWALL_SHOTS.
func TestChatMoveShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS")
	}
	_, e := chatShotBase()
	at := func(d time.Duration) int64 { return e.Now.Add(-d).UnixMilli() }
	entries := []flow.Entry{
		{Seq: 100, Kind: flow.EntryUser, At: at(3 * time.Minute), Text: "The checkout total is off under load. Find the race and fix it."},
		{Seq: 101, Kind: flow.EntryTool, Tool: "Bash", Arg: "go test -race ./cart", Done: true, Failed: true, Out: strings.Repeat("WARNING: DATA RACE\n", 60)},
		{Seq: 102, Kind: flow.EntryTool, Tool: "Read", Arg: "cart.go", Done: true, Out: "package cart"},
		{Seq: 103, Kind: flow.EntryTool, Tool: "Edit", Arg: "cart.go", Done: true, Out: "ok"},
		{Seq: 104, Kind: flow.EntryTool, Tool: "Bash", Arg: "go test -race ./cart", Done: true, Out: "ok"},
		{Seq: 105, Kind: flow.EntryAssistant, At: at(time.Minute), Text: "Found it. `Add` appends to `c.items` while `Total` ranges over it, and neither takes a lock. The fix:\n\n1. Give `Cart` a `sync.Mutex`.\n2. Hold it in `Add`, `Remove` and `Total`.\n\n```go\nfunc (c *Cart) Total() int {\n    c.mu.Lock()\n    defer c.mu.Unlock()\n    ...\n}\n```"},
	}
	rig := func(sp float32) *moveRig {
		g := newMoveRig(entries...)
		g.size, g.m = image.Pt(720, 1560), unit.Metric{PxPerDp: 2, PxPerSp: 2 * sp}
		g.env.Tab.State, g.env.Tab.Label = "working", "Working"
		for range 3 {
			g.frame(0)
		}
		return g
	}
	shot := func(g *moveRig, name string) {
		t.Helper()
		win, err := headless.NewWindow(g.size.X, g.size.Y)
		if err != nil {
			t.Skip(err)
		}
		defer win.Release()
		img := image.NewRGBA(image.Rectangle{Max: g.size})
		if err := win.Frame(&g.ops); err != nil {
			t.Fatal(err)
		}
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
	shot(rig(1), "chat")
	shot(rig(2), "chat-200")
	steps := func(g *moveRig, name string) {
		ms := 0
		for _, d := range []int{0, 50, 50, 300} {
			ms += d
			g.frame(time.Duration(d) * time.Millisecond)
			shot(g, fmt.Sprintf("%s-%03d", name, ms))
		}
	}
	g := rig(1)
	g.c.work(101).click.Click()
	g.frame(0)
	steps(g, "work")
	g.c.row(101).click.Click()
	g.frame(0)
	steps(g, "tool")
	g = rig(1)
	g.env.Tab = remote.Tab{Item: g.env.Tab.Item, Send: true}
	g.env.Tab.State, g.env.Tab.Label = "completed", "Done"
	steps(g, "done")
	g = rig(1)
	p := g.c.data.Send("Run it 50 times before you push")
	g.c.data.Sent(p, 1, remote.Tab{}, g.now)
	steps(g, "send")
	g = rig(1)
	g.env.Tab.State, g.env.Tab.Label, g.env.Tab.Answer = "pending-approval", "Approval", true
	g.frame(0)
	g.frame(time.Second)
	shot(g, "needs-you")
	g.c.list.Position = layout.Position{BeforeEnd: true}
	g.c.menu.open = true
	g.frame(0)
	g.frame(time.Second)
	shot(g, "menu")
}
