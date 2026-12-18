package app

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestEditScrollbackAction(t *testing.T) {
	b := NewFakeBackend()
	st := b.State()
	n := nav{keys: aide}
	n.sync(&st)
	got := n.globalOp(&st, "edit_scrollback")
	if got != (proto.EditScrollback{Pane: "a"}) || n.openingWS != "w1" {
		t.Fatalf("action %+v, workspace %q", got, n.openingWS)
	}
}

func TestPaneMenu(t *testing.T) {
	for _, action := range []string{"click", "enter", "escape", "outside"} {
		t.Run(action, func(t *testing.T) {
			b := NewFakeBackend()
			st := b.State()
			u := &ui{b: b, th: theme.Dark(), paneMenu: paneMenu{pane: "a", at: image.Pt(100, 100)}}
			u.nav.sync(&st)
			var r input.Router
			var ops op.Ops
			frame := func() {
				ops.Reset()
				gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(800, 600)), Now: time.Now()}
				u.layoutPaneMenu(gtx, &st)
				r.Frame(&ops)
			}
			frame()
			frame()
			switch action {
			case "enter":
				// Up wraps to the last row, the editor.
				r.Queue(key.Event{Name: key.NameUpArrow, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Press})
			case "escape":
				r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
			default:
				at := f32.Pt(150, 100+4+3*32+16) // the fourth row, the editor's
				if action == "outside" {
					at = f32.Pt(20, 20)
				}
				r.Queue(pointer.Event{Kind: pointer.Move, Position: at, Source: pointer.Mouse})
				r.Queue(pointer.Event{Kind: pointer.Press, Position: at, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary})
				r.Queue(pointer.Event{Kind: pointer.Release, Position: at, Source: pointer.Mouse})
			}
			frame()
			frame()
			sent := slices.Contains(b.Sent(), any(proto.EditScrollback{Pane: "a"}))
			if want := action == "click" || action == "enter"; sent != want || u.paneMenu.pane != "" {
				t.Fatalf("sent %v, menu %q", b.Sent(), u.paneMenu.pane)
			}
		})
	}
}

func TestPaneMenuYieldsFocus(t *testing.T) {
	b := NewFakeBackend()
	st := b.State()
	u := &ui{b: b, th: theme.Dark(), paneMenu: paneMenu{pane: "a", at: image.Pt(100, 100)}}
	u.nav.sync(&st)
	var r input.Router
	var ops op.Ops
	var other int
	frame := func(take bool) {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(800, 600)), Now: time.Now()}
		gtx.Event(key.FocusFilter{Target: &other})
		event.Op(gtx.Ops, &other)
		if take {
			gtx.Execute(key.FocusCmd{Tag: &other})
		}
		u.layoutPaneMenu(gtx, &st)
		r.Frame(&ops)
	}
	frame(false)
	frame(false)
	frame(false)
	frame(true)
	frame(false)
	frame(false)
	if u.paneMenu.pane != "" || !r.Source().Focused(&other) {
		t.Fatal("pane menu kept focus from another editor")
	}
}

func TestPaneMenuHiddenViews(t *testing.T) {
	for _, view := range []string{"settings", "review"} {
		t.Run(view, func(t *testing.T) {
			u, keys := keyWindow(t, conventional)
			u.paneMenu.pane = "a"
			if view == "settings" {
				u.openSettings()
			} else {
				u.review.on = true
				u.review.ws = u.nav.workspace
			}
			keys(press(key.NameCtrl, 0))
			if u.paneMenu.pane != "" {
				t.Fatal("pane menu survives a hidden pane view")
			}
		})
	}
}

func TestPaneMenuAndHints(t *testing.T) {
	for _, first := range []string{"hints", "menu"} {
		t.Run(first, func(t *testing.T) {
			b, u, frame, queue := formWindow(t)
			pane := u.nav.focused()
			if first == "hints" {
				u.openHints(false)
				frame()
				at := u.panes[pane].rect.Min.Add(image.Pt(80, 80))
				pos := f32.Pt(float32(at.X), float32(at.Y))
				queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pos})
				queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonSecondary})
				queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos})
				if u.hints.on || u.paneMenu.pane != pane {
					t.Fatalf("right click: hints %v, menu %q", u.hints.on, u.paneMenu.pane)
				}
				queue(key.Event{Name: key.NameUpArrow, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Press})
				if got := sentOf[proto.EditScrollback](b); len(got) != 1 || got[0].Pane != pane {
					t.Fatalf("menu Enter sent %+v", got)
				}
			} else {
				u.paneMenu.pane = pane
				frame()
				frame()
				queue(key.Event{Name: "G", Modifiers: key.ModCtrl | key.ModShift, State: key.Press})
				if !u.hints.on || u.paneMenu.pane != "" {
					t.Fatalf("hints chord: hints %v, menu %q", u.hints.on, u.paneMenu.pane)
				}
				queue(key.Event{Name: key.NameEscape, State: key.Press})
				if u.hints.on {
					t.Fatal("Escape kept hints open")
				}
			}
			if got := sentOf[proto.Input](b); len(got) != 0 {
				t.Fatalf("pane received mode keys: %+v", got)
			}
		})
	}
}

// TestPaneMenuArrowSelection verifies Up/Down arrow selection with Add to
// chat first and Open scrollback in editor last, so Enter activates the
// selected row, and that no row is picked until an arrow picks one: an
// Enter right after the right-click runs nothing.
func TestPaneMenuArrowSelection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keys     []key.Name
		wantEdit bool
		wantOpen bool
	}{
		{"enter-runs-nothing", []key.Name{key.NameReturn}, false, true},
		{"down-selects-add", []key.Name{key.NameDownArrow, key.NameReturn}, false, false},
		{"down-down-up-returns-to-add", []key.Name{key.NameDownArrow, key.NameDownArrow, key.NameUpArrow, key.NameReturn}, false, false},
		{"up-selects-edit", []key.Name{key.NameUpArrow, key.NameReturn}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, u, frame, queue := formWindow(t)
			pane := u.nav.focused()
			b.mu.Lock()
			b.st.Chats = append(b.st.Chats, model.Chat{ID: "c1", WorkspaceID: u.nav.workspace, Provider: model.ProviderClaude})
			b.mu.Unlock()
			u.adds.last = "c1"
			frame()

			// Drag across the pane to create a selection so "Add to chat" is row 0
			// and Copy row 1.
			r := u.panes[pane].rect
			p1 := f32.Pt(float32(r.Min.X+16), float32(r.Min.Y+16))
			p2 := f32.Pt(float32(r.Min.X+160), float32(r.Min.Y+16))
			queue(
				pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p1},
				pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: p1, Buttons: pointer.ButtonPrimary},
				pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p2, Buttons: pointer.ButtonPrimary},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p2},
			)
			st := b.State()
			if !u.canAddToChat(&st, pane) {
				t.Fatalf("pane selection not active (selected=%v chatFor=%q)", u.panes[pane].view.Selected(), u.chatFor(&st, pane))
			}

			u.paneMenu.close()
			u.paneMenu.pane = pane
			u.paneMenu.at = r.Min.Add(image.Pt(40, 40))
			frame()
			frame()

			for _, k := range tc.keys {
				queue(key.Event{Name: k, State: key.Press})
			}
			if open := u.paneMenu.pane != ""; open != tc.wantOpen {
				t.Fatalf("menu open = %v, want %v", open, tc.wantOpen)
			}
			gotEdit := len(sentOf[proto.EditScrollback](b)) > 0
			if gotEdit != tc.wantEdit {
				t.Fatalf("editScrollback sent = %v, want %v", gotEdit, tc.wantEdit)
			}
		})
	}
}

// TestPaneMenuRows: with nothing selected and no link under the click the
// menu has Paste, Select all, Find and the editor, and no Clear, which
// can't be undone; Find opens the find bar on the pane.
func TestPaneMenuRows(t *testing.T) {
	_, u, frame, queue := formWindow(t)
	pane := u.nav.focused()
	open := func() {
		u.paneMenu.close()
		u.paneMenu.pane, u.paneMenu.at = pane, u.panes[pane].rect.Min.Add(image.Pt(40, 40))
		frame()
		frame()
	}
	open()
	var labels []string
	for _, r := range u.paneMenu.rows {
		labels = append(labels, r.label)
	}
	if want := []string{"Paste", "Select all", "Find", "Open scrollback in editor"}; !slices.Equal(labels, want) {
		t.Fatalf("rows %q, want %q", labels, want)
	}
	down := func(n int) { // picks row n and runs it
		for range n + 1 {
			queue(key.Event{Name: key.NameDownArrow, State: key.Press})
		}
		queue(key.Event{Name: key.NameReturn, State: key.Press})
	}
	down(2)
	if u.find.pane != pane {
		t.Fatalf("Find opened the bar on %q, want %q", u.find.pane, pane)
	}
	u.closeFind(false)
	open()
	down(1)
	if !u.panes[pane].view.Selected() {
		t.Fatal("Select all selected nothing")
	}
	open()
	if u.paneMenu.rows[0].label != "Copy" {
		t.Errorf("with a selection the first row is %q, want Copy", u.paneMenu.rows[0].label)
	}
}
