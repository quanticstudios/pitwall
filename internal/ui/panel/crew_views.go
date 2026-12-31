package panel

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	gioevent "gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// --- Triage view ("C, triage" + role face, model badge, and words on every row) ---

func (d *drawer) crewTriage() []layout.Widget {
	now := d.in.Now
	groups := crew.TriageGroups(d.crewItems, now)
	var out []layout.Widget

	hasActive, hasQueued, hasLanded := false, false, false
	for _, gr := range groups {
		switch gr.Bucket {
		case crew.BucketNeedsYou, crew.BucketInFlight:
			hasActive = true
		case crew.BucketQueued:
			hasQueued = true
		case crew.BucketLanded:
			hasLanded = true
		}
	}
	if !hasActive {
		msg := "Nothing is running. Every worker has finished."
		if hasQueued && !hasLanded {
			msg = "Nothing is running."
		}
		out = append(out, pad(2, 4, 8, 4, d.text(d.th.UIFont, unit.Sp(12), d.c.muted, msg, 0)))
	}

	for gi, gr := range groups {
		out = append(out, d.triageSectionHeader(gr.Bucket, len(gr.Items), gi > 0))
		switch gr.Bucket {
		case crew.BucketNeedsYou:
			for _, it := range gr.Items {
				listIdx := 1 + len(out)
				out = append(out, d.triageNeedsCard(it, listIdx, now))
			}
		case crew.BucketInFlight:
			for _, it := range gr.Items {
				listIdx := 1 + len(out)
				out = append(out, d.triageFlightItem(it, listIdx, now))
			}
		case crew.BucketQueued:
			show, more := gr.Items, len(gr.Items)-crewQueuedMax
			if more > 1 && !d.p.crewQueuedOpen {
				show = show[:crewQueuedMax]
			}
			for _, it := range show {
				out = append(out, d.triageQueuedRow(it))
			}
			if more > 1 {
				out = append(out, d.triageQueuedFold(more))
			}
		case crew.BucketLanded:
			out = append(out, d.triageLandedFold(gr.Items))
			if d.p.crewLandedOpen {
				for _, it := range gr.Items {
					if it.Worker != nil && it.Worker.TabClosed {
						out = append(out, d.triageQueuedRow(it)) // nothing to open
						continue
					}
					listIdx := 1 + len(out)
					out = append(out, d.triageLandedItem(it, listIdx, now))
				}
			}
		}
	}
	return out
}

func (d *drawer) triageSectionHeader(b crew.TriageBucket, count int, topGap bool) layout.Widget {
	col := d.th.Readable(d.th.Muted, d.c.bg)
	switch b {
	case crew.BucketNeedsYou:
		col = d.th.Readable(d.th.Yellow, d.c.bg)
	case crew.BucketLanded:
		col = d.th.Readable(d.th.Green, d.c.bg)
	}
	top := unit.Dp(2)
	if topGap {
		top = unit.Dp(10)
	}
	return pad(top, 2, 4, 2, func(gtx layout.Context) layout.Dimensions {
		return rowMid(gtx,
			part{w: d.text(semibold(d.th.UIFont), unit.Sp(12), col, crew.BucketNames[b], 1)},
			part{gap: gtx.Dp(7), flex: true, w: func(gtx layout.Context) layout.Dimensions {
				w, m, lw := gtx.Constraints.Max.X, gtx.Dp(2), max(gtx.Dp(1), 1)
				paint.FillShape(gtx.Ops, theme.Mix(d.c.bg, d.c.fg, 0.09), clip.Rect{Min: image.Pt(m, 0), Max: image.Pt(max(w-m, m), lw)}.Op())
				return layout.Dimensions{Size: image.Pt(w, lw)}
			}},
			part{gap: gtx.Dp(7), w: d.text(d.th.MonoFont, unit.Sp(11), d.c.muted, strconv.Itoa(count), 1)},
		)
	})
}

func (d *drawer) triageNeedsCard(it crewItem, listIdx int, now time.Time) layout.Widget {
	w := it.Worker
	lu := d.p.laneState(it.Key)
	isNeeds := it.State == model.LaneNeedsYou
	bg := theme.Mix(d.c.bg, d.c.yellow, 0.07)
	border := theme.Mix(d.c.bg, d.c.yellow, 0.24)
	face, roleModel := d.workerRoleModel(w)
	stateTxt := crew.StateSummary(w, now)
	return pad(2, 0, 6, 0, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		var titleW int
		return boxed(gtx, layout.Inset{Top: 10, Bottom: 11, Left: 11, Right: 11}, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			var rows []layout.FlexChild

			// Line 1: face + model badge, full title, state + time.
			rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				dm := clickable(gtx, &lu.btn, func(gtx layout.Context) layout.Dimensions {
					var ps []part
					ps = append(ps, part{w: d.workerAvatar(w, face, 18, bg)})
					ps = append(ps, part{gap: gtx.Dp(8), flex: true, w: func(gtx layout.Context) layout.Dimensions {
						titleW = gtx.Constraints.Max.X
						return label(gtx, d.th, medium(d.th.UIFont), unit.Sp(12.5), d.c.fg, it.Name, 1)
					}})
					if stateTxt != "" {
						ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.UIFont, unit.Sp(11.5), d.th.Readable(d.c.yellow, bg), stateTxt, 1)})
					}
					return rowMid(gtx, ps...)
				})
				d.crewTitleTip(gtx, it, lu, titleW, dm.Size.X, dm.Size.Y, listIdx)
				return dm
			}))

			// Line 2: Role · Model in words + Ticket.
			if roleModel != "" || w.Ticket != "" {
				rows = append(rows, layout.Rigid(pad(4, 0, 0, 26, func(gtx layout.Context) layout.Dimensions {
					var ps []part
					ps = append(ps, part{flex: true, w: d.text(d.th.UIFont, unit.Sp(11), d.th.Readable(d.c.muted, bg), roleModel, 1)})
					if w.Ticket != "" {
						ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.MonoFont, unit.Sp(10.5), d.th.Readable(d.c.quiet, bg), w.Ticket, 1)})
					}
					return rowMid(gtx, ps...)
				})))
			}

			if isNeeds {
				isApproval := w.Activity != nil && w.Activity.State == model.StatePendingApproval
				if isApproval && w.Activity.Command != "" {
					rows = append(rows,
						layout.Rigid(pad(8, 0, 0, 0, d.text(d.th.UIFont, unit.Sp(12), d.th.Readable(d.c.muted, bg), "Approve command:", 1))),
						layout.Rigid(pad(5, 0, 0, 0, d.commandBox(firstLine(w.Activity.Command), bg))),
					)
				} else {
					rows = append(rows, layout.Rigid(pad(8, 0, 0, 0, d.text(d.th.UIFont, unit.Sp(12), d.c.fg, questionText(w), 0))))
				}
				opts := questionOptions(w, d.in.CanAnswer, d.in.CanPress)
				for len(lu.optBtn) < len(opts) {
					lu.optBtn = append(lu.optBtn, widget.Clickable{})
				}
				if len(opts) > 0 {
					rows = append(rows, layout.Rigid(pad(8, 0, 0, 0, d.answerButtons(opts, lu.optBtn))))
				}
				switch {
				case w.FormID != "":
					if len(opts) == 0 {
						rows = append(rows, layout.Rigid(pad(8, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
							return kit.Button(gtx, d.th, &lu.openBtn, kit.Secondary, kit.Small, "Open form")
						})))
					}
				case isApproval:
					if len(opts) == 0 || !d.in.CanAnswer {
						rows = append(rows, layout.Rigid(pad(8, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
							return kit.Button(gtx, d.th, &lu.openBtn, kit.Secondary, kit.Small, "Open tab")
						})))
					}
				default:
					rows = append(rows, layout.Rigid(pad(8, 0, 0, 0, d.sendRow(&lu.ed, &lu.sendBtn, "Or type an answer"))))
				}
			} else {
				// Silent worker: Ask for status + Open tab.
				rows = append(rows, layout.Rigid(pad(8, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
					return rowFit(gtx,
						part{w: func(gtx layout.Context) layout.Dimensions {
							return kit.Button(gtx, d.th, &lu.askStatusBtn, kit.Secondary, kit.Small, "Ask for status")
						}},
						part{gap: gtx.Dp(6), w: func(gtx layout.Context) layout.Dimensions {
							return kit.Button(gtx, d.th, &lu.openBtn, kit.Secondary, kit.Small, "Open tab")
						}},
					)
				})))
			}

			if lu.feedback != "" {
				rows = append(rows, layout.Rigid(d.sendFeedbackLine(lu)))
			}
			if !isNeeds && lu.open {
				rows = append(rows, layout.Rigid(pad(8, 0, 0, 0, d.crewDrawer(it, lu, now))))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
		}, func(sz image.Point) {
			rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(8), bg, border)
		})
	})
}

func (d *drawer) commandBox(cmd string, parentBg color.NRGBA) layout.Widget {
	bg := theme.Mix(d.c.bg, parentBg, 0.45)
	bc := theme.Mix(d.c.bg, d.c.yellow, 0.18)
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return boxed(gtx, layout.Inset{Top: 6, Bottom: 6, Left: 8, Right: 8}, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return label(gtx, d.th, d.th.MonoFont, unit.Sp(11.5), d.c.fg, cmd, 3)
		}, func(sz image.Point) {
			rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), bg, bc)
		})
	}
}

func (d *drawer) triageFlightItem(it crewItem, listIdx int, now time.Time) layout.Widget {
	lu := d.p.laneState(it.Key)
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(d.triageFlightRow(it, lu, listIdx, now)),
		}
		if lu.open {
			children = append(children, layout.Rigid(d.crewDrawer(it, lu, now)))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	}
}

func (d *drawer) triageFlightRow(it crewItem, lu *laneUI, listIdx int, now time.Time) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		rowBg, filled := d.rowStyle(&lu.btn, lu.open)
		var titleW int
		dm := clickable(gtx, &lu.btn, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return boxed(gtx, layout.Inset{Top: 6, Bottom: 7, Left: 4, Right: 4}, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				var rows []layout.FlexChild

				// Line 1: state glyph, title, ticket.
				rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					ps := []part{
						{w: d.stateGlyph(it, rowBg, now)},
						{gap: gtx.Dp(8), flex: true, w: func(gtx layout.Context) layout.Dimensions {
							titleW = gtx.Constraints.Max.X
							return label(gtx, d.th, medium(d.th.UIFont), unit.Sp(12.5), d.c.fg, it.Name, 1)
						}},
					}
					if it.Worker != nil && it.Worker.Ticket != "" {
						ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.MonoFont, unit.Sp(11), d.c.quiet, it.Worker.Ticket, 1)})
					}
					return rowMid(gtx, ps...)
				}))

				// Line 2: face, "Engineer · Opus high", state, timebox bar, diff stats.
				if it.Worker != nil {
					w := it.Worker
					face, roleModel := d.workerRoleModel(w)
					rows = append(rows, layout.Rigid(pad(3, 0, 0, 24, func(gtx layout.Context) layout.Dimensions {
						roleW := gtx.Constraints.Max.X * 45 / 100 // a long role leaves the state room
						ps := []part{
							{w: d.workerAvatar(w, face, 15, rowBg)},
							{gap: gtx.Dp(6), w: func(gtx layout.Context) layout.Dimensions {
								gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, roleW)
								return d.text(d.th.UIFont, unit.Sp(11), d.th.Readable(d.c.muted, rowBg), roleModel, 1)(gtx)
							}},
							{gap: gtx.Dp(8), flex: true, w: d.stateSummaryRow(w, d.stateTextColor(it, rowBg, now), unit.Sp(11.5), now)},
						}
						if w.State == model.LaneWorking && w.Timebox > 0 {
							ps = append(ps, part{gap: gtx.Dp(8), w: d.compactTimeboxBar(w, rowBg, now)})
						}
						if w.Additions > 0 || w.Deletions > 0 {
							ps = append(ps, part{gap: gtx.Dp(8), w: d.diffStats(w.Additions, w.Deletions, rowBg)})
						}
						return rowMid(gtx, ps...)
					})))
				} else if it.Subagent != nil {
					rows = append(rows, layout.Rigid(pad(3, 0, 0, 24, d.subagentMetaRow(it.Subagent, rowBg, now, nil, 14, unit.Sp(11), unit.Sp(11.5), d.th.Readable(d.c.muted, rowBg), true))))
				}

				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
			}, func(sz image.Point) {
				if filled {
					d.fillRowBg(gtx, sz, rowBg, lu.open)
				}
			})
		})
		d.crewTitleTip(gtx, it, lu, titleW, dm.Size.X, dm.Size.Y, listIdx)
		return dm
	}
}

// triageQueuedRow is a row with no tab to open: a queued task, or a worker
// that finished and whose tab closed.
func (d *drawer) triageQueuedRow(it crewItem) layout.Widget {
	w := it.Worker
	face, roleModel := d.workerRoleModel(w)
	stateTxt := crew.StateSummary(w, d.in.Now)
	return pad(5, 4, 5, 4, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				ps := []part{
					{w: d.stateGlyph(it, d.c.bg, d.in.Now)},
					{gap: gtx.Dp(8), flex: true, w: d.text(d.th.UIFont, unit.Sp(12.5), d.c.muted, it.Name, 1)},
				}
				if w != nil && w.Ticket != "" {
					ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.MonoFont, unit.Sp(11), d.c.quiet, w.Ticket, 1)})
				}
				return rowMid(gtx, ps...)
			}),
			layout.Rigid(pad(3, 0, 0, 24, func(gtx layout.Context) layout.Dimensions {
				var ps []part
				if w != nil && (face != nil || w.Provider != "") {
					ps = append(ps, part{w: d.workerAvatar(w, face, 14, d.c.bg)})
				}
				ps = append(ps, part{gap: gapIf(len(ps) > 0, gtx.Dp(6)), flex: true, w: d.text(d.th.UIFont, unit.Sp(11), d.c.quiet, roleModel, 1)})
				if stateTxt != "" {
					ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.UIFont, unit.Sp(11), d.c.quiet, stateTxt, 1)})
				}
				return rowMid(gtx, ps...)
			})),
		)
	})
}

// crewQueuedMax is how many queued tasks Triage shows before it folds the rest.
const crewQueuedMax = 5

// triageQueuedFold is the row under a long queue that shows its other more
// tasks, or folds them again.
func (d *drawer) triageQueuedFold(more int) layout.Widget {
	txt, chev := fmt.Sprintf("Show %d more", more), "chevron-down"
	if d.p.crewQueuedOpen {
		txt, chev = "Show fewer", "chevron-up"
	}
	return func(gtx layout.Context) layout.Dimensions {
		return clickable(gtx, &d.p.crewQueuedBtn, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return boxed(gtx, layout.Inset{Top: 6, Bottom: 6, Left: 26, Right: 4}, func(gtx layout.Context) layout.Dimensions {
				return rowMid(gtx,
					part{flex: true, w: d.text(d.th.UIFont, unit.Sp(12), d.c.muted, txt, 1)},
					part{gap: gtx.Dp(6), w: func(gtx layout.Context) layout.Dimensions {
						return sidebar.Icon(gtx, chev, gtx.Dp(14), d.c.muted)
					}},
				)
			}, func(sz image.Point) {
				if d.p.crewQueuedBtn.Hovered() {
					rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), d.th.Hover, theme.Transparent)
				}
			})
		})
	}
}

func (d *drawer) triageLandedFold(items []crewItem) layout.Widget {
	summary := crew.LandedSummary(items)
	return func(gtx layout.Context) layout.Dimensions {
		return clickable(gtx, &d.p.crewLandedBtn, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			rowBg := d.c.bg
			filled := false
			if d.p.crewLandedBtn.Hovered() {
				rowBg, filled = d.th.Hover, true
			}
			return boxed(gtx, layout.Inset{Top: 6, Bottom: 6, Left: 4, Right: 4}, func(gtx layout.Context) layout.Dimensions {
				chev := "chevron-right"
				if d.p.crewLandedOpen {
					chev = "chevron-down"
				}
				return rowMid(gtx,
					part{w: d.mergedGlyph(rowBg)},
					part{gap: gtx.Dp(8), flex: true, w: d.text(d.th.UIFont, unit.Sp(12), d.c.muted, summary, 1)},
					part{gap: gtx.Dp(6), w: func(gtx layout.Context) layout.Dimensions {
						return sidebar.Icon(gtx, chev, gtx.Dp(14), d.c.muted)
					}},
				)
			}, func(sz image.Point) {
				if filled {
					rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), rowBg, theme.Transparent)
				}
			})
		})
	}
}

func (d *drawer) triageLandedItem(it crewItem, listIdx int, now time.Time) layout.Widget {
	lu := d.p.laneState(it.Key)
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				rowBg, filled := d.rowStyle(&lu.btn, lu.open)
				var titleW int
				dm := clickable(gtx, &lu.btn, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return boxed(gtx, layout.Inset{Top: 5, Bottom: 5, Left: 4, Right: 4}, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						var rows []layout.FlexChild
						rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							ps := []part{
								{w: d.stateGlyph(it, rowBg, now)},
								{gap: gtx.Dp(8), flex: true, w: func(gtx layout.Context) layout.Dimensions {
									titleW = gtx.Constraints.Max.X
									return label(gtx, d.th, d.th.UIFont, unit.Sp(12), d.c.muted, it.Name, 1)
								}},
							}
							if it.Worker != nil && it.Worker.Ticket != "" {
								ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.MonoFont, unit.Sp(10.5), d.c.quiet, it.Worker.Ticket, 1)})
							}
							return rowMid(gtx, ps...)
						}))
						if it.Worker != nil {
							w := it.Worker
							face, roleModel := d.workerRoleModel(w)
							rows = append(rows, layout.Rigid(pad(2, 0, 0, 24, func(gtx layout.Context) layout.Dimensions {
								ps := []part{
									{w: d.workerAvatar(w, face, 14, rowBg)},
									{gap: gtx.Dp(6), flex: true, w: d.text(d.th.UIFont, unit.Sp(11), d.c.quiet, roleModel, 1)},
									{gap: gtx.Dp(8), w: d.text(d.th.UIFont, unit.Sp(11), d.th.Readable(d.c.green, rowBg), crew.StateSummary(w, now), 1)},
								}
								return rowMid(gtx, ps...)
							})))
						} else if it.Subagent != nil {
							rows = append(rows, layout.Rigid(pad(2, 0, 0, 24, d.subagentMetaRow(it.Subagent, rowBg, now, nil, 13, unit.Sp(11), unit.Sp(11), d.c.quiet, false))))
						}
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
					}, func(sz image.Point) {
						if filled {
							d.fillRowBg(gtx, sz, rowBg, lu.open)
						}
					})
				})
				d.crewTitleTip(gtx, it, lu, titleW, dm.Size.X, dm.Size.Y, listIdx)
				return dm
			}),
		}
		if lu.open {
			children = append(children, layout.Rigid(d.crewDrawer(it, lu, now)))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	}
}

// --- List view ("Today" redrawn: stage bar with hover labels + readable legend,
// role+model, state+time+reason, timebox never red on finished, no side stripe) ---

func (d *drawer) crewList() []layout.Widget {
	now := d.in.Now
	var out []layout.Widget
	for _, it := range d.crewItems {
		if it.Worker != nil && (it.Worker.QueuedTask || it.Worker.TabClosed) {
			continue
		}
		listIdx := 1 + len(out)
		out = append(out, d.listCardItem(it, len(out) > 0, listIdx, now))
	}
	if len(out) == 0 {
		return []layout.Widget{pad(2, 4, 8, 4, d.text(d.th.UIFont, unit.Sp(12), d.c.muted, "No active or finished workers. Switch to Triage to see queued work.", 0))}
	}
	out = append(out, d.crewListLegend())
	return out
}

func (d *drawer) listCardItem(it crewItem, topRule bool, listIdx int, now time.Time) layout.Widget {
	lu := d.p.laneState(it.Key)
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(d.listCard(it, lu, topRule, listIdx, now)),
		}
		if lu.open && (it.Worker == nil || !it.Worker.QueuedTask) {
			children = append(children, layout.Rigid(d.crewDrawer(it, lu, now)))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	}
}

func (d *drawer) listCard(it crewItem, lu *laneUI, topRule bool, listIdx int, now time.Time) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		w := it.Worker
		rowBg, filled := d.rowStyle(&lu.btn, lu.open)
		var titleW int
		var stageRect image.Rectangle
		var stageBoxW int

		cardBody := func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return boxed(gtx, layout.Inset{Top: 9, Bottom: 9, Left: 6, Right: 6}, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				var rows []layout.FlexChild

				// Line 1: title + optional repo name (no side stripe).
				titleCol := d.c.fg
				if w != nil && (w.QueuedTask || crew.IsFinished(w, now) || w.State == model.LaneIdle) {
					titleCol = d.c.muted
				}
				rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					ps := []part{
						{flex: true, w: func(gtx layout.Context) layout.Dimensions {
							titleW = gtx.Constraints.Max.X
							return label(gtx, d.th, medium(d.th.UIFont), unit.Sp(12.5), titleCol, it.Name, 1)
						}},
					}
					if w != nil && w.Repo != "" {
						ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.UIFont, unit.Sp(11), d.c.quiet, w.Repo, 1)})
					}
					return rowMid(gtx, ps...)
				}))

				// Line 2: ticket + 6-stage segment bar (hover labels each stage).
				if w != nil {
					rows = append(rows, layout.Rigid(pad(6, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
						var ps []part
						var ticketW int
						if w.Ticket != "" {
							ps = append(ps, part{w: func(gtx layout.Context) layout.Dimensions {
								dm := label(gtx, d.th, d.th.MonoFont, unit.Sp(10.5), d.c.quiet, w.Ticket, 1)
								ticketW = dm.Size.X
								return dm
							}})
						}
						gap := gapIf(w.Ticket != "", gtx.Dp(8))
						ps = append(ps, part{gap: gap, flex: true, w: func(gtx layout.Context) layout.Dimensions {
							barW := gtx.Constraints.Max.X
							stageBoxW = barW
							barH := gtx.Dp(5)
							dm := d.drawStageSegments(gtx, w, rowBg, barW, barH)
							stageRect = image.Rect(gtx.Dp(6)+ticketW+gap, 0, gtx.Dp(6)+ticketW+gap+barW, barH)
							return dm
						}})
						return rowMid(gtx, ps...)
					})))
				}

				// Line 3: status mark, role face + badge, "Engineer · Opus high", state + time + reason.
				if w != nil {
					face, roleModel := d.workerRoleModel(w)
					stateTxt := crew.StateSummary(w, now)
					stateCol := d.stateTextColor(it, rowBg, now)
					longReason := len(stateTxt) > 26 && (w.Idle == fleet.IdleReported || w.State == model.LaneCI)
					shortState := stateTxt
					var quoteLine string
					if longReason && w.Idle == fleet.IdleReported && w.ReportLine != "" {
						shortState = crew.IdleReasonText(fleet.IdleReported, "", crew.WorkerStateDuration(w, now))
						quoteLine = firstLine(w.ReportLine)
					}
					_, tailState := crew.StateSummaryParts(w, now)
					rows = append(rows, layout.Rigid(pad(6, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
						var ps []part
						ps = append(ps, part{w: d.listStatusMark(it, rowBg)})
						ps = append(ps, part{gap: gtx.Dp(6), w: d.workerAvatar(w, face, 16, rowBg)})
						if tailState != "" && quoteLine == "" {
							roleW := gtx.Constraints.Max.X * 45 / 100 // a long role leaves the state room
							ps = append(ps, part{gap: gtx.Dp(6), w: func(gtx layout.Context) layout.Dimensions {
								gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, roleW)
								return d.text(d.th.UIFont, unit.Sp(11.5), d.th.Readable(d.c.muted, rowBg), roleModel, 1)(gtx)
							}})
							ps = append(ps, part{gap: gtx.Dp(8), flex: true, w: d.stateSummaryRow(w, stateCol, unit.Sp(11.5), now)})
						} else {
							ps = append(ps, part{gap: gtx.Dp(6), flex: true, w: d.text(d.th.UIFont, unit.Sp(11.5), d.th.Readable(d.c.muted, rowBg), roleModel, 1)})
							if shortState != "" {
								ps = append(ps, part{gap: gtx.Dp(8), w: d.text(d.th.UIFont, unit.Sp(11.5), stateCol, shortState, 1)})
							}
						}
						return rowMid(gtx, ps...)
					})))
					if quoteLine != "" {
						rows = append(rows, layout.Rigid(pad(3, 0, 0, 20, d.text(d.th.UIFont, unit.Sp(11), d.c.quiet, quoteLine, 1))))
					}

					// Line 4: timebox bar (never red on a finished row).
					if !w.QueuedTask && w.Timebox > 0 {
						rows = append(rows, layout.Rigid(pad(6, 0, 0, 0, d.listTimeboxBar(w, rowBg, now))))
					}
				} else if it.Subagent != nil {
					rows = append(rows, layout.Rigid(pad(6, 0, 0, 0, d.subagentMetaRow(it.Subagent, rowBg, now, d.listStatusMark(it, rowBg), 14, unit.Sp(11.5), unit.Sp(11.5), d.th.Readable(d.c.muted, rowBg), false))))
				}

				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
			}, func(sz image.Point) {
				if topRule {
					paint.FillShape(gtx.Ops, d.c.border, clip.Rect{Max: image.Pt(sz.X, max(1, gtx.Dp(1)))}.Op())
				}
				if filled {
					d.fillRowBg(gtx, sz, rowBg, lu.open)
				}
			})
		}

		// Process stage bar pointer hover events.
		if w != nil {
			for {
				ev, ok := gtx.Event(pointer.Filter{
					Target: &lu.stageTag,
					Kinds:  pointer.Enter | pointer.Move | pointer.Leave | pointer.Cancel,
				})
				if !ok {
					break
				}
				e, ok := ev.(pointer.Event)
				if !ok {
					continue
				}
				switch e.Kind {
				case pointer.Leave, pointer.Cancel:
					lu.stageHover = false
				case pointer.Enter, pointer.Move:
					lu.stageHover = true
					lu.stageX = e.Position.X
				}
			}
		}

		dm := clickable(gtx, &lu.btn, cardBody)

		// Register stage segment hover hitbox with PassOp so clicks toggle the card.
		if w != nil && stageBoxW > 0 {
			sy := gtx.Dp(31) // right over Line 2's segment bar
			sh := gtx.Dp(14)
			gap := gtx.Dp(3)
			off := op.Offset(image.Pt(stageRect.Min.X, sy)).Push(gtx.Ops)
			pass := pointer.PassOp{}.Push(gtx.Ops)
			area := clip.Rect(image.Rect(0, 0, stageBoxW, sh)).Push(gtx.Ops)
			gioevent.Op(gtx.Ops, &lu.stageTag)
			area.Pop()
			pass.Pop()
			off.Pop()
			if lu.stageHover && !d.p.menuOpen {
				if bounds, ok := stageSegmentBounds(stageBoxW, gap); ok {
					if idx := hitStageSegment(stageBoxW, gap, int(math.Round(float64(lu.stageX)))); idx >= 0 {
						tip := crew.StageTooltip(w, idx, now)
						b := bounds[idx]
						d.armCrewTip(gtx, it.Key+":stage:"+strconv.Itoa(idx), tip, crewTrackTipDelay, listIdx, image.Rect(stageRect.Min.X+b[0], sy, stageRect.Min.X+b[1], sy+sh), kit.Above)
						return dm
					}
				}
			}
		}
		d.crewTitleTip(gtx, it, lu, titleW, dm.Size.X, dm.Size.Y, listIdx)
		return dm
	}
}

// stageSegmentBounds computes the [x0, x1] bounds of the six List stage
// segments, shared by painting, hover hit testing, and tooltip anchoring.
func stageSegmentBounds(barW, gap int) ([6][2]int, bool) {
	var bounds [6][2]int
	if barW <= 0 {
		return bounds, false
	}
	segW := max(2, (barW-5*gap)/6)
	for i := range 6 {
		x0 := i * (segW + gap)
		x1 := x0 + segW
		if i == 5 {
			x1 = barW
		}
		bounds[i] = [2]int{x0, x1}
	}
	return bounds, true
}

func hitStageSegment(barW, gap, px int) int {
	bounds, ok := stageSegmentBounds(barW, gap)
	if !ok || px < 0 || px >= barW {
		return -1
	}
	for i, b := range bounds {
		if px >= b[0] && px < b[1] {
			return i
		}
		if i < 5 && px >= b[1] && px < bounds[i+1][0] {
			if px-b[1] < bounds[i+1][0]-px {
				return i
			}
			return i + 1
		}
	}
	return 5
}

func (d *drawer) drawStageSegments(gtx layout.Context, w *Worker, rowBg color.NRGBA, barW, barH int) layout.Dimensions {
	bounds, ok := stageSegmentBounds(barW, gtx.Dp(3))
	if !ok {
		return layout.Dimensions{Size: image.Pt(0, barH)}
	}
	rad := gtx.Dp(2)
	st := crew.WorkerStage(w)
	cur := crew.StageIndex(st)
	idleTrack := theme.Mix(rowBg, d.c.fg, 0.12)
	passedCol := d.c.green
	curCol := d.stageCurrentColor(w)

	for i, b := range bounds {
		col := idleTrack
		switch {
		case st == fleet.StageMerged || i < cur:
			col = passedCol
		case i == cur:
			col = curCol
		}
		paint.FillShape(gtx.Ops, col, clip.UniformRRect(image.Rect(b[0], 0, b[1], barH), rad).Op(gtx.Ops))
	}
	return layout.Dimensions{Size: image.Pt(barW, barH)}
}

func (d *drawer) stageCurrentColor(w *Worker) color.NRGBA {
	if w.State == model.LaneNeedsYou || crew.WorkerSilent(w, d.in.Now) {
		return d.c.yellow
	}
	switch w.State {
	case model.LaneFailed:
		return d.c.red
	case model.LaneWorking, model.LaneCI:
		return d.c.blue
	case model.LanePROpen:
		return d.c.purple
	case model.LaneMerged, model.LaneDone:
		return d.c.green
	default:
		return d.c.muted
	}
}

func (d *drawer) listTimeboxBar(w *Worker, rowBg color.NRGBA, now time.Time) layout.Widget {
	elapsed := crew.WorkerElapsed(w, now)
	finished := w.State == model.LaneMerged || w.State == model.LaneDone
	over := crew.TimeboxOver(w, now) // never true on a finished row
	frac := float64(elapsed) / float64(w.Timebox)
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	fillCol := d.stageCurrentColor(w)
	txtCol := d.c.quiet
	if finished {
		fillCol = theme.Mix(rowBg, d.c.green, 0.70)
	} else if over {
		fillCol = d.c.red
		txtCol = d.th.Readable(d.c.red, rowBg)
	}
	lbl := crew.FormatTimebox(elapsed, w.Timebox)
	return func(gtx layout.Context) layout.Dimensions {
		return rowMid(gtx,
			part{flex: true, w: func(gtx layout.Context) layout.Dimensions {
				bw := gtx.Constraints.Max.X
				bh := max(2, gtx.Dp(3))
				rad := gtx.Dp(2)
				track := theme.Mix(rowBg, d.c.fg, 0.12)
				paint.FillShape(gtx.Ops, track, clip.UniformRRect(image.Rect(0, 0, bw, bh), rad).Op(gtx.Ops))
				fw := int(math.Round(frac * float64(bw)))
				if fw > 0 {
					paint.FillShape(gtx.Ops, fillCol, clip.UniformRRect(image.Rect(0, 0, fw, bh), rad).Op(gtx.Ops))
				}
				return layout.Dimensions{Size: image.Pt(bw, bh)}
			}},
			part{gap: gtx.Dp(8), w: d.text(d.th.MonoFont, unit.Sp(10.5), txtCol, lbl, 1)},
		)
	}
}

func (d *drawer) crewListLegend() layout.Widget {
	type swatch struct {
		label string
		col   color.NRGBA
	}
	swatches := []swatch{
		{"passed / done", d.c.green},
		{"working", d.c.blue},
		{"needs you", d.c.yellow},
		{"failed", d.c.red},
		{"idle", d.c.muted},
	}
	stageLine := "Stages: " + strings.Join(crew.StageLabels[:], " · ")
	return pad(10, 4, 4, 6, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		paint.FillShape(gtx.Ops, d.c.border, clip.Rect{Max: image.Pt(gtx.Constraints.Max.X, max(1, gtx.Dp(1)))}.Op())
		return layout.Inset{Top: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(d.text(d.th.UIFont, unit.Sp(11), d.c.muted, stageLine, 0)),
				layout.Rigid(pad(6, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
					ws := make([]layout.Widget, len(swatches))
					for i, sw := range swatches {
						sw := sw
						ws[i] = func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(5)}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									w, h := gtx.Dp(12), gtx.Dp(5)
									paint.FillShape(gtx.Ops, sw.col, clip.UniformRRect(image.Rect(0, 0, w, h), gtx.Dp(2)).Op(gtx.Ops))
									return layout.Dimensions{Size: image.Pt(w, h)}
								}),
								layout.Rigid(d.text(d.th.UIFont, unit.Sp(11), d.c.muted, sw.label, 1)),
							)
						}
					}
					return wrapRow(gtx, gtx.Dp(12), ws...)
				})),
			)
		})
	})
}

// --- Shared Crew view helpers (faces, badges, glyphs, compact meters) ---

func (d *drawer) rowStyle(btn *widget.Clickable, open bool) (color.NRGBA, bool) {
	switch {
	case btn.Pressed():
		return d.th.Pressed, true
	case btn.Hovered():
		return d.th.Hover, true
	case open:
		return d.th.Surface, true
	default:
		return d.c.bg, false
	}
}

func (d *drawer) fillRowBg(gtx layout.Context, sz image.Point, bg color.NRGBA, open bool) {
	rad := gtx.Dp(6)
	rr := clip.RRect{Rect: image.Rectangle{Max: sz}, NW: rad, NE: rad, SE: rad, SW: rad}
	if open {
		rr.SE, rr.SW = 0, 0
	}
	paint.FillShape(gtx.Ops, bg, rr.Op(gtx.Ops))
}

func (d *drawer) stateSummaryRow(w *Worker, col color.NRGBA, sp unit.Sp, now time.Time) layout.Widget {
	lead, tail := crew.StateSummaryParts(w, now)
	if tail == "" {
		return d.text(d.th.UIFont, sp, col, lead, 1)
	}
	return func(gtx layout.Context) layout.Dimensions {
		return rowMid(gtx,
			part{flex: true, w: d.text(d.th.UIFont, sp, col, lead, 1)},
			part{gap: gtx.Dp(4), w: d.text(d.th.UIFont, sp, col, tail, 1)},
		)
	}
}

func (d *drawer) workerRoleModel(w *Worker) (face *model.AgentFace, text string) {
	if w == nil {
		return nil, ""
	}
	face = sidebar.FaceFor(nil, w.Agent, w.Face)
	role := crew.RoleTitle(w.Agent, face)
	mdl := cmp.Or(chatin.DriverLabel(crew.RosterModelName(w.Model), w.Effort), w.Driver)
	return face, crew.RoleModelText(role, mdl, w.Provider)
}

func (d *drawer) subagentMetaRow(s *flow.Subagent, rowBg color.NRGBA, now time.Time, lead layout.Widget, iconDp unit.Dp, metaSp, statusSp unit.Sp, metaCol color.NRGBA, statusFlex bool) layout.Widget {
	st, stLane, ticking := crew.SubagentStatus(s, now)
	if ticking {
		d.p.tick = true
	}
	stCol := d.subagentStatusColor(stLane, rowBg)
	prov, meta := d.subagentMeta(s)
	return func(gtx layout.Context) layout.Dimensions {
		var ps []part
		if lead != nil {
			ps = append(ps, part{w: lead})
		}
		if prov != "" {
			ps = append(ps, part{gap: gapIf(len(ps) > 0, gtx.Dp(6)), w: d.providerMark(prov, iconDp)})
		}
		ps = append(ps, part{gap: gapIf(len(ps) > 0, gtx.Dp(6)), w: d.subagentTag()})
		if meta != "" {
			ps = append(ps, part{gap: gtx.Dp(6), flex: !statusFlex, w: d.text(d.th.UIFont, metaSp, metaCol, meta, 1)})
		} else if !statusFlex {
			ps = append(ps, part{flex: true, w: spacer1})
		}
		ps = append(ps, part{gap: gtx.Dp(8), flex: statusFlex, w: d.text(d.th.UIFont, statusSp, stCol, st, 1)})
		return rowMid(gtx, ps...)
	}
}

func (d *drawer) subagentMeta(s *flow.Subagent) (model.Provider, string) {
	var prov model.Provider
	if d.in != nil && d.in.Feed != nil {
		prov = d.in.Feed.Provider
	}
	if prov == "" && d.in != nil && d.in.Pane != nil {
		prov = d.in.Pane.Provider
	}
	var mdl string
	if s != nil && s.Model != "" {
		mdl = chatin.DriverLabel(crew.RosterModelName(s.Model), "")
	} else if d.in != nil && d.in.Pane != nil && d.in.Pane.Model != "" {
		mdl = chatin.DriverLabel(crew.RosterModelName(d.in.Pane.Model), d.in.Pane.Effort)
	}
	var typ string
	if s != nil {
		typ = s.Type
	}
	return prov, crew.RoleModelText(typ, mdl, prov)
}

func (d *drawer) subagentStatusColor(st model.LaneState, bg color.NRGBA) color.NRGBA {
	switch st {
	case model.LaneWorking:
		return d.th.Readable(d.c.blue, bg)
	case model.LaneFailed:
		return d.th.Readable(d.c.red, bg)
	case model.LaneDone:
		return d.th.Readable(d.c.green, bg)
	default:
		return d.th.Readable(d.c.muted, bg)
	}
}

func (d *drawer) providerMark(prov model.Provider, dp unit.Dp) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		sz := gtx.Dp(dp)
		return sidebar.AgentMark(gtx, prov, sz, sidebar.AgentColor(prov, d.c.fg))
	}
}

func (d *drawer) workerAvatar(w *Worker, face *model.AgentFace, dp unit.Dp, bg color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		sz := gtx.Dp(dp)
		if face != nil {
			var host string
			if d.in.HostOf != nil && w != nil {
				host = d.in.HostOf(w.ID)
			}
			return sidebar.DrawFace(gtx, d.th, d.in.Faces, host, *face, w.Provider, sz, bg, 1)
		}
		if w != nil && w.Provider != "" {
			return sidebar.AgentMark(gtx, w.Provider, sz, sidebar.AgentColor(w.Provider, d.c.fg))
		}
		return layout.Dimensions{Size: image.Pt(0, sz)}
	}
}

func (d *drawer) diffStats(add, del int, bg color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		var ps []part
		if add > 0 {
			ps = append(ps, part{w: d.text(d.th.MonoFont, unit.Sp(10.5), d.th.Readable(d.c.green, bg), fmt.Sprintf("+%d", add), 1)})
		}
		if del > 0 {
			ps = append(ps, part{gap: gapIf(len(ps) > 0, gtx.Dp(5)), w: d.text(d.th.MonoFont, unit.Sp(10.5), d.th.Readable(d.c.red, bg), fmt.Sprintf("−%d", del), 1)})
		}
		return rowFit(gtx, ps...)
	}
}

func (d *drawer) compactTimeboxBar(w *Worker, rowBg color.NRGBA, now time.Time) layout.Widget {
	elapsed := crew.WorkerElapsed(w, now)
	over := crew.TimeboxOver(w, now)
	const maxRatio = 1.14
	frac := min(float64(elapsed)/float64(w.Timebox), maxRatio) / maxRatio
	if frac < 0 {
		frac = 0
	}
	fillCol := d.c.blue
	if over {
		fillCol = d.c.yellow
	}
	return func(gtx layout.Context) layout.Dimensions {
		bw := gtx.Dp(32)
		bh := max(2, gtx.Dp(3))
		th := gtx.Dp(7)
		rad := gtx.Dp(2)
		y := (th - bh) / 2
		track := theme.Mix(rowBg, d.c.fg, 0.12)
		paint.FillShape(gtx.Ops, track, clip.UniformRRect(image.Rect(0, y, bw, y+bh), rad).Op(gtx.Ops))
		fw := int(math.Round(frac * float64(bw)))
		if fw > 0 {
			paint.FillShape(gtx.Ops, fillCol, clip.UniformRRect(image.Rect(0, y, fw, y+bh), rad).Op(gtx.Ops))
		}
		tickX := int(math.Round(float64(bw) / maxRatio))
		paint.FillShape(gtx.Ops, d.c.muted, clip.Rect(image.Rect(tickX, 0, tickX+max(1, gtx.Dp(1)), th)).Op())
		return layout.Dimensions{Size: image.Pt(bw, th)}
	}
}

func (d *drawer) stateTextColor(it crewItem, bg color.NRGBA, now time.Time) color.NRGBA {
	w := it.Worker
	if w == nil {
		return d.c.muted
	}
	if w.QueuedTask {
		return d.c.quiet
	}
	if w.State == model.LaneNeedsYou || crew.WorkerSilent(w, now) {
		return d.th.Readable(d.c.yellow, bg)
	}
	if crew.TimeboxOver(w, now) {
		return d.th.Readable(d.c.yellow, bg)
	}
	switch w.State {
	case model.LaneFailed:
		return d.th.Readable(d.c.red, bg)
	case model.LaneWorking, model.LaneCI:
		return d.th.Readable(d.c.blue, bg)
	case model.LanePROpen:
		return d.th.Readable(d.c.purple, bg)
	case model.LaneMerged:
		return d.th.Readable(d.c.green, bg)
	case model.LaneDone:
		if w.Idle == fleet.IdleUnpushed || w.Idle == "" {
			return d.th.Readable(d.c.green, bg)
		}
		return d.th.Readable(d.c.muted, bg)
	default:
		return d.th.Readable(d.c.muted, bg)
	}
}

// stateGlyph draws a crisp 16dp state glyph readable without color (no side stripes).
func (d *drawer) stateGlyph(it crewItem, bg color.NRGBA, now time.Time) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		sz := gtx.Dp(16)
		w := it.Worker
		switch {
		case w != nil && w.QueuedTask:
			// Dashed ring.
			r := float32(sz) * 0.34
			cx, cy := float32(sz)/2, float32(sz)/2
			col := d.c.quiet
			for i := range 6 {
				a0 := float64(i) * math.Pi / 3
				a1 := a0 + math.Pi/5
				stroke(gtx, float32(gtx.Dp(1.5)), col,
					f32.Pt(cx+r*float32(math.Cos(a0)), cy+r*float32(math.Sin(a0))),
					f32.Pt(cx+r*float32(math.Cos(a1)), cy+r*float32(math.Sin(a1))),
				)
			}
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		case it.State == model.LaneWorking || it.State == model.LaneCI:
			// Breathing outer ring + crisp inner ring + center dot.
			d.p.live = true
			alpha := float32(0.4)
			if !anim.Reduced() {
				alpha = float32(0.12 + 0.63*(0.5+0.5*math.Sin(d.t*math.Pi)))
			}
			ring(gtx, image.Point{}, sz, float32(gtx.Dp(1)), theme.Mix(bg, d.c.blue, alpha))
			in := gtx.Dp(2)
			ring(gtx, image.Pt(in, in), sz-2*in, float32(gtx.Dp(1.5)), d.c.blue)
			dot := max(3, gtx.Dp(4))
			circle(gtx, image.Pt((sz-dot)/2, (sz-dot)/2), dot, d.c.blue)
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		case it.State == model.LaneFailed:
			// Filled red circle with dark X.
			in := gtx.Dp(1)
			circle(gtx, image.Pt(in, in), sz-2*in, d.c.red)
			s := float32(sz)
			sw := float32(gtx.Dp(1.6))
			stroke(gtx, sw, bg, f32.Pt(s*0.34, s*0.34), f32.Pt(s*0.66, s*0.66))
			stroke(gtx, sw, bg, f32.Pt(s*0.66, s*0.34), f32.Pt(s*0.34, s*0.66))
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		case it.State == model.LaneMerged:
			return d.mergedGlyph(bg)(gtx)

		case it.State == model.LaneDone && (w == nil || w.Idle == ""):
			// Green ring.
			in := gtx.Dp(3)
			ring(gtx, image.Pt(in, in), sz-2*in, float32(gtx.Dp(1.8)), d.c.green)
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		case w != nil && w.Idle == fleet.IdleUnpushed:
			// Green ring + up arrow.
			in := gtx.Dp(2)
			col := d.th.Readable(d.c.green, bg)
			ring(gtx, image.Pt(in, in), sz-2*in, float32(gtx.Dp(1.4)), col)
			s := float32(sz)
			sw := float32(gtx.Dp(1.4))
			stroke(gtx, sw, col, f32.Pt(s*0.5, s*0.68), f32.Pt(s*0.5, s*0.34))
			stroke(gtx, sw, col, f32.Pt(s*0.36, s*0.46), f32.Pt(s*0.5, s*0.32), f32.Pt(s*0.64, s*0.46))
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		case w != nil && w.Idle == fleet.IdleReported:
			// Muted ring + pause bars.
			in := gtx.Dp(2)
			ring(gtx, image.Pt(in, in), sz-2*in, float32(gtx.Dp(1.4)), d.c.muted)
			s := float32(sz)
			sw := float32(gtx.Dp(1.4))
			stroke(gtx, sw, d.c.muted, f32.Pt(s*0.41, s*0.35), f32.Pt(s*0.41, s*0.65))
			stroke(gtx, sw, d.c.muted, f32.Pt(s*0.59, s*0.35), f32.Pt(s*0.59, s*0.65))
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		case w != nil && w.Idle == fleet.IdleShell:
			// Muted ring + chevron >_ mark.
			in := gtx.Dp(2)
			ring(gtx, image.Pt(in, in), sz-2*in, float32(gtx.Dp(1.4)), d.c.muted)
			s := float32(sz)
			sw := float32(gtx.Dp(1.3))
			stroke(gtx, sw, d.c.muted, f32.Pt(s*0.34, s*0.38), f32.Pt(s*0.50, s*0.50), f32.Pt(s*0.34, s*0.62))
			stroke(gtx, sw, d.c.muted, f32.Pt(s*0.54, s*0.62), f32.Pt(s*0.68, s*0.62))
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		case w != nil && (w.Idle == fleet.IdleSilent || crew.WorkerSilent(w, now)):
			// Ring + three dots.
			in := gtx.Dp(2)
			col := d.c.muted
			if crew.WorkerSilent(w, now) {
				col = d.th.Readable(d.c.yellow, bg)
			}
			ring(gtx, image.Pt(in, in), sz-2*in, float32(gtx.Dp(1.4)), col)
			dot := max(2, gtx.Dp(2))
			y := (sz - dot) / 2
			circle(gtx, image.Pt(sz/2-dot*2, y), dot, col)
			circle(gtx, image.Pt((sz-dot)/2, y), dot, col)
			circle(gtx, image.Pt(sz/2+dot, y), dot, col)
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		case it.State == model.LanePROpen:
			in := gtx.Dp(2)
			ring(gtx, image.Pt(in, in), sz-2*in, float32(gtx.Dp(1.5)), d.c.purple)
			dot := max(3, gtx.Dp(4))
			circle(gtx, image.Pt((sz-dot)/2, (sz-dot)/2), dot, d.c.purple)
			return layout.Dimensions{Size: image.Pt(sz, sz)}

		default:
			in := gtx.Dp(2)
			ring(gtx, image.Pt(in, in), sz-2*in, float32(gtx.Dp(1.5)), d.c.muted)
			return layout.Dimensions{Size: image.Pt(sz, sz)}
		}
	}
}

func (d *drawer) mergedGlyph(bg color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		sz := gtx.Dp(16)
		check(gtx, sz, float32(gtx.Dp(1.8)), d.th.Readable(d.c.green, bg))
		return layout.Dimensions{Size: image.Pt(sz, sz)}
	}
}

func (d *drawer) listStatusMark(it crewItem, bg color.NRGBA) layout.Widget {
	if it.State == model.LaneWorking || it.State == model.LaneCI {
		return func(gtx layout.Context) layout.Dimensions {
			d.p.live = true
			slot := gtx.Dp(14)
			sz := gtx.Dp(11)
			sec := float64(gtx.Now.UnixMilli()%3_600_000) / 1000
			if anim.Reduced() {
				sec = 0
			}
			o := op.Offset(image.Pt((slot-sz)/2, (slot-sz)/2)).Push(gtx.Ops)
			spinner(gtx, sz, bg, d.th.Blue, sec)
			o.Pop()
			return layout.Dimensions{Size: image.Pt(slot, slot)}
		}
	}
	return func(gtx layout.Context) layout.Dimensions {
		slot := gtx.Dp(14)
		switch it.State {
		case model.LaneMerged:
			check(gtx, slot, float32(gtx.Dp(1.7)), d.th.Readable(d.c.green, bg))
			return layout.Dimensions{Size: image.Pt(slot, slot)}
		case model.LaneDone:
			sidebar.IconPath(gtx, crewCircleCheck, gtx.Dp(12), d.th.Readable(d.th.StateDone, bg))
			return layout.Dimensions{Size: image.Pt(slot, slot)}
		}
		sz := gtx.Dp(7)
		col := d.itemColor(it)
		if it.Worker != nil && it.Worker.QueuedTask {
			col = d.c.quiet
		}
		circle(gtx, image.Pt((slot-sz)/2, (slot-sz)/2), sz, col)
		return layout.Dimensions{Size: image.Pt(slot, slot)}
	}
}

func (d *drawer) crewTitleTip(gtx layout.Context, it crewItem, lu *laneUI, titleWidth, w, h, listIdx int) {
	if !lu.btn.Hovered() || d.p.menuOpen || it.Name == "" || titleWidth <= 0 {
		return
	}
	mg := gtx
	mg.Constraints = layout.Constraints{Max: image.Pt(1<<20, h)}
	mm := op.Record(gtx.Ops)
	full := label(mg, d.th, medium(d.th.UIFont), unit.Sp(12.5), d.c.fg, it.Name, 1)
	mm.Stop()
	if full.Size.X <= titleWidth {
		return
	}
	d.armCrewTip(gtx, it.Key, it.Name, tipDelay, listIdx, image.Rect(gtx.Dp(6), 0, w, h), kit.AboveStart)
}
