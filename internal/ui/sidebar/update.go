package sidebar

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
)

// click applies a plain, Ctrl, Shift or Alt click on tab id.
func (s *Sidebar) click(v *view, id string, mods key.Modifiers) {
	switch {
	case mods.Contain(key.ModAlt):
		e := Peek{WorkspaceID: id}
		if a := v.ownActivity(id); a != nil {
			e.PaneID = a.PaneID
		}
		s.events = append(s.events, e)
	case mods.Contain(key.ModShortcut):
		if len(s.selected) == 0 && v.active != "" && v.active != id {
			s.selected[v.active] = true // Ctrl+click extends from the open tab
		}
		if s.selected[id] {
			delete(s.selected, id)
		} else {
			s.selected[id] = true
		}
		s.anchor = id
	case mods.Contain(key.ModShift):
		from := s.anchor
		if from == "" {
			from = v.active
		}
		order := s.withWorkers(v, s.order(v))
		i, j := slices.Index(order, from), slices.Index(order, id)
		if i < 0 {
			i = j
		}
		if j < 0 {
			return
		}
		clear(s.selected)
		for _, w := range order[min(i, j) : max(i, j)+1] {
			s.selected[w] = true
		}
	default:
		clear(s.selected)
		s.anchor = id
		e := SelectWorkspace{WorkspaceID: id}
		if a := v.ownActivity(id); a != nil {
			e.PaneID = a.PaneID
		}
		s.events = append(s.events, e)
	}
}

// withWorkers is order with each row's shown workers after it, the order
// a Shift+click selects a range in.
func (s *Sidebar) withWorkers(v *view, order []string) []string {
	var out []string
	for _, id := range order {
		out = append(out, id)
		for _, e := range s.shownSubs(v, id) {
			if e.worker != nil {
				out = append(out, e.worker.ID)
			}
		}
	}
	return out
}

// targets are the tabs a menu action on id applies to: the selection
// when id is part of it, else id alone.
func (s *Sidebar) targets(v *view, id string) []string {
	if !s.selected[id] || len(s.selected) < 2 {
		return []string{id}
	}
	var out []string
	for _, ws := range v.st.Workspaces {
		if s.selected[ws.ID] {
			out = append(out, ws.ID)
		}
	}
	return out
}

// Editing reports whether an inline rename holds key focus, so the window
// keeps its panes from taking it back.
func (s *Sidebar) Editing() bool {
	return s.renaming != "" || s.renamingGroup != "" || s.replying != "" || s.reply.ws != ""
}

// StartRename opens the inline editor on tab ws's row, starting from name.
func (s *Sidebar) StartRename(ws, name string) { s.startRename(ws, "", name) }

func (s *Sidebar) startRename(ws, group, name string) {
	s.renaming, s.renamingGroup, s.focusEditor = ws, group, true
	s.menuWS, s.groupMenu = "", ""
	s.editor.SetText(name)
	s.editor.SetCaret(utf8.RuneCountInString(name), 0)
	s.renameFrom = name
}

// startReply opens an empty field on row ws, a tab's or a sub-row's, for
// a reply to the plan pane shows.
func (s *Sidebar) startReply(ws, pane string) {
	s.startRename("", "", "")
	s.replying, s.replyPane = ws, pane
}

func (s *Sidebar) cancelRename() {
	s.renaming, s.renamingGroup, s.replying = "", "", ""
	s.focusEditor, s.selectAll = false, false
}

// update drains input from last frame's widgets before anything is drawn,
// so hover backgrounds and menus reflect this frame's state.
func (s *Sidebar) update(gtx layout.Context, v *view) {
	dropped := s.dragEvents(gtx, v) // its release is no click
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &s.dismiss, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			s.closeMenus()
			s.closeReply()
		}
	}
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &s.popover, Kinds: pointer.Press}); !ok {
			break
		}
	}
	// press reports a right click and a middle click on tag.
	press := func(tag event.Tag) (right, middle bool) {
		for {
			ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press})
			if !ok {
				return right, middle
			}
			if pe, ok := ev.(pointer.Event); ok {
				right = right || pe.Buttons == pointer.ButtonSecondary
				middle = middle || pe.Buttons == pointer.ButtonTertiary
			}
		}
	}
	for _, p := range v.st.Projects {
		pst := s.project(p.ID)
		for pst.toggle.Clicked(gtx) {
			if s.renamingGroup != p.ID && !dropped { // a click in the name field is not a toggle
				s.expanded[p.ID] = !s.isExpanded(p.ID)
			}
		}
		for pst.add.Clicked(gtx) {
			s.events = append(s.events, NewTab{GroupID: p.ID})
		}
		for pst.more.Clicked(gtx) {
			s.toggleGroupMenu(p.ID)
		}
		if right, _ := press(&pst.ctx); right {
			s.toggleGroupMenu(p.ID)
		}
		if s.appearance == p.ID {
			_, col := appearanceOf(p)
			for s.repoIcon.Clicked(gtx) {
				s.events = append(s.events, SetProjectAppearance{ProjectID: p.ID, Icon: "", Color: col})
			}
			for i := range s.iconBtn {
				for s.iconBtn[i].Clicked(gtx) {
					s.events = append(s.events, SetProjectAppearance{ProjectID: p.ID, Icon: projectIcons[i].name, Color: col})
				}
			}
			for i := range s.colorBtn {
				for s.colorBtn[i].Clicked(gtx) {
					s.events = append(s.events, SetProjectAppearance{ProjectID: p.ID, Icon: p.Icon, Color: projectColorIDs[i]})
				}
			}
		}
		if s.groupMenu == p.ID {
			if s.groupItem[0].Clicked(gtx) {
				s.startRename("", p.ID, p.Name)
			}
			if s.groupItem[1].Clicked(gtx) {
				s.groupMenu, s.appearance = "", p.ID
			}
			if s.groupItem[2].Clicked(gtx) {
				s.events = append(s.events, Ungroup{GroupID: p.ID})
				s.groupMenu = ""
			}
			if s.groupItem[3].Clicked(gtx) {
				s.events = append(s.events, NewWorktreeSession{GroupID: p.ID})
				s.groupMenu = ""
			}
			if s.groupItem[4].Clicked(gtx) {
				s.events = append(s.events, NewTaskIn{GroupID: p.ID})
				s.groupMenu = ""
			}
			if s.groupItem[groupActSidebar].Clicked(gtx) {
				s.moveOpen, s.flyAct = true, actSidebar
			}
			for i, opt := range sidebarOptions {
				if s.sidebarBtn[i].Clicked(gtx) {
					s.events = append(s.events, SetGroupSidebar{GroupID: p.ID, Mode: opt.mode})
					s.closeMenus()
				}
			}
		}
	}
	near := s.nearRows()
	for _, ws := range v.st.Workspaces {
		r := s.row(ws.ID)
		if near != nil && !near[ws.ID] && !s.rowBusy(gtx, ws.ID, r) {
			// why: a row off screen takes no input, but its choices must
			// read as drawn by the time it scrolls in and takes a press.
			r.choices.shown = choicesOf(s.choiceActivity(v, ws.ID))
			continue
		}
		// The count folds the sub-rows; the row under it takes the same
		// click, which must not also open the tab.
		folding := false
		for r.fold.Clicked(gtx) {
			if !dropped {
				if s.folded == nil {
					s.folded = map[string]bool{}
				}
				s.folded[ws.ID] = !s.isFolded(v, ws.ID)
				folding = true
			}
		}
		for r.kids.Clicked(gtx) {
			if !dropped {
				s.setKidsOpen(ws.ID, !s.kidsOpen[ws.ID])
				folding = true
			}
		}
		for {
			c, ok := r.click.Update(gtx)
			if !ok {
				break
			}
			switch {
			case dropped, folding:
			case c.NumClicks >= 2 && c.Modifiers == 0:
				s.startRename(ws.ID, "", Title(ws))
			default:
				s.click(v, ws.ID, c.Modifiers)
			}
		}
		for r.more.Clicked(gtx) {
			s.toggleMenu(ws.ID)
		}
		for r.close.Clicked(gtx) {
			s.events = append(s.events, CloseTab{WorkspaceID: ws.ID})
		}
		for r.settle.Clicked(gtx) {
			// A tab that started waiting, or moved, under the press is not
			// the one the user meant to settle.
			if r.settleSaw == v.rowKey(ws.ID) {
				s.toggleSettled(v, ws.ID)
			}
		}
		s.answerClicks(gtx, v, ws.ID, r)
		s.prClicks(gtx, v, ws)
		right, middle := press(&r.ctx)
		if right {
			s.toggleMenu(ws.ID)
		}
		if middle {
			s.events = append(s.events, CloseTab{WorkspaceID: ws.ID})
		}
		if kill := s.killBtn[ws.ID]; kill != nil {
			for kill.Clicked(gtx) {
				if s.killArmed != ws.ID {
					s.killArmed = ws.ID
					continue
				}
				s.events = append(s.events, KillSession{WorkspaceID: ws.ID})
				s.killArmed = ""
			}
		}
		if at := s.attachBtn[ws.ID]; at != nil {
			for at.Clicked(gtx) {
				s.events = append(s.events, AttachSession{WorkspaceID: ws.ID})
				s.closeMenus()
			}
		}
	}
	if s.menuWS != "" {
		id := s.menuWS
		group := func(e Event) {
			s.events = append(s.events, e)
			s.closeMenus()
			clear(s.selected)
		}
		if s.menuItem[actRename].Clicked(gtx) {
			for _, ws := range v.st.Workspaces {
				if ws.ID == id {
					s.startRename(id, "", Title(ws))
				}
			}
		}
		if s.menuItem[actFork].Clicked(gtx) && s.Forks {
			if ws := v.st.Workspace(id); ws != nil {
				if pane := s.forkPane(v.st, *ws); pane != "" {
					s.events = append(s.events, ForkPane{Pane: pane})
					s.closeMenus()
				}
			}
		}
		if s.menuItem[actMoveWorktree].Clicked(gtx) && s.Moves {
			if ws := v.st.Workspace(id); ws != nil && MoveSource(v.st, *ws, s.Pane) != "" {
				s.events = append(s.events, MoveToWorktree{WorkspaceID: id})
				s.closeMenus()
			}
		}
		if s.menuItem[actNewBelow].Clicked(gtx) {
			s.events = append(s.events, NewTab{After: id})
			s.closeMenus()
		}
		if s.menuItem[actAllowWeb].Clicked(gtx) && v.st.Workspace(id) != nil && s.offersAllowWeb(*v.st.Workspace(id)) {
			s.events = append(s.events, AllowWebAccess{WorkspaceID: id})
			s.closeMenus()
		}
		if s.menuItem[actCloseDoneWorkers].Clicked(gtx) && hasFinishedWorkers(v.st, id) {
			s.events = append(s.events, CloseDoneWorkers{WorkspaceID: id})
			s.closeMenus()
		}
		if s.menuItem[actClose].Clicked(gtx) {
			s.events = append(s.events, CloseTab{WorkspaceID: id})
			s.closeMenus()
		}
		if s.menuItem[actReply].Clicked(gtx) {
			if asksForm(v.st, id) {
				s.closeReply()
				s.click(v, id, 0)
				if hasPendingSignOff(v.st, id) && !hasOpenForm(v.st, id) {
					s.events = append(s.events, OpenForm{WorkspaceID: id})
				}
				s.closeMenus()
			} else {
				pane := ""
				if a := v.ownActivity(id); a != nil {
					pane = a.PaneID
				}
				s.openReply(id, pane)
			}
		}
		if s.menuItem[actPiP].Clicked(gtx) {
			s.events = append(s.events, PictureInPicture{WorkspaceID: id})
			s.closeMenus()
		}
		if s.menuItem[actRecap].Clicked(gtx) {
			if pane, busy := RecapPane(v.st, id); pane != "" && !busy {
				s.events = append(s.events, RestartRecap{Pane: pane})
			}
			s.closeMenus()
		}
		if s.menuItem[actCancelResume].Clicked(gtx) {
			s.events = append(s.events, CancelResume{WorkspaceID: id})
			s.closeMenus()
		}
		if ws := v.st.Workspace(id); ws != nil {
			if s.menuItem[actPin].Clicked(gtx) {
				switch {
				case !v.inbox:
					s.tabOptions(v, id, func(o *SetTabOptions) { o.Pinned = !ws.Pinned })
				case ws.Pinned:
					s.shelve(v, id, "Unpinned", func(sh shelf) shelf { sh.pinned = false; return sh })
				default:
					s.shelve(v, id, "Pinned", func(sh shelf) shelf { return sh.apply(verbPin) })
				}
			}
			if s.menuItem[actSettle].Clicked(gtx) {
				s.toggleSettled(v, id)
			}
			if s.menuItem[actWake].Clicked(gtx) {
				s.shelve(v, id, "Woke", func(sh shelf) shelf { sh.until = time.Time{}; return sh })
			}
			for i, p := range s.presets {
				if s.snoozeBtn[i].Clicked(gtx) {
					s.shelve(v, id, "Snoozed until "+wakeText(s.now, p.at), func(sh shelf) shelf { return shelf{pinned: sh.pinned, until: p.at} })
				}
			}
			for i := range s.tabColor {
				if s.tabColor[i].Clicked(gtx) {
					s.tabOptions(v, id, func(o *SetTabOptions) { o.Color = tabColorIDs[i] })
				}
			}
		}
		if s.menuItem[actMove].Clicked(gtx) {
			s.moveOpen, s.flyAct = true, actMove
		}
		if s.menuItem[actSnooze].Clicked(gtx) {
			s.moveOpen, s.flyAct = true, actSnooze
		}
		if s.menuItem[actSidebar].Clicked(gtx) {
			s.moveOpen, s.flyAct = true, actSidebar
		}
		for i, opt := range sidebarOptions {
			if s.sidebarBtn[i].Clicked(gtx) {
				for _, t := range s.targets(v, id) {
					s.events = append(s.events, SetTabSidebar{WorkspaceID: t, Mode: opt.mode})
				}
				s.closeMenus()
				clear(s.selected)
			}
		}
		for g, c := range s.moveBtn {
			if c.Clicked(gtx) {
				s.expanded[g] = true
				group(MoveToGroup{WorkspaceIDs: s.targets(v, id), GroupID: g})
			}
		}
		if s.menuItem[actNewGroup].Clicked(gtx) {
			s.pending = map[string]bool{}
			for _, p := range v.st.Projects {
				s.pending[p.ID] = true
			}
			group(NewGroup{WorkspaceIDs: s.targets(v, id)})
		}
		if s.menuItem[actUngroup].Clicked(gtx) {
			group(MoveToGroup{WorkspaceIDs: s.targets(v, id)})
		}
		if s.menuItem[actGroupFolder].Clicked(gtx) {
			s.events = append(s.events, GroupByFolder{WorkspaceID: id})
			s.closeMenus()
		}
		if s.menuItem[actDetach].Clicked(gtx) {
			s.events = append(s.events, DetachSession{WorkspaceID: id})
			s.closeMenus()
		}
		if s.menuItem[actCompare].Clicked(gtx) {
			s.events = append(s.events, OpenCompare{WorkspaceID: id})
			s.closeMenus()
		}
		if s.menuItem[actDelete].Clicked(gtx) {
			s.events = append(s.events, DeleteWorkspace{WorkspaceID: id})
			s.closeMenus()
		}
		diffClicked, prClicked := s.menuItem[actDiff].Clicked(gtx), s.menuItem[actPR].Clicked(gtx)
		for _, ws := range v.st.Workspaces {
			if ws.ID != id || !diffClicked && !prClicked {
				continue
			}
			// An off entry stays open and does nothing.
			diff, pr := ReviewBlocked(v.st, ws, s.GH)
			if diffClicked && diff == "" {
				s.events = append(s.events, ViewDiff{WorkspaceID: id})
				s.closeMenus()
			}
			if prClicked && pr == "" {
				s.events = append(s.events, CreatePR{WorkspaceID: id})
				s.closeMenus()
			}
		}
	}
	if s.Editing() {
		for {
			ev, ok := s.editor.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok {
				name := strings.TrimSpace(s.editor.Text())
				switch {
				case s.replying != "":
					if name != "" {
						s.events = append(s.events, RequestChanges{PaneID: s.replyPane, Text: name})
					}
				case name == strings.TrimSpace(s.renameFrom):
				case s.renamingGroup != "":
					if name != "" {
						s.events = append(s.events, RenameGroup{GroupID: s.renamingGroup, Name: name})
					}
				default:
					// An empty name goes back to the automatic title.
					s.events = append(s.events, RenameTab{WorkspaceID: s.renaming, Name: name})
				}
				s.cancelRename()
			}
		}
		for {
			_, ok := gtx.Event(key.Filter{Focus: &s.editor, Name: key.NameEscape})
			if !ok {
				break
			}
			s.cancelRename()
		}
		if !s.focusEditor && !gtx.Focused(&s.editor) {
			s.cancelRename()
		}
	}
	s.replyEvents(gtx)
	s.queueEvents(gtx, v.st)
	s.subEvents(gtx, v, dropped)
	for s.undoBtn.Clicked(gtx) {
		if s.undo != nil {
			s.events = append(s.events, s.undo.events...)
			s.undo = nil
		}
	}
	for s.viewBtn.Clicked(gtx) {
		s.Inbox = !s.Inbox
		s.closeMenus()
		clear(s.selected)
		s.events = append(s.events, SetView{Inbox: s.Inbox})
	}
	for s.newTab.Clicked(gtx) {
		open := !s.newMenuOpen
		s.closeMenus()
		s.newMenuOpen = open
	}
	if s.newMenuOpen {
		for s.newMenuItem[0].Clicked(gtx) {
			s.closeMenus()
			s.events = append(s.events, NewTab{Loose: true})
		}
		for s.newMenuItem[1].Clicked(gtx) {
			s.closeMenus()
			s.events = append(s.events, AddProject{})
		}
	}
	for s.sessions.Clicked(gtx) {
		s.events = append(s.events, OpenSessions{})
	}
	for s.detached.Clicked(gtx) {
		open := !s.detachedOpen
		s.closeMenus()
		s.detachedOpen = open
	}
	for s.loadModeBt.Clicked(gtx) {
		open := !s.loadModeOpen
		s.closeMenus()
		s.loadModeOpen = open
	}
	if s.loadModeOpen {
		for i, opt := range loadModeOptions {
			for s.loadModeItem[i].Clicked(gtx) {
				s.closeMenus()
				s.loadHover.dismiss()
				s.loadFocusKey = ""
				s.events = append(s.events, SetMachineLoad{Mode: opt.mode})
			}
		}
	}
	for s.settings.Clicked(gtx) {
		s.events = append(s.events, OpenSettings{})
	}
	for s.skillshareBt.Clicked(gtx) {
		s.events = append(s.events, ToggleSkillshare{})
	}
	for s.upgrade.Clicked(gtx) {
		s.events = append(s.events, RunUpdate{})
	}
	s.updateLoadInput(gtx, press)
	// Refresh hover state for every clickable drawn below.
	drain := func(c *widget.Clickable) {
		for {
			if _, ok := c.Update(gtx); !ok {
				return
			}
		}
	}
	for _, pst := range s.projects {
		drain(&pst.toggle)
		drain(&pst.add)
		drain(&pst.more)
	}
	for i := range s.iconBtn {
		drain(&s.iconBtn[i])
	}
	for i := range s.colorBtn {
		drain(&s.colorBtn[i])
	}
	for _, c := range s.attachBtn {
		drain(c)
	}
	for _, c := range s.killBtn {
		drain(c)
	}
	for _, c := range s.moveBtn {
		drain(c)
	}
	for id, r := range s.rows {
		if near != nil && !near[id] && !s.rowBusy(gtx, id, r) {
			continue // drew nowhere it could take input
		}
		drain(&r.click)
		drain(&r.more)
		drain(&r.close)
		drain(&r.allow)
		drain(&r.deny)
		drain(&r.reply)
		r.choices.drain(gtx)
		drain(&r.pr)
		drain(&r.archive)
		drain(&r.settle)
		drain(&r.fold)
	}
	for i := range s.menuItem {
		drain(&s.menuItem[i])
	}
	for i := range s.groupItem {
		drain(&s.groupItem[i])
	}
	for i := range s.snoozeBtn {
		drain(&s.snoozeBtn[i])
	}
	for i := range s.sidebarBtn {
		drain(&s.sidebarBtn[i])
	}
	for i := range s.newMenuItem {
		drain(&s.newMenuItem[i])
	}
	for i := range s.loadModeItem {
		drain(&s.loadModeItem[i])
	}
	for _, c := range []*widget.Clickable{&s.detached, &s.settings, &s.skillshareBt, &s.loadModeBt, &s.newTab, &s.sessions, &s.upgrade, &s.undoBtn, &s.viewBtn, &s.reply.send, &s.loadHideBtn} {
		drain(c)
	}
	for _, c := range s.loadRowBtn {
		drain(c)
	}
}

// snapshot is the sidebar state input can change, to spot that it did.
func (s *Sidebar) snapshot() [8]string {
	return [8]string{s.menuWS, s.groupMenu, s.appearance, s.renaming, s.renamingGroup, s.anchor,
		fmt.Sprint(s.detachedOpen, s.loadMenuOpen, s.newMenuOpen, s.loadModeOpen, s.loadFocusKey, s.moveOpen, s.killArmed), fmt.Sprint(len(s.selected), s.expanded, s.folded)}
}

func (s *Sidebar) closeMenus() {
	s.menuWS, s.groupMenu, s.detachedOpen, s.loadMenuOpen, s.newMenuOpen, s.loadModeOpen, s.appearance, s.moveOpen, s.killArmed = "", "", false, false, false, false, "", false, ""
}

func (s *Sidebar) toggleMenu(id string) {
	open := s.menuWS != id
	s.closeMenus()
	if open {
		s.menuWS = id
	}
}

func (s *Sidebar) toggleGroupMenu(id string) {
	open := s.groupMenu != id && s.appearance != id
	s.closeMenus()
	if open {
		s.groupMenu = id
	}
}

// toggleSettled settles tab id, or unsettles it once settled, with the
// selection when id is part of it: the menu's Settle and the row's button.
func (s *Sidebar) toggleSettled(v *view, id string) {
	ws := v.st.Workspace(id)
	switch {
	case ws == nil:
	case ws.Settled.IsZero():
		s.shelve(v, id, "Settled", func(sh shelf) shelf { return sh.apply(verbSettle) })
	default:
		s.shelve(v, id, "Unsettled", func(sh shelf) shelf { sh.settled = false; return sh })
	}
}

// shelve moves the tabs a menu action on id applies to by change, and
// closes the menu.
func (s *Sidebar) shelve(v *view, id, what string, change func(shelf) shelf) {
	s.reshelve(v, s.targets(v, id), what, func(_ string, sh shelf) shelf { return change(sh) })
	s.closeMenus()
	clear(s.selected)
}

// tabOptions applies set to the options of tab id, or of the whole
// selection when id is part of it, and closes the menu.
func (s *Sidebar) tabOptions(v *view, id string, set func(*SetTabOptions)) {
	for _, t := range s.targets(v, id) {
		if ws := v.st.Workspace(t); ws != nil {
			o := SetTabOptions{WorkspaceID: t, Pinned: ws.Pinned, Color: ws.Color}
			set(&o)
			s.events = append(s.events, o)
		}
	}
	s.closeMenus()
	clear(s.selected)
}

// nearRows is the tabs whose rows, or sub-rows, were within a screen of
// the tree's view in the last frame, which alone can have taken input
// since: nil, for every tab, before the first frame, during a drag, while
// rows slide (elems hold where they land, not where they were drawn) and
// while the Detached tabs menu, whose tabs have no elems, is open.
func (s *Sidebar) nearRows() map[string]bool {
	if len(s.elems) == 0 || s.drag.active || s.sliding || s.detachedOpen || s.height <= 0 {
		return nil
	}
	lo, hi := s.list.Position.Offset-s.height, s.list.Position.Offset+2*s.height
	near := map[string]bool{}
	for _, e := range s.elems {
		if e.bot > lo && e.top < hi && (e.kind == 's' || e.kind == 'a') {
			near[e.id] = true
			if e.parent != "" {
				near[e.parent] = true
			}
		}
	}
	return near
}

// rowBusy reports whether tab id's row is in the middle of an input that
// must finish even off screen: a press, the focus, its menu, its name
// being edited, its reply box or its hover card.
func (s *Sidebar) rowBusy(gtx layout.Context, id string, r *rowState) bool {
	switch id {
	case s.menuWS, s.killArmed, s.renaming, s.replying, s.hover.shown, s.cardAt:
		return true
	}
	if gtx.Focused(&r.click) {
		return true
	}
	for _, c := range []*widget.Clickable{&r.click, &r.more, &r.close, &r.allow, &r.deny, &r.plan, &r.reply,
		&r.pr, &r.archive, &r.settle, &r.port, &r.fold, &r.kids, &r.choices.more} {
		if c.Pressed() {
			return true
		}
	}
	for i := range r.choices.btn {
		if r.choices.btn[i].Pressed() {
			return true
		}
	}
	return false
}

// choiceActivity is the activity whose buttons tab id's row draws, as
// answerClicks reads it.
func (s *Sidebar) choiceActivity(v *view, id string) *model.Activity {
	if v.agents[id] != nil {
		return nil
	}
	return v.ownActivity(id)
}
