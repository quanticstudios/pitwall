package mobile

import (
	"context"
	"image"
	"image/color"
	"math"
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

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// pillClear is the room the chat header takes at the top of the screen:
// 44dp round buttons plus top and bottom padding.
const pillClear unit.Dp = 64

// headerStateKind classifies what the chat header's round state button draws.
type headerStateKind uint8

const (
	headerStateIdle headerStateKind = iota
	headerStateWorking
	headerStateNeedsYou
	headerStateDone
	headerStateError
	headerStateOffline
)

// headerState maps a tab's live status to the header's state indicator.
func headerState(t remote.Tab, open, online bool) headerStateKind {
	switch {
	case !open:
		return headerStateIdle
	case !online:
		return headerStateOffline
	case t.Exited || t.State == "error":
		return headerStateError
	case groupOf(t) == needsYou || asks(t):
		return headerStateNeedsYou
	case t.State == "working" || phone.Busy(t):
		return headerStateWorking
	case t.State == "completed" || t.State == "done":
		return headerStateDone
	}
	return headerStateIdle
}

// chatSubtitle returns the "<machine> · <agent>" line under the chat title.
func chatSubtitle(env chatEnv) string {
	if !env.Open {
		return "Closed"
	}
	parts := make([]string, 0, 2)
	if h := strings.TrimSpace(env.Host); h != "" {
		parts = append(parts, h)
	}
	if env.Tab.Exited && env.Tab.Label != "" {
		parts = append(parts, env.Tab.Label)
	} else if a := agentName(env.Tab.Agent); a != "" {
		parts = append(parts, a)
	}
	return strings.Join(parts, " · ")
}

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
	case t.State == "":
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

// titleBar is the chat's top bar on the page background: a round back
// button, the title over "<machine> · <agent>", a round state button, and
// a round more button that opens the tab's menu.
func (c *chatView) titleBar(gtx C, th *theme.Theme, env chatEnv) D {
	t := env.Tab
	name := t.Tab
	if !env.Open {
		name = "Tab"
	}
	sub := chatSubtitle(env)
	r, cl := tabActions(env)
	menu := r || cl || screenAction(env) || c.hasCrew(env)
	return layout.Inset{Left: 14, Right: 14, Top: 8, Bottom: 10}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return chatRoundButton(gtx, th, &c.backBtn, true, "Back", func(gtx C) D {
					return sidebar.IconPath(gtx, icArrowLeft, gtx.Dp(20), th.Fg)
				})
			}),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Flexed(1, func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.SemiBold), 17, th.Fg, 1, name)
					}),
					layout.Rigid(func(gtx C) D {
						if sub == "" {
							return D{}
						}
						return layout.Inset{Top: 2}.Layout(gtx, func(gtx C) D {
							return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, sub)
						})
					}),
				)
			}),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Rigid(func(gtx C) D { return c.stateButton(gtx, th, env) }),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Rigid(func(gtx C) D {
				return chatRoundButton(gtx, th, &c.menu.more, menu, "More options", func(gtx C) D {
					return moreDots(gtx, th.Fg)
				})
			}),
		)
	})
}

// chatRoundButton is a 44dp round SurfaceSecondary button centered around w.
func chatRoundButton(gtx C, th *theme.Theme, b *widget.Clickable, live bool, a11y string, w layout.Widget) D {
	draw := func(gtx C) D {
		if a11y != "" {
			semantic.LabelOp(a11y).Add(gtx.Ops)
		}
		s := gtx.Dp(44)
		fill := th.SurfaceSecondary
		if live && b.Pressed() {
			fill = theme.Mix(fill, th.Fg, 0.1)
		}
		paint.FillShape(gtx.Ops, fill, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(s, s)}
		d := w(g)
		call := m.Stop()
		o := op.Offset(image.Pt((s-d.Size.X)/2, (s-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return D{Size: image.Pt(s, s)}
	}
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.4).Pop()
		return draw(gtx)
	}
	return b.Layout(gtx, draw)
}

// stateButton draws the 44dp round state indicator in the chat header:
// a blue ring while working, a yellow dot when the agent needs you, and
// a green check when done.
func (c *chatView) stateButton(gtx C, th *theme.Theme, env chatEnv) D {
	word, _ := pillState(th, env.Tab, env.Open)
	if env.Open && !env.Online {
		word = "Offline"
	}
	if word == "" {
		word = "Status"
	}
	st := headerState(env.Tab, env.Open, env.Online)
	return chatRoundButton(gtx, th, &c.stateBtn, true, word, func(gtx C) D {
		switch st {
		case headerStateWorking:
			return workingRing(gtx, th, env.Online)
		case headerStateNeedsYou:
			return circle(gtx, th.Yellow, 12)
		case headerStateDone:
			return glyph(gtx, icCheck, 20, th.Green)
		case headerStateError:
			return circle(gtx, th.Red, 12)
		case headerStateOffline:
			return glyph(gtx, icWifiOff, 18, th.Muted)
		default:
			return circle(gtx, th.Muted, 10)
		}
	})
}

// workingRing draws the 22dp blue progress ring: a low-alpha full track
// with a bright blue top arc that rotates while online.
func workingRing(gtx C, th *theme.Theme, online bool) D {
	s := gtx.Dp(22)
	sw := max(float32(1.5), float32(gtx.Dp(2.5)))
	c := float32(s) / 2
	r := c - sw/2
	if online && !anim.Reduced() {
		a := float32(gtx.Now.UnixMilli()%1000) / 1000 * 2 * math.Pi
		defer op.Affine(f32.AffineId().Rotate(f32.Pt(c, c), a)).Push(gtx.Ops).Pop()
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
	}
	var track clip.Path
	track.Begin(gtx.Ops)
	track.MoveTo(f32.Pt(c, c-r))
	track.Arc(f32.Pt(0, r), f32.Pt(0, r), 2*math.Pi)
	paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceSecondary, th.Blue, 0.25), clip.Stroke{Path: track.End(), Width: sw}.Op())

	d := r * float32(math.Sqrt2/2)
	var arc clip.Path
	arc.Begin(gtx.Ops)
	arc.MoveTo(f32.Pt(c-d, c-d))
	arc.Arc(f32.Pt(d, d), f32.Pt(d, d), math.Pi/2)
	paint.FillShape(gtx.Ops, th.Blue, clip.Stroke{Path: arc.End(), Width: sw}.Op())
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
