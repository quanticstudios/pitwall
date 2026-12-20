package mobile

import (
	"context"
	"image"
	"image/color"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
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
	rows     map[string]*widget.Clickable // the models, by provider and model
	open     map[string]bool              // the models showing their machines

	gen     int                   // counts reads; an answer of an older one is dropped
	pending int                   // machines yet to answer
	got     []*phone.MachineUsage // by the fleet's machine order; nil for none
	notes   []string              // by the fleet's machine order: why it has no numbers, "" for none
	sum     phone.UsageSum        // the picked machine's got, summed
	at      time.Time             // when the last read started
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

func (u *usageView) row(key string) *widget.Clickable {
	if u.rows == nil {
		u.rows, u.open = map[string]*widget.Clickable{}, map[string]bool{}
	}
	c := u.rows[key]
	if c == nil {
		c = new(widget.Clickable)
		u.rows[key] = c
	}
	return c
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
	fillMax(gtx, th.Sidebar)
	now := gtx.Now
	if now.IsZero() {
		now = time.Now()
	}
	var rows []layout.Widget
	pad := func(w layout.Widget) layout.Widget {
		return func(gtx C) D {
			return layout.Inset{Left: theme.SpaceL, Right: theme.SpaceL}.Layout(gtx, w)
		}
	}
	gap := func(h unit.Dp) layout.Widget { return layout.Spacer{Height: h}.Layout }
	if len(ms) > 0 {
		names := make([]string, len(ms))
		for i, m := range ms {
			names[i] = m.Name
		}
		rows = append(rows, gap(theme.SpaceS), pad(func(gtx C) D { return segmented(gtx, th, u.machines, names, a.usageAt()) }))
	}
	// The refresh button heads the tab; the pick heads Models, the only
	// section it changes, as limits are live windows.
	rows = append(rows, gap(theme.SpaceS), pad(func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.SemiBold), th.Sp(theme.Small), th.Muted, 1, "Limits")
			}),
			layout.Rigid(a.usageRefresh),
		)
	}), gap(theme.SpaceS))
	if len(u.sum.Limits) == 0 {
		rows = append(rows, pad(func(gtx C) D { return small(gtx, th, th.Muted, a.usageEmpty("No limits reported yet.")) }))
	}
	for _, l := range u.sum.Limits {
		rows = append(rows, pad(func(gtx C) D { return usageLimit(gtx, th, l, now) }), gap(theme.SpaceS))
	}

	rows = append(rows, gap(theme.SpaceM), pad(func(gtx C) D { return usageHead(gtx, th, "Models") }),
		pad(a.usagePick), gap(theme.SpaceS))
	if len(u.sum.Agents) == 0 && a.usageNote() == "" {
		rows = append(rows, pad(func(gtx C) D { return small(gtx, th, th.Muted, a.usageEmpty("No model use in this window.")) }))
	}
	for _, ag := range u.sum.Agents {
		rows = append(rows, pad(func(gtx C) D {
			return usageLine(gtx, th, nil, ag.Total.Provider, settings.AgentName(ag.Total.Provider), ag.Total, true, false)
		}))
		for _, m := range ag.Models {
			key := string(m.Provider) + "/" + m.Model
			c := u.row(key)
			if c.Clicked(gtx) {
				u.open[key] = !u.open[key]
			}
			rows = append(rows, pad(func(gtx C) D {
				return usageLine(gtx, th, c, "", modelName(m.Model), m, false, u.open[key])
			}))
			if u.open[key] {
				for _, mu := range m.Machines {
					part := phone.UseSum{Priced: mu.Priced, Costed: mu.Costed, Cost: mu.Cost, Tokens: mu.Tokens}
					rows = append(rows, pad(func(gtx C) D {
						return layout.Inset{Left: 30}.Layout(gtx, func(gtx C) D { return usageLine(gtx, th, nil, "", mu.Machine, part, false, false) })
					}))
				}
			}
		}
		rows = append(rows, gap(theme.SpaceS))
	}
	if len(u.sum.Agents) > 1 {
		rows = append(rows, pad(func(gtx C) D { return divider(gtx, th.Border) }),
			pad(func(gtx C) D { return usageLine(gtx, th, nil, "", "Total", u.sum.Total, true, false) }))
	}
	rows = append(rows, gap(theme.SpaceL))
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
	return segmented(gtx, a.th, u.pick[:], names, on)
}

// segmented is a segmented pick of names, one clickable each, with the
// one at on picked.
func segmented(gtx C, th *theme.Theme, clicks []widget.Clickable, names []string, on int) D {
	h := gtx.Dp(touch)
	return box(gtx, th.SurfaceSecondary, th.BorderSubtle, theme.RadiusControl, layout.UniformInset(2), func(gtx C) D {
		var kids []layout.FlexChild
		for i := range clicks {
			on := i == on
			kids = append(kids, layout.Flexed(1, func(gtx C) D {
				return clicks[i].Layout(gtx, func(gtx C) D {
					semantic.LabelOp(names[i]).Add(gtx.Ops)
					pointer.CursorPointer.Add(gtx.Ops)
					size := image.Pt(gtx.Constraints.Max.X, h-gtx.Dp(4))
					col, f := th.Muted, weight(th.UIFont, font.Medium)
					if on {
						paint.FillShape(gtx.Ops, th.Bg, clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(theme.RadiusControl)-2).Op(gtx.Ops))
						col, f = th.Fg, weight(th.UIFont, font.SemiBold)
					}
					g := gtx
					g.Constraints = layout.Exact(size)
					layout.Center.Layout(g, func(gtx C) D {
						gtx.Constraints.Min = image.Point{}
						return label(gtx, th, f, th.Sp(theme.Small), col, 1, names[i])
					})
					return D{Size: size}
				})
			}))
		}
		return layout.Flex{}.Layout(gtx, kids...)
	})
}

// usageRefresh is the refresh button, a spinner while machines answer.
func (a *App) usageRefresh(gtx C) D {
	th, u := a.th, &a.usage
	if u.pending > 0 {
		side := gtx.Dp(touch)
		return layout.Center.Layout(gtx, func(gtx C) D {
			gtx.Constraints = layout.Exact(image.Pt(side, side))
			return layout.Center.Layout(gtx, func(gtx C) D { return spinner(gtx, 12, th.Readable(th.Blue, th.Sidebar)) })
		})
	}
	semantic.LabelOp("Refresh").Add(gtx.Ops)
	return iconButton(gtx, th, &u.refresh, func(gtx C, col color.NRGBA, size int) { sidebar.Icon(gtx, "rotate-ccw", size, col) })
}

// usageHead is a section's title.
func usageHead(gtx C, th *theme.Theme, s string) D {
	return layout.Inset{Bottom: theme.SpaceS}.Layout(gtx, func(gtx C) D {
		return label(gtx, th, weight(th.UIFont, font.SemiBold), th.Sp(theme.Small), th.Muted, 1, s)
	})
}

// usageLimit is one limit's card: its name, the machines that report it
// and how old the reading is when stale, then each window's bar.
func usageLimit(gtx C, th *theme.Theme, l phone.LimitReading, now time.Time) D {
	sub := strings.Join(l.Machines, ", ")
	if age := now.Sub(l.Seen); age > staleAfter {
		sub += " · as of " + settings.Ago(age)
	}
	if l.Description != "" {
		sub = l.Description + " · " + sub
	}
	return box(gtx, th.Surface, th.BorderSubtle, theme.RadiusControl, layout.UniformInset(12), func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		kids := []layout.FlexChild{
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.SemiBold), th.Sp(theme.Body), th.Fg, 1, settings.LimitTitle(l.Limit))
			}),
			layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, 2, sub) }),
		}
		for _, w := range l.Windows {
			kids = append(kids, layout.Rigid(layout.Spacer{Height: 10}.Layout),
				layout.Rigid(func(gtx C) D { return usageWindow(gtx, th, l.Limit, w, now) }))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
	})
}

// usageWindow is a window as Settings, Usage draws it: its name and use, a
// bar, then when it resets.
func usageWindow(gtx C, th *theme.Theme, l flow.Limit, w flow.Window, now time.Time) D {
	cur := w.Now(now)
	name := sidebar.WindowName(w.Minutes)
	name = strings.ToUpper(name[:1]) + name[1:] + " window"
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
				layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Fg, 1, name) }),
				layout.Rigid(func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), th.Sp(theme.Small), sidebar.LimitColor(th, cur.Used, th.Fg), 1, pct(cur.Used))
				}),
			)
		}),
		layout.Rigid(layout.Spacer{Height: 4}.Layout),
		layout.Rigid(func(gtx C) D {
			bw, bh := gtx.Constraints.Max.X, gtx.Dp(6)
			paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceSecondary, th.Fg, 0.1), clip.UniformRRect(image.Rect(0, 0, bw, bh), bh/2).Op(gtx.Ops))
			if fw := int(float64(bw) * min(cur.Used, 100) / 100); fw > 0 {
				col := sidebar.LimitColor(th, cur.Used, sidebar.AgentColor(l.Provider, th.Fg))
				paint.FillShape(gtx.Ops, col, clip.UniformRRect(image.Rect(0, 0, max(fw, bh), bh), bh/2).Op(gtx.Ops))
			}
			return D{Size: image.Pt(bw, bh)}
		}),
		layout.Rigid(layout.Spacer{Height: 4}.Layout),
		layout.Rigid(func(gtx C) D {
			return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Muted, 0, settings.WindowNote(w, l.Seen, now))
		}),
	)
}

// usageLine is a row of the Models list: an agent's total with its mark,
// a model that taps open to its machines, a machine's part, or the grand
// total. Its cost reads Unpriced for a model without a price, and is
// blank where no machine shows costs.
func usageLine(gtx C, th *theme.Theme, c *widget.Clickable, mark model.Provider, name string, s phone.UseSum, bold, open bool) D {
	draw := func(gtx C) D {
		h := gtx.Dp(28)
		if c != nil {
			h = gtx.Dp(touch)
		}
		size := image.Pt(gtx.Constraints.Max.X, h)
		if c != nil && c.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.Rect{Max: size}.Op())
		}
		f, col := th.UIFont, th.Fg
		if bold {
			f = weight(f, font.SemiBold)
		}
		if c == nil && !bold {
			col = th.Muted // a machine's part
		}
		cost := settings.Money(s.Cost)
		costCol := col
		switch {
		case !s.Priced:
			cost, costCol = "Unpriced", th.Muted
		case !s.Costed:
			cost = ""
		}
		g := gtx
		g.Constraints = layout.Exact(size)
		layout.W.Layout(g, func(gtx C) D {
			gtx.Constraints.Min.Y = 0 // else the name grows to the row and draws at its top
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					switch {
					case mark != "":
						is := gtx.Dp(14)
						sidebar.AgentMark(gtx, mark, is, th.Fg)
						return D{Size: image.Pt(is+gtx.Dp(8), is)}
					case c != nil:
						is := gtx.Dp(12)
						icon := "chevron-right"
						if open {
							icon = "chevron-down"
						}
						sidebar.Icon(gtx, icon, is, th.Muted)
						return D{Size: image.Pt(is+gtx.Dp(6), is)}
					}
					return D{}
				}),
				layout.Flexed(1, func(gtx C) D { return label(gtx, th, f, th.Sp(theme.Body), col, 1, name) }),
				layout.Rigid(func(gtx C) D { return cell(gtx, th, f, costCol, 76, cost) }),
				layout.Rigid(func(gtx C) D { return cell(gtx, th, f, col, 56, settings.Compact(s.Tokens)) }),
			)
		})
		return D{Size: size}
	}
	if c == nil {
		return draw(gtx)
	}
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(name).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		return draw(gtx)
	})
}

// cell is s right-aligned in w dp.
func cell(gtx C, th *theme.Theme, f font.Font, col color.NRGBA, w unit.Dp, s string) D {
	gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(w), gtx.Dp(w)
	gtx.Constraints.Min.Y = 0
	return widget.Label{MaxLines: 1, Alignment: text.End}.Layout(gtx, th.Shaper, f, th.Sp(theme.Body), s, colorOp(gtx, col))
}

// pct is a window's use as Settings shows it: "42%".
func pct(used float64) string { return strconv.FormatFloat(used, 'f', 0, 64) + "%" }
