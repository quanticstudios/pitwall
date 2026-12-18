package term

import (
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"github.com/quanticstudios/pitwall/internal/vt"
	"image"
	"testing"
)

func TestContextMenuMouse(t *testing.T) {
	for _, tc := range []struct {
		mouse vt.MouseMode
		shift bool
		want  bool
	}{{vt.MouseOff, false, true}, {vt.MouseNormal, false, false}, {vt.MouseNormal, true, true}} {
		p := newPane(t)
		e := p.press(0, 0, 0)
		e.Buttons = pointer.ButtonSecondary
		if tc.shift {
			e.Modifiers = key.ModShift
		}
		in := p.v.pointer(e, grid("test"), vt.Modes{Mouse: tc.mouse, MouseSGR: true}, true)
		at, ok := p.v.ContextMenu()
		if ok != tc.want {
			t.Fatalf("mouse %d, shift %v: menu %v", tc.mouse, tc.shift, ok)
		}
		if ok && (at != image.Pt(int(e.Position.X), int(e.Position.Y)) || len(in) != 0) {
			t.Fatalf("menu at %v, input %q", at, in)
		}
		if _, ok := p.v.ContextMenu(); ok {
			t.Fatal("click returned twice")
		}
		if !tc.want && len(in) == 0 {
			t.Fatal("application lost right click")
		}
	}
}

// TestContextMenuActions: a right click on a link names it for the menu's
// Open link, which opens it; Select all selects history and screen.
func TestContextMenuActions(t *testing.T) {
	p := newPane(t)
	p.v.Links = true
	g := grid("see https://a.test/x now", "plain")
	p.v.SetScroll(0, 40, 100) // 40 lines of history: the oldest is line 60
	p.frame(g)
	right := func(x, y int) {
		at := p.at(x, y)
		p.frame(g, pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonSecondary, Position: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
	}
	right(8, 0)
	if _, ok := p.v.ContextMenu(); !ok || p.v.ContextLink() != "https://a.test/x" {
		t.Fatalf("right click on a link: link %q", p.v.ContextLink())
	}
	p.v.Run("open_link")
	p.frame(g)
	if got := p.v.OpenLink(); got != "https://a.test/x" {
		t.Errorf("open_link opened %q", got)
	}
	right(1, 1)
	if p.v.ContextLink() != "" {
		t.Errorf("right click on plain text: link %q", p.v.ContextLink())
	}
	p.v.Run("select_all")
	p.frame(g)
	c, ok := p.copyKey(g)
	if !ok || c.Whole || c.Sel.Mode != vt.SelectLines {
		t.Fatalf("select all: %+v %v", c, ok)
	}
	if a, b := c.Sel.Ordered(); a.Line != 60 || b.Line != 101 {
		t.Errorf("select all covers lines %d-%d, want 60-101", a.Line, b.Line)
	}
}
