package app

import (
	"slices"
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
)

// agentState has agent tabs a, b and c in session s1 and d in s2, focused
// d, c, a, b from the newest; a shell tab sh, a detached agent tab gone,
// and a chat tab chat never focused.
func agentState() model.State {
	t0 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	tab := func(id, session string, ago time.Duration) model.Workspace {
		w := model.Workspace{ID: id, SessionID: session, Name: id, Tabs: []model.Tab{{ID: "t" + id, Layout: &layout.Node{Pane: "p" + id}}}, ActiveTab: "t" + id}
		if ago >= 0 {
			w.FocusedAt = t0.Add(-ago)
		}
		return w
	}
	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "one"}, {ID: "s2", Name: "two"}},
		Workspaces: []model.Workspace{
			tab("a", "s1", 3*time.Minute), tab("b", "s1", 4*time.Minute), tab("sh", "s1", 0),
			tab("c", "s1", 2*time.Minute), tab("d", "s2", time.Minute), tab("gone", "s1", 0),
			{ID: "chat", SessionID: "s2", Chat: "c1"},
		},
	}
	st.Workspaces[5].Detached = true
	for _, id := range []string{"a", "b", "c", "d", "sh", "gone"} {
		p := model.Pane{ID: "p" + id, WorkspaceID: id, Provider: model.ProviderClaude}
		if id == "sh" {
			p.Provider = ""
		}
		st.Panes = append(st.Panes, p)
	}
	return st
}

func TestAgentOrder(t *testing.T) {
	st := agentState()
	if got, want := agentOrder(&st), []string{"d", "c", "a", "b", "chat"}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}

func TestAgentSwitcherKeys(t *testing.T) {
	ctrl := key.ModCtrl
	ctrlUp := key.Event{Name: key.NameCtrl, State: key.Release}
	tab := press(key.NameTab, ctrl)
	start := func() (*nav, model.State) {
		st := agentState()
		n := &nav{}
		n.sync(&st)
		n.selectWorkspace(&st, "d", "")
		return n, st
	}

	// A quick tap goes back to the agent before, in another session, and
	// never shows the list.
	n, st := start()
	n.key(&st, tab)
	if !n.agents.isOpen() || n.agents.visible(time.Now()) {
		t.Fatal("tap: want open, list not drawn yet")
	}
	n.key(&st, ctrlUp)
	if n.workspace != "c" || n.session != "s1" || n.agents.isOpen() {
		t.Fatalf("tap: at %s in %s, open %v; want c in s1, closed", n.workspace, n.session, n.agents.isOpen())
	}

	// Tab walks down and wraps, Shift+Tab back up; letting go of Ctrl
	// lands on the highlighted tab. A second Tab shows the list at once.
	n, st = start()
	n.key(&st, tab)
	n.key(&st, tab)
	if !n.agents.visible(time.Now()) {
		t.Fatal("a second Tab did not show the list")
	}
	n.key(&st, tab)
	n.key(&st, tab) // d c a b chat: on chat
	n.key(&st, tab) // wraps to d
	n.key(&st, press(key.NameTab, ctrl|key.ModShift))
	n.key(&st, key.Event{Name: key.NameTab, Modifiers: ctrl, State: key.Release}) // Tab's release changes nothing
	if n.workspace != "d" {
		t.Fatalf("walking moved the window to %s", n.workspace)
	}
	n.key(&st, ctrlUp)
	if n.workspace != "chat" || n.session != "s2" {
		t.Fatalf("release: at %s, want chat", n.workspace)
	}

	// Esc cancels.
	n, st = start()
	n.key(&st, tab)
	n.key(&st, press(key.NameEscape, ctrl))
	n.key(&st, ctrlUp)
	if n.workspace != "d" || n.agents.isOpen() {
		t.Fatalf("Esc: at %s, open %v", n.workspace, n.agents.isOpen())
	}

	// A press without the modifier means its release went missing, as when
	// the window lost focus: the switcher closes without switching.
	n, st = start()
	n.key(&st, tab)
	n.key(&st, press("A", 0))
	if n.workspace != "d" || n.agents.isOpen() {
		t.Fatalf("lost release: at %s, open %v", n.workspace, n.agents.isOpen())
	}

	// From a shell tab, the most recent agent is the one before.
	n, st = start()
	n.selectWorkspace(&st, "sh", "")
	n.key(&st, tab)
	n.key(&st, ctrlUp)
	if n.workspace != "d" {
		t.Fatalf("from a shell: at %s, want d", n.workspace)
	}

	// Ctrl+Shift+Tab opens it one up from the top: on the least recent.
	n, st = start()
	n.key(&st, press(key.NameTab, ctrl|key.ModShift))
	if !n.agents.isOpen() || n.agents.ids[n.agents.sel] != "chat" {
		t.Fatalf("Ctrl+Shift+Tab: open %v, highlight %v", n.agents.isOpen(), n.agents.ids)
	}
	n.key(&st, press(key.NameTab, ctrl|key.ModShift))
	n.key(&st, ctrlUp)
	if n.workspace != "b" {
		t.Fatalf("Ctrl+Shift+Tab twice: at %s, want b", n.workspace)
	}

	// Run from the palette, with no modifier to let go of, it goes straight
	// to the agent before.
	n, st = start()
	n.keyAction(&st, config.Action{Name: "agent_switcher"})
	if n.workspace != "c" || n.agents.isOpen() {
		t.Fatalf("palette: at %s, open %v", n.workspace, n.agents.isOpen())
	}
}

// While the switcher is open it takes every key: Ctrl+C must not reach the
// pane under it and interrupt its agent.
func TestAgentSwitcherKeepsKeysFromPane(t *testing.T) {
	u, keys := keyWindow(t, conventional)
	if got := keys(press(key.NameTab, key.ModCtrl)); got != "" || !u.nav.agents.isOpen() {
		t.Fatalf("Ctrl+Tab: typed %q, open %v", got, u.nav.agents.isOpen())
	}
	if got := keys(press("C", key.ModCtrl)); got != "" {
		t.Fatalf("Ctrl+C reached the pane: %q", got)
	}
	u.blur()
	if u.nav.agents.isOpen() {
		t.Fatal("blur left the switcher open")
	}
	if got := keys(press(key.NameTab, key.ModCtrl|key.ModShift)); got != "" || !u.nav.agents.isOpen() {
		t.Fatalf("Ctrl+Shift+Tab: typed %q, open %v", got, u.nav.agents.isOpen())
	}
}
