// Package panel is the side panel: the tab's Crew worker lanes and Timeline,
// with compact usage and Plan progress lines in the header. It also draws a
// chat's transcript, for the main area, with the same rows.
package panel

import (
	"fmt"
	"image"
	"image/color"
	"time"

	"gioui.org/font"
	gioevent "gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Width is the panel's width when the window has room; MinWidth is the
// narrowest it shrinks to before it hides.
const (
	Width    unit.Dp = 432
	MinWidth unit.Dp = 320
)

// CrewMode is which of Crew's two views shows.
type CrewMode uint8

const (
	CrewTriage CrewMode = iota
	CrewList
)

// Panel keeps the open view, per-lane state, overflow menu state and each
// view's scroll position between frames.
type Panel struct {
	view  View
	epoch time.Time

	lists  map[string]*layout.List
	tabBtn map[View]*widget.Clickable

	moreBtn      widget.Clickable
	expandBtn    widget.Clickable // Crew's expand: opens the fleet view
	expand       bool             // asked to open the fleet view, until ExpandFleet
	crewTag      int              // Crew's keyboard focus, for bare F
	crewKeys     bool             // Crew holds the keyboard
	wantKeys     bool             // take the keyboard on the next frame
	timelineBtn  widget.Clickable
	menuOpen     bool
	menuBackdrop int

	cn councilUI

	crewMode       CrewMode
	crewModes      map[string]CrewMode // per-tab last Crew view choice
	crewWS         string              // last laid-out WorkspaceID
	crewOpened     bool                // false on first Layout or after Hide
	crewWasCrew    bool                // previous frame showed ViewCrew
	crewSeg        [2]widget.Clickable // Triage | List segmented switch
	crewLandedBtn  widget.Clickable    // Landed today fold toggle in Triage
	crewQueuedBtn  widget.Clickable    // the rest of a long queue in Triage
	crewQueuedOpen bool                // whether Queued is unfolded
	crewLandedOpen bool                // whether Landed today is unfolded
	crew           map[string]*laneUI
	actions        []CrewAction
	openPanes      []string
	openWorkers    []string
	hasCrew        bool
	hasWorkers     bool // Crew has a worker tab, so the fleet view has a lane to draw
	editing        bool
	tipKey         string
	tipSince       time.Time
	tipShown       time.Time

	// Set while drawing: something pulses or spins, or a duration ticks.
	live, tick bool
}

// Actions returns and clears the Crew actions triggered this frame.
func (p *Panel) Actions() []CrewAction {
	a := p.actions
	p.actions = nil
	return a
}

// OpenPanes returns the worker pane IDs whose lanes are expanded (or need you),
// so the window keeps their live screen frames flowing.
func (p *Panel) OpenPanes() []string { return p.openPanes }

// OpenWorkers returns the workspace IDs of worker lanes whose peek drawer is
// expanded, so the window only subscribes to chats for open drawers.
func (p *Panel) OpenWorkers() []string { return p.openWorkers }

// HasCrew reports whether the panel had any Crew lanes on its last Layout frame.
func (p *Panel) HasCrew() bool { return p.hasCrew }

// Editing reports whether a Crew send or answer input box holds keyboard focus.
func (p *Panel) Editing() bool { return p.editing }

// ExpandFleet reports, once, whether Crew's expand button or a bare F
// while Crew has the keys asked for the fleet view.
func (p *Panel) ExpandFleet() bool {
	e := p.expand
	p.expand = false
	return e
}

// CrewFocused reports whether Crew holds the keyboard, after a click on
// it: a bare F then opens the fleet view.
func (p *Panel) CrewFocused() bool { return p.crewKeys }

// CouncilFocused reports whether the Council tab holds the keys, for
// Space and Enter.
func (p *Panel) CouncilFocused() bool { return p.cn.keys && p.view == ViewCouncil }

// FocusCrew gives Crew the keyboard on its next frame, as when the fleet
// view it opened closes.
func (p *Panel) FocusCrew() { p.wantKeys = true }

// Blur clears the Crew editing state and the keyboard Crew holds or was
// to take, as when a pane is clicked.
func (p *Panel) Blur() {
	p.wantKeys = false
	p.Hide()
}

// Hide clears the Crew editing state while the panel is hidden; a FocusCrew
// waiting for the panel to show again stays.
func (p *Panel) Hide() {
	p.crewKeys = false
	p.editing = false
	p.menuOpen = false
	p.crewOpened = false
	p.tipKey = ""
	p.cn.wantQ, p.cn.wantKeys, p.cn.keys = false, false, false
	for _, lu := range p.crew {
		lu.trackHover = false
		lu.stageHover = false
	}
}

// CrewMode returns the active Crew view (Triage or List).
func (p *Panel) CrewMode() CrewMode { return p.crewMode }

// SetCrewMode selects m for Crew and saves it for the current tab.
func (p *Panel) SetCrewMode(m CrewMode) {
	p.crewMode = m
	p.crewOpened = true
	p.crewWasCrew = true
	if p.crewModes == nil {
		p.crewModes = map[string]CrewMode{}
	}
	p.crewModes[p.crewWS] = m
}

// SetSendFeedback records a delivery note ("delivered", "queued: ...", or an
// error) on the worker lane matching workspaceID.
func (p *Panel) SetSendFeedback(workspaceID, note string, isErr bool) {
	if workspaceID == "" {
		return
	}
	lu := p.laneState("w:" + workspaceID)
	lu.feedback, lu.feedbackErr, lu.feedbackAt = note, isErr, time.Now()
}

// SendFeedback returns the worker lane's latest delivery note.
func (p *Panel) SendFeedback(workspaceID string) (string, bool) {
	if lu := p.crew["w:"+workspaceID]; lu != nil {
		return lu.feedback, lu.feedbackErr
	}
	return "", false
}

// View returns the currently active panel view.
func (p *Panel) View() View { return p.view }

// SetView opens view.
func (p *Panel) SetView(v View) {
	p.view = v
	p.menuOpen = false
}

func (p *Panel) list(key string) *layout.List {
	if p.lists == nil {
		p.lists = map[string]*layout.List{}
	}
	l := p.lists[key]
	if l == nil {
		l = &layout.List{Axis: layout.Vertical}
		p.lists[key] = l
	}
	return l
}

// Layout draws the panel filling gtx's constraints. It asks for frames
// only while something on it moves: 30 a second for a pulse or spinner,
// once a second for a ticking duration.
func (p *Panel) Layout(gtx layout.Context, th *theme.Theme, in Input) layout.Dimensions {
	if p.epoch.IsZero() {
		p.epoch = gtx.Now
	}
	if p.tabBtn == nil {
		p.tabBtn = map[View]*widget.Clickable{}
	}
	if in.Now.IsZero() {
		in.Now = gtx.Now
	}
	p.cn.switchTab(in.WorkspaceID)
	p.live, p.tick = false, false
	crewItems := buildCrewItems(&in)
	p.hasCrew = len(crewItems) > 0
	p.hasWorkers = hasWorkerLane(crewItems)
	tabs := append(tabsForCrew(crewItems, in.Now), councilTabs(&in)...)
	hasTimeline := in.agent() != ""
	showOverflow := len(tabs) > 0 && hasTimeline
	for _, t := range tabs {
		if b := p.tabBtn[t.view]; b != nil && b.Clicked(gtx) {
			p.view = t.view
			p.menuOpen = false
			p.list(string(t.view)).Position = layout.Position{}
			if t.view == ViewCouncil && p.councilStage(&in) == stageConvene {
				p.openConvene()
			}
		}
	}
	if !showOverflow {
		p.menuOpen = false
	}
	for p.expandBtn.Clicked(gtx) {
		p.expand = p.hasWorkers
	}
	p.crewKeysUpdate(gtx)
	for p.moreBtn.Clicked(gtx) {
		if showOverflow {
			p.menuOpen = !p.menuOpen
		}
	}
	for p.timelineBtn.Clicked(gtx) {
		p.view = ViewTimeline
		p.menuOpen = false
		p.list(string(ViewTimeline)).Position = layout.Position{}
	}
	if p.menuOpen {
		for {
			if _, ok := gtx.Event(pointer.Filter{Target: &p.menuBackdrop, Kinds: pointer.Press}); !ok {
				break
			}
			p.menuOpen = false
		}
	}

	if len(tabs) == 0 {
		p.view = ViewTimeline
	} else {
		shown := p.view == ViewTimeline && hasTimeline
		for _, t := range tabs {
			shown = shown || t.view == p.view
		}
		if !shown {
			p.view = tabs[0].view
			if p.view == ViewCouncil && hasTimeline {
				p.view = ViewTimeline // Council is opened, never fallen back to
			}
		}
	}

	if p.view == ViewCrew {
		p.cn.wantQ, p.cn.wantKeys, p.cn.keys = false, false, false
		wsChanged := in.WorkspaceID != p.crewWS
		if wsChanged && p.crewWS == "" && p.crewOpened {
			// Adopt the first real WorkspaceID after an explicit SetCrewMode
			// before the first Layout without discarding that mode.
			p.crewWS = in.WorkspaceID
			if p.crewModes == nil {
				p.crewModes = map[string]CrewMode{}
			}
			p.crewModes[p.crewWS] = p.crewMode
			wsChanged = false
		}
		entering := !p.crewOpened || !p.crewWasCrew || wsChanged
		if wsChanged {
			p.crewWS = in.WorkspaceID
		}
		if entering {
			p.crewOpened = true
			if crew.AnyNeedsYou(crewItems, in.Now) {
				p.crewMode = CrewTriage
			} else if saved, ok := p.crewModes[p.crewWS]; ok {
				p.crewMode = saved
			} else {
				p.crewMode = CrewTriage
			}
		}
		for i, mode := range [2]CrewMode{CrewTriage, CrewList} {
			for p.crewSeg[i].Clicked(gtx) {
				p.crewMode = mode
				if p.crewModes == nil {
					p.crewModes = map[string]CrewMode{}
				}
				p.crewModes[p.crewWS] = mode
				p.list(string(ViewCrew)).Position = layout.Position{}
			}
		}
		p.crewUpdate(gtx, &in, crewItems)
	} else if p.view == ViewCouncil {
		p.editing = false
		p.openWorkers = p.openWorkers[:0]
		p.tipKey = ""
		for _, lu := range p.crew {
			lu.trackHover = false
			lu.stageHover = false
		}
		p.councilFocus(gtx, &in)
		p.councilUpdate(gtx, &in)
	} else {
		p.editing = false
		p.cn.wantQ, p.cn.wantKeys, p.cn.keys = false, false, false
		p.openPanes = p.openPanes[:0]
		p.openWorkers = p.openWorkers[:0]
		p.tipKey = ""
		for _, lu := range p.crew {
			lu.trackHover = false
			lu.stageHover = false
		}
	}
	p.crewWasCrew = p.view == ViewCrew

	size := gtx.Constraints.Max
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: size}.Op())
	if p.view == ViewCrew {
		// Under the content, so a press on Crew's background gives it the
		// keyboard and a press on a control stays the control's.
		gioevent.Op(gtx.Ops, &p.crewTag)
	} else if p.view == ViewCouncil {
		gioevent.Op(gtx.Ops, &p.cn.tag)
		p.crewKeys = false
	} else {
		p.crewKeys = false
	}
	sec := gtx.Now.Sub(p.epoch).Seconds()
	if anim.Reduced() {
		sec = 0
	}
	d := &drawer{p: p, th: th, c: palette(th), in: &in, t: sec, crewItems: crewItems}

	hm := op.Record(gtx.Ops)
	hgtx := gtx
	hgtx.Constraints = layout.Constraints{Max: size}
	hd := d.tabs(hgtx, tabs, showOverflow)
	header := hm.Stop()

	footH := 0
	if p.view == ViewCouncil {
		fm := op.Record(gtx.Ops)
		fgtx := gtx
		fgtx.Constraints = layout.Constraints{Max: size}
		fd := d.councilFoot(fgtx)
		foot := fm.Stop()
		footH = fd.Size.Y
		fo := op.Offset(image.Pt(0, size.Y-footH)).Push(gtx.Ops)
		foot.Add(gtx.Ops)
		fo.Pop()
	}

	off := op.Offset(image.Pt(0, hd.Size.Y)).Push(gtx.Ops)
	bgtx := gtx
	bgtx.Constraints = layout.Exact(image.Pt(size.X, max(0, size.Y-hd.Size.Y-footH)))
	items := d.items()
	key := string(p.view)
	inset := layout.Inset{Left: 14, Right: 14}
	l := p.list(key)
	// The timeline follows its newest line once it overflows; a short one
	// stays at the top.
	l.ScrollToEnd = p.view == ViewTimeline && l.Position.Length > bgtx.Constraints.Max.Y
	heights := make([]int, len(items))
	l.Layout(bgtx, len(items), func(gtx layout.Context, i int) layout.Dimensions {
		dm := inset.Layout(gtx, items[i])
		heights[i] = dm.Size.Y
		return dm
	})
	off.Pop()
	header.Add(gtx.Ops)
	if !d.tipArmed {
		p.tipKey = ""
	}
	if d.tipText != "" && d.tipIdx >= l.Position.First && d.tipIdx < len(heights) {
		rowY := -l.Position.Offset
		for i := l.Position.First; i < d.tipIdx; i++ {
			rowY += heights[i]
		}
		anchor := d.tipRect.Add(image.Pt(gtx.Dp(14), hd.Size.Y+rowY))
		d.drawCrewTip(gtx, anchor, d.tipSide, size)
	}

	var next time.Time
	pick := func(at time.Time) {
		if !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	if p.live && !anim.Reduced() {
		pick(gtx.Now.Add(time.Second / 30))
	} else if p.tick {
		pick(gtx.Now.Truncate(time.Second).Add(time.Second))
	}
	if exp := crewNextExpiry(crewItems, in.Now); !exp.IsZero() {
		pick(gtx.Now.Add(max(time.Millisecond, exp.Sub(in.Now))))
	}
	if !next.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: next})
	}
	return layout.Dimensions{Size: size}
}

// drawer is one frame's drawing state.
type drawer struct {
	p         *Panel
	th        *theme.Theme
	c         pal
	in        *Input
	t         float64 // seconds since the panel's first frame, for animations
	crewItems []crewItem
	tipArmed  bool
	tipText   string
	tipIdx    int
	tipRect   image.Rectangle
	tipSide   kit.Side
}

func (d *drawer) ui(size unit.Sp, col color.NRGBA, s string) layout.Widget {
	return d.text(d.th.UIFont, size, col, s, 1)
}

func (d *drawer) text(f font.Font, size unit.Sp, col color.NRGBA, s string, lines int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions { return label(gtx, d.th, f, size, col, s, lines) }
}

// tabs is the sticky tab row (omitted when there are no tabs), optional
// overflow menu button, usage line, plan line, and the bottom hairline.
func (d *drawer) tabs(gtx layout.Context, tabs []tab, showOverflow bool) layout.Dimensions {
	hasUsage := d.in.usage() != nil
	hasPlan := d.in.Feed != nil && len(d.in.Feed.Plan) > 0
	if len(tabs) == 0 && !hasUsage && !hasPlan {
		return layout.Dimensions{}
	}
	var children []layout.FlexChild
	if len(tabs) > 0 {
		var parts []part
		for i, t := range tabs {
			btn := d.p.tabBtn[t.view]
			if btn == nil {
				btn = new(widget.Clickable)
				d.p.tabBtn[t.view] = btn
			}
			on := t.view == d.p.view
			parts = append(parts, part{gap: gapIf(i > 0, gtx.Dp(2)), w: func(gtx layout.Context) layout.Dimensions {
				return clickable(gtx, btn, func(gtx layout.Context) layout.Dimensions {
					col := d.c.muted
					if on || btn.Hovered() {
						col = d.c.fg
					}
					in := layout.Inset{Top: 5, Bottom: 5, Left: 9, Right: 9}
					return boxed(gtx, in, func(gtx layout.Context) layout.Dimensions {
						ps := []part{{w: d.ui(12.5, col, t.label)}}
						if t.live {
							ps = append(ps, part{gap: gtx.Dp(6), w: func(gtx layout.Context) layout.Dimensions {
								d.p.live = true
								s := gtx.Dp(6)
								off := op.Offset(image.Pt(0, gtx.Dp(5.5))).Push(gtx.Ops)
								circle(gtx, image.Point{}, s, theme.Mix(d.c.bg, d.c.blue, pulse(d.t)))
								off.Pop()
								return layout.Dimensions{Size: image.Pt(s, s)}
							}})
						}
						if t.count != "" {
							ps = append(ps, part{gap: gtx.Dp(gapF(t.live, 4, 6)), w: pad(2, 0, 0, 0, d.text(d.th.MonoFont, d.th.Sp(theme.Caption), d.c.quiet, t.count, 1))})
						}
						gtx.Constraints.Min = image.Point{}
						return rowFit(gtx, ps...)
					}, func(sz image.Point) {
						if on {
							rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), d.th.SurfaceSecondary, theme.Transparent)
						}
					})
				})
			}})
		}
		if showOverflow || d.p.hasCrew {
			parts = append(parts, part{flex: true, w: func(gtx layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 1)}
			}})
		}
		if d.p.view == ViewCrew && d.p.hasCrew {
			parts = append(parts, part{w: d.crewSwitch()})
		}
		if d.p.hasWorkers {
			parts = append(parts, part{gap: gapIf(d.p.view == ViewCrew && d.p.hasCrew, gtx.Dp(6)), w: func(gtx layout.Context) layout.Dimensions {
				col := d.c.muted
				if d.p.expandBtn.Hovered() {
					col = d.c.fg
				}
				return clickable(gtx, &d.p.expandBtn, func(gtx layout.Context) layout.Dimensions {
					return boxed(gtx, layout.Inset{Top: 5, Bottom: 5, Left: 7, Right: 7}, func(gtx layout.Context) layout.Dimensions {
						return sidebar.Icon(gtx, "maximize-2", gtx.Dp(15), col)
					}, func(sz image.Point) {
						if d.p.expandBtn.Hovered() {
							rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), d.th.SurfaceSecondary, theme.Transparent)
						}
					})
				})
			}})
		}
		if showOverflow {
			parts = append(parts,
				part{gap: gapIf(!d.p.hasWorkers && d.p.view == ViewCrew && d.p.hasCrew, gtx.Dp(6)), w: func(gtx layout.Context) layout.Dimensions {
					on := d.p.menuOpen || d.p.view == ViewTimeline
					col := d.c.muted
					if on || d.p.moreBtn.Hovered() {
						col = d.c.fg
					}
					return clickable(gtx, &d.p.moreBtn, func(gtx layout.Context) layout.Dimensions {
						return boxed(gtx, layout.Inset{Top: 5, Bottom: 5, Left: 7, Right: 7}, func(gtx layout.Context) layout.Dimensions {
							return sidebar.Icon(gtx, "ellipsis", gtx.Dp(15), col)
						}, func(sz image.Point) {
							if on || d.p.moreBtn.Hovered() {
								rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), d.th.SurfaceSecondary, theme.Transparent)
							}
						})
					})
				}},
			)
		}
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 10, Bottom: 10, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return row(gtx, parts...)
			})
		}))
	} else {
		children = append(children, layout.Rigid(space(10)))
	}
	children = append(children, layout.Rigid(d.usageLine), layout.Rigid(d.planLine))
	dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	if d.p.menuOpen && showOverflow {
		moreAnchor := image.Rect(
			gtx.Constraints.Max.X-gtx.Dp(12)-gtx.Dp(29),
			gtx.Dp(10),
			gtx.Constraints.Max.X-gtx.Dp(12),
			gtx.Dp(35),
		)
		d.overflowMenu(gtx, moreAnchor)
	}
	h := dims.Size.Y + gtx.Dp(1)
	w := gtx.Constraints.Max.X
	paint.FillShape(gtx.Ops, d.c.border, clip.Rect{Min: image.Pt(0, h-gtx.Dp(1)), Max: image.Pt(w, h)}.Op())
	return layout.Dimensions{Size: image.Pt(w, h)}
}

func (d *drawer) overflowMenu(gtx layout.Context, anchor image.Rectangle) {
	count := ""
	if n := len(timeline(d.in)); n > 0 {
		count = fmt.Sprint(n)
	}
	padPx := gtx.Dp(theme.SpaceXS)
	rowSz := image.Pt(gtx.Dp(156), gtx.Dp(30))
	box := rowSz.Add(image.Pt(2*padPx, 2*padPx))
	at := kit.Place(anchor, box, image.Rectangle{Max: gtx.Constraints.Max}, kit.BelowEnd, gtx.Dp(4), gtx.Dp(8))
	m := op.Record(gtx.Ops)
	bd := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
	gioevent.Op(gtx.Ops, &d.p.menuBackdrop)
	bd.Pop()

	o := op.Offset(at).Push(gtx.Ops)
	kit.Surface(gtx, image.Rectangle{Max: box}, gtx.Dp(theme.RadiusPopover), kit.Floating, d.th.BorderSubtle, d.th.SurfaceElevated)
	o2 := op.Offset(image.Pt(padPx, padPx)).Push(gtx.Ops)
	g := gtx
	g.Constraints = layout.Exact(rowSz)
	clickable(g, &d.p.timelineBtn, func(gtx layout.Context) layout.Dimensions {
		on := d.p.view == ViewTimeline
		if d.p.timelineBtn.Hovered() || on {
			paint.FillShape(gtx.Ops, d.th.HoverElevated, clip.UniformRRect(image.Rectangle{Max: rowSz}, gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
		}
		return layout.Inset{Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			rm := op.Record(gtx.Ops)
			ps := []part{{flex: true, w: d.text(medium(d.th.UIFont), d.th.Sp(theme.Body), d.c.fg, "Timeline", 1)}}
			if count != "" {
				ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.MonoFont, d.th.Sp(theme.Caption), d.c.muted, count, 1)})
			}
			dm := row(gtx, ps...)
			rcall := rm.Stop()
			to := op.Offset(image.Pt(0, max(0, (rowSz.Y-dm.Size.Y)/2))).Push(gtx.Ops)
			rcall.Add(gtx.Ops)
			to.Pop()
			return layout.Dimensions{Size: rowSz}
		})
	})
	o2.Pop()
	o.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// crewSwitch draws the segmented Triage | List control in the Crew header.
func (d *drawer) crewSwitch() layout.Widget {
	labels := [2]string{"Triage", "List"}
	modes := [2]CrewMode{CrewTriage, CrewList}
	return func(gtx layout.Context) layout.Dimensions {
		return boxed(gtx, layout.Inset{Top: 2, Bottom: 2, Left: 2, Right: 2}, func(gtx layout.Context) layout.Dimensions {
			var ps [2]part
			for i, lbl := range labels {
				btn := &d.p.crewSeg[i]
				on := d.p.crewMode == modes[i]
				ps[i] = part{gap: gapIf(i > 0, gtx.Dp(2)), w: func(gtx layout.Context) layout.Dimensions {
					return clickable(gtx, btn, func(gtx layout.Context) layout.Dimensions {
						f, col := d.th.UIFont, d.c.muted
						if on {
							f, col = semibold(d.th.UIFont), d.c.fg
						} else if btn.Hovered() {
							col = d.c.fg
						}
						return boxed(gtx, layout.Inset{Top: 3, Bottom: 3, Left: 8, Right: 8}, func(gtx layout.Context) layout.Dimensions {
							return label(gtx, d.th, f, unit.Sp(11.5), col, lbl, 1)
						}, func(sz image.Point) {
							switch {
							case on:
								fill := d.th.SurfaceElevated
								if fill == d.th.Surface {
									fill = d.th.SurfaceSecondary
								}
								rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(4), fill, theme.Transparent)
							case btn.Hovered():
								rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(4), d.th.SurfaceSecondary, theme.Transparent)
							}
						})
					})
				}}
			}
			gtx.Constraints.Min = image.Point{}
			return rowFit(gtx, ps[0], ps[1])
		}, func(sz image.Point) {
			rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(theme.RadiusControl), d.th.Surface, d.th.Border)
		})
	}
}

func gapIf(b bool, n int) int {
	if b {
		return n
	}
	return 0
}

func gapF(b bool, a, c unit.Dp) unit.Dp {
	if b {
		return a
	}
	return c
}

// rowFit is row sized to its content.
func rowFit(gtx layout.Context, parts ...part) layout.Dimensions {
	x, h := 0, 0
	for _, p := range parts {
		x += p.gap
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(max(0, gtx.Constraints.Max.X-x), gtx.Constraints.Max.Y)}
		dm := p.w(g)
		call := m.Stop()
		off := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		off.Pop()
		x += dm.Size.X
		h = max(h, dm.Size.Y)
	}
	return layout.Dimensions{Size: image.Pt(x, h)}
}

// items are the open view's rows, top to bottom.
func (d *drawer) items() []layout.Widget {
	var out []layout.Widget
	switch d.p.view {
	case ViewCrew:
		out = d.crew()
	case ViewCouncil:
		return append(append([]layout.Widget{space(16)}, d.council()...), space(16))
	default:
		out = d.timeline()
	}
	return append(append([]layout.Widget{space(12)}, out...), space(28))
}

// event is a timeline-style row: a time column and text.
func (d *drawer) event(at, txt string, bad bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		col := d.c.fg
		if bad {
			col = d.c.red
		}
		dims := layout.Inset{Top: 5, Bottom: 5}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return row(gtx,
				part{w: fixed(gtx.Dp(44), pad(1.5, 0, 0, 0, d.text(d.th.MonoFont, d.th.Sp(theme.Caption), d.c.quiet, at, 1)))},
				part{gap: gtx.Dp(10), flex: true, w: d.text(d.th.UIFont, d.th.Sp(theme.Small), col, txt, 0)},
			)
		})
		paint.FillShape(gtx.Ops, d.c.soft, clip.Rect{Min: image.Pt(0, dims.Size.Y-gtx.Dp(1)), Max: dims.Size}.Op())
		return dims
	}
}

// --- Timeline ---

func (d *drawer) timeline() []layout.Widget {
	if b := blankFor(d.in, ViewTimeline); b != nil {
		return []layout.Widget{d.blank(b)}
	}
	evs := timeline(d.in)
	out := make([]layout.Widget, 0, len(evs)+1)
	out = append(out, pad(0, 2, 6, 2, d.ui(11.5, d.c.quiet, fmt.Sprintf("Timeline · %d", len(evs)))))
	for _, e := range evs {
		out = append(out, d.event(e.at.Local().Format("15:04"), e.text, e.bad))
	}
	return out
}

// crewKeysUpdate gives Crew the keyboard on a press on its background or
// when asked, takes it back when Esc or another control takes it, and
// asks for the fleet view on a bare F while Crew has it.
func (p *Panel) crewKeysUpdate(gtx layout.Context) {
	if p.view != ViewCrew {
		return
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &p.crewTag, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			p.wantKeys = true
		}
	}
	if p.wantKeys {
		// Kept until Crew holds the keyboard: the panel can hide for a
		// frame as it slides back in.
		if !gtx.Focused(&p.crewTag) {
			gtx.Execute(key.FocusCmd{Tag: &p.crewTag})
		}
		p.crewKeys = true
	}
	for {
		ev, ok := gtx.Event(key.FocusFilter{Target: &p.crewTag}, key.Filter{Focus: &p.crewTag, Name: "F"},
			key.Filter{Focus: &p.crewTag, Name: key.NameEscape})
		if !ok {
			break
		}
		switch e := ev.(type) {
		case key.FocusEvent:
			// A loss from before a pending FocusCrew is stale.
			if e.Focus || !p.wantKeys {
				p.crewKeys = e.Focus
			}
			if e.Focus {
				p.wantKeys = false
			}
		case key.Event:
			if e.State != key.Press || e.Modifiers != 0 {
				continue
			}
			if e.Name == "F" {
				p.expand = p.hasWorkers
			} else {
				p.crewKeys, p.wantKeys = false, false
				gtx.Execute(key.FocusCmd{Tag: nil})
			}
		}
	}
}
