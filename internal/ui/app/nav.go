package app

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// nav is the window's selection and the Alt-hold switcher, kept free of Gio
// windows so it can be tested on its own. A tab is a workspace: the user
// moves between workspaces, each holding one model.Tab of panes.
type nav struct {
	onKeyAction func(*model.State, config.Action) any

	session string            // the session the window shows
	lastWS  map[string]string // session -> the tab it last showed
	shown   bool              // the last sync had a visible tab in session
	closed  bool              // nothing left to show: the window closes
	// newSession is the name of a session a SessionNew is making; the
	// window switches to it once it shows up.
	newSession string
	// sessionUI asks the window to open the session switcher: "pick",
	// "new" or "rename".
	sessionUI string
	// palette asks the window to open the command palette.
	palette bool
	// task asks the window to open the New task dialog.
	task bool
	// browse asks for the focused pane's command blocks.
	browse bool
	// noLastPrompt asks the window to show the empty-history notice.
	noLastPrompt bool
	// find asks the window to open the find bar on the focused pane.
	find      bool
	searchAll bool
	// tabSearch asks the window to open tab search; reopen is the id a
	// ReopenTab gives the tab it opens, which is selected once it shows.
	tabSearch bool
	reopen    string
	// pathPick asks the window to open the path picker on the focused pane.
	pathPick bool
	// hints asks the window to open hints mode: "hints" on the focused
	// pane, "hints_all" on every pane the tab shows.
	hints string
	// prAct asks the window to run open_pr, merge_pr, rerun_checks,
	// send_failures, send_review, second_opinion or council on the open tab: a
	// browser, a dialog, a fetch or a CLI lookup, which nav has no hold of.
	prAct string
	// cleanup asks the window to open the Clean up worktrees dialog.
	cleanup bool
	// handoff asks the window to run move_to_worktree, hand_off or
	// fresh_thread on the open tab.
	handoff string
	// diff asks the window to open or close the review view.
	diff bool
	// reviewBase is the base picked in a tab's review view, by tab id;
	// none for the default branch. pickOf reads it.
	reviewBase map[string]reviewPick
	// board asks the window to open or close the board.
	board bool
	fleet bool // toggle_fleet was pressed
	// skillshare asks the window to open or close the skillshare popup.
	skillshare bool
	// monitor asks the window to open the shown tab's machine's Monitor tab.
	monitor bool
	// monitorView asks the window to show or hide the monitor.
	monitorView bool
	// chatTerminal asks the window to flip the shown chat tab between the
	// chat and Claude Code's TUI.
	chatTerminal bool
	// paneChatKey is set by the window each frame: chat_terminal is the
	// window's on the shown tab, whose focused pane is a pane chat.
	paneChatKey bool
	// chatText is a chat_text_ action for the window to run, on the chat
	// or else (from the palette) the terminal text; chatTextKey, set by
	// the window each frame, is whether a chat shows to take its keys.
	chatText    string
	chatTextKey bool
	// fleetKey, set by the window each frame, is whether toggle_fleet's
	// chords are the window's (Fleet is open or the session has a fleet).
	fleetKey bool
	// sidebarKeys asks the window to move the keyboard into the sidebar,
	// or back to the pane (focus_sidebar).
	sidebarKeys bool
	// machineLoad asks the window to set [sidebar] machine_load ("always" or "off").
	machineLoad string
	// addFolder asks the window to open the Add folder modal.
	addFolder bool

	workspace string            // active tab (workspace) id
	tab       string            // its model.Tab, "" when it has none
	focus     map[string]string // focusKey(workspace, tab) -> focused pane
	popups    map[string]string // workspace -> its popup's pane, from the last sync
	keys      *config.Bindings  // nil: the default preset
	altHeld   bool              // the hold modifier is down on its own: the switcher shows
	pinned    bool              // the switcher stays open without the hold
	agents    agentSwitcher     // the agent switcher, open while its chord's modifier is held

	// rows are the tab ids the sidebar lists in st, top to bottom, which
	// goto_N counts; nil counts every tab (n.ordered).
	rows func(st *model.State) []string
	// inbox reports whether the sidebar shows its inbox, whose rows next,
	// prev and the switcher then follow; nil for never.
	inbox func() bool
	// folded reports whether the sidebar folds the workers of the tab with
	// that id away; next and prev skip them. nil folds none.
	folded func(id string) bool
	// machine is a tab's place among the window's machines, this one 0,
	// the sidebar's order across a shared session's machines; nil for one.
	machine func(id string) int

	sidebarHidden  bool              // window's left sidebar setting; toggle_sidebar flips it when nothing overrides the tab
	sidebarTabs    map[string]string // per-tab left sidebar override ("open" or "closed"), by tab id
	sidebarFolders map[string]string // per-folder left sidebar override ("open" or "closed"), by group id
	sidebarEdits   []sidebarEdit     // pending sidebar and panel edits to apply to gui.json
	panelTabs      map[string]string // the tabs whose agent panel is "open", by tab id; toggle_panel flips the current tab's

	// An OpenPane is in flight: the workspace and the panes it had, so the
	// pane that shows up next gets focus.
	openingWS string
	opening   map[string]bool

	// A NewTab or NewSession is in flight: the workspaces there were, so
	// the one that shows up next is selected.
	sessions map[string]bool

	// tabMode is on between the tab prefix and the next key; renameTab asks
	// the sidebar to start an inline rename of that workspace; swallow is a
	// key whose release still belongs to tab mode.
	tabMode   bool
	renameTab string
	swallow   key.Name

	// paneMode is on from the pane prefix until Escape, Enter, the prefix
	// or a key it does not know. zoom is the pane drawn alone over its tab,
	// while it keeps focus; area is the pane area the window last drew.
	paneMode bool
	zoom     string
	area     layout.Rect

	// pip is the pane picture in picture shows over other tabs, "" for
	// none. It lives in this window only.
	pip string

	// peek is the pane of another tab shown over this one, to read and
	// type into, "" for none; peekSearch asks the window to open tab
	// search to pick one (peek_tab).
	peek       string
	peekSearch bool

	// Tabs attached here but still detached in the state, shown until the
	// state agrees.
	attach map[string]bool

	// The previous sync's sidebar order and the shown tab's panes, to land
	// focus next to what disappeared.
	prevOrder []string
	prevKey   string
	prevPanes []string
}

func focusKey(ws, tab string) string { return ws + "\x00" + tab }

// shownTab is the tab the window draws for w: its ActiveTab, else its first.
func shownTab(w *model.Workspace) *model.Tab {
	if w == nil || len(w.Tabs) == 0 {
		return nil
	}
	for i := range w.Tabs {
		if w.Tabs[i].ID == w.ActiveTab {
			return &w.Tabs[i]
		}
	}
	return &w.Tabs[0]
}

// tabOf is the tab of w holding pane, or nil.
func tabOf(w *model.Workspace, pane string) *model.Tab {
	for i := range w.Tabs {
		if slices.Contains(panesOf(w.Tabs[i].Layout), pane) {
			return &w.Tabs[i]
		}
	}
	return nil
}

// patch applies the local overrides to st, copying its workspaces first so
// the backend's slice is never written.
func (n *nav) patch(st *model.State) {
	if len(n.attach) == 0 {
		return
	}
	st.Workspaces = slices.Clone(st.Workspaces)
	seen := map[string]bool{}
	for i := range st.Workspaces {
		w := &st.Workspaces[i]
		seen[w.ID] = true
		if n.attach[w.ID] {
			if w.Detached {
				w.Detached = false
			} else {
				delete(n.attach, w.ID)
			}
		}
	}
	for id := range n.attach {
		if !seen[id] {
			delete(n.attach, id)
		}
	}
}

// attachSession shows the detached tab ws at once, before the state
// un-detaches it.
func (n *nav) attachSession(st *model.State, ws string) {
	n.attach[ws] = true
	n.selectWorkspace(st, ws, "")
}

// setFocus focuses pane in the shown tab.
func (n *nav) setFocus(pane string) { n.focus[focusKey(n.workspace, n.tab)] = pane }

// expectSession records the workspaces before a NewTab or NewSession.
func (n *nav) expectSession(st *model.State) {
	n.sessions = map[string]bool{}
	for _, w := range st.Workspaces {
		n.sessions[w.ID] = true
	}
}

// expectPane records the active workspace's panes before an OpenPane.
func (n *nav) expectPane(st *model.State) {
	n.openingWS, n.opening = n.workspace, map[string]bool{}
	for _, p := range n.panes(st) {
		n.opening[p] = true
	}
}

func (n *nav) switcherVisible() bool { return n.altHeld || n.pinned }

// ordered is the tabs of the window's session in sidebar order
// (model.State.Ordered), without detached ones.
func (n *nav) ordered(st *model.State) []model.Workspace {
	ws := orderedIn(st, n.session)
	if n.machine != nil {
		// The sidebar lists a shared session's tabs by machine.
		slices.SortStableFunc(ws, func(a, b model.Workspace) int { return cmp.Compare(n.machine(a.ID), n.machine(b.ID)) })
	}
	return ws
}

// visible is the session's tabs in the order the sidebar's view shows
// them: the inbox's rows while it shows, each followed by its workers
// that are not detached and not rows of their own, else ordered.
func (n *nav) visible(st *model.State) []model.Workspace {
	if n.inbox == nil || !n.inbox() || n.rows == nil {
		return n.ordered(st)
	}
	kids := st.Workers(n.session)
	rows := n.rows(st)
	var out []model.Workspace
	for _, id := range rows {
		if w := findWorkspace(st, id); w != nil {
			out = append(out, *w)
			for _, k := range kids[id] {
				if !k.Detached && !slices.Contains(rows, k.ID) {
					out = append(out, k)
				}
			}
		}
	}
	return out
}

// orderedIn is session's tabs in sidebar order without detached ones.
func orderedIn(st *model.State, session string) []model.Workspace {
	return slices.DeleteFunc(st.Ordered(session), func(w model.Workspace) bool { return w.Detached })
}

// pickSession repairs the window's session: one that is gone hands over to
// the most recently used session with a visible tab, else the most
// recently used one; losing the last visible tab moves on the same way, or
// closes the window when no other session has a visible tab.
func (n *nav) pickSession(st *model.State) {
	if n.newSession != "" {
		if s := st.SessionNamed(n.newSession); s != nil {
			n.newSession = ""
			n.enter(s.ID)
		}
	}
	lost := n.shown && len(orderedIn(st, n.session)) == 0
	if st.Session(n.session) != nil && !lost {
		return
	}
	var best, any *model.Session
	for i := range st.Sessions {
		s := &st.Sessions[i]
		if s.ID == n.session {
			continue
		}
		if any == nil || s.UsedAt.After(any.UsedAt) {
			any = s
		}
		if len(orderedIn(st, s.ID)) > 0 && (best == nil || s.UsedAt.After(best.UsedAt)) {
			best = s
		}
	}
	switch {
	case best != nil:
		n.enter(best.ID)
	case lost || n.session != "" && any == nil:
		n.closed, n.shown = true, false
	case any != nil:
		n.enter(any.ID)
	}
}

// enter makes session the window's, on the tab it showed last.
func (n *nav) enter(session string) {
	if session == n.session {
		return
	}
	if n.lastWS == nil {
		n.lastWS = map[string]string{}
	}
	if n.session != "" {
		n.lastWS[n.session] = n.workspace
	}
	n.session, n.workspace, n.shown = session, n.lastWS[session], false
	n.tabMode, n.paneMode, n.zoom = false, false, ""
}

// switchSession shows session id, on the tab it showed last.
func (n *nav) switchSession(st *model.State, id string) {
	if st.Session(id) == nil {
		return
	}
	n.enter(id)
	n.sync(st)
}

// cycleSession moves d sessions in the switcher's order, wrapping.
func (n *nav) cycleSession(st *model.State, d int) {
	i := slices.IndexFunc(st.Sessions, func(s model.Session) bool { return s.ID == n.session })
	if i < 0 || len(st.Sessions) < 2 {
		return
	}
	n.switchSession(st, st.Sessions[((i+d)%len(st.Sessions)+len(st.Sessions))%len(st.Sessions)].ID)
}

// groupOf is w's group, or "" when it is ungrouped or its group is gone.
func groupOf(st *model.State, w model.Workspace) string {
	for _, p := range st.Projects {
		if p.ID == w.ProjectID {
			return p.ID
		}
	}
	return ""
}

func findWorkspace(st *model.State, id string) *model.Workspace {
	for i := range st.Workspaces {
		if st.Workspaces[i].ID == id {
			return &st.Workspaces[i]
		}
	}
	return nil
}

// panes are the panes of the active workspace's shown tab.
func (n *nav) panes(st *model.State) []string {
	if t := shownTab(findWorkspace(st, n.workspace)); t != nil {
		return panesOf(t.Layout)
	}
	return nil
}

// focused is the pane keys go to: the shown tab's popup while it has one,
// else its focused pane, or "".
func (n *nav) focused() string {
	if p := n.popup(); p != "" {
		return p
	}
	return n.focus[focusKey(n.workspace, n.tab)]
}

// popup is the shown tab's popup pane, "" for none.
func (n *nav) popup() string { return n.popups[n.workspace] }

// focusIn is the pane tab id has focused, else its first pane, or "".
func (n *nav) focusIn(st *model.State, id string) string {
	t := shownTab(findWorkspace(st, id))
	if t == nil {
		return ""
	}
	all := panesOf(t.Layout)
	if p := n.focus[focusKey(id, t.ID)]; slices.Contains(all, p) {
		return p
	}
	if len(all) > 0 {
		return all[0]
	}
	return ""
}

// togglePiP shows pane in picture in picture, in place of any other, or
// hides it when it is the one shown.
func (n *nav) togglePiP(pane string) {
	if pane == n.pip {
		n.pip = ""
	} else {
		n.pip = pane
	}
}

// peekTab peeks at tab ws: pane, else the pane it has focused. Peeking
// at the shown tab does nothing.
func (n *nav) peekTab(st *model.State, ws, pane string) {
	if ws == n.workspace || findWorkspace(st, ws) == nil {
		return
	}
	n.peek = cmp.Or(pane, n.focusIn(st, ws))
}

// seatPane reports whether pn is a council seat's pane, which no layout
// shows and only a peek draws.
func seatPane(st *model.State, pn *model.Pane) bool {
	w := findWorkspace(st, pn.WorkspaceID)
	return w != nil && w.Council.Seat(pn.ID) != nil
}

// keepPeek closes the peek and shows its tab with its pane focused, as a
// click on the tab's row does; a detached tab is attached first.
func (n *nav) keepPeek(st *model.State) any {
	pn := findPane(st, n.peek)
	n.peek = ""
	if pn == nil || seatPane(st, pn) { // a council seat's pane has no place in a layout to show
		return nil
	}
	if w := findWorkspace(st, pn.WorkspaceID); w != nil && w.Detached {
		n.attachSession(st, w.ID)
		n.selectWorkspace(st, w.ID, pn.ID)
		return proto.DetachSession{WorkspaceID: w.ID, Detached: false}
	}
	n.selectWorkspace(st, pn.WorkspaceID, pn.ID)
	return nil
}

// sync applies the overrides to st and repairs the selection after a state
// change. A session that went away hands over to the next one in sidebar
// order; a pane that went away to its neighbour in the tab; a tab that went
// away to the session's active tab. A peek ends when its pane or tab goes,
// or when its tab is the one shown.
func (n *nav) sync(st *model.State) {
	if n.focus == nil {
		n.focus, n.attach = map[string]string{}, map[string]bool{}
	}
	defer func() {
		if pn := findPane(st, n.peek); pn == nil || pn.WorkspaceID == n.workspace && !seatPane(st, pn) || findWorkspace(st, pn.WorkspaceID) == nil {
			n.peek = ""
		}
	}()
	n.patch(st)
	if n.pip != "" && findPane(st, n.pip) == nil {
		n.pip = ""
	}
	if id := n.reopen; id != "" && findWorkspace(st, id) != nil {
		n.reopen = ""
		n.selectWorkspace(st, id, "")
		return
	}
	n.pickSession(st)
	n.popups = map[string]string{}
	for _, w := range st.Workspaces {
		if w.Popup != nil && findPane(st, w.Popup.Pane) != nil {
			n.popups[w.ID] = w.Popup.Pane
		}
	}
	if n.sessions != nil {
		for _, w := range n.ordered(st) {
			if !n.sessions[w.ID] {
				n.workspace, n.sessions = w.ID, nil
				break
			}
		}
	}
	order := make([]string, 0, len(st.Workspaces))
	for _, w := range n.ordered(st) {
		order = append(order, w.ID)
	}
	if w := findWorkspace(st, n.workspace); w == nil || w.Detached || w.SessionID != n.session {
		n.workspace = after(n.prevOrder, order, n.workspace)
	}
	n.prevOrder = order
	n.shown = len(order) > 0
	n.tab = ""
	if t := shownTab(findWorkspace(st, n.workspace)); t != nil {
		n.tab = t.ID
	}
	k := focusKey(n.workspace, n.tab)
	ps := n.panes(st)
	defer func() {
		n.prevKey, n.prevPanes = k, ps
		if n.zoom != n.focus[k] {
			n.zoom = ""
		}
	}()
	if n.opening != nil && n.openingWS == n.workspace {
		for _, p := range ps {
			if !n.opening[p] {
				n.focus[k], n.opening = p, nil
				return
			}
		}
	}
	cur := n.focus[k]
	if slices.Contains(ps, cur) {
		return
	}
	if k == n.prevKey && cur != "" {
		if p := after(n.prevPanes, ps, cur); p != "" {
			n.focus[k] = p
			return
		}
	}
	if len(ps) > 0 {
		n.focus[k] = ps[0]
	} else {
		delete(n.focus, k)
	}
}

// after picks what replaces gone: the first item after it in prev that is
// still in now, else the nearest one before it, else now's first.
func after(prev, now []string, gone string) string {
	if i := slices.Index(prev, gone); i >= 0 {
		for _, id := range prev[i+1:] {
			if slices.Contains(now, id) {
				return id
			}
		}
		for j := i - 1; j >= 0; j-- {
			if slices.Contains(now, prev[j]) {
				return prev[j]
			}
		}
	}
	if len(now) > 0 {
		return now[0]
	}
	return ""
}

// selectWorkspace activates id, switching to its session, and focuses pane
// when it is one of its panes, else the pane it last had focused.
func (n *nav) selectWorkspace(st *model.State, id, pane string) {
	if w := findWorkspace(st, id); w != nil && w.SessionID != n.session {
		n.enter(w.SessionID)
	}
	n.workspace = id
	if w := findWorkspace(st, id); w != nil && pane != "" {
		if t := tabOf(w, pane); t != nil {
			n.focus[focusKey(id, t.ID)] = pane
		}
	}
	n.sync(st)
}

// cycleWorkspace moves d tabs in sidebar order, wrapping, past the workers
// of a tab whose workers the sidebar folds. A worker whose root tab is
// detached is a row of its own in the sidebar, never folded. With a hold
// modifier and the switcher hidden it stays in the tab's group, as aide's
// Alt+J/K do; otherwise it crosses groups. The inbox, which mixes groups,
// cycles through all its rows and their unfolded workers.
func (n *nav) cycleWorkspace(st *model.State, d int) {
	inbox := n.inbox != nil && n.inbox()
	ws := slices.DeleteFunc(n.visible(st), func(w model.Workspace) bool {
		r := st.Root(w)
		if root := findWorkspace(st, r); root == nil || root.Detached {
			return false
		}
		return w.ID != n.workspace && n.folded != nil && n.folded(r)
	})
	if n.bind().Hold != 0 && !n.switcherVisible() && !inbox {
		cur := findWorkspace(st, n.workspace)
		var local []model.Workspace
		for _, w := range ws {
			if cur != nil && groupOf(st, w) == groupOf(st, *cur) {
				local = append(local, w)
			}
		}
		ws = local
	}
	for i, w := range ws {
		if w.ID == n.workspace {
			n.selectWorkspace(st, ws[(i+d+len(ws))%len(ws)].ID, "")
			return
		}
	}
}

// cycleGroup moves to the first tab of the section d sections away,
// wrapping. A section is a group, or a run of ungrouped tabs between groups.
func (n *nav) cycleGroup(st *model.State, d int) {
	var firsts []string // each group's first tab, in sidebar order
	last := "\x00"
	cur := -1
	for _, w := range n.ordered(st) {
		if g := groupOf(st, w); g != last {
			last = g
			firsts = append(firsts, w.ID)
		}
		if w.ID == n.workspace {
			cur = len(firsts) - 1
		}
	}
	if len(firsts) == 0 {
		return
	}
	if cur < 0 {
		cur = 0
	}
	n.selectWorkspace(st, firsts[((cur+d)%len(firsts)+len(firsts))%len(firsts)], "")
}

// looseTab opens a tab outside every group, at the end of the session,
// with a shell where the focused pane is, or in the active tab's folder.
func (n *nav) looseTab(st *model.State) proto.NewSession {
	n.expectSession(st)
	m := proto.NewSession{SessionID: n.session, FromPane: n.focused(), Loose: true}
	if w := findWorkspace(st, n.workspace); w != nil {
		m.Cwd = st.LivePath(*w)
	}
	return m
}

// newTab opens a tab right after after, in its group, with a shell where
// after's focused pane is. With after "" it follows the active tab; with
// group set and the active tab elsewhere, it goes last in group. A group
// with no tabs, or a window with none, gets a fresh session there.
func (n *nav) newTab(st *model.State, after, group string) any {
	n.expectSession(st)
	if after == "" {
		after = n.workspace
		if w := findWorkspace(st, after); group != "" && (w == nil || groupOf(st, *w) != group) {
			after = ""
			for _, w := range n.ordered(st) {
				if groupOf(st, w) == group {
					after = w.ID
				}
			}
		}
	}
	w := findWorkspace(st, after)
	if w == nil {
		cwd := ""
		for _, p := range st.Projects {
			if p.ID == group {
				cwd = p.Root
			}
		}
		return proto.NewSession{Cwd: cwd, GroupID: group, SessionID: n.session}
	}
	from := ""
	if t := shownTab(w); t != nil && w.ID == n.workspace {
		from = n.focus[focusKey(w.ID, t.ID)]
	}
	return proto.NewTab{WorkspaceID: w.ID, FromPane: from}
}

func (n *nav) cyclePane(st *model.State, d int) {
	ps := n.panes(st)
	for i, p := range ps {
		if p == n.focused() {
			n.setFocus(ps[(i+d+len(ps))%len(ps)])
			return
		}
	}
}

// jumpAttention focuses the pane, in any session, that most recently
// started needing the user (model.NeedsYou) and is unseen, a finished turn
// after everything else; the focused pane counts as seen, so pressing again
// walks on. With nothing unseen it goes to the needs-you pane of highest
// priority, then the next one on each press. With none it does nothing.
// A pane in another session switches the window to that session.
func (n *nav) jumpAttention(st *model.State) {
	shown := map[string]bool{}
	for _, w := range st.Workspaces {
		shown[w.ID] = !w.Detached
	}
	here := func(a model.Activity) bool { return a.WorkspaceID == n.workspace && a.PaneID == n.focused() }
	var unseen, seen []model.Activity
	for _, a := range st.Activities {
		switch {
		case !model.NeedsYou(a.State) || !shown[a.WorkspaceID]:
		case a.Unseen && !here(a):
			unseen = append(unseen, a)
		default:
			seen = append(seen, a)
		}
	}
	var to model.Activity
	switch {
	case len(unseen) > 0:
		slices.SortStableFunc(unseen, func(a, b model.Activity) int {
			if ca, cb := a.State == model.StateCompleted || a.State == model.StatePROpen, b.State == model.StateCompleted || b.State == model.StatePROpen; ca != cb {
				if ca {
					return 1
				}
				return -1
			}
			return b.UpdatedAt.Compare(a.UpdatedAt)
		})
		to = unseen[0]
	case len(seen) > 0:
		model.SortActivities(seen)
		to = seen[(slices.IndexFunc(seen, here)+1)%len(seen)]
	default:
		return
	}
	n.selectWorkspace(st, to.WorkspaceID, to.PaneID)
}

// bind is the active bindings; a zero nav uses the default preset.
func (n *nav) bind() *config.Bindings {
	if n.keys == nil {
		return config.Preset(config.DefaultPreset)
	}
	return n.keys
}

// keyFilters are the filters the window polls before any pane sees input,
// so bound chords and the hold modifier never reach a PTY. Copy, paste and
// scrolling are the terminal view's own.
func (n *nav) keyFilters(st *model.State) []key.Filter {
	b := n.bind()
	all := key.ModAlt | key.ModShift | key.ModCtrl | key.ModSuper | key.ModCommand
	var fs []key.Filter
	if hk := b.HoldKey(); hk != "" {
		fs = append(fs, key.Filter{Name: hk, Optional: all})
	}
	// The goto_tab modifiers on their own show the sidebar's digits.
	mods, _ := gotoKeys(b)
	for _, k := range modKeys {
		if mods&k.mod != 0 {
			fs = append(fs, key.Filter{Name: k.name, Optional: all})
		}
	}
	for _, c := range b.WindowChords() {
		if a := b.Action(key.Event{Name: c.Name, Modifiers: c.Mods}); config.Navigate(a) && n.navTarget(st, navDirs[a]) == "" {
			continue // the pane's
		} else if a == "keep_peek" && n.peek == "" {
			continue // the pane's while nothing is peeked at
		} else if w := findWorkspace(st, n.workspace); a == "chat_terminal" && (w == nil || w.Chat == "") && !n.paneChatKey {
			continue // the pane's outside a chat tab and a pane chat
		} else if config.ChatText(a) && !n.chatTextKey {
			continue // the pane's while no chat shows: Ctrl+- is C-_ there
		} else if a == "toggle_fleet" && !n.fleetKey {
			continue // the pane's while the session has no fleet
		}
		f := key.Filter{Name: c.Name, Required: c.Mods}
		if b.Action(key.Event{Name: c.Name, Modifiers: c.Mods}) == "agent_switcher" {
			f.Optional = key.ModShift // Ctrl+Shift+Tab opens it one up
		}
		fs = append(fs, f)
	}
	if n.switcherVisible() || n.peek != "" {
		fs = append(fs, key.Filter{Name: key.NameEscape})
		if n.modalSwitcher() {
			for _, k := range switcherKeys {
				fs = append(fs, key.Filter{Name: k})
			}
		}
	}
	if n.agents.isOpen() {
		// It takes every key, so Ctrl+C never reaches the pane under it; Tab
		// is a system key and needs its name, and the modifiers' releases switch.
		fs = append(fs, key.Filter{Optional: all}, key.Filter{Name: key.NameTab, Optional: all})
		for _, k := range []key.Name{key.NameCtrl, key.NameAlt, key.NameSuper, key.NameCommand} {
			if n.agents.released(k) {
				fs = append(fs, key.Filter{Name: k, Optional: all})
			}
		}
	}
	if n.tabMode || n.paneMode {
		// Tab mode takes every key; Tab is a system key and needs its name.
		fs = append(fs, key.Filter{Optional: all}, key.Filter{Name: key.NameTab, Optional: all})
	}
	if n.swallow != "" {
		fs = append(fs, key.Filter{Name: n.swallow, Optional: all})
	}
	return fs
}

// switcherKeys move through an open switcher that has no hold modifier, and
// Enter closes it.
var switcherKeys = []key.Name{"J", "K", key.NameDownArrow, key.NameUpArrow, key.NameReturn, key.NameEnter}

// modalSwitcher reports whether the switcher is open without a hold
// modifier, so it takes plain keys until Enter, Escape or a click.
func (n *nav) modalSwitcher() bool { return n.pinned && n.bind().Hold == 0 }

func modifierKey(k key.Name) bool {
	switch k {
	case key.NameCtrl, key.NameShift, key.NameAlt, key.NameSuper, key.NameCommand:
		return true
	}
	return false
}

// tabKey runs one tab-mode key from [keys.tab]: new, close, rename,
// previous/next, go to 1-9. Shift does not matter unless a chord names it.
// Anything else only leaves the mode.
func (n *nav) tabKey(st *model.State, e key.Event) any {
	if e.Modifiers&^key.ModShift != 0 {
		return nil
	}
	b := n.bind()
	a := b.TabAction(e)
	if a == "" && e.Modifiers != 0 {
		a = b.TabAction(key.Event{Name: e.Name})
	}
	return n.keyAction(st, config.Action{Name: a, Tab: true})
}

// paneKey runs one pane-mode key from [keys.pane] and reports whether it
// was one; anything else ends the mode. Shift does not matter unless a
// chord names it.
func (n *nav) paneKey(st *model.State, e key.Event) (any, bool) {
	if e.Modifiers&^key.ModShift != 0 {
		return nil, false
	}
	b := n.bind()
	a := b.PaneModeAction(e)
	if a == "" && e.Modifiers != 0 {
		a = b.PaneModeAction(key.Event{Name: e.Name})
	}
	if a == "" {
		return nil, false
	}
	return n.keyAction(st, config.Action{Name: a, Pane: true}), true
}

// paneOp runs a [keys.pane] action.
func (n *nav) paneOp(st *model.State, a string) any {
	if n.popup() != "" && a != "close" {
		return nil // the splits under a popup stay as they are
	}
	root := n.root(st)
	area := n.layoutArea()
	switch a {
	case "new", "split_down", "split_right":
		if n.workspace == "" {
			return nil
		}
		dir := layout.Horizontal
		if r, ok := rectsOf(root, area, 0)[n.focused()]; a == "split_down" || a == "new" && ok && r.H > r.W {
			dir = layout.Vertical
		}
		n.expectPane(st)
		return proto.OpenPane{WorkspaceID: n.workspace, TabID: n.tab, Target: n.focused(), Dir: dir}
	case "close":
		if n.focused() != "" {
			return proto.ClosePane{Pane: n.focused()}
		}
	case "focus_left", "focus_right", "focus_up", "focus_down":
		d := map[string]layout.Direction{"focus_left": layout.Left, "focus_right": layout.Right, "focus_up": layout.Up, "focus_down": layout.Down}[a]
		if root != nil {
			if p, ok := layout.Neighbor(root, area, n.focused(), d); ok {
				n.setFocus(p)
				n.zoom = ""
			}
		}
	case "fullscreen":
		if n.zoom == "" && len(panesOf(root)) > 1 {
			n.zoom = n.focused()
		} else {
			n.zoom = ""
		}
	case "next":
		n.cyclePane(st, 1)
		n.zoom = ""
	}
	return nil
}

// layoutArea is the panes' area, or a stand-in before the first frame.
func (n *nav) layoutArea() layout.Rect {
	if n.area.W <= 0 || n.area.H <= 0 {
		return layout.Rect{W: 1600, H: 900}
	}
	return n.area
}

var navDirs = map[string]layout.Direction{"navigate_left": layout.Left, "navigate_right": layout.Right, "navigate_up": layout.Up, "navigate_down": layout.Down}

// vimLike matches the programs that take navigate keys themselves, as
// vim-tmux-navigator's is_vim does: vim at its own edge runs pitwall focus.
var vimLike = regexp.MustCompile(`^g?(view|l?n?vim?x?|fzf)(diff)?$`)

// navTarget is the pane a navigate key in direction d focuses, or "" when
// the key goes to the focused pane instead: it runs vim, it fills the tab,
// or it has no pane that way, so Ctrl+L still clears a shell at the edge.
func (n *nav) navTarget(st *model.State, d layout.Direction) string {
	p := n.focused()
	if p == "" || n.zoomed() != "" {
		return ""
	}
	for _, a := range st.Activities {
		if a.PaneID == p && a.Provider == model.ProviderTerminal && vimLike.MatchString(a.Detail) {
			return ""
		}
	}
	t, _ := layout.Adjacent(n.root(st), n.layoutArea(), p, d)
	return t
}

// focusDir focuses the pane next to pane in direction d, for pitwall focus,
// which vim runs at the edge of its windows. It does nothing once the
// window's focus has left pane.
func (n *nav) focusDir(st *model.State, pane string, d layout.Direction) {
	if pane != n.focused() || n.zoomed() != "" {
		return
	}
	if t, ok := layout.Adjacent(n.root(st), n.layoutArea(), pane, d); ok {
		n.setFocus(t)
	}
}

// root is the shown tab's split tree, or nil.
func (n *nav) root(st *model.State) *layout.Node {
	if t := shownTab(findWorkspace(st, n.workspace)); t != nil {
		return t.Layout
	}
	return nil
}

// zoomed is the pane drawn alone over its tab, or "".
func (n *nav) zoomed() string {
	if n.zoom != "" && n.zoom == n.focused() {
		return n.zoom
	}
	return ""
}

// tabOp runs a tab action: new, close, rename, prev, next, goto_N. Tabs are
// the sidebar's rows; goto_N counts the rows it shows, skipping collapsed
// groups.
func (n *nav) tabOp(st *model.State, op string) any {
	switch op {
	case "rename":
		n.renameTab = n.workspace
	case "new":
		// why: in a shared session the tab opens on the active tab's
		// machine, in its folder there, as the section's + does.
		return fromTab{n.workspace, n.looseTab(st)}
	case "new_in_group":
		return n.newTab(st, "", "")
	case "close":
		if findWorkspace(st, n.workspace) != nil {
			return proto.CloseTab{WorkspaceID: n.workspace}
		}
	case "prev":
		n.cycleWorkspace(st, -1)
	case "next":
		n.cycleWorkspace(st, 1)
	case "attention":
		n.jumpAttention(st)
	case "sessions":
		n.sessionUI = "pick"
	}
	if d, ok := strings.CutPrefix(op, "goto_"); ok {
		var ids []string
		if n.rows != nil {
			ids = n.rows(st)
		} else {
			for _, w := range n.ordered(st) {
				ids = append(ids, w.ID)
			}
		}
		if j, err := strconv.Atoi(d); err == nil && j >= 1 && j <= len(ids) {
			n.selectWorkspace(st, ids[j-1], "")
		}
	}
	return nil
}

// ctrlByte is the control character a Ctrl+letter chord types, if any.
func ctrlByte(e key.Event) ([]byte, bool) {
	if e.Modifiers&^key.ModShift != key.ModCtrl || len(e.Name) != 1 || e.Name[0] < '@' || e.Name[0] > '_' {
		return nil, false
	}
	return []byte{e.Name[0] & 0x1f}, true
}

// key applies one key event and returns a proto message to send, if any.
func (n *nav) key(st *model.State, e key.Event) any {
	b := n.bind()
	if e.Name == n.swallow && !n.tabMode && !n.paneMode && e.Modifiers&key.ModAlt == 0 {
		if e.State == key.Release {
			n.swallow = ""
		}
		return nil // the rest of a key tab mode used
	}
	if n.agents.isOpen() && n.agentKey(st, e) {
		return nil
	}
	if b.Is("tab_prefix", e) {
		if e.State != key.Press {
			return nil
		}
		if !n.tabMode {
			n.tabMode, n.paneMode = true, false
			return nil
		}
		n.tabMode = false
		if p, ok := ctrlByte(e); ok && n.focused() != "" {
			return proto.Input{Pane: n.focused(), Data: p}
		}
		return nil
	}
	if b.Is("pane_prefix", e) {
		if e.State != key.Press {
			return nil
		}
		if !n.paneMode {
			n.paneMode, n.tabMode = true, false
			return nil
		}
		n.paneMode = false
		if p, ok := ctrlByte(e); ok && n.focused() != "" {
			return proto.Input{Pane: n.focused(), Data: p}
		}
		return nil
	}
	hold := b.HoldKey()
	if n.paneMode && (hold == "" || e.Name != hold) {
		if e.State != key.Press || modifierKey(e.Name) {
			return nil
		}
		if e.Modifiers&key.ModAlt == 0 && b.Action(e) == "" {
			n.swallow = e.Name
			msg, ok := n.paneKey(st, e)
			n.paneMode = ok
			return msg
		}
		n.paneMode = false // as in tab mode, a bound chord keeps its meaning
	}
	if n.tabMode && (hold == "" || e.Name != hold) {
		if e.State != key.Press || modifierKey(e.Name) {
			return nil
		}
		n.tabMode = false
		if e.Modifiers&key.ModAlt == 0 && b.Action(e) == "" {
			n.swallow = e.Name
			return n.tabKey(st, e)
		}
		// A bound chord leaves the mode and keeps its usual meaning.
	}
	if hold != "" && e.Name == hold {
		// Like aide, the hold modifier with another one held is not a hold.
		n.altHeld = e.State == key.Press && e.Modifiers&^b.Hold == 0
		return nil
	}
	if e.State != key.Press {
		return nil
	}
	if e.Name == key.NameEscape && n.switcherVisible() {
		n.altHeld, n.pinned = false, false
		return nil
	}
	if e.Name == key.NameEscape && n.peek != "" {
		n.peek, n.swallow = "", e.Name // its release must not reach the pane
		return nil
	}
	if n.modalSwitcher() && e.Modifiers == 0 {
		switch e.Name {
		case "J", key.NameDownArrow:
			n.cycleWorkspace(st, 1)
			return nil
		case "K", key.NameUpArrow:
			n.cycleWorkspace(st, -1)
			return nil
		case key.NameReturn, key.NameEnter:
			n.pinned = false
			return nil
		}
	}
	if agentChord(b, e) {
		n.agentSwitch(st, e.Modifiers)
		return nil
	}
	return n.keyAction(st, config.Action{Name: b.Action(e)})
}

func (n *nav) keyAction(st *model.State, a config.Action) any {
	if n.onKeyAction != nil {
		return n.onKeyAction(st, a)
	}
	return n.actionOp(st, a)
}

func (n *nav) actionOp(st *model.State, a config.Action) any {
	switch {
	case a.Tab:
		return n.tabOp(st, a.Name)
	case a.Pane:
		return n.paneOp(st, a.Name)
	default:
		return n.globalOp(st, a.Name)
	}
}

// globalOp runs a [keys] action the window owns. The prefixes enter their
// mode, as the command palette runs them; keys handle them in key.
func (n *nav) globalOp(st *model.State, act string) any {
	ws := n.workspace
	switch act {
	case "tab_prefix":
		n.tabMode, n.paneMode = true, false
	case "pane_prefix":
		n.paneMode, n.tabMode = true, false
	case "new_task":
		n.task = true
	case "add_folder":
		n.addFolder = true
	case "open_monitor":
		n.monitor = true
	case "command_palette":
		n.palette = true
	case "next_group":
		n.cycleGroup(st, 1)
	case "prev_group":
		n.cycleGroup(st, -1)
	case "prev_pane":
		n.cyclePane(st, -1)
	case "next_pane":
		n.cyclePane(st, 1)
	case "navigate_left", "navigate_right", "navigate_up", "navigate_down":
		if t := n.navTarget(st, navDirs[act]); t != "" {
			n.setFocus(t)
		}
	case "pin_switcher":
		n.pinned = !n.pinned
	case "agent_switcher":
		n.agentSwitch(st, 0) // from the palette: no modifier to let go of
	case "toggle_sidebar":
		n.toggleSidebar(st)
	case "sidebar_tab_window", "sidebar_tab_open", "sidebar_tab_closed":
		mode, _ := sidebarTabActionMode(act)
		n.setTabSidebar(n.workspace, mode)
	case "focus_sidebar":
		n.sidebarKeys = true
	case "show_machine_load":
		n.machineLoad = config.MachineLoadAlways
	case "hide_machine_load":
		n.machineLoad = config.MachineLoadOff
	case "toggle_panel":
		n.setPanel(!n.panelOpen())
	case "find":
		n.find = n.focused() != ""
	case "scrollback_browser":
		n.browse = n.focused() != ""
	case "search_all":
		n.searchAll = true
	case "tab_search":
		n.tabSearch = true
	case "insert_path":
		n.pathPick = n.focused() != ""
	case "hints", "hints_all":
		n.hints = act
	case "cleanup_worktrees":
		n.cleanup = true
	case "picture_in_picture":
		n.togglePiP(n.focused())
	case "peek_tab":
		n.peekSearch = true
	case "keep_peek":
		return n.keepPeek(st)
	case "jump_last_prompt":
		n.jumpLastPrompt(st)
	case "jump_attention":
		n.jumpAttention(st)
	case "toggle_board":
		n.board = true
	case "toggle_fleet":
		n.fleet = true
	case "toggle_skillshare":
		n.skillshare = true
	case "toggle_monitor":
		n.monitorView = true
	case "chat_terminal":
		n.chatTerminal = true
	case "restart_recap":
		if p, busy := sidebar.RecapPane(st, n.workspace); p != "" && !busy {
			return proto.CacheRecap{Pane: p}
		}
	case "chat_text_bigger", "chat_text_smaller", "chat_text_reset":
		n.chatText = act
	case "allow_prompt", "deny_prompt":
		return n.answer(st, act == "allow_prompt")
	case "session_switcher":
		n.sessionUI = "pick"
	case "session_new":
		n.sessionUI = "new"
	case "session_rename":
		n.sessionUI = "rename"
	case "session_next":
		n.cycleSession(st, 1)
	case "session_prev":
		n.cycleSession(st, -1)
	case "switcher":
		if n.switcherVisible() {
			n.altHeld, n.pinned = false, false
		} else {
			n.pinned = true
		}
	case "split_right", "split_down":
		if ws == "" || n.popup() != "" {
			return nil
		}
		dir := layout.Horizontal
		if act == "split_down" {
			dir = layout.Vertical
		}
		n.expectPane(st)
		return proto.OpenPane{WorkspaceID: ws, TabID: n.tab, Target: n.focused(), Dir: dir}
	case "edit_scrollback":
		if n.focused() != "" {
			n.expectPane(st)
			return proto.EditScrollback{Pane: n.focused()}
		}
	case "clear_pane":
		if n.focused() != "" {
			return proto.ClearPane{Pane: n.focused()}
		}
	case "close_pane":
		if n.focused() != "" {
			return proto.ClosePane{Pane: n.focused()}
		}
	case "new_tab":
		return n.tabOp(st, "new_in_group")
	case "view_diff":
		n.diff = true
	case "diff_pager", "create_pr", "stage_terminal":
		return n.review(st, ws, act)
	case "open_pr", "merge_pr", "merge_when_green", "rerun_checks", "send_failures", "send_review", "second_opinion", "council":
		n.prAct = act
	case "move_to_worktree", "hand_off", "fresh_thread":
		n.handoff = act
	case "close_tab", "next_tab", "prev_tab":
		return n.tabOp(st, strings.TrimSuffix(act, "_tab"))
	}
	if d, ok := strings.CutPrefix(act, "goto_tab_"); ok {
		return n.tabOp(st, "goto_"+d)
	}
	return nil
}

func (n *nav) jumpLastPrompt(st *model.State) {
	var target *model.Pane
	for i := range st.Panes {
		p := &st.Panes[i]
		w := findWorkspace(st, p.WorkspaceID)
		if p.LastPromptAt.IsZero() || w == nil || w.Detached {
			continue
		}
		if tabOf(w, p.ID) == nil && (w.Popup == nil || w.Popup.Pane != p.ID) {
			continue
		}
		if target == nil || p.LastPromptAt.After(target.LastPromptAt) {
			target = p
		}
	}
	n.noLastPrompt = target == nil
	if target != nil {
		n.selectWorkspace(st, target.WorkspaceID, target.ID)
	}
}
