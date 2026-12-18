package app

import (
	"slices"
	"time"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
)

// agentListDelay is how long the agent switcher's chord is held before the
// list shows, so a quick tap switches without a flash of it.
const agentListDelay = 200 * time.Millisecond

// agentOrder is every agent tab of every session and host the state holds,
// not detached, most recently focused first (Workspace.FocusedAt, which the
// daemon keeps), then in the state's order.
func agentOrder(st *model.State) []string {
	var ws []model.Workspace
	for _, w := range st.Workspaces {
		if !w.Detached && (w.Chat != "" || len(st.AgentPanes(w)) > 0) {
			ws = append(ws, w)
		}
	}
	slices.SortStableFunc(ws, func(a, b model.Workspace) int { return b.FocusedAt.Compare(a.FocusedAt) })
	ids := make([]string, len(ws))
	for i, w := range ws {
		ids[i] = w.ID
	}
	return ids
}

// agentSwitcher is the agent switcher's state, kept free of Gio windows as
// the session switcher's is. It opens on its chord and switches when the
// chord's modifier is let go of, as an app switcher does.
type agentSwitcher struct {
	ids      []string      // the agent tabs when it opened, most recent first; nil while closed
	sel      int           // the highlighted one in ids
	mods     key.Modifiers // the chord's modifiers but Shift: letting go of one switches
	openedAt time.Time
	stepped  bool      // Tab moved the highlight: the list shows at once
	shownAt  time.Time // when the list first drew, for its fade-in
	list     listScroll
}

func (s *agentSwitcher) isOpen() bool { return s.ids != nil }

func (s *agentSwitcher) close() { s.ids, s.stepped, s.shownAt = nil, false, time.Time{} }

// visible reports whether the list is drawn: open, and held past
// agentListDelay or moved through.
func (s *agentSwitcher) visible(now time.Time) bool {
	return s.isOpen() && (s.stepped || now.Sub(s.openedAt) >= agentListDelay)
}

// open highlights the agent tab before current: the most recent one that
// is not current, or with Shift the least recent. It returns that tab when mods has nothing to let go of,
// and the switcher stays closed.
func (s *agentSwitcher) open(st *model.State, current string, mods key.Modifiers, now time.Time) string {
	ids := agentOrder(st)
	if len(ids) == 0 {
		return ""
	}
	sel := 0
	switch {
	case len(ids) == 1:
	case mods&key.ModShift != 0:
		sel = len(ids) - 1 // Shift opens one up from the top: the last
	case ids[0] == current:
		sel = 1
	}
	if mods&^key.ModShift == 0 {
		return ids[sel]
	}
	*s = agentSwitcher{ids: ids, sel: sel, mods: mods &^ key.ModShift, openedAt: now, list: s.list}
	s.list.selY = -1
	return ""
}

// step moves the highlight d rows, wrapping.
func (s *agentSwitcher) step(d int) {
	s.sel = (s.sel + d%len(s.ids) + len(s.ids)) % len(s.ids)
	s.stepped = true
}

// released reports whether letting go of key k ends the switcher's hold.
func (s *agentSwitcher) released(k key.Name) bool {
	return s.mods&modOf(k) != 0
}

// modOf is the modifier key k is, 0 for none.
func modOf(k key.Name) key.Modifiers {
	switch k {
	case key.NameCtrl:
		return key.ModCtrl
	case key.NameAlt:
		return key.ModAlt
	case key.NameSuper:
		return key.ModSuper
	case key.NameCommand:
		return key.ModCommand
	case key.NameShift:
		return key.ModShift
	}
	return 0
}

// agentKey runs one key while the agent switcher is open. It reports
// whether the key was the switcher's; one that is not closes it.
func (n *nav) agentKey(st *model.State, e key.Event) bool {
	s := &n.agents
	switch {
	case e.State == key.Release && s.released(e.Name):
		to := s.ids[s.sel]
		s.close()
		if findWorkspace(st, to) != nil {
			n.selectWorkspace(st, to, "")
		}
		return true
	case e.State == key.Release || modOf(e.Name) != 0:
		return true // Tab's release, Shift
	case e.Modifiers&s.mods == 0:
		s.close() // its release went missing, as when the window lost focus
		return false
	case e.Name == key.NameTab && e.Modifiers&key.ModShift != 0:
		s.step(-1)
	case e.Name == key.NameTab, e.Name == key.NameDownArrow:
		s.step(1)
	case e.Name == key.NameUpArrow:
		s.step(-1)
	case e.Name == key.NameEscape:
		s.close()
		n.swallow = e.Name // its release must not reach the pane
	}
	return true
}

// agentChord reports whether e is the agent switcher's chord, with or
// without a Shift that no other action takes.
func agentChord(b *config.Bindings, e key.Event) bool {
	if a := b.Action(e); a != "" || e.Modifiers&key.ModShift == 0 {
		return a == "agent_switcher"
	}
	e.Modifiers &^= key.ModShift
	return b.Action(e) == "agent_switcher"
}

// agentSwitch opens the agent switcher on the chord's modifiers mods, or
// with none to let go of goes straight to the agent before.
func (n *nav) agentSwitch(st *model.State, mods key.Modifiers) {
	if to := n.agents.open(st, n.workspace, mods, time.Now()); to != "" && to != n.workspace {
		n.selectWorkspace(st, to, "")
	}
}
