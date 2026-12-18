package settings

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// pageDriver lays out the whole page through a router, as the window
// does: Keys first, then Layout.
type pageDriver struct {
	p     Page
	r     input.Router
	ops   op.Ops
	size  image.Point
	s     config.Settings
	probs []string // config problems, as the window passes them
	res   Result
}

func newPage(t *testing.T, w, h int) *pageDriver {
	d := &pageDriver{size: image.Pt(w, h)}
	d.s.Path = filepath.Join(t.TempDir(), "config.toml")
	d.p.Show(d.s.Path)
	d.p.focusSearch = false
	d.frame()
	return d
}

func (d *pageDriver) frame() {
	d.ops.Reset()
	gtx := gl.Context{Ops: &d.ops, Source: d.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: gl.Exact(d.size), Now: time.Now()}
	if r := d.p.Keys(gtx); r != None {
		d.res = r
	}
	if r := d.p.Layout(gtx, theme.Dark(), d.s, d.probs); r != None {
		d.res = r
	}
	d.r.Frame(&d.ops)
}

func (d *pageDriver) wheel(at f32.Point, dy float32) {
	d.r.Queue(pointer.Event{Kind: pointer.Move, Position: at, Source: pointer.Mouse})
	d.frame()
	d.r.Queue(pointer.Event{Kind: pointer.Scroll, Position: at, Scroll: f32.Pt(0, dy), Source: pointer.Mouse})
	d.frame()
	d.frame()
}

func (d *pageDriver) click(at f32.Point) {
	d.r.Queue(
		pointer.Event{Kind: pointer.Press, Position: at, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: at, Source: pointer.Mouse},
	)
	d.frame()
	d.frame()
}

func (d *pageDriver) key(n key.Name) {
	d.r.Queue(key.Event{Name: n, State: key.Press})
	d.frame()
	d.r.Queue(key.Event{Name: n, State: key.Release})
	d.frame()
}

// TestNavScrollsWhenShort: in a window 360px tall the category column
// scrolls, so About, its last row, can be reached and clicked.
func TestNavScrollsWhenShort(t *testing.T) {
	d := newPage(t, 800, 360)
	d.wheel(f32.Pt(80, 200), 2000)
	d.click(f32.Pt(80, 360-16-16)) // the last row, above the column's 16dp inset
	if d.p.cat != catAbout {
		t.Fatalf("the column's foot opened %q, want About", categories[d.p.cat].name)
	}
}

// TestCatMenuScrollsWhenShort: at 640x360 the category dropdown stays in
// the window and scrolls to About instead of clipping it.
func TestCatMenuScrollsWhenShort(t *testing.T) {
	d := newPage(t, 640, 360)
	d.p.dd = catMenu
	d.frame()
	d.frame()
	d.wheel(f32.Pt(80, 200), 2000)
	d.click(f32.Pt(80, 330)) // the panel's last row once scrolled
	if d.p.cat != catAbout || d.p.dd != "" {
		t.Fatalf("picked %q with the menu %q, want About and closed", categories[d.p.cat].name, d.p.dd)
	}
}

// TestEscClosesPresetEditor: Esc in the preset editor closes the editor,
// as Cancel does, and leaves Settings open.
func TestEscClosesPresetEditor(t *testing.T) {
	d := newPage(t, 1000, 700)
	d.p.cat = catAgents
	d.p.editPreset(nil)
	d.frame()
	d.key(key.NameEscape)
	if d.p.pr.open || d.res == Closed {
		t.Fatalf("after Esc: editor open %v, result %v; want the editor closed and Settings open", d.p.pr.open, d.res)
	}
	d.key(key.NameEscape)
	if d.res != Closed {
		t.Fatalf("a second Esc gave %v, want Closed", d.res)
	}
}

// press focuses the page's button id and presses Return on it.
func (d *pageDriver) press(t *testing.T, id string) {
	t.Helper()
	c := d.p.clicks[id]
	if c == nil {
		t.Fatalf("no button %q", id)
	}
	d.r.Source().Execute(key.FocusCmd{Tag: c})
	d.frame()
	d.key(key.NameReturn)
}

// queued holds config writes as the window's writer does, off the UI
// goroutine, until run.
type queued struct{ fns []func() }

func (q *queued) enqueue(p *Page) {
	p.Enqueue = func(fn func() error, done func(error)) {
		q.fns = append(q.fns, func() { done(fn()) })
	}
}

func (q *queued) run() {
	for _, f := range q.fns {
		f()
	}
	q.fns = nil
}

// TestRapidClicksStepOn: two clicks on + before the first write lands
// save 15, not 14 twice, and two on a switch turn it back off.
func TestRapidClicksStepOn(t *testing.T) {
	d := newPage(t, 1000, 4000)
	var q queued
	q.enqueue(&d.p)
	d.s.Font.UISize = config.DefaultUISize
	d.frame()
	d.press(t, "font.ui_size+")
	d.press(t, "font.ui_size+")
	d.press(t, "appearance.reduce_motion")
	d.press(t, "appearance.reduce_motion")
	q.run()
	d.frame()
	b, _ := os.ReadFile(d.p.path())
	if !strings.Contains(string(b), "ui_size = 15") {
		t.Fatalf("two clicks on + saved:\n%s\nwant ui_size = 15", b)
	}
	if !strings.Contains(string(b), "reduce_motion = false") {
		t.Fatalf("two clicks on a switch saved:\n%s\nwant reduce_motion = false", b)
	}
}

// TestStepperBounds: + at the top of a stepper's range is off and saves
// nothing; a value typed in saves.
func TestStepperBounds(t *testing.T) {
	d := newPage(t, 1000, 4000)
	d.s.Font.UISize = 48
	d.frame()
	d.p.btn("font.ui_size+").Click()
	d.frame()
	d.frame()
	if b, _ := os.ReadFile(d.p.path()); strings.Contains(string(b), "ui_size") {
		t.Fatalf("+ at 48 saved:\n%s", b)
	}
	f := d.p.fl.nums["font.ui_size"]
	if f == nil {
		t.Fatal("the ui_size stepper has no field to type in")
	}
	d.r.Source().Execute(key.FocusCmd{Tag: &f.e})
	d.frame()
	f.e.SetText("20")
	d.key(key.NameReturn)
	if b, _ := os.ReadFile(d.p.path()); !strings.Contains(string(b), "ui_size = 20") {
		t.Fatalf("typing 20 saved:\n%s", b)
	}
}

// TestFontListNotCut: every installed family is in the font list, not the
// first 401, and the keyboard reaches the last one.
func TestFontListNotCut(t *testing.T) {
	for deadline := time.Now().Add(30 * time.Second); families(nil) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the font scan never finished")
		}
	}
	famMu.Lock()
	old := famList
	famList = nil
	for i := range 500 {
		famList = append(famList, fmt.Sprintf("Font %03d", i))
	}
	famMu.Unlock()
	t.Cleanup(func() { famMu.Lock(); famList = old; famMu.Unlock() })

	d := newPage(t, 1000, 4000)
	d.press(t, "dd:ui_family")
	if d.p.dd != "ui_family" {
		t.Fatalf("the font list did not open: %q", d.p.dd)
	}
	d.key(key.NameUpArrow) // from the first row round to the last
	d.key(key.NameReturn)
	if b, _ := os.ReadFile(d.p.path()); !strings.Contains(string(b), `ui_family = "Font 499"`) {
		t.Fatalf("Up then Enter saved:\n%s\nwant Font 499", b)
	}
}

// TestControlsGrowWithText: a control keeps its height at the default
// text size and grows with a bigger interface font, never shrinks.
func TestControlsGrowWithText(t *testing.T) {
	var p Page
	p.th = theme.Dark()
	gtx := gl.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	if h := p.ctl(gtx, 32); h != 32 {
		t.Fatalf("at 13sp: %d, want 32", h)
	}
	p.th.TextSize = 26
	if h := p.ctl(gtx, 32); h != 64 {
		t.Fatalf("at 26sp: %d, want 64", h)
	}
	p.th.TextSize = 8
	if h := p.ctl(gtx, 32); h != 32 {
		t.Fatalf("at 8sp: %d, want 32", h)
	}
}
