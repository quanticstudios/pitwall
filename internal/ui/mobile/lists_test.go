//go:build !android

package mobile

import (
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
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

// TestDockStartsAnAgent: the round button opens the New tab form, the dock
// says how much it covers, and a tap between the two opens no row.
func TestDockStartsAnAgent(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsScrollApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.fleet.Client("b").Server, a.fleet.Client("l").Server = ":", ":"
	var r input.Router
	frame := func() { runShellFrame(a, &r, now) }
	frame()
	if a.dockH != 72 {
		t.Errorf("dockH = %d, want 72", a.dockH)
	}
	for _, x := range []float32{4, 284} { // the margin, and the gap before the button
		tapAt(&r, frame, f32.Pt(x, 760-40))
		if a.chat != nil || a.form.on {
			t.Fatalf("a tap at x %v opened something", x)
		}
	}
	tapAt(&r, frame, f32.Pt(318, 760-42))
	if !a.form.on {
		t.Fatal("the start button did not open the New tab form")
	}
}

// TestTabSlides: a new tab moves the pill and slides its list in, then the
// screen goes still. With reduced motion it is there at once.
func TestTabSlides(t *testing.T) {
	defer anim.SetReduced(anim.Reduced())
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	var l listView
	l.feed = true
	l.moveTab(now)
	if x, moving := l.pill.Eval(now); x != 1 || moving {
		t.Fatalf("first frame: pill at %v, moving %v", x, moving)
	}
	l.feed, l.usage = false, true
	l.moveTab(now)
	if x, _ := l.slide.Eval(now); x != 1 {
		t.Errorf("Usage comes in from %v, want the right", x)
	}
	if x, moving := l.pill.Eval(now.Add(40 * time.Millisecond)); !moving || x <= 1 || x >= 2 {
		t.Errorf("40ms in: pill at %v, moving %v", x, moving)
	}
	l.moveTab(now.Add(time.Second))
	if x, moving := l.pill.Eval(now.Add(time.Second)); x != 2 || moving {
		t.Errorf("a second later: pill at %v, moving %v", x, moving)
	}
	anim.SetReduced(true)
	l.usage = false
	l.moveTab(now)
	if x, moving := l.slide.Eval(now); x != 0 || moving {
		t.Errorf("reduced motion slides from %v", x)
	}
}

// TestTabRowState: line 2 names the state, then the command or the branch.
func TestTabRowState(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	tabs := a.fleet.TabsOf("b")
	for i := range tabs {
		if tabs[i].ID == "rate" {
			tabs[i].Detail = "go test ./..."
		}
	}
	a.fleet.Set("b", tabs)
	a.refresh()
	var r input.Router
	labels := runShellFrame(a, &r, now)
	for _, want := range []string{"Wants to run", "go test ./...", "Asks", "Working", "Done", "Parked", "Session demo", "2 need you"} {
		if !slices.Contains(labels, want) {
			t.Errorf("no %q in %q", want, labels)
		}
	}
}

// TestLargeTextGrowsControls: at 200% text a pill and a badge are at least
// as tall as their text.
func TestLargeTextGrowsControls(t *testing.T) {
	th := Theme()
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 2}, Constraints: layout.Constraints{Max: image.Pt(360, 780)}}
	text := label(gtx, th, th.UIFont, 12, th.Fg, 1, "2")
	for name, d := range map[string]D{
		"pill":  statePill(gtx, th, th.Surface, th.Fg, "Allow"),
		"badge": shellBadge(gtx, th, 2),
	} {
		if d.Size.Y < text.Size.Y {
			t.Errorf("%s is %d tall, its text %d", name, d.Size.Y, text.Size.Y)
		}
	}
	a := proposalTabsApp(th, time.Now())
	if d := a.sessionChip(gtx, "demo"); d.Size.Y < text.Size.Y+12 {
		t.Errorf("session chip is %d tall", d.Size.Y)
	}
}

// TestListsShots renders this file's screens into PITWALL_SHOTS.
func TestListsShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS to render the list screens")
	}
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	shot := func(name string, a *App, text float32, move func(), after time.Duration) {
		t.Helper()
		size := image.Pt(720, 1560)
		win, err := headless.NewWindow(size.X, size.Y)
		if err != nil {
			t.Skip(err)
		}
		defer win.Release()
		var r input.Router
		var ops op.Ops
		frame := func(at time.Time) {
			ops.Reset()
			a.layoutFrame(layout.Context{Ops: &ops, Source: r.Source(), Now: at,
				Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2 * text}, Constraints: layout.Exact(size)})
			r.Frame(&ops)
		}
		frame(now)
		frame(now)
		if move != nil {
			move()
			frame(now)
			frame(now.Add(after))
		}
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rectangle{Max: size})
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
	tabs := func() *App {
		a := proposalTabsApp(Theme(), now)
		attachShotFixtureIcons(t, a, map[string]string{"rate": "pitwall", "review": "api", "race": "cart", "readme": "docs", "port": "docs", "lap": "dotfiles"})
		return a
	}
	agents := func() *App {
		a := proposalAgentsApp(Theme(), now)
		attachShotFixtureIcons(t, a, map[string]string{"arke": "api", "billing": "pitwall", "away": "cart", "race": "docs", "polish": "pitwall"})
		return a
	}
	empty := func(feed bool) *App {
		a := proposalAgentsApp(Theme(), now)
		for _, m := range a.fleet.Machines {
			a.fleet.Set(m.ID, []remote.Tab{})
		}
		a.refresh()
		a.list.feed = feed
		return a
	}
	offline := empty(false)
	for _, l := range offline.links {
		l.online, l.offline = false, "no route to host"
	}
	usage := agents()
	usage.list.feed, usage.list.usage = false, true
	mach := proposalMachinesScrollApp(Theme(), now)
	shot("s0-agents", agents(), 1, nil, 0)
	shot("s1-tabs", tabs(), 1, nil, 0)
	shot("s7-empty", empty(true), 1, nil, 0)
	shot("s7-empty-tabs", empty(false), 1, nil, 0)
	shot("empty-offline", offline, 1, nil, 0)
	shot("s9-tabs-200", tabs(), 2, nil, 0)
	shot("s9-agents-200", agents(), 2, nil, 0)
	shot("s9-empty-200", empty(true), 2, nil, 0)
	shot("tabs-130", tabs(), 1.3, nil, 0)
	shot("usage", usage, 1, nil, 0)
	shot("machines", mach, 1, nil, 0)
	for _, ms := range []time.Duration{0, 30, 60, 120, 250} {
		a := tabs()
		shot("slide-"+(ms*time.Millisecond).String(), a, 1, func() { a.list.agents.Click() }, ms*time.Millisecond)
	}
}
