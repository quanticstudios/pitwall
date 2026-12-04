package mobile

import (
	"fmt"
	"image"
	"runtime"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
)

const perfMarkdown = "The **cache** keeps `entry.Text` and its layout. Read the [guide](https://example.com) before changing it.\n\n"

func TestChatScrollAllocationsIgnoreOffscreenEntries(t *testing.T) {
	th := Theme()
	allocs := func(n int) float64 {
		c := newChat("p1")
		for i := range n {
			c.data.Entries = append(c.data.Entries, flow.Entry{Seq: int64(i + 1), Kind: flow.EntryAssistant, Text: perfMarkdown})
		}
		var ops op.Ops
		gtx := C{Ops: &ops, Now: time.Unix(1_800_000_000, 0), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(412, 700))}
		return testing.AllocsPerRun(10, func() {
			ops.Reset()
			c.list.Position = layout.Position{First: 20, BeforeEnd: true}
			c.log(gtx, th, chatEnv{})
		})
	}
	small, large := allocs(200), allocs(2000)
	if large > small+4 {
		t.Fatalf("offscreen entries add allocations per frame: 200 = %.0f, 2000 = %.0f", small, large)
	}
}

func TestReplyCacheTracksTextAndWidth(t *testing.T) {
	th := Theme()
	c := newChat("p1")
	e := flow.Entry{Seq: 1, Kind: flow.EntryAssistant, Text: perfMarkdown}
	c.add(phone.Entries{Entries: []flow.Entry{e}})
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(412, 10000)}}
	wide := c.entry(gtx, th, c.data.Entries[0])
	r := c.row(e.Seq)
	blocks := &r.doc.Blocks()[0]
	ops.Reset()
	c.entry(gtx, th, c.data.Entries[0])
	if &r.doc.Blocks()[0] != blocks {
		t.Fatal("unchanged entry reparsed markdown")
	}
	ops.Reset()
	gtx.Constraints.Max.X = 160
	narrow := c.entry(gtx, th, c.data.Entries[0])
	if narrow.Size.Y <= wide.Size.Y || &r.doc.Blocks()[0] != blocks {
		t.Fatal("width change must reflow cached markdown without parsing")
	}
	ops.Reset()
	c.files = true
	c.entry(gtx, th, c.data.Entries[0])
	if &r.doc.Blocks()[0] == blocks {
		t.Fatal("serving files did not link the reply's paths")
	}
	blocks = &r.doc.Blocks()[0]
	ops.Reset()
	e.Text = strings.Repeat(perfMarkdown, 4)
	c.add(phone.Entries{Entries: []flow.Entry{e}})
	changed := c.entry(gtx, th, c.data.Entries[0])
	if changed.Size.Y <= narrow.Size.Y || &r.doc.Blocks()[0] == blocks {
		t.Fatal("changed entry reused stale markdown or layout")
	}
}

func TestFleetScrollAllocationsIgnoreOffscreenRows(t *testing.T) {
	for _, test := range []struct {
		name string
		fill func(*App, int)
	}{
		{"lanes", func(a *App, n int) {
			g := &a.fleetSnaps["m1"][0].Graph.Repos[0].Groups[0]
			lanes := make([]*graph.Lane, n)
			for i := range lanes {
				one := *g.Lanes[0]
				one.ID = fmt.Sprint("worker-", i)
				lanes[i] = &one
			}
			g.Lanes = lanes
			a.openFleet("")
		}},
		{"messages", func(a *App, n int) {
			a.openFleet("m1/w5")
			s := &a.fleetUI.sheet
			s.win = 1
			s.msgs = make([]model.FleetMessage, n)
			for i := range s.msgs {
				s.msgs[i] = model.FleetMessage{At: fleetNow, Kind: model.FleetPrompt, State: model.FleetQueued, Excerpt: "A prompt"}
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			allocs := func(n int) (float64, uint64) {
				a := fleetApp(Theme(), fleetNow)
				// Claude aliases avoid regexp's sync.Pool, which randomly drops buffers under -race.
				for _, lane := range a.fleetSnaps["m1"][0].Graph.Lanes() {
					lane.Driver.Provider = model.ProviderClaude
					lane.Driver.Model = "opus"
					if lane.Driver.PrevModel != "" {
						lane.Driver.PrevModel = "sonnet"
					}
				}
				test.fill(a, n)
				var ops op.Ops
				gtx := C{Ops: &ops, Now: fleetNow, Metric: unit.Metric{PxPerDp: zoom, PxPerSp: zoom}, Constraints: layout.Exact(image.Pt(360, 780))}
				draw := func() {
					ops.Reset()
					a.fleetLayout(gtx)
				}
				nAllocs := testing.AllocsPerRun(10, draw)
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				for range 20 {
					draw()
				}
				runtime.ReadMemStats(&after)
				return nAllocs, (after.TotalAlloc - before.TotalAlloc) / 20
			}
			small, smallBytes := allocs(200)
			large, largeBytes := allocs(2000)
			t.Logf("allocations per frame: 200 = %.0f (%d bytes), 2000 = %.0f (%d bytes)", small, smallBytes, large, largeBytes)
			if large > small+4 || largeBytes > smallBytes+4096 {
				t.Fatal("offscreen rows add allocations per frame")
			}
		})
	}
}

func BenchmarkReply(b *testing.B) {
	th := Theme()
	c := newChat("p1")
	r := c.row(1)
	src := strings.Repeat(perfMarkdown, 8)
	var ops op.Ops
	gtx := C{Ops: &ops, Now: time.Unix(1_800_000_000, 0), Metric: unit.Metric{PxPerDp: 2.625, PxPerSp: 2.625}, Constraints: layout.Constraints{Max: image.Pt(996, 1000000)}}
	c.reply(gtx, th, r, src)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		ops.Reset()
		c.reply(gtx, th, r, src)
	}
}

func BenchmarkChatLog(b *testing.B) {
	for _, n := range []int{200, 2000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			th := Theme()
			c := newChat("p1")
			for i := range n {
				c.data.Entries = append(c.data.Entries, flow.Entry{Seq: int64(i + 1), Kind: flow.EntryAssistant, Text: perfMarkdown})
			}
			var ops op.Ops
			gtx := C{Ops: &ops, Now: time.Unix(1_800_000_000, 0), Metric: unit.Metric{PxPerDp: 2.625, PxPerSp: 2.625}, Constraints: layout.Exact(image.Pt(1080, 1800))}
			c.log(gtx, th, chatEnv{})
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				ops.Reset()
				c.list.Position = layout.Position{First: n / 2, Offset: i % 200, BeforeEnd: true}
				c.log(gtx, th, chatEnv{})
			}
		})
	}
}
