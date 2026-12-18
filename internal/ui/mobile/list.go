package mobile

import (
	"cmp"
	"context"
	"fmt"
	"image"
	"image/color"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// listView is the start screen: the large-title header, the Tabs/Agents/Usage
// sheet, the floating quick-start pill box and the pill bottom bar.
type listView struct {
	sessions, settings, retry, newTab widget.Clickable
	menuBtn, searchBtn, moreBtn       widget.Clickable
	collapsedTitle                    widget.Clickable
	waitingBtn                        widget.Clickable
	moreMachines, moreFilter, moreNew widget.Clickable
	moreAdd                           widget.Clickable
	// menu is the open menu: "sessions", "more", or "" for none.
	menu            string
	scrim           widget.Clickable
	rows            map[string]*widget.Clickable // session menu, group headers, machine headers
	tabBtns         map[string]*tabRowButtons    // per workspace id
	folded          map[string]bool              // collapsed groups, by project id
	unfoldedWorkers map[string]bool              // roots whose workers show, by workspace id
	add             widget.Clickable
	note            string // why answering a row failed, or a machine left
	notePane        string
	noteAt          int64
	noteUntil       time.Time
	// restarting are the tabs whose Restart is on its way, by State id.
	restarting map[string]bool
	// feed shows the Agents feed (triage.go) in place of the tree; the
	// bottom navigation bar switches it.
	feed bool
	// usage shows the Usage tab (usage.go) in place of the tree.
	usage                     bool
	fleet                     widget.Clickable // the Fleet bar
	tabsTab, agents, usageTab widget.Clickable

	tabsList               layout.List
	lastMachine            string // machine id of the section last touched on Tabs
	search                 widget.Editor
	searchBox, searchClear widget.Clickable
	searching              bool
	prompt                 widget.Editor
	promptAdd, promptBox   widget.Clickable
	promptSend             widget.Clickable
}

type tabRowButtons struct {
	open, allow, deny, restart widget.Clickable
	workers                    widget.Clickable // folds the tab's workers
}

func (l *listView) btn(id string) *widget.Clickable {
	if l.rows == nil {
		l.rows = map[string]*widget.Clickable{}
	}
	b := l.rows[id]
	if b == nil {
		b = new(widget.Clickable)
		l.rows[id] = b
	}
	return b
}

func (l *listView) tabBtn(id string) *tabRowButtons {
	if l.tabBtns == nil {
		l.tabBtns = map[string]*tabRowButtons{}
	}
	b := l.tabBtns[id]
	if b == nil {
		b = new(tabRowButtons)
		l.tabBtns[id] = b
	}
	return b
}

// rowH is a list row's height in the app's zoomed dp: 48dp once zoomed.
// navBarH is kept for reference; bottomNav draws in real dp at bottomNavH.
const (
	rowH    unit.Dp = 35
	navBarH unit.Dp = 44
)

func (a *App) listLayout(gtx C) {
	gtx = realDp(gtx)
	th, l := a.th, &a.list
	l.expireNote(gtx.Now, l.noteAt, true)
	if !l.noteUntil.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: l.noteUntil})
	}
	if l.sessions.Clicked(gtx) && (len(a.st.Sessions) > 1 || a.many()) {
		l.menu = "sessions"
	}
	if l.menuBtn.Clicked(gtx) || l.collapsedTitle.Clicked(gtx) {
		l.menu = "sessions"
	}
	if l.moreBtn.Clicked(gtx) {
		l.menu = "more"
	}
	if l.searchBtn.Clicked(gtx) {
		if l.feed {
			a.triage.searching = !a.triage.searching
			a.triage.search.SingleLine = true
			a.triage.search.SetText("")
			a.triage.list.Position = layout.Position{}
			focusSearch(gtx, &a.triage.search, a.triage.searching)
		} else if !l.usage {
			l.searching = !l.searching
			l.search.SingleLine = true
			l.search.SetText("")
			l.tabsList.Position = layout.Position{}
			focusSearch(gtx, &l.search, l.searching)
		}
	}
	if l.waitingBtn.Clicked(gtx) {
		l.feed, l.usage, l.menu = true, false, ""
	}
	if l.settings.Clicked(gtx) {
		a.machines, l.menu = true, ""
		a.mach = machinesView{}
	}
	if l.newTab.Clicked(gtx) {
		l.menu = ""
		a.openNew()
	}
	if !a.keyboardOpen {
		if l.tabsTab.Clicked(gtx) {
			l.feed, l.usage = false, false
		}
		if l.agents.Clicked(gtx) {
			l.feed, l.usage = true, false
		}
		if l.usageTab.Clicked(gtx) {
			l.feed, l.usage = false, true
			a.readUsage()
		}
	}
	shown := a.shown()
	if l.retry.Clicked(gtx) && shown != nil {
		shown.conn.Retry()
	}
	searchOn := l.feed && a.triage.searching || !l.feed && !l.usage && l.searching
	if l.menu != "" || searchOn {
		// Back, or Esc on a desktop, closes the menu, then the search. With
		// neither open it goes unread, so Android leaves the app.
		for {
			ev, ok := gtx.Event(key.Filter{Name: key.NameBack}, key.Filter{Name: key.NameEscape})
			if !ok {
				break
			}
			if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
				switch {
				case l.menu != "":
					l.menu = ""
				case l.feed:
					a.triage.searching = false
					a.triage.search.SetText("")
				default:
					l.searching = false
					l.search.SetText("")
				}
			}
		}
	}
	title, sub, trail := a.listHeaderParts()
	var titleClick *widget.Clickable
	if !l.usage {
		titleClick = &l.collapsedTitle
	}
	shellCollapsible(gtx, th, collapsibleShell{
		title:      title,
		sub:        sub,
		titleClick: titleClick,
		lead: func(gtx C) D {
			return topRoundButton(gtx, th, &l.menuBtn, "Sessions and machines", shellMenuIcon)
		},
		trail: trail,
		banners: func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.updateLine(zoomedDp(gtx)) }),
				layout.Rigid(func(gtx C) D { return a.updateProgress(zoomedDp(gtx)) }),
				layout.Rigid(func(gtx C) D { return a.offlineLine(zoomedDp(gtx)) }),
				layout.Rigid(func(gtx C) D { return a.fleetBar(zoomedDp(gtx)) }),
			)
		},
		body: func(gtx C, headPad int) int {
			if l.usage {
				if headPad > 0 {
					defer op.Offset(image.Pt(0, headPad)).Push(gtx.Ops).Pop()
					gtx.Constraints.Max.Y = max(gtx.Constraints.Max.Y-headPad, 0)
					gtx.Constraints.Min.Y = min(gtx.Constraints.Min.Y, gtx.Constraints.Max.Y)
				}
				a.usageLayout(zoomedDp(gtx))
				return 0
			}
			_, scrollPx := a.listSheetBody(gtx, headPad)
			return scrollPx
		},
		bottom: a.bottomNav,
	})
	switch l.menu {
	case "sessions":
		a.sessionMenu(gtx)
	case "more":
		a.moreMenu(gtx)
	}
}

// listSheetBody draws the Agents or Tabs scrollable list inside the sheet,
// with the fade and floating pill quick-start box pinned to the bottom, and
// returns the scroll offset through headPad.
func (a *App) listSheetBody(gtx C, headPad int) (D, int) {
	th, l := a.th, &a.list
	showPrompt := len(a.newLinks()) > 0
	targetID, targetName := a.targetNewMachine()
	placeholder := "Start an agent"
	if !l.feed {
		if targetName != "" {
			placeholder = "New tab on " + targetName
		} else {
			placeholder = "New tab"
		}
	}
	var openNew bool
	var scrollPx int
	full := gtx.Constraints.Max
	d := layout.Stack{}.Layout(gtx,
		layout.Stacked(func(gtx C) D {
			gtx.Constraints = layout.Exact(full)
			if l.feed {
				_, scrollPx = a.triageBody(gtx, showPrompt, headPad)
			} else {
				_, scrollPx = a.tabsBody(gtx, showPrompt, headPad)
			}
			return D{Size: full}
		}),
		layout.Expanded(func(gtx C) D {
			if !showPrompt {
				return D{}
			}
			return layout.S.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min = image.Point{}
				m := op.Record(gtx.Ops)
				var boxD D
				boxD, openNew = floatingPromptBox(gtx, th, &l.promptAdd, &l.promptBox, &l.promptSend, &l.prompt, placeholder)
				call := m.Stop()
				fadeGtx := gtx
				fadeGtx.Constraints.Max.Y = boxD.Size.Y + gtx.Dp(44)
				bottomFade(fadeGtx, th, 96)
				o := op.Offset(image.Pt(0, fadeGtx.Constraints.Max.Y-boxD.Size.Y)).Push(gtx.Ops)
				call.Add(gtx.Ops)
				o.Pop()
				return D{Size: fadeGtx.Constraints.Max}
			})
		}),
	)
	if openNew {
		brief := strings.TrimSpace(l.prompt.Text())
		l.prompt.SetText("")
		machine := ""
		if !l.feed {
			machine = targetID
		}
		a.openNewWith(machine, brief)
	}
	return d, scrollPx
}

// targetNewMachine returns the machine ID and name for the Tabs floating box:
// the section last touched if it can start a tab, else the first such machine.
func (a *App) targetNewMachine() (id, name string) {
	ls := a.newLinks()
	if len(ls) == 0 {
		return "", ""
	}
	if a.list.lastMachine != "" {
		for _, l := range ls {
			if l.m.ID == a.list.lastMachine {
				return l.m.ID, l.m.Name
			}
		}
	}
	return ls[0].m.ID, ls[0].m.Name
}

// needsYouCount returns the total number of tabs waiting on you across every
// session, shown as the Agents badge in the bottom navigation bar.
func (a *App) needsYouCount() int {
	return a.requestCount("", "")
}

func (a *App) requestCount(session, machine string) int {
	n := 0
	for _, w := range a.st.Workspaces {
		if session != "" && w.SessionID != session {
			continue
		}
		m, t, ok := a.fleet.Tab(w.ID)
		if ok && (machine == "" || m.ID == machine) && a.group(m.ID, t) == needsYou {
			n++
		}
	}
	return n
}

// bottomNav is the list screen's bottom navigation bar switching between Tabs,
// Agents and Usage, marking the active tab with a SurfaceElevated pill and
// keeping the red needs-you count badge on Agents. Hidden while the soft
// keyboard is open.
func (a *App) bottomNav(gtx C) D {
	if a.keyboardOpen {
		return D{}
	}
	th, l := a.th, &a.list
	n := a.needsYouCount()
	h := gtx.Dp(bottomNavH)
	paint.FillShape(gtx.Ops, th.Surface, clip.Rect{Max: image.Pt(gtx.Constraints.Max.X, h)}.Op())
	tab := func(c *widget.Clickable, on bool, iconName, s string, count int) layout.FlexChild {
		return layout.Flexed(1, func(gtx C) D {
			return c.Layout(gtx, func(gtx C) D {
				semantic.LabelOp(s).Add(gtx.Ops)
				pointer.CursorPointer.Add(gtx.Ops)
				slotW := gtx.Constraints.Max.X
				pillW := min(slotW-gtx.Dp(4), gtx.Dp(92))
				pillH := gtx.Dp(52)
				pillR := gtx.Dp(26)
				pillRect := image.Rect((slotW-pillW)/2, (h-pillH)/2, (slotW+pillW)/2, (h+pillH)/2)
				col := th.Muted
				w := font.Medium
				switch {
				case on:
					col = th.Fg
					w = font.SemiBold
					fill := th.SurfaceElevated
					if c.Pressed() {
						fill = theme.Mix(fill, th.Fg, 0.08)
					}
					paint.FillShape(gtx.Ops, fill, clip.UniformRRect(pillRect, pillR).Op(gtx.Ops))
				case c.Pressed():
					paint.FillShape(gtx.Ops, th.Pressed, clip.UniformRRect(pillRect, pillR).Op(gtx.Ops))
				}
				g := gtx
				g.Constraints = layout.Exact(image.Pt(slotW, h))
				layout.Center.Layout(g, func(gtx C) D {
					gtx.Constraints.Min = image.Point{}
					return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							is := gtx.Dp(21)
							d := sidebar.Icon(gtx, iconName, is, col)
							if count > 0 {
								m := op.Record(gtx.Ops)
								shellBadge(gtx, th, count, true)
								call := m.Stop()
								off := op.Offset(image.Pt(is-gtx.Dp(2), -gtx.Dp(4))).Push(gtx.Ops)
								call.Add(gtx.Ops)
								off.Pop()
							}
							return d
						}),
						layout.Rigid(layout.Spacer{Height: 3}.Layout),
						layout.Rigid(func(gtx C) D {
							return label(gtx, th, weight(th.UIFont, w), 12, col, 1, s)
						}),
					)
				})
				return D{Size: image.Pt(slotW, h)}
			})
		})
	}
	return layout.Inset{Left: 20, Right: 20}.Layout(gtx, func(gtx C) D {
		return layout.Flex{}.Layout(gtx,
			tab(&l.tabsTab, !l.feed && !l.usage, "layers", "Tabs", 0),
			tab(&l.agents, l.feed, "bot", "Agents", n),
			tab(&l.usageTab, l.usage, "gauge", "Usage", 0),
		)
	})
}

// listHeaderParts builds the title, subtitle row (session chip and waiting
// count), and trailing round buttons for Tabs, Agents or Usage.
func (a *App) listHeaderParts() (title string, sub layout.Widget, trail []layout.Widget) {
	th, l := a.th, &a.list
	if !l.usage {
		searchBg := th.SurfaceSecondary
		searchFg := th.Fg
		if (l.feed && a.triage.searching) || (!l.feed && l.searching) {
			searchBg = th.SurfaceElevated
			searchFg = th.Primary
		}
		trail = append(trail, func(gtx C) D {
			return circleButton(gtx, th, &l.searchBtn, roundBtnSize, 20, searchBg, searchFg, "Search", icon("search"))
		})
	}
	trail = append(trail, func(gtx C) D {
		return topRoundButton(gtx, th, &l.moreBtn, "More", shellMoreIcon)
	})

	title = "Tabs"
	s := a.st.Session(a.session)
	switch {
	case l.feed:
		title = "Agents"
		n := countTriage(a.triageItems()).needs
		subText := "No live requests"
		if n == 1 {
			subText = "1 needs you"
		} else if n > 1 {
			subText = fmt.Sprintf("%d need you", n)
		}
		sub = func(gtx C) D {
			var kids []layout.FlexChild
			if s != nil {
				kids = append(kids,
					layout.Rigid(func(gtx C) D { return a.sessionChip(gtx, s.Name) }),
					layout.Rigid(layout.Spacer{Width: 8}.Layout),
				)
			}
			kids = append(kids, layout.Rigid(func(gtx C) D {
				return label(gtx, th, th.UIFont, 14, th.Muted, 1, subText)
			}))
			return midFlex(gtx, kids...)
		}
	case l.usage:
		title = "Usage"
	default:
		title = "Tabs"
		waiting := a.requestCount(a.session, "")
		if s != nil || waiting > 0 {
			sub = func(gtx C) D {
				var kids []layout.FlexChild
				if s != nil {
					kids = append(kids, layout.Rigid(func(gtx C) D { return a.sessionChip(gtx, s.Name) }))
				}
				if waiting > 0 {
					if len(kids) > 0 {
						kids = append(kids, layout.Rigid(layout.Spacer{Width: 8}.Layout))
					}
					kids = append(kids, layout.Rigid(func(gtx C) D {
						return l.waitingBtn.Layout(gtx, func(gtx C) D {
							semantic.LabelOp(fmt.Sprintf("%d waiting", waiting)).Add(gtx.Ops)
							pointer.CursorPointer.Add(gtx.Ops)
							gtx.Constraints.Min = image.Pt(gtx.Dp(minTap), gtx.Dp(minTap))
							return midFlex(gtx,
								layout.Rigid(func(gtx C) D { return shellBadge(gtx, th, waiting, false) }),
								layout.Rigid(layout.Spacer{Width: 6}.Layout),
								layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 14, th.Muted, 1, "waiting") }),
							)
						})
					}))
				}
				return midFlex(gtx, kids...)
			}
		}
	}
	return title, sub, trail
}

// tabsBody draws the Tabs screen's machine sections, foldable groups and flat
// tab rows inside the rounded Surface sheet, returning the scroll offset
// through headPad.
func (a *App) tabsBody(gtx C, showPrompt bool, headPad int) (D, int) {
	th, l := a.th, &a.list
	shown := a.shown()
	if len(a.st.Workspaces) == 0 {
		l.tabsList.Position = layout.Position{}
		if headPad > 0 {
			defer op.Offset(image.Pt(0, headPad)).Push(gtx.Ops).Pop()
			gtx.Constraints.Max.Y = max(gtx.Constraints.Max.Y-headPad, 0)
			gtx.Constraints.Min.Y = min(gtx.Constraints.Min.Y, gtx.Constraints.Max.Y)
		}
		if shown != nil && !shown.online && shown.offline == "" {
			d := layout.Center.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min = image.Point{}
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D { return spinner(gtx, 16, th.Readable(th.Blue, th.Surface)) }),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Muted, 0, "Connecting to "+shown.m.Name+"…") }),
				)
			})
			return d, 0
		}
		msg := "No tabs are open."
		if len(a.newLinks()) > 0 {
			msg = "No tabs are open. Use the box below to start one."
		}
		switch {
		case shown == nil:
			msg = ""
		case !shown.online:
			// why: the offline bar above says why; a blank body read as a broken app
			msg = shown.m.Name + " is offline. Tabs show here once it connects."
		}
		return layout.Center.Layout(gtx, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Muted, 0, msg) }), 0
	}

	var rows []layout.Widget
	if l.searching {
		rows = append(rows, func(gtx C) D {
			return shellSearchBar(gtx, th, &l.search, &l.searchBox, &l.searchClear, "Search tabs, branches or machines")
		})
	}
	if l.note != "" {
		note := l.note
		rows = append(rows, func(gtx C) D {
			return layout.Inset{Left: 20, Right: 20, Top: 12, Bottom: 4}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 13.5, th.Readable(th.Red, th.Surface), 2, note)
			})
		})
	}

	s := a.st.Session(a.session)
	query := ""
	if l.searching {
		query = strings.ToLower(strings.TrimSpace(l.search.Text()))
	}
	wsByID := map[string]model.Workspace{}
	byProj := map[string][]model.Workspace{}
	for _, w := range a.st.Workspaces {
		if w.SessionID != a.session {
			continue
		}
		wsByID[w.ID] = w
		if w.ProjectID != "" {
			byProj[w.ProjectID] = append(byProj[w.ProjectID], w)
		}
	}
	projByID := map[string]model.Project{}
	for _, p := range a.st.Projects {
		if p.SessionID == a.session {
			projByID[p.ID] = p
		}
	}
	matchesTab := func(m phone.Machine, group string, w model.Workspace, t remote.Tab) bool {
		if query == "" {
			return true
		}
		for _, f := range []string{w.Name, w.Branch, t.Repo, group, m.Name} {
			if strings.Contains(strings.ToLower(f), query) {
				return true
			}
		}
		return false
	}

	workers := a.st.Workers(a.session)
	// treeRows is root's row at depth and its workers' rows under it, the
	// workers only while unfolded or matching a search; shown is the tabs
	// that matched. A root shows while one of its workers matches.
	treeRows := func(m phone.Machine, group string, root model.Workspace, depth int) (shown []model.Workspace, rows []layout.Widget) {
		var kids []model.Workspace
		for _, w := range workers[root.ID] {
			_, t, _ := a.fleet.Tab(w.ID)
			if matchesTab(m, group, w, t) {
				kids = append(kids, w)
			}
		}
		_, t, _ := a.fleet.Tab(root.ID)
		if !matchesTab(m, group, root, t) && len(kids) == 0 {
			return nil, nil
		}
		shown = append([]model.Workspace{root}, kids...)
		// Search reveals matches regardless of the saved fold state.
		var toggleKids []model.Workspace
		if query == "" {
			toggleKids = kids
		}
		b := l.tabBtn(root.ID)
		workersTap := len(toggleKids) > 0 && b.workers.Clicked(gtx)
		if workersTap {
			if l.unfoldedWorkers == nil {
				l.unfoldedWorkers = map[string]bool{}
			}
			l.unfoldedWorkers[root.ID] = !l.unfoldedWorkers[root.ID]
			l.lastMachine = m.ID
		}
		rows = append(rows, func(gtx C) D { return a.tabsWorkspaceRow(gtx, m, root, depth, toggleKids, workersTap) })
		if query != "" || l.unfoldedWorkers[root.ID] {
			for _, w := range kids {
				rows = append(rows, func(gtx C) D { return a.tabsWorkspaceRow(gtx, m, w, depth+1, nil, false) })
			}
		}
		return shown, rows
	}

	machines := a.fleet.MachinesOf(a.session)
	firstSec := true
	matchedAny := false
	for mi, m := range machines {
		if s == nil {
			break
		}
		ln := a.links[m.ID]
		var secRows []layout.Widget
		seen := map[string]bool{}
		for _, id := range s.Order {
			if seen[id] {
				continue
			}
			owner, ok := a.fleet.Owner(id)
			if !ok || owner.ID != m.ID {
				continue
			}
			seen[id] = true
			if p, isProj := projByID[id]; isProj {
				if l.btn("g:" + p.ID).Clicked(gtx) {
					if l.folded == nil {
						l.folded = map[string]bool{}
					}
					l.folded[p.ID] = !l.folded[p.ID]
					l.lastMachine = m.ID
				}
				var groupTabs []model.Workspace
				var groupRows []layout.Widget
				for _, w := range byProj[p.ID] {
					if a.st.Root(w) != "" {
						continue // drawn under its root
					}
					shownTabs, rows := treeRows(m, p.Name, w, 1)
					groupTabs = append(groupTabs, shownTabs...)
					groupRows = append(groupRows, rows...)
				}
				if len(groupTabs) == 0 {
					continue
				}
				matchedAny = true
				mc, pc, tabsCopy := m, p, groupTabs
				secRows = append(secRows, func(gtx C) D { return a.tabsGroupRow(gtx, mc, pc, tabsCopy) })
				if query != "" || !l.folded[p.ID] {
					secRows = append(secRows, groupRows...)
				}
				continue
			}
			if w, isWS := wsByID[id]; isWS && w.ProjectID == "" && a.st.Root(w) == "" {
				if shownTabs, rows := treeRows(m, "", w, 0); len(shownTabs) > 0 {
					matchedAny = true
					secRows = append(secRows, rows...)
				}
			}
		}
		if len(secRows) == 0 {
			continue
		}
		mc, idx, first := m, mi, firstSec
		firstSec = false
		rows = append(rows, func(gtx C) D {
			btn := l.btn("m:" + mc.ID)
			if btn.Clicked(gtx) {
				l.lastMachine = mc.ID
			}
			dot := hostSectionDot(th, idx, ln)
			lat, latCol := machineLatencyText(th, ln)
			return btn.Layout(gtx, func(gtx C) D {
				d := shellSection(gtx, th, dot, mc.Name, lat, latCol, first)
				d.Size.Y = max(d.Size.Y, gtx.Dp(minTap)) // a tap picks the machine new tabs start on
				return d
			})
		})
		if ln != nil && !ln.online && !ln.resuming(gtx.Now) {
			for _, rw := range secRows {
				r := rw
				rows = append(rows, func(gtx C) D {
					defer paint.PushOpacity(gtx.Ops, 0.55).Pop()
					return r(gtx)
				})
			}
		} else {
			rows = append(rows, secRows...)
		}
	}

	if !matchedAny && query != "" {
		rows = append(rows, func(gtx C) D {
			return layout.Inset{Top: 40, Left: 20, Right: 20}.Layout(gtx, func(gtx C) D {
				return layout.Center.Layout(gtx, func(gtx C) D {
					return label(gtx, th, th.UIFont, 15, th.Muted, 0, "No matching tabs.")
				})
			})
		})
	}
	if showPrompt {
		rows = append(rows, layout.Spacer{Height: floatClear}.Layout)
	} else {
		rows = append(rows, layout.Spacer{Height: 16}.Layout)
	}

	return layoutListWithHeadPad(gtx, &l.tabsList, headPad, len(rows), func(gtx C, i int) D {
		return rows[i](gtx)
	})
}

func hostSectionDot(th *theme.Theme, idx int, l *link) color.NRGBA {
	if l == nil || (!l.online && l.offline == "") {
		return th.Muted
	}
	if !l.online {
		return th.Red
	}
	palette := []color.NRGBA{th.Blue, th.Purple, th.Green, th.Yellow}
	return palette[idx%len(palette)]
}

func machineLatencyText(th *theme.Theme, l *link) (string, color.NRGBA) {
	if l == nil {
		return "", th.Muted
	}
	switch {
	case !l.online && l.offline != "":
		return "offline", th.Readable(th.Red, th.Surface)
	case !l.online:
		return "connecting", th.Muted
	case l.hello.Latency > 0:
		return fmt.Sprintf("%d ms", l.hello.Latency.Milliseconds()), th.Muted
	}
	return "", th.Muted
}

// tabsGroupRow draws a foldable group row: chevron, group name, and a waiting
// or working count pill on the right.
func (a *App) tabsGroupRow(gtx C, m phone.Machine, p model.Project, tabs []model.Workspace) D {
	th, l := a.th, &a.list
	c := l.btn("g:" + p.ID)
	folded := l.folded[p.ID]
	bg, fg, count := a.countPillStyle(m, tabs, folded)
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(p.Name).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		mRec := op.Record(gtx.Ops)
		d := layout.Inset{Left: 20, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(24))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					ic := "chevron-down"
					if folded {
						ic = "chevron-right"
					}
					return sidebar.Icon(gtx, ic, gtx.Dp(18), th.Fg)
				}),
				layout.Rigid(layout.Spacer{Width: 12}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 16, th.Fg, 1, p.Name)
				}),
				layout.Rigid(func(gtx C) D {
					if count == "" {
						return D{}
					}
					return statePill(gtx, th, bg, fg, count)
				}),
			)
		})
		call := mRec.Stop()
		if c.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.05), clip.Rect{Max: d.Size}.Op())
		}
		call.Add(gtx.Ops)
		return d
	})
}

// Waiting takes priority over working. Expanded groups omit idle counts.
func (a *App) countPillStyle(m phone.Machine, tabs []model.Workspace, showTotal bool) (bg, fg color.NRGBA, text string) {
	th := a.th
	var waiting, active int
	for _, w := range tabs {
		_, t, ok := a.fleet.Tab(w.ID)
		if !ok {
			continue
		}
		switch a.group(m.ID, t) {
		case needsYou:
			waiting++
		case working:
			active++
		}
	}
	switch {
	case waiting > 0:
		return theme.Mix(th.Surface, th.Yellow, 0.14), th.Yellow, fmt.Sprintf("%d waiting", waiting)
	case active > 0:
		return theme.Mix(th.Surface, th.Blue, 0.14), th.Blue, fmt.Sprintf("%d working", active)
	case showTotal:
		return th.SurfaceElevated, th.Muted, strconv.Itoa(len(tabs))
	}
	return
}

// workersPill is a root row's fold toggle: a chevron and its workers'
// count, or how many of them wait or work, in tabsGroupRow's colors.
func (a *App) workersPill(gtx C, m phone.Machine, c *widget.Clickable, kids []model.Workspace, unfolded bool) D {
	bg, fg, text := a.countPillStyle(m, kids, true)
	icon, action := "chevron-right", "Show"
	if unfolded {
		icon, action = "chevron-down", "Hide"
	}
	description := fmt.Sprintf("%s %d worker", action, len(kids))
	if len(kids) != 1 {
		description += "s"
	}
	if text != strconv.Itoa(len(kids)) {
		description += ", " + text
	}
	return clickableIconPill(gtx, a.th, c, bg, fg, text, icon, description)
}

// tabsWorkspaceRow draws one tab row at depth: repo icon with agent badge,
// title over mono branch, and state pill over inline Allow/Deny, Restart, or
// relative age. A root with kids, its workers, has a toggle that folds them.
func (a *App) tabsWorkspaceRow(gtx C, m phone.Machine, w model.Workspace, depth int, kids []model.Workspace, workersTap bool) D {
	th, l := a.th, &a.list
	_, t, ok := a.fleet.Tab(w.ID)
	if !ok {
		return D{}
	}
	b := l.tabBtn(w.ID)
	// why: an offline machine's row is dimmed, and an answer to it could only fail.
	online := a.links[m.ID] != nil && a.links[m.ID].online
	canAnswer := online && !t.Exited && t.Answer && t.State == string(model.StatePendingApproval)
	canRestart := !canAnswer && a.restartable(w.ID)

	allowTap := canAnswer && b.allow.Clicked(gtx)
	denyTap := canAnswer && b.deny.Clicked(gtx)
	restartTap := canRestart && b.restart.Clicked(gtx)
	if allowTap {
		l.lastMachine = m.ID
		a.answerRow(sidebar.Answer{PaneID: phone.NS(m.ID, t.Pane), At: t.At, Allow: true})
	} else if denyTap {
		l.lastMachine = m.ID
		a.answerRow(sidebar.Answer{PaneID: phone.NS(m.ID, t.Pane), At: t.At, Allow: false})
	} else if restartTap {
		l.lastMachine = m.ID
		a.restartRow(w.ID)
	}
	if b.open.Clicked(gtx) && !allowTap && !denyTap && !restartTap && !workersTap {
		l.lastMachine = m.ID
		a.openChat(w.ID)
	}

	title := w.Name
	if title == "" {
		title = t.Branch
	}
	if title == "" {
		title = t.Repo
	}
	sub := w.Branch
	if sub == "" {
		sub = t.Repo
	}
	pillText, pillBg, pillFg := tabStatePill(th, t)
	now := gtx.Now
	if now.IsZero() {
		now = time.Now()
	}
	ageText := ""
	if !w.UpdatedAt.IsZero() && !canAnswer && !canRestart {
		ageText = sidebar.RelTime(now, w.UpdatedAt)
	}

	left := unit.Dp(20 + 12*depth)
	return b.open.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(title).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		mRec := op.Record(gtx.Ops)
		d := layout.Inset{Left: left, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(38))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return a.tabRepoTile(gtx, m, w, t) }),
				layout.Rigid(layout.Spacer{Width: 12}.Layout),
				layout.Flexed(1, func(gtx C) D {
					drawTitle := func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.Medium), 16, th.Fg, 1, title)
					}
					titleLine := drawTitle
					if len(kids) > 0 {
						titleLine = func(gtx C) D {
							return midFlex(gtx,
								layout.Flexed(1, drawTitle),
								layout.Rigid(layout.Spacer{Width: 6}.Layout),
								layout.Rigid(func(gtx C) D { return a.workersPill(gtx, m, &b.workers, kids, l.unfoldedWorkers[w.ID]) }),
							)
						}
					}
					lines := []layout.FlexChild{layout.Rigid(titleLine)}
					if sub != "" {
						lines = append(lines,
							layout.Rigid(layout.Spacer{Height: 3}.Layout),
							layout.Rigid(func(gtx C) D {
								return label(gtx, th, th.MonoFont, 12.5, th.Muted, 1, sub)
							}),
						)
					}
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx, lines...)
				}),
				layout.Rigid(layout.Spacer{Width: 10}.Layout),
				layout.Rigid(func(gtx C) D {
					// An inline action stands in for the state pill, which it
					// would crowd: its tap area spans the row's height.
					const gap = 12
					switch {
					case canAnswer:
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								return tapPill(gtx, th, &b.allow, gap/2, theme.Mix(th.Surface, th.Green, 0.14), th.Green, "Allow")
							}),
							layout.Rigid(layout.Spacer{Width: gap}.Layout),
							layout.Rigid(func(gtx C) D {
								return tapPill(gtx, th, &b.deny, gap/2, theme.Mix(th.Surface, th.Red, 0.14), th.Red, "Deny")
							}),
						)
					case canRestart:
						return tapPill(gtx, th, &b.restart, gap/2, theme.Mix(th.Surface, th.Blue, 0.14), th.Blue, "Restart")
					}
					var rightKids []layout.FlexChild
					if pillText != "" {
						rightKids = append(rightKids, layout.Rigid(func(gtx C) D {
							return statePill(gtx, th, pillBg, pillFg, pillText)
						}))
					}
					if ageText != "" {
						rightKids = append(rightKids,
							layout.Rigid(layout.Spacer{Height: 5}.Layout),
							layout.Rigid(func(gtx C) D {
								return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, ageText)
							}),
						)
					}
					return layout.Flex{Axis: layout.Vertical, Alignment: layout.End}.Layout(gtx, rightKids...)
				}),
			)
		})
		call := mRec.Stop()
		if b.open.Pressed() && !b.allow.Pressed() && !b.deny.Pressed() && !b.restart.Pressed() && !b.workers.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.05), clip.Rect{Max: d.Size}.Op())
		}
		call.Add(gtx.Ops)
		return d
	})
}

func tabStatePill(th *theme.Theme, t remote.Tab) (text string, bg, fg color.NRGBA) {
	if t.Exited {
		lbl := t.Label
		if lbl == "" {
			lbl = "Parked"
		}
		return lbl, th.SurfaceElevated, th.Muted
	}
	switch model.AgentState(t.State) {
	case model.StatePendingApproval:
		return "Approval", theme.Mix(th.Surface, th.Yellow, 0.14), th.Yellow
	case model.StateAwaitingInput:
		return "Input", theme.Mix(th.Surface, th.Yellow, 0.14), th.Yellow
	case model.StatePlanReady:
		return "Plan", theme.Mix(th.Surface, th.Yellow, 0.14), th.Yellow
	case model.StateWorking:
		return "Working", theme.Mix(th.Surface, th.Blue, 0.14), th.Blue
	case model.StateError:
		return "Error", theme.Mix(th.Surface, th.Red, 0.14), th.Red
	case model.StateCompleted:
		return "Done", theme.Mix(th.Surface, th.Green, 0.14), th.Green
	}
	if phone.Busy(t) {
		return "Working", theme.Mix(th.Surface, th.Blue, 0.14), th.Blue
	}
	if t.Label != "" {
		return t.Label, th.SurfaceElevated, th.Muted
	}
	return "", color.NRGBA{}, color.NRGBA{}
}

// tabRepoTile draws the 32dp rounded repo icon (decoded favicon or letter tile
// via the sidebar's shared helper) with a small agent badge at the bottom-right corner.
func (a *App) tabRepoTile(gtx C, m phone.Machine, w model.Workspace, t remote.Tab) D {
	th := a.th
	size := gtx.Dp(32)
	dir := w.RepoRoot
	if dir == "" {
		dir = tabIconDir(m.ID, t)
	}
	seed := cmp.Or(t.Repo, t.Group, w.Name, t.Branch)
	if d := a.drawRepoIcon(gtx, w.ID, dir, seed, size); d.Size == (image.Point{}) {
		rect := image.Rect(0, 0, size, size)
		paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(rect, size/5).Op(gtx.Ops))
	}

	prov := model.Provider(t.Agent)
	if model.IsAgent(prov) && prov != model.ProviderTerminal {
		bs := gtx.Dp(14)
		bx, by := size-bs+gtx.Dp(3), size-bs+gtx.Dp(3)
		paint.FillShape(gtx.Ops, th.Surface, clip.Ellipse(image.Rect(bx-1, by-1, bx+bs+1, by+bs+1)).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.Ellipse(image.Rect(bx, by, bx+bs, by+bs)).Op(gtx.Ops))
		ms := gtx.Dp(10)
		o := op.Offset(image.Pt(bx+(bs-ms)/2, by+(bs-ms)/2)).Push(gtx.Ops)
		sidebar.AgentMark(gtx, prov, ms, th.Fg)
		o.Pop()
	}
	return D{Size: image.Pt(size, size)}
}

// shown is the link of the machine whose session the list shows: in a
// session on several machines the first that is not online, else the
// first.
func (a *App) shown() *link {
	ls := a.sessionLinks()
	if len(ls) == 0 && a.fleet != nil { // no tabs anywhere: the paired machines
		for _, m := range a.fleet.Machines {
			ls = append(ls, a.links[m.ID])
		}
	}
	for _, l := range ls {
		if !l.online {
			return l
		}
	}
	if len(ls) == 0 {
		return nil
	}
	return ls[0]
}

// restartable reports whether tab id's row offers Restart: it exited, its
// machine is online and restarts tabs, and no Restart of it is on its way.
func (a *App) restartable(id string) bool {
	m, t, ok := a.fleet.Tab(id)
	if !ok || !t.Exited {
		delete(a.list.restarting, id)
		return false
	}
	l := a.links[m.ID]
	return l != nil && l.online && l.hello.Restart && !a.list.restarting[id]
}

// restartRow starts exited tab id's command again; its Restart leaves the
// row until the list shows it running, or the note says why it failed.
func (a *App) restartRow(id string) {
	m, t, ok := a.fleet.Tab(id)
	if !ok {
		return
	}
	if a.list.restarting == nil {
		a.list.restarting = map[string]bool{}
	}
	a.list.restarting[id], a.list.note = true, ""
	a.do(m.ID, func(ctx context.Context, c *phone.Client) error { return c.Restart(ctx, t.Pane) }, func(err error) {
		if err != nil {
			delete(a.list.restarting, id)
			a.list.note = sentence(err.Error())
			a.list.notePane, a.list.noteAt = id, t.At
			a.list.noteUntil = time.Now().Add(6 * time.Second)
		}
	})
}

// answerRow presses Allow or Deny for a row's permission prompt.
func (a *App) answerRow(ev sidebar.Answer) {
	a.list.note = ""
	m, t, ok := a.fleet.Tab(ev.PaneID)
	if !ok || ev.At != t.At || ev.PaneID != phone.NS(m.ID, t.Pane) {
		return
	}
	if !t.Answer || ev.Allow && t.AllowBlocked != "" {
		a.openChat(phone.NS(m.ID, t.ID))
		return
	}
	for _, item := range phone.TabItems(t) {
		if item.Kind == model.InboxApproval && item.PaneID == t.Pane {
			decision := -2
			if ev.Allow {
				decision = -1
			}
			a.dockAnswer(dockRow{m, t, item}, decision)
			return
		}
	}
}

// Refresh before allowing a retry. A lost response may hide a successful answer.
func (a *App) requestFailed(machine string, t remote.Tab, err error) {
	key := phone.NS(machine, t.Pane)
	if a.fleet == nil {
		return
	}
	if _, current, ok := a.fleet.Tab(key); !ok || requestKey(current) != requestKey(t) {
		return
	}
	if card := a.triage.cards[key]; card != nil {
		card.sent = false
	}
	a.list.note = sentence(err.Error())
	a.list.notePane, a.list.noteAt = key, t.At
	a.list.noteUntil = time.Now().Add(6 * time.Second)
	if l := a.links[machine]; l != nil && l.conn != nil {
		l.online = false
		l.conn.Retry()
	}
}

// icon draws one of sidebar.Icon's glyphs.
func icon(name string) func(gtx C, col color.NRGBA, size int) {
	return func(gtx C, col color.NRGBA, size int) { sidebar.Icon(gtx, name, size, col) }
}

// sessionChip names the session shown as a SurfaceSecondary pill under the
// large title, with a chevron when more than one session or machine exists.
func (a *App) sessionChip(gtx C, name string) D {
	th := a.th
	others := 0
	for _, s := range a.st.Sessions {
		if s.ID != a.session {
			others += a.requestCount(s.ID, "")
		}
	}
	canOpen := len(a.st.Sessions) > 1 || a.many()
	draw := func(gtx C) D {
		gtx.Constraints.Min = image.Point{}
		pillH := gtx.Dp(28)
		hitH := max(pillH, gtx.Dp(minTap))
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 12, Right: 10}.Layout(gtx, func(gtx C) D {
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 13, th.Fg, 1, name)
				}),
				layout.Rigid(func(gtx C) D {
					if !canOpen {
						return D{}
					}
					return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D {
						return sidebar.Icon(gtx, "chevron-down", gtx.Dp(14), th.Muted)
					})
				}),
				layout.Rigid(func(gtx C) D {
					if others == 0 {
						return D{}
					}
					return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D { return shellBadge(gtx, th, others, true) })
				}),
			)
		})
		call := m.Stop()
		pillSize := image.Pt(d.Size.X, pillH)
		size := image.Pt(pillSize.X, hitH)
		pillY := (hitH - pillH) / 2
		fill := th.SurfaceSecondary
		if canOpen && (a.list.sessions.Pressed() || a.list.menu == "sessions") {
			fill = th.SurfaceElevated
		}
		pillRect := image.Rect(0, pillY, pillSize.X, pillY+pillH)
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(pillRect, pillH/2).Op(gtx.Ops))
		defer op.Offset(image.Pt(0, pillY+(pillH-d.Size.Y)/2)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return D{Size: size}
	}
	if !canOpen {
		return draw(gtx)
	}
	return a.list.sessions.Layout(gtx, func(gtx C) D {
		semantic.LabelOp("Session " + name).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		return draw(gtx)
	})
}

// badge is a count of tabs that wait on you: white on red, as a phone's
// app badges are.
func badge(gtx C, th *theme.Theme, n int) D {
	return shellBadge(gtx, th, n, true)
}

// bar is the top bar: lead (a Back button, or nil), the middle, and the
// trailing buttons, over a line. Used by pairing, new tab, and Fleet screens.
func (a *App) bar(gtx C, lead, mid, trail layout.Widget) D {
	th := a.th
	h := gtx.Dp(barH)
	paint.FillShape(gtx.Ops, th.Sidebar, clip.Rect{Max: image.Pt(gtx.Constraints.Max.X, h)}.Op())
	gtx.Constraints = layout.Exact(image.Pt(gtx.Constraints.Max.X, h))
	left := unit.Dp(4)
	if lead == nil {
		left = pad
	}
	layout.Inset{Left: left, Right: 4}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				if lead == nil {
					return D{}
				}
				return lead(gtx)
			}),
			layout.Flexed(1, func(gtx C) D {
				gtx.Constraints.Min.Y = 0
				return layout.W.Layout(gtx, mid)
			}),
			layout.Rigid(func(gtx C) D {
				if trail == nil {
					return D{}
				}
				gtx.Constraints.Min.Y = 0
				return trail(gtx)
			}),
		)
	})
	paint.FillShape(gtx.Ops, th.BorderSubtle, clip.Rect{Min: image.Pt(0, h-1), Max: image.Pt(gtx.Constraints.Max.X, h)}.Op())
	return D{Size: image.Pt(gtx.Constraints.Max.X, h)}
}

// linkColor is a machine's dot: green while its stream is up, red while
// it reconnects, gray before the first answer.
func linkColor(th *theme.Theme, l *link) color.NRGBA {
	switch {
	case l.online:
		return th.Green
	case l.offline != "":
		return th.Red
	}
	return th.Muted
}

// offlineLine says the shown session's machine is unreachable, when the
// app tries again, and offers to try now. Before the first answer it says
// Connecting. Another machine being down shows only on its own rows.
func (a *App) offlineLine(gtx C) D {
	l := a.shown()
	if l == nil || l.online {
		return D{}
	}
	if l.resuming(gtx.Now) {
		gtx.Execute(op.InvalidateCmd{At: l.resumed.Add(resumeGrace)})
		return D{}
	}
	th := a.th
	if l.offline == "" {
		if len(a.st.Workspaces) == 0 {
			return D{} // the empty body shows the centered connecting state
		}
		d := box(gtx, th.Sidebar, color.NRGBA{}, 0, layout.Inset{Left: pad, Right: pad, Top: 6, Bottom: 6}, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return spinner(gtx, 11, th.Readable(th.Blue, th.Sidebar)) }),
				layout.Rigid(layout.Spacer{Width: theme.SpaceS}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, 1, "Connecting to "+l.m.Name+"…")
				}),
			)
		})
		paint.FillShape(gtx.Ops, th.BorderSubtle, clip.Rect{Min: image.Pt(0, d.Size.Y-1), Max: d.Size}.Op())
		return d
	}
	msg := offlineText(l.retryAt, gtx.Now)
	if a.many() {
		msg = l.m.Name + " o" + msg[1:]
	}
	why := firstLine(l.offline)
	if left := l.retryAt.Sub(gtx.Now); left > 0 {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(min(left, time.Second))})
	}
	red := th.Readable(th.Red, th.Bg)
	bg := theme.Mix(th.Bg, th.Red, 0.12)
	d := box(gtx, bg, color.NRGBA{}, 0, layout.Inset{Left: pad, Right: 4}, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "wifi-off", gtx.Dp(12), red) })
			}),
			layout.Flexed(1, func(gtx C) D {
				return layout.Inset{Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Fg, 1, msg) }),
						layout.Rigid(func(gtx C) D {
							if why == "" {
								return D{}
							}
							return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Muted, 2, sentence(why))
						}),
					)
				})
			}),
			layout.Rigid(func(gtx C) D { return realTextButton(gtx, th, &a.list.retry, "Retry") }),
		)
	})
	paint.FillShape(gtx.Ops, theme.Mix(th.Bg, th.Red, 0.3), clip.Rect{Min: image.Pt(0, d.Size.Y-1), Max: d.Size}.Op())
	return d
}

// textButton is a borderless primary label, touch-tall, on a zoomed screen.
func textButton(gtx C, th *theme.Theme, c *widget.Clickable, s string) D {
	return textButtonWhen(gtx, th, c, s, true, touch)
}

// realTextButton is textButton on a screen drawn in real dp.
func realTextButton(gtx C, th *theme.Theme, c *widget.Clickable, s string) D {
	return textButtonWhen(gtx, th, c, s, true, minTap)
}

func textButtonWhen(gtx C, th *theme.Theme, c *widget.Clickable, s string, live bool, minH unit.Dp) D {
	draw := func(gtx C) D {
		semantic.LabelOp(s).Add(gtx.Ops)
		gtx.Constraints.Min = image.Point{}
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 10, Right: 10}.Layout(gtx, func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, 600), th.Sp(theme.Small), th.Primary, 1, s)
		})
		call := m.Stop()
		size := image.Pt(max(d.Size.X, gtx.Dp(minH)), max(d.Size.Y, gtx.Dp(minH)))
		if live && c.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
		}
		defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return D{Size: size}
	}
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.45).Pop()
		return draw(gtx)
	}
	return c.Layout(gtx, draw)
}

func rigids(ws []layout.Widget) []layout.FlexChild {
	out := make([]layout.FlexChild, len(ws))
	for i, w := range ws {
		out[i] = layout.Rigid(w)
	}
	return out
}

// menuPanel draws a menu over a scrim, under the top round buttons at the left
// (start) or the right, with rows; a tap on the scrim closes it.
func (a *App) menuPanel(gtx C, start bool, rows []layout.Widget) {
	th, l := a.th, &a.list
	if l.scrim.Clicked(gtx) {
		l.menu = ""
		return
	}
	full := gtx.Constraints.Max
	l.scrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: full}.Op())
		return D{Size: full}
	})
	w := min(full.X-2*gtx.Dp(14), gtx.Dp(260))
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, full.Y)}
	m := op.Record(gtx.Ops)
	d := layout.UniformInset(6).Layout(g, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rigids(rows)...)
	})
	call := m.Stop()
	anchor := image.Rect(gtx.Dp(14), 0, full.X-gtx.Dp(14), gtx.Dp(54))
	side := kit.BelowEnd
	if start {
		side = kit.BelowStart
	}
	at := kit.Place(anchor, d.Size, image.Rectangle{Max: full}, side, gtx.Dp(4), gtx.Dp(12))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	rect := image.Rectangle{Max: d.Size}
	kit.Surface(gtx, rect, gtx.Dp(16), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	// why: a tap on the panel between rows must not reach the scrim under it.
	(&widget.Clickable{}).Layout(gtx, func(gtx C) D { return D{Size: d.Size} })
	call.Add(gtx.Ops)
}

// menuHeading is a zoomed menu's small muted title (used by newtab.go).
func menuHeading(th *theme.Theme, s string) layout.Widget {
	return func(gtx C) D {
		return layout.Inset{Left: 8, Right: 8, Top: 6, Bottom: 4}.Layout(gtx, func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, 500), th.Sp(theme.Caption), th.Muted, 1, s)
		})
	}
}

// shellMenuHeading is a real-dp menu's small muted title.
func shellMenuHeading(th *theme.Theme, s string) layout.Widget {
	return func(gtx C) D {
		return layout.Inset{Left: 10, Right: 10, Top: 8, Bottom: 4}.Layout(gtx, func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, font.Medium), 12.5, th.Muted, 1, s)
		})
	}
}

// moreMenu is the overflow menu on the right of the list top bar: it holds
// Machines (the former gear), the Agents Waiting filter, New tab, and Add machine.
func (a *App) moreMenu(gtx C) {
	th, l := a.th, &a.list
	if l.moreMachines.Clicked(gtx) {
		a.machines, l.menu = true, ""
		a.mach = machinesView{}
		return
	}
	if l.moreFilter.Clicked(gtx) {
		a.triage.onlyWaiting = !a.triage.onlyWaiting
		a.triage.list.Position = layout.Position{}
		l.menu = ""
		return
	}
	if l.moreNew.Clicked(gtx) {
		l.menu = ""
		a.openNew()
		return
	}
	if l.moreAdd.Clicked(gtx) {
		a.adding, l.menu = true, ""
		return
	}
	var rows []layout.Widget
	if l.feed {
		rows = append(rows, func(gtx C) D {
			return shellMenuRow(gtx, th, &l.moreFilter, a.triage.onlyWaiting, func(gtx C) D {
				return midFlex(gtx,
					layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 1, "Waiting only") }),
					layout.Rigid(func(gtx C) D {
						if !a.triage.onlyWaiting {
							return D{}
						}
						return sidebar.Icon(gtx, "check", gtx.Dp(16), th.Primary)
					}),
				)
			})
		})
	}
	rows = append(rows, func(gtx C) D {
		return shellMenuRow(gtx, th, &l.moreMachines, false, func(gtx C) D {
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "settings", gtx.Dp(16), th.Fg) })
				}),
				layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 1, "Machines") }),
			)
		})
	})
	if len(a.newLinks()) > 0 {
		rows = append(rows, func(gtx C) D {
			return shellMenuRow(gtx, th, &l.moreNew, false, func(gtx C) D {
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D {
						return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "plus", gtx.Dp(16), th.Fg) })
					}),
					layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 1, "New tab") }),
				)
			})
		})
	}
	rows = append(rows, func(gtx C) D {
		return layout.Inset{Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D { return divider(gtx, th.Border) })
	}, func(gtx C) D {
		return shellMenuRow(gtx, th, &l.moreAdd, false, func(gtx C) D {
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "plus", gtx.Dp(16), th.Primary) })
				}),
				layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Primary, 1, "Add machine") }),
			)
		})
	})
	a.menuPanel(gtx, false, rows)
}

// sessionMenu lists each machine's sessions under its name, each with
// its tabs and what waits there, and Add machine; a pick shows it.
func (a *App) sessionMenu(gtx C) {
	th, l := a.th, &a.list
	if l.add.Clicked(gtx) {
		a.adding, l.menu = true, ""
		return
	}
	var rows []layout.Widget
	if a.fleet != nil {
		for _, m := range a.fleet.Machines {
			ln := a.links[m.ID]
			head := "Sessions on " + m.Name
			if ln != nil && !ln.online && ln.offline != "" {
				head += ", offline"
			}
			rows = append(rows, shellMenuHeading(th, head))
			for _, s := range a.st.Sessions {
				if !a.on(s.ID, m.ID) {
					continue
				}
				c := l.btn("s:" + m.ID + "/" + s.ID)
				if c.Clicked(gtx) {
					a.session, a.picked, l.menu = s.ID, true, ""
					return
				}
				rows = append(rows, a.sessionRow(c, s, m.ID))
			}
		}
	}
	rows = append(rows, func(gtx C) D {
		return layout.Inset{Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D { return divider(gtx, th.Border) })
	}, func(gtx C) D {
		return shellMenuRow(gtx, th, &l.add, false, func(gtx C) D {
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "plus", gtx.Dp(16), th.Primary) })
				}),
				layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Primary, 1, "Add machine") }),
			)
		})
	})
	a.menuPanel(gtx, true, rows)
}

// sessionRow is a session in the menu under machine: its name over its
// tabs there and what waits there, with a check on the one shown and a
// count on the others. A session on several machines is under each.
func (a *App) sessionRow(c *widget.Clickable, s model.Session, machine string) layout.Widget {
	th := a.th
	tabs := 0
	for _, w := range a.st.Workspaces {
		if o, _ := a.fleet.Owner(w.ID); w.SessionID == s.ID && o.ID == machine {
			tabs++
		}
	}
	waits := a.requestCount(s.ID, machine)
	sub := strconv.Itoa(tabs) + map[bool]string{true: " tab", false: " tabs"}[tabs == 1]
	if waits > 0 {
		sub += " · " + strconv.Itoa(waits) + " waiting"
	}
	cur, name := s.ID == a.session, s.Name
	return func(gtx C) D {
		return shellMenuRow(gtx, th, c, cur, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 1, name) }),
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, sub) }),
					)
				}),
				layout.Rigid(func(gtx C) D {
					switch {
					case cur:
						return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "check", gtx.Dp(16), th.Primary) })
					case waits > 0:
						return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return shellBadge(gtx, th, waits, true) })
					}
					return D{}
				}),
			)
		})
	}
}

// menuRow is a zoomed menu's touch-tall row (used by newtab.go).
func menuRow(gtx C, th *theme.Theme, c *widget.Clickable, current bool, w layout.Widget) D {
	return c.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 8, Right: 10, Top: 5, Bottom: 5}.Layout(gtx, w)
		call := m.Stop()
		size := image.Pt(gtx.Constraints.Max.X, max(d.Size.Y, gtx.Dp(rowH)))
		rr := clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(theme.RadiusControl))
		switch {
		case c.Pressed():
			paint.FillShape(gtx.Ops, th.Pressed, rr.Op(gtx.Ops))
		case current:
			paint.FillShape(gtx.Ops, th.SelectedBg, rr.Op(gtx.Ops))
		}
		defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return D{Size: size}
	})
}

// shellMenuRow is a real-dp menu's touch-tall row, filled while pressed or current.
func shellMenuRow(gtx C, th *theme.Theme, c *widget.Clickable, current bool, w layout.Widget) D {
	return c.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 10, Right: 12, Top: 8, Bottom: 8}.Layout(gtx, w)
		call := m.Stop()
		size := image.Pt(gtx.Constraints.Max.X, max(d.Size.Y, gtx.Dp(44)))
		rr := clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(10))
		switch {
		case c.Pressed():
			paint.FillShape(gtx.Ops, th.Pressed, rr.Op(gtx.Ops))
		case current:
			paint.FillShape(gtx.Ops, th.SelectedBg, rr.Op(gtx.Ops))
		}
		defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return D{Size: size}
	})
}

func (l *listView) expireNote(now time.Time, at int64, exists bool) {
	if !l.noteUntil.IsZero() && (!now.Before(l.noteUntil) || !exists || at != l.noteAt) {
		l.note, l.notePane, l.noteUntil = "", "", time.Time{}
	}
}

// focusSearch puts the keyboard on a search box as it opens, and takes it
// away as it closes.
func focusSearch(gtx C, ed *widget.Editor, on bool) {
	if !on {
		gtx.Execute(key.FocusCmd{})
		gtx.Execute(key.SoftKeyboardCmd{Show: false})
		return
	}
	gtx.Execute(key.FocusCmd{Tag: ed})
	gtx.Execute(key.SoftKeyboardCmd{Show: true})
}
