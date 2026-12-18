package app

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	gl "gioui.org/layout"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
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
	return newRouterUIOn(t, b, b)
}

// newRouterUIOn is newRouterUI on backend ab, which wraps fake.
func newRouterUIOn(t *testing.T, ab Backend, fake *FakeBackend) *routerUI {
	h := &routerUI{t: t, b: fake, u: &ui{b: ab, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: aide}}}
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

// TestOfflineHoldsKeys: while the connection is down its dialog holds
// the keys. No shortcut runs behind it and no pane gets typing; Enter
// tries again, and Copy puts a login command on the clipboard.
func TestOfflineHoldsKeys(t *testing.T) {
	b := &linked{FakeBackend: NewFakeBackend(), link: Link{Epoch: 1}}
	h := newRouterUIOn(t, b, b.FakeBackend)
	b.link = Link{Epoch: 1, State: LinkDown, Note: "ssh: waiting on a login. Run in a shell:",
		Login: &sidebar.Login{Reason: "ssh: waiting on a login", Command: "pitwall host login box"}}
	h.frame()
	h.frame()
	if id := h.paneFocus(); id != "" {
		t.Fatalf("pane %s holds key focus behind the disconnected dialog", id)
	}
	h.keys(press(tabPrefix, key.ModCtrl), up(tabPrefix, key.ModCtrl), press("L", 0), press("A", 0))
	if h.u.nav.tabMode || h.u.nav.workspace != "w1" {
		t.Fatalf("a shortcut ran behind the dialog: tab mode %v, at %s", h.u.nav.tabMode, h.u.nav.workspace)
	}
	if got := h.typed(); got != "" {
		t.Fatalf("the pane got %q behind the dialog", got)
	}
	h.keys(press(key.NameReturn, 0), up(key.NameReturn, 0))
	if b.reconnects != 1 {
		t.Fatalf("Enter: %d reconnects, want 1", b.reconnects)
	}
	h.u.linkCopy.Click()
	h.frame()
	if _, got, ok := h.r.WriteClipboard(); !ok || string(got) != "pitwall host login box" {
		t.Fatalf("Copy wrote %q (%v)", got, ok)
	}
}

// TestFormEscapeAfterClick: a click on a form's option focuses its card,
// where Escape still cancels the form.
func TestFormEscapeAfterClick(t *testing.T) {
	h := newRouterUI(t)
	h.b.AddForm(model.Form{ID: "f", WorkspaceID: h.u.nav.workspace, PaneID: h.u.nav.focused(), Spec: askForm, Waits: true})
	h.frame()
	h.frame()
	fu := h.u.forms["f"]
	h.focus(&fu.card)
	if !h.r.Source().Focused(&fu.card) {
		t.Fatal("the form's card did not keep focus")
	}
	h.keys(press(key.NameEscape, 0))
	if got := sentOf[proto.FormAnswer](h.b); len(got) != 1 || !got[0].Cancel {
		t.Fatalf("Escape on the card sent %+v", got)
	}
}

// failing is the fake whose Send fails with err.
type failing struct {
	*FakeBackend
	err error
}

func (f *failing) Send(any) error { return f.err }

// TestSendErrorsShow: an action the daemon or a host fails shows why,
// not only the refusals; background traffic such as a resize does not,
// and neither does anything while the disconnected dialog explains.
func TestSendErrorsShow(t *testing.T) {
	u := &ui{b: &failing{FakeBackend: NewFakeBackend(), err: errors.New("host box: not connected")}, th: theme.Dark()}
	u.send(proto.Resize{Pane: "a", Cols: 80, Rows: 24})
	if u.sends.err != "" {
		t.Fatalf("a resize showed %q", u.sends.err)
	}
	u.send(proto.RenameWorkspace{WorkspaceID: "w1", Name: "x"})
	if u.sends.err != "host box: not connected" {
		t.Fatalf("a failed rename showed %q", u.sends.err)
	}
	u.sends.err = ""
	u.send(proto.MonitorWatch{WorkspaceID: "w1"})
	if u.sends.err != "" {
		t.Fatalf("a monitor watch, background traffic, showed %q", u.sends.err)
	}
	// A connection that just went: the disconnected dialog says so, and a
	// notice would outlive the reconnect.
	u.b.(*failing).err = ConnLost{Err: errors.New("write unix: broken pipe")}
	u.send(proto.RenameWorkspace{WorkspaceID: "w1", Name: "x"})
	if u.sends.err != "" {
		t.Fatalf("a lost connection showed %q", u.sends.err)
	}
	u.sends.err, u.offline = "", true
	u.send(proto.RenameWorkspace{WorkspaceID: "w1", Name: "x"})
	if u.sends.err != "" {
		t.Fatalf("offline, a failed rename showed %q", u.sends.err)
	}
}

// TestOfflineFits: a narrow pane on a host that went away still says so,
// in fewer words, and keeps its Retry button.
func TestOfflineFits(t *testing.T) {
	width := func(n int) func(string, bool) bool {
		return func(text string, icon bool) bool {
			w := len(text)
			if icon {
				w += 2
			}
			return w <= n
		}
	}
	for _, tc := range []struct {
		room int
		text string
		icon bool
		ok   bool
	}{
		{100, "Typing is off until box reconnects.", true, true},
		{20, "box is offline.", true, true},
		{9, "Offline", true, true},
		{7, "Offline", false, true},
		{6, "", false, true},
	} {
		text, icon := fitOffline("box", width(tc.room))
		if text != tc.text || icon != tc.icon {
			t.Errorf("room %d: %q icon %v, want %q icon %v", tc.room, text, icon, tc.text, tc.icon)
		}
	}
}

// TestOfflineOverOverlay: a link that drops while an overlay is open
// leaves key focus on the disconnected dialog frame after frame, instead
// of the overlay and the dialog taking it in turn, and Enter retries.
func TestOfflineOverOverlay(t *testing.T) {
	for name, open := range map[string]func(u *ui){
		"session switcher": func(u *ui) { st := u.b.State(); u.sw.openAt(&st, u.nav.session, "pick", time.Now()) },
		"palette":          func(u *ui) { u.pal.open, u.pal.openedAt = true, time.Now() },
		"tab mode":         func(u *ui) { u.nav.tabMode = true },
	} {
		t.Run(name, func(t *testing.T) {
			b := &linked{FakeBackend: NewFakeBackend(), link: Link{Epoch: 1}}
			h := newRouterUIOn(t, b, b.FakeBackend)
			open(h.u)
			h.frame()
			b.link = Link{Epoch: 1, State: LinkDown, Note: "connection lost"}
			for i := range 5 {
				h.frame()
				if i > 0 && !h.r.Source().Focused(&h.u.linkBackdrop) {
					t.Fatalf("frame %d: the disconnected dialog lost key focus", i)
				}
			}
			h.keys(press(key.NameReturn, 0), up(key.NameReturn, 0))
			if b.reconnects != 1 {
				t.Fatalf("Enter: %d reconnects, want 1", b.reconnects)
			}
		})
	}
}

// TestTerminalTextZoom: in a terminal pane Ctrl+- stays the program's
// (C-_, undo in shells and emacs). The text size actions, run from the
// palette, step [font] mono_size instead, and reset puts it back.
func TestTerminalTextZoom(t *testing.T) {
	h := newRouterUI(t)
	h.u.nav.keys = conventional
	h.u.cfg.Path = filepath.Join(t.TempDir(), "config.toml")
	// The saves run on the writer goroutine: wait for them before
	// TempDir's cleanup, or Windows refuses the rename and the removal.
	t.Cleanup(h.u.cfgWrite.flush)
	h.frame()
	start := h.u.th.MonoSize
	h.keys(press("-", key.ModCtrl))
	if got := h.typed(); got != "\x1f" || h.u.th.MonoSize != start {
		t.Fatalf("Ctrl+- in a shell: the pane got %q, terminal text %v", got, h.u.th.MonoSize)
	}
	run := func(action string) {
		st := h.b.State()
		h.u.runAction(&st, config.Action{Name: action})
		h.frame()
	}
	run("chat_text_bigger")
	if got := h.u.th.MonoSize; got != start+1 {
		t.Fatalf("bigger: terminal text %v, want %v", got, start+1)
	}
	h.u.cfgWrite.flush()
	if b, err := os.ReadFile(h.u.cfg.Path); err != nil || !strings.Contains(string(b), "mono_size") {
		t.Fatalf("bigger saved %q, %v", b, err)
	}
	run("chat_text_smaller")
	run("chat_text_smaller")
	if got := h.u.th.MonoSize; got != start-1 {
		t.Fatalf("smaller twice: terminal text %v, want %v", got, start-1)
	}
	run("chat_text_reset")
	if got := h.u.th.MonoSize; got != config.DefaultMonoSize {
		t.Fatalf("reset: terminal text %v, want the default", got)
	}
}

// TestDividerDoubleClickEqualizes: a double click on a split's divider
// gives its panes equal shares; a single click changes nothing.
func TestDividerDoubleClickEqualizes(t *testing.T) {
	h := newRouterUI(t)
	a := h.u.panes["a"]
	if a == nil {
		t.Fatal("pane a not drawn")
	}
	at := f32.Pt(float32(a.rect.Max.X)+1, float32(a.rect.Min.Y+a.rect.Dy()/2))
	click := func() {
		h.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
		h.frame()
	}
	layouts := func() []proto.SetLayout { return sentOf[proto.SetLayout](h.b) }
	click()
	if got := layouts(); len(got) != 0 {
		t.Fatalf("a single click sent %+v", got)
	}
	click()
	got := layouts()
	if len(got) != 1 || len(got[0].Layout.Ratios) != 2 || got[0].Layout.Ratios[0] != 0.5 || got[0].Layout.Ratios[1] != 0.5 {
		t.Fatalf("double click sent %+v", got)
	}
}

// TestStateNoticeBelowStale: with the restart pill at the top of the
// panes, the state notice goes below it instead of over it.
func TestStateNoticeBelowStale(t *testing.T) {
	b := &linked{FakeBackend: NewFakeBackend(), link: Link{Epoch: 1, Build: "v99.0.0"}}
	u := &ui{b: b, th: theme.Dark()}
	oldV, oldR := Version, Relaunch
	Version, Relaunch = "v0.1.0", func(string, string) error { return nil }
	t.Cleanup(func() { Version, Relaunch = oldV, oldR })
	var r input.Router
	var ops op.Ops
	gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: gl.Exact(image.Pt(1000, 600)), Now: time.Now()}
	st := b.State()
	bottom := u.drawStaleNotice(gtx, &st)
	if bottom <= 0 {
		t.Fatal("the restart pill did not draw")
	}
	u.drawStateNotice(gtx, "Your saved tabs could not be read.", bottom)
	r.Frame(&ops)
	// Press the notice's close button where it sits below the pill: 8dp
	// under it, then 10dp into the box.
	for _, k := range []pointer.Kind{pointer.Press, pointer.Release} {
		r.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt((1000-640)/2+640-14-8, float32(bottom+8+10+8))})
	}
	ops.Reset()
	u.drawStaleNotice(gtx, &st)
	u.drawStateNotice(gtx, "Your saved tabs could not be read.", bottom)
	if u.dismissed == "" {
		t.Fatal("the close button is not below the restart pill")
	}
}

// TestRingReducedMotion: with reduce_motion on the attention ring shows
// steady from the start, without its arrival pulse.
func TestRingReducedMotion(t *testing.T) {
	if ringWidth(ringPulse/2) <= 2 {
		t.Fatal("the ring does not pulse with motion on")
	}
	anim.SetReduced(true)
	t.Cleanup(func() { anim.SetReduced(false) })
	if got := ringWidth(ringPulse / 2); got != 2 {
		t.Fatalf("ring width mid-pulse with reduce_motion: %v, want 2", got)
	}
}

// TestZoomChipUnzooms: a click on a fullscreen pane's "fullscreen" chip
// gives the other panes back.
func TestZoomChipUnzooms(t *testing.T) {
	h := newRouterUI(t)
	h.u.nav.zoom = h.u.nav.focused()
	h.frame()
	h.frame()
	ar := h.u.nav.area
	at := f32.Pt(float32(h.u.contentOrigin.X+ar.X+ar.W-8-4), float32(h.u.contentOrigin.Y+ar.Y+6+4))
	h.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
	h.frame()
	h.frame()
	if h.u.nav.zoom != "" {
		t.Fatal("a click on the fullscreen chip left the pane fullscreen")
	}
}

// TestAgentSwitcherArrowsAndClicks: Up and Down move the agent switcher's
// highlight as Shift+Tab and Tab do, and a click on a row goes to it.
func TestAgentSwitcherArrowsAndClicks(t *testing.T) {
	h := newRouterUI(t)
	ids := []string{"w1", "w1b", "w1c"}
	h.u.nav.agents = agentSwitcher{ids: ids, mods: key.ModCtrl, openedAt: time.Now().Add(-time.Second)}
	h.keys(press(key.NameDownArrow, key.ModCtrl))
	if h.u.nav.agents.sel != 1 {
		t.Fatalf("Down: highlight %d, want 1", h.u.nav.agents.sel)
	}
	h.keys(press(key.NameUpArrow, key.ModCtrl), press(key.NameUpArrow, key.ModCtrl))
	if h.u.nav.agents.sel != 2 {
		t.Fatalf("Up twice from 1: highlight %d, want 2 (wrapped)", h.u.nav.agents.sel)
	}
	h.frame()
	if len(h.u.agentDraw.rows) < 3 {
		t.Fatalf("%d clickable rows, want 3", len(h.u.agentDraw.rows))
	}
	h.u.agentDraw.rows[1].Click()
	h.frame()
	h.frame()
	if h.u.nav.agents.isOpen() || h.u.nav.workspace != "w1b" {
		t.Fatalf("click on row 1: open %v, at %s; want closed at w1b", h.u.nav.agents.isOpen(), h.u.nav.workspace)
	}
}

// TestAddFolderMatchClick: a click on a folder the Add folder dialog
// lists completes the path to it and lists its own folders.
func TestAddFolderMatchClick(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"alpha", "beta", filepath.Join("beta", "inner")} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h := newRouterUI(t)
	m := &h.u.modal
	m.open(modalAddProject, "")
	in := dir + string(filepath.Separator)
	m.path.SetText(in)
	m.matches = dirMatches(in)
	h.frame()
	if len(m.matches) != 2 {
		t.Fatalf("matches %v", m.matches)
	}
	m.matchBtn[1].Click()
	h.frame()
	if got, want := m.path.Text(), in+"beta/"; got != want {
		t.Fatalf("path %q, want %q", got, want)
	}
	if len(m.matches) != 1 || m.matches[0] != "inner" {
		t.Fatalf("matches after the click: %v", m.matches)
	}
}

// TestTabSwitcherClick: a click on a row of the pinned tab switcher goes
// to that tab and closes the switcher.
func TestTabSwitcherClick(t *testing.T) {
	h := newRouterUI(t)
	st := h.b.State()
	ws := h.u.nav.visible(&st)
	if len(ws) < 2 {
		t.Fatalf("%d tabs", len(ws))
	}
	h.u.nav.pinned = true
	h.frame()
	if len(h.u.tabRows) < len(ws) {
		t.Fatalf("%d clickable rows, want %d", len(h.u.tabRows), len(ws))
	}
	h.u.tabRows[1].Click()
	h.frame()
	h.frame()
	if h.u.nav.workspace != ws[1].ID || h.u.nav.switcherVisible() {
		t.Fatalf("at %s, switcher shown %v; want %s and closed", h.u.nav.workspace, h.u.nav.switcherVisible(), ws[1].ID)
	}
}

// TestFollowScroll: the switcher's list scrolls just enough to show the
// current row, and never past its ends.
func TestFollowScroll(t *testing.T) {
	for _, c := range []struct{ scroll, top, bot, view, total, want int }{
		{0, 10, 40, 100, 300, 0},    // in view
		{0, 150, 180, 100, 300, 80}, // below: its bottom at the view's
		{120, 50, 80, 100, 300, 50}, // above: its top at the view's
		{500, 10, 40, 100, 300, 10}, // past the end, then above
		{-5, 10, 40, 100, 300, 0},   // never negative
		{40, 10, 40, 100, 80, 0},    // all fits
	} {
		if got := followScroll(c.scroll, c.top, c.bot, c.view, c.total); got != c.want {
			t.Errorf("followScroll(%d, %d, %d, %d, %d) = %d, want %d", c.scroll, c.top, c.bot, c.view, c.total, got, c.want)
		}
	}
}

// TestWorktreeTabCompletes: in the New worktree dialog Tab on the branch
// field completes as far as every match agrees, and Shift+Tab goes back
// to the name field.
func TestWorktreeTabCompletes(t *testing.T) {
	h := newRouterUI(t)
	st := h.b.State()
	h.u.openNewWorktree(&st, "g2")
	h.u.setKind(model.FromRemote)
	f := &h.u.modal.wt
	for _, c := range []struct{ in, want string }{
		{"origin/f", "origin/feat/"},         // the matches' common start
		{"saved", "origin/feat/saved-carts"}, // the one match
	} {
		f.ref.SetText(c.in)
		h.frame()
		h.focus(&f.ref)
		h.keys(press(key.NameTab, 0))
		if got := f.ref.Text(); got != c.want {
			t.Fatalf("Tab after %q gave %q, want %q", c.in, got, c.want)
		}
	}
	h.keys(press(key.NameTab, key.ModShift))
	if !h.r.Source().Focused(&h.u.modal.ok) {
		t.Fatal("Shift+Tab on the branch field with no name field: the last button is not focused")
	}
	h.u.setKind(model.FromNew)
	h.frame()
	h.focus(&f.ref)
	h.keys(press(key.NameTab, key.ModShift))
	if !h.r.Source().Focused(&f.name) {
		t.Fatal("Shift+Tab on the base field left the name field unfocused")
	}
}

func TestCommonPrefix(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"origin/feat/a"}, "origin/feat/a"},
		{[]string{"origin/feat/a", "origin/feat/b"}, "origin/feat/"},
		{[]string{"Feat/x", "feat/y"}, "Feat/"}, // case ignored, the first one's case kept
		{[]string{"aé1", "aé2"}, "aé"},
	} {
		if got := commonPrefix(c.in); got != c.want {
			t.Errorf("commonPrefix(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestPaletteOwnKey: Search all sessions and Peek at tab each close on
// their own key, and the palette header shows that key.
func TestPaletteOwnKey(t *testing.T) {
	for _, c := range []struct {
		action string
		open   func(p *palette)
	}{
		{"search_all", func(p *palette) { p.search = true }},
		{"peek_tab", func(p *palette) { p.tabs, p.peek = true, true }},
		{"tab_search", func(p *palette) { p.tabs = true }},
		{"insert_path", func(p *palette) { p.files = true }},
		{"command_palette", func(p *palette) {}},
	} {
		var p palette
		c.open(&p)
		if got := p.own(); got != c.action {
			t.Errorf("own() = %q, want %q", got, c.action)
		}
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[keys]\npreset = \"aide\"\nsearch_all = \"F7\"\npeek_tab = \"F8\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, probs := config.LoadFile(cfgPath)
	if len(probs) != 0 {
		t.Fatalf("config problems: %v", probs)
	}
	h := newRouterUI(t)
	h.u.nav.keys = loaded.Keys
	st := h.b.State()
	h.u.pal.open, h.u.pal.search = true, true
	h.u.searchAllKey(&st, press("F7", 0))
	if h.u.pal.open {
		t.Error("search_all's key left Search all sessions open")
	}
	h.u.pal = palette{open: true, tabs: true, peek: true}
	h.u.tabSearchKey(&st, press("F8", 0))
	if h.u.pal.open {
		t.Error("peek_tab's key left Peek at tab open")
	}
}

// TestSessionSwitcherWheel: the mouse wheel scrolls a session list too
// long for the switcher, and the command palette's, with the pointer over
// a row.
func TestSessionSwitcherWheel(t *testing.T) {
	h := newRouterUI(t)
	h.b.mu.Lock()
	for i := range 30 {
		h.b.st.Sessions = append(h.b.st.Sessions, model.Session{ID: "many" + strconv.Itoa(i), Name: "many-" + strconv.Itoa(i)})
	}
	h.b.mu.Unlock()
	st := h.b.State()
	h.u.sw.openAt(&st, h.u.nav.session, "pick", time.Now().Add(-time.Second))
	h.frame()
	h.frame()
	h.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(640, 400), Scroll: f32.Pt(0, 120)})
	h.frame()
	if h.u.sw.list.scroll <= 0 {
		t.Fatal("the wheel did not scroll the session list")
	}
	h.u.sw.close()
	// The command palette's list, over its rows.
	h.u.pal.open, h.u.pal.openedAt = true, time.Now().Add(-time.Second)
	h.frame()
	h.frame()
	h.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(640, 400), Scroll: f32.Pt(0, 120)})
	h.frame()
	if h.u.pal.list.scroll <= 0 {
		t.Fatal("the wheel did not scroll the command palette over its rows")
	}
}

// TestCardScrolls: a dialog body taller than the window keeps its full
// height and scrolls inside the card with the wheel, so its last button
// can be reached; before, Flex squeezed the last rows to nothing.
func TestCardScrolls(t *testing.T) {
	u := &ui{th: theme.Dark()}
	var r input.Router
	var ops op.Ops
	var btn widget.Clickable
	tag := new(int)
	gotH, clicked := 0, false
	frame := func() {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(800, 400)), Now: time.Now()}
		u.cardW(gtx, tag, 448, time.Time{}, func(gtx gl.Context) gl.Dimensions {
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
				gl.Rigid(gl.Spacer{Height: 900}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					gtx.Constraints = gl.Exact(image.Pt(100, 40))
					clicked = clicked || btn.Clicked(gtx)
					d := btn.Layout(gtx, func(gtx gl.Context) gl.Dimensions { return gl.Dimensions{Size: gtx.Constraints.Max} })
					gotH = d.Size.Y
					return d
				}))
		})
		r.Frame(&ops)
	}
	frame()
	if gotH != 40 {
		t.Fatalf("the last row got %dpx, want 40", gotH)
	}
	// The card fills the window less its margins; scroll to the end.
	r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(400, 200), Scroll: f32.Pt(0, 2000)})
	frame()
	at := f32.Pt(176+24+50, 400-16-24-20) // the card's left plus its pad, 20px above its bottom pad
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
	frame()
	frame()
	if !clicked {
		t.Fatal("the last button could not be clicked after scrolling to the end")
	}
}

// TestRowsFollowTextSize: the palette's rows grow with the text size, so
// larger text keeps fitting them.
func TestRowsFollowTextSize(t *testing.T) {
	th := theme.Dark()
	gtx := gl.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	if got := textDp(gtx, th, 34); got != 34 {
		t.Fatalf("textDp(34) at the default text size = %d", got)
	}
	big := *th
	big.TextSize = th.TextSize * 2
	if got := textDp(gtx, &big, 34); got != 68 {
		t.Fatalf("textDp(34) at twice the text size = %d, want 68", got)
	}
	anim.SetReduced(true)
	t.Cleanup(func() { anim.SetReduced(false) })
	height := func(th *theme.Theme) int {
		h := newRouterUI(t)
		h.u.th = th
		h.u.pal.open, h.u.pal.openedAt = true, time.Now().Add(-time.Second)
		h.u.pal.query = "zoom" // a few rows, so the card is not at its cap
		h.frame()
		h.frame()
		return int(h.u.pal.height.Get(gl.Context{Now: time.Now()}))
	}
	// The field and each row grow 34px; the title alone grew about 20.
	if small, large := height(th), height(&big); large-small < 60 {
		t.Fatalf("palette height %d at the default text size, %d at twice it", small, large)
	}
}
