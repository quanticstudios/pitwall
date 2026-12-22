package sidebar

import (
	"fmt"
	"image"
	"image/color"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

type menuEntry struct {
	c          *widget.Clickable
	icon, text string
	danger     bool   // red, like Delete
	off        bool   // muted and inert; hint says why
	sep        bool   // a divider above it
	sub        bool   // a chevron: hovering it opens a submenu
	swatches   string // the tab color row in place of an entry, with this color selected
	hint       string // muted text at the right edge
}

// menu is WorkspaceOverflowMenu with tab words plus the grouping actions. Move, new group
// and remove act on the whole selection when ws is part of it.
func (s *Sidebar) menu(gtx layout.Context, v *view, ws model.Workspace, anchor image.Rectangle) {
	th := v.th
	s.catcher(gtx)
	targets := s.targets(v, ws.ID)
	cur := v.groupOf(ws.ID)
	var groups []model.Project
	grouped := false
	for _, id := range targets {
		if g := v.groupOf(id); g != "" {
			grouped = true
		}
	}
	for _, p := range v.st.Projects {
		if p.ID != cur || len(targets) > 1 {
			groups = append(groups, p)
		}
	}
	newText := "New group"
	if len(targets) > 1 {
		newText = fmt.Sprintf("New group from %d tabs", len(targets))
	}
	var entries []menuEntry
	if resuming(v.st, ws.ID) {
		entries = append(entries, menuEntry{c: &s.menuItem[actCancelResume], icon: icX, text: "Cancel resume"})
	}
	if v.agent[ws.ID] != "" || asksForm(v.st, ws.ID) {
		entries = append(entries, menuEntry{c: &s.menuItem[actReply], icon: icReply, text: "Reply…"})
	}
	if s.Forks && s.forkPane(v.st, ws) != "" {
		entries = append(entries, menuEntry{c: &s.menuItem[actFork], icon: icGitBranch, text: "Fork"})
	}
	if s.Moves && MoveSource(v.st, ws, s.Pane) != "" {
		entries = append(entries, menuEntry{c: &s.menuItem[actMoveWorktree], icon: icFolderInput, text: "Move to worktree…"})
	}
	if pane, busy := RecapPane(v.st, ws.ID); s.Recap && pane != "" {
		e := menuEntry{c: &s.menuItem[actRecap], icon: icClock, text: "Restart from recap", off: busy}
		if busy {
			e.hint = "working"
		}
		entries = append(entries, e)
	}
	entries = append(entries, menuEntry{c: &s.menuItem[actNewBelow], icon: icPlus, text: "New tab below"}, menuEntry{c: &s.menuItem[actRename], icon: icPencil, text: "Rename tab"})
	pin := menuEntry{c: &s.menuItem[actPin], icon: icPin, text: "Pin tab"}
	if ws.Pinned {
		pin.icon, pin.text = icPinOff, "Unpin tab"
	}
	entries = append(entries, pin)
	pip := menuEntry{c: &s.menuItem[actPiP], icon: icPiP, text: "Picture in picture"}
	if s.PiP == ws.ID {
		pip.icon, pip.text = icX, "Close picture in picture"
	}
	entries = append(entries, pip)
	entries = append(entries, menuEntry{c: &s.menuItem[actSidebar], icon: icPanelLeft, text: "Sidebar", sub: true})
	if v.inbox && s.Shelves && (v.separate || v.rootOf[ws.ID] == "") { // a folded worker shares its parent's shelf
		if ws.SnoozedUntil.After(v.now) {
			entries = append(entries, menuEntry{c: &s.menuItem[actWake], icon: icClock, text: "Wake", hint: wakeText(v.now, ws.SnoozedUntil)})
		} else {
			entries = append(entries, menuEntry{c: &s.menuItem[actSnooze], icon: icClock, text: "Snooze", sub: true})
		}
		settle := menuEntry{c: &s.menuItem[actSettle], icon: icSettle, text: "Settle tab"}
		if !ws.Settled.IsZero() {
			settle.icon, settle.text = icUnsettle, "Unsettle tab"
		}
		entries = append(entries, settle)
	}
	entries = append(entries, menuEntry{swatches: "color:" + ws.Color})
	move := -1
	if len(groups) > 0 {
		move = len(entries)
		entries = append(entries, menuEntry{c: &s.menuItem[actMove], icon: icFolderInput, text: "Move to group", sub: true})
	}
	entries = append(entries, menuEntry{c: &s.menuItem[actNewGroup], icon: icFolderPlus, text: newText})
	if grouped {
		entries = append(entries, menuEntry{c: &s.menuItem[actUngroup], icon: icFolderMinus, text: "Remove from group"})
	}
	if n := folderCount(v.st, ws); n > 0 {
		entries = append(entries, menuEntry{c: &s.menuItem[actGroupFolder], icon: projectIcon("folder"),
			text: "Group tabs in " + baseName(ws.RepoRoot), hint: fmt.Sprint(n)})
	}
	_, git := v.st.Stats[ws.ID]
	if git {
		diff, pr := ReviewBlocked(v.st, ws, s.GH)
		entries = append(entries, menuEntry{c: &s.menuItem[actDiff], icon: icFileDiff, text: "View diff", sep: true, off: diff != "", hint: diff})
		if p, ok := v.st.PRs[ws.ID]; ok && p.State != model.PRClosed {
			entries = append(entries, s.prEntries(v, ws, p)...)
		} else if v.st.Stats[ws.ID].Compare != "" {
			entries = append(entries, menuEntry{c: &s.menuItem[actCompare], icon: icExternal, text: "Open compare page"})
		} else {
			entries = append(entries, menuEntry{c: &s.menuItem[actPR], icon: icGitPullRequest, text: "Create pull request", off: pr != "", hint: pr})
		}
		entries = append(entries, s.opinionEntries(v, ws)...)
		if s.offersAllowWeb(ws) {
			e := menuEntry{c: &s.menuItem[actAllowWeb], icon: icExternal, text: "Allow web access"}
			if ws.TrustLost != "" {
				e.hint = "folder changed"
			}
			entries = append(entries, e)
		}
	}
	if s.MergeGreen && ws.AutoMerge.On && !(git && v.st.PRs[ws.ID].State == model.PROpen) {
		entries = append(entries, s.mergeGreenEntry(v, ws)) // it can always be turned off
	}
	if s.MergeGreen && mergeGreenAlert(ws.AutoMerge) {
		entries = append(entries, menuEntry{c: &s.menuItem[actClearGreen], icon: icCircleAlert, text: "Clear merge alert"})
	}
	if e, ok := s.councilEntry(ws, !git); ok {
		entries = append(entries, e)
	}
	if s.CloseDoneWorkers && hasFinishedWorkers(v.st, ws.ID) {
		entries = append(entries, menuEntry{c: &s.menuItem[actCloseDoneWorkers], icon: icCheck, text: "Close finished workers", sep: true})
	}
	entries = append(entries,
		menuEntry{c: &s.menuItem[actDetach], icon: icDetach, text: "Detach tab", sep: true},
		menuEntry{c: &s.menuItem[actClose], icon: icX, text: "Close tab"})
	if ws.WorktreeRoot != "" { // only a worktree pitwall made has a folder to delete
		entries = append(entries, menuEntry{c: &s.menuItem[actDelete], icon: icTrash, text: "Delete…", danger: true})
	}
	s.hoverSubmenu(gtx.Now, entries)
	at, tops := s.menuList(gtx, th, anchor, entries)
	if !s.moveOpen {
		return
	}
	sub := slices.IndexFunc(entries, func(e menuEntry) bool { return e.c == &s.menuItem[s.flyAct] })
	if sub < 0 {
		return
	}
	if s.flyAct == actSidebar {
		cur, marked := commonSidebarMode(targets, s.TabSidebar)
		s.sidebarFlyout(gtx, th, anchor, at, tops[sub], cur, marked)
		return
	}
	if s.flyAct == actSnooze {
		s.presets = snoozePresets(v.now)
		var rows []flyRow
		for i, p := range s.presets {
			rows = append(rows, flyRow{c: &s.snoozeBtn[i], icon: icClock, iconCol: th.Muted, text: p.label, hint: p.when})
		}
		s.flyout(gtx, th, anchor, at, tops[sub], rows)
		return
	}
	if move < 0 {
		return
	}
	for id := range s.moveBtn {
		if !slices.ContainsFunc(groups, func(p model.Project) bool { return p.ID == id }) {
			delete(s.moveBtn, id)
		}
	}
	var rows []flyRow
	for _, g := range groups {
		c := s.moveBtn[g.ID]
		if c == nil {
			c = &widget.Clickable{}
			s.moveBtn[g.ID] = c
		}
		rows = append(rows, flyRow{c: c, icon: projectIcon(g.Icon), iconCol: th.ProjectColor(g.Color), text: g.Name})
	}
	s.flyout(gtx, th, anchor, at, tops[move], rows)
}

// offersAllowWeb is whether ws's menu has Allow web access: a repo top's
// tab, a chat's included, the daemon does not trust for web access. The
// daemon decides whether the folder is the top; this only hides the item
// in a folder below it.
//
// shortcut: equal last names stand for "the top through a symlink"
// (RepoRoot is git's resolved path); a subfolder named as its repo still
// shows the item and the daemon refuses it with the reason.
func (s *Sidebar) offersAllowWeb(ws model.Workspace) bool {
	return s.AllowWeb && ws.Trust == nil && ws.Path != "" && ws.RepoRoot != "" && filepath.Base(ws.Path) == filepath.Base(ws.RepoRoot)
}

// flyRow is one entry of a menu's flyout.
type flyRow struct {
	c          *widget.Clickable
	icon       string
	iconCol    color.NRGBA
	text, hint string
}

var sidebarOptions = [3]struct {
	mode  string
	label string
}{
	{SidebarInherit, "Same as window"},
	{SidebarOpen, "Open"},
	{SidebarClosed, "Closed"},
}

// hoverSubmenu opens a submenu flyout when its entry is hovered and closes
// it when another entry is hovered.
func (s *Sidebar) hoverSubmenu(now time.Time, entries []menuEntry) {
	was, wasAct := s.moveOpen, s.flyAct
	for _, e := range entries {
		if e.c != nil && e.c.Hovered() {
			s.moveOpen = e.sub
			if e.sub {
				s.flyAct = s.subAct(e.c)
			}
		}
	}
	if s.moveOpen && (!was || wasAct != s.flyAct) {
		s.subAt = now
	}
}

func normalizeSidebarMode(m string) string {
	if m == SidebarOpen || m == SidebarClosed {
		return m
	}
	return SidebarInherit
}

// commonSidebarMode returns the sidebar mode shared by every id in targets,
// or ("", false) when targets is empty or its entries disagree.
func commonSidebarMode(targets []string, modes map[string]string) (string, bool) {
	if len(targets) == 0 {
		return "", false
	}
	first := normalizeSidebarMode(modes[targets[0]])
	for _, id := range targets[1:] {
		if normalizeSidebarMode(modes[id]) != first {
			return "", false
		}
	}
	return first, true
}

func (s *Sidebar) sidebarFlyoutRows(th *theme.Theme, cur string, marked bool) []flyRow {
	rows := make([]flyRow, len(sidebarOptions))
	for i, opt := range sidebarOptions {
		icon, col := "", th.Muted
		if marked && opt.mode == cur {
			icon, col = icCheck, th.Primary
		}
		rows[i] = flyRow{c: &s.sidebarBtn[i], icon: icon, iconCol: col, text: opt.label}
	}
	return rows
}

func (s *Sidebar) sidebarFlyout(gtx layout.Context, th *theme.Theme, anchor image.Rectangle, at image.Point, top int, cur string, marked bool) {
	s.flyout(gtx, th, anchor, at, top, s.sidebarFlyoutRows(th, cur, marked))
}

// subAct is the action of the menu entry c that has a flyout.
func (s *Sidebar) subAct(c *widget.Clickable) int {
	switch c {
	case &s.menuItem[actSnooze]:
		return actSnooze
	case &s.menuItem[actSidebar], &s.groupItem[groupActSidebar]:
		return actSidebar
	}
	return actMove
}

// flyout draws rows beside the menu at at, level with its entry at top.
func (s *Sidebar) flyout(gtx layout.Context, th *theme.Theme, anchor image.Rectangle, at image.Point, top int, rows []flyRow) {
	w := gtx.Dp(220)
	sw, itemH, p := gtx.Dp(200), gtx.Dp(32), gtx.Dp(4)
	if s.flyAct == actSnooze {
		sw = gtx.Dp(220)
	}
	size := image.Pt(sw, 2*p+len(rows)*itemH)
	// Beside the menu, level with its entry.
	row := image.Rectangle{Min: at.Add(image.Pt(0, top-p)), Max: at.Add(image.Pt(w, top-p+itemH))}
	sub := kit.Place(row.Add(anchor.Min), size, s.bounds(), kit.Beside, gtx.Dp(2), gtx.Dp(8)).Sub(anchor.Min)
	defer op.Offset(sub).Push(gtx.Ops).Pop()
	defer s.popIn(gtx, s.subAt, size)()
	floatingSurface(gtx, th, size)
	s.blockClicks(gtx, size)
	fly := make([]*widget.Clickable, len(rows))
	defer s.noteFlyout(fly)
	for i, r := range rows {
		fly[i] = r.c
		s.menuRow(gtx, th, r.c, image.Pt(p, p+i*itemH), image.Pt(sw-2*p, itemH), r.icon, r.iconCol, r.text, th.Fg, r.hint, false)
	}
}

// resuming reports whether an agent of tab ws resumes after a usage limit.
func resuming(st *model.State, ws string) bool {
	return slices.ContainsFunc(st.Activities, func(a model.Activity) bool { return a.WorkspaceID == ws && !a.Resumes.IsZero() })
}

// menuList draws entries as a menu placed "bottom end" under anchor, the
// trigger's rect in the sidebar, which the drawing's origin is the top left
// of. It flips above when there is no room below. It returns the menu's
// top left and each entry's top inside it.
func (s *Sidebar) menuList(gtx layout.Context, th *theme.Theme, anchor image.Rectangle, entries []menuEntry) (image.Point, []int) {
	w, itemH, p, sepH := gtx.Dp(220), gtx.Dp(32), gtx.Dp(4), gtx.Dp(9)
	tops := make([]int, len(entries))
	y := p
	for i, e := range entries {
		if e.sep {
			y += sepH
		}
		tops[i] = y
		y += itemH
	}
	s.noteMenu(entries)
	size := image.Pt(w, y+p)
	at := kit.Place(anchor, size, s.bounds(), kit.BelowEnd, gtx.Dp(4), gtx.Dp(8)).Sub(anchor.Min)
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer s.popIn(gtx, s.menuAt, size)()
	floatingSurface(gtx, th, size)

	s.blockClicks(gtx, size)
	for i, e := range entries {
		if e.sep {
			sy := tops[i] - sepH/2 - 1
			paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceSecondary, th.Border, 0.9), clip.Rect{Min: image.Pt(p+gtx.Dp(4), sy), Max: image.Pt(w-p-gtx.Dp(4), sy+1)}.Op())
		}
		col, iconCol := th.Fg, th.Muted
		switch {
		case e.danger:
			col, iconCol = th.Red, th.Red
		case e.off:
			col, iconCol = th.Muted, theme.Mix(th.SurfaceSecondary, th.Muted, 0.6)
		}
		if e.swatches != "" {
			s.swatchRow(gtx, th, image.Pt(p, tops[i]), image.Pt(w-2*p, itemH), strings.TrimPrefix(e.swatches, "color:"))
			continue
		}
		s.menuRow(gtx, th, e.c, image.Pt(p, tops[i]), image.Pt(w-2*p, itemH), e.icon, iconCol, e.text, col, e.hint, e.off)
		if e.sub {
			off := op.Offset(image.Pt(w-gtx.Dp(28), tops[i]+(itemH-gtx.Dp(14))/2)).Push(gtx.Ops)
			drawIcon(gtx, icChevronRight, gtx.Dp(14), th.Muted, 0)
			off.Pop()
		}

	}
	return at, tops
}

// swatchRow is the tab menu's color row: none, then tabColorIDs, with cur
// ringed.
func (s *Sidebar) swatchRow(gtx layout.Context, th *theme.Theme, at, size image.Point, cur string) {
	s.swatches(gtx, th, at, size, cur, &s.tabColor)
}

// swatches draws a color row with the clickables cs.
func (s *Sidebar) swatches(gtx layout.Context, th *theme.Theme, at, size image.Point, cur string, cs *[len(tabColorIDs)]widget.Clickable) {
	defer op.Offset(at).Push(gtx.Ops).Pop()
	sw, d := gtx.Dp(20), gtx.Dp(14)
	gap := (size.X - gtx.Dp(16) - len(tabColorIDs)*sw) / (len(tabColorIDs) - 1)
	for i, id := range tabColorIDs {
		c := &cs[i]
		off := op.Offset(image.Pt(gtx.Dp(8)+i*(sw+gap), (size.Y-sw)/2)).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Exact(image.Pt(sw, sw))
		clickable(g, c, func(gtx layout.Context) layout.Dimensions {
			r := image.Rect(0, 0, sw, sw)
			if c.Hovered() {
				paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.Ellipse(r).Op(gtx.Ops))
			}
			if id == cur {
				paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceSecondary, th.Fg, 0.7), clip.Stroke{Path: clip.Ellipse(r).Path(gtx.Ops), Width: 1}.Op())
			}
			o := (sw - d) / 2
			dot := image.Rect(o, o, o+d, o+d)
			if id == "" { // none: an empty ring with a slash
				paint.FillShape(gtx.Ops, th.Muted, clip.Stroke{Path: clip.Ellipse(dot).Path(gtx.Ops), Width: 1}.Op())
				var p clip.Path
				p.Begin(gtx.Ops)
				p.MoveTo(f32.Pt(float32(o+d)-2, float32(o)+2))
				p.LineTo(f32.Pt(float32(o)+2, float32(o+d)-2))
				paint.FillShape(gtx.Ops, th.Muted, clip.Stroke{Path: p.End(), Width: 1}.Op())
			} else {
				paint.FillShape(gtx.Ops, th.ProjectColor(id), clip.Ellipse(dot).Op(gtx.Ops))
			}
			return layout.Dimensions{Size: r.Size()}
		})
		off.Pop()
	}
}

// menuRow draws one entry; an off one has no hover fill.
func (s *Sidebar) menuRow(gtx layout.Context, th *theme.Theme, c *widget.Clickable, at, size image.Point, icon string, iconCol color.NRGBA, text string, col color.NRGBA, hint string, off bool) {
	defer op.Offset(at).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Exact(size)
	clickable(gtx, c, func(gtx layout.Context) layout.Dimensions {
		if (c.Hovered() || s.keyed(c)) && !off {
			paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(8)).Op(gtx.Ops))
		}
		if gtx.Focused(c) {
			g := gtx.Dp(3)
			kit.FocusRing(gtx, th, image.Rectangle{Max: size}.Inset(g), gtx.Dp(8)-g)
		}
		gtx.Constraints = layout.Exact(image.Pt(size.X-gtx.Dp(16), size.Y))
		defer op.Offset(image.Pt(gtx.Dp(8), 0)).Push(gtx.Ops).Pop()
		items := []item{
			{w: func(gtx layout.Context) layout.Dimensions { return drawIcon(gtx, icon, gtx.Dp(14), iconCol, 0) }},
			{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Body), col, text)
			}},
		}
		if hint != "" {
			items = append(items, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, medium(th.UIFont), th.Sp(theme.Small), th.Muted, hint)
			}})
		}
		hrow(gtx, size.Y, gtx.Dp(8), items...)
		return layout.Dimensions{Size: size}
	})
}

// ReviewBlocked says why tab ws cannot show its diff, or open a pull
// request, "" when it can, in a few words for the menu's right edge. gh is
// whether the gh CLI is installed.
func ReviewBlocked(st *model.State, ws model.Workspace, gh bool) (diff, pr string) {
	bs := st.Stats[ws.ID]
	switch {
	case bs.Base == "" && bs.MergeStatus != "":
		diff = "restart daemon" // one before proto.Level 2 sends no Base
	case bs.Base == "":
		diff = "no base branch"
	}
	base := gitstat.BranchName(bs.Base)
	switch {
	case diff != "":
		pr = diff
	case !gh:
		pr = "no gh CLI"
	case ws.Branch == "":
		pr = "no branch"
	case ws.Branch == base:
		pr = "on " + base
	case bs.Ahead == 0:
		pr = "no commits"
	}
	return diff, pr
}

// catcher covers the whole window under a popover so a click anywhere else
// closes it.
func (s *Sidebar) catcher(gtx layout.Context) {
	const far = 1 << 16
	defer clip.Rect{Min: image.Pt(-far, -far), Max: image.Pt(far, far)}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &s.dismiss)
}

// blockClicks keeps a click on a popover's body, between its buttons, from
// reaching the catcher underneath and closing it.
func (s *Sidebar) blockClicks(gtx layout.Context, size image.Point) {
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &s.popover)
}

// appearanceOf is p's icon and color with aide's defaults filled in.
func appearanceOf(p model.Project) (icon, color string) {
	icon, color = p.Icon, p.Color
	if icon == "" {
		icon = "folder"
	}
	if color == "" {
		color = "neutral"
	}
	return icon, color
}

// appearanceMenu is ProjectOverflowMenu without the icon search and the
// setup entry: a 7-column icon grid and aide's color row, placed under
// anchor, the trigger's rect in the sidebar, kept inside the window. A
// group with a repo gets the repo's icon as the grid's first tile.
func (s *Sidebar) appearanceMenu(gtx layout.Context, v *view, p model.Project, anchor image.Rectangle) {
	th := v.th
	s.catcher(gtx)
	icon, col := appearanceOf(p)
	repo := s.repoTile(v, p)
	first := 0 // the grid index of projectIcons[0]
	if repo != nil {
		first = 1
		if p.Icon == "" {
			icon = "" // the repo's tile is the one picked, not the folder
		}
	}
	w, pad, gap := gtx.Dp(320), gtx.Dp(10), gtx.Dp(4)
	inner := w - 2*pad
	cell, sw := gtx.Dp(32), gtx.Dp(24)
	const cols = 7
	rows := (first + len(projectIcons) + cols - 1) / cols
	perRow := max(1, (inner+gap)/(sw+gap))
	colorRows := (len(projectColorIDs) + perRow - 1) / perRow
	labelH := gtx.Dp(16)
	gridH := rows*(cell+gap) - gap
	colorH := colorRows*(sw+gap) - gap
	size := image.Pt(w, pad+labelH+gtx.Dp(8)+gridH+gtx.Dp(12)+labelH+gtx.Dp(8)+colorH+pad)

	at := kit.Place(anchor, size, s.bounds(), kit.BelowEnd, gtx.Dp(4), gtx.Dp(8)).Sub(anchor.Min)
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer s.popIn(gtx, s.menuAt, size)()
	floatingSurface(gtx, th, size)
	s.blockClicks(gtx, size)

	section := func(y int, text string) {
		off := op.Offset(image.Pt(pad+gtx.Dp(4), y)).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Exact(image.Pt(inner, labelH))
		hrow(g, labelH, 0, item{w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, medium(th.UIFont), th.Sp(theme.Caption), th.Muted, text)
		}})
		off.Pop()
	}
	y := pad
	section(y, "Icon")
	y += labelH + gtx.Dp(8)
	colW := (inner - (cols-1)*gap) / cols
	for i := range first + len(projectIcons) {
		c, selected, glyph := &s.repoIcon, icon == "", func(gtx layout.Context, _ color.NRGBA) layout.Dimensions {
			return repo.draw(gtx, gtx.Dp(14))
		}
		if i >= first {
			ic := projectIcons[i-first]
			c, selected = &s.iconBtn[i-first], ic.name == icon
			glyph = func(gtx layout.Context, fg color.NRGBA) layout.Dimensions {
				return drawIcon(gtx, ic.d, gtx.Dp(14), fg, 0)
			}
		}
		at := image.Pt(pad+(i%cols)*(colW+gap), y+(i/cols)*(cell+gap))
		off := op.Offset(at).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Exact(image.Pt(cell, cell))
		clickable(g, c, func(gtx layout.Context) layout.Dimensions {
			r := image.Rect(0, 0, cell, cell)
			fg := theme.Mix(th.SurfaceSecondary, th.Fg, 0.85)
			switch {
			case selected:
				bg := th.SelectedBg
				paint.FillShape(gtx.Ops, bg, clip.UniformRRect(r, gtx.Dp(8)).Op(gtx.Ops))
				kit.Border(gtx, r, gtx.Dp(8), 1, theme.Mix(bg, th.Primary, 0.5))
				fg = th.Primary
			case c.Hovered():
				paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(r, gtx.Dp(8)).Op(gtx.Ops))
				fg = th.Fg
			}
			return drawCentered(gtx, cell, func(gtx layout.Context) layout.Dimensions { return glyph(gtx, fg) })
		})
		off.Pop()
	}
	y += gridH + gtx.Dp(12)
	section(y, "Color")
	y += labelH + gtx.Dp(8)
	for i, id := range projectColorIDs {
		c := &s.colorBtn[i]
		at := image.Pt(pad+(i%perRow)*(sw+gap), y+(i/perRow)*(sw+gap))
		off := op.Offset(at).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Exact(image.Pt(sw, sw))
		clickable(g, c, func(gtx layout.Context) layout.Dimensions {
			r := image.Rect(0, 0, sw, sw)
			if c.Hovered() {
				paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.Ellipse(r).Op(gtx.Ops))
			}
			if id == col {
				paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceSecondary, th.Fg, 0.7), clip.Stroke{Path: clip.Ellipse(r).Path(gtx.Ops), Width: 1}.Op())
			}
			d := gtx.Dp(16)
			o := (sw - d) / 2
			paint.FillShape(gtx.Ops, th.ProjectColor(id), clip.Ellipse(image.Rect(o, o, o+d, o+d)).Op(gtx.Ops))
			return layout.Dimensions{Size: r.Size()}
		})
		off.Pop()
	}
}

// floatingSurface is aide's .floating-surface: popover fill, a 1px
// border-strong ring and an inset top highlight, rounded-lg.
func floatingSurface(gtx layout.Context, th *theme.Theme, size image.Point) {
	r := gtx.Dp(theme.RadiusPopover)
	rect := image.Rectangle{Max: size}
	kit.Surface(gtx, rect.Inset(-1), r+1, kit.Floating, th.BorderStrong, th.SurfaceSecondary)
	hl := clip.UniformRRect(rect, r).Push(gtx.Ops)
	paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceSecondary, th.Fg, 0.06), clip.Rect{Min: image.Pt(r, 0), Max: image.Pt(size.X-r, 1)}.Op())
	hl.Pop()
}

// bounds is the window in sidebar coordinates, for placing popovers.
func (s *Sidebar) bounds() image.Rectangle {
	w := s.Window.X
	if w == 0 {
		w = 1 << 16
	}
	return image.Rect(0, 0, w, s.height)
}

// popIn eases a popover of size at the drawing's origin in from at.
func (s *Sidebar) popIn(gtx layout.Context, at time.Time, size image.Point) func() {
	return kit.PopIn(gtx, anim.At(gtx, at, anim.Menu), image.Rectangle{Max: size}, -4)
}

// noteMenus starts a menu's entrance when the open one changes.
func (s *Sidebar) noteMenus(now time.Time) {
	k := fmt.Sprint(s.menuWS, "\x00", s.groupMenu, "\x00", s.appearance, "\x00", s.detachedOpen, "\x00", s.loadMenuOpen, "\x00", s.newMenuOpen, "\x00", s.loadModeOpen)
	if k != s.menuKey {
		s.menuKey, s.menuAt = k, now
	}
}

// folderCount is how many ungrouped tabs, detached ones included, share

// ws's RepoRoot: the ones "Group tabs in" would move.
func folderCount(st *model.State, ws model.Workspace) int {
	if ws.RepoRoot == "" {
		return 0
	}
	groups := map[string]bool{}
	for _, p := range st.Projects {
		groups[p.ID] = true
	}
	n := 0
	for _, w := range st.Workspaces {
		if w.RepoRoot == ws.RepoRoot && !groups[w.ProjectID] {
			n++
		}
	}
	return n
}

func baseName(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 && i < len(p)-1 {
		return p[i+1:]
	}
	return p
}

// hasFinishedWorkers matches the daemon's closeDoneWorkers: parent's own
// workers and the ones that hang under it.
func hasFinishedWorkers(st *model.State, parent string) bool {
	for _, w := range st.Workspaces {
		if (w.Parent == parent || st.Root(w) == parent) && st.FinishedWorker(w) {
			return true
		}
	}
	return false
}
