package app

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestSidebarResolveChain checks the precedence chain: tab's own setting,
// worker's parent chain, folder's setting, then window's setting.
func TestSidebarResolveChain(t *testing.T) {
	st := model.State{
		Projects: []model.Project{
			{ID: "f-open", Name: "fleet"},
			{ID: "f-closed", Name: "docs"},
			{ID: "f-none", Name: "misc"},
			{ID: "remote-g", Name: "remote-docs"},
		},
		Workspaces: []model.Workspace{
			{ID: "loose", SessionID: "s1"},
			{ID: "in-open", SessionID: "s1", ProjectID: "f-open"},
			{ID: "in-closed", SessionID: "s1", ProjectID: "f-closed"},
			{ID: "in-none", SessionID: "s1", ProjectID: "f-none"},
			{ID: "orch", SessionID: "s1", ProjectID: "f-open"},
			{ID: "w1", SessionID: "s1", ProjectID: "f-open", Parent: "orch"},
			{ID: "w2", SessionID: "s1", ProjectID: "f-open", Parent: "w1"},
			{ID: "moved", SessionID: "s1", ProjectID: "f-closed", Parent: "orch"},
			{ID: "remote-w", SessionID: "s1", ProjectID: "remote-g", Parent: "orch", RemoteParent: true},
		},
	}
	n := nav{
		sidebarHidden: true, // window default: closed
		sidebarFolders: map[string]string{
			"f-open":   sidebar.SidebarOpen,
			"f-closed": sidebar.SidebarClosed,
			"remote-g": sidebar.SidebarClosed,
		},
		sidebarTabs: map[string]string{
			"in-closed": sidebar.SidebarOpen,
			"orch":      sidebar.SidebarClosed,
		},
	}

	check := func(id string, wantHidden bool, wantSrc sidebarSource) {
		t.Helper()
		got, src := n.resolveSidebar(&st, id)
		if got != wantHidden || src != wantSrc {
			t.Fatalf("resolve(%s) = (%v, %d), want (%v, %d)", id, got, src, wantHidden, wantSrc)
		}
	}

	// Window default when nothing overrides.
	check("loose", true, sidebarFromWindow)
	check("in-none", true, sidebarFromWindow)
	// Folder wins over window.
	check("in-open", false, sidebarFromFolder)
	// Tab's own wins over folder and window.
	check("in-closed", false, sidebarFromTab)
	check("orch", true, sidebarFromTab)
	// Worker and grandchild inherit up the parent chain over folder.
	check("w1", true, sidebarFromParent)
	check("w2", true, sidebarFromParent)
	// RemoteParent worker inherits from parent across groups.
	check("remote-w", true, sidebarFromParent)
	// Worker moved to another group stops at group boundary and uses new folder.
	check("moved", true, sidebarFromFolder)

	// Intermediate parent override wins over grandparent.
	n.sidebarTabs["w1"] = sidebar.SidebarOpen
	check("w2", false, sidebarFromParent)
	// Grandchild's own override wins over parent.
	n.sidebarTabs["w2"] = sidebar.SidebarClosed
	check("w2", true, sidebarFromTab)
	// Clearing parent & root lets worker fall through to its own folder.
	delete(n.sidebarTabs, "orch")
	delete(n.sidebarTabs, "w1")
	delete(n.sidebarTabs, "w2")
	check("w2", false, sidebarFromFolder)
	// RemoteParent worker with no tab or parent setting uses its own folder (remote-g: closed),
	// not its parent's folder (f-open: open).
	check("remote-w", true, sidebarFromFolder)
}

// TestToggleSidebarDecider verifies toggle_sidebar flips the setting that
// decides the current tab: its own when set, a new tab override when a parent
// or folder decides, else the window's setting.
func TestToggleSidebarDecider(t *testing.T) {
	st := model.State{
		Projects: []model.Project{{ID: "f1", Name: "fleet"}},
		Workspaces: []model.Workspace{
			{ID: "loose", SessionID: "s1"},
			{ID: "tab", SessionID: "s1", ProjectID: "f1"},
			{ID: "worker", SessionID: "s1", ProjectID: "f1", Parent: "tab"},
		},
	}

	// 1. Window decides: flips window setting, leaves tab/folder maps empty.
	n := nav{workspace: "loose"}
	n.toggleSidebar(&st)
	if !n.sidebarHidden || len(n.sidebarTabs) != 0 || len(n.sidebarFolders) != 0 {
		t.Fatalf("window toggle: hidden=%v tabs=%v folders=%v", n.sidebarHidden, n.sidebarTabs, n.sidebarFolders)
	}
	n.toggleSidebar(&st)
	if n.sidebarHidden {
		t.Fatal("second window toggle did not restore open")
	}

	// 2. Folder decides (folder closed, window open): tab gets its own ("open");
	// folder and window stay unchanged. Second toggle flips tab to "closed".
	n.sidebarFolders = map[string]string{"f1": sidebar.SidebarClosed}
	n.workspace = "tab"
	n.toggleSidebar(&st)
	if n.sidebarHidden || n.sidebarFolders["f1"] != sidebar.SidebarClosed || n.sidebarTabs["tab"] != sidebar.SidebarOpen {
		t.Fatalf("folder-decided toggle: hidden=%v folders=%v tabs=%v", n.sidebarHidden, n.sidebarFolders, n.sidebarTabs)
	}
	n.toggleSidebar(&st)
	if n.sidebarTabs["tab"] != sidebar.SidebarClosed || n.sidebarFolders["f1"] != sidebar.SidebarClosed {
		t.Fatalf("tab-decided toggle: tabs=%v folders=%v", n.sidebarTabs, n.sidebarFolders)
	}

	// 3. Parent decides (parent "tab" is closed, worker unset): toggling on
	// worker gives worker its own "open", leaving parent "closed".
	n.workspace = "worker"
	n.toggleSidebar(&st)
	if n.sidebarTabs["worker"] != sidebar.SidebarOpen || n.sidebarTabs["tab"] != sidebar.SidebarClosed {
		t.Fatalf("parent-decided toggle: tabs=%v", n.sidebarTabs)
	}
}

// TestSidebarTabSwitchSlideResizeAndNoFlicker checks that:
// - switching between tabs with the same resolved state triggers no slide (no flicker),
// - switching between open and closed slides and resizes panes once,
// - tab switches never save to gui.json or mutate the window setting.
func TestSidebarTabSwitchSlideResizeAndNoFlicker(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	now := time.Unix(1e9, 0)
	b := NewFakeBackend()
	u := &ui{
		b:      b,
		th:     theme.Dark(),
		panes:  map[string]*paneUI{},
		nav:    nav{keys: conventional},
		report: func([]string) {}, // enable gui.json persistence path
	}
	var r input.Router
	var ops op.Ops
	frame := func(dt time.Duration) {
		now = now.Add(dt)
		ops.Reset()
		gtx := gl.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1280, 800)),
			Now:         now,
		}
		u.layout(gtx)
		r.Frame(&ops)
	}

	// w1 and w4 open (w4 via folder g1); w1b and w1c closed.
	u.nav.sidebarTabs = map[string]string{
		"w1b": sidebar.SidebarClosed,
		"w1c": sidebar.SidebarClosed,
	}
	u.nav.sidebarFolders = map[string]string{
		"g1": sidebar.SidebarOpen,
	}
	frame(0)
	if u.sidebarShown || !u.slideAt.IsZero() {
		t.Fatalf("initial open tab: shown-hidden=%v slideAt=%v", u.sidebarShown, u.slideAt)
	}

	// Switch w1 (open) -> w4 (open via folder g1):
	// same resolved state -> slideAt must stay zero (no flicker).
	st := b.State()
	u.nav.selectWorkspace(&st, "w4", "")
	frame(16 * time.Millisecond)
	if u.sidebarShown || !u.slideAt.IsZero() {
		t.Fatalf("open -> open switch moved sidebar: shown-hidden=%v slideAt=%v", u.sidebarShown, u.slideAt)
	}

	// Switch w4 (open) -> w1b (closed): slides closed, resizes pane once across the whole 200ms slide,
	// and does NOT write gui.json or flip window setting.
	b.Sent() // drain previous sends
	u.nav.selectWorkspace(&st, "w1b", "")
	frame(16 * time.Millisecond)
	slideStart := u.slideAt
	if !u.sidebarShown || slideStart.IsZero() {
		t.Fatalf("open -> closed switch did not start slide: shown-hidden=%v slideAt=%v", u.sidebarShown, slideStart)
	}
	if u.nav.sidebarHidden || u.gui.SidebarHidden {
		t.Fatalf("tab switch mutated window setting: nav=%v gui=%v", u.nav.sidebarHidden, u.gui.SidebarHidden)
	}
	if _, err := os.Stat(guiStatePath()); err == nil {
		t.Fatal("tab switch wrote gui.json")
	}
	// Run 15 frames over 240ms (past the 200ms slide) and count Resize messages for w1b's pane ("i").
	for range 15 {
		frame(16 * time.Millisecond)
	}
	resizesForW1b := 0
	for _, m := range b.Sent() {
		if rz, ok := m.(proto.Resize); ok && rz.Pane == "i" {
			resizesForW1b++
		}
	}
	if resizesForW1b != 1 {
		t.Fatalf("pane i resized %d times during slide, want 1", resizesForW1b)
	}

	// Switch w1b (closed) -> w1c (closed): same resolved state -> slideAt must not change.
	u.nav.selectWorkspace(&st, "w1c", "")
	frame(16 * time.Millisecond)
	if !u.sidebarShown || u.slideAt != slideStart {
		t.Fatalf("closed -> closed switch restarted slide: shown-hidden=%v slideAt=%v want %v", u.sidebarShown, u.slideAt, slideStart)
	}
}

// TestPaletteSidebarChoicesWhenClosed checks the three command palette choices
// work on the current tab even when the sidebar is closed, and mark the current choice.
func TestPaletteSidebarChoicesWhenClosed(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	u, keys := keyWindow(t, conventional)
	u.report = func([]string) {}
	cs := key.ModCtrl | key.ModShift
	typed := func(s string) []key.Event {
		var out []key.Event
		for _, r := range strings.ToUpper(s) {
			n := key.Name(r)
			if r == ' ' {
				n = key.NameSpace
			}
			out = append(out, press(n, 0))
		}
		return out
	}

	// Close window sidebar first.
	keys(press("B", cs))
	if !u.sidebarShown || !u.nav.sidebarHidden {
		t.Fatalf("after Ctrl+Shift+B: shown-hidden=%v window=%v", u.sidebarShown, u.nav.sidebarHidden)
	}
	if !u.sidebarActionCurrent("sidebar_tab_window") {
		t.Fatal("unset tab did not mark sidebar_tab_window as current")
	}

	// Run "sidebar open" from palette while sidebar is closed.
	keys(press("P", cs))
	keys(typed("sidebar open")...)
	keys(press(key.NameReturn, 0))
	if u.sidebarShown || u.nav.sidebarTabs[u.nav.workspace] != sidebar.SidebarOpen || !u.nav.sidebarHidden {
		t.Fatalf("palette sidebar open: shown-hidden=%v tab=%q window=%v", u.sidebarShown, u.nav.sidebarTabs[u.nav.workspace], u.nav.sidebarHidden)
	}
	if !u.sidebarActionCurrent("sidebar_tab_open") || u.sidebarActionCurrent("sidebar_tab_window") {
		t.Fatal("tab open did not mark sidebar_tab_open as current")
	}
	if g := loadGUIState(); !g.SidebarHidden || g.SidebarTabs[u.nav.workspace] != sidebar.SidebarOpen {
		t.Fatalf("persisted gui.json after palette open: %+v", g)
	}

	// Run "sidebar closed" from palette.
	keys(press("P", cs))
	keys(typed("sidebar closed")...)
	keys(press(key.NameReturn, 0))
	if !u.sidebarShown || u.nav.sidebarTabs[u.nav.workspace] != sidebar.SidebarClosed {
		t.Fatalf("palette sidebar closed: shown-hidden=%v tab=%q", u.sidebarShown, u.nav.sidebarTabs[u.nav.workspace])
	}
	if !u.sidebarActionCurrent("sidebar_tab_closed") {
		t.Fatal("tab closed did not mark sidebar_tab_closed as current")
	}

	// Run "sidebar same as window" from palette: removes tab override.
	keys(press("P", cs))
	keys(typed("sidebar same as window")...)
	keys(press(key.NameReturn, 0))
	if !u.sidebarShown || u.nav.sidebarTabs[u.nav.workspace] != "" {
		t.Fatalf("palette sidebar window: shown-hidden=%v tab=%q", u.sidebarShown, u.nav.sidebarTabs[u.nav.workspace])
	}
	if !u.sidebarActionCurrent("sidebar_tab_window") {
		t.Fatal("reset tab did not mark sidebar_tab_window as current")
	}
}

// TestFocusAndRenameChangeNoSetting checks focus_sidebar and inline tab rename
// temporarily show a closed sidebar and leave every setting and gui.json untouched.
func TestFocusAndRenameChangeNoSetting(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	u, keys := keyWindow(t, conventional)
	u.report = func([]string) {}
	cs := key.ModCtrl | key.ModShift
	typed := func(s string) []key.Event {
		var out []key.Event
		for _, r := range strings.ToUpper(s) {
			n := key.Name(r)
			if r == ' ' {
				n = key.NameSpace
			}
			out = append(out, press(n, 0))
		}
		return out
	}

	// Set current tab (w1) to Closed via palette, keeping window Open.
	keys(press("P", cs))
	keys(typed("sidebar closed")...)
	keys(press(key.NameReturn, 0))
	beforeData, err := os.ReadFile(guiStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if !u.sidebarShown {
		t.Fatal("tab closed did not close sidebar")
	}

	// focus_sidebar temporarily opens it, Esc closes it again, settings & gui.json unchanged.
	keys(press("H", cs))
	if !u.sidebar.Focused() || u.sidebarShown {
		t.Fatalf("focus_sidebar on closed tab: focused=%v shown-hidden=%v", u.sidebar.Focused(), u.sidebarShown)
	}
	keys(press(key.NameEscape, 0))
	if u.sidebar.Focused() || !u.sidebarShown || u.nav.sidebarTabs[u.nav.workspace] != sidebar.SidebarClosed || u.nav.sidebarHidden {
		t.Fatalf("after Esc from focus_sidebar: focused=%v shown-hidden=%v tab=%q window=%v",
			u.sidebar.Focused(), u.sidebarShown, u.nav.sidebarTabs[u.nav.workspace], u.nav.sidebarHidden)
	}
	afterFocus, err := os.ReadFile(guiStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if string(afterFocus) != string(beforeData) {
		t.Fatalf("gui.json changed during focus_sidebar:\nbefore: %s\nafter:  %s", beforeData, afterFocus)
	}

	// Rename tab from palette opens the closed sidebar while editing, then closes it on Esc,
	// without touching any sidebar setting.
	keys(press("P", cs))
	keys(typed("rename tab")...)
	keys(press(key.NameReturn, 0))
	if !u.sidebar.Editing() || u.sidebarShown {
		t.Fatalf("rename on closed tab: editing=%v shown-hidden=%v", u.sidebar.Editing(), u.sidebarShown)
	}
	keys(press(key.NameEscape, 0))
	// One extra frame for sidebar cancelRename -> layout to notice Editing()==false.
	keys(press(key.NameEscape, 0))
	if u.sidebar.Editing() || !u.sidebarShown || u.nav.sidebarTabs[u.nav.workspace] != sidebar.SidebarClosed || u.nav.sidebarHidden {
		t.Fatalf("after Esc from rename: editing=%v shown-hidden=%v tab=%q window=%v",
			u.sidebar.Editing(), u.sidebarShown, u.nav.sidebarTabs[u.nav.workspace], u.nav.sidebarHidden)
	}
	if g := loadGUIState(); g.SidebarHidden || g.SidebarTabs[u.nav.workspace] != sidebar.SidebarClosed || len(g.SidebarTabs) != 1 || len(g.SidebarFolders) != 0 {
		t.Fatalf("sidebar settings in gui.json changed during rename: %+v", g)
	}
}

// TestSidebarPruneAndDefaultUnchanged checks that settings for closed tabs and
// deleted folders are dropped (while detached tabs keep theirs), and a user who
// never sets per-tab or per-folder overrides gets no extra fields in gui.json.
func TestSidebarPruneAndDefaultUnchanged(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := NewFakeBackend()
	u := &ui{
		b:      b,
		th:     theme.Dark(),
		panes:  map[string]*paneUI{},
		nav:    nav{keys: conventional},
		report: func([]string) {},
	}
	var ops op.Ops
	frame := func() {
		ops.Reset()
		u.layout(gl.Context{
			Ops:         &ops,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1280, 800)),
			Now:         time.Unix(1e9, 0),
		})
	}
	frame()

	// Default user toggles sidebar: no sidebar_tabs or sidebar_folders in gui.json.
	st := b.State()
	u.nav.toggleSidebar(&st)
	u.flushSidebarChange(&st)
	raw, err := os.ReadFile(guiStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sidebar_tabs") || strings.Contains(string(raw), "sidebar_folders") {
		t.Fatalf("default user gui.json has per-tab/folder keys: %s", raw)
	}

	// Save live, detached, closed-tab, live-folder and deleted-folder overrides
	// to gui.json, then load them as a restarted window does and run a frame.
	saveGUIState(guiState{
		SidebarHidden: u.nav.sidebarHidden,
		SidebarTabs: map[string]string{
			"w1":       sidebar.SidebarOpen,
			"w7":       sidebar.SidebarClosed, // detached tab in FakeBackend
			"w-closed": sidebar.SidebarClosed,
		},
		SidebarFolders: map[string]string{
			"g1":       sidebar.SidebarOpen,
			"p-delete": sidebar.SidebarClosed,
		},
	})
	loaded := loadGUIState()
	u.nav.sidebarTabs = loaded.SidebarTabs
	u.nav.sidebarFolders = loaded.SidebarFolders
	u.nav.sidebarHosts = loaded.SidebarHosts
	frame()

	if u.nav.sidebarTabs["w-closed"] != "" || u.nav.sidebarFolders["p-delete"] != "" {
		t.Fatalf("stale overrides not pruned: tabs=%v folders=%v", u.nav.sidebarTabs, u.nav.sidebarFolders)
	}
	if u.nav.sidebarTabs["w1"] != sidebar.SidebarOpen || u.nav.sidebarTabs["w7"] != sidebar.SidebarClosed || u.nav.sidebarFolders["g1"] != sidebar.SidebarOpen {
		t.Fatalf("live/detached overrides lost: tabs=%v folders=%v", u.nav.sidebarTabs, u.nav.sidebarFolders)
	}
	g := loadGUIState()
	if g.SidebarTabs["w-closed"] != "" || g.SidebarFolders["p-delete"] != "" || g.SidebarTabs["w1"] != sidebar.SidebarOpen || g.SidebarFolders["g1"] != sidebar.SidebarOpen {
		t.Fatalf("reloaded gui.json after prune: %+v", g)
	}
}

type sidebarStateBackend struct {
	*FakeBackend
	st model.State
}

func (b *sidebarStateBackend) State() model.State { return b.st }

type sidebarHosterBackend struct {
	*FakeBackend
	st     model.State
	hosts  []sidebar.HostInfo
	hostOf map[string]string
}

func (b *sidebarHosterBackend) State() model.State           { return b.st }
func (b *sidebarHosterBackend) SessionHost(id string) string { return b.hostOf[id] }
func (b *sidebarHosterBackend) Hosts() []sidebar.HostInfo    { return b.hosts }
func (b *sidebarHosterBackend) HostOf(id string) string      { return b.hostOf[id] }

func runSidebarFrame(u *ui) {
	var ops op.Ops
	u.layout(gl.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: gl.Exact(image.Pt(1280, 800)),
		Now:         time.Unix(1e9, 0),
	})
}

// TestSidebarPruneHostWindow checks that opening a pitwall --host window does
// not delete live sidebar overrides belonging to the local daemon or other hosts,
// while still pruning gone entries owned by its own host.
func TestSidebarPruneHostWindow(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	prevHost := Host
	t.Cleanup(func() { Host = prevHost })

	// 1. Local window saves local tab & folder overrides.
	Host = ""
	localB := &sidebarStateBackend{
		FakeBackend: NewFakeBackend(),
		st: model.State{
			Sessions:   []model.Session{{ID: "s-local", Name: "local"}},
			Projects:   []model.Project{{ID: "g-local", SessionID: "s-local", Name: "fleet"}},
			Workspaces: []model.Workspace{{ID: "w-local", SessionID: "s-local", ProjectID: "g-local"}},
		},
	}
	uLocal := &ui{b: localB, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}, report: func([]string) {}}
	runSidebarFrame(uLocal)
	stLocal := localB.State()
	uLocal.sidebarEvent(&stLocal, sidebar.SetTabSidebar{WorkspaceID: "w-local", Mode: sidebar.SidebarOpen})
	uLocal.sidebarEvent(&stLocal, sidebar.SetGroupSidebar{GroupID: "g-local", Mode: sidebar.SidebarClosed})

	// 2. Host window (pitwall --host box) loads gui.json, sees only box's state,
	// and saves two box tabs and a box folder.
	Host = "box"
	boxB := &sidebarStateBackend{
		FakeBackend: NewFakeBackend(),
		st: model.State{
			Sessions: []model.Session{{ID: "s-box", Name: "remote"}},
			Projects: []model.Project{{ID: "g-box", SessionID: "s-box", Name: "api"}},
			Workspaces: []model.Workspace{
				{ID: "w-box-live", SessionID: "s-box", ProjectID: "g-box"},
				{ID: "w-box-gone", SessionID: "s-box", ProjectID: "g-box"},
			},
		},
	}
	g := loadGUIState()
	uBox := &ui{
		b: boxB, th: theme.Dark(), panes: map[string]*paneUI{}, gui: g,
		nav:    nav{keys: conventional, sidebarHidden: g.SidebarHidden, sidebarTabs: g.SidebarTabs, sidebarFolders: g.SidebarFolders, sidebarHosts: g.SidebarHosts},
		report: func([]string) {},
	}
	runSidebarFrame(uBox)
	stBox := boxB.State()
	uBox.sidebarEvent(&stBox, sidebar.SetTabSidebar{WorkspaceID: "w-box-live", Mode: sidebar.SidebarClosed})
	uBox.sidebarEvent(&stBox, sidebar.SetTabSidebar{WorkspaceID: "w-box-gone", Mode: sidebar.SidebarOpen})
	uBox.sidebarEvent(&stBox, sidebar.SetGroupSidebar{GroupID: "g-box", Mode: sidebar.SidebarOpen})

	// 3. w-box-gone closes on box; another frame in the --host box window prunes
	// only w-box-gone and leaves w-local and g-local intact in gui.json.
	boxB.st.Workspaces = []model.Workspace{{ID: "w-box-live", SessionID: "s-box", ProjectID: "g-box"}}
	runSidebarFrame(uBox)

	after := loadGUIState()
	if after.SidebarTabs["w-local"] != sidebar.SidebarOpen || after.SidebarFolders["g-local"] != sidebar.SidebarClosed {
		t.Fatalf("--host box window erased local settings: %+v", after)
	}
	if after.SidebarTabs["w-box-live"] != sidebar.SidebarClosed || after.SidebarFolders["g-box"] != sidebar.SidebarOpen {
		t.Fatalf("--host box window lost live box settings: %+v", after)
	}
	if after.SidebarTabs["w-box-gone"] != "" {
		t.Fatalf("--host box window did not prune gone box tab: %+v", after)
	}

	// 4. Local window reloads gui.json and runs a frame: box's live overrides stay intact.
	Host = ""
	uLocal2 := &ui{
		b: localB, th: theme.Dark(), panes: map[string]*paneUI{}, gui: after,
		nav:    nav{keys: conventional, sidebarHidden: after.SidebarHidden, sidebarTabs: after.SidebarTabs, sidebarFolders: after.SidebarFolders, sidebarHosts: after.SidebarHosts},
		report: func([]string) {},
	}
	runSidebarFrame(uLocal2)
	afterLocal := loadGUIState()
	if afterLocal.SidebarTabs["w-box-live"] != sidebar.SidebarClosed || afterLocal.SidebarFolders["g-box"] != sidebar.SidebarOpen {
		t.Fatalf("local window erased box settings: %+v", afterLocal)
	}
}

// TestSidebarPruneAcrossHostDisconnectAndReconnect checks that:
// - while a remote host is offline, its overrides are kept even when absent from state,
// - meanwhile, a connected daemon still prunes its own closed tabs immediately,
// - when the remote host reconnects, live remote overrides stay and closed ones drop.
func TestSidebarPruneAcrossHostDisconnectAndReconnect(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := &sidebarHosterBackend{
		FakeBackend: NewFakeBackend(),
		hosts: []sidebar.HostInfo{
			{Name: "", Up: true},
			{Name: "box", Up: true},
		},
		hostOf: map[string]string{
			"s-box": "box", "g-box": "box", "w-box-live": "box", "w-box-gone": "box",
		},
		st: model.State{
			Sessions: []model.Session{{ID: "s-local"}, {ID: "s-box"}},
			Projects: []model.Project{
				{ID: "g-local", SessionID: "s-local", Name: "local-g"},
				{ID: "g-box", SessionID: "s-box", Name: "box-g"},
			},
			Workspaces: []model.Workspace{
				{ID: "w-local-live", SessionID: "s-local", ProjectID: "g-local"},
				{ID: "w-local-gone", SessionID: "s-local", ProjectID: "g-local"},
				{ID: "w-box-live", SessionID: "s-box", ProjectID: "g-box"},
				{ID: "w-box-gone", SessionID: "s-box", ProjectID: "g-box"},
			},
		},
	}
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}, report: func([]string) {}}
	runSidebarFrame(u)

	st := b.State()
	u.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w-local-live", Mode: sidebar.SidebarOpen})
	u.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w-local-gone", Mode: sidebar.SidebarClosed})
	u.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w-box-live", Mode: sidebar.SidebarOpen})
	u.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w-box-gone", Mode: sidebar.SidebarClosed})
	u.sidebarEvent(&st, sidebar.SetGroupSidebar{GroupID: "g-box", Mode: sidebar.SidebarOpen})

	// box disconnects (its tabs/projects drop out of state) AND w-local-gone closes locally.
	b.hosts[1].Up = false
	b.st.Projects = []model.Project{{ID: "g-local", SessionID: "s-local", Name: "local-g"}}
	b.st.Workspaces = []model.Workspace{{ID: "w-local-live", SessionID: "s-local", ProjectID: "g-local"}}
	runSidebarFrame(u)

	if u.nav.sidebarTabs["w-local-gone"] != "" {
		t.Fatalf("offline box blocked pruning closed local tab: %v", u.nav.sidebarTabs)
	}
	if u.nav.sidebarTabs["w-box-live"] != sidebar.SidebarOpen || u.nav.sidebarTabs["w-box-gone"] != sidebar.SidebarClosed || u.nav.sidebarFolders["g-box"] != sidebar.SidebarOpen {
		t.Fatalf("disconnected box settings were pruned: tabs=%v folders=%v", u.nav.sidebarTabs, u.nav.sidebarFolders)
	}
	if g := loadGUIState(); g.SidebarTabs["w-local-gone"] != "" || g.SidebarTabs["w-box-live"] != sidebar.SidebarOpen || g.SidebarTabs["w-box-gone"] != sidebar.SidebarClosed {
		t.Fatalf("gui.json while box offline: %+v", g)
	}

	// box reconnects: w-box-live and g-box exist, w-box-gone was closed while offline.
	b.hosts[1].Up = true
	b.st.Projects = []model.Project{
		{ID: "g-local", SessionID: "s-local", Name: "local-g"},
		{ID: "g-box", SessionID: "s-box", Name: "box-g"},
	}
	b.st.Workspaces = []model.Workspace{
		{ID: "w-local-live", SessionID: "s-local", ProjectID: "g-local"},
		{ID: "w-box-live", SessionID: "s-box", ProjectID: "g-box"},
	}
	runSidebarFrame(u)

	if u.nav.sidebarTabs["w-box-gone"] != "" {
		t.Fatalf("reconnected box did not prune w-box-gone: %v", u.nav.sidebarTabs)
	}
	if u.nav.sidebarTabs["w-box-live"] != sidebar.SidebarOpen || u.nav.sidebarFolders["g-box"] != sidebar.SidebarOpen || u.nav.sidebarTabs["w-local-live"] != sidebar.SidebarOpen {
		t.Fatalf("reconnected box lost live settings: tabs=%v folders=%v", u.nav.sidebarTabs, u.nav.sidebarFolders)
	}
	if g := loadGUIState(); g.SidebarTabs["w-box-gone"] != "" || g.SidebarTabs["w-box-live"] != sidebar.SidebarOpen || g.SidebarFolders["g-box"] != sidebar.SidebarOpen {
		t.Fatalf("gui.json after box reconnect: %+v", g)
	}
}

// TestSidebarFolderEventPersistsToGUIJSON sets and clears a folder override
// through sidebarEvent and verifies gui.json and sidebar resolution.
func TestSidebarFolderEventPersistsToGUIJSON(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := NewFakeBackend()
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}, report: func([]string) {}}
	runSidebarFrame(u)
	st := b.State()
	u.nav.selectWorkspace(&st, "w4", "") // w4 is in group g1

	u.sidebarEvent(&st, sidebar.SetGroupSidebar{GroupID: "g1", Mode: sidebar.SidebarClosed})
	if !u.sidebarHidden(&st) {
		t.Fatal("folder Closed did not hide sidebar for tab in g1")
	}
	if g := loadGUIState(); g.SidebarFolders["g1"] != sidebar.SidebarClosed {
		t.Fatalf("gui.json after SetGroupSidebar(closed): %+v", g)
	}

	u.sidebarEvent(&st, sidebar.SetGroupSidebar{GroupID: "g1", Mode: sidebar.SidebarInherit})
	if u.sidebarHidden(&st) {
		t.Fatal("clearing folder override did not restore window open default")
	}
	if g := loadGUIState(); len(g.SidebarFolders) != 0 {
		t.Fatalf("gui.json after SetGroupSidebar(inherit): %+v", g)
	}
}

// TestSidebarTwoWindowsSaveInTurn checks that two open windows saving their own
// tab/folder overrides in turn preserve each other's changes in gui.json.
func TestSidebarTwoWindowsSaveInTurn(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := NewFakeBackend()
	g1 := loadGUIState()
	u1 := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, gui: g1, nav: nav{keys: conventional}, report: func([]string) {}}
	g2 := loadGUIState()
	u2 := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, gui: g2, nav: nav{keys: conventional}, report: func([]string) {}}
	runSidebarFrame(u1)
	runSidebarFrame(u2)
	st := b.State()

	// Window 1 sets w1 to Closed; Window 2 (loaded earlier) sets w1b to Open,
	// folder g1 to Closed, and runs a palette entry on w1c (updating Recent).
	// Neither window may erase the other's setting.
	u1.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarClosed})
	u2.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1b", Mode: sidebar.SidebarOpen})
	u2.sidebarEvent(&st, sidebar.SetGroupSidebar{GroupID: "g1", Mode: sidebar.SidebarClosed})
	u2.nav.selectWorkspace(&st, "w1c", "")
	u2.runEntry(&st, paletteEntry{action: config.Action{Name: "sidebar_tab_open"}})

	got := loadGUIState()
	if got.SidebarTabs["w1"] != sidebar.SidebarClosed || got.SidebarTabs["w1b"] != sidebar.SidebarOpen || got.SidebarTabs["w1c"] != sidebar.SidebarOpen || got.SidebarFolders["g1"] != sidebar.SidebarClosed {
		t.Fatalf("two windows saving in turn lost a setting: %+v", got)
	}
	if len(got.Recent) == 0 || got.Recent[0] != "sidebar_tab_open" {
		t.Fatalf("palette recent not saved: %+v", got.Recent)
	}
}

// TestSidebarTwoWindowsSetSameTabAndFolder checks that an explicit choice,
// including Same as window, is always applied under the file lock even when
// this window's cached copy already matches.
func TestSidebarTwoWindowsSetSameTabAndFolder(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := NewFakeBackend()
	u1 := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}, report: func([]string) {}}
	u2 := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}, report: func([]string) {}}
	runSidebarFrame(u1)
	runSidebarFrame(u2)
	st := b.State()

	// Window 1 sets w1 to Open, w1b to Closed, and folder g1 to Closed.
	// Window 2 still has all three unset ("Same as window") in its cache.
	u1.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarOpen})
	u1.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1b", Mode: sidebar.SidebarClosed})
	u1.sidebarEvent(&st, sidebar.SetGroupSidebar{GroupID: "g1", Mode: sidebar.SidebarClosed})

	// Window 2 explicitly chooses Same as window on w1 (menu), w1b (palette), and g1 (folder menu).
	u2.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarInherit})
	u2.nav.selectWorkspace(&st, "w1b", "")
	u2.runEntry(&st, paletteEntry{action: config.Action{Name: "sidebar_tab_window"}})
	u2.sidebarEvent(&st, sidebar.SetGroupSidebar{GroupID: "g1", Mode: sidebar.SidebarInherit})

	got := loadGUIState()
	if got.SidebarTabs["w1"] != "" || got.SidebarTabs["w1b"] != "" || got.SidebarFolders["g1"] != "" {
		t.Fatalf("explicit Same as window from stale window was skipped: %+v", got)
	}

	// Both windows set the same tab: u1 sets Open, u2 overrides to Closed,
	// then u1 (whose cache still holds Open) explicitly chooses Open again.
	u1.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarOpen})
	u2.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarClosed})
	if g := loadGUIState(); g.SidebarTabs["w1"] != sidebar.SidebarClosed {
		t.Fatalf("after u2 closed w1: %+v", g)
	}
	u1.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarOpen})
	if g := loadGUIState(); g.SidebarTabs["w1"] != sidebar.SidebarOpen {
		t.Fatalf("explicit Open from stale window was skipped: %+v", g)
	}
}

type linkedSidebarBackend struct {
	*FakeBackend
	st   model.State
	link Link
}

func (b *linkedSidebarBackend) State() model.State { return b.st }
func (b *linkedSidebarBackend) Link() Link         { return b.link }
func (b *linkedSidebarBackend) Reconnect()         {}
func (b *linkedSidebarBackend) Restart()           {}

// TestSidebarPruneWaitsForRemoteSnapshotAndPrunesConfirmedEmpty checks that:
// - a remote reporting Up before its snapshot arrives does not prune its entries,
// - once its snapshot arrives, gone entries drop and live ones stay,
// - a confirmed empty daemon still prunes stale persisted entries.
func TestSidebarPruneWaitsForRemoteSnapshotAndPrunesConfirmedEmpty(t *testing.T) {
	t.Run("remote up before snapshot", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		saveGUIState(guiState{
			SidebarTabs: map[string]string{
				"w-local-gone": sidebar.SidebarClosed,
				"w-box-live":   sidebar.SidebarOpen,
				"w-box-gone":   sidebar.SidebarClosed,
			},
			SidebarFolders: map[string]string{
				"g-box": sidebar.SidebarOpen,
			},
			SidebarHosts: map[string]string{
				"w-box-live": "box",
				"w-box-gone": "box",
				"g-box":      "box",
			},
		})
		b := &sidebarHosterBackend{
			FakeBackend: NewFakeBackend(),
			hosts: []sidebar.HostInfo{
				{Name: "", Up: true},
				{Name: "box", Up: true}, // Up reported before box's snapshot reaches st
			},
			hostOf: map[string]string{
				"s-box": "box", "g-box": "box", "w-box-live": "box", "w-box-gone": "box",
			},
			st: model.State{
				Sessions:   []model.Session{{ID: "s-local"}},
				Projects:   []model.Project{{ID: "g-local", SessionID: "s-local", Name: "local-g"}},
				Workspaces: []model.Workspace{{ID: "w-local-live", SessionID: "s-local", ProjectID: "g-local"}},
			},
		}
		g := loadGUIState()
		u := &ui{
			b: b, th: theme.Dark(), panes: map[string]*paneUI{}, gui: g,
			nav:    nav{keys: conventional, sidebarTabs: g.SidebarTabs, sidebarFolders: g.SidebarFolders, sidebarHosts: g.SidebarHosts},
			report: func([]string) {},
		}
		runSidebarFrame(u)

		afterEarly := loadGUIState()
		if afterEarly.SidebarTabs["w-local-gone"] != "" {
			t.Fatalf("local gone tab not pruned: %+v", afterEarly)
		}
		if afterEarly.SidebarTabs["w-box-live"] != sidebar.SidebarOpen || afterEarly.SidebarTabs["w-box-gone"] != sidebar.SidebarClosed || afterEarly.SidebarFolders["g-box"] != sidebar.SidebarOpen {
			t.Fatalf("remote settings pruned before box snapshot arrived: %+v", afterEarly)
		}

		// Now box's snapshot arrives with w-box-live and g-box, lacking w-box-gone.
		b.st.Sessions = append(b.st.Sessions, model.Session{ID: "s-box"})
		b.st.Projects = append(b.st.Projects, model.Project{ID: "g-box", SessionID: "s-box", Name: "box-g"})
		b.st.Workspaces = append(b.st.Workspaces, model.Workspace{ID: "w-box-live", SessionID: "s-box", ProjectID: "g-box"})
		runSidebarFrame(u)

		afterArrived := loadGUIState()
		if afterArrived.SidebarTabs["w-box-gone"] != "" {
			t.Fatalf("gone box tab not pruned after snapshot arrived: %+v", afterArrived)
		}
		if afterArrived.SidebarTabs["w-box-live"] != sidebar.SidebarOpen || afterArrived.SidebarFolders["g-box"] != sidebar.SidebarOpen {
			t.Fatalf("live box settings lost after snapshot arrived: %+v", afterArrived)
		}
	})

	t.Run("confirmed empty daemon", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		saveGUIState(guiState{
			SidebarTabs:    map[string]string{"w-closed": sidebar.SidebarOpen},
			SidebarFolders: map[string]string{"p-delete": sidebar.SidebarClosed},
		})
		b := &linkedSidebarBackend{
			FakeBackend: NewFakeBackend(),
			st:          model.State{},
			link:        Link{State: LinkUp, Epoch: 1, Level: proto.Level},
		}
		u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}, report: func([]string) {}}
		runSidebarFrame(u)

		got := loadGUIState()
		if len(got.SidebarTabs) != 0 || len(got.SidebarFolders) != 0 {
			t.Fatalf("confirmed empty daemon did not prune stale entries: %+v", got)
		}
	})
}

// TestSidebarPruneReadsCurrentFile checks that pruning drops gone entries
// persisted in gui.json by another window even when this window's cached copy
// never contained them.
func TestSidebarPruneReadsCurrentFile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := &sidebarStateBackend{
		FakeBackend: NewFakeBackend(),
		st: model.State{
			Sessions: []model.Session{{ID: "s1"}},
			Projects: []model.Project{{ID: "g1", SessionID: "s1", Name: "fleet"}},
			Workspaces: []model.Workspace{
				{ID: "w1", SessionID: "s1"},
				{ID: "w1b", SessionID: "s1", ProjectID: "g1"},
			},
		},
	}
	u1 := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}, report: func([]string) {}}
	u2 := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}, report: func([]string) {}}
	runSidebarFrame(u1)
	runSidebarFrame(u2)

	// Window 1 saves overrides for w1, w1b, and g1; Window 2's cache stays empty.
	st := b.State()
	u1.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarOpen})
	u1.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1b", Mode: sidebar.SidebarClosed})
	u1.sidebarEvent(&st, sidebar.SetGroupSidebar{GroupID: "g1", Mode: sidebar.SidebarOpen})

	// w1b closes and g1 is deleted; Window 2 runs a frame.
	b.st.Projects = nil
	b.st.Workspaces = []model.Workspace{{ID: "w1", SessionID: "s1"}}
	runSidebarFrame(u2)

	got := loadGUIState()
	if got.SidebarTabs["w1b"] != "" || got.SidebarFolders["g1"] != "" {
		t.Fatalf("pruning missed persisted entries not in window 2 cache: %+v", got)
	}
	if got.SidebarTabs["w1"] != sidebar.SidebarOpen {
		t.Fatalf("live entry w1 lost: %+v", got)
	}
}

// TestGUIStateLockFailureAndNoteFirstRun checks that failed lock acquisition
// logs and skips writing (keeping in-memory changes), and that NoteFirstRun
// checks and writes under the same lock.
func TestGUIStateLockFailureAndNoteFirstRun(t *testing.T) {
	t.Run("lock failure skips write and keeps memory", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		saveGUIState(guiState{SidebarTabs: map[string]string{"w1": sidebar.SidebarOpen}})
		// Make opening gui.json.lock fail by placing a directory at its path.
		if err := os.MkdirAll(guiStatePath()+".lock", 0o700); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		prevOut := log.Writer()
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(prevOut) })

		b := NewFakeBackend()
		u := &ui{
			b: b, th: theme.Dark(), panes: map[string]*paneUI{},
			nav:    nav{keys: conventional, sidebarTabs: map[string]string{"w1": sidebar.SidebarOpen}},
			report: func([]string) {},
		}
		st := b.State()
		u.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarClosed})

		if u.nav.sidebarTabs["w1"] != sidebar.SidebarClosed {
			t.Fatalf("in-memory change lost: %v", u.nav.sidebarTabs)
		}
		if got := loadGUIState(); got.SidebarTabs["w1"] != sidebar.SidebarOpen {
			t.Fatalf("gui.json was written without acquiring lock: %+v", got)
		}
		if !strings.Contains(buf.String(), "gui lock") {
			t.Fatalf("lock failure was not logged: %q", buf.String())
		}
	})

	t.Run("lock syscall failure skips write and keeps memory", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		saveGUIState(guiState{SidebarTabs: map[string]string{"w1": sidebar.SidebarOpen}})
		prevLock := lockGUI
		lockGUI = func(*os.File) error { return errors.New("lock denied") }
		t.Cleanup(func() { lockGUI = prevLock })

		var buf bytes.Buffer
		prevOut := log.Writer()
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(prevOut) })

		b := NewFakeBackend()
		u := &ui{
			b: b, th: theme.Dark(), panes: map[string]*paneUI{},
			nav:    nav{keys: conventional, sidebarTabs: map[string]string{"w1": sidebar.SidebarOpen}},
			report: func([]string) {},
		}
		st := b.State()
		u.sidebarEvent(&st, sidebar.SetTabSidebar{WorkspaceID: "w1", Mode: sidebar.SidebarClosed})

		if u.nav.sidebarTabs["w1"] != sidebar.SidebarClosed {
			t.Fatalf("in-memory change lost: %v", u.nav.sidebarTabs)
		}
		if got := loadGUIState(); got.SidebarTabs["w1"] != sidebar.SidebarOpen {
			t.Fatalf("gui.json was written after lockGUI error: %+v", got)
		}
		if !strings.Contains(buf.String(), "lock denied") {
			t.Fatalf("lockGUI error was not logged: %q", buf.String())
		}
	})

	t.Run("NoteFirstRun checks and writes under lock", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		lockPath := guiStatePath() + ".lock"
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
			t.Fatal(err)
		}
		lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := lockGUIFile(lf); err != nil {
			lf.Close()
			t.Fatal(err)
		}

		done := make(chan struct{})
		go func() {
			NoteFirstRun()
			close(done)
		}()

		select {
		case <-done:
			lf.Close()
			t.Fatal("NoteFirstRun returned while gui.json.lock was held")
		case <-time.After(40 * time.Millisecond):
		}

		// A concurrent save lands while the lock is held.
		saveGUIState(guiState{SidebarTabs: map[string]string{"w1": sidebar.SidebarClosed}})
		lf.Close()

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("NoteFirstRun did not finish after lock release")
		}

		got := loadGUIState()
		if got.Welcome || got.SidebarTabs["w1"] != sidebar.SidebarClosed {
			t.Fatalf("NoteFirstRun overwrote concurrent save: %+v", got)
		}
	})

	t.Run("NoteFirstRun lock failure skips write", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if err := os.MkdirAll(guiStatePath()+".lock", 0o700); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		prevOut := log.Writer()
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(prevOut) })

		NoteFirstRun()
		if _, err := os.Stat(guiStatePath()); err == nil {
			t.Fatal("NoteFirstRun wrote gui.json without acquiring lock")
		}
		if !strings.Contains(buf.String(), "gui lock") {
			t.Fatalf("NoteFirstRun lock failure was not logged: %q", buf.String())
		}
	})
}

// TestGUIStateOverlappingWritesTwoProcesses spawns two child processes that
// perform overlapping read-modify-write updates on gui.json and verifies the
// OS file lock preserves every key written by both processes.
func TestGUIStateOverlappingWritesTwoProcesses(t *testing.T) {
	const writesPerProc = 25
	if worker := os.Getenv("PITWALL_GUI_LOCK_HELPER"); worker != "" {
		t.Setenv("XDG_STATE_HOME", os.Getenv("PITWALL_GUI_LOCK_DIR"))
		for i := range writesPerProc {
			key := fmt.Sprintf("%s-%d", worker, i)
			updateGUIState(func(g *guiState) bool {
				time.Sleep(2 * time.Millisecond)
				return setSidebarMode(&g.SidebarTabs, key, sidebar.SidebarOpen)
			})
		}
		return
	}

	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	runChild := func(worker string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestGUIStateOverlappingWritesTwoProcesses$")
		cmd.Env = append(os.Environ(), "PITWALL_GUI_LOCK_DIR="+dir, "PITWALL_GUI_LOCK_HELPER="+worker)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start %s: %v", worker, err)
		}
		return cmd
	}
	c1, c2 := runChild("p1"), runChild("p2")
	if err := c1.Wait(); err != nil {
		t.Fatalf("p1 failed: %v", err)
	}
	if err := c2.Wait(); err != nil {
		t.Fatalf("p2 failed: %v", err)
	}

	got := loadGUIState()
	if len(got.SidebarTabs) != 2*writesPerProc {
		t.Fatalf("overlapping two-process writes lost keys: got %d, want %d (%v)", len(got.SidebarTabs), 2*writesPerProc, got.SidebarTabs)
	}
	for _, p := range []string{"p1", "p2"} {
		for i := range writesPerProc {
			k := fmt.Sprintf("%s-%d", p, i)
			if got.SidebarTabs[k] != sidebar.SidebarOpen {
				t.Fatalf("missing key %s after overlapping writes", k)
			}
		}
	}
}

func shotTheme(t *testing.T, name string) *theme.Theme {
	t.Helper()
	tc, ok := config.Builtin(name)
	if !ok {
		t.Fatalf("unknown theme %q", name)
	}
	th, err := theme.New(tc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func renderShot(t *testing.T, path string, size image.Point, u *ui, steps func(frame func(...event.Event), advance func(time.Duration))) {
	t.Helper()
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	now := time.Unix(1e9, 0)
	frame := func(evs ...event.Event) {
		if len(evs) > 0 {
			r.Queue(evs...)
		}
		now = now.Add(16 * time.Millisecond)
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(size), Now: now}
		u.layout(gtx)
		r.Frame(&ops)
	}
	advance := func(d time.Duration) {
		now = now.Add(d)
		frame()
	}
	frame()
	frame()
	steps(frame, advance)
	advance(500 * time.Millisecond)
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestSidebarPerTabShots renders the tab menu, folder menu and command palette
// (dark and light) into $PITWALL_SIDEBAR_SHOTS; it skips without it.
func TestSidebarPerTabShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SIDEBAR_SHOTS")
	if dir == "" {
		t.Skip("PITWALL_SIDEBAR_SHOTS is not set")
	}
	prefix := os.Getenv("PITWALL_SIDEBAR_SHOTS_PREFIX")
	cs := key.ModCtrl | key.ModShift
	tap := func(frame func(...event.Event), name key.Name, mods key.Modifiers) {
		frame(press(name, mods))
		frame(key.Event{Name: name, Modifiers: mods, State: key.Release})
	}
	for _, thSpec := range []struct{ suffix, builtin string }{{"dark", "aide-dark"}, {"light", "aide-light"}} {
		th := shotTheme(t, thSpec.builtin)
		// 1. Tab menu with Sidebar flyout open (tab set to Open).
		u := &ui{b: NewFakeBackend(), th: th, panes: map[string]*paneUI{}, nav: nav{
			keys:        conventional,
			sidebarTabs: map[string]string{"w1": sidebar.SidebarOpen},
		}}
		renderShot(t, filepath.Join(dir, prefix+"tab-menu-"+thSpec.suffix+".png"), image.Pt(760, 760), u,
			func(frame func(...event.Event), advance func(time.Duration)) {
				tap(frame, "H", cs)
				tap(frame, key.NameF10, key.ModShift)
				// Move down to "Sidebar" (New tab below, Rename tab, Pin tab, Picture in picture, Sidebar) and open flyout.
				for range 4 {
					tap(frame, key.NameDownArrow, 0)
				}
				tap(frame, key.NameRightArrow, 0)
			})
		// 2. Folder menu with Sidebar flyout open (folder "billing" set to Closed).
		u = &ui{b: NewFakeBackend(), th: th, panes: map[string]*paneUI{}, nav: nav{
			keys:           conventional,
			sidebarFolders: map[string]string{"g1": sidebar.SidebarClosed},
		}}
		renderShot(t, filepath.Join(dir, prefix+"folder-menu-"+thSpec.suffix+".png"), image.Pt(760, 760), u,
			func(frame func(...event.Event), advance func(time.Duration)) {
				tap(frame, "H", cs)
				tap(frame, key.NameEnd, 0)
				tap(frame, key.NameUpArrow, 0)
				tap(frame, key.NameF10, key.ModShift)
				// Move down to "Sidebar" (Rename group, Icon and color, Sidebar) and open flyout.
				for range 2 {
					tap(frame, key.NameDownArrow, 0)
				}
				tap(frame, key.NameRightArrow, 0)
			})
		// 3. Command palette filtered to "sidebar" (current tab set to Open).
		u = &ui{b: NewFakeBackend(), th: th, panes: map[string]*paneUI{}, nav: nav{
			keys:        conventional,
			sidebarTabs: map[string]string{"w1": sidebar.SidebarOpen},
		}}
		renderShot(t, filepath.Join(dir, prefix+"palette-"+thSpec.suffix+".png"), image.Pt(960, 620), u,
			func(frame func(...event.Event), advance func(time.Duration)) {
				tap(frame, "P", cs)
				u.pal.query = "sidebar"
				u.pal.syncEditor()
				frame()
			})
	}
}
