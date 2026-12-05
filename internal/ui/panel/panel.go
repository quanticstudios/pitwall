// Package panel is the side panel: the tab's Crew worker lanes, Changes, and
// an overflow Timeline, with a compact Plan progress line in the header. It
// also draws a chat's transcript, for the main area, with the same rows.
package panel

import (
	"fmt"
	"image"
	"image/color"
	"strings"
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

	"github.com/quanticstudios/pitwall/internal/gitstat"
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

// Panel keeps the open view, per-lane state, overflow menu state and each
// view's scroll position between frames.
type Panel struct {
	view  View
	epoch time.Time

	lists   map[string]*layout.List
	tabBtn  map[View]*widget.Clickable
	fileBtn []widget.Clickable // one per changed file
	diff    *gitstat.FileStat  // the file clicked in Changes, until Diff takes it
	port    widget.Clickable
	url     string

	moreBtn      widget.Clickable
	expandBtn    widget.Clickable // Crew's expand: opens the fleet view
	expand       bool             // asked to open the fleet view, until ExpandFleet
	crewTag      int              // Crew's keyboard focus, for bare F
	crewKeys     bool             // Crew holds the keyboard
	wantKeys     bool             // take the keyboard on the next frame
	timelineBtn  widget.Clickable
	menuOpen     bool
	menuBackdrop int

	crew        map[string]*laneUI
	actions     []CrewAction
	openPanes   []string
	openWorkers []string
	hasCrew     bool
	hasWorkers  bool // Crew has a worker tab, so the fleet view has a lane to draw
	editing     bool
	tipKey      string
	tipSince    time.Time
	tipShown    time.Time

	// Set while drawing: something pulses or spins, or a duration ticks.
	live, tick bool
}

// Diff returns the file last clicked in Changes, once.
func (p *Panel) Diff() (gitstat.FileStat, bool) {
	f := p.diff
	p.diff = nil
	if f == nil {
		return gitstat.FileStat{}, false
	}
	return *f, true
}

// OpenURL returns the dev server link last clicked in Changes, once.
func (p *Panel) OpenURL() string {
	u := p.url
	p.url = ""
	return u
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
	p.tipKey = ""
	for _, lu := range p.crew {
		lu.trackHover = false
	}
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
	p.live, p.tick = false, false
	if p.port.Clicked(gtx) {
		p.url = in.DevURL
	}
	crewItems := buildCrewItems(&in)
	p.hasCrew = len(crewItems) > 0
	p.hasWorkers = hasWorkerLane(crewItems)
	tabs := tabsForCrew(&in, crewItems)
	hasTimeline := in.agent() != ""
	for _, t := range tabs {
		if b := p.tabBtn[t.view]; b != nil && b.Clicked(gtx) {
			p.view = t.view
			p.menuOpen = false
			p.list(string(t.view)).Position = layout.Position{}
		}
	}
	if !hasTimeline {
		p.menuOpen = false
	}
	for p.expandBtn.Clicked(gtx) {
		p.expand = p.hasWorkers
	}
	p.crewKeysUpdate(gtx)
	for p.moreBtn.Clicked(gtx) {
		if hasTimeline {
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

	for len(p.fileBtn) < len(in.Files) {
		p.fileBtn = append(p.fileBtn, widget.Clickable{})
	}
	for i, f := range in.Files {
		if p.fileBtn[i].Clicked(gtx) {
			p.diff = &f
		}
	}

	shown := p.view == ViewTimeline && hasTimeline
	for _, t := range tabs {
		shown = shown || t.view == p.view
	}
	if !shown {
		p.view = tabs[0].view
	}

	if p.view == ViewCrew {
		p.crewUpdate(gtx, &in, crewItems)
	} else {
		p.editing = false
		p.openPanes = p.openPanes[:0]
		p.openWorkers = p.openWorkers[:0]
		p.tipKey = ""
		for _, lu := range p.crew {
			lu.trackHover = false
		}
	}

	size := gtx.Constraints.Max
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: size}.Op())
	if p.view == ViewCrew {
		// Under the content, so a press on Crew's background gives it the
		// keyboard and a press on a control stays the control's.
		gioevent.Op(gtx.Ops, &p.crewTag)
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
	hd := d.tabs(hgtx, tabs, hasTimeline)
	header := hm.Stop()

	off := op.Offset(image.Pt(0, hd.Size.Y)).Push(gtx.Ops)
	bgtx := gtx
	bgtx.Constraints = layout.Exact(image.Pt(size.X, max(0, size.Y-hd.Size.Y)))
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

	switch {
	case p.live && !anim.Reduced():
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
	case p.tick:
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Truncate(time.Second).Add(time.Second)})
	default:
		if exp := crewNextExpiry(crewItems, in.Now); !exp.IsZero() {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(max(time.Millisecond, exp.Sub(in.Now)))})
		}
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

// tabs is the sticky tab row, optional overflow menu button, usage line, plan
// line, and the bottom hairline.
func (d *drawer) tabs(gtx layout.Context, tabs []tab, hasTimeline bool) layout.Dimensions {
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
	if hasTimeline || d.p.hasCrew {
		parts = append(parts, part{flex: true, w: func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 1)}
		}})
	}
	if d.p.hasWorkers {
		parts = append(parts, part{w: func(gtx layout.Context) layout.Dimensions {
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
	if hasTimeline {
		parts = append(parts,
			part{w: func(gtx layout.Context) layout.Dimensions {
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
	dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 10, Bottom: 10, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return row(gtx, parts...)
			})
		}),
		layout.Rigid(d.usageLine),
		layout.Rigid(d.planLine),
	)
	if d.p.menuOpen && hasTimeline {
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
	case ViewTimeline:
		out = d.timeline()
	default:
		out = d.changes()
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

// --- Changes ---

func (d *drawer) changes() []layout.Widget {
	in := d.in
	b := blankFor(in, ViewChanges)
	if !in.Git {
		return []layout.Widget{d.blank(b)}
	}
	add, del := 0, 0
	for _, f := range in.Files {
		add, del = add+f.Add, del+f.Del
	}
	base := in.baseName()
	sb := semibold(d.th.UIFont)
	out := []layout.Widget{pad(0, 2, 4, 2, func(gtx layout.Context) layout.Dimensions {
		parts := []part{
			{w: d.ui(12, d.c.quiet, "Worktree vs "+base+" · ")},
			{w: d.text(sb, d.th.Sp(theme.Small), d.c.green, fmt.Sprintf("+%d", add), 1)},
			{gap: gtx.Dp(4), w: d.text(sb, d.th.Sp(theme.Small), d.c.red, fmt.Sprintf("-%d", del), 1)},
		}
		if p := in.Ports.First; p != 0 {
			// A worktree tab's first port, at the right, then the open ones.
			right := []part{{w: d.text(d.th.MonoFont, d.th.Sp(theme.Caption), d.c.quiet, fmt.Sprint("PORT ", p), 1)}}
			if len(in.Listening) > 0 {
				right = append(right, part{gap: gtx.Dp(6), w: d.text(d.th.MonoFont, d.th.Sp(theme.Caption), d.c.green, "open "+strings.Trim(fmt.Sprint(in.Listening), "[]"), 1)})
			}
			parts = append(parts, part{flex: true, gap: gtx.Dp(8), w: func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return layout.E.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return rowFit(gtx, right...) })
			}})
			return row(gtx, parts...)
		}
		return rowFit(gtx, parts...)
	})}
	if in.DevURL != "" {
		out = append(out, pad(0, 2, 4, 2, func(gtx layout.Context) layout.Dimensions {
			return clickable(gtx, &d.p.port, d.text(d.th.UIFont, d.th.Sp(theme.Caption), d.c.green, strings.TrimPrefix(in.DevURL, "http://"), 1))
		}))
	}
	if b != nil {
		return append(out, d.blank(b))
	}
	// A click on a file opens its diff.
	for i, f := range in.Files {
		btn := &d.p.fileBtn[i]
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			dir, name := splitPath(f.Path)
			stCol := map[byte]color.NRGBA{'A': d.c.green, 'D': d.c.red, 'M': d.c.yellow, 'R': d.c.purple}[f.Status]
			if stCol.A == 0 {
				stCol = d.c.quiet
			}
			mono := d.th.MonoFont
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return clickable(gtx, btn, func(gtx layout.Context) layout.Dimensions {
				return boxed(gtx, layout.Inset{Top: 4, Bottom: 4, Left: 4, Right: 4}, func(gtx layout.Context) layout.Dimensions {
					return row(gtx,
						part{w: fixed(gtx.Dp(14), d.text(mono, d.th.Sp(theme.Caption), stCol, string(f.Status), 1))},
						part{gap: gtx.Dp(4), flex: true, w: func(gtx layout.Context) layout.Dimensions {
							return row(gtx, part{w: d.text(mono, d.th.Sp(theme.Small), d.c.quiet, dir, 1)}, part{flex: true, w: d.text(mono, d.th.Sp(theme.Small), theme.Mix(d.c.muted, d.c.fg, 0.7), name, 1)})
						}},
						part{gap: gtx.Dp(8), w: d.text(mono, d.th.Sp(theme.Caption), d.c.green, fmt.Sprintf("+%d", f.Add), 1)},
						part{gap: gtx.Dp(6), w: d.text(mono, d.th.Sp(theme.Caption), d.c.red, fmt.Sprintf("-%d", f.Del), 1)},
					)
				}, func(sz image.Point) {
					if btn.Hovered() {
						rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), d.th.SurfaceSecondary, theme.Transparent)
					}
				})
			})
		})
	}
	return out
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
