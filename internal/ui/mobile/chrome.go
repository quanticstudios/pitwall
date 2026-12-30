package mobile

import (
	"context"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// pillClear is the room the chat header takes at the top of the screen:
// 44dp round buttons with room above and below.
const pillClear unit.Dp = 64

// pillState is the tab's state word and its color: Needs you in amber
// while the tab waits on the user, else the sidebar's label.
func pillState(th *theme.Theme, t remote.Tab, open bool) (string, color.NRGBA) {
	switch {
	case !open:
		return "Closed", th.Muted
	case t.Exited:
		return t.Label, th.Muted // why: StateColor's green would read "Exited 1" as a success
	case groupOf(t) == needsYou:
		return "Needs you", th.Yellow
	case t.State == "" || t.Seen:
		return "", th.Muted
	}
	s := model.AgentState(t.State)
	text := t.Label
	if text == "" {
		text = model.PillLabel(model.Activity{State: s})
	}
	return text, sidebar.StateColor(th, s)
}

// icArrowLeft is Lucide's arrow-left path for the round back button.
const icArrowLeft = "M19 12H5M11 6l-6 6 6 6"

// doneFor is how long the header says Done after a turn ends here, before
// it says what the tab list does.
const doneFor = 1500 * time.Millisecond

// statusMark is what the header's status line draws before its words.
type statusMark uint8

const (
	markNone statusMark = iota
	markWorking
	markDone
)

// chatStatus is the header's status line: the tab's state in its color, or
// its agent's name when it has none to say, then its machine.
func chatStatus(th *theme.Theme, env chatEnv) (word string, col color.NRGBA, host string, mark statusMark) {
	t := env.Tab
	word, col = pillState(th, t, env.Open)
	if !env.Open {
		return word, col, "", markNone
	}
	host = strings.TrimSpace(env.Host)
	switch {
	case !env.Online:
		word, col = "Offline", th.Muted
	case t.Exited:
	case groupOf(t) == needsYou || asks(t):
		word, col = "Needs you", th.Yellow
	case t.State == "error":
		col = th.Readable(th.Red, th.Bg)
	case t.State == "working" || phone.Busy(t):
		word, col, mark = "Working", th.Muted, markWorking
	case finished(t) && !t.Seen:
		word, col, mark = "Done", th.Muted, markDone
	}
	if word == "" {
		word, col = agentName(t.Agent), th.Muted
	}
	return word, col, host, mark
}

// finished reports whether t's last turn ended well.
func finished(t remote.Tab) bool {
	return !t.Exited && (t.State == "completed" || t.State == "done") && !asks(t)
}

// turnAge is how long the running turn takes, as "3m", from its prompt; ""
// in its first minute and while its prompt is not in the transcript.
func (c *chatView) turnAge(now time.Time) string {
	if slices.ContainsFunc(c.data.Pending, onItsWay) {
		return ""
	}
	for _, e := range slices.Backward(c.data.Entries) {
		if e.Kind == flow.EntryUser {
			if s := age(e.At*int64(time.Millisecond), now); s != "now" {
				return s
			}
			return ""
		}
	}
	return ""
}

// headState is the header's status line across frames.
type headState struct {
	mark   statusMark
	fin    anim.Spring // the ring, 0, closing into the check, 1
	doneAt time.Time   // a turn ended while its chat was open
	word   string      // what the line says, and since when
	at     time.Time
}

// headStatus is the line under the title. A turn that ends closes its
// ring into a check, says Done for doneFor, then what the tab list says.
func (c *chatView) headStatus(gtx C, th *theme.Theme, env chatEnv) D {
	h := &c.head
	word, col, host, mark := chatStatus(th, env)
	if h.mark == markWorking && mark != markWorking && env.Open && env.Online && finished(env.Tab) {
		h.doneAt = gtx.Now
		h.fin.Rest(0)
		h.fin.Go(gtx.Now, 1, anim.Move)
	}
	switch end := h.doneAt.Add(doneFor); {
	case mark == markWorking:
		h.fin.Rest(0)
	case !h.doneAt.IsZero() && env.Open && env.Online && finished(env.Tab) && gtx.Now.Before(end):
		word, col, mark = "Done", th.Muted, markDone
		gtx.Execute(op.InvalidateCmd{At: end})
	case h.fin.To() != 1:
		h.fin.Rest(1)
	}
	h.mark = mark
	if h.word != word {
		if h.word != "" {
			h.at = gtx.Now
		}
		h.word = word
	}
	if mark == markWorking {
		if s := c.turnAge(env.now()); s != "" {
			word += " " + s
		}
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Minute)}) // why: the ring asks for no frames under reduced motion
	}
	if host != "" && word != "" {
		host = " · " + host
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			if mark == markNone {
				return D{}
			}
			return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D { return ringCheck(gtx, th, h.fin.Get(gtx)) })
		}),
		layout.Flexed(1, func(gtx C) D {
			gtx.Constraints.Min.X = 0
			if o := anim.At(gtx, h.at, fadeFor); o < 1 {
				defer paint.PushOpacity(gtx.Ops, o).Pop()
			}
			return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 13, col, 1, word) }),
				layout.Rigid(func(gtx C) D {
					if host == "" {
						return D{}
					}
					return label(gtx, th, th.UIFont, 13, th.Muted, 1, host)
				}),
			)
		}),
	)
}

// titleBar is the chat's top bar on the page background: a back button, the
// title over its status line, and a more button that opens the tab's menu.
func (c *chatView) titleBar(gtx C, th *theme.Theme, env chatEnv) D {
	name := env.Tab.Tab
	if !env.Open {
		name = "Tab"
	}
	menu := c.hasMenu(env)
	return layout.Inset{Left: 10, Right: 10, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.Y = gtx.Dp(pillClear - 8)
		return midFlex(gtx,
			layout.Rigid(func(gtx C) D {
				return chatRoundButton(gtx, th, &c.backBtn, true, "Back", func(gtx C) D {
					return sidebar.IconPath(gtx, icArrowLeft, gtx.Dp(21), th.Fg)
				})
			}),
			layout.Rigid(layout.Spacer{Width: 10}.Layout),
			layout.Flexed(1, func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.SemiBold), 17, th.Fg, 1, name)
					}),
					layout.Rigid(layout.Spacer{Height: 2}.Layout),
					layout.Rigid(func(gtx C) D { return c.headStatus(gtx, th, env) }),
				)
			}),
			layout.Rigid(layout.Spacer{Width: 6}.Layout),
			layout.Rigid(func(gtx C) D {
				return chatRoundButton(gtx, th, &c.menu.more, menu, "More options", func(gtx C) D {
					return moreDots(gtx, th.Fg)
				})
			}),
		)
	})
}

// chatRoundButton is a 44dp round button around w, filled while pressed.
func chatRoundButton(gtx C, th *theme.Theme, b *widget.Clickable, live bool, a11y string, w layout.Widget) D {
	draw := func(gtx C) D {
		s := gtx.Dp(44)
		if live && b.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
		}
		gtx.Constraints = layout.Exact(image.Pt(s, s))
		return layout.Center.Layout(gtx, func(gtx C) D { return w(gtx) })
	}
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.4).Pop()
		semantic.LabelOp(a11y).Add(gtx.Ops)
		return draw(gtx)
	}
	return b.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(a11y).Add(gtx.Ops)
		return press(gtx, b, draw)
	})
}

// ringCheck is the 14dp mark of a turn: at 0 the turning blue ring of one
// that runs, at 1 the green check of one that ended. Between them the ring
// closes as it fades and the check draws itself.
func ringCheck(gtx C, th *theme.Theme, x float32) D {
	s := gtx.Dp(14)
	k := float32(s) / 14
	mid := f32.Pt(7*k, 7*k)
	if ring := 1 - min(max(2*x, 0), 1); ring > 0 {
		a := float32(0)
		if !anim.Reduced() {
			a = float32(gtx.Now.UnixMilli()%1000) / 1000 * 2 * math.Pi
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
		}
		o := paint.PushOpacity(gtx.Ops, ring)
		t := op.Affine(f32.AffineId().Rotate(mid, a)).Push(gtx.Ops)
		var arc clip.Path
		arc.Begin(gtx.Ops)
		arc.MoveTo(mid.Sub(f32.Pt(0, 5.6*k)))
		arc.Arc(f32.Pt(0, 5.6*k), f32.Pt(0, 5.6*k), (1-0.4*ring)*2*math.Pi)
		paint.FillShape(gtx.Ops, th.Blue, clip.Stroke{Path: arc.End(), Width: 2 * k}.Op())
		t.Pop()
		o.Pop()
	}
	if drawn := min(1.4*x-0.4, 1); drawn > 0 {
		from, knee, end := f32.Pt(2.3*k, 7.3*k), f32.Pt(5.5*k, 10.5*k), f32.Pt(11.7*k, 4.1*k)
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(from)
		const short = 1.0 / 3 // the first stroke's share of the length
		if drawn < short {
			p.LineTo(from.Add(knee.Sub(from).Mul(drawn / short)))
		} else {
			p.LineTo(knee)
			p.LineTo(knee.Add(end.Sub(knee).Mul((drawn - short) / (1 - short))))
		}
		paint.FillShape(gtx.Ops, th.Green, clip.Stroke{Path: p.End(), Width: 2.1 * k}.Op())
	}
	return D{Size: image.Pt(s, s)}
}

// moreDots draws the three vertical dots of the header's More button.
func moreDots(gtx C, col color.NRGBA) D {
	s := gtx.Dp(20)
	dot := max(2, gtx.Dp(3.2))
	cx := (s - dot) / 2
	for _, y := range []int{gtx.Dp(3), (s - dot) / 2, s - gtx.Dp(3) - dot} {
		paint.FillShape(gtx.Ops, col, clip.Ellipse(image.Rect(cx, y, cx+dot, y+dot)).Op(gtx.Ops))
	}
	return D{Size: image.Pt(s, s)}
}

// screenAction reports whether the tab's menu offers the Screen view: a
// terminal tab on a machine that serves it.
func screenAction(env chatEnv) bool { return env.Open && !env.Tab.Chat && env.CanScreen }

// statusLine is the composer's top row while the agent works, its spinner
// row as the terminal shows it, or why the queue waits; "" for none.
func (c *chatView) statusLine(env chatEnv) (text string, working bool) {
	if !env.Open {
		return "", false
	}
	if w, busy := c.data.Working(env.Tab); busy {
		return w, true
	}
	if env.Tab.QueueHold != "" && len(env.Tab.Queue) > 0 {
		return "Waiting: " + env.Tab.QueueHold, false
	}
	return "", false
}

// afterLine is the line over the queue's rows while they wait only for
// the running turn: what the daemon says the turn runs, its elapsed time
// counted here (session.QueueTurn.Line); "" for none.
func afterLine(env chatEnv) string {
	t := env.Tab
	if !env.Open || t.QueueTurn == nil || t.QueueHold != "" || len(t.Queue) == 0 {
		return ""
	}
	return t.QueueTurn.Line(env.now())
}

// statusRow draws statusLine's text with a spinner, or a clock while the
// queue waits, over a line. While offline, the spinner pauses.
func statusRow(gtx C, th *theme.Theme, text string, working, online bool) D {
	return withRule(gtx, th, func(gtx C) D {
		return layout.Inset{Left: 16, Right: 12}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.Y = gtx.Dp(36)
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					if working && online {
						return spinner(gtx, 14, th.Readable(th.Blue, th.SurfaceSecondary))
					}
					if working {
						return glyph(gtx, icLoader, 14, th.Muted)
					}
					return glyph(gtx, icClock, 14, th.Muted)
				}),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Flexed(1, func(gtx C) D {
					gtx.Constraints.Min.X = 0
					return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, text)
				}),
			)
		})
	})
}

// withRule draws w with a 1px line under it, the box's divider.
func withRule(gtx C, th *theme.Theme, w layout.Widget) D {
	d := w(gtx)
	paint.FillShape(gtx.Ops, th.BorderSubtle, clip.Rect{Min: image.Pt(0, d.Size.Y-1), Max: d.Size}.Op())
	return d
}

// queueRows are the tab's queued messages in the box, oldest first, each
// with Move up and Remove on 48dp buttons.
func (c *chatView) queueRows(gtx C, th *theme.Theme, env chatEnv) D {
	k, q := &c.cmp, env.Tab.Queue
	for i, r := range q {
		if i > 0 && k.item("qup "+r.ID).Clicked(gtx) {
			c.queueDo(env, r.ID, "move", i-1)
		}
		if k.item("qx " + r.ID).Clicked(gtx) {
			c.queueDo(env, r.ID, "remove", 0)
		}
	}
	rows := make([]layout.FlexChild, len(q))
	for i, r := range q {
		rows[i] = layout.Rigid(func(gtx C) D {
			return withRule(gtx, th, func(gtx C) D {
				return layout.Inset{Left: 16, Right: 2}.Layout(gtx, func(gtx C) D {
					gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(48))
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D {
							if r.Error != "" {
								return layout.Inset{Right: 8}.Layout(gtx, func(gtx C) D { return glyph(gtx, icAlert, 15, th.Readable(th.Red, th.SurfaceSecondary)) })
							}
							return D{}
						}),
						layout.Flexed(1, func(gtx C) D {
							gtx.Constraints.Min.X = gtx.Constraints.Max.X // why: the buttons line up across rows
							return label(gtx, th, th.UIFont, 14.5, th.Fg, 1, strings.Join(strings.Fields(r.Text), " "))
						}),
						layout.Rigid(func(gtx C) D {
							if i == 0 {
								return D{Size: image.Pt(gtx.Dp(48), 0)} // why: Remove stays in one column
							}
							return roundButton(gtx, th, k.item("qup "+r.ID), "chevron-up", 18, th.Muted)
						}),
						layout.Rigid(func(gtx C) D { return roundButton(gtx, th, k.item("qx "+r.ID), "x", 18, th.Muted) }),
					)
				})
			})
		})
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

// queueDo runs a queue action on the computer; the next tab list shows it.
func (c *chatView) queueDo(env chatEnv, id, action string, index int) {
	if env.Do == nil {
		return
	}
	pane, tp := c.pane, env.Tab.Pane
	env.Do(func(ctx context.Context, api chatAPI) error { return api.Queue(ctx, tp, id, action, index) }, func(err error) {
		if c.pane == pane && err != nil {
			c.cmp.note = sentence(err.Error())
		}
	})
}

// composerHint is the one quiet line under the box: a failed pick, the
// offline note, or how the box takes keys.
func composerHint(note string, online, slash bool) string {
	switch {
	case !online:
		return "Sends when the connection is back"
	case note != "":
		return note
	case slash:
		return "Enter adds a line · / for commands"
	}
	return "Enter adds a line"
}
