package term

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/vt"
)

// pane drives a View through a real router, one frame at a time.
type pane struct {
	t   *testing.T
	r   input.Router
	v   *View
	now time.Time
}

func newPane(t *testing.T) *pane {
	p := &pane{t: t, v: new(View), now: time.Unix(1e6, 0)}
	p.frame(grid("x"))
	p.frame(grid("x"))
	return p
}

// frame lays out g after queuing evs and returns the program's input.
func (p *pane) frame(g *vt.Grid, evs ...event.Event) string {
	return p.frameModes(g, vt.Modes{}, evs...)
}

func (p *pane) frameModes(g *vt.Grid, m vt.Modes, evs ...event.Event) string {
	p.r.Queue(evs...)
	gtx := testContext(image.Pt(400, 300))
	gtx.Source, gtx.Now = p.r.Source(), p.now
	_, in, _, _ := p.v.Layout(gtx, testTheme(), g, m, true)
	p.r.Frame(gtx.Ops)
	return string(in)
}

// at is the middle of cell (x, y); y may be past the grid.
func (p *pane) at(x, y int) f32.Point {
	pad := float32(testContext(image.Pt(1, 1)).Dp(padding))
	return f32.Pt(pad+(float32(x)+0.5)*float32(p.v.cell.X), pad+(float32(y)+0.5)*float32(p.v.cell.Y))
}

func (p *pane) press(x, y int, mods key.Modifiers) pointer.Event {
	p.now = p.now.Add(time.Second)
	return pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: p.at(x, y), Modifiers: mods, Time: time.Duration(p.now.UnixNano())}
}

func (p *pane) move(x, y int) pointer.Event {
	return pointer.Event{Kind: pointer.Move, Buttons: pointer.ButtonPrimary, Position: p.at(x, y)}
}

func (p *pane) release(x, y int) pointer.Event {
	return pointer.Event{Kind: pointer.Release, Position: p.at(x, y), Time: time.Duration(p.now.UnixNano())}
}

// copyKey presses the copy key and returns what the view asked to copy.
func (p *pane) copyKey(g *vt.Grid) (Copy, bool) {
	p.frame(g, key.Event{Name: "C", Modifiers: key.ModCtrl | key.ModShift, State: key.Press})
	return p.v.Copied()
}

// wrapped is grid with rows ending in "\" soft-wrapping into the next.
func wrapped(rows ...string) *vt.Grid {
	ws := make([]bool, len(rows))
	for i, r := range rows {
		rows[i], ws[i] = strings.CutSuffix(r, `\`)
	}
	g := grid(rows...)
	g.Wrapped = ws
	return g
}

// TestAnchoredSelection checks a selection stays on its text as output
// scrolls the screen and as the view scrolls back, is dropped once its
// text leaves history, and is dropped by a rewrap.
func TestAnchoredSelection(t *testing.T) {
	p := newPane(t)
	g := grid("aaaa", "bbbb", "cccc", "dddd", "eeee")
	p.v.SetScroll(0, 10, 100) // the top row is line 100
	p.frame(g, p.press(0, 1, 0), p.move(3, 2), p.release(3, 2))
	if c, ok := p.copyKey(g); !ok || c.Text != "bbbb\ncccc" || !c.Whole {
		t.Fatalf("copy %+v %v", c, ok)
	}

	// Two lines of output: line 101 is now above the screen.
	g = grid("cccc", "dddd", "eeee", "ffff", "gggg")
	p.v.SetScroll(0, 12, 102)
	c, ok := p.copyKey(g)
	if !ok || c.Text != "cccc" || c.Whole || c.Sel.A.Line != 101 || c.Sel.B.Line != 102 {
		t.Fatalf("after output: %+v %v", c, ok)
	}
	if s0, s1 := c.Sel.Cols(p.v.top, 4); s0 != 0 || s1 != 4 {
		t.Errorf("row 0 shows cols %d-%d selected", s0, s1)
	}

	// Scrolled back two lines, the view shows it all again.
	g = grid("aaaa", "bbbb", "cccc", "dddd", "eeee")
	p.v.SetScroll(2, 12, 102)
	if c, ok := p.copyKey(g); !ok || c.Text != "bbbb\ncccc" || !c.Whole {
		t.Errorf("scrolled back: %+v %v", c, ok)
	}

	// History keeps 10 lines: the oldest is 102 once 112 have scrolled.
	p.v.SetScroll(0, 10, 112)
	if c, ok := p.copyKey(g); ok {
		t.Errorf("trimmed selection copied %+v", c)
	}

	p.v.SetScroll(0, 10, 112)
	p.frame(g, p.press(0, 0, 0), p.move(2, 0), p.release(2, 0))
	if c, ok := p.copyKey(grid("aaaaa", "b")); ok {
		t.Errorf("selection survived a rewrap: %+v", c)
	}
}

// TestAutoscroll drags past the bottom and the top of the view and checks
// the view scrolls, faster the further the pointer is, only while held.
func TestAutoscroll(t *testing.T) {
	p := newPane(t)
	g := denseGrid(20, 5, 0, 7)
	p.v.SetScroll(0, 1000, 1000)
	scroll := func(evs ...event.Event) int {
		p.frame(g, evs...)
		for range 3 {
			p.now = p.now.Add(50 * time.Millisecond)
			p.frame(g)
		}
		return p.v.ScrollDelta()
	}
	p.frame(g, p.press(2, 1, 0))
	near := scroll(p.move(4, 6)) // 2 rows below
	far := scroll(p.move(4, 25))
	if near >= 0 || far > 5*near {
		t.Errorf("below: %d lines near, %d far", near, far)
	}
	if got := p.v.sel.B; got != (vt.Pos{Line: 1004, Col: 4}) {
		t.Errorf("head %+v, want the bottom row", got)
	}
	if up := scroll(p.move(4, -3)); up <= 0 {
		t.Errorf("above: %d lines", up)
	}
	if d := scroll(p.release(4, -3)); d != 0 {
		t.Errorf("after release: %d lines", d)
	}
}

// TestClickModes checks a triple click selects the logical line across
// soft wraps and Alt+drag selects a block.
func TestClickModes(t *testing.T) {
	p := newPane(t)
	p.v.CopyOnSelect = true
	g := wrapped("one", `long l\`, `ine he\`, "re", "x  y", "last")
	p.v.SetScroll(0, 0, 0)
	p.frame(g)
	click := p.press(1, 2, 0)
	evs := []event.Event{click, p.release(1, 2)}
	for range 2 {
		click.Time += 100 * time.Millisecond
		evs = append(evs, click, p.release(1, 2))
	}
	p.frame(g, evs...)
	if c, ok := p.v.Copied(); !ok || c.Text != "long line here" || !c.Whole || c.Sel.Mode != vt.SelectLines {
		t.Errorf("triple click: %+v %v", c, ok)
	}
	// A logical line from the top row may go on above the view.
	click = p.press(1, 0, 0)
	evs = []event.Event{click, p.release(1, 0)}
	for range 2 {
		click.Time += 100 * time.Millisecond
		evs = append(evs, click, p.release(1, 0))
	}
	p.frame(g, evs...)
	if c, ok := p.v.Copied(); !ok || c.Whole {
		t.Errorf("triple click on the top row: %+v %v", c, ok)
	}

	p.frame(g, p.press(1, 1, key.ModAlt), p.move(2, 4), p.release(2, 4))
	if c, ok := p.v.Copied(); !ok || c.Text != "on\nne\ne\n" || c.Sel.Mode != vt.SelectBlock {
		t.Errorf("Alt+drag: %+v %v", c, ok)
	}
}

// TestCopyMode drives copy mode with keys: nothing reaches the program, v
// and y copy from the mark to the cursor, and Esc leaves.
func TestCopyMode(t *testing.T) {
	p := newPane(t)
	g := grid("alpha beta", "gamma delta", "")
	g.Cursor = vt.Cursor{X: 0, Y: 2, Visible: true}
	p.v.SetScroll(0, 0, 0)
	press := func(name key.Name, mods key.Modifiers) []event.Event {
		return []event.Event{key.Event{Name: name, Modifiers: mods, State: key.Press}, key.Event{Name: name, Modifiers: mods, State: key.Release}}
	}
	keys := func(evs ...[]event.Event) string {
		var all []event.Event
		for _, e := range evs {
			all = append(all, e...)
		}
		return p.frame(g, all...)
	}
	if in := keys(press("X", key.ModCtrl|key.ModShift)); in != "" || p.v.CopyMode() != "COPY" {
		t.Fatalf("enter: input %q, mode %q", in, p.v.CopyMode())
	}
	if p.v.cm.cur != (vt.Pos{Line: 2}) {
		t.Errorf("cursor starts at %+v, want the terminal's", p.v.cm.cur)
	}
	in := keys(press("K", 0), press(key.NameUpArrow, 0), press(key.NameDownArrow, 0), press("W", 0), press("V", 0), press("$", key.ModShift))
	in += p.frame(g, key.EditEvent{Text: "kwv$"})
	if in != "" || p.v.CopyMode() != "VISUAL" {
		t.Errorf("keys reached the program: %q, mode %q", in, p.v.CopyMode())
	}
	if in := keys(press("Y", 0)) + p.frame(g, key.EditEvent{Text: "y"}); in != "" {
		t.Errorf("the y that left copy mode reached the program: %q", in)
	}
	if c, ok := p.v.Copied(); !ok || c.Text != "delta" || p.v.CopyMode() != "" {
		t.Errorf("y copied %+v %v, mode %q", c, ok, p.v.CopyMode())
	}
	keys(press("X", key.ModCtrl|key.ModShift), press("V", key.ModCtrl), press("K", 0), press("K", 0), press("L", 0), press(key.NameReturn, 0))
	if c, ok := p.v.Copied(); !ok || c.Text != "al\nga\n" || c.Sel.Mode != vt.SelectBlock {
		t.Errorf("Ctrl+V block copied %+v %v", c, ok)
	}
	keys(press("X", key.ModCtrl|key.ModShift), press("/", 0))
	if !p.v.FindWanted() || p.v.FindWanted() {
		t.Error("/ did not ask for the find bar once")
	}
	keys(press(key.NameEscape, 0))
	if p.v.CopyMode() != "" || p.v.selOn {
		t.Error("Esc did not leave copy mode")
	}
	if in := p.frame(g, key.EditEvent{Text: "k"}); in != "k" {
		t.Error("after copy mode, keys do not reach the program")
	}
}

// TestMotion checks copy mode's cursor motions on a view of lines 90-94
// in a pane of lines 0-99.
func TestMotion(t *testing.T) {
	g := grid("one two  three", "", "  four", "five six", "seven")
	v := view{first: 0, last: 99, top: 90, rows: 5, cols: 14, lines: vt.GridLines(g, 90)}
	at := func(line uint64, col int) vt.Pos { return vt.Pos{Line: line, Col: col} }
	for _, tc := range []struct {
		name     key.Name
		mods     key.Modifiers
		from, to vt.Pos
	}{
		{"H", 0, at(90, 0), at(90, 0)},
		{key.NameRightArrow, 0, at(90, 13), at(90, 13)},
		{"L", 0, at(90, 3), at(90, 4)},
		{"K", 0, at(0, 2), at(0, 2)},
		{"J", 0, at(99, 2), at(99, 2)},
		{key.NameDownArrow, 0, at(90, 2), at(91, 2)},
		{"0", 0, at(90, 5), at(90, 0)},
		{"$", key.ModShift, at(90, 0), at(90, 13)},
		{"$", key.ModShift, at(91, 4), at(91, 0)},
		{"G", 0, at(50, 3), at(0, 0)},
		{"G", key.ModShift, at(50, 3), at(99, 0)},
		{"U", key.ModCtrl, at(50, 3), at(48, 3)},
		{"D", key.ModCtrl, at(98, 3), at(99, 3)},
		{key.NamePageUp, 0, at(3, 1), at(0, 1)},
		{key.NamePageDown, 0, at(50, 1), at(55, 1)},
		{"W", 0, at(90, 0), at(90, 4)},
		{"W", 0, at(90, 4), at(90, 9)},
		{"W", 0, at(90, 9), at(92, 2)},
		{"B", 0, at(92, 2), at(90, 9)},
		{"B", 0, at(90, 6), at(90, 4)},
		{"B", 0, at(93, 5), at(93, 0)},
	} {
		got, ok := motion(key.Event{Name: tc.name, Modifiers: tc.mods}, tc.from, v)
		if !ok || got != tc.to {
			t.Errorf("%v+%s from %+v: %+v %v, want %+v", tc.mods, tc.name, tc.from, got, ok, tc.to)
		}
	}
	if _, ok := motion(key.Event{Name: "Z"}, at(90, 0), v); ok {
		t.Error("Z is a motion")
	}
	for _, tc := range []struct {
		line, top uint64
		want      int
	}{
		{95, 90, -1}, {94, 90, 0}, {90, 90, 0}, {87, 90, 3},
	} {
		if got := revealDelta(tc.line, tc.top, 5); got != tc.want {
			t.Errorf("revealDelta(%d, %d) = %d, want %d", tc.line, tc.top, got, tc.want)
		}
	}
}

// add_to_chat hands the selection to the window, as copy does, by its
// key or by Run, without copying it or typing anything; with no
// selection it hands nothing.
func TestAddToChat(t *testing.T) {
	p := newPane(t)
	g := grid("$ go test", "FAIL ./b", "ok ./c")
	p.frame(g)
	if p.v.Selected() {
		t.Fatal("a selection before any drag")
	}
	p.v.Run("add_to_chat")
	p.frame(g)
	if _, ok := p.v.ToChat(); ok {
		t.Fatal("no selection, yet something for the chat")
	}
	p.frame(g, p.press(0, 1, 0), p.move(5, 2), p.release(5, 2))
	if !p.v.Selected() {
		t.Fatal("no selection after the drag")
	}
	if in := p.frame(g, key.Event{Name: "A", Modifiers: key.ModCtrl | key.ModAlt, State: key.Press}); in != "" {
		t.Fatalf("the key typed %q", in)
	}
	c, ok := p.v.ToChat()
	if !ok || c.Text != "FAIL ./b\nok ./c" || !c.Whole {
		t.Fatalf("Ctrl+Alt+A: %+v %v", c, ok)
	}
	if _, ok := p.v.Copied(); ok {
		t.Fatal("add_to_chat copied too")
	}
	if _, ok := p.v.ToChat(); ok {
		t.Fatal("ToChat gave the selection twice")
	}
	p.v.Run("add_to_chat")
	p.frame(g)
	if c, ok := p.v.ToChat(); !ok || c.Text != "FAIL ./b\nok ./c" {
		t.Fatalf("Run: %+v %v", c, ok)
	}
}

// TestShiftClickExtend checks Shift+click extends an existing selection from
// its anchor in char, word and line modes, leaves no-selection clicks alone,
// and still forces local selection when the program owns the mouse.
func TestShiftClickExtend(t *testing.T) {
	p := newPane(t)
	p.v.CopyOnSelect = true
	g := grid("alpha beta gamma", "delta epsilon")
	p.v.SetScroll(0, 0, 0)
	p.frame(g)

	// No selection: Shift+click selects nothing.
	p.frame(g, p.press(6, 0, key.ModShift), p.release(6, 0))
	if p.v.Selected() {
		t.Fatal("Shift+click with no selection selected text")
	}
	if c, ok := p.v.Copied(); ok {
		t.Fatalf("Shift+click with no selection copied %+v", c)
	}

	// Character selection: extend forward, backward past anchor, and across lines.
	p.frame(g, p.press(2, 0, 0), p.move(4, 0), p.release(4, 0))
	if c, ok := p.v.Copied(); !ok || c.Text != "pha" {
		t.Fatalf("initial drag: %+v %v", c, ok)
	}
	p.frame(g, p.press(9, 0, key.ModShift), p.release(9, 0))
	if c, ok := p.v.Copied(); !ok || c.Text != "pha beta" {
		t.Errorf("char extend forward: %+v %v, want %q", c, ok, "pha beta")
	}
	p.frame(g, p.press(0, 0, key.ModShift), p.release(0, 0))
	if c, ok := p.v.Copied(); !ok || c.Text != "alp" {
		t.Errorf("char extend backward: %+v %v, want %q", c, ok, "alp")
	}
	p.frame(g, p.press(3, 1, key.ModShift), p.release(3, 1))
	if c, ok := p.v.Copied(); !ok || c.Text != "pha beta gamma\ndelt" {
		t.Errorf("char extend across lines: %+v %v", c, ok)
	}

	// Word selection (double click): extend forward, backward and forward again.
	click := p.press(7, 0, 0) // inside "beta" (6..9)
	click2 := click
	click2.Time += 100 * time.Millisecond
	p.frame(g, click, p.release(7, 0), click2, p.release(7, 0))
	if c, ok := p.v.Copied(); !ok || c.Text != "beta" {
		t.Fatalf("double click: %+v %v", c, ok)
	}
	p.frame(g, p.press(12, 0, key.ModShift), p.release(12, 0)) // inside "gamma"
	if c, ok := p.v.Copied(); !ok || c.Text != "beta gamma" {
		t.Errorf("word extend forward: %+v %v, want %q", c, ok, "beta gamma")
	}
	p.frame(g, p.press(2, 0, key.ModShift), p.release(2, 0)) // inside "alpha"
	if c, ok := p.v.Copied(); !ok || c.Text != "alpha beta" {
		t.Errorf("word extend backward: %+v %v, want %q", c, ok, "alpha beta")
	}
	p.frame(g, p.press(12, 0, key.ModShift), p.release(12, 0)) // forward again keeps anchor word
	if c, ok := p.v.Copied(); !ok || c.Text != "beta gamma" {
		t.Errorf("word extend forward again: %+v %v, want %q", c, ok, "beta gamma")
	}
	p.frame(g, p.press(1, 1, key.ModShift), p.release(1, 1)) // inside "delta" on next line
	if c, ok := p.v.Copied(); !ok || c.Text != "beta gamma\ndelta" {
		t.Errorf("word extend next line: %+v %v, want %q", c, ok, "beta gamma\ndelta")
	}

	// Line selection (triple click): extend forward and backward across wrapped lines.
	wg := wrapped("one", `long l\`, `ine he\`, "re", "x  y", "last")
	p.frame(wg)
	tclick := p.press(1, 2, 0)
	tevs := []event.Event{tclick, p.release(1, 2)}
	for range 2 {
		tclick.Time += 100 * time.Millisecond
		tevs = append(tevs, tclick, p.release(1, 2))
	}
	p.frame(wg, tevs...)
	if c, ok := p.v.Copied(); !ok || c.Text != "long line here" || c.Sel.Mode != vt.SelectLines {
		t.Fatalf("triple click: %+v %v", c, ok)
	}
	p.frame(wg, p.press(0, 4, key.ModShift), p.release(0, 4))
	if c, ok := p.v.Copied(); !ok || c.Text != "long line here\nx  y" || c.Sel.Mode != vt.SelectLines {
		t.Errorf("line extend forward: %+v %v", c, ok)
	}
	p.frame(wg, p.press(2, 0, key.ModShift), p.release(2, 0))
	if c, ok := p.v.Copied(); !ok || c.Text != "one\nlong line here" || c.Sel.Mode != vt.SelectLines {
		t.Errorf("line extend backward: %+v %v", c, ok)
	}

	// Mouse owned by the program: Shift still forces local drag, Shift+click
	// extends locally, and Shift+triple-click still selects a line.
	p2 := newPane(t)
	p2.v.CopyOnSelect = true
	p2.v.SetScroll(0, 0, 0)
	mouse := vt.Modes{Mouse: vt.MouseNormal, MouseSGR: true}
	p2.frameModes(g, mouse)

	// Plain click goes to the program.
	if in := p2.frameModes(g, mouse, p2.press(1, 0, 0), p2.release(1, 0)); in == "" || p2.v.Selected() {
		t.Errorf("plain click with mouse on: input %q, selected %v", in, p2.v.Selected())
	}
	// Shift+drag with no selection selects locally and sends nothing.
	if in := p2.frameModes(g, mouse, p2.press(6, 0, key.ModShift), p2.move(9, 0), p2.release(9, 0)); in != "" {
		t.Errorf("Shift+drag leaked %q to program", in)
	}
	if c, ok := p2.v.Copied(); !ok || c.Text != "beta" {
		t.Fatalf("Shift+drag with mouse on: %+v %v", c, ok)
	}
	// Shift+click extends that selection locally and sends nothing.
	if in := p2.frameModes(g, mouse, p2.press(15, 0, key.ModShift), p2.release(15, 0)); in != "" {
		t.Errorf("Shift+click extend leaked %q to program", in)
	}
	if c, ok := p2.v.Copied(); !ok || c.Text != "beta gamma" {
		t.Errorf("Shift+click extend with mouse on: %+v %v", c, ok)
	}
	// Shift+triple-click on a fresh pane with mouse on selects the line locally.
	p3 := newPane(t)
	p3.v.CopyOnSelect = true
	p3.v.SetScroll(0, 0, 0)
	p3.frameModes(g, mouse)
	sc := p3.press(1, 0, key.ModShift)
	sr := p3.release(1, 0)
	sr.Modifiers = key.ModShift
	sevs := []event.Event{sc, sr}
	for range 2 {
		sc.Time += 100 * time.Millisecond
		sr.Time = sc.Time
		sevs = append(sevs, sc, sr)
	}
	if in := p3.frameModes(g, mouse, sevs...); in != "" {
		t.Errorf("Shift+triple-click leaked %q to program", in)
	}
	if c, ok := p3.v.Copied(); !ok || c.Text != "alpha beta gamma" || c.Sel.Mode != vt.SelectLines {
		t.Errorf("Shift+triple-click with mouse on: %+v %v", c, ok)
	}
}

// TestMultiClickDrag: dragging after a double click grows the selection a
// word at a time, and after a triple click a line at a time, until release.
func TestMultiClickDrag(t *testing.T) {
	p := newPane(t)
	g := grid("alpha beta gamma", "delta epsilon", "zeta")
	p.v.SetScroll(0, 0, 0)
	p.frame(g)
	click := p.press(1, 0, 0)
	second := click
	second.Time += 100 * time.Millisecond
	p.frame(g, click, p.release(1, 0), second, p.move(7, 0), p.move(8, 1), p.release(8, 1))
	if c, ok := p.copyKey(g); !ok || c.Text != "alpha beta gamma\ndelta epsilon" {
		t.Errorf("double click, drag: %+v %v", c, ok)
	}

	click = p.press(7, 0, 0)
	second, third := click, click
	second.Time += 100 * time.Millisecond
	third.Time += 200 * time.Millisecond
	p.frame(g, click, p.release(7, 0), second, p.release(7, 0), third, p.move(1, 2), p.release(1, 2))
	if c, ok := p.copyKey(g); !ok || c.Text != "alpha beta gamma\ndelta epsilon\nzeta" || c.Sel.Mode != vt.SelectLines {
		t.Errorf("triple click, drag: %+v %v", c, ok)
	}
}

// TestWordAtWrapped: a double click selects a word a soft wrap splits.
func TestWordAtWrapped(t *testing.T) {
	g := wrapped(`see https://exam\`, `ple.com/x now`, "next")
	a, b := wordAt(g, 6, 0)
	if a != image.Pt(4, 0) || b != image.Pt(8, 1) {
		t.Errorf("from the first row: %v-%v", a, b)
	}
	if a, b = wordAt(g, 1, 1); a != image.Pt(4, 0) || b != image.Pt(8, 1) {
		t.Errorf("from the second row: %v-%v", a, b)
	}
	if a, b = wordAt(g, 11, 1); a != image.Pt(10, 1) || b != image.Pt(12, 1) {
		t.Errorf("a word on its own: %v-%v", a, b)
	}
}
