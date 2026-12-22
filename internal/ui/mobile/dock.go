package mobile

// The list's Needs you section: the inbox dock on the phone. Every paired
// machine's items, each a card with its answers as buttons, Deny and
// Allow for an approval, a question's options with the recommended one
// starred, else Open. The header folds it to one line; the phone keeps
// that in its settings.

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"log"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// phoneDock is the Needs you section's state.
type phoneDock struct {
	fold widget.Clickable
	btns map[string]*dockButtons
	busy map[string]bool // items whose answer is on its way, by key
	list layout.List
}

const maxDockOptions = 4

type dockButtons struct {
	open, deny, allow widget.Clickable
	options           [maxDockOptions]widget.Clickable
}

// dockRow is one item, with the machine and the tab it is in.
type dockRow struct {
	m  phone.Machine
	t  remote.Tab
	it model.InboxItem
}

// key names the row across frames.
func (r dockRow) key() string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%s", r.m.ID, r.t.ID, r.it.Kind, r.it.PaneID, r.it.Form, requestKey(r.t))
}

// Only the primary pane supplies screen options and approval checks.
func (r dockRow) matches() bool {
	return !r.t.Exited && r.it.PaneID != "" && r.it.PaneID == r.t.Pane && r.it.At == r.t.At
}

// seat reports whether r waits on a pane other than its tab's own, such
// as a council seat's, which the tab's chat does not show.
func (r dockRow) seat() bool {
	return !r.t.Exited && r.it.PaneID != "" && r.it.PaneID != r.t.Pane
}

// seatApproval reports whether Allow and Deny answer r's seat approval:
// the daemon read the seat's prompt (InboxItem.Answer).
func seatApproval(r dockRow) bool {
	return r.seat() && r.it.Kind == model.InboxApproval && r.it.Answer
}

func (r dockRow) desktop() bool {
	return r.it.Kind == model.InboxForm || r.it.Kind.ForYou() && !r.matches() && !seatApproval(r) && dockOptions(r) == nil
}

func (a *App) openRequest(r dockRow) {
	if !r.desktop() {
		a.openChat(phone.NS(r.m.ID, r.t.ID))
		return
	}
	if l := a.links[r.m.ID]; l == nil || !l.online {
		return
	}
	if r.it.PaneID == "" {
		a.list.note = "Answer this request on the desktop."
		a.list.noteUntil = time.Now().Add(6 * time.Second)
		return
	}
	a.do(r.m.ID, func(ctx context.Context, c *phone.Client) error { return c.OpenDesktop(ctx, r.it.PaneID) }, func(err error) {
		a.list.note = "Opened on desktop."
		if err != nil {
			a.list.note = sentence(err.Error())
		}
		a.list.notePane, a.list.noteUntil = "", time.Now().Add(6*time.Second)
	})
}

// dockRows are every paired machine's items, in pairing order, the
// answers before failures.
func (a *App) dockRows() (rows []dockRow) {
	if a.fleet == nil {
		return nil
	}
	var failed []dockRow
	for _, m := range a.fleet.Machines {
		for _, t := range a.fleet.TabsOf(m.ID) {
			group := a.group(m.ID, t)
			if group == cached {
				continue
			}
			for _, it := range phone.TabItems(t) {
				if group == deferred && it.Kind.ForYou() {
					continue
				}
				if it.Tab == "" {
					it.Tab = t.Tab
				}
				if it.Kind.ForYou() {
					rows = append(rows, dockRow{m, t, it})
				} else {
					failed = append(failed, dockRow{m, t, it})
				}
			}
		}
	}
	return append(rows, failed...)
}

// dockOptions are the question's options the phone answers from the
// tab's screen: one choice, not a multi-select or a typed answer. A seat's
// are the answers its screen offers (proto.Press), such as agy's Trust
// and Don't trust.
func dockOptions(r dockRow) []agent.QuestionOption {
	if r.seat() && (r.it.Kind == model.InboxQuestion || r.it.Kind == model.InboxPlan) && len(r.it.Answers) <= maxDockOptions {
		var out []agent.QuestionOption
		for _, l := range r.it.Answers {
			out = append(out, agent.QuestionOption{Label: l})
		}
		return out
	}
	if q := r.t.Question; r.matches() && r.it.Kind == model.InboxQuestion && q != nil && !q.Multi && len(q.Options) > 0 && len(q.Options) <= maxDockOptions {
		return q.Options
	}
	return nil
}

// dockAnswer sends option i of r's question, or Allow or Deny with i -1
// or -2, as the chat's cards and the list's rows do.
func (a *App) dockAnswer(r dockRow, i int) {
	seat := dockOptions(r) != nil && r.seat() || seatApproval(r)
	if l := a.links[r.m.ID]; l == nil || !l.online || !r.matches() && !seat {
		return
	}
	_, current, ok := a.fleet.Tab(phone.NS(r.m.ID, r.t.ID))
	if !ok || requestKey(current) != requestKey(r.t) {
		return
	}
	if i >= 0 {
		if i >= len(dockOptions(r)) {
			return
		}
	} else if i != -2 && i != -1 {
		return
	} else if !seatApproval(r) && (r.it.Kind != model.InboxApproval || !r.t.Answer || r.t.State != string(model.StatePendingApproval) || i == -1 && r.t.AllowBlocked != "") {
		return
	}
	d := &a.dock
	if d.busy == nil {
		d.busy = map[string]bool{}
	}
	key := r.key()
	if d.busy[key] {
		return
	}
	d.busy[key], a.list.note = true, ""
	call := func(ctx context.Context, c *phone.Client) error { return c.Answer(ctx, r.it.PaneID, r.it.At, i == -1) }
	if i >= 0 && r.seat() {
		label := r.it.Answers[i]
		call = func(ctx context.Context, c *phone.Client) error { return c.Press(ctx, r.it.PaneID, r.it.At, label) }
	} else if i >= 0 {
		q := r.t.Question
		call = func(ctx context.Context, c *phone.Client) error { return c.Question(ctx, r.it.PaneID, q.ID, i, "") }
	}
	a.do(r.m.ID, call, func(err error) {
		delete(d.busy, key)
		if err != nil {
			a.requestFailed(r.m.ID, r.t, err)
		}
	})
}

// saveDockFold keeps the section folded or open in the phone's settings.
func (a *App) saveDockFold(folded bool) {
	s := a.updates.settings
	s.DockFolded = folded
	a.updates.settings = s
	if err := savePhoneSettings(a.dir, s); err != nil {
		log.Printf("mobile: inbox fold: %v", err)
	}
}

// inbox is the Needs you section at the top of the list: nothing while
// nothing waits, one line while folded.
func (a *App) inbox(gtx C) D {
	th, l, d := a.th, &a.list, &a.dock
	rows := a.dockRows()
	if len(rows) == 0 && l.note == "" {
		return D{}
	}
	for d.fold.Clicked(gtx) {
		a.saveDockFold(!a.updates.settings.DockFolded)
	}
	open := !a.updates.settings.DockFolded && len(rows) > 0
	fillMax(gtx, th.Sidebar) // ponytail: fills the rest too; the tree paints over it
	var ws []layout.Widget
	if l.note != "" {
		ws = append(ws, func(gtx C) D {
			return layout.Inset{Left: pad, Right: pad, Top: 6}.Layout(gtx, func(gtx C) D {
				return small(gtx, th, th.Readable(th.Red, th.Sidebar), l.note)
			})
		})
	}
	ws = append(ws, func(gtx C) D { return a.inboxHead(gtx, rows, open) })
	if open {
		maxH := gtx.Constraints.Max.Y * 45 / 100
		ws = append(ws, func(gtx C) D {
			gtx.Constraints.Max.Y = maxH
			d.list.Axis = layout.Vertical
			dims := d.list.Layout(gtx, len(rows), func(gtx C, i int) D {
				return layout.Inset{Left: pad, Right: pad, Bottom: 8}.Layout(gtx, func(gtx C) D { return a.inboxCard(gtx, rows[i]) })
			})
			if d.list.Position.BeforeEnd {
				fh := min(gtx.Dp(18), dims.Size.Y)
				clear := th.Sidebar
				clear.A = 0
				cl := clip.Rect{Min: image.Pt(0, dims.Size.Y-fh), Max: dims.Size}.Push(gtx.Ops)
				paint.LinearGradientOp{
					Stop1:  layout.FPt(image.Pt(0, dims.Size.Y-fh)),
					Stop2:  layout.FPt(image.Pt(0, dims.Size.Y)),
					Color1: clear,
					Color2: th.Sidebar,
				}.Add(gtx.Ops)
				paint.PaintOp{}.Add(gtx.Ops)
				cl.Pop()
			}
			return dims
		})
	}
	ws = append(ws, func(gtx C) D {
		return layout.Inset{Top: 2}.Layout(gtx, func(gtx C) D { return divider(gtx, th.Border) })
	})
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rigids(ws)...)
}

// inboxHead is the section's header: Needs you and its counts, with a
// chevron that folds it; Inbox when only a note shows.
func (a *App) inboxHead(gtx C, rows []dockRow, open bool) D {
	th, d := a.th, &a.dock
	title, counts := "Inbox", ""
	failures := 0
	for _, r := range rows {
		if !r.it.Kind.ForYou() {
			failures++
		}
	}
	if len(rows) > failures {
		title = "Needs you"
		counts = fmt.Sprint(a.needsYouCount())
		if failures > 0 {
			counts += fmt.Sprintf(" · %d blocked", failures)
		}
	} else if failures > 0 {
		title, counts = "Blocked", fmt.Sprint(failures)
	}
	h := gtx.Dp(rowH)
	draw := func(gtx C) D {
		size := image.Pt(gtx.Constraints.Max.X, h)
		if d.fold.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.Rect{Max: size}.Op())
		}
		gtx.Constraints = layout.Exact(size)
		layout.Inset{Left: pad, Right: pad}.Layout(gtx, func(gtx C) D {
			return layout.W.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								return label(gtx, th, weight(th.UIFont, font.SemiBold), th.Sp(theme.Body), th.Fg, 1, title)
							}),
							layout.Flexed(1, func(gtx C) D {
								return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
									return label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, 1, counts)
								})
							}),
						)
					}),
					layout.Rigid(func(gtx C) D {
						if len(rows) == 0 {
							return D{}
						}
						n := gtx.Dp(14)
						name := "chevron-down"
						if open {
							name = "chevron-up"
						}
						sidebar.Icon(gtx, name, n, th.Muted)
						return D{Size: image.Pt(n, n)}
					}),
				)
			})
		})
		return D{Size: size}
	}
	if len(rows) == 0 {
		return draw(gtx)
	}
	return d.fold.Layout(gtx, draw)
}

// inboxCard is one item: its dot, tab and machine, what it wants, and
// its buttons.
func (a *App) inboxCard(gtx C, r dockRow) D {
	th, d := a.th, &a.dock
	dot := th.Yellow
	if !r.it.Kind.ForYou() {
		dot = th.Red
	}
	where := ""
	if a.many() {
		where = r.m.Name
	}
	key := r.key()
	if d.btns == nil {
		d.btns = make(map[string]*dockButtons)
	}
	b := d.btns[key]
	if b == nil {
		b = new(dockButtons)
		d.btns[key] = b
	}
	live := !d.busy[key]
	if lk := a.links[r.m.ID]; lk == nil || !lk.online {
		live = false
	}
	openTab := func() { a.openRequest(r) }
	var buttons []layout.Widget
	gap8 := func(gtx C) D { return D{Size: image.Pt(gtx.Dp(8), gtx.Dp(8))} }
	wide := func(c *widget.Clickable, primary bool, s string, star bool) layout.Widget {
		return func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			bg, fg := th.SurfaceElevated, th.Fg
			if primary {
				bg, fg = th.Primary, th.OnPrimary
			}
			dims := pillButton(gtx, th, c, bg, fg, s, false, live)
			if star {
				n := gtx.Dp(14)
				defer op.Offset(image.Pt(dims.Size.X-gtx.Dp(14)-n, (dims.Size.Y-n)/2)).Push(gtx.Ops).Pop()
				sidebar.Icon(gtx, "star", n, th.Yellow)
			}
			return dims
		}
	}
	switch opts := dockOptions(r); {
	case r.it.Kind == model.InboxApproval && r.matches() && r.t.Answer && r.t.State == string(model.StatePendingApproval) || seatApproval(r):
		deny, allow := &b.deny, &b.allow
		if deny.Clicked(gtx) && live {
			a.dockAnswer(r, -2)
		}
		if allow.Clicked(gtx) && live {
			if r.t.AllowBlocked != "" && !seatApproval(r) {
				openTab()
			} else {
				a.dockAnswer(r, -1)
			}
		}
		buttons = append(buttons, func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Flexed(1, wide(deny, false, "Deny", false)),
				layout.Rigid(gap8),
				layout.Flexed(1, wide(allow, true, "Allow", false)))
		})
	case len(opts) > 0:
		for i, o := range opts {
			c := &b.options[i]
			if c.Clicked(gtx) {
				a.dockAnswer(r, i)
			}
			name, star := model.Recommended(o.Label)
			if len(buttons) > 0 {
				buttons = append(buttons, gap8)
			}
			buttons = append(buttons, wide(c, false, name, star))
		}
	default:
		c := &b.open
		if c.Clicked(gtx) {
			openTab()
		}
		name := "Open"
		if r.it.Kind == model.InboxQuestion || r.it.Kind == model.InboxPlan {
			name = "Answer in chat"
		}
		if r.desktop() {
			name = "Open on desktop"
		}
		buttons = append(buttons, wide(c, false, name, false))
	}
	return box(gtx, th.SurfaceSecondary, color.NRGBA{}, cardRadius, layout.Inset{Left: 16, Right: 16, Top: 14, Bottom: 14}, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		ws := []layout.Widget{
			func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						s := gtx.Dp(8)
						paint.FillShape(gtx.Ops, dot, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
						return D{Size: image.Pt(s+gtx.Dp(10), s)}
					}),
					layout.Rigid(func(gtx C) D {
						d := a.drawAgentRepoIcon(gtx, r.m.ID, r.t, gtx.Dp(20))
						if d.Size.X == 0 {
							return D{}
						}
						return D{Size: image.Pt(d.Size.X+gtx.Dp(8), d.Size.Y)}
					}),
					layout.Flexed(1, func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.SemiBold), 16, th.Fg, 1, r.it.Tab)
					}),
					layout.Rigid(func(gtx C) D {
						if where == "" {
							return D{}
						}
						return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
							gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(120))
							return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, where)
						})
					}))
			},
			gap(theme.SpaceXS),
			func(gtx C) D { return label(gtx, th, th.UIFont, 14.5, th.Fg, 2, r.it.Text) },
			gap(theme.SpaceM),
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rigids(append(ws, buttons...))...)
	})
}
