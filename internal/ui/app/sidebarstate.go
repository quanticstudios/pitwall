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

func validSidebarMode(m string) string {
	if m == sidebar.SidebarOpen || m == sidebar.SidebarClosed {
		return m
	}
	return sidebar.SidebarInherit
}

// resolveSidebar reports whether the left sidebar is closed for tab id, and
// which level decided it: the tab's own setting, then its parent chain, then
// its folder, then the window.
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
		if cur.Parent == "" {
			break
		}
		p := findWorkspace(st, cur.Parent)
		if p == nil || p.SessionID != cur.SessionID || p.ProjectID != cur.ProjectID && !cur.RemoteParent {
			break
		}
		if m := validSidebarMode(n.sidebarTabs[p.ID]); m != "" {
			return m == sidebar.SidebarClosed, sidebarFromParent
		}
		cur = p
	}
	if g := groupOf(st, *cur); g != "" {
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
		n.sidebarChanged = true
	}
}

func (n *nav) setTabSidebar(id, mode string) {
	if id == "" {
		return
	}
	mode = validSidebarMode(mode)
	if mode == "" {
		if _, ok := n.sidebarTabs[id]; ok {
			delete(n.sidebarTabs, id)
			if len(n.sidebarTabs) == 0 {
				n.sidebarTabs = nil
			}
			n.sidebarChanged = true
		}
		return
	}
	if n.sidebarTabs == nil {
		n.sidebarTabs = map[string]string{}
	}
	if n.sidebarTabs[id] != mode {
		n.sidebarTabs[id] = mode
		n.sidebarChanged = true
	}
}

func (n *nav) setFolderSidebar(id, mode string) {
	if id == "" {
		return
	}
	mode = validSidebarMode(mode)
	if mode == "" {
		if _, ok := n.sidebarFolders[id]; ok {
			delete(n.sidebarFolders, id)
			if len(n.sidebarFolders) == 0 {
				n.sidebarFolders = nil
			}
			n.sidebarChanged = true
		}
		return
	}
	if n.sidebarFolders == nil {
		n.sidebarFolders = map[string]string{}
	}
	if n.sidebarFolders[id] != mode {
		n.sidebarFolders[id] = mode
		n.sidebarChanged = true
	}
}

// pruneSidebar drops settings for tabs and folders no longer in st.
func (n *nav) pruneSidebar(st *model.State) bool {
	changed := false
	for id := range n.sidebarTabs {
		if findWorkspace(st, id) == nil {
			delete(n.sidebarTabs, id)
			changed = true
		}
	}
	if len(n.sidebarTabs) == 0 {
		n.sidebarTabs = nil
	}
	for id := range n.sidebarFolders {
		if !slices.ContainsFunc(st.Projects, func(p model.Project) bool { return p.ID == id }) {
			delete(n.sidebarFolders, id)
			changed = true
		}
	}
	if len(n.sidebarFolders) == 0 {
		n.sidebarFolders = nil
	}
	return changed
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

func (u *ui) allHostsUp() bool {
	if u.offline {
		return false
	}
	for _, h := range u.hosts {
		if !h.Up {
			return false
		}
	}
	return true
}

func (u *ui) saveSidebar(st *model.State) {
	if u.allHostsUp() && (len(st.Workspaces) > 0 || len(st.Projects) > 0) {
		u.nav.pruneSidebar(st)
	}
	u.gui.SidebarHidden = u.nav.sidebarHidden
	u.gui.SidebarTabs = u.nav.sidebarTabs
	u.gui.SidebarFolders = u.nav.sidebarFolders
	u.saveGUI()
}

func (u *ui) flushSidebarChange(st *model.State) {
	if !u.nav.sidebarChanged {
		return
	}
	u.nav.sidebarChanged = false
	u.saveSidebar(st)
	if hidden, _ := u.nav.resolveSidebar(st, u.nav.workspace); hidden && u.sidebar.Focused() {
		u.leaveSidebar()
	}
}

func (u *ui) sidebarActionCurrent(action string) bool {
	if u.nav.workspace == "" {
		return false
	}
	cur := validSidebarMode(u.nav.sidebarTabs[u.nav.workspace])
	switch action {
	case "sidebar_tab_window":
		return cur == sidebar.SidebarInherit
	case "sidebar_tab_open":
		return cur == sidebar.SidebarOpen
	case "sidebar_tab_closed":
		return cur == sidebar.SidebarClosed
	}
	return false
}
