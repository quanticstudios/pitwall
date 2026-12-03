package kit

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// ddHarness draws a three-row Dropdown at (10, 10), 200 wide, while open,
// and keeps what the last frames returned.
type ddHarness struct {
	d      Dropdown
	btns   [3]widget.Clickable
	open   bool
	sel    int
	picked int
	r      input.Router
	ops    op.Ops
}

func newDD() *ddHarness {
	h := &ddHarness{sel: 1, picked: -1, open: true}
	h.d.Open(time.Unix(1e9, 0))
	h.frame()
	return h
}

func (h *ddHarness) frame() {
	h.ops.Reset()
	gtx := layout.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(400, 300)), Now: time.Unix(1e9+1, 0)}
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
// without a pick.
func TestDropdownPressOutsideCloses(t *testing.T) {
	h := newDD()
	h.click(f32.Pt(350, 250))
	if h.picked != -1 || h.open {
		t.Fatalf("picked %d, open %v; want none, closed", h.picked, h.open)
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
