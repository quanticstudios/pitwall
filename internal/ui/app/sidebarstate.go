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

func setSidebarHost(hosts *map[string]string, tabs, folders map[string]string, id, host string) bool {
	if id == "" {
		return false
	}
	if host == "" || tabs[id] == "" && folders[id] == "" {
		if _, ok := (*hosts)[id]; !ok {
			return false
		}
		delete(*hosts, id)
		if len(*hosts) == 0 {
			*hosts = nil
		}
		return true
	}
	if *hosts == nil {
		*hosts = map[string]string{}
	}
	if (*hosts)[id] == host {
		return false
	}
	(*hosts)[id] = host
	return true
}

func (n *nav) setTabSidebar(id, mode string) {
	if setSidebarMode(&n.sidebarTabs, id, mode) {
		n.sidebarEdits = append(n.sidebarEdits, sidebarEdit{kind: sidebarEditTab, id: id, mode: validSidebarMode(mode)})
	}
}

func (n *nav) setFolderSidebar(id, mode string) {
	if setSidebarMode(&n.sidebarFolders, id, mode) {
		n.sidebarEdits = append(n.sidebarEdits, sidebarEdit{kind: sidebarEditFolder, id: id, mode: validSidebarMode(mode)})
	}
}

// hostConnected reports whether this window is connected to host's daemon and
// receives its state. A single-daemon window only sees Host ("" for local,
// or the --host name); a multi-host window sees each host in u.hosts whose
// link is up.
func (u *ui) hostConnected(host string) bool {
	if len(u.hosts) > 0 {
		for _, h := range u.hosts {
			if h.Name == host {
				return h.Up
			}
		}
		return false
	}
	return !u.offline && host == Host
}

// pruneSidebar drops settings for tabs and folders whose own daemon is
// connected and confirms they are gone.
func (u *ui) pruneSidebar(st *model.State) {
	if !u.sidebarInit && len(st.Workspaces) == 0 && len(st.Projects) == 0 {
		return
	}
	var goneTabs, goneFolders []string
	for id := range u.nav.sidebarTabs {
		if findWorkspace(st, id) != nil {
			if h := u.hostOf(id); h != "" {
				setSidebarHost(&u.nav.sidebarHosts, u.nav.sidebarTabs, u.nav.sidebarFolders, id, h)
			}
			continue
		}
		if u.hostConnected(u.nav.sidebarHosts[id]) {
			goneTabs = append(goneTabs, id)
		}
	}
	for id := range u.nav.sidebarFolders {
		if slices.ContainsFunc(st.Projects, func(p model.Project) bool { return p.ID == id }) {
			if h := u.hostOf(id); h != "" {
				setSidebarHost(&u.nav.sidebarHosts, u.nav.sidebarTabs, u.nav.sidebarFolders, id, h)
			}
			continue
		}
		if u.hostConnected(u.nav.sidebarHosts[id]) {
			goneFolders = append(goneFolders, id)
		}
	}
	if len(goneTabs) == 0 && len(goneFolders) == 0 {
		return
	}
	for _, id := range goneTabs {
		setSidebarMode(&u.nav.sidebarTabs, id, sidebar.SidebarInherit)
		setSidebarHost(&u.nav.sidebarHosts, u.nav.sidebarTabs, u.nav.sidebarFolders, id, "")
	}
	for _, id := range goneFolders {
		setSidebarMode(&u.nav.sidebarFolders, id, sidebar.SidebarInherit)
		setSidebarHost(&u.nav.sidebarHosts, u.nav.sidebarTabs, u.nav.sidebarFolders, id, "")
	}
	u.updateGUI(func(g *guiState) bool {
		changed := false
		for _, id := range goneTabs {
			if setSidebarMode(&g.SidebarTabs, id, sidebar.SidebarInherit) {
				changed = true
			}
			if setSidebarHost(&g.SidebarHosts, g.SidebarTabs, g.SidebarFolders, id, "") {
				changed = true
			}
		}
		for _, id := range goneFolders {
			if setSidebarMode(&g.SidebarFolders, id, sidebar.SidebarInherit) {
				changed = true
			}
			if setSidebarHost(&g.SidebarHosts, g.SidebarTabs, g.SidebarFolders, id, "") {
				changed = true
			}
		}
		return changed
	})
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
	type hostEdit struct {
		sidebarEdit
		host string
	}
	applied := make([]hostEdit, len(edits))
	for i, e := range edits {
		h := ""
		if e.kind != sidebarEditWindow {
			h = u.hostOf(e.id)
			setSidebarHost(&u.nav.sidebarHosts, u.nav.sidebarTabs, u.nav.sidebarFolders, e.id, h)
		}
		applied[i] = hostEdit{sidebarEdit: e, host: h}
	}
	u.updateGUI(func(g *guiState) bool {
		changed := false
		for _, e := range applied {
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
				if setSidebarHost(&g.SidebarHosts, g.SidebarTabs, g.SidebarFolders, e.id, e.host) {
					changed = true
				}
			case sidebarEditFolder:
				if setSidebarMode(&g.SidebarFolders, e.id, e.mode) {
					changed = true
				}
				if setSidebarHost(&g.SidebarHosts, g.SidebarTabs, g.SidebarFolders, e.id, e.host) {
					changed = true
				}
			}
		}
		return changed
	})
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
