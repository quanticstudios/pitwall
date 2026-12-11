package app

import (
	"image"
	"image/png"
	"os"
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
	// Clearing parent & root lets worker fall through to folder.
	delete(n.sidebarTabs, "orch")
	delete(n.sidebarTabs, "w1")
	delete(n.sidebarTabs, "w2")
	check("w2", false, sidebarFromFolder)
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

	// Add live, detached, closed-tab, live-folder and deleted-folder overrides.
	u.nav.sidebarTabs = map[string]string{
		"w1":       sidebar.SidebarOpen,
		"w7":       sidebar.SidebarClosed, // detached tab in FakeBackend
		"w-closed": sidebar.SidebarClosed,
	}
	u.nav.sidebarFolders = map[string]string{
		"g1":       sidebar.SidebarOpen,
		"p-delete": sidebar.SidebarClosed,
	}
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
