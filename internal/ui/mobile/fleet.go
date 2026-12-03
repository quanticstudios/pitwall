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
	"github.com/quanticstudios/pitwall/internal/remote"
	uifleet "github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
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
	sheet      fleetSheet
	request    uint64
	projection struct {
		valid bool
		rows  []fleetRow
		count fleetCount
	}
	// fetch reads a page of a workspace's messages; nil reads it from the
	// machine's client. Tests set it.
	fetch func(machine, window, workspace, cursor string, done func(remote.FleetPage, error))
	// do replaces the sheet's Crew drawer calls to the machine; tests set it.
	do func(call func(ctx context.Context, api chatAPI) error, done func(error))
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
// the Fleet screen.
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

func (a *App) fleetList() ([]fleetRow, fleetCount) {
	p := &a.fleetUI.projection
	if !p.valid {
		p.rows = fleetRows(a.fleet.Machines, a.fleetSnaps)
		p.count = countFleet(a.fleet.Machines, a.fleetSnaps)
		p.valid = true
	}
	return p.rows, p.count
}

// openFleet shows the Fleet screen, with id's sheet open unless id is "".
func (a *App) openFleet(id string) {
	a.fleetUI.open = true
	if id != "" {
		a.pickFleetLane(id)
	} else if a.fleetUI.sel != "" {
		a.closeFleetSheet()
	} else {
		a.syncWatches()
	}
}

// fleetBar is the Tabs and Agents screens' way into the Fleet screen:
// the workers and queued tasks, and what waits on you or failed.
func (a *App) fleetBar(gtx C) D {
	if !a.fleetBarShown() {
		return D{}
	}
	th := a.th
	if a.list.fleet.Clicked(gtx) {
		a.openFleet("")
	}
	_, n := a.fleetList()
	text := plural(n.workers, "worker")
	if n.queued > 0 {
		text += " · " + strconv.Itoa(n.queued) + " queued"
	}
	if n.needs+n.failed > 0 {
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
					layout.Rigid(func(gtx C) D { return fleetPill(gtx, th, n.needs, "needs you", th.Yellow) }),
					layout.Rigid(func(gtx C) D { return fleetPill(gtx, th, n.failed, "failed", th.Red) }),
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
	sub := plural(n.workers, "worker")
	if n.queued > 0 {
		sub += " · " + strconv.Itoa(n.queued) + " queued"
	}
	paint.Fill(gtx.Ops, th.Bg)
	layout.Flex{Axis: layout.Vertical}.Layout(gtx,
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
					if v.sel == "" && r.kind == fleetWork && v.row(r.lane.ID).Clicked(gtx) {
						a.pickFleetLane(r.lane.ID)
					}
					return a.fleetRow(gtx, r, now)
				})
			})
		}),
	)
	if v.sel != "" {
		a.fleetSheetLayout(gtx, now)
	}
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
			col = th.Readable(th.Yellow, th.Bg)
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
		return th.Readable(th.Green, bg)
	case r.CI == model.CheckFail:
		return th.Readable(th.Red, bg)
	case r.CI == model.CheckPending:
		return th.Readable(th.Blue, bg)
	case r.CI == model.CheckPass:
		return th.Readable(th.Green, bg)
	}
	return th.Readable(th.Purple, bg)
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
	case l.Attention == graph.AttentionNeedsYou:
		ring = theme.Mix(th.BorderSubtle, th.Yellow, 0.55)
	case l.Attention == graph.AttentionFailed:
		ring = theme.Mix(th.BorderSubtle, th.Red, 0.55)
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
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						return midFlex(gtx,
							layout.Rigid(func(gtx C) D {
								if l.Driver.Provider == "" {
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
						cur, mark := fleetStep(l)
						return midFlex(gtx,
							layout.Rigid(func(gtx C) D { return stepper(gtx, th, cur, mark, f) }),
							layout.Rigid(layout.Spacer{Width: 8}.Layout),
							layout.Rigid(func(gtx C) D {
								return label(gtx, th, weight(th.UIFont, font.Medium), 12.5, stateColor(th, l, f), 1, fleetState(l))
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
			})
		})
	})
}

func stateColor(th *theme.Theme, l *graph.Lane, bg color.NRGBA) color.NRGBA {
	switch {
	case l.Attention == graph.AttentionNeedsYou:
		return th.Readable(th.Yellow, bg)
	case l.Attention == graph.AttentionFailed:
		return th.Readable(th.Red, bg)
	case l.Stage == graph.StageMerged:
		return th.Readable(th.Green, bg)
	}
	return th.Readable(th.Blue, bg)
}

// stepperGap is the space from one step's center to the next.
const stepperGap unit.Dp = 11

// stepper draws the six stages as dots on a line: the passed ones filled,
// the current one large and marked by shape (a dot, a ring when it waits
// on you, a cross when it failed), the rest hollow.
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
		dot(cur, big, th.Readable(th.Yellow, bg), false)
	case stepFailed:
		col := th.Readable(th.Red, bg)
		c := f32.Pt(mid+float32(cur*gap), mid)
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(c.Add(f32.Pt(-big, -big)))
		p.LineTo(c.Add(f32.Pt(big, big)))
		p.MoveTo(c.Add(f32.Pt(big, -big)))
		p.LineTo(c.Add(f32.Pt(-big, big)))
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(2))}.Op())
	default:
		col := th.Readable(th.Blue, bg)
		if cur == n-1 {
			col = th.Readable(th.Green, bg)
		}
		dot(cur, big, col, true)
	}
	return D{Size: image.Pt(w, h)}
}
