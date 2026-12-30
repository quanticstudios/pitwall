package app

import (
	"slices"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

type sidebarSource uint8

const (
	sidebarFromWindow sidebarSource = iota
	sidebarFromFolder
	sidebarFromParent
	sidebarFromTab
)

type sidebarEditKind uint8

const (
	sidebarEditWindow sidebarEditKind = iota
	sidebarEditTab
	sidebarEditFolder
	sidebarEditPanel
)

type sidebarEdit struct {
	kind   sidebarEditKind
	id     string
	mode   string
	hidden bool
}

func validSidebarMode(m string) string {
	if m == sidebar.SidebarOpen || m == sidebar.SidebarClosed {
		return m
	}
	return sidebar.SidebarInherit
}

func sidebarTabActionMode(action string) (string, bool) {
	switch action {
	case "sidebar_tab_window":
		return sidebar.SidebarInherit, true
	case "sidebar_tab_open":
		return sidebar.SidebarOpen, true
	case "sidebar_tab_closed":
		return sidebar.SidebarClosed, true
	}
	return "", false
}

// resolveSidebar reports whether the left sidebar is closed for tab id, and
// which level decided it: the tab's own setting, then its parent chain, then
// the tab's own folder, then the window.
func (n *nav) resolveSidebar(st *model.State, id string) (bool, sidebarSource) {
	ws := findWorkspace(st, id)
	if ws == nil {
		return n.sidebarHidden, sidebarFromWindow
	}
	if m := validSidebarMode(n.sidebarTabs[ws.ID]); m != "" {
		return m == sidebar.SidebarClosed, sidebarFromTab
	}
	cur := ws
	for range 16 { // same depth cap as model.State.Root
		p := st.ParentOf(*cur)
		if p == nil {
			break
		}
		if m := validSidebarMode(n.sidebarTabs[p.ID]); m != "" {
			return m == sidebar.SidebarClosed, sidebarFromParent
		}
		cur = p
	}
	if g := groupOf(st, *ws); g != "" {
		if m := validSidebarMode(n.sidebarFolders[g]); m != "" {
			return m == sidebar.SidebarClosed, sidebarFromFolder
		}
	}
	return n.sidebarHidden, sidebarFromWindow
}

// toggleSidebar flips the setting that decides the current tab: its own when
// set, a new tab override when a parent or folder decides, else the window's.
func (n *nav) toggleSidebar(st *model.State) {
	hidden, src := n.resolveSidebar(st, n.workspace)
	switch src {
	case sidebarFromTab, sidebarFromParent, sidebarFromFolder:
		next := sidebar.SidebarClosed
		if hidden {
			next = sidebar.SidebarOpen
		}
		n.setTabSidebar(n.workspace, next)
	default:
		n.sidebarHidden = !n.sidebarHidden
		n.sidebarEdits = append(n.sidebarEdits, sidebarEdit{kind: sidebarEditWindow, hidden: n.sidebarHidden})
	}
}

func setSidebarMode(m *map[string]string, id, mode string) bool {
	if id == "" {
		return false
	}
	mode = validSidebarMode(mode)
	if mode == "" {
		if _, ok := (*m)[id]; !ok {
			return false
		}
		delete(*m, id)
		if len(*m) == 0 {
			*m = nil
		}
		return true
	}
	if *m == nil {
		*m = map[string]string{}
	}
	if (*m)[id] == mode {
		return false
	}
	(*m)[id] = mode
	return true
}

func (n *nav) setTabSidebar(id, mode string) {
	if id == "" {
		return
	}
	mode = validSidebarMode(mode)
	setSidebarMode(&n.sidebarTabs, id, mode)
	n.sidebarEdits = append(n.sidebarEdits, sidebarEdit{kind: sidebarEditTab, id: id, mode: mode})
}

func (n *nav) setFolderSidebar(id, mode string) {
	if id == "" {
		return
	}
	mode = validSidebarMode(mode)
	setSidebarMode(&n.sidebarFolders, id, mode)
	n.sidebarEdits = append(n.sidebarEdits, sidebarEdit{kind: sidebarEditFolder, id: id, mode: mode})
}

// panelOpen reports whether the current tab's agent panel is open.
func (n *nav) panelOpen() bool { return n.panelTabs[n.workspace] == sidebar.SidebarOpen }

// setPanel opens or closes the current tab's agent panel, and no other's.
func (n *nav) setPanel(open bool) {
	mode := sidebar.SidebarInherit
	if open {
		mode = sidebar.SidebarOpen
	}
	if setSidebarMode(&n.panelTabs, n.workspace, mode) {
		n.sidebarEdits = append(n.sidebarEdits, sidebarEdit{kind: sidebarEditPanel, id: n.workspace, mode: mode})
	}
}

func (u *ui) snapshot() (model.State, []string, bool) {
	if sn, ok := u.b.(Snapshotter); ok {
		st, hosts := sn.Snapshot()
		return st, hosts, true
	}
	return u.b.State(), nil, false
}

// confirmedHosts reports the hosts ("" for this machine) whose own daemon
// snapshot has arrived in st, so absent entries belonging to them can be pruned.
func (u *ui) confirmedHosts(st *model.State, synced []string, hasSynced bool, link Link) map[string]bool {
	if hasSynced {
		if len(synced) == 0 {
			return nil
		}
		out := make(map[string]bool, len(synced))
		for _, h := range synced {
			out[h] = true
		}
		return out
	}
	if len(u.hosts) > 0 {
		inState := map[string]bool{}
		for _, w := range st.Workspaces {
			inState[u.hostOf(w.ID)] = true
		}
		for _, p := range st.Projects {
			inState[u.hostOf(p.ID)] = true
		}
		for _, s := range st.Sessions {
			inState[u.sessionHost(s.ID)] = true
		}
		var out map[string]bool
		for _, h := range u.hosts {
			if h.Up && inState[h.Name] {
				if out == nil {
					out = map[string]bool{}
				}
				out[h.Name] = true
			}
		}
		return out
	}
	if u.offline {
		return nil
	}
	_, isLinker := u.b.(Linker)
	if (isLinker && link.Epoch > 0) || st.Version > 0 || st.Daemon != "" ||
		len(st.Sessions) > 0 || len(st.Workspaces) > 0 || len(st.Projects) > 0 {
		return map[string]bool{Host: true}
	}
	return nil
}

// pruneSidebar drops the settings of tabs and folders this window saw open and
// their own daemon now reports gone. An id it never saw may be a tab another
// window just opened, or another daemon's, so its setting stays.
func (u *ui) pruneSidebar(st *model.State, confirmed map[string]bool) {
	live := make(map[string]bool, len(st.Workspaces)+len(st.Projects))
	for _, w := range st.Workspaces {
		live[w.ID] = true
	}
	for _, p := range st.Projects {
		live[p.ID] = true
	}
	var gone []string
	for id, host := range u.sidebarSeen {
		if !live[id] && confirmed[host] {
			gone = append(gone, id)
			delete(u.sidebarSeen, id)
		}
	}
	if u.sidebarSeen == nil {
		u.sidebarSeen = map[string]string{}
	}
	for id := range live {
		if _, ok := u.sidebarSeen[id]; !ok {
			u.sidebarSeen[id] = u.hostOf(id)
		}
	}
	if len(gone) == 0 {
		return
	}
	drop := func(all ...*map[string]string) bool {
		changed := false
		for _, id := range gone {
			for _, m := range all {
				changed = setSidebarMode(m, id, sidebar.SidebarInherit) || changed
			}
		}
		return changed
	}
	drop(&u.nav.sidebarTabs, &u.nav.sidebarFolders, &u.nav.panelTabs)
	u.updateGUI(func(g *guiState) bool { return drop(&g.SidebarTabs, &g.SidebarFolders, &g.PanelTabs) })
}

// sidebarHidden reports whether the left sidebar is closed for the active tab
// on this frame. focus_sidebar and an active inline rename temporarily show a
// closed sidebar without changing any setting.
func (u *ui) sidebarHidden(st *model.State) bool {
	if u.sidebar.Focused() || u.sidebar.Editing() {
		return false
	}
	hidden, _ := u.nav.resolveSidebar(st, u.nav.workspace)
	return hidden
}

func (u *ui) flushSidebarChange(st *model.State) {
	if len(u.nav.sidebarEdits) == 0 {
		return
	}
	edits := u.nav.sidebarEdits
	u.nav.sidebarEdits = nil
	u.updateGUI(func(g *guiState) bool {
		changed := false
		for _, e := range edits {
			switch e.kind {
			case sidebarEditWindow:
				if g.SidebarHidden != e.hidden {
					g.SidebarHidden = e.hidden
					changed = true
				}
			case sidebarEditTab:
				if setSidebarMode(&g.SidebarTabs, e.id, e.mode) {
					changed = true
				}
			case sidebarEditFolder:
				if setSidebarMode(&g.SidebarFolders, e.id, e.mode) {
					changed = true
				}
			case sidebarEditPanel:
				if setSidebarMode(&g.PanelTabs, e.id, e.mode) {
					changed = true
				}
			}
		}
		return changed
	})
	if !slices.ContainsFunc(edits, func(e sidebarEdit) bool { return e.kind != sidebarEditPanel }) {
		return // why: the panel says nothing about a left sidebar shown for its focus
	}
	if hidden, _ := u.nav.resolveSidebar(st, u.nav.workspace); hidden && u.sidebar.Focused() {
		u.leaveSidebar()
	}
}

func (u *ui) sidebarActionCurrent(action string) bool {
	mode, ok := sidebarTabActionMode(action)
	if !ok || u.nav.workspace == "" {
		return false
	}
	return validSidebarMode(u.nav.sidebarTabs[u.nav.workspace]) == mode
}
