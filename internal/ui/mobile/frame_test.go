package mobile

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

// BenchmarkFrame lays out a whole frame of a busy list, as the app does for
// every step of a move. A phone at 60 frames a second has 16ms for this and
// the drawing.
func BenchmarkFrame(b *testing.B) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	busy := func(a *App, machine string) *App {
		var tabs []remote.Tab
		for i := range 60 {
			t := remote.Tab{ID: fmt.Sprint("t", i), Group: fmt.Sprint("g", i/10), Repo: "api", Branch: fmt.Sprint("feat/", i), Icon: remote.NoIcon}
			t.Pane, t.Tab, t.Session, t.Agent = "p-"+t.ID, fmt.Sprint("Task number ", i), a.session, "claude"
			t.State = []string{"working", "completed", "pending-approval"}[i%3]
			t.Answer, t.Detail, t.At = true, "go test ./...", now.UnixNano()
			tabs = append(tabs, t)
		}
		a.fleet.Set(machine, tabs)
		a.refresh()
		return a
	}
	for _, s := range []struct {
		name string
		app  *App
	}{
		{"tabs", busy(proposalTabsApp(Theme(), now), "b")},
		{"agents", busy(proposalAgentsApp(Theme(), now), "b")},
	} {
		b.Run(s.name, func(b *testing.B) {
			var r input.Router
			var ops op.Ops
			at := now
			b.ReportAllocs()
			for b.Loop() {
				ops.Reset()
				at = at.Add(16 * time.Millisecond)
				s.app.layoutFrame(layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 2.625, PxPerSp: 2.625}, Constraints: layout.Exact(image.Pt(1080, 2280)), Now: at})
				r.Frame(&ops)
			}
		})
	}
}

// workersApp is the Tabs list with a root and three workers, and func frame
// lays it out after a time, reporting how tall the list's rows are.
func workersApp() (a *App, r *input.Router, frame func(time.Duration) (length int, wakes bool)) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a = proposalTabsApp(Theme(), now)
	tabs := a.fleet.TabsOf("l")
	for i := range 3 {
		t := remote.Tab{ID: fmt.Sprint("kid", i), Parent: "lap", Repo: "dotfiles", Icon: remote.NoIcon}
		t.Pane, t.Tab, t.Session, t.Agent, t.State = "p-"+t.ID, fmt.Sprint("Worker ", i), "demo", "claude", "completed"
		tabs = append(tabs, t)
	}
	a.fleet.Set("l", tabs)
	a.fleet.Set("b", nil)
	a.refresh()
	r = new(input.Router)
	var ops op.Ops
	return a, r, func(after time.Duration) (int, bool) {
		now = now.Add(after)
		ops.Reset()
		a.layoutFrame(layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 760)), Now: now})
		r.Frame(&ops)
		_, wakes := r.WakeupTime()
		return a.list.tabsList.Position.Length, wakes
	}
}

// A tap at a row's right edge opens its workers, which grow in and stop.
func TestWorkersUnfold(t *testing.T) {
	_, r, frame := workersApp()
	frame(0)
	shut, _ := frame(time.Second)
	var y float32
	for y = 90; y < 200; y += 4 { // the first row is somewhere under the header
		tapAt(r, func() { frame(0) }, f32.Pt(356, y))
		if _, wakes := frame(0); wakes {
			break
		}
	}
	mid, _ := frame(60 * time.Millisecond)
	frame(time.Second)
	open, wakes := frame(time.Second)
	if open != shut+3*64 || mid <= shut || mid >= open {
		t.Errorf("heights %d shut, %d midway, %d open, want three rows of 64 to grow in", shut, mid, open)
	}
	if wakes {
		t.Error("the open list still asks for frames")
	}
	tapAt(r, func() { frame(0) }, f32.Pt(356, y+40))
	mid, _ = frame(60 * time.Millisecond)
	frame(time.Second)
	if end, _ := frame(time.Second); end != shut || mid <= shut || mid >= open {
		t.Errorf("heights %d midway and %d shut, want %d, from a tap 40dp lower in the row", mid, end, shut)
	}
}

// A card that arrives while the feed shows opens its place.
func TestNewCardGrowsIn(t *testing.T) {
	a, _, frame := workersApp()
	a.list.feed = true
	frame(0)
	frame(time.Second)
	tabs := a.fleet.TabsOf("l")
	tabs[0].State, tabs[0].Answer, tabs[0].Detail = "pending-approval", true, "go test ./..."
	a.fleet.Set("l", tabs)
	a.refresh()
	frame(0)
	c := a.triage.cards[phone.NS("l", "p-lap")]
	if x := c.gone.To(); x != 0 {
		t.Fatalf("the card goes to %v", x)
	}
	if x, moving := c.gone.Eval(time.Date(2026, 12, 16, 9, 41, 1, int(40*time.Millisecond), time.UTC)); !moving || x <= 0 || x >= 1 {
		t.Errorf("40ms in, %v of the card is still to come, moving %v", x, moving)
	}
}

// TestFoldShots renders the workers unfolding into PITWALL_SHOTS.
func TestFoldShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS to render the fold")
	}
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a, _, _ := workersApp()
	size := image.Pt(720, 1000)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	draw := func(ms int, name string) {
		ops.Reset()
		a.layoutFrame(layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}, Constraints: layout.Exact(size), Now: now.Add(time.Duration(ms) * time.Millisecond)})
		r.Frame(&ops)
		if name == "" {
			return
		}
		img := image.NewRGBA(image.Rectangle{Max: size})
		if err := win.Frame(&ops); err != nil {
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
	draw(0, "")
	draw(1000, "fold-0")
	a.list.tabBtn(phone.NS("l", "lap")).workers.Click()
	draw(2000, "")
	draw(2050, "fold-1")
	draw(2100, "fold-2")
	draw(3000, "fold-3")
	a.list.menu = "more"
	draw(4000, "")
	draw(4045, "fold-4")
	draw(5000, "fold-5")
}

// What opens at the top of a list longer than the screen opens in sight.
func TestTopRowsOpenInSight(t *testing.T) {
	a, _, frame := workersApp()
	var tabs []remote.Tab
	for i := range 40 {
		t := remote.Tab{ID: fmt.Sprint("t", i), Repo: "api", Icon: remote.NoIcon}
		t.Pane, t.Tab, t.Session, t.Agent, t.State = "p-"+t.ID, fmt.Sprint("Task ", i), "demo", "claude", "working"
		tabs = append(tabs, t)
	}
	settle := func() {
		for range 40 {
			frame(16 * time.Millisecond)
		}
	}
	a.fleet.Set("l", tabs)
	a.refresh()
	settle()
	a.list.searchBtn.Click()
	settle()
	if p := a.list.tabsList.Position; p.First != 0 || p.Offset != 0 {
		t.Errorf("Tabs' search box opened over the top: %+v", p)
	}
	a.list.feed = true
	settle()
	tabs[20].State, tabs[20].Answer, tabs[20].Detail = "pending-approval", true, "go test ./..."
	a.fleet.Set("l", tabs)
	a.refresh()
	settle()
	if p := a.triage.list.Position; p.First != 0 || p.Offset != 0 {
		t.Errorf("a new request opened over the top: %+v", p)
	}
	// The same tab asks again: the card changes in place.
	tabs[20].Detail, tabs[20].At = "git push", 7
	a.fleet.Set("l", tabs)
	a.refresh()
	for range 3 {
		frame(16 * time.Millisecond)
		if x := a.triage.cards[phone.NS("l", "p-t20")].gone.To(); x != 0 {
			t.Errorf("the card folds to %v for a request in its place", x)
		}
		if c := a.triage.cards[phone.NS("l", "p-t20")]; c.gone != (anim.Spring{}) {
			t.Error("the card opened its place again")
		}
	}
}

// The more menu is gone on the way back from Machines.
func TestMenuShutBehindMachines(t *testing.T) {
	a, _, frame := workersApp()
	frame(0)
	a.list.menu = "more"
	frame(0)
	frame(time.Second)
	a.list.moreMachines.Click()
	frame(0)
	frame(time.Second)
	if !a.machines {
		t.Fatal("Machines did not open")
	}
	a.machines = false
	frame(0)
	if x := a.list.morePop; x != (anim.Spring{}) {
		t.Errorf("the menu is still on its way out: %+v", x)
	}
}
