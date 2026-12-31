package mobile

import (
	"cmp"
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// listView is the start screen: the one-row header, the Tabs/Agents/Usage
// sheet, and the dock with the navigation pill and the start button.
type listView struct {
	sessions, settings, retry, newTab widget.Clickable
	searchBtn, moreBtn                widget.Clickable
	moreMachines, moreFilter, moreNew widget.Clickable
	moreAdd                           widget.Clickable
	// menu is the open menu: "sessions", "more", or "" for none.
	menu            string
	scrim           widget.Clickable
	sheet           sheet // the sessions
	sheetList       layout.List
	rows            map[string]*widget.Clickable // session menu, group headers, machine headers
	tabBtns         map[string]*tabRowButtons    // per workspace id
	folded          map[string]bool              // collapsed groups, by project id
	unfoldedWorkers map[string]bool              // roots whose workers show, by workspace id
	folds           map[string]*fold             // the moves of both, by the same ids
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
	tabsTab, agents, usageTab widget.Clickable

	at      int         // the tab shown last frame, from 1; 0 before the first
	pill    anim.Spring // where the dock's pill is, in tabs
	slide   anim.Spring // how far the new tab's list has to go, in 20dp steps
	shownAt time.Time   // when the new tab's list came in

	tabsList               layout.List
	search                 widget.Editor
	searchBox, searchClear widget.Clickable
	searching              bool
	searchFold             fold

	morePop anim.Spring // the more menu, on its way in or out
	banner  anim.Spring // the height of the lines under the header, in pixels
	drawn   bool        // the list has drawn once
}

func (l *listView) fold(id string) *fold {
	if l.folds == nil {
		l.folds = map[string]*fold{}
	}
	f := l.folds[id]
	if f == nil {
		f = new(fold)
		l.folds[id] = f
	}
	return f
}

type tabRowButtons struct {
	open, allow, deny, restart widget.Clickable
	workers                    widget.Clickable // folds the tab's workers
	asks                       fold             // Allow and Deny under the row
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

// tab is the place in the dock of the tab shown, from 0.
func (l *listView) tab() int {
	switch {
	case l.feed:
		return 1
	case l.usage:
		return 2
	}
	return 0
}

// moveTab starts the pill and the new list's slide when the tab changed.
func (l *listView) moveTab(now time.Time) {
	to := l.tab()
	switch from := l.at - 1; {
	case from < 0:
		l.pill.Rest(float32(to))
	case from != to:
		l.pill.Go(now, float32(to), anim.Quick)
		l.slide.Rest(float32(cmp.Compare(to, from)))
		l.slide.Go(now, 0, anim.Move)
		l.shownAt = now
	}
	l.at = to + 1
}

// rowH is a list row's height in the app's zoomed dp: 48dp once zoomed.
const rowH unit.Dp = 35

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
		a.retry(shown)
	}
	searchOn := l.feed && a.triage.searching || !l.feed && !l.usage && l.searching
	if !a.form.on && (l.menu != "" || searchOn) { // the New tab sheet takes Back first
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
	l.moveTab(gtx.Now)
	title, sub, trail := a.listHeaderParts()
	shellCollapsible(gtx, th, collapsibleShell{
		title: title,
		sub:   sub,
		trail: trail,
		banners: func(gtx C) D {
			m := op.Record(gtx.Ops)
			d := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.updateLine(zoomedDp(gtx)) }),
				layout.Rigid(func(gtx C) D { return a.updateProgress(zoomedDp(gtx)) }),
				layout.Rigid(func(gtx C) D { return a.offlineLine(zoomedDp(gtx)) }),
			)
			call := m.Stop()
			if !l.drawn {
				l.drawn = true
				l.banner.Rest(float32(d.Size.Y))
			}
			l.banner.Go(gtx.Now, float32(d.Size.Y), anim.Move)
			d.Size.Y = max(round(l.banner.Get(gtx)), 0)
			defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
			call.Add(gtx.Ops)
			return d
		},
		body: func(gtx C, headPad int) int {
			x := int(l.slide.Get(gtx) * float32(gtx.Dp(20)))
			defer op.Offset(image.Pt(x, 0)).Push(gtx.Ops).Pop()
			if in := anim.At(gtx, l.shownAt, fadeFor); in < 1 {
				defer paint.PushOpacity(gtx.Ops, in).Pop()
			}
			switch {
			case l.usage:
				a.usageLayout(zoomedDp(gtx))
			case l.feed:
				a.triageBody(gtx, !a.keyboardOpen, headPad)
			default:
				a.tabsBody(gtx, !a.keyboardOpen, headPad)
			}
			return 0
		},
		bottom: a.bottomNav,
	})
	a.sessionMenu(gtx)
	a.moreMenu(gtx)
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

// bottomNav is the dock: a pill that switches between Tabs, Agents and
// Usage, with the needs-you count on Agents, beside a round start button.
// It goes while the soft keyboard is open.
func (a *App) bottomNav(gtx C) D {
	if a.keyboardOpen {
		a.dockH = 0
		return D{}
	}
	th, l := a.th, &a.list
	m, h, w := gtx.Dp(dockMargin), gtx.Dp(dockH), gtx.Constraints.Max.X
	size := image.Pt(w, h+m)
	a.dockH = size.Y
	// why: the dock's area takes a tap beside the pill, else the row under it would.
	area := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, &l.pill)
	area.Pop()

	nav := image.Rect(m, 0, w-m, h)
	if len(a.newLinks()) > 0 && !a.listEmpty() {
		nav.Max.X -= h + gtx.Dp(8)
		at := image.Pt(w-m-h, 0)
		kit.Shadow(gtx, image.Rectangle{Min: at, Max: at.Add(image.Pt(h, h))}, h/2, kit.Floating)
		off := op.Offset(at).Push(gtx.Ops)
		circleButton(gtx, th, &l.newTab, dockH, 24, th.Primary, th.OnPrimary, "Start an agent", icon("plus"))
		off.Pop()
	}
	kit.Surface(gtx, nav, h/2, kit.Floating, th.SurfaceElevated, th.SurfaceSecondary)

	in := gtx.Dp(4)
	slot := (nav.Dx() - 2*in) / 3
	x := nav.Min.X + in + int(l.pill.Get(gtx)*float32(slot))
	paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceElevated, th.Fg, 0.055), clip.UniformRRect(image.Rect(x, in, x+slot, h-in), h/2-in).Op(gtx.Ops))
	for i, t := range []struct {
		c          *widget.Clickable
		icon, name string
		count      int
	}{
		{&l.tabsTab, "layers", "Tabs", 0},
		{&l.agents, "bot", "Agents", a.needsYouCount()},
		{&l.usageTab, "gauge", "Usage", 0},
	} {
		off := op.Offset(image.Pt(nav.Min.X+in+i*slot, 0)).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Exact(image.Pt(slot, h))
		t.c.Layout(g, func(gtx C) D {
			semantic.LabelOp(t.name).Add(gtx.Ops)
			semantic.SelectedOp(i == l.tab()).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			return press(gtx, t.c, func(gtx C) D { return a.navTab(gtx, t.icon, t.name, t.count, i == l.tab()) })
		})
		off.Pop()
	}
	return D{Size: size}
}

// navTab draws a dock tab's icon over its name. Large text leaves no room
// for the name, so the icon grows in its place.
func (a *App) navTab(gtx C, iconName, name string, count int, on bool) D {
	th := a.th
	col := th.Muted
	if on {
		col = th.Fg
	}
	size := gtx.Constraints.Max
	big := bigText(gtx)
	layout.Center.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min = image.Point{}
		if big {
			return sidebar.Icon(gtx, iconName, gtx.Dp(28), col)
		}
		return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return sidebar.Icon(gtx, iconName, gtx.Dp(20), col) }),
			layout.Rigid(layout.Spacer{Height: 2}.Layout),
			layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.Medium), 12, col, 1, name) }),
		)
	})
	if count > 0 {
		off := op.Offset(image.Pt(size.X/2+gtx.Dp(5), gtx.Dp(7))).Push(gtx.Ops)
		shellBadge(capText(gtx, 1.25), th, count)
		off.Pop()
	}
	return D{Size: size}
}

// listEmpty reports whether the tab shown has nothing to list. Its empty
// state then holds the start button, not the dock.
func (a *App) listEmpty() bool {
	if a.list.feed {
		if a.fleet != nil {
			for _, m := range a.fleet.Machines {
				tabs := a.fleet.TabsOf(m.ID)
				for i := range tabs {
					if inFeed(&tabs[i]) {
						return false
					}
				}
			}
		}
		return true
	}
	return !a.list.usage && len(a.st.Workspaces) == 0
}

// emptyState says why a list is empty, centered over the dock, with a
// button when action names one.
func emptyState(gtx C, th *theme.Theme, iconName, title, msg string, c *widget.Clickable, action string) D {
	center := func(gtx C, f font.Font, size unit.Sp, col color.NRGBA, s string) D {
		return widget.Label{Alignment: text.Middle}.Layout(gtx, th.Shaper, f, size, s, colorOp(gtx, col))
	}
	return layout.Inset{Left: 32, Right: 32, Bottom: 90}.Layout(gtx, func(gtx C) D {
		return layout.Center.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Point{}
			kids := []layout.FlexChild{
				layout.Rigid(func(gtx C) D { return emptyRing(gtx, th, iconName) }),
				layout.Rigid(layout.Spacer{Height: 20}.Layout),
				layout.Rigid(func(gtx C) D { return center(gtx, weight(th.UIFont, font.SemiBold), 19, th.Fg, title) }),
				layout.Rigid(layout.Spacer{Height: 6}.Layout),
				layout.Rigid(func(gtx C) D { return center(gtx, th.UIFont, 15, th.Muted, msg) }),
			}
			if action != "" {
				kids = append(kids, layout.Rigid(layout.Spacer{Height: 22}.Layout), layout.Rigid(func(gtx C) D {
					return c.Layout(gtx, func(gtx C) D {
						semantic.LabelOp(action).Add(gtx.Ops)
						pointer.CursorPointer.Add(gtx.Ops)
						return press(gtx, c, func(gtx C) D {
							return box(gtx, th.Primary, color.NRGBA{}, 24, layout.Inset{Left: 24, Right: 24, Top: 8, Bottom: 8}, func(gtx C) D {
								gtx.Constraints.Min.Y = gtx.Dp(32)
								return midFlex(gtx,
									layout.Rigid(func(gtx C) D { return sidebar.Icon(gtx, "plus", gtx.Dp(18), th.OnPrimary) }),
									layout.Rigid(layout.Spacer{Width: 8}.Layout),
									layout.Rigid(func(gtx C) D {
										return label(gtx, th, weight(th.UIFont, font.SemiBold), 15, th.OnPrimary, 1, action)
									}),
								)
							})
						})
					})
				}))
			}
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx, kids...)
		})
	})
}

// emptyRing is an empty state's icon in a dashed circle.
func emptyRing(gtx C, th *theme.Theme, iconName string) D {
	const dashes = 15
	side, is := gtx.Dp(76), gtx.Dp(32)
	mid := f32.Pt(float32(side)/2, float32(side)/2)
	r := float64(gtx.Metric.PxPerDp) * 34
	var p clip.Path
	p.Begin(gtx.Ops)
	for i := range dashes {
		sin, cos := math.Sincos(float64(i) * 2 * math.Pi / dashes)
		p.MoveTo(mid.Add(f32.Pt(float32(r*cos), float32(r*sin))))
		p.ArcTo(mid, mid, 0.57*2*math.Pi/dashes)
	}
	paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.17), clip.Stroke{Path: p.End(), Width: 2.5 * gtx.Metric.PxPerDp}.Op())
	defer op.Offset(image.Pt((side-is)/2, (side-is)/2)).Push(gtx.Ops).Pop()
	sidebar.Icon(gtx, iconName, is, th.Muted)
	return D{Size: image.Pt(side, side)}
}

// startHint is an empty state's line and button: where a tab can start
// from, or that it cannot from here.
func (a *App) startHint(where, action string) (msg, button string) {
	var names []string
	for _, l := range a.newLinks() {
		names = append(names, l.m.Name)
	}
	if len(names) == 0 {
		return sentence(where) + ".", ""
	}
	return "Start one here, or " + where + " on " + strings.Join(names, " or ") + ".", action
}

// listHeaderParts builds the title, the session chip beside it, and the
// trailing round buttons for Tabs, Agents or Usage.
func (a *App) listHeaderParts() (title string, sub layout.Widget, trail []layout.Widget) {
	th, l := a.th, &a.list
	if l.usage {
		return "Usage", nil, []layout.Widget{a.usageRefresh}
	}
	searchBg, searchFg := th.SurfaceSecondary, th.Fg
	if l.feed && a.triage.searching || !l.feed && l.searching {
		searchBg, searchFg = th.SurfaceElevated, th.Primary
	}
	trail = append(trail, func(gtx C) D {
		return circleButton(gtx, th, &l.searchBtn, roundBtnSize, 20, searchBg, searchFg, "Search", icon("search"))
	}, func(gtx C) D {
		return topRoundButton(gtx, th, &l.moreBtn, "More", shellMoreIcon)
	})

	title = "Tabs"
	if l.feed {
		title = "Agents"
	}
	if s := a.st.Session(a.session); s != nil {
		sub = func(gtx C) D { return a.sessionChip(gtx, s.Name) }
	}
	return title, sub, trail
}

// connecting is a list's body before its machine first answers.
func connecting(gtx C, th *theme.Theme, name string) D {
	return layout.Inset{Left: 14, Right: 14, Bottom: 90}.Layout(gtx, func(gtx C) D {
		return layout.Center.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Point{}
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return spinner(gtx, 16, th.Readable(th.Blue, th.Surface)) }),
				layout.Rigid(layout.Spacer{Width: 10}.Layout),
				layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Muted, 0, "Connecting to "+name+"…") }),
			)
		})
	})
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
		if len(a.newLinks()) > 0 {
			shown = nil // another machine can start one, and the dock leaves its button to this body
		}
		if shown != nil && !shown.online && shown.offline == "" {
			return connecting(gtx, th, shown.m.Name), 0
		}
		switch {
		case shown == nil && len(a.newLinks()) == 0:
			return D{Size: gtx.Constraints.Max}, 0
		case shown != nil && !shown.online:
			// why: the offline bar above says why; a blank body read as a broken app
			return emptyState(gtx, th, "wifi-off", shown.m.Name+" is offline", "Tabs show here once it connects.", nil, ""), 0
		}
		msg, action := a.startHint("open a tab in pitwall", "Start an agent")
		return emptyState(gtx, th, "layers", "No tabs open", msg, &l.newTab, action), 0
	}

	var rows []layout.Widget
	if _, moving := l.searchFold.at(gtx, l.searching); l.searching || moving {
		rows = append(rows, func(gtx C) D {
			return l.searchFold.show(gtx, l.searching, func(gtx C) D {
				return shellSearchBar(gtx, th, &l.search, &l.searchBox, &l.searchClear, "Search tabs, branches or machines")
			})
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
	// why: pointers, as a copy of every tab for every frame is garbage enough to stutter.
	wsByID := map[string]*model.Workspace{}
	byProj := map[string][]*model.Workspace{}
	for i := range a.st.Workspaces {
		w := &a.st.Workspaces[i]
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
	matchesTab := func(m phone.Machine, group string, w *model.Workspace, t *remote.Tab) bool {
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
	view := gtx.Constraints.Max.Y
	// treeRows is root's row at depth and its workers' rows under it, the
	// workers only while unfolded or matching a search; shown is the tabs
	// that matched. A root shows while one of its workers matches.
	treeRows := func(m phone.Machine, group string, root *model.Workspace, depth int) (shown []*model.Workspace, rows []layout.Widget) {
		var kids []*model.Workspace
		for i := range workers[root.ID] {
			w := &workers[root.ID][i]
			_, t, _ := a.fleet.Tab(w.ID)
			if matchesTab(m, group, w, &t) {
				kids = append(kids, w)
			}
		}
		_, t, _ := a.fleet.Tab(root.ID)
		if !matchesTab(m, group, root, &t) && len(kids) == 0 {
			return nil, nil
		}
		shown = append([]*model.Workspace{root}, kids...)
		// Search reveals matches regardless of the saved fold state.
		var toggleKids []*model.Workspace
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
		}
		x, moving := float32(1), false
		var f *fold
		if query == "" && len(kids) > 0 {
			f = l.fold(root.ID)
			x, moving = f.at(gtx, l.unfoldedWorkers[root.ID])
		}
		rows = append(rows, func(gtx C) D { return a.tabsWorkspaceRow(gtx, m, *root, depth, toggleKids, x, workersTap) })
		if x > 0 || moving {
			var kidRows []layout.Widget
			for _, w := range kids {
				kidRows = append(kidRows, func(gtx C) D { return a.tabsWorkspaceRow(gtx, m, *w, depth+1, nil, 0, false) })
			}
			rows = append(rows, f.rows(x, moving, view, kidRows)...)
		}
		return shown, rows
	}

	machines := a.fleet.MachinesOf(a.session)
	firstSec := true
	matchedAny := false
	for _, m := range machines {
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
				}
				var groupTabs []*model.Workspace
				var groupRows []layout.Widget
				for _, w := range byProj[p.ID] {
					if a.st.Root(*w) != "" {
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
				f := l.fold(p.ID)
				x, moving := float32(1), false
				if query == "" {
					x, moving = f.at(gtx, !l.folded[p.ID])
				}
				secRows = append(secRows, func(gtx C) D { return a.tabsGroupRow(gtx, mc, pc, tabsCopy, x) })
				secRows = append(secRows, f.rows(x, moving, view, groupRows)...)
				continue
			}
			if w, isWS := wsByID[id]; isWS && w.ProjectID == "" && a.st.Root(*w) == "" {
				if shownTabs, rows := treeRows(m, "", w, 0); len(shownTabs) > 0 {
					matchedAny = true
					secRows = append(secRows, rows...)
				}
			}
		}
		if len(secRows) == 0 {
			continue
		}
		name, first := m.Name, firstSec
		firstSec = false
		rows = append(rows, func(gtx C) D {
			lat, latCol := machineLatencyText(th, ln)
			return shellSection(gtx, th, color.NRGBA{}, name, lat, latCol, first)
		})
		rows = append(rows, secRows...)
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

// tabsGroupRow draws a foldable group row: chevron, group name, and how many
// tabs need you or work on the right. x is how far it is open.
func (a *App) tabsGroupRow(gtx C, m phone.Machine, p model.Project, tabs []*model.Workspace, x float32) D {
	th, l := a.th, &a.list
	c := l.btn("g:" + p.ID)
	folded := l.folded[p.ID]
	count, fg := "", th.Muted
	switch waiting, active := a.countTabs(m, tabs); {
	case waiting > 0:
		count, fg = triageCountLabel(waiting), th.Readable(th.Yellow, th.Surface)
	case active > 0:
		count, fg = fmt.Sprintf("%d working", active), th.Readable(th.Blue, th.Surface)
	case folded:
		count = strconv.Itoa(len(tabs))
	}
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(p.Name).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		mRec := op.Record(gtx.Ops)
		d := layout.Inset{Left: 20, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(24))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return chevron(gtx, x, 17, th.Fg) }),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.SemiBold), 15, th.Fg, 1, p.Name)
				}),
				layout.Rigid(func(gtx C) D {
					if count == "" {
						return D{}
					}
					return label(gtx, th, weight(th.UIFont, font.Medium), 13, fg, 1, count)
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

// countTabs is how many of tabs wait on you and how many work.
func (a *App) countTabs(m phone.Machine, tabs []*model.Workspace) (waiting, active int) {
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
	return waiting, active
}

// workersPill is a root row's fold toggle: a chevron, open by x, and its
// workers' count, or how many of them wait or work. Its tap area runs to the
// screen's edge and is h high.
func (a *App) workersPill(gtx C, m phone.Machine, c *widget.Clickable, kids []*model.Workspace, x float32, h unit.Dp) D {
	th := a.th
	bg, fg, text := th.SurfaceElevated, th.Muted, strconv.Itoa(len(kids))
	switch waiting, active := a.countTabs(m, kids); {
	case waiting > 0:
		bg, fg, text = theme.Mix(th.Surface, th.Yellow, 0.14), th.Yellow, fmt.Sprintf("%d waiting", waiting)
	case active > 0:
		bg, fg, text = theme.Mix(th.Surface, th.Blue, 0.14), th.Blue, fmt.Sprintf("%d working", active)
	}
	action := "Show"
	if x > 0.5 {
		action = "Hide"
	}
	description := fmt.Sprintf("%s %d worker", action, len(kids))
	if len(kids) != 1 {
		description += "s"
	}
	if text != strconv.Itoa(len(kids)) {
		description += ", " + text
	}
	return padTapH(gtx, c, workersPad, h, func(gtx C, pressed bool) D {
		semantic.LabelOp(description).Add(gtx.Ops)
		fill := bg
		if pressed {
			fill = theme.Mix(fill, fg, 0.16)
		}
		return statePillContent(gtx, th, fill, fg, text, func(gtx C) D { return chevron(gtx, x, 14, fg) })
	})
}

// workersPad is how far the workers toggle's tap area goes past it each
// side: a row's inset, so it ends at the screen's edge.
const workersPad unit.Dp = 20

// tabsWorkspaceRow draws one tab row at depth: repo icon, ringed if it waits on you,
// title and age over the state in words and the branch or command, and
// inline Allow/Deny or Restart. A root with kids, its workers, has a toggle
// at its right end that folds them, open by x.
func (a *App) tabsWorkspaceRow(gtx C, m phone.Machine, w model.Workspace, depth int, kids []*model.Workspace, x float32, workersTap bool) D {
	th, l := a.th, &a.list
	_, t, ok := a.fleet.Tab(w.ID)
	if !ok {
		return D{}
	}
	b := l.tabBtn(w.ID)
	// Cached tabs stay readable. Answers need a fresh tab list.
	online := a.links[m.ID] != nil && a.links[m.ID].online
	canAnswer := online && !t.Exited && t.Answer && t.State == string(model.StatePendingApproval)
	canRestart := !canAnswer && a.restartable(w.ID)

	allowTap := canAnswer && b.allow.Clicked(gtx)
	denyTap := canAnswer && b.deny.Clicked(gtx)
	restartTap := canRestart && b.restart.Clicked(gtx)
	if allowTap {
		a.answerRow(sidebar.Answer{PaneID: phone.NS(m.ID, t.Pane), At: t.At, Allow: true})
	} else if denyTap {
		a.answerRow(sidebar.Answer{PaneID: phone.NS(m.ID, t.Pane), At: t.At, Allow: false})
	} else if restartTap {
		a.restartRow(w.ID)
	}
	if b.open.Clicked(gtx) && !allowTap && !denyTap && !restartTap && !workersTap {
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
	state, stateCol := tabState(th, t)
	var dot layout.Widget
	if online && groupOf(t) == working && state != "" {
		dot = func(gtx C) D { return workingDot(gtx, th.Blue, a.pulseFrom) }
	}
	sep := " · "
	if cmd := approvalCommand(t); cmd != "" && !t.Exited && !t.Seen && t.State == string(model.StatePendingApproval) {
		state, sep, sub = "Wants to run", " ", cmd
	}
	now := gtx.Now
	if now.IsZero() {
		now = time.Now()
	}
	ageText := ""
	if !w.UpdatedAt.IsZero() && !canRestart {
		ageText = strings.TrimSuffix(sidebar.RelTime(now, w.UpdatedAt), " ago")
	}

	big := bigText(gtx)
	lines, align := 1, layout.Middle
	if big {
		lines, align = 3, layout.Start
	}
	// why: Allow and Deny go under the command, which they would cut short
	// beside it.
	_, asksMove := b.asks.at(gtx, canAnswer)
	asks := canAnswer || asksMove
	under := big || asks
	const gap = 12
	var actions layout.Widget
	switch {
	case asks:
		actions = func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return tapPill(gtx, th, &b.allow, gap/2, theme.Mix(th.Surface, th.Green, 0.14), th.Green, "Allow")
				}),
				layout.Rigid(layout.Spacer{Width: gap}.Layout),
				layout.Rigid(func(gtx C) D {
					return tapPill(gtx, th, &b.deny, gap/2, theme.Mix(th.Surface, th.Red, 0.14), th.Red, "Deny")
				}),
			)
		}
	case canRestart:
		actions = func(gtx C) D {
			return tapPill(gtx, th, &b.restart, gap/2, theme.Mix(th.Surface, th.Blue, 0.14), th.Blue, "Restart")
		}
	}
	titleLine := func(gtx C) D {
		line := []layout.FlexChild{layout.Flexed(1, func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, font.SemiBold), 16, th.Fg, lines, title)
		})}
		if ageText != "" {
			line = append(line,
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, ageText) }),
			)
		}
		return layout.Flex{Alignment: align}.Layout(gtx, line...)
	}

	left := unit.Dp(20 + 12*depth)
	if big {
		left = 20
	}
	return b.open.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(title).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		mRec := op.Record(gtx.Ops)
		d := layout.Inset{Left: left, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(44))
			row := []layout.FlexChild{
				layout.Rigid(func(gtx C) D {
					return stateRing(gtx, th, t, online, func(gtx C) D { return a.tabRepoTile(gtx, m, w, t) })
				}),
				layout.Rigid(layout.Spacer{Width: 12}.Layout),
				layout.Flexed(1, func(gtx C) D {
					col := []layout.FlexChild{
						layout.Rigid(titleLine),
						layout.Rigid(layout.Spacer{Height: 2}.Layout),
						layout.Rigid(func(gtx C) D { return stateLine(gtx, th, dot, state, stateCol, sep, sub) }),
					}
					if under && actions != nil {
						col = append(col, layout.Rigid(func(gtx C) D {
							w := func(gtx C) D { return layout.Inset{Top: 12, Bottom: 4}.Layout(gtx, actions) }
							if asks {
								return b.asks.show(gtx, canAnswer, w)
							}
							return w(gtx)
						}))
					}
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx, col...)
				}),
			}
			if !under && actions != nil {
				row = append(row, layout.Rigid(layout.Spacer{Width: 10}.Layout), layout.Rigid(actions))
			}
			if len(kids) > 0 {
				h, space := unit.Dp(64), unit.Dp(12) // the row's height
				if under {
					h = minTap // why: Allow and Deny are under it
				} else if actions != nil {
					space = workersPad + gap/2 // why: Restart's tap area ends where this one starts
				}
				row = append(row, layout.Rigid(layout.Spacer{Width: space}.Layout),
					layout.Rigid(func(gtx C) D { return a.workersPill(gtx, m, &b.workers, kids, x, h) }))
			}
			if under {
				return layout.Flex{Alignment: layout.Start}.Layout(gtx, row...)
			}
			return midFlex(gtx, row...)
		})
		call := mRec.Stop()
		if b.open.Pressed() && !b.allow.Pressed() && !b.deny.Pressed() && !b.restart.Pressed() && !b.workers.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.05), clip.Rect{Max: d.Size}.Op())
		}
		call.Add(gtx.Ops)
		return d
	})
}

// stateLine is a row's second line: dot if any, its state in words, then rest
// in mono, on its own line at a large text size.
func stateLine(gtx C, th *theme.Theme, dot layout.Widget, state string, col color.NRGBA, sep, rest string) D {
	word := layout.Rigid(func(gtx C) D {
		text := func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.Medium), 13.5, col, 1, state) }
		if dot == nil {
			return text(gtx)
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, layout.Rigid(dot), layout.Rigid(layout.Spacer{Width: 5}.Layout), layout.Rigid(text))
	})
	mono := func(gtx C) D { return label(gtx, th, th.MonoFont, 12.5, th.Muted, 1, rest) }
	switch {
	case state == "":
		return mono(gtx)
	case rest == "":
		return layout.Flex{}.Layout(gtx, word)
	case bigText(gtx):
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, word, layout.Rigid(mono))
	}
	return layout.Flex{Alignment: layout.Baseline}.Layout(gtx, word,
		layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, sep) }),
		layout.Flexed(1, mono),
	)
}

// approvalCommand is what t asks to run, "" when it does not say.
func approvalCommand(t remote.Tab) string {
	if r := approval(t); r != nil {
		return firstLine(cmp.Or(r.Command, r.Tool))
	}
	return firstLine(t.Detail)
}

// tabState is t's state in words and their color, "" for a finished turn
// the user has seen.
func tabState(th *theme.Theme, t remote.Tab) (string, color.NRGBA) {
	on := func(c color.NRGBA) color.NRGBA { return th.Readable(c, th.Surface) }
	if t.Exited {
		return cmp.Or(t.Label, "Parked"), th.Muted
	}
	if t.Seen {
		return "", th.Muted
	}
	switch model.AgentState(t.State) {
	case model.StatePendingApproval:
		return "Wants approval", on(th.Yellow)
	case model.StateAwaitingInput:
		return "Asks", on(th.Yellow)
	case model.StatePlanReady:
		return "Plan ready", on(th.Yellow)
	case model.StateWorking:
		return "Working", on(th.Blue)
	case model.StateError:
		return "Stopped", on(th.Red)
	case model.StateCompleted:
		return "Done", on(th.Green)
	}
	if phone.Busy(t) {
		return "Working", on(th.Blue)
	}
	return t.Label, th.Muted
}

// tabRepoTile draws the 28dp rounded repo icon (decoded favicon or letter tile
// via the sidebar's shared helper) with a small agent badge at the bottom-right corner.
func (a *App) tabRepoTile(gtx C, m phone.Machine, w model.Workspace, t remote.Tab) D {
	th := a.th
	size := gtx.Dp(28)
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
		bs := gtx.Dp(17)
		bx, by := size-bs+gtx.Dp(8), size-bs+gtx.Dp(8) // 2dp past the 40dp ring
		paint.FillShape(gtx.Ops, th.Surface, clip.Ellipse(image.Rect(bx, by, bx+bs, by+bs)).Op(gtx.Ops))
		ms := gtx.Dp(11)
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

// sessionChip names the session shown as a SurfaceSecondary pill beside the
// title, with a chevron when more than one session or machine exists.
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
		// The name goes last, so a long one is cut before the chevron is.
		mt := op.Record(gtx.Ops)
		tail := midFlex(gtx,
			layout.Rigid(func(gtx C) D {
				if !canOpen {
					return D{}
				}
				return layout.Inset{Left: 4}.Layout(gtx, func(gtx C) D {
					return sidebar.Icon(gtx, "chevron-down", gtx.Dp(14), th.Muted)
				})
			}),
			layout.Rigid(func(gtx C) D {
				if others == 0 {
					return D{}
				}
				return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D { return shellBadge(gtx, th, others) })
			}),
		)
		tailCall := mt.Stop()
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 11, Right: 11}.Layout(gtx, func(gtx C) D {
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Max.X = max(0, gtx.Constraints.Max.X-tail.Size.X)
					return label(gtx, th, weight(th.UIFont, font.Medium), 13, th.Fg, 1, name)
				}),
				layout.Rigid(func(gtx C) D { tailCall.Add(gtx.Ops); return tail }),
			)
		})
		call := m.Stop()
		pillH := max(gtx.Dp(30), d.Size.Y+gtx.Dp(12))
		hitH := max(pillH, gtx.Dp(minTap))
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
	return shellBadge(gtx, th, n)
}

// bar is the top bar: lead (a Back button, or nil), the middle, and the
// trailing buttons, over a line. Used by the pairing and new tab screens.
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
		gtx.Execute(op.InvalidateCmd{At: l.quietUntil})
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
			layout.Rigid(func(gtx C) D { return realTextButton(gtx, th, &a.list.retry, l.retryLabel()) }),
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

// menuPanel draws a menu over a scrim, under the top round buttons at the right,
// with rows, x of the way in; a tap on the scrim closes it.
func (a *App) menuPanel(gtx C, x float32, rows []layout.Widget) {
	th, l := a.th, &a.list
	if l.scrim.Clicked(gtx) {
		l.menu = ""
		return
	}
	full := gtx.Constraints.Max
	drawScrim(gtx, th, &l.scrim, x)
	w := min(full.X-2*gtx.Dp(14), gtx.Dp(260))
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, full.Y)}
	m := op.Record(gtx.Ops)
	d := layout.UniformInset(6).Layout(g, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rigids(rows)...)
	})
	call := m.Stop()
	anchor := image.Rect(gtx.Dp(14), 0, full.X-gtx.Dp(14), gtx.Dp(54))
	at := kit.Place(anchor, d.Size, image.Rectangle{Max: full}, kit.BelowEnd, gtx.Dp(4), gtx.Dp(12))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer popIn(gtx, x, d.Size)()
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
	x := menuPop(gtx, &l.morePop, l.menu == "more")
	if l.menu != "more" {
		if x == 0 {
			return
		}
		gtx = gtx.Disabled()
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	}
	if l.moreMachines.Clicked(gtx) {
		a.machines, l.menu = true, ""
		l.morePop.Rest(0) // why: the list draws again only on the way back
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
		l.morePop.Rest(0)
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
	a.menuPanel(gtx, x, rows)
}

// sessionMenu is the sheet that lists each machine's sessions under its
// name, each with its tabs and what waits there, and Add machine; a pick
// shows it.
func (a *App) sessionMenu(gtx C) {
	th, l := a.th, &a.list
	on := l.menu == "sessions"
	if !l.sheet.up(on) {
		return
	}
	if l.add.Clicked(gtx) && on {
		a.adding, l.menu, on = true, "", false
	}
	var rows []layout.Widget
	if a.fleet != nil {
		for i, m := range a.fleet.Machines {
			ln := a.links[m.ID]
			head := m.Name
			if ln != nil && !ln.online && ln.offline != "" {
				head += ", offline"
			}
			rows = append(rows, func(gtx C) D {
				return layout.Inset{Left: 22, Right: 22, Top: map[bool]unit.Dp{false: 14}[i == 0], Bottom: 4}.Layout(gtx, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 13, th.Muted, 1, head)
				})
			})
			for _, s := range a.st.Sessions {
				if !a.on(s.ID, m.ID) {
					continue
				}
				c := l.btn("s:" + m.ID + "/" + s.ID)
				if c.Clicked(gtx) && on {
					a.session, a.picked, l.menu, on = s.ID, true, "", false
				}
				rows = append(rows, a.sessionRow(c, s, m.ID))
			}
		}
	}
	rows = append(rows, func(gtx C) D {
		return layout.Inset{Left: 22, Right: 22, Top: 8, Bottom: 8}.Layout(gtx, func(gtx C) D { return divider(gtx, th.Border) })
	}, func(gtx C) D {
		return sheetRow(gtx, th, &l.add, false, "Add machine", "", func(gtx C) D { return glyph(gtx, "plus", 20, th.Primary) })
	})
	if open := l.sheet.layout(gtx, th, on, &l.sheetList, sheetTitle(th, "Sessions", ""), rows); open != on {
		l.menu = map[bool]string{true: "sessions"}[open]
	}
}

// sessionRow is a session in the sheet under machine: its name over its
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
	var trail layout.Widget
	if waits > 0 {
		sub += " · " + strconv.Itoa(waits) + " waiting"
		trail = func(gtx C) D { return shellBadge(gtx, th, waits) }
	}
	return func(gtx C) D { return sheetRow(gtx, th, c, s.ID == a.session, s.Name, sub, trail) }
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
