//go:build !android

package mobile

import (
	"fmt"
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
)

func names(items []triageItem) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Tab.Tab)
	}
	return out
}

// TestTriageOrder: needs you first, oldest first, then working, then
// done, across machines; a card deferred with later sinks below the other
// needs-you cards until the agent asks something new; a terminal is no agent.
func TestTriageOrder(t *testing.T) {
	now := time.Date(2026, 11, 27, 9, 41, 0, 0, time.UTC)
	a := demoFleetApp(Theme(), now)
	tabs := map[string][]remote.Tab{"b": a.fleet.TabsOf("b"), "d": a.fleet.TabsOf("d")}
	sh := tabs["d"][0]
	sh.Tab, sh.Pane, sh.Agent, sh.State = "shell", "p-shell", "terminal", ""
	tabs["d"] = append(tabs["d"], sh)
	a.fleet.Set("d", tabs["d"])
	want := []string{"arke", "billing", "since-you-left", "sinter", "question-answer", "phone-polish"}
	if got := names(a.triageItems()); !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	a.setLater(a.triageItems()[0], true)
	want = []string{"billing", "since-you-left", "arke", "sinter", "question-answer", "phone-polish"}
	if got := names(a.triageItems()); !slices.Equal(got, want) {
		t.Fatalf("with arke later, order = %v, want %v", got, want)
	}
	tabs["b"][0].At++ // a new question
	if got := a.triageItems(); got[0].Tab.Tab != "arke" || got[0].Group != needsYou {
		t.Fatalf("a new question kept the card later: %v", names(got))
	}
}

// TestTriageTopLevel: a worker has no row of its own while it works, stops
// or is done, and moves its finished top tab along; one that waits on the
// user, was put off, or may be what a search is for keeps its row.
func TestTriageTopLevel(t *testing.T) {
	a := demoFleetApp(Theme(), time.Date(2026, 11, 27, 9, 41, 0, 0, time.UTC))
	tab := func(id, parent, state string) remote.Tab {
		return remote.Tab{ID: id, Parent: parent, Item: remote.Item{Tab: id, Pane: "p-" + id, Agent: "claude", State: state}}
	}
	row := func(it triageItem) string { return fmt.Sprintf("%s/%d/%s", it.Tab.Tab, it.Group, it.Crew) }
	a.fleet.Set("d", nil)
	for _, c := range []struct {
		name string
		tabs []remote.Tab
		want []string
	}{
		{"finished", []remote.Tab{tab("top", "", "completed"), tab("w1", "top", "completed")}, []string{"top/5/"}},
		{"working", []remote.Tab{tab("top", "", "completed"), tab("w1", "top", "working"), tab("w2", "top", "working"), tab("w3", "top", "error")},
			[]string{"top/4/2 workers working"}},
		{"stopped", []remote.Tab{tab("top", "", "completed"), tab("w1", "top", "error")}, []string{"top/1/w1: Stopped"}},
		{"its own state first", []remote.Tab{tab("top", "", "error"), tab("w1", "top", "working")}, []string{"top/1/"}},
		{"waits on you", []remote.Tab{tab("top", "", "completed"), tab("w1", "top", "awaiting-input")}, []string{"w1/0/", "top/5/"}},
		{"parent gone", []remote.Tab{tab("w1", "closed", "working")}, []string{"w1/4/"}},
		{"parent a shell", []remote.Tab{{ID: "sh", Item: remote.Item{Tab: "sh", Pane: "p-sh", Agent: "terminal"}}, tab("w1", "sh", "working")}, []string{"w1/4/"}},
	} {
		a.fleet.Set("b", c.tabs)
		var got []string
		for _, it := range a.triageItems() {
			got = append(got, row(it))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: rows = %q, want %q", c.name, got, c.want)
		}
	}

	a.fleet.Set("b", []remote.Tab{tab("top", "", "completed"), tab("w1", "top", "awaiting-input"), tab("w2", "top", "completed")})
	a.setLater(a.triageItems()[0], true)
	if got := names(a.triageItems()); !slices.Equal(got, []string{"w1", "top"}) {
		t.Errorf("with w1 later: %q", got)
	}
	a.triage.searching = true
	if got := names(a.triageItems()); !slices.Equal(got, []string{"w1", "top"}) {
		t.Errorf("an empty search: %q", got)
	}
	a.triage.search.SetText("w2")
	if got := names(a.triageItems()); !slices.Equal(got, []string{"w1", "top", "w2"}) {
		t.Errorf("a search: %q", got)
	}
}

// TestSwipeVerdict: a swipe acts past 30% of the card's width either way.
func TestSwipeVerdict(t *testing.T) {
	for _, c := range []struct {
		dx    float32
		width int
		want  int
	}{
		{0, 300, 0}, {89, 300, 0}, {90, 300, 1}, {250, 300, 1},
		{-89, 300, 0}, {-90, 300, -1}, {40, 0, 0},
	} {
		if got := swipeVerdict(c.dx, c.width); got != c.want {
			t.Errorf("swipeVerdict(%v, %d) = %d, want %d", c.dx, c.width, got, c.want)
		}
	}
}

// feedApp is demoFleetApp showing the feed, with a frame function at
// 360x760 px, 1 px per dp.
func feedApp(t *testing.T) (*App, *input.Router, func()) {
	now := time.Date(2026, 11, 27, 9, 41, 0, 0, time.UTC)
	a := demoFleetApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.list.feed = true
	for _, l := range a.links {
		l.conn = new(phone.Conn) // never started: Watch only records the pane
	}
	r := new(input.Router)
	var ops op.Ops
	return a, r, func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now,
			Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 760))}
		a.layoutFrame(gtx)
		r.Frame(&ops)
	}
}

// drag moves a finger from at by dx, in steps, and lifts it.
func drag(r *input.Router, frame func(), at f32.Point, dx float32) {
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: at})
	frame()
	for i := 1; i <= 4; i++ {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Touch, PointerID: 1, Position: at.Add(f32.Pt(dx*float32(i)/4, 0))})
		frame()
	}
	r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 1, Position: at.Add(f32.Pt(dx, 0))})
	frame()
}

// TestTriageSwipeLater: a swipe left on the first card defers it and
// opens nothing; a short one does nothing; a swipe right on a question
// opens its chat.
func TestTriageSwipeLater(t *testing.T) {
	a, r, frame := feedApp(t)
	frame()
	frame()
	// The first Needs you card sits under the large-title header and section
	// label, around 240dp down at 1 px per dp.
	at := f32.Pt(250, 240)
	drag(r, frame, at, -60)
	if len(a.updates.settings.Later) != 0 || a.chat != nil {
		t.Fatalf("a short swipe acted: later %v", a.updates.settings.Later)
	}
	drag(r, frame, at, -200)
	if _, ok := a.updates.settings.Later[phone.NS("b", "p-arke")]; !ok || a.chat != nil {
		t.Fatalf("a swipe left did not defer arke: later %v", a.updates.settings.Later)
	}
	a.updates.settings.Later = nil
	a.triage.cards, a.triage.shown = nil, false // the card that flew out
	frame()
	drag(r, frame, f32.Pt(100, 240), 200)
	if a.chat == nil || a.chat.pane != "p-arke" {
		t.Fatal("a swipe right on a question did not open p-arke")
	}
}

// TestTriageAllowTapStays: a tap on a card's Allow answers it and does
// not also open its chat, though the card's own tap area holds the button.
func TestTriageAllowTapStays(t *testing.T) {
	a, r, frame := feedApp(t)
	frame()
	frame()
	c := a.triage.card(phone.NS("d", "p-billing"))
	var allowAt f32.Point
	for y := float32(200); y < 760 && allowAt == (f32.Point{}); y += 4 {
		// Find the button by pressing down the right half until Allow reads pressed.
		r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: f32.Pt(270, y)})
		frame()
		if c.allow.Pressed() {
			allowAt = f32.Pt(270, y)
		}
		r.Queue(pointer.Event{Kind: pointer.Cancel, Source: pointer.Touch, PointerID: 1})
		frame()
	}
	if allowAt == (f32.Point{}) {
		t.Fatal("found no Allow button on billing's card")
	}
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: allowAt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 1, Position: allowAt})
	frame()
	if a.chat != nil {
		t.Fatalf("a tap on Allow opened chat %q", a.chat.pane)
	}
	if !c.sent {
		t.Fatal("a tap on Allow sent no answer")
	}
}

// TestTriageInbox: the daemon's inbox puts a finished tab with failed CI
// under Blocked, and its card says so.
func TestTriageInbox(t *testing.T) {
	tab := remote.Tab{Item: remote.Item{Pane: "p1", Tab: "ci", Agent: "claude", Label: "Done"}, Exited: true,
		Inbox: []model.InboxItem{{Kind: model.InboxCI, Text: "CI failed on #12"}}}
	if g := groupOf(tab); g != blocked {
		t.Fatalf("group = %d, want blocked", g)
	}
	if l := cardLine(tab); l != "CI failed on #12" {
		t.Fatalf("line = %q", l)
	}
	tab.Inbox = nil
	if g := groupOf(tab); g != done {
		t.Fatalf("without inbox, group = %d, want done", g)
	}
}
