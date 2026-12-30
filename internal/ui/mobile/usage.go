package mobile

import (
	"cmp"
	"context"
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/settings"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// usageView is the Usage tab: a paired machine's plan limits and model
// use, with a tab per machine when there are two or more, as each can run
// its own accounts. It reads them when the tab opens, on a refresh tap and
// when the window changes, never per frame.
type usageView struct {
	list     layout.List
	days     int // the window: 1, 7 or 30; 0 is 7
	pick     [3]widget.Clickable
	machine  string             // the machine tab picked, by id; "" or an unpaired one is the first
	machines []widget.Clickable // the machine tabs, while there are two or more
	refresh  widget.Clickable

	gen     int                   // counts reads; an answer of an older one is dropped
	pending int                   // machines yet to answer
	got     []*phone.MachineUsage // by the fleet's machine order; nil for none
	notes   []string              // by the fleet's machine order: why it has no numbers, "" for none
	sum     phone.UsageSum        // the picked machine's got, summed
	at      time.Time             // when the last read started

	filled bool        // the bars filled once; they show full from then on
	fill   anim.Spring // how far they are, from 0 to 1
}

// usageDays are the windows the segmented pick offers.
var usageDays = [3]struct {
	n    int
	name string
}{{1, "Today"}, {7, "7 days"}, {30, "30 days"}}

// staleAfter is how old a limit's reading gets before the tab says so.
const staleAfter = 15 * time.Minute

func (u *usageView) window() int {
	if u.days == 0 {
		return 7
	}
	return u.days
}

// readUsage asks every online machine that serves it for its usage over
// the window. An offline or older machine gets a note, and none of its
// earlier numbers count.
func (a *App) readUsage() {
	u := &a.usage
	u.gen++
	gen, days := u.gen, u.window()
	u.pending, u.sum, u.at = 0, phone.UsageSum{}, time.Now()
	if a.fleet == nil {
		u.got, u.notes = nil, nil
		return
	}
	u.got, u.notes = make([]*phone.MachineUsage, len(a.fleet.Machines)), make([]string, len(a.fleet.Machines))
	for i, m := range a.fleet.Machines {
		l := a.links[m.ID]
		switch {
		case l == nil || !l.online && l.offline == "":
			u.notes[i] = "Connecting to " + m.Name + "…"
			continue
		case !l.online:
			u.notes[i] = m.Name + " is offline. Its usage shows once it connects."
			continue
		case !l.hello.Usage:
			u.notes[i] = "Update pitwall on " + m.Name + " to see its usage."
			continue
		}
		u.pending++
		var rep remote.UsageReport
		a.do(m.ID, func(ctx context.Context, c *phone.Client) error {
			var err error
			rep, err = c.Usage(ctx, days)
			return err
		}, func(err error) {
			if u.gen != gen {
				return
			}
			u.pending--
			if err != nil {
				u.notes[i] = m.Name + ": " + sentence(err.Error())
				return
			}
			u.got[i] = &phone.MachineUsage{Machine: m.Name, UsageReport: rep}
			a.sumUsage()
		})
	}
}

// usageAt is the picked machine tab's place in the fleet's order.
func (a *App) usageAt() int {
	if a.fleet != nil {
		for i, m := range a.fleet.Machines {
			if m.ID == a.usage.machine {
				return i
			}
		}
	}
	return 0
}

// usageNote is why the picked machine shows no numbers, "" when it has
// them or is still answering.
func (a *App) usageNote() string {
	if i := a.usageAt(); i < len(a.usage.notes) {
		return a.usage.notes[i]
	}
	return ""
}

// sumUsage makes the tab's numbers the picked machine's alone, so one
// machine's account never shows under another's name.
func (a *App) sumUsage() {
	u := &a.usage
	u.sum = phone.UsageSum{}
	if i := a.usageAt(); i < len(u.got) && u.got[i] != nil {
		u.sum = phone.SumUsage([]phone.MachineUsage{*u.got[i]})
	}
}

// resetUsage drops the numbers and the answers on their way, and reads
// again when the tab shows.
func (a *App) resetUsage() {
	a.usage.gen++
	a.usage.pending, a.usage.got, a.usage.sum, a.usage.notes = 0, nil, phone.UsageSum{}, nil
	if a.list.usage {
		a.readUsage()
	}
}

// usageLayout draws the Usage tab.
func (a *App) usageLayout(gtx C) D {
	th, u := a.th, &a.usage
	for i := range u.pick {
		if u.pick[i].Clicked(gtx) && u.window() != usageDays[i].n {
			u.days = usageDays[i].n
			a.readUsage()
		}
	}
	if u.refresh.Clicked(gtx) {
		a.readUsage()
	}
	var ms []phone.Machine
	if a.fleet != nil && len(a.fleet.Machines) > 1 {
		ms = a.fleet.Machines
	}
	if len(u.machines) != len(ms) {
		u.machines = make([]widget.Clickable, len(ms))
	}
	for i := range u.machines {
		if u.machines[i].Clicked(gtx) && a.usageAt() != i {
			u.machine = ms[i].ID
			a.sumUsage()
		}
	}
	gtx = realDp(gtx) // the design's sizes, from here down
	if gtx.Now.IsZero() {
		gtx.Now = time.Now()
	}
	now := gtx.Now
	big := gtx.Metric.PxPerSp > 1.3*gtx.Metric.PxPerDp
	var rows []layout.Widget
	add := func(top, side unit.Dp, w layout.Widget) {
		rows = append(rows, func(gtx C) D {
			return layout.Inset{Top: top, Left: side, Right: side}.Layout(gtx, w)
		})
	}
	line := func() { add(0, 20, func(gtx C) D { return divider(gtx, th.BorderSubtle) }) }
	if len(ms) > 0 {
		names := make([]string, len(ms))
		for i, m := range ms {
			names[i] = m.Name
		}
		add(14, 16, func(gtx C) D { return segmented(gtx, th, u.machines, names, a.usageAt(), 4) })
	}
	limits := usageRows(u.sum.Limits, now)
	alert := usageAlert(limits)
	if alert >= 0 {
		add(12, 16, func(gtx C) D { return limits[alert].alert(gtx, th, now) })
	}
	head := "Limits, most used first"
	if len(limits) < 2 {
		head = "Limits"
	}
	add(18, 20, func(gtx C) D { return usageHead(gtx, th, head) })
	if len(limits) == 0 {
		add(8, 20, func(gtx C) D { return usageText(gtx, th, a.usageEmpty("No limits reported yet.")) })
	} else if !u.filled {
		u.filled = true
		u.fill.Rest(0)
		u.fill.Go(now, 1, anim.Move)
	}
	for i, r := range limits {
		if i > 0 {
			line()
		}
		add(14, 20, func(gtx C) D { return r.layout(gtx, th, now, i == alert, u.fill.Get(gtx)) })
	}

	// The window's pick heads Models, the only section it changes, as
	// limits are live windows.
	add(4, 20, func(gtx C) D {
		if big {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return usageHead(gtx, th, "Models") }),
				layout.Rigid(a.usagePick))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D { return usageHead(gtx, th, "Models") }),
			layout.Rigid(func(gtx C) D {
				gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(204))
				return a.usagePick(gtx)
			}))
	})
	models := usageModels(u.sum.Agents)
	if len(models) == 0 && a.usageNote() == "" {
		add(8, 20, func(gtx C) D { return usageText(gtx, th, a.usageEmpty("No model use in this window.")) })
	}
	for i, m := range models {
		if i > 0 {
			line()
		}
		add(0, 20, func(gtx C) D { return usageLine(gtx, th, modelName(m.Model), m) })
	}
	if len(models) > 1 {
		line()
		add(0, 20, func(gtx C) D { return usageLine(gtx, th, "Total", u.sum.Total) })
	}
	rows = append(rows, func(C) D { return D{Size: image.Pt(0, gtx.Dp(floatClear))} })
	u.list.Axis = layout.Vertical
	return u.list.Layout(gtx, len(rows), func(gtx C, i int) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return rows[i](gtx)
	})
}

// usageEmpty is empty, why the picked machine has no numbers, or what the
// tab says while it still answers.
func (a *App) usageEmpty(empty string) string {
	u, i := &a.usage, a.usageAt()
	switch {
	case a.usageNote() != "":
		return a.usageNote()
	case u.pending > 0 && i < len(u.got) && u.got[i] == nil:
		return "Reading…"
	}
	return empty
}

// usagePick is the Models window's segmented pick.
func (a *App) usagePick(gtx C) D {
	u := &a.usage
	var names []string
	on := 0
	for i, d := range usageDays {
		names = append(names, d.name)
		if u.window() == d.n {
			on = i
		}
	}
	return segmented(gtx, a.th, u.pick[:], names, on, 0)
}

// segmented is a segmented pick of names, one clickable each, with the one
// at on picked. Each takes 44dp to tap: the track goes edge dp past that, or
// 4dp inside it for a compact one, with edge 0.
func segmented(gtx C, th *theme.Theme, clicks []widget.Clickable, names []string, on int, edge unit.Dp) D {
	h, e := gtx.Dp(minTap), gtx.Dp(edge)
	size := image.Pt(gtx.Constraints.Max.X, h+2*e)
	track, thumb, ts := image.Rectangle{Max: size}, 0, unit.Sp(14.5)
	if edge == 0 {
		track, thumb, ts = image.Rect(0, gtx.Dp(4), size.X, h-gtx.Dp(4)), gtx.Dp(7), 13
	}
	paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(track, track.Dy()/2).Op(gtx.Ops))
	defer op.Offset(image.Pt(e, e)).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Exact(image.Pt(size.X-2*e, h))
	var kids []layout.FlexChild
	for i := range clicks {
		kids = append(kids, layout.Flexed(1, func(gtx C) D {
			return clicks[i].Layout(gtx, func(gtx C) D {
				semantic.LabelOp(names[i]).Add(gtx.Ops)
				semantic.SelectedOp(i == on).Add(gtx.Ops)
				pointer.CursorPointer.Add(gtx.Ops)
				return press(gtx, &clicks[i], func(gtx C) D {
					size := gtx.Constraints.Max
					col, f := th.Muted, weight(th.UIFont, font.Medium)
					if i == on {
						face := image.Rect(0, thumb, size.X, size.Y-thumb)
						if edge == 0 {
							face.Min.X, face.Max.X = gtx.Dp(3), size.X-gtx.Dp(3)
						}
						paint.FillShape(gtx.Ops, th.HoverElevated, clip.UniformRRect(face, face.Dy()/2).Op(gtx.Ops))
						col, f = th.Fg, weight(th.UIFont, font.SemiBold)
					}
					return layout.Center.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min = image.Point{}
						return label(gtx, th, f, ts, col, 1, names[i])
					})
				})
			})
		}))
	}
	layout.Flex{}.Layout(gtx, kids...)
	return D{Size: size}
}

// usageRefresh is the header's refresh button, a spinner while machines
// answer.
func (a *App) usageRefresh(gtx C) D {
	th, u := a.th, &a.usage
	if u.pending > 0 {
		gtx.Constraints = layout.Exact(image.Pt(gtx.Dp(roundBtnSize), gtx.Dp(roundBtnSize)))
		return layout.Center.Layout(gtx, func(gtx C) D { return spinner(gtx, 18, th.Blue) })
	}
	return topRoundButton(gtx, th, &u.refresh, "Refresh", icon("rotate-ccw"))
}

// usageHead is a section's title.
func usageHead(gtx C, th *theme.Theme, s string) D {
	return label(gtx, th, weight(th.UIFont, font.Medium), 13, th.Muted, 1, s)
}

func usageText(gtx C, th *theme.Theme, s string) D {
	return layout.Inset{Bottom: 14}.Layout(gtx, func(gtx C) D { return label(gtx, th, th.UIFont, 14, th.Muted, 0, s) })
}

// usageRow is one window of a limit: a row of the Limits list.
type usageRow struct {
	limit flow.Limit
	win   flow.Window // as it is now
	was   flow.Window // as the limit reported it
}

// usageRows are every limit's windows, the fullest first.
func usageRows(ls []phone.LimitReading, now time.Time) []usageRow {
	var out []usageRow
	for _, l := range ls {
		for _, w := range l.Windows {
			out = append(out, usageRow{l.Limit, w.Now(now), w})
		}
	}
	slices.SortStableFunc(out, func(a, b usageRow) int { return cmp.Compare(b.win.Used, a.win.Used) })
	return out
}

// usageAlert is the row to warn about, -1 for none: a used up window, else
// the one that runs out first before its reset, else the fullest over 90%.
func usageAlert(rows []usageRow) int {
	at, first := -1, time.Time{}
	for i, r := range rows { // the fullest first
		if r.win.Used >= 100 {
			return i
		}
		if hit := r.win.Hits(r.limit.Seen); !hit.IsZero() && (first.IsZero() || hit.Before(first)) {
			at, first = i, hit
		}
	}
	if at < 0 && len(rows) > 0 && rows[0].win.Used > 90 {
		return 0
	}
	return at
}

// alertText is what the alert says of r: what happens, then when it resets.
func (r usageRow) alertText(now time.Time) (string, string) {
	name := settings.LimitTitle(r.limit)
	if r.limit.Name != "" && r.limit.Profile == "" {
		name = r.limit.Name // the model's own limit
	}
	// at is a time in a sentence: "at 16:40", or "Thu 16:41" on another day.
	at := func(t time.Time) (string, bool) {
		c := sidebar.Clock(t, now)
		if strings.Contains(c, " ") {
			return c, false
		}
		return "at " + c, true
	}
	resets := "Its reset time is unknown."
	if !r.win.Resets.IsZero() {
		c, _ := at(r.win.Resets)
		resets = "It resets " + c + "."
	}
	hit := r.win.Hits(r.limit.Seen)
	switch {
	case r.win.Used >= 100:
		return name + " is used up", resets
	case hit.IsZero():
		return name + " is at " + pct(r.win.Used), resets
	case !hit.After(now): // the reading is older than the time it had left
		return name + " has probably run out", "At its pace " + sidebar.RelTime(now, r.limit.Seen) + ". " + resets
	}
	c, today := at(hit)
	if today {
		c += " today"
	}
	return name + " runs out " + c, "At this pace. " + resets
}

// alert is the red card over the limits.
func (r usageRow) alert(gtx C, th *theme.Theme, now time.Time) D {
	title, sub := r.alertText(now)
	return box(gtx, theme.Mix(th.Surface, th.Red, 0.13), color.NRGBA{}, 20, layout.UniformInset(14), func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: 1, Right: 12}.Layout(gtx, func(gtx C) D {
					return sidebar.IconPath(gtx, icTriangleAlert, gtx.Dp(20), th.Red)
				})
			}),
			layout.Flexed(1, func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 0, title) }),
					layout.Rigid(layout.Spacer{Height: 2}.Layout),
					layout.Rigid(func(gtx C) D {
						return label(gtx, th, th.UIFont, 13, theme.Mix(th.Muted, th.Red, 0.3), 0, sub)
					}),
				)
			}),
		)
	})
}

const icTriangleAlert = "M21.73 18l-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3ZM12 9v4M12 17h.01"

// usageCalm is a limit's color while it is well under its end.
var usageCalm = color.NRGBA{R: 0x8f, G: 0xb8, B: 0xd8, A: 0xff}

// even is how far into the window now is, from 0 to 1: where its use would
// be if it were even. It is false when the window's start is unknown.
func (r usageRow) even(now time.Time) (float32, bool) {
	if r.win.Minutes <= 0 || r.win.Resets.IsZero() {
		return 0, false
	}
	left := float32(r.win.Resets.Sub(now).Minutes()) / float32(r.win.Minutes)
	return min(max(1-left, 0), 1), true
}

// note is the line under the bar: when the window resets, and what of its
// pace the alert, if this row has it, does not already say.
func (r usageRow) note(now time.Time, alerted bool) string {
	var parts []string
	if r.win.Resets.IsZero() {
		parts = append(parts, settings.WindowNote(r.was, r.limit.Seen, now))
	} else {
		parts = append(parts, "Resets in "+sidebar.Span(r.win.Resets.Sub(now)))
		if hit := r.win.Hits(r.limit.Seen); !alerted && hit.After(now) {
			parts = append(parts, "full around "+sidebar.Clock(hit, now))
		} else if !alerted {
			parts[0] += ", at " + sidebar.Clock(r.win.Resets, now)
		}
	}
	if now.Sub(r.limit.Seen) > staleAfter {
		parts = append(parts, "read "+sidebar.RelTime(now, r.limit.Seen))
	}
	if r.limit.Description != "" {
		parts = append(parts, r.limit.Description)
	}
	return strings.Join(parts, " · ")
}

// layout draws the row, its bar filled to fill of its use.
func (r usageRow) layout(gtx C, th *theme.Theme, now time.Time, alerted bool, fill float32) D {
	col := sidebar.LimitColor(th, r.win.Used, usageCalm)
	return layout.Inset{Bottom: 14}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return usageTop(gtx, th, settings.LimitTitle(r.limit), sidebar.WindowName(r.win.Minutes), func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.SemiBold), 20, col, 1, pct(r.win.Used))
				})
			}),
			layout.Rigid(layout.Spacer{Height: 10}.Layout),
			layout.Rigid(func(gtx C) D {
				w, h := gtx.Constraints.Max.X, gtx.Dp(8)
				bar := func(w int, col color.NRGBA) {
					paint.FillShape(gtx.Ops, col, clip.UniformRRect(image.Rect(0, 0, w, h), h/2).Op(gtx.Ops))
				}
				bar(w, th.SurfaceElevated)
				if fw := int(float32(w) * float32(min(r.win.Used, 100)) / 100 * fill); fw > 0 {
					bar(max(fw, h), col)
				}
				if x, ok := r.even(now); ok {
					tw, out, ring := gtx.Dp(2), gtx.Dp(4), gtx.Dp(2)
					at := int(x * float32(w-tw))
					mark := image.Rect(at, -out, at+tw, h+out)
					paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(mark.Inset(-ring), ring+tw/2).Op(gtx.Ops))
					paint.FillShape(gtx.Ops, th.Fg, clip.UniformRRect(mark, tw/2).Op(gtx.Ops))
				}
				return D{Size: image.Pt(w, h)}
			}),
			layout.Rigid(layout.Spacer{Height: 8}.Layout),
			layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 13, th.Muted, 0, r.note(now, alerted)) }),
		)
	})
}

// usageTop is a row's first line: name with note after it, or under it when
// both do not fit, and end at the right.
func usageTop(gtx C, th *theme.Theme, name, note string, end layout.Widget) D {
	full := gtx.Constraints.Max.X
	rec := func(w layout.Widget) (D, op.CallOp) {
		m := op.Record(gtx.Ops)
		d := w(gtx)
		return d, m.Stop()
	}
	put := func(c op.CallOp, x, y int) {
		defer op.Offset(image.Pt(x, y)).Push(gtx.Ops).Pop()
		c.Add(gtx.Ops)
	}
	gtx.Constraints.Min = image.Point{}
	ed, ec := rec(end)
	gtx.Constraints.Max.X = max(full-ed.Size.X-gtx.Dp(8), 0)
	nd, nc := rec(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.SemiBold), 15, th.Fg, 2, name) })
	td, tc := rec(func(gtx C) D { return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, note) })
	// why not a baseline Flex: it does not grow for a child it moves down.
	up := func(d D) int { return d.Size.Y - d.Baseline }
	base := max(up(ed), up(nd))
	put(ec, full-ed.Size.X, base-up(ed))
	put(nc, 0, base-up(nd))
	h := base - up(nd) + nd.Size.Y
	if x := nd.Size.X + gtx.Dp(8); x+td.Size.X <= gtx.Constraints.Max.X {
		put(tc, x, base-up(td))
	} else {
		put(tc, 0, h)
		h += td.Size.Y
	}
	return D{Size: image.Pt(full, max(h, base-up(ed)+ed.Size.Y))}
}

// usageModels are every agent's models, by cost then tokens.
func usageModels(agents []phone.AgentUse) []phone.UseSum {
	var out []phone.UseSum
	for _, ag := range agents {
		out = append(out, ag.Models...)
	}
	slices.SortStableFunc(out, func(a, b phone.UseSum) int {
		return cmp.Or(cmp.Compare(b.Cost, a.Cost), cmp.Compare(b.Tokens, a.Tokens))
	})
	return out
}

// usageLine is a row of the Models list: a model or the total, its tokens
// and its cost, which is blank where the machine shows no costs.
func usageLine(gtx C, th *theme.Theme, name string, s phone.UseSum) D {
	return layout.Inset{Top: 14, Bottom: 14}.Layout(gtx, func(gtx C) D {
		return usageTop(gtx, th, name, settings.Compact(s.Tokens)+" tokens", func(gtx C) D {
			switch {
			case !s.Priced:
				return label(gtx, th, th.UIFont, 14, th.Muted, 1, "no price")
			case !s.Costed:
				return D{}
			}
			return label(gtx, th, weight(th.UIFont, font.SemiBold), 16, th.Fg, 1, settings.Money(s.Cost))
		})
	})
}

// pct is a window's use as Settings shows it: "42%".
func pct(used float64) string { return strconv.FormatFloat(used, 'f', 0, 64) + "%" }
