package app

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	gl "gioui.org/layout"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// routerUI drives the real window through Gio's router, as
// TestTabModeNoLeak does. typed returns what reached the panes.
type routerUI struct {
	t   *testing.T
	b   *FakeBackend
	u   *ui
	r   input.Router
	ops op.Ops
}

func newRouterUI(t *testing.T) *routerUI {
	b := NewFakeBackend()
	h := &routerUI{t: t, b: b, u: &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide}}}
	h.frame()
	h.frame()
	return h
}

func (h *routerUI) frame() {
	h.ops.Reset()
	gtx := gl.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: gl.Exact(image.Pt(1280, 800)), Now: time.Now()}
	h.u.layout(gtx)
	h.r.Frame(&h.ops)
}

// keys queues each event, with the text a press of a letter types, and
// draws a frame after each.
func (h *routerUI) keys(es ...key.Event) {
	for _, e := range es {
		h.r.Queue(e)
		if e.State == key.Press && len(e.Name) == 1 && e.Modifiers&^key.ModShift == 0 {
			h.r.Queue(key.EditEvent{Text: string(e.Name[0] | 0x20)})
		}
		h.frame()
	}
}

// paneFocus names the pane whose terminal holds Gio's key focus, if any.
func (h *routerUI) paneFocus() string {
	for id, p := range h.u.panes {
		if h.r.Source().Focused(&p.view) {
			return id
		}
	}
	return ""
}

func (h *routerUI) typed() string {
	var s string
	for _, m := range h.b.Sent() {
		if in, ok := m.(proto.Input); ok {
			s += string(in.Data)
		}
	}
	return s
}

// TestSwitchersNoLeak: while the session switcher, the command browser
// or the agent switcher is open no pane holds key focus, so neither letters nor text from an
// input method reach the pane under them.
func TestSwitchersNoLeak(t *testing.T) {
	h := newRouterUI(t)
	h.keys(press("A", 0))
	if got := h.typed(); got != "a" {
		t.Fatalf("pane did not get plain typing: %q", got)
	}

	st := h.b.State()
	h.u.sw.openAt(&st, h.u.nav.session, "pick", time.Now())
	h.frame()
	h.frame()
	if id := h.paneFocus(); id != "" {
		t.Fatalf("pane %s holds key focus under the session switcher", id)
	}
	for _, k := range []key.Name{"J", "K", "N", "R", "X", "Y", "C", "Q"} {
		h.keys(press(k, 0))
	}
	if got := h.typed(); got != "a" {
		t.Fatalf("session switcher leaked %q to the pane", got[1:])
	}
	h.u.sw.close()
	h.frame()

	h.u.openCommandBrowser()
	h.frame()
	h.frame()
	if id := h.paneFocus(); id != "" {
		t.Fatalf("pane %s holds key focus under the command browser", id)
	}
	h.keys(press("J", 0), press("Q", 0))
	if got := h.typed(); got != "a" {
		t.Fatalf("command browser leaked %q to the pane", got[1:])
	}
	h.u.browser.open = false
	h.frame()

	h.u.nav.agents = agentSwitcher{ids: []string{h.u.nav.workspace}, mods: key.ModCtrl, openedAt: time.Now()}
	h.frame()
	h.frame()
	if id := h.paneFocus(); id != "" {
		t.Fatalf("pane %s holds key focus under the agent switcher", id)
	}
	h.keys(press("J", key.ModCtrl), press(key.NameTab, key.ModCtrl))
	if got := h.typed(); got != "a" {
		t.Fatalf("agent switcher leaked %q to the pane", got[1:])
	}
}

func up(n key.Name, m key.Modifiers) key.Event {
	return key.Event{Name: n, Modifiers: m, State: key.Release}
}

// focus moves Gio's key focus to tag, as a click on it does.
func (h *routerUI) focus(tag any) {
	h.r.Source().Execute(key.FocusCmd{Tag: tag})
	h.frame()
}

// TestModalEscapeAfterClick: Escape closes a dialog after a click moved
// focus onto one of its buttons or checkboxes.
func TestModalEscapeAfterClick(t *testing.T) {
	h := newRouterUI(t)
	m := &h.u.modal
	for _, tag := range []any{&m.check, &m.cancel, &m.ok} {
		m.open(modalClipboard, "")
		m.clip = clipAsk{host: "box", text: "x"}
		h.frame()
		h.focus(tag)
		if !h.r.Source().Focused(tag) {
			t.Fatalf("%p did not take focus", tag)
		}
		h.keys(press(key.NameEscape, 0), up(key.NameEscape, 0))
		if m.kind != modalNone {
			t.Fatalf("Escape with %T focused left the dialog open", tag)
		}
	}
}

// TestDestructiveModalOpensOnCancel: a dialog whose OK can't be undone
// opens with Cancel focused, so a stray Enter cancels it. Tab reaches
// OK, where Enter confirms; Tab and Shift+Tab stay inside the dialog.
func TestDestructiveModalOpensOnCancel(t *testing.T) {
	h := newRouterUI(t)
	m := &h.u.modal
	ws := h.u.nav.workspace
	deleted := func() int { return len(sentOf[proto.DeleteWorkspace](h.b)) }

	m.open(modalDelete, ws)
	h.frame()
	h.frame()
	if !h.r.Source().Focused(&m.cancel) {
		t.Fatal("the delete dialog did not open on Cancel")
	}
	h.keys(press(key.NameReturn, 0), up(key.NameReturn, 0))
	h.frame()
	if m.kind != modalNone || deleted() != 0 {
		t.Fatalf("Enter on open: dialog %v, %d deletes; want closed, none", m.kind, deleted())
	}

	m.open(modalDelete, ws)
	h.frame()
	h.frame()
	h.keys(press(key.NameTab, 0))
	if !h.r.Source().Focused(&m.ok) {
		t.Fatal("Tab from Cancel did not reach Delete")
	}
	h.keys(press(key.NameTab, key.ModShift))
	if !h.r.Source().Focused(&m.cancel) {
		t.Fatal("Shift+Tab from Delete did not go back to Cancel")
	}
	h.keys(press(key.NameTab, key.ModShift))
	if !h.r.Source().Focused(&m.ok) {
		t.Fatal("Shift+Tab from Cancel did not wrap to Delete")
	}
	h.keys(press(key.NameReturn, 0), up(key.NameReturn, 0))
	h.frame()
	if deleted() != 1 || m.kind != modalNone {
		t.Fatalf("Enter on Delete: %d deletes, dialog %v", deleted(), m.kind)
	}
	if got := h.typed(); got != "" {
		t.Fatalf("the pane got %q from the dialog's keys", got)
	}

	for _, k := range []modalKind{modalClose, modalPinned, modalDiscard, modalUndoTurn, modalRestart, modalPaste} {
		if !k.destructive() {
			t.Errorf("modal %d should open on Cancel", k)
		}
	}
}

// TestCleanupCloses: the clean-up dialog's Close button closes it.
func TestCleanupCloses(t *testing.T) {
	h := newRouterUI(t)
	m := &h.u.modal
	m.open(modalCleanup, "")
	st := h.b.State()
	m.kind = modalCleanup
	h.u.confirmModal(&st)
	if m.kind != modalNone {
		t.Fatal("Close left the clean-up dialog open")
	}
}

// TestTaskKeysAfterClick: in the New task dialog, Escape closes and
// Ctrl+Enter starts the task after a click focused one of its buttons.
func TestTaskKeysAfterClick(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, exeName("claude")), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	h := newRouterUI(t)
	open := func() {
		st := h.b.State()
		h.u.runAction(&st, config.Action{Name: "new_task", Group: "Agents"})
		h.frame()
		h.frame()
		if h.u.modal.kind != modalTask {
			t.Fatal("the New task dialog did not open")
		}
		h.focus(&h.u.task.schedule)
		if !h.r.Source().Focused(&h.u.task.schedule) {
			t.Fatal("the Schedule checkbox did not take focus")
		}
	}
	open()
	h.keys(press(key.NameEscape, 0), up(key.NameEscape, 0))
	if h.u.modal.kind != modalNone {
		t.Fatal("Escape on a focused checkbox left the dialog open")
	}
	open()
	h.u.task.prompt.SetText("Fix the login redirect")
	h.keys(press(key.NameReturn, key.ModShortcut), up(key.NameReturn, key.ModShortcut))
	h.frame()
	if got := sentOf[proto.NewTask](h.b); len(got) != 1 || h.u.modal.kind != modalNone {
		t.Fatalf("Ctrl+Enter on a focused checkbox: %d tasks, dialog %v", len(got), h.u.modal.kind)
	}
}
