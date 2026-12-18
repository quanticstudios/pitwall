package kit

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// ddHarness draws a three-row Dropdown at (10, 10), 200 wide, while open,
// and keeps what the last frames returned.
type ddHarness struct {
	d      Dropdown
	under  widget.Clickable // fills the window under the list
	home   int              // a key focus tag that had the keyboard first
	unders int              // clicks under reached
	btns   [3]widget.Clickable
	open   bool
	sel    int
	picked int
	r      input.Router
	ops    op.Ops
}

func newDD() *ddHarness {
	h := &ddHarness{sel: 1, picked: -1}
	h.frame()
	h.r.Source().Execute(key.FocusCmd{Tag: &h.home})
	h.open = true
	h.d.Open(time.Unix(1e9, 0))
	h.frame()
	return h
}

func (h *ddHarness) frame() {
	h.ops.Reset()
	gtx := layout.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(400, 300)), Now: time.Unix(1e9+1, 0)}
	for h.under.Clicked(gtx) {
		h.unders++
	}
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: &h.home}); !ok {
			break
		}
	}
	h.under.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, &h.home)
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	if h.open {
		items := make([]DropdownItem, len(h.btns))
		for i, l := range []string{"Off", "When busy", "Always"} {
			items[i] = DropdownItem{Btn: &h.btns[i], Label: l}
		}
		i, done := h.d.Layout(gtx, theme.Dark(), image.Pt(10, 10), 200, items, h.sel, DropdownStyle{Pad: 6})
		if i >= 0 {
			h.picked, h.sel = i, i
		}
		if done {
			h.open = false
		}
	}
	h.r.Frame(&h.ops)
}

func (h *ddHarness) click(p f32.Point) {
	h.r.Queue(
		pointer.Event{Kind: pointer.Press, Position: p, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse},
	)
	h.frame()
}

func (h *ddHarness) key(k key.Name) {
	h.r.Queue(key.Event{Name: k, State: key.Press})
	h.frame()
}

// TestDropdownSize: rows are 30dp tall inside the padding.
func TestDropdownSize(t *testing.T) {
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}}
	if got := DropdownSize(gtx, 200, 3, DropdownStyle{Pad: 6}); got != image.Pt(200, 2*12+3*60) {
		t.Fatalf("size %v", got)
	}
}

// TestDropdownClickPicks: clicking a row picks it and closes the list.
func TestDropdownClickPicks(t *testing.T) {
	h := newDD()
	h.click(f32.Pt(50, 10+6+2*30+15)) // the third row
	if h.picked != 2 || h.open {
		t.Fatalf("picked %d, open %v; want 2, closed", h.picked, h.open)
	}
}

// TestDropdownPressOutsideCloses: a press outside the list closes it
// without a pick and still reaches what is under it, except inside Block.
func TestDropdownPressOutsideCloses(t *testing.T) {
	h := newDD()
	h.click(f32.Pt(350, 250))
	if h.picked != -1 || h.open {
		t.Fatalf("picked %d, open %v; want none, closed", h.picked, h.open)
	}
	if h.unders != 1 {
		t.Fatalf("the press reached what is under %d times, want 1", h.unders)
	}
	h = newDD()
	h.d.Block = image.Rect(300, 200, 400, 300)
	h.frame()
	h.click(f32.Pt(350, 250))
	if h.open || h.unders != 0 {
		t.Fatalf("a press in Block: open %v, reached under %d times; want closed, 0", h.open, h.unders)
	}
	h = newDD()
	h.click(f32.Pt(50, 10+6+2*30+15)) // a row
	if h.unders != 0 {
		t.Fatal("a press on a row reached what is under")
	}
	h = newDD()
	h.click(f32.Pt(50, 10+3)) // the panel's padding, not a row
	if !h.open {
		t.Fatal("a press on the panel closed it")
	}
}

// TestDropdownEsc: Esc closes the list without a pick.
func TestDropdownEsc(t *testing.T) {
	h := newDD()
	h.key(key.NameEscape)
	if h.picked != -1 || h.open {
		t.Fatalf("picked %d, open %v; want none, closed", h.picked, h.open)
	}
}

// TestDropdownKeyboard: the keyboard starts on the picked row; Down and
// Up move it, wrapping, and Enter picks it.
func TestDropdownKeyboard(t *testing.T) {
	h := newDD()
	h.key(key.NameDownArrow) // 1 to 2
	h.key(key.NameDownArrow) // wraps to 0
	h.key(key.NameEnter)
	if h.picked != 0 || h.open {
		t.Fatalf("Down Down Enter from row 1: picked %d, open %v; want 0, closed", h.picked, h.open)
	}
	h = newDD()
	h.key(key.NameUpArrow)
	h.key(key.NameReturn)
	if h.picked != 0 {
		t.Fatalf("Up Return from row 1: picked %d, want 0", h.picked)
	}
	h = newDD()
	h.sel = -1
	h.d.Open(time.Unix(1e9, 0))
	h.frame()
	h.key(key.NameEnter) // no row yet
	if !h.open {
		t.Fatal("Enter with no keyboard row closed the list")
	}
	h.key(key.NameUpArrow) // from none to the last row
	h.key(key.NameEnter)
	if h.picked != 2 {
		t.Fatalf("Up Enter from none: picked %d, want 2", h.picked)
	}
}

// TestDropdownGivesFocusBack: Esc, a pick and a press outside each give
// the keyboard back to what had it before the list opened.
func TestDropdownGivesFocusBack(t *testing.T) {
	for name, close := range map[string]func(h *ddHarness){
		"esc":     func(h *ddHarness) { h.key(key.NameEscape) },
		"enter":   func(h *ddHarness) { h.key(key.NameEnter) },
		"click":   func(h *ddHarness) { h.click(f32.Pt(50, 10+6+15)) },
		"outside": func(h *ddHarness) { h.click(f32.Pt(350, 250)) },
	} {
		h := newDD()
		if h.r.Source().Focused(&h.home) {
			t.Fatalf("%s: the open list left the keyboard on home", name)
		}
		close(h)
		h.frame()
		if h.open || !h.r.Source().Focused(&h.home) {
			t.Fatalf("%s: open %v, home focused %v; want closed, focused", name, h.open, h.r.Source().Focused(&h.home))
		}
	}
}

// TestDropdownRect: without bounds a list opens where asked; with them it
// flips above its anchor when that has more room, else shortens to scroll.
func TestDropdownRect(t *testing.T) {
	size := image.Pt(160, 402) // 13 rows
	anchor := image.Rect(20, 300, 180, 332)
	at := image.Pt(20, 336)
	if got := dropdownRect(at, size, anchor, image.Rectangle{}, 8, 42); got != (image.Rectangle{Min: at, Max: at.Add(size)}) {
		t.Errorf("no bounds: %v", got)
	}
	if got := dropdownRect(at, size, anchor, image.Rect(0, 0, 351, 360), 8, 42); got != image.Rect(20, 8, 180, 296) {
		t.Errorf("flip above, shortened: %v", got)
	}
	if got := dropdownRect(image.Pt(20, 40), size, image.Rect(20, 4, 180, 36), image.Rect(0, 0, 351, 360), 8, 42); got != image.Rect(20, 40, 180, 352) {
		t.Errorf("no room above, shortened below: %v", got)
	}
	if got := dropdownRect(image.Pt(300, 40), image.Pt(160, 90), image.Rectangle{}, image.Rect(0, 0, 351, 360), 8, 42); got != image.Rect(183, 40, 343, 130) {
		t.Errorf("kept inside the right edge: %v", got)
	}
}

// TestDropdownScrolls: 13 rows in a 200 high window stay inside it, and
// Down past the last row in view scrolls the list to the keyboard row.
func TestDropdownScrolls(t *testing.T) {
	var d Dropdown
	var r input.Router
	var ops op.Ops
	btns := make([]widget.Clickable, 13)
	items := make([]DropdownItem, len(btns))
	for i := range btns {
		items[i] = DropdownItem{Btn: &btns[i], Label: "Row"}
	}
	bounds := image.Rect(0, 0, 300, 200)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(bounds.Max), Now: time.Unix(1e9+1, 0)}
		d.Bounds, d.Anchor = bounds, image.Rect(10, 10, 170, 42)
		d.Layout(gtx, theme.Dark(), image.Pt(10, 46), 160, items, -1, DropdownStyle{Pad: 6})
		r.Frame(&ops)
	}
	d.Open(time.Unix(1e9, 0))
	frame()
	frame()
	if got := d.Rect(); !got.In(bounds) || got.Dy() >= DropdownSize(layout.Context{Metric: unit.Metric{PxPerDp: 1}}, 160, 13, DropdownStyle{Pad: 6}).Y {
		t.Fatalf("list %v in %v", got, bounds)
	}
	for range 12 {
		r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press})
		frame()
	}
	frame()
	if d.list.Position.First == 0 {
		t.Fatalf("keyboard row %d, list still at the top: %+v", d.hi, d.list.Position)
	}
}

func TestDropdownWheelAfterKeyboard(t *testing.T) {
	var d Dropdown
	var r input.Router
	var ops op.Ops
	btns := make([]widget.Clickable, 30)
	items := make([]DropdownItem, len(btns))
	for i := range btns {
		items[i] = DropdownItem{Btn: &btns[i], Label: "Group"}
	}
	bounds := image.Rect(0, 0, 300, 240)
	frame := func() int {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(bounds.Max), Now: time.Unix(1e9+1, 0)}
		d.Bounds = bounds
		picked, _ := d.Layout(gtx, theme.Dark(), image.Pt(10, 10), 160, items, -1, DropdownStyle{Pad: 6})
		r.Frame(&ops)
		return picked
	}
	d.Open(time.Unix(1e9, 0))
	frame()
	frame()
	r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press})
	frame()
	r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(40, 75), Scroll: f32.Pt(0, 600)})
	frame()
	first := d.list.Position.First
	if first == 0 {
		t.Fatal("wheel did not scroll")
	}
	frame()
	if got := d.list.Position.First; got != first {
		t.Fatalf("first visible row snapped from %d to %d", first, got)
	}
	at := f32.Pt(40, float32(d.Rect().Min.Y+6+30+15-d.list.Position.Offset))
	r.Queue(pointer.Event{Kind: pointer.Press, Position: at, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: at, Source: pointer.Mouse})
	if got := frame(); got != first+1 {
		t.Fatalf("second visible row picked %d, want %d", got, first+1)
	}
}

// TestDropdownSearchAndGroups: search focuses the filter editor, arrow keys
// skip headers and disabled items, Enter picks the highlighted enabled item,
// and Esc closes and restores focus.
func TestDropdownSearchAndGroups(t *testing.T) {
	var d Dropdown
	var ed widget.Editor
	var r input.Router
	var ops op.Ops
	var home int
	btns := make([]widget.Clickable, 4)
	open := false
	picked := -1

	items := []DropdownItem{
		{Header: true, Label: "Claude Code"},
		{Btn: &btns[0], Label: "Fable", Sub: "Claude Code, opus", Detail: "Seated", Disabled: true},
		{Btn: &btns[1], Label: "Deep", Sub: "Claude Code, opus, xhigh"},
		{Header: true, Label: "Codex"},
		{Btn: &btns[2], Label: "Sol", Sub: "Codex, gpt-6"},
	}

	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(500, 400)), Now: time.Unix(1e9+1, 0)}
		for {
			if _, ok := gtx.Event(key.FocusFilter{Target: &home}); !ok {
				break
			}
		}
		area := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
		event.Op(gtx.Ops, &home)
		area.Pop()
		if open {
			d.Search = &ed
			d.Placeholder = "Search models…"
			i, done := d.Layout(gtx, theme.Dark(), image.Pt(10, 10), 300, items, -1, DropdownStyle{Pad: 6})
			if i >= 0 {
				picked = i
			}
			if done {
				open = false
			}
		}
		r.Frame(&ops)
	}

	frame()
	r.Source().Execute(key.FocusCmd{Tag: &home})
	open = true
	d.Open(time.Unix(1e9, 0))
	frame()
	frame()
	if !r.Source().Focused(&ed) {
		t.Fatal("opening a searchable dropdown did not focus its search editor")
	}
	if d.hi != 2 {
		t.Fatalf("initial active row = %d, want 2 (first enabled item after header + disabled)", d.hi)
	}
	// Down skips the Codex header (3) and lands on Sol (4).
	r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press})
	frame()
	if d.hi != 4 {
		t.Fatalf("after Down: active row = %d, want 4", d.hi)
	}
	// Down wraps past header (0) and disabled (1) back to Deep (2).
	r.Queue(key.Event{Name: key.NameDownArrow, State: key.Press})
	frame()
	if d.hi != 2 {
		t.Fatalf("after wrap Down: active row = %d, want 2", d.hi)
	}
	// Up wraps back to Sol (4).
	r.Queue(key.Event{Name: key.NameUpArrow, State: key.Press})
	frame()
	if d.hi != 4 {
		t.Fatalf("after wrap Up: active row = %d, want 4", d.hi)
	}
	// Enter picks Sol (4) and restores focus to home.
	r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	frame()
	frame()
	if picked != 4 || open || !r.Source().Focused(&home) {
		t.Fatalf("after Enter: picked=%d open=%v homeFocused=%v; want 4, false, true", picked, open, r.Source().Focused(&home))
	}

	// Reopen and press Esc: closes without picking and restores focus.
	picked, open = -1, true
	d.Open(time.Unix(1e9+2, 0))
	frame()
	frame()
	r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	frame()
	frame()
	if picked != -1 || open || !r.Source().Focused(&home) {
		t.Fatalf("after Esc: picked=%d open=%v homeFocused=%v; want -1, false, true", picked, open, r.Source().Focused(&home))
	}
}

// TestDropdownSearchEditAndEnterSameFrame: typing a query and pressing Enter in
// the same frame picks the first matching item, not the pre-filter row.
func TestDropdownSearchEditAndEnterSameFrame(t *testing.T) {
	var d Dropdown
	var ed widget.Editor
	var r input.Router
	var ops op.Ops
	btns := make([]widget.Clickable, 3)
	all := []struct {
		label string
		btn   *widget.Clickable
	}{
		{"Quill", &btns[0]},
		{"Luna", &btns[1]},
		{"Echo", &btns[2]},
	}
	open := true
	picked := ""
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(500, 400)), Now: time.Unix(1e9+1, 0)}
		if open {
			d.Search = &ed
			q := d.UpdateSearch(gtx)
			var items []DropdownItem
			var labels []string
			for _, a := range all {
				if q == "" || a.label == "Echo" && q == "echo" {
					items = append(items, DropdownItem{Btn: a.btn, Label: a.label})
					labels = append(labels, a.label)
				}
			}
			i, done := d.Layout(gtx, theme.Dark(), image.Pt(10, 10), 300, items, -1, DropdownStyle{Pad: 6})
			if i >= 0 {
				picked = labels[i]
			}
			if done {
				open = false
			}
		}
		r.Frame(&ops)
	}
	d.Open(time.Unix(1e9, 0))
	frame()
	frame()
	r.Queue(
		key.EditEvent{Text: "echo"},
		key.Event{Name: key.NameReturn, State: key.Press},
	)
	frame()
	if picked != "Echo" || open {
		t.Fatalf("picked=%q open=%v; want %q, false", picked, open, "Echo")
	}
}

// TestDropdownHomeEndPage: Home and End go to the first and last rows,
// PageUp and PageDown stop there instead of wrapping.
func TestDropdownHomeEndPage(t *testing.T) {
	h := newDD() // starts on row 1
	h.key(key.NameEnd)
	if h.d.hi != 2 {
		t.Fatalf("End: row %d, want 2", h.d.hi)
	}
	h.key(key.NamePageDown)
	if h.d.hi != 2 {
		t.Fatalf("PageDown at the end: row %d, want 2", h.d.hi)
	}
	h.key(key.NameHome)
	if h.d.hi != 0 {
		t.Fatalf("Home: row %d, want 0", h.d.hi)
	}
	h.key(key.NamePageUp)
	h.key(key.NameEnter)
	if h.picked != 0 {
		t.Fatalf("PageUp at the top then Enter picked %d, want 0", h.picked)
	}
}

// TestDropdownTypeAhead: typing a row's first letters goes to it, and the
// same letter again goes to the next row it starts.
func TestDropdownTypeAhead(t *testing.T) {
	h := newDD() // Off, When busy, Always; starts on row 1
	h.key("A")
	if h.d.hi != 2 {
		t.Fatalf("A: row %d, want 2 (Always)", h.d.hi)
	}
	h.key("W")
	if h.d.hi != 2 {
		t.Fatalf("AW matches nothing: row %d, want it to stay on 2", h.d.hi)
	}
	h.d.typedAt = time.Time{} // a second passed
	h.key("O")
	h.key(key.NameEnter)
	if h.picked != 0 {
		t.Fatalf("O then Enter picked %d, want 0 (Off)", h.picked)
	}
}

func TestWalkPickable(t *testing.T) {
	items := []DropdownItem{{Header: true}, {Label: "a"}, {Label: "b", Disabled: true}, {Label: "c"}, {Label: "d"}}
	for _, c := range []struct{ cur, step, want int }{
		{-1, 5, 4}, {-1, -5, 1}, {1, 1, 3}, {1, 2, 4}, {4, 9, 4}, {3, -9, 1},
	} {
		if got := walkPickable(items, c.cur, c.step); got != c.want {
			t.Errorf("walk(%d, %d) = %d, want %d", c.cur, c.step, got, c.want)
		}
	}
}
