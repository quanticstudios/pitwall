package mobile

import (
	"context"
	"image"
	"image/color"
	"strconv"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	uifleet "github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const fleetCircleCheck = "M2 12a10 10 0 1 0 20 0a10 10 0 1 0-20 0M9 12l2 2 4-4"

func circleCheckIcon(gtx C, size unit.Dp, col color.NRGBA) D {
	return sidebar.IconPath(gtx, fleetCircleCheck, gtx.Dp(size), col)
}

type fleetFallback uint8

const (
	fleetFallbackNone fleetFallback = iota
	fleetFallbackNoTab
	fleetFallbackNoWorkers
)

// fleetView is the Fleet screen: the paired machines' fleets as a list
// grouped by stack, and a worker's detail sheet over it.
type fleetView struct {
	open       bool
	back       widget.Clickable
	list       layout.List
	rows       map[string]*widget.Clickable // by lane id
	sel        string                       // the lane whose sheet shows; "" for none
	ret        *chatView                    // the chat Back returns to when Crew opened Fleet
	retM       string
	scope      string // namespaced orchestrator ID, "" for all
	fallback   fleetFallback
	scopeBtn   widget.Clickable
	scopeOpen  bool
	scopeScrim widget.Clickable
	scopeList  layout.List
	scopeRows  map[string]*widget.Clickable
	sheet      fleetSheet
	request    uint64
	projection struct {
		valid    bool
		scope    string
		rows     []fleetRow
		count    fleetCount
		allCount fleetCount
		choices  []fleetScopeChoice
	}
	// fetch reads a page of a workspace's messages; nil reads it from the
	// machine's client. Tests set it.
	fetch func(machine, window, workspace, cursor string, done func(remote.FleetPage, error))
	// do replaces the sheet's Crew drawer calls to the machine; tests set it.
	do func(call func(ctx context.Context, api chatAPI) error, done func(error))
}

func (v *fleetView) scopeRow(id string) *widget.Clickable {
	if v.scopeRows == nil {
		v.scopeRows = map[string]*widget.Clickable{}
	}
	c := v.scopeRows[id]
	if c == nil {
		c = new(widget.Clickable)
		v.scopeRows[id] = c
	}
	return c
}

func (v *fleetView) row(id string) *widget.Clickable {
	if v.rows == nil {
		v.rows = map[string]*widget.Clickable{}
	}
	c := v.rows[id]
	if c == nil {
		c = new(widget.Clickable)
		v.rows[id] = c
	}
	return c
}

// pickFleetLane opens id's sheet, fresh when it is another lane.
func (a *App) pickFleetLane(id string) {
	v := &a.fleetUI
	if v.sheet.lane != id {
		v.sheet = fleetSheet{lane: id}
	}
	v.sel = id
	a.refreshFleetMessages("")
	a.syncWatches()
}

// fleetBack steps back once: the messages dropdown, then the sheet, then
// the scope menu, then the Fleet screen.
func (a *App) fleetBack() {
	v := &a.fleetUI
	switch {
	case v.sel != "" && v.sheet.winOpen:
		v.sheet.winOpen = false
	case v.sel != "":
		for _, lane := range v.sheet.cv.sheet.lanes {
			if lane.answersOpen {
				lane.answersOpen = false
				return
			}
		}
		a.closeFleetSheet()
	case v.scopeOpen:
		v.scopeOpen = false
	default:
		v.open = false
		if v.ret != nil {
			a.chat, a.chatM = v.ret, v.retM
			v.ret, v.retM = nil, ""
		}
		a.syncWatches()
	}
}

func (a *App) closeFleetSheet() {
	v := &a.fleetUI
	v.sel = ""
	v.request++
	v.sheet.winOpen, v.sheet.loading = false, false
	v.sheet.cv = chatView{}
	v.sheet.feed, v.sheet.feedPane = nil, ""
	a.syncWatches()
}

// fleetBarShown reports whether the Tabs and Agents screens show the Fleet
// bar: a machine that serves fleets has one with a lane in it. A machine
// whose daemon predates fleets sends neither the capability nor fleets.
func (a *App) fleetBarShown() bool {
	if a.fleet == nil {
		return false
	}
	for _, m := range a.fleet.Machines {
		if a.machineHasFleet(m.ID) {
			return true
		}
	}
	return false
}

func (a *App) machineHasFleet(machine string) bool {
	l := a.links[machine]
	if l == nil || !l.hello.Fleet {
		return false
	}
	ss := a.fleetSnaps[machine]
	for _, s := range ss {
		for _, r := range s.Graph.Repos {
			for _, g := range r.Groups {
				if len(g.Lanes) > 0 {
					return true
				}
			}
		}
	}
	return false
}

func (a *App) syncFleetProjection() {
	v := &a.fleetUI
	p := &v.projection
	if p.valid && p.scope == v.scope {
		return
	}
	p.choices = fleetScopes(a.fleet.Machines, a.fleetSnaps)
	p.allCount = countFleet(a.fleet.Machines, a.fleetSnaps)
	if v.scope != "" {
		found := false
		for _, ch := range p.choices {
			if ch.id == v.scope {
				found = true
				break
			}
		}
		if !found {
			v.scope = ""
			if v.ret != nil || a.chat != nil {
				v.fallback = fleetFallbackNoWorkers
			} else {
				v.fallback = fleetFallbackNone
			}
		}
	}
	p.scope = v.scope
	p.rows = fleetRowsScoped(a.fleet.Machines, a.fleetSnaps, v.scope)
	p.count = countFleetScoped(a.fleet.Machines, a.fleetSnaps, v.scope)
	p.valid = true
}

func (a *App) fleetList() ([]fleetRow, fleetCount) {
	a.syncFleetProjection()
	p := &a.fleetUI.projection
	return p.rows, p.count
}

// fleetOwnerForPane resolves the fleet orchestrator ID for the open tab at
// (machine, pane): the tab itself if it owns fleet lanes, the owner of its
// lane if it is a worker, or the owner of an ancestor tab. Returns "" when
// the tab has no fleet workers.
func (a *App) fleetOwnerForPane(machine, pane string) string {
	if a.fleet == nil || machine == "" || pane == "" {
		return ""
	}
	tabs := a.fleet.TabsOf(machine)
	byID := make(map[string]remote.Tab, len(tabs))
	var cur remote.Tab
	found := false
	for _, t := range tabs {
		byID[t.ID] = t
		if t.Pane == pane {
			cur, found = t, true
		}
	}
	if !found {
		return ""
	}
	owners := map[string]bool{}
	laneOwner := map[string]string{}
	for _, s := range a.fleetSnaps[machine] {
		for _, l := range s.Graph.Lanes() {
			if l.Owner == "" {
				continue
			}
			owners[l.Owner] = true
			if l.Workspace != "" {
				laneOwner[l.Workspace] = l.Owner
			}
			laneOwner[l.ID] = l.Owner
		}
	}
	seen := map[string]bool{}
	for cur.ID != "" && !seen[cur.ID] {
		seen[cur.ID] = true
		nsID := phone.NS(machine, cur.ID)
		if owners[nsID] {
			return nsID
		}
		if own := laneOwner[nsID]; own != "" && owners[own] {
			return own
		}
		if cur.Parent == "" {
			break
		}
		next, ok := byID[cur.Parent]
		if !ok {
			if nsParent := phone.NS(machine, cur.Parent); owners[nsParent] {
				return nsParent
			}
			break
		}
		cur = next
	}
	return ""
}

func (a *App) defaultFleetScope(laneID string) (string, fleetFallback) {
	machine, pane := "", ""
	switch {
	case a.chat != nil:
		machine, pane = a.chatM, a.chat.pane
	case a.fleetUI.ret != nil:
		machine, pane = a.fleetUI.retM, a.fleetUI.ret.pane
	}
	if machine == "" || pane == "" {
		return "", fleetFallbackNoTab
	}
	scope := a.fleetOwnerForPane(machine, pane)
	if scope == "" {
		return "", fleetFallbackNoWorkers
	}
	if laneID != "" {
		if _, l, _ := findLane(a.fleetSnaps, laneID); l != nil && l.Owner != "" && l.Owner != scope {
			return l.Owner, fleetFallbackNone
		}
	}
	return scope, fleetFallbackNone
}

func fleetScopeLabel(scope string, fb fleetFallback, choices []fleetScopeChoice, manyMachines bool) string {
	if scope != "" {
		for _, ch := range choices {
			if ch.id == scope {
				if manyMachines && ch.machine != "" {
					return ch.label + " · " + ch.machine
				}
				return ch.label
			}
		}
	}
	switch fb {
	case fleetFallbackNoTab:
		return "All (no tab open)"
	case fleetFallbackNoWorkers:
		return "All (no workers here)"
	default:
		return "All orchestrators"
	}
}

// openFleet shows the Fleet screen, scoped by default to the open tab's own
// fleet (falling back to All when no tab is open or the tab has no workers),
// with id's sheet open unless id is "".
func (a *App) openFleet(id string) {
	v := &a.fleetUI
	v.open = true
	v.scopeOpen = false
	v.scope, v.fallback = a.defaultFleetScope(id)
	v.projection.valid = false
	v.list.Position = layout.Position{}
	if id != "" {
		a.pickFleetLane(id)
	} else if v.sel != "" {
		a.closeFleetSheet()
	} else {
		a.syncWatches()
	}
}

// fleetBar is the Tabs and Agents screens' way into the Fleet screen:
// the workers and queued tasks, and the same live-request and failed
// counts as the Agents feed right below it.
func (a *App) fleetBar(gtx C) D {
	if !a.fleetBarShown() {
		return D{}
	}
	th := a.th
	if a.list.fleet.Clicked(gtx) {
		a.fleetUI.ret, a.fleetUI.retM = nil, ""
		a.openFleet("")
	}
	a.syncFleetProjection()
	n := a.fleetUI.projection.allCount
	counts := countTriage(a.triageItems())
	text := plural(n.workers, "worker")
	if n.queued > 0 {
		text += " · " + strconv.Itoa(n.queued) + " queued"
	}
	if counts.needs+counts.failed > 0 {
		text = "" // the pills need the room at 360dp
	}
	return layout.Inset{Left: pad, Right: pad, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
		return a.list.fleet.Layout(gtx, func(gtx C) D {
			pointer.CursorPointer.Add(gtx.Ops)
			fill := th.Surface
			if a.list.fleet.Pressed() {
				fill = th.Pressed
			}
			return box(gtx, fill, th.BorderSubtle, theme.RadiusControl, layout.Inset{Left: 10, Right: 8}, func(gtx C) D {
				gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(rowH))
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D { return sidebar.Icon(gtx, "git-branch", gtx.Dp(14), th.Muted) }),
					layout.Rigid(layout.Spacer{Width: 8}.Layout),
					layout.Rigid(func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.SemiBold), th.Sp(theme.Body), th.Fg, 1, "Fleet")
					}),
					layout.Rigid(layout.Spacer{Width: 8}.Layout),
					layout.Flexed(1, func(gtx C) D {
						return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Muted, 1, text)
					}),
					layout.Rigid(func(gtx C) D { return fleetPill(gtx, th, counts.needs, "needs you", th.StateNeedsYou) }),
					layout.Rigid(func(gtx C) D { return fleetPill(gtx, th, counts.failed, "failed", th.StateFailed) }),
					layout.Rigid(func(gtx C) D { return glyph(gtx, icRight, 14, th.Muted) }),
				)
			})
		})
	})
}

// fleetPill is a count with its word, so it reads without the color.
func fleetPill(gtx C, th *theme.Theme, n int, word string, col color.NRGBA) D {
	if n == 0 {
		return D{}
	}
	fill := theme.Mix(th.Surface, col, 0.18)
	return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D {
		return box(gtx, fill, theme.Mix(th.BorderSubtle, col, 0.5), 9, layout.Inset{Left: 7, Right: 7, Top: 2, Bottom: 2}, func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, font.Medium), th.Sp(theme.Caption), th.Readable(col, fill), 1, strconv.Itoa(n)+" "+word)
		})
	})
}

// fleetLayout draws the Fleet screen. Like the chat it draws in real dp,
// so it undoes the zoom; the detail sheet reuses Crew's answer drawer.
func (a *App) fleetLayout(gtx C) {
	gtx.Metric.PxPerDp /= zoom
	gtx.Metric.PxPerSp /= zoom
	th, v := a.th, &a.fleetUI
	if v.back.Clicked(gtx) {
		v.scopeOpen = false
		a.closeFleetSheet()
		a.fleetBack()
		return
	}
	now := gtx.Now
	if now.IsZero() {
		now = time.Now()
	}
	fleetMinuteTick(gtx, now)
	rows, n := a.fleetList()
	choices := v.projection.choices
	if v.sel == "" && len(choices) > 0 {
		if v.scopeBtn.Clicked(gtx) {
			v.scopeOpen = !v.scopeOpen
		}
		if v.scopeOpen {
			if v.scopeScrim.Clicked(gtx) {
				v.scopeOpen = false
			}
			if v.scopeRow("").Clicked(gtx) {
				v.scope, v.fallback, v.scopeOpen = "", fleetFallbackNone, false
				v.projection.valid = false
				v.list.Position = layout.Position{}
				rows, n = a.fleetList()
				choices = v.projection.choices
			}
			for _, ch := range choices {
				if v.scopeRow(ch.id).Clicked(gtx) {
					v.scope, v.fallback, v.scopeOpen = ch.id, fleetFallbackNone, false
					v.projection.valid = false
					v.list.Position = layout.Position{}
					rows, n = a.fleetList()
					choices = v.projection.choices
					break
				}
			}
		}
	} else {
		v.scopeOpen = false
	}
	sub := plural(n.workers, "worker")
	if n.queued > 0 {
		sub += " · " + strconv.Itoa(n.queued) + " queued"
	}
	legend := fleetLegendItemsAt(th, rows, now)
	scopeLbl := fleetScopeLabel(v.scope, v.fallback, choices, a.many())
	var headerH int
	paint.Fill(gtx.Ops, th.Bg)
	layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			d := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Left: 4, Right: 12, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return midFlex(gtx,
							layout.Rigid(func(gtx C) D { return crewIconButton(gtx, th, &v.back, icBack, 22, th.Fg) }),
							layout.Rigid(layout.Spacer{Width: 4}.Layout),
							layout.Rigid(func(gtx C) D {
								return label(gtx, th, weight(th.UIFont, font.SemiBold), 17, th.Fg, 1, "Fleet")
							}),
							layout.Rigid(layout.Spacer{Width: 10}.Layout),
							layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 13, th.Muted, 1, sub) }),
						)
					})
				}),
				layout.Rigid(func(gtx C) D {
					if len(choices) == 0 {
						return D{}
					}
					return a.fleetScopeButton(gtx, scopeLbl)
				}),
			)
			headerH = d.Size.Y
			return d
		}),
		layout.Rigid(func(gtx C) D { return divider(gtx, th.BorderSubtle) }),
		layout.Flexed(1, func(gtx C) D {
			if len(rows) == 0 {
				return layout.Center.Layout(gtx, func(gtx C) D { return body(gtx, th, th.Muted, "No fleet is running.") })
			}
			v.list.Axis = layout.Vertical
			return layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
				return v.list.Layout(gtx, len(rows)+1, func(gtx C, i int) D {
					if i == len(rows) {
						return layout.Spacer{Height: 16}.Layout(gtx)
					}
					r := rows[i]
					if v.sel == "" && !v.scopeOpen && r.kind == fleetWork && v.row(r.lane.ID).Clicked(gtx) {
						a.pickFleetLane(r.lane.ID)
					}
					return a.fleetRow(gtx, r, now)
				})
			})
		}),
		layout.Rigid(func(gtx C) D {
			if len(legend) == 0 {
				return D{}
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return divider(gtx, th.BorderSubtle) }),
				layout.Rigid(func(gtx C) D { return fleetLegendBar(gtx, th, legend) }),
			)
		}),
	)
	if v.scopeOpen && v.sel == "" && len(choices) > 0 {
		a.fleetScopeMenu(gtx, choices, headerH)
	}
	if v.sel != "" {
		a.fleetSheetLayout(gtx, now)
	}
}

func (a *App) fleetScopeButton(gtx C, text string) D {
	th, v := a.th, &a.fleetUI
	return layout.Inset{Left: 12, Right: 12, Bottom: 8}.Layout(gtx, func(gtx C) D {
		return v.scopeBtn.Layout(gtx, func(gtx C) D {
			pointer.CursorPointer.Add(gtx.Ops)
			fill := th.Surface
			if v.scopeBtn.Pressed() || v.scopeOpen {
				fill = th.Pressed
			}
			return box(gtx, fill, th.BorderSubtle, 10, layout.Inset{Left: 12, Right: 10}, func(gtx C) D {
				gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(crewHit))
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D { return sidebar.Icon(gtx, "git-branch", gtx.Dp(14), th.Muted) }),
					layout.Rigid(layout.Spacer{Width: 8}.Layout),
					layout.Flexed(1, func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.Medium), 13.5, th.Fg, 1, text)
					}),
					layout.Rigid(layout.Spacer{Width: 6}.Layout),
					layout.Rigid(func(gtx C) D { return glyph(gtx, icDown, 15, th.Muted) }),
				)
			})
		})
	})
}

func (a *App) fleetScopeMenu(gtx C, choices []fleetScopeChoice, topY int) {
	th, v := a.th, &a.fleetUI
	full := gtx.Constraints.Max
	v.scopeScrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: full}.Op())
		return D{Size: full}
	})
	allSub := plural(v.projection.allCount.workers, "worker")
	if v.projection.allCount.queued > 0 {
		allSub += " · " + strconv.Itoa(v.projection.allCount.queued) + " queued"
	}
	rowWidget := func(c *widget.Clickable, current bool, title, sub string) layout.Widget {
		return func(gtx C) D {
			return menuRow(gtx, th, c, current, func(gtx C) D {
				gtx.Constraints.Min.Y = gtx.Dp(crewHit - 10)
				return midFlex(gtx,
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.Medium), 14, th.Fg, 1, title) }),
							layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 12, fleetSheetMuted(th), 1, sub) }),
						)
					}),
					layout.Rigid(func(gtx C) D {
						if !current {
							return D{}
						}
						return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
							return sidebar.Icon(gtx, "check", gtx.Dp(15), th.Primary)
						})
					}),
				)
			})
		}
	}
	rows := make([]layout.Widget, 0, len(choices)+1)
	rows = append(rows, rowWidget(v.scopeRow(""), v.scope == "", "All orchestrators", allSub))
	for _, ch := range choices {
		sub := plural(ch.workers, "worker")
		if ch.queued > 0 {
			sub += " · " + strconv.Itoa(ch.queued) + " queued"
		}
		if a.many() && ch.machine != "" {
			sub = ch.machine + " · " + sub
		}
		rows = append(rows, rowWidget(v.scopeRow(ch.id), v.scope == ch.id, ch.label, sub))
	}
	w := full.X - 2*gtx.Dp(12)
	maxH := max(gtx.Dp(120), full.Y-topY-gtx.Dp(16))
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, maxH)}
	v.scopeList.Axis = layout.Vertical
	m := op.Record(gtx.Ops)
	d := layout.UniformInset(4).Layout(g, func(gtx C) D {
		return v.scopeList.Layout(gtx, len(rows), func(gtx C, i int) D { return rows[i](gtx) })
	})
	call := m.Stop()
	anchor := image.Rect(gtx.Dp(12), 0, full.X-gtx.Dp(12), topY)
	at := kit.Place(anchor, d.Size, image.Rectangle{Max: full}, kit.BelowStart, gtx.Dp(4), gtx.Dp(8))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	rect := image.Rectangle{Max: d.Size}
	kit.Surface(gtx, rect, gtx.Dp(theme.RadiusPopover), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	(&widget.Clickable{}).Layout(gtx, func(gtx C) D { return D{Size: d.Size} })
	call.Add(gtx.Ops)
}

func fleetMinuteTick(gtx C, now time.Time) {
	gtx.Execute(op.InvalidateCmd{At: now.Truncate(time.Minute).Add(time.Minute)})
}

func (a *App) fleetRow(gtx C, r fleetRow, now time.Time) D {
	th := a.th
	switch r.kind {
	case fleetHead:
		col := th.Readable(th.Muted, th.Bg)
		if r.machine == "" {
			col = th.Readable(th.StateNeedsYou, th.Bg)
		}
		return layout.Inset{Top: 14, Bottom: 6, Left: 2}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.SemiBold), 13, col, 1, r.title) }),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.MonoFont, 12, th.TextQuiet, 1, r.sub) }),
			)
		})
	case fleetStack:
		return layout.Inset{Top: 6, Bottom: 4, Left: 2}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D { return ringMark(gtx, th, r.ring) }),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Flexed(1, func(gtx C) D {
							return label(gtx, th, weight(th.MonoFont, font.SemiBold), 13, th.Fg, 2, r.title)
						}),
					)
				}),
				layout.Rigid(func(gtx C) D {
					if r.sub == "" {
						return D{}
					}
					return layout.Inset{Left: 18, Top: 2}.Layout(gtx, func(gtx C) D {
						return label(gtx, th, th.UIFont, 12.5, ringColor(th, r.ring, th.Bg), 1, r.sub)
					})
				}),
			)
		})
	}
	return a.fleetLaneRow(gtx, r, now)
}

// ringMark is a stack header's PR dot: hollow while planned or open,
// hatched blue while its checks run, red when they failed.
func ringMark(gtx C, th *theme.Theme, r *graph.Ring) D {
	s := gtx.Dp(10)
	col := ringColor(th, r, th.Bg)
	rr := clip.Ellipse{Max: image.Pt(s, s)}
	if r != nil && !r.Planned() {
		paint.FillShape(gtx.Ops, col, rr.Op(gtx.Ops))
	} else {
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: rr.Path(gtx.Ops), Width: float32(gtx.Dp(1.5))}.Op())
	}
	return D{Size: image.Pt(s, s)}
}

func ringColor(th *theme.Theme, r *graph.Ring, bg color.NRGBA) color.NRGBA {
	switch {
	case r == nil || r.Planned():
		return th.Readable(th.Muted, bg)
	case r.State == model.PRMerged:
		return th.Readable(th.StateMerged, bg)
	case r.CI == model.CheckFail:
		return th.Readable(th.StateFailed, bg)
	case r.CI == model.CheckPending:
		return th.Readable(th.StateWorking, bg)
	case r.CI == model.CheckPass:
		return th.Readable(th.StateMerged, bg)
	}
	return th.Readable(th.StatePROpen, bg)
}

// fleetLaneRow is a worker's or queued task's row: ticket and title, then
// its stepper and state word (or what it waits for), driver and meter.
func (a *App) fleetLaneRow(gtx C, r fleetRow, now time.Time) D {
	th, l := a.th, r.lane
	c := a.fleetUI.row(l.ID)
	fill, ring := th.Surface, th.BorderSubtle
	switch {
	case l.Queued:
		fill = th.Bg
	case fleetNeedsYou(l):
		ring = theme.Mix(th.BorderSubtle, th.StateNeedsYou, 0.55)
	case fleetFailed(l):
		ring = theme.Mix(th.BorderSubtle, th.StateFailed, 0.55)
	}
	meter, over := fleetMeter(l, now)
	drv := uifleet.DriverText(l)
	return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
		return c.Layout(gtx, func(gtx C) D {
			pointer.CursorPointer.Add(gtx.Ops)
			f := fill
			if c.Pressed() {
				f = th.Pressed
			}
			return box(gtx, f, ring, 12, layout.Inset{Left: 12, Right: 12, Top: 9, Bottom: 9}, func(gtx C) D {
				gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(38)) // 56dp with the padding
				face := sidebar.FaceFor(nil, l.Agent, l.Face)
				content := func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							return midFlex(gtx,
								layout.Rigid(func(gtx C) D {
									if face != nil || l.Driver.Provider == "" {
										return D{}
									}
									return layout.Inset{Right: 7}.Layout(gtx, func(gtx C) D {
										return sidebar.AgentMark(gtx, l.Driver.Provider, gtx.Dp(14), th.Muted)
									})
								}),
								layout.Rigid(func(gtx C) D {
									col := th.Fg
									if l.Queued {
										col = th.Muted
									}
									return label(gtx, th, weight(th.MonoFont, font.SemiBold), 13, col, 1, l.Ticket)
								}),
								layout.Rigid(layout.Spacer{Width: 8}.Layout),
								layout.Flexed(1, func(gtx C) D {
									col := th.Fg
									if l.Queued {
										col = th.Muted
									}
									return label(gtx, th, th.UIFont, 14, col, 1, l.Title)
								}),
							)
						}),
						layout.Rigid(func(gtx C) D {
							if !r.pinned {
								return D{}
							}
							return layout.Inset{Top: 4}.Layout(gtx, func(gtx C) D {
								return label(gtx, th, th.UIFont, 12.5, th.Readable(th.Muted, f), 2, r.sub)
							})
						}),
						layout.Rigid(layout.Spacer{Height: 6}.Layout),
						layout.Rigid(func(gtx C) D {
							if l.Queued {
								return midFlex(gtx,
									layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 12.5, th.Muted, 2, fleetWaits(l)) }),
									layout.Rigid(layout.Spacer{Width: 8}.Layout),
									layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 12.5, th.TextQuiet, 1, drv) }),
								)
							}
							cur, mark := fleetStepAt(l, now)
							return midFlex(gtx,
								layout.Rigid(func(gtx C) D { return stepper(gtx, th, cur, mark, f) }),
								layout.Rigid(layout.Spacer{Width: 8}.Layout),
								layout.Rigid(func(gtx C) D {
									return label(gtx, th, weight(th.UIFont, font.Medium), 12.5, stateColorAt(th, l, now, f), 1, fleetStateAt(l, now))
								}),
								layout.Rigid(layout.Spacer{Width: 8}.Layout),
								layout.Flexed(1, func(gtx C) D {
									gtx.Constraints.Min.X = gtx.Constraints.Max.X
									return layout.E.Layout(gtx, func(gtx C) D {
										return label(gtx, th, th.UIFont, 12.5, th.TextQuiet, 1, drv)
									})
								}),
								layout.Rigid(func(gtx C) D {
									if meter == "" {
										return D{}
									}
									col := th.Muted
									if over {
										col = th.Readable(th.Yellow, f)
									}
									return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
										return label(gtx, th, th.MonoFont, 12.5, col, 1, meter)
									})
								}),
							)
						}),
					)
				}
				if face == nil {
					return content(gtx)
				}
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D {
						alpha := float32(1)
						if l.Queued {
							alpha = 0.55
						}
						return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D {
							return sidebar.DrawFace(gtx, th, &a.faces, r.machine, *face, l.Driver.Provider, gtx.Dp(sidebar.Face32), f, alpha)
						})
					}),
					layout.Flexed(1, content),
				)
			})
		})
	})
}

// stateToken maps a lane to the same theme state token the desktop Fleet map
// uses: done is softer green, merged is solid bright green, idle is the only
// grey state, stalled is amber, and needs you is yellow.
func stateToken(th *theme.Theme, l *graph.Lane) color.NRGBA {
	return stateTokenAt(th, l, time.Time{})
}

func stateTokenAt(th *theme.Theme, l *graph.Lane, now time.Time) color.NRGBA {
	switch {
	case l.Queued:
		return th.TextQuiet
	case fleetNeedsYou(l):
		return th.StateNeedsYou
	case fleetFailed(l):
		return th.StateFailed
	case l.Stage == graph.StageMerged || l.State == model.LaneMerged:
		return th.StateMerged
	case (l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass) || l.State == model.LanePROpen:
		return th.StatePROpen
	case l.State == model.LaneDone:
		return th.StateDone
	case l.Stalled(now):
		return th.StateStalled
	case l.State == model.LaneIdle:
		return th.StateIdle
	}
	return th.StateWorking
}

func stateColor(th *theme.Theme, l *graph.Lane, bg color.NRGBA) color.NRGBA {
	return stateColorAt(th, l, time.Time{}, bg)
}

func stateColorAt(th *theme.Theme, l *graph.Lane, now time.Time, bg color.NRGBA) color.NRGBA {
	return th.Readable(stateTokenAt(th, l, now), bg)
}

// stepperGap is the space from one step's center to the next.
const stepperGap unit.Dp = 11

// stepper draws the six stages as dots on a line: the passed ones filled,
// the current one large and marked by shape (a dot, a ring when it waits
// on you, a cross when it failed, a check ring when done), the rest hollow.
func stepper(gtx C, th *theme.Theme, cur int, mark stepMark, bg color.NRGBA) D {
	n := len(fleetSteps)
	gap, h := gtx.Dp(stepperGap), gtx.Dp(12)
	w := gap*(n-1) + h
	mid := float32(h) / 2
	done := theme.Mix(bg, th.Fg, 0.55)
	rest := theme.Mix(bg, th.Fg, 0.25)
	line := clip.Rect{Min: image.Pt(h/2, h/2-max(1, gtx.Dp(0.75))), Max: image.Pt(w-h/2, h/2+max(1, gtx.Dp(0.75)))}
	paint.FillShape(gtx.Ops, rest, line.Op())
	if cur > 0 {
		paint.FillShape(gtx.Ops, done, clip.Rect{Min: line.Min, Max: image.Pt(h/2+cur*gap, line.Max.Y)}.Op())
	}
	dot := func(i int, r float32, col color.NRGBA, fill bool) {
		c := f32.Pt(mid+float32(i*gap), mid)
		e := clip.Ellipse{Min: image.Pt(int(c.X-r), int(c.Y-r)), Max: image.Pt(int(c.X+r), int(c.Y+r))}
		if fill {
			paint.FillShape(gtx.Ops, col, e.Op(gtx.Ops))
			return
		}
		paint.FillShape(gtx.Ops, bg, e.Op(gtx.Ops))
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: e.Path(gtx.Ops), Width: float32(gtx.Dp(1.25))}.Op())
	}
	small := float32(gtx.Dp(3))
	for i := range n {
		switch {
		case i < cur:
			dot(i, small, done, true)
		case i > cur:
			dot(i, small, rest, false)
		}
	}
	if cur < 0 {
		return D{Size: image.Pt(w, h)}
	}
	big := float32(gtx.Dp(5))
	switch mark {
	case stepNeeds:
		dot(cur, big, th.Readable(th.StateNeedsYou, bg), false)
	case stepFailed:
		col := th.Readable(th.StateFailed, bg)
		c := f32.Pt(mid+float32(cur*gap), mid)
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(c.Add(f32.Pt(-big, -big)))
		p.LineTo(c.Add(f32.Pt(big, big)))
		p.MoveTo(c.Add(f32.Pt(big, -big)))
		p.LineTo(c.Add(f32.Pt(-big, big)))
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(2))}.Op())
	case stepDone:
		dot(cur, big, bg, true)
		c := f32.Pt(mid+float32(cur*gap), mid)
		sz := gtx.Dp(12)
		o := op.Offset(image.Pt(int(c.X)-sz/2, int(c.Y)-sz/2)).Push(gtx.Ops)
		circleCheckIcon(gtx, 12, th.Readable(th.StateDone, bg))
		o.Pop()
	case stepStalled:
		dot(cur, big, th.Readable(th.StateStalled, bg), false)
	case stepIdle:
		dot(cur, big, th.Readable(th.StateIdle, bg), true)
	case stepPROpen:
		dot(cur, big, th.Readable(th.StatePROpen, bg), true)
	default:
		col := th.Readable(th.StateWorking, bg)
		if cur == n-1 {
			col = th.Readable(th.StateMerged, bg)
		}
		dot(cur, big, col, true)
	}
	return D{Size: image.Pt(w, h)}
}

type fleetLegendKind uint8

const (
	fleetLegendDot fleetLegendKind = iota
	fleetLegendRing
	fleetLegendCross
	fleetLegendCheckRing
)

type fleetLegendItem struct {
	label string
	kind  fleetLegendKind
	col   color.NRGBA
}

// fleetLegendItems collects the active lane states shown in rows, in canonical
// order, so color is never the only way to read a state on the phone.
func fleetLegendItems(th *theme.Theme, rows []fleetRow) []fleetLegendItem {
	return fleetLegendItemsAt(th, rows, time.Time{})
}

func fleetLegendItemsAt(th *theme.Theme, rows []fleetRow, now time.Time) []fleetLegendItem {
	var hasWorking, hasPROpen, hasNeeds, hasFailed, hasDone, hasMerged, hasIdle, hasStalled, hasQueued bool
	for _, r := range rows {
		if r.kind != fleetWork || r.lane == nil {
			continue
		}
		l := r.lane
		switch {
		case l.Queued:
			hasQueued = true
		case fleetNeedsYou(l):
			hasNeeds = true
		case fleetFailed(l):
			hasFailed = true
		case l.Stage == graph.StageMerged || l.State == model.LaneMerged:
			hasMerged = true
		case (l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass) || l.State == model.LanePROpen:
			hasPROpen = true
		case l.State == model.LaneDone:
			hasDone = true
		case l.Stalled(now):
			hasStalled = true
		case l.State == model.LaneIdle:
			hasIdle = true
		default:
			hasWorking = true
		}
	}
	var out []fleetLegendItem
	add := func(ok bool, it fleetLegendItem) {
		if ok {
			out = append(out, it)
		}
	}
	add(hasWorking, fleetLegendItem{"Working", fleetLegendDot, th.StateWorking})
	add(hasPROpen, fleetLegendItem{"PR open", fleetLegendDot, th.StatePROpen})
	add(hasNeeds, fleetLegendItem{"Needs you", fleetLegendRing, th.StateNeedsYou})
	add(hasFailed, fleetLegendItem{"Failed", fleetLegendCross, th.StateFailed})
	add(hasDone, fleetLegendItem{"Done", fleetLegendCheckRing, th.StateDone})
	add(hasMerged, fleetLegendItem{"Merged", fleetLegendDot, th.StateMerged})
	add(hasIdle, fleetLegendItem{"Idle", fleetLegendDot, th.StateIdle})
	add(hasStalled, fleetLegendItem{"Stalled", fleetLegendRing, th.StateStalled})
	add(hasQueued, fleetLegendItem{"Queued", fleetLegendRing, th.TextQuiet})
	return out
}

func fleetLegendSwatch(gtx C, th *theme.Theme, it fleetLegendItem) D {
	col := th.Readable(it.col, th.Bg)
	sz := gtx.Dp(10)
	switch it.kind {
	case fleetLegendCheckRing:
		return circleCheckIcon(gtx, 11, col)
	case fleetLegendRing:
		e := clip.Ellipse{Max: image.Pt(sz, sz)}
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: e.Path(gtx.Ops), Width: float32(gtx.Dp(1.5))}.Op())
		return D{Size: image.Pt(sz, sz)}
	case fleetLegendCross:
		m := float32(gtx.Dp(1))
		s := float32(sz)
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(f32.Pt(m, m))
		p.LineTo(f32.Pt(s-m, s-m))
		p.MoveTo(f32.Pt(s-m, m))
		p.LineTo(f32.Pt(m, s-m))
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(1.8))}.Op())
		return D{Size: image.Pt(sz, sz)}
	default:
		paint.FillShape(gtx.Ops, col, clip.Ellipse{Max: image.Pt(sz, sz)}.Op(gtx.Ops))
		return D{Size: image.Pt(sz, sz)}
	}
}

func fleetLegendBar(gtx C, th *theme.Theme, items []fleetLegendItem) D {
	return layout.Inset{Left: 12, Right: 12, Top: 7, Bottom: 8}.Layout(gtx, func(gtx C) D {
		ws := make([]layout.Widget, len(items))
		lblCol := th.Readable(th.Muted, th.Bg)
		for i, it := range items {
			it := it
			ws[i] = func(gtx C) D {
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D { return fleetLegendSwatch(gtx, th, it) }),
					layout.Rigid(layout.Spacer{Width: 5}.Layout),
					layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 11.5, lblCol, 1, it.label) }),
				)
			}
		}
		return wrap(gtx, 10, ws)
	})
}
