package app

import (
	"maps"
	"testing"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/model"
)

// allPanels opens the agent panel of every tab b has.
func allPanels(b interface{ State() model.State }) map[string]string {
	open := map[string]string{}
	for _, w := range b.State().Workspaces {
		open[w.ID] = "open"
	}
	return open
}

// TestPanelPerTab: Ctrl+Shift+L opens the agent panel of the current tab
// alone, and coming back to a tab finds its panel as it was left.
func TestPanelPerTab(t *testing.T) {
	u, keys := keyWindow(t, aide)
	fb := u.b.(*FakeBackend)
	fb.mu.Lock()
	first := fb.st.Workspaces[0]
	second := first
	second.ID = "other"
	fb.st.Workspaces = append(fb.st.Workspaces, second)
	fb.st.Panes = append(fb.st.Panes, model.Pane{ID: "po", WorkspaceID: "other"})
	fb.mu.Unlock()
	st := u.b.State()
	keys(press("L", key.ModCtrl|key.ModShift))
	if !u.nav.panelOpen() {
		t.Fatal("Ctrl+Shift+L left this tab's panel closed")
	}
	draw := func() { keys(press(key.NameF12, 0)) }
	u.nav.selectWorkspace(&st, "other", "")
	if draw(); u.nav.panelOpen() || u.panelShown {
		t.Fatalf("the other tab's panel: open %v, shown %v", u.nav.panelOpen(), u.panelShown)
	}
	keys(press("L", key.ModCtrl|key.ModShift))
	keys(press("L", key.ModCtrl|key.ModShift))
	u.nav.selectWorkspace(&st, first.ID, "")
	if draw(); !u.nav.panelOpen() || !u.panelShown {
		t.Fatalf("closing the other tab's panel closed this one: open %v, shown %v", u.nav.panelOpen(), u.panelShown)
	}
}

// TestPanelSaved: each tab's panel survives a restart in gui.json, a closed
// one leaves nothing there, and a closed tab's goes with the tab.
func TestPanelSaved(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	u, keys := keyWindow(t, aide)
	u.report = func([]string) {} // a real window's, so gui.json is written
	id := u.nav.workspace
	saved := func(want map[string]string) {
		t.Helper()
		if got := loadGUIState().PanelTabs; !maps.Equal(got, want) {
			t.Fatalf("panel_tabs %v, want %v", got, want)
		}
	}
	keys(press("L", key.ModCtrl|key.ModShift))
	saved(map[string]string{id: "open"})
	keys(press("L", key.ModCtrl|key.ModShift))
	saved(nil)
	keys(press("L", key.ModCtrl|key.ModShift))
	st := u.b.State()
	st.Workspaces = nil
	u.pruneSidebar(&st, map[string]bool{u.hostOf(id): true})
	saved(nil)
}

// TestPanelLateHostTab: a tab that comes with its workers after the window
// has started, as another host's do, keeps its closed panel; a worker it
// starts later opens it.
func TestPanelLateHostTab(t *testing.T) {
	tab := func(id, parent string) model.Workspace {
		return model.Workspace{ID: id, SessionID: "s1", Name: id, NameSet: true, Parent: parent}
	}
	st := model.State{Sessions: []model.Session{{ID: "s1"}}, Workspaces: []model.Workspace{tab("here", "")}}
	u := &ui{b: NewFakeBackend(), nav: nav{workspace: "here"}}
	u.syncCrewAutoOpen(&st)
	st.Workspaces = append(st.Workspaces, tab("far", ""), tab("far-1", "far"), tab("idle", ""))
	u.syncCrewAutoOpen(&st)
	u.nav.workspace = "far"
	u.syncCrewAutoOpen(&st)
	if u.nav.panelOpen() {
		t.Fatal("a late tab's old worker opened its panel")
	}
	u.nav.workspace = "idle"
	st.Workspaces = append(st.Workspaces, tab("idle-1", "idle"))
	u.syncCrewAutoOpen(&st)
	if !u.nav.panelOpen() {
		t.Fatal("a late tab's first worker did not open its panel")
	}
}
