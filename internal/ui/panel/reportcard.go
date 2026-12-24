package panel

import (
	"image"
	"image/color"
	"strconv"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// reportRows adds, from Reports[*next] on, the worker reports that came
// before content item i, or all that are left when i is past the end.
// Reports with nothing between them share a card.
func (t *Transcript) reportRows(s *session.Snapshot, next *int, i int) {
	for ; *next < len(t.Reports); *next++ {
		if i < len(s.Content) {
			if at := itemTime(&s.Content[i]); at.IsZero() || t.Reports[*next].At.After(at) {
				return
			}
		}
		if n := len(t.rows); n > 0 && len(t.rows[n-1].reps) > 0 {
			t.rows[n-1].reps = t.Reports[*next-len(t.rows[n-1].reps) : *next+1]
			continue
		}
		t.rows = append(t.rows, trow{reps: t.Reports[*next : *next+1]})
	}
}

// reportsKey changes when a card comes in.
func (t *Transcript) reportsKey() string {
	n := len(t.Reports)
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n) + "/" + t.Reports[n-1].Key() + "/" + string(t.Reports[n-1].Status) // a held turn's card is replaced
}

// reportColor is a status's color: Done green, In progress blue, Blocked red.
func reportColor(th *theme.Theme, s model.ReportStatus) color.NRGBA {
	switch s {
	case model.ReportDone:
		return th.Green
	case model.ReportBlocked:
		return th.Red
	}
	return th.Blue
}

// reportCard draws worker report r as wide as the column: a status dot,
// the worker's name, its pull request and the time, then the status and
// a line or two of the report. A click opens the worker's tab, or, once
// that tab is gone, the report in place.
func (d *cdraw) reportCard(gtx layout.Context, r *model.Report) layout.Dimensions {
	th := d.th
	c, open := d.reportClick(gtx, r)
	w := gtx.Constraints.Max.X
	px, py := gtx.Dp(theme.SpaceM), gtx.Dp(theme.SpaceS+theme.Space2XS)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(max(0, w-2*px), gtx.Constraints.Max.Y)}
	small, body := th.Sp(theme.Small), th.Sp(theme.Body)
	col := reportColor(th, r.Status)
	head := func(gtx layout.Context) layout.Dimensions {
		return row(gtx,
			part{w: func(gtx layout.Context) layout.Dimensions { return d.reportDot(gtx, col) }},
			part{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, semibold(th.UIFont), body, th.Fg, r.Name, 1)
			}, flex: true, gap: gtx.Dp(theme.SpaceS)},
			part{w: func(gtx layout.Context) layout.Dimensions { return d.reportTag(gtx, r) }, gap: gtx.Dp(theme.SpaceS)},
			part{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, small, th.Muted, r.At.Local().Format("15:04"), 1)
			}, gap: gtx.Dp(theme.SpaceS)},
		)
	}
	status := func(gtx layout.Context) layout.Dimensions {
		return row(gtx,
			part{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, semibold(th.UIFont), body, col, r.Status.Label(), 1)
			}},
			part{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, body, th.Fg, r.Line, 2)
			}, flex: true, gap: gtx.Dp(theme.SpaceS)},
		)
	}
	ws := []layout.Widget{head, status}
	if open {
		ws = append(ws, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, body, th.Fg, r.Body, 24)
			})
		})
	}
	call, cd := measure(g, func(gtx layout.Context) layout.Dimensions {
		return vstack(gtx, gtx.Dp(theme.SpaceXS), ws...)
	})
	size := image.Pt(w, cd.Size.Y+2*py)
	return clickable(gtx, c, func(gtx layout.Context) layout.Dimensions {
		fill := th.Surface
		switch {
		case c.Pressed():
			fill = th.Pressed
		case c.Hovered():
			fill = th.Hover
		}
		rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(10), fill, th.BorderSubtle)
		at(gtx, image.Pt(px, py), func(gtx layout.Context) layout.Dimensions { call.Add(gtx.Ops); return cd })
		return layout.Dimensions{Size: size}
	})
}

// reportClick is report r's click, handled, and whether r is open in
// place: a click opens the worker's tab or, once that tab is gone, r.
func (d *cdraw) reportClick(gtx layout.Context, r *model.Report) (*widget.Clickable, bool) {
	t, key := d.t, "report:"+r.Key()
	c := t.click(key)
	for c.Clicked(gtx) {
		if t.OpenReport == nil || !t.OpenReport(*r) {
			t.open[key] = !t.open[key]
		}
	}
	return c, t.open[key] && r.Body != ""
}

// reportDot is a status dot, centered on a line of body text.
func (d *cdraw) reportDot(gtx layout.Context, col color.NRGBA) layout.Dimensions {
	dot := gtx.Dp(7)
	lh := gtx.Sp(d.th.Sp(theme.Body)) * 5 / 4
	circle(gtx, image.Pt(0, (lh-dot)/2), dot, col)
	return layout.Dimensions{Size: image.Pt(dot, lh)}
}

// reportNamesMin is the card width from which a group's names get a
// column of their own, beside what each worker did.
const reportNamesMin = unit.Dp(520)

// reportGroup draws reports rs in one card: how many ended how, then a row
// for each worker with its name, what it did, its pull request and the
// time. A row that is not Done says so in words. A click on a row does what
// a click on a card does.
func (d *cdraw) reportGroup(gtx layout.Context, rs []model.Report) layout.Dimensions {
	th := d.th
	w := gtx.Constraints.Max.X
	px, py := gtx.Dp(theme.SpaceM), gtx.Dp(theme.SpaceS)
	small, body := th.Sp(theme.Small), th.Sp(theme.Body)
	bold := semibold(th.UIFont)
	names := 0 // the name column's width, 0 to put the name above the text
	if w >= gtx.Dp(reportNamesMin) {
		for i := range rs {
			m := op.Record(gtx.Ops)
			names = max(names, label(gtx, th, bold, body, th.Fg, rs[i].Name, 1).Size.X)
			m.Stop()
		}
		names = min(names, w/4)
	}
	name := func(r *model.Report) part {
		return part{w: func(gtx layout.Context) layout.Dimensions {
			if names > 0 {
				gtx.Constraints.Max.X = names
			}
			dims := label(gtx, th, bold, body, th.Fg, r.Name, 1)
			dims.Size.X = max(dims.Size.X, names)
			return dims
		}, flex: names == 0, gap: gtx.Dp(theme.SpaceS)}
	}
	line := func(r *model.Report) part {
		return part{w: func(gtx layout.Context) layout.Dimensions {
			text := part{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, body, th.Fg, r.Line, 2)
			}, flex: true}
			if r.Status == model.ReportDone {
				return row(gtx, text)
			}
			text.gap = gtx.Dp(theme.SpaceS)
			return row(gtx, part{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, bold, body, th.Readable(reportColor(th, r.Status), th.Surface), r.Status.Label(), 1)
			}}, text)
		}, flex: true, gap: gtx.Dp(theme.SpaceM)}
	}
	ws := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		statuses, counts := model.ReportTally(rs)
		var parts []part
		for i, s := range statuses {
			gap := gtx.Dp(theme.SpaceM)
			if i == 0 {
				gap = 0
			}
			parts = append(parts, part{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, bold, small, th.Readable(reportColor(th, s), th.Surface), strconv.Itoa(counts[i])+" "+s.Label(), 1)
			}, gap: gap})
		}
		return layout.Inset{Bottom: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return row(gtx, parts...) })
	}}
	for i := range rs {
		r := &rs[i]
		c, open := d.reportClick(gtx, r)
		ws = append(ws, func(gtx layout.Context) layout.Dimensions {
			g := gtx
			g.Constraints.Max.X = max(0, w-2*px)
			call, cd := measure(g, func(gtx layout.Context) layout.Dimensions {
				head := []part{{w: func(gtx layout.Context) layout.Dimensions { return d.reportDot(gtx, reportColor(th, r.Status)) }}, name(r)}
				if names > 0 {
					head = append(head, line(r))
				}
				head = append(head,
					part{w: func(gtx layout.Context) layout.Dimensions { return d.reportTag(gtx, r) }, gap: gtx.Dp(theme.SpaceS)},
					part{w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, th.UIFont, small, th.Muted, r.At.Local().Format("15:04"), 1)
					}, gap: gtx.Dp(theme.SpaceS)})
				rows := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return row(gtx, head...) }}
				if names == 0 {
					rows = append(rows, func(gtx layout.Context) layout.Dimensions {
						p := line(r)
						p.gap = gtx.Dp(7 + theme.SpaceS) // under the name
						return row(gtx, p)
					})
				}
				if open {
					rows = append(rows, func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: theme.SpaceXS, Left: 7 + theme.SpaceS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, th.UIFont, body, th.Muted, r.Body, 24)
						})
					})
				}
				return vstack(gtx, gtx.Dp(theme.Space2XS), rows...)
			})
			// The hover reaches past the text, inside the card's edge.
			in, vy := px-gtx.Dp(theme.SpaceXS), gtx.Dp(theme.SpaceXS)
			size := image.Pt(w-2*in, cd.Size.Y+2*vy)
			return at(gtx, image.Pt(in-px, 0), func(gtx layout.Context) layout.Dimensions {
				return clickable(gtx, c, func(gtx layout.Context) layout.Dimensions {
					switch {
					case c.Pressed():
						rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(6), th.Pressed, color.NRGBA{})
					case c.Hovered():
						rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(6), th.Hover, color.NRGBA{})
					}
					at(gtx, image.Pt(px-in, vy), func(gtx layout.Context) layout.Dimensions { call.Add(gtx.Ops); return cd })
					return layout.Dimensions{Size: size}
				})
			})
		})
	}
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(max(0, w-2*px), gtx.Constraints.Max.Y)}
	call, cd := measure(g, func(gtx layout.Context) layout.Dimensions { return vstack(gtx, 0, ws...) })
	size := image.Pt(w, cd.Size.Y+2*py)
	rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(10), th.Surface, th.BorderSubtle)
	at(gtx, image.Pt(px, py), func(gtx layout.Context) layout.Dimensions { call.Add(gtx.Ops); return cd })
	return layout.Dimensions{Size: size}
}

// reportTag is the card's pull request pill, "PR #566"; none without one.
func (d *cdraw) reportTag(gtx layout.Context, r *model.Report) layout.Dimensions {
	if r.PR == 0 {
		return layout.Dimensions{}
	}
	th := d.th
	px := gtx.Dp(theme.SpaceS - theme.Space2XS)
	call, ld := measure(gtx, func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, "PR #"+strconv.Itoa(r.PR), 1)
	})
	size := image.Pt(ld.Size.X+2*px, ld.Size.Y)
	kit.Border(gtx, image.Rectangle{Max: size}, size.Y/2, gtx.Dp(1), th.BorderSubtle)
	at(gtx, image.Pt(px, 0), func(gtx layout.Context) layout.Dimensions { call.Add(gtx.Ops); return ld })
	return layout.Dimensions{Size: size}
}
