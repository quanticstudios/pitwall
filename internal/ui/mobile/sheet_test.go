//go:build !android

package mobile

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

// sheetRig draws a sheet of n 50px rows at 1px per dp, with a clock.
type sheetRig struct {
	s     sheet
	list  layout.List
	on    bool
	n     int
	now   time.Time
	r     input.Router
	under bool // a press reached the screen under the sheet
}

func newSheetRig(t *testing.T, n int) *sheetRig {
	prev := anim.Reduced()
	anim.SetReduced(false)
	t.Cleanup(func() { anim.SetReduced(prev) })
	g := &sheetRig{on: true, n: n, now: time.Unix(1000, 0)}
	g.frame(0)
	g.frame(time.Second)
	return g
}

func (g *sheetRig) frame(d time.Duration) {
	g.r.WakeupTime() // drops the last frame's
	g.now = g.now.Add(d)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Source: g.r.Source(), Now: g.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 780))}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &g.under, Kinds: pointer.Press})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok && e.Kind == pointer.Press {
			g.under = true
		}
	}
	area := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
	event.Op(gtx.Ops, &g.under)
	area.Pop()
	rows := make([]layout.Widget, g.n)
	for i := range rows {
		rows[i] = func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 50)} }
	}
	g.on = g.s.layout(gtx, Theme(), g.on, &g.list, sheetTitle(Theme(), "Title", ""), rows)
	g.r.Frame(&ops)
}

func (g *sheetRig) touch(k pointer.Kind, y float32) {
	g.r.Queue(pointer.Event{Kind: k, Source: pointer.Touch, PointerID: 1, Position: f32.Pt(180, y), Time: time.Duration(g.now.UnixNano())})
}

// drag moves a finger from y by dy in steps of 16ms, without letting go.
func (g *sheetRig) drag(y, dy float32, steps int) (end float32) {
	g.touch(pointer.Press, y)
	g.frame(0)
	for i := range steps {
		g.now = g.now.Add(16 * time.Millisecond)
		end = y + dy*float32(i+1)/float32(steps)
		g.touch(pointer.Move, end)
		g.frame(0)
	}
	return end
}

func (g *sheetRig) release(y float32) {
	g.touch(pointer.Release, y)
	g.frame(0)
}

func TestSheetHeightAndIdle(t *testing.T) {
	g := newSheetRig(t, 40)
	if g.s.h != 702 || g.s.top != 78 {
		t.Fatalf("a long sheet is %dpx at %d, want 90%% of 780", g.s.h, g.s.top)
	}
	if _, ok := g.r.WakeupTime(); ok {
		t.Error("an open sheet at rest asks for frames")
	}
	g.on = false
	g.frame(0)
	if _, ok := g.r.WakeupTime(); !ok || !g.s.shown {
		t.Error("the sheet went at once instead of moving out")
	}
	g.frame(time.Second)
	if _, ok := g.r.WakeupTime(); ok || g.s.shown {
		t.Error("a closed sheet still draws")
	}
}

// TestSheetDrag: the grabber moves the sheet 1:1, a slow short drag springs
// back, a long one or a flick closes it, and past its top it resists.
func TestSheetDrag(t *testing.T) {
	g := newSheetRig(t, 4)
	top := g.s.top
	grab := float32(top + 10)
	// The first step passes the slop, where the drag starts.
	end := g.drag(grab, 80, 8)
	if got := g.s.top - top; got != 70 {
		t.Errorf("the sheet moved %dpx for a finger's 70", got)
	}
	g.frame(200 * time.Millisecond) // it stopped: no flick
	g.release(end)
	g.frame(time.Second)
	if !g.on || g.s.top != top {
		t.Fatalf("a short slow drag: open %v at %d, want %d", g.on, g.s.top, top)
	}

	end = g.drag(grab, -110, 11)
	if up := top - g.s.top; up <= 0 || up >= 70 {
		t.Errorf("pulled 100px past its top it moved %d", up)
	}
	g.release(end)
	g.frame(time.Second)
	if !g.on || g.s.top != top {
		t.Fatalf("after a pull up: open %v at %d", g.on, g.s.top)
	}

	end = g.drag(grab, 60, 3) // 60px in 48ms
	g.release(end)
	if g.on {
		t.Fatal("a flick left it open")
	}
	g.frame(time.Second)
	if g.s.shown {
		t.Fatal("the flicked sheet still draws")
	}
}

// TestSheetRowsScrollFirst: a drag on the rows scrolls them, and moves the
// sheet only down from their top.
func TestSheetRowsScrollFirst(t *testing.T) {
	g := newSheetRig(t, 40)
	top := g.s.top
	end := g.drag(500, -200, 10)
	if g.s.top != top || g.list.Position.First == 0 {
		t.Fatalf("a drag up: sheet at %d, first row %d", g.s.top, g.list.Position.First)
	}
	g.frame(200 * time.Millisecond)
	g.release(end)
	end = g.drag(300, 40, 4)
	if g.s.top != top {
		t.Fatal("a drag down moved the sheet while the rows were scrolled")
	}
	g.frame(200 * time.Millisecond)
	g.release(end)
	g.list.Position = layout.Position{}
	g.frame(0)
	g.drag(300, 110, 11)
	if got := g.s.top - top; got != 100 {
		t.Fatalf("a drag down from the top moved the sheet %dpx, want 100", got)
	}
}

// TestSheetCaughtMidway: a finger stops the sheet on its way out and can
// open it again, while the screen beside it already takes taps.
func TestSheetCaughtMidway(t *testing.T) {
	g := newSheetRig(t, 10)
	top := g.s.top
	g.touch(pointer.Press, 20)
	g.touch(pointer.Release, 20)
	g.frame(0)
	if g.on || g.under {
		t.Fatalf("a tap on the dimmed area: open %v, reached the screen %v", g.on, g.under)
	}
	g.frame(40 * time.Millisecond)
	mid := g.s.top
	if mid <= top || mid >= 780 {
		t.Fatalf("40ms on it is at %d, want on its way from %d", mid, top)
	}
	g.touch(pointer.Press, 20)
	g.touch(pointer.Release, 20)
	g.frame(0)
	if !g.under {
		t.Error("a leaving sheet blocks taps beside it")
	}
	y := float32(g.s.top + 60)
	end := g.drag(y, -300, 10)
	g.release(end)
	g.frame(time.Second)
	if !g.on || g.s.top != top {
		t.Fatalf("caught and pulled up: open %v at %d, want %d", g.on, g.s.top, top)
	}
}

// TestModelInUseUnlisted: the model a chat runs on has a row, first and
// marked, when the list has only newer ones; a tap on it drops a pick.
func TestModelInUseUnlisted(t *testing.T) {
	c, env := chatShotBase()
	env.Models = []string{"default", "sonnet"}
	c.cmp.menu = "model"
	var r input.Router
	frame := func() (sel []string) {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: env.Now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 780))}
		env.Now = env.Now.Add(time.Second)
		c.menus(gtx, Theme(), env, 700)
		r.Frame(&ops)
		for _, n := range r.AppendSemantics(nil) {
			if n.Desc.Selected {
				sel = append(sel, n.Desc.Label)
			}
			if strings.HasPrefix(n.Desc.Label, "In use") {
				sel = append(sel, "note")
			}
		}
		return sel
	}
	frame()
	if got := frame(); !slices.Contains(got, "note") || !slices.Contains(got, "High") {
		t.Fatalf("selected %q, want the model in use and High", got)
	}
	if small := smallNodes(&r); len(small) > 0 {
		t.Errorf("Model sheet: %v", small)
	}
	c.cmp.choose(&pick{what: "model", value: "sonnet"})
	c.cmp.item("model in use").Click()
	frame()
	if c.cmp.pending("model") != nil || c.cmp.menu != "" {
		t.Fatalf("staying on the model kept the pick, menu %q", c.cmp.menu)
	}
	c.cmp.menu, env.Models = "model", []string{"claude-opus-5-5"}
	frame()
	if slices.Contains(frame(), "note") {
		t.Error("a listed model has the extra row")
	}
}

func newTabApp(now time.Time) *App {
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.fleet.Client("b").Server, a.fleet.Client("l").Server = ":", ":"
	a.openNewWith("b", "Fix the flaky checkout test")
	a.form.setOptions(remote.NewOptions{
		Agents:  []remote.Agent{{ID: "claude", Name: "Claude Code"}, {ID: remote.Terminal, Name: "Terminal"}},
		Folders: []remote.Folder{{Path: "/src/shop", Name: "shop", Git: true}},
	})
	return a
}

// TestNewTabSheetKeepsText: Back closes New tab before a search under it,
// and what was typed is there the next time.
func TestNewTabSheetKeepsText(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := newTabApp(now)
	a.list.searching = true
	var r input.Router
	runShellFrame(a, &r, now)
	runShellFrame(a, &r, now.Add(time.Second))
	small := slices.DeleteFunc(smallTaps(a, now.Add(time.Second)), func(s string) bool {
		return strings.HasPrefix(s, `""`) // an editor, whose box takes the tap
	})
	if len(small) > 0 {
		t.Errorf("New tab: %v", small)
	}
	r.Queue(key.Event{Name: key.NameBack, State: key.Press})
	runShellFrame(a, &r, now.Add(2*time.Second))
	if a.form.on || !a.list.searching {
		t.Fatalf("Back: form open %v, search open %v", a.form.on, a.list.searching)
	}
	runShellFrame(a, &r, now.Add(3*time.Second))
	if a.form.sheet.shown {
		t.Fatal("the closed sheet still draws")
	}
	a.openNew()
	if got := a.form.brief.Text(); got != "Fix the flaky checkout test" {
		t.Fatalf("reopened with %q", got)
	}
}

// TestSheetShots renders the sheets at 360x780 dp to PITWALL_SHOTS, open, at
// 200% text, over a keyboard and partway in.
func TestSheetShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS to render the sheets")
	}
	th := Theme()
	shot := func(name string, h int, text float32, after time.Duration, draw func(gtx C)) {
		const scale = 2
		size := image.Pt(360*scale, h*scale)
		win, err := headless.NewWindow(size.X, size.Y)
		if err != nil {
			t.Skip(err)
		}
		defer win.Release()
		var r input.Router
		var ops op.Ops
		now := time.Date(2026, 12, 16, 9, 43, 0, 0, time.UTC)
		for _, d := range []time.Duration{0, after, after} {
			ops.Reset()
			draw(layout.Context{Ops: &ops, Source: r.Source(), Now: now.Add(d), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale * text}, Constraints: layout.Exact(size)})
			r.Frame(&ops)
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
	model := func() func(gtx C) {
		c, env := chatShotBase()
		env.Models = []string{"opus", "opus[1m]", "fable", "sonnet", "haiku", "default"}
		c.cmp.menu = "model"
		return func(gtx C) { c.layout(gtx, th, env) }
	}
	form := func() func(gtx C) { return newTabApp(time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)).layoutFrame }
	sessions := func() func(gtx C) {
		a := newTabApp(time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC))
		a.form, a.list.menu = newForm{}, "sessions"
		return a.layoutFrame
	}
	crew := func() func(gtx C) {
		c, env, _ := demoChat("crew-sheet")
		return func(gtx C) { c.layout(gtx, th, env) }
	}
	for name, mk := range map[string]func() func(gtx C){"model": model, "newtab": form, "sessions": sessions, "crew": crew} {
		shot(name, 780, 1, time.Second, mk())
		shot(name+"-200", 780, 2, time.Second, mk())
	}
	shot("newtab-keyboard", 460, 1, time.Second, form())
	for _, ms := range []int{30, 60, 120} {
		shot("model-"+time.Duration(ms*int(time.Millisecond)).String(), 780, 1, time.Duration(ms)*time.Millisecond, model())
	}
}
