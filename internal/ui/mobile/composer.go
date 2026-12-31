package mobile

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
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
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// composer is the chat's message box: a field that grows to six lines,
// and a toolbar with the model, effort and mode chips the tab's agent
// offers and the send button.
type composer struct {
	ed                              widget.Editor
	draft                           chatin.Draft
	attachment                      *attachment
	plusBtn                         widget.Clickable
	attach, pasteImage, removeImage widget.Clickable
	loadingImage                    bool
	inserts                         int       // keyboard pictures still being read
	pasteText                       bool      // Paste found text: read it into the field
	longPress                       time.Time // the field press that opened Paste
	field, send                     widget.Clickable
	modelChip, effChip, modeChip    widget.Clickable
	scrim                           widget.Clickable
	menuList                        layout.List
	sheet                           sheet       // the model and effort picker
	effortPill                      anim.Spring // where the effort bar's pill is, in efforts
	items                           map[string]*widget.Clickable
	sending                         bool // a send is on its way
	stopping                        bool // a Stop is on its way
	openScreen                      widget.Clickable
	notSent                         string       // why the last message did not go in
	menu                            string       // "model", "effort", "mode", "attach" or "paste" while its menu is open
	picks                           []*pick      // picks waiting for the agent to sit idle, one per setting, oldest first
	picking                         bool         // the first pick is on its way
	model, modelAt                  string       // the last model picked, and the turn's model then, until settle drops it
	effort, effortAt                string       // the last effort picked, and the server's effort then, until settle drops it
	mode, modeAt                    string       // the last mode picked, and the server's mode then, until settle drops it
	pickedUntil                     [3]time.Time // when settle drops the model, the effort and the mode pick
	note                            string       // a pick that failed
	chipW                           [3]int       // the chips' widths, 0 for one not shown, which the menus open above
	inited                          bool
	grow                            anim.Spring // 0 one row at rest, 1 the field over its tool row
}

// pick is a model, effort or mode to set once the agent waits at its prompt.
type pick struct{ what, value string }

// pending is the waiting pick for what, "model", "effort" or "mode", nil for none.
func (k *composer) pending(what string) *pick {
	if i := slices.IndexFunc(k.picks, func(p *pick) bool { return p.what == what }); i >= 0 {
		return k.picks[i]
	}
	return nil
}

// choose makes p the waiting pick for its setting, after the other's.
func (k *composer) choose(p *pick) {
	k.picks = append(slices.DeleteFunc(k.picks, func(q *pick) bool { return q.what == p.what }), p)
}

// sendState is what the send button shows.
type sendState uint8

const (
	sendIdle    sendState = iota // nothing typed: quiet, does nothing
	sendReady                    // a draft and an idle agent: filled blue
	sendQueue                    // a draft and a working agent: a clock, queues
	sendSending                  // on its way: a spinner, inert
	sendOff                      // offline: outlined, inert
	sendStop                     // nothing typed and the agent works: a square, interrupts the turn
)

// withStop is st with Stop in place of the quiet button while t's agent
// works, and a spinner while that Stop is on its way.
func withStop(st sendState, t remote.Tab, stopping bool) sendState {
	switch {
	case st != sendIdle || t.State != "working":
		return st
	case stopping:
		return sendSending
	}
	return sendStop
}

// sendStateOf is the button's state for draft text.
func sendStateOf(text string, sending, online, busy bool) sendState {
	switch {
	case !online:
		return sendOff
	case sending:
		return sendSending
	case strings.TrimSpace(text) == "":
		return sendIdle
	case busy:
		return sendQueue
	}
	return sendReady
}

// busy reports whether a message to t waits in pitwall's queue.
func busy(t remote.Tab) bool { return phone.Busy(t) || t.State == "pending-approval" }

// idle reports whether t's agent sits at its prompt, so a pick can go in.
func idle(t remote.Tab) bool { return !phone.Busy(t) && t.State != "awaiting-input" }

// placeholder is the empty field's text.
func placeholder(t remote.Tab) string {
	if answerable(t) {
		if t.Question == nil && slices.ContainsFunc(t.Requests[len(t.Requests)-1].Questions, untyped) {
			return "Pick an answer above"
		}
		return "Pick an answer above, or type your own"
	}
	if busy(t) {
		return "Queue a message"
	}
	name := agentName(t.Agent)
	if name == "" {
		name = "the agent"
	}
	return "Message " + name
}

// answerable is whether the box answers what t asks: a terminal question
// with a typed row, or a chat tab's questions with nothing else waiting.
func answerable(t remote.Tab) bool {
	if t.Question != nil {
		return t.Question.Other
	}
	return len(t.Requests) > 0 && !slices.ContainsFunc(t.Requests, func(r remote.Request) bool { return r.Kind != "input" })
}

// queueLine is the line above the box: what waits in pitwall's queue, the
// oldest first, or why the last message was not sent, or a message that
// was not sent, which waits for the box to empty.
func queueLine(t remote.Tab, ps []*phone.Pending, notSent string) (bold, rest string, bad bool) {
	if notSent == phone.ErrUnconfirmed.Error() {
		return "Delivery unknown.", "Check the tab before trying again.", true
	}
	if notSent != "" {
		return "Not sent:", notSent, true
	}
	if i := slices.IndexFunc(ps, func(p *phone.Pending) bool { return p.Err != "" }); i >= 0 {
		return "Not sent:", strings.Join(strings.Fields(ps[i].Message()), " "), true
	}
	var queued []*phone.Pending
	for _, p := range ps {
		if p.Sent && p.Queued && p.Err == "" {
			queued = append(queued, p)
		}
	}
	n := max(t.Queued, len(queued))
	if n == 0 {
		return "", "", false
	}
	if t.Hold != "" {
		return "Waiting:", t.Hold, false
	}
	if len(queued) > 0 {
		rest = strings.Join(strings.Fields(queued[0].Message()), " ")
	}
	return fmt.Sprintf("%d queued", n), rest, false
}

// takeNotSent moves a message the agent left before it went in back into
// the box and returns why it was not sent. While the box holds a draft
// the message waits, so neither is lost; the user discards it by clearing
// the box once it is back.
func takeNotSent(c *phone.Chat, draft string) (why, text string) {
	if strings.TrimSpace(draft) != "" {
		return "", ""
	}
	i := slices.IndexFunc(c.Pending, func(p *phone.Pending) bool { return p.Err != "" })
	if i < 0 {
		return "", ""
	}
	p := c.Pending[i]
	c.Pending = slices.Delete(c.Pending, i, i+1)
	return p.Err, p.Text
}

// pickHold is the longest a pick shows on its chip while the session has
// not reported it. Past that the session's own setting shows, so a pick
// that did not apply does not stay on the chip.
const pickHold = 5 * time.Second

// settle drops a pick once the session reports a change, its own or one
// made on the computer, or once pickHold passes, so the chips then show
// what the session runs. It returns when the next pick drops by time.
func (k *composer) settle(turn, effort, mode string, now time.Time) (next time.Time) {
	if k.model != "" && (turn != k.modelAt || !now.Before(k.pickedUntil[0])) {
		k.model = ""
	}
	if k.effort != "" && (effort != k.effortAt || !now.Before(k.pickedUntil[1])) {
		k.effort = ""
	}
	if k.mode != "" && (mode != k.modeAt || !now.Before(k.pickedUntil[2])) {
		k.mode = ""
	}
	for i, held := range []bool{k.model != "", k.effort != "", k.mode != ""} {
		if held && (next.IsZero() || k.pickedUntil[i].Before(next)) {
			next = k.pickedUntil[i]
		}
	}
	return next
}

// modelShown is the model chip's name: a pick settle keeps, else the
// turn's model, else nothing.
func (k *composer) modelShown(turn string) string {
	if k.model != "" {
		return modelName(k.model)
	}
	if turn == "" {
		return ""
	}
	return modelName(turn)
}

func (k *composer) item(key string) *widget.Clickable {
	if k.items == nil {
		k.items = map[string]*widget.Clickable{}
	}
	b := k.items[key]
	if b == nil {
		b = new(widget.Clickable)
		k.items[key] = b
	}
	return b
}

// dockSwap is the move between the composer and the card in its place.
type dockSwap struct {
	card bool
	from int // the height the move started at, in pixels
	at   time.Time
	up   anim.Spring
}

// docks reports whether the tab's ask takes the composer's place. An ask
// the user answers with a message, or in the tab, leaves the composer.
func docks(env chatEnv) bool {
	t := env.Tab
	return env.Open && (t.Question != nil || t.Answer || len(t.Requests) > 0)
}

// dock draws the bottom of the chat: the composer, or the card of what
// the tab asks. One takes the other's place with a short rise.
func (c *chatView) dock(gtx C, th *theme.Theme, env chatEnv) D {
	s, card := &c.swap, docks(env)
	switch {
	case c.dockH == 0: // the chat opens as it is
		s.card = card
		s.up.Rest(1)
		if card {
			c.guard(gtx.Now) // the second tap of two that opened the chat
		}
	case card != s.card:
		s.card, s.from, s.at = card, c.dockH, gtx.Now
		c.guard(gtx.Now)
		s.up.Rest(0)
		s.up.Go(gtx.Now, 1, anim.Move)
	}
	m := op.Record(gtx.Ops)
	var d D
	if card {
		d = c.askCard(gtx, th, env)
	} else {
		d = c.composer(gtx, th, env)
	}
	call := m.Stop()
	if x := s.up.Get(gtx); x != 1 {
		h := mixPx(s.from, d.Size.Y, x)
		// why: a taller card rises past the window's end; a shorter box stays on it.
		y := max(0, h-d.Size.Y) + int(float32(gtx.Dp(16))*(1-x))
		defer op.Offset(image.Pt(0, y)).Push(gtx.Ops).Pop()
		defer paint.PushOpacity(gtx.Ops, anim.At(gtx, s.at, fadeFor)).Pop()
		d.Size.Y = h
	}
	call.Add(gtx.Ops)
	c.dockH = d.Size.Y
	return d
}

// mixPx is the pixel k of the way from a to b.
func mixPx(a, b int, k float32) int { return a + int(math.Round(float64(float32(b-a)*k))) }

// composer draws the box and handles its sends and picks.
func (c *chatView) composer(gtx C, th *theme.Theme, env chatEnv) D {
	k, t := &c.cmp, env.Tab
	first := !k.inited
	if first {
		k.inited = true
		k.ed.LineHeight, k.ed.LineHeightScale = 23, 1
	}
	if !t.Exited {
		c.restarting = false
	}
	if !env.Open || !t.Send {
		msg := "This tab is not open now."
		restart := env.Open && t.Exited && env.CanRestart && env.Online
		switch {
		case env.Open && t.Exited && env.CanRestart:
			msg = t.Label + "."
		case env.Open && t.Exited:
			msg = t.Label + ". Open on desktop to restart the agent."
		case env.Open:
			msg = "This tab runs no agent, so it takes no messages from here."
		}
		if restart && !c.restarting && c.restartBtn.Clicked(gtx) {
			c.restartTab(env)
		}
		return c.cmpFrame(gtx, th, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return c.composerToolRow(gtx, th, env, false) }),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Left: 6, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
						return midFlex(gtx,
							layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Muted, 0, msg) }),
							layout.Rigid(func(gtx C) D {
								if !restart {
									return D{}
								}
								text := "Restart"
								if c.restarting {
									text = "Restarting…"
								}
								return linkButtonWhen(gtx, th, &c.restartBtn, text, !c.restarting)
							}),
						)
					})
				}),
				layout.Rigid(func(gtx C) D {
					if k.note == "" || !env.Open {
						return D{}
					}
					return layout.Inset{Left: 6, Right: 6, Bottom: 4}.Layout(gtx, func(gtx C) D {
						return label(gtx, th, th.UIFont, 13.5, th.Readable(th.Red, th.Bg), 2, k.note)
					})
				}),
			)
		})
	}
	if c.slashes.Shown() {
		k.ed.TakeEdits(gtx) // a pick replaces the word as typed so far
	}
	c.slashes.Events(gtx, &k.ed) // before the field takes its keys, so Enter picks a row
	k.draft.Sync(k.ed.Text())
	if why, text := takeNotSent(&c.data, k.ed.Text()); why != "" {
		k.notSent = why
		setDraft(&k.ed, text)
	}
	c.firePick(env)
	if next := k.settle(c.currentModel(t), t.Effort, t.Mode, env.now()); !next.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: next})
	}
	k.ed.ReadOnly = k.sending
	draft := k.ed.Text()
	if k.attachment != nil {
		draft += "image"
	}
	st := sendStateOf(draft, k.sending || k.loadingImage || k.inserts > 0, env.Online, busy(t))
	if env.CanStop {
		st = withStop(st, t, k.stopping)
	}
	c.imageClicks(gtx, env)
	// why: Clicked hands each tap out once, so Stop and Send read it once
	switch tapped := c.hit(gtx, &k.send); {
	case tapped && st == sendStop:
		c.stopTurn(env)
		st = sendSending
	case tapped && (st == sendReady || st == sendQueue):
		if c.answerFromBox(env, k.ed.Text(), k.attachment != nil) {
			k.ed.SetText("")
			k.draft.Clear()
		} else {
			c.sendDraft(env)
			st = sendSending
		}
	}
	if k.openScreen.Clicked(gtx) {
		c.scr.show()
	}
	if k.pasteText {
		k.pasteText = false
		gtx.Execute(clipboard.ReadCmd{Tag: &k.ed})
	}
	// why: Gio's editor has no long-press menu on Android; a hold of 500 ms opens Paste.
	if h := k.field.History(); len(h) > 0 && h[len(h)-1].End.IsZero() && !h[len(h)-1].Start.Equal(k.longPress) {
		if at := h[len(h)-1].Start.Add(500 * time.Millisecond); gtx.Now.Before(at) {
			gtx.Execute(op.InvalidateCmd{At: at})
		} else {
			k.longPress, k.menu = h[len(h)-1].Start, "paste"
		}
	}
	if k.field.Clicked(gtx) {
		gtx.Execute(key.FocusCmd{Tag: &k.ed})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	if k.plusBtn.Clicked(gtx) && env.Attach && env.Online && !k.sending && !k.loadingImage {
		k.menu = toggle(k.menu, "attach")
	}
	if k.modelChip.Clicked(gtx) && env.Online {
		k.menu = toggle(k.menu, "model")
	}
	if k.effChip.Clicked(gtx) && env.Online {
		k.menu = toggle(k.menu, "model")
	}
	if k.modeChip.Clicked(gtx) && env.Online {
		k.menu = toggle(k.menu, "mode")
	}
	lists := chipLists(t, env.Models, env.Efforts)
	focused := gtx.Focused(&k.ed)
	status, working := c.statusLine(env)
	rows := len(t.Queue) > 0
	open := float32(0)
	if focused || k.ed.Len() > 0 || k.attachment != nil || k.loadingImage || k.inserts > 0 {
		open = 1
	}
	if first {
		k.grow.Rest(open)
	}
	k.grow.Go(gtx.Now, open, anim.Quick)
	grow := k.grow.Get(gtx)
	return c.cmpFrame(gtx, th, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				bold, rest, bad := queueLine(t, c.data.Pending, k.notSent)
				if bold == "" || rows && !bad {
					return D{} // why: the box lists the rows of the queue itself
				}
				var open *widget.Clickable
				if t.HoldMenu && bold == "Waiting:" && !t.Chat && env.CanScreen {
					open = &k.openScreen
				}
				return strip(gtx, th, bold, rest, bad, open)
			}),
			layout.Rigid(func(gtx C) D { return c.composerToolRow(gtx, th, env, false) }),
			layout.Rigid(func(gtx C) D {
				return msgBox(gtx, th, focused, !env.Online, func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							// why: at rest the header says the agent works, and the box is one row.
							show := float32(1)
							if working {
								show = grow
							}
							if status == "" || show == 0 {
								return D{}
							}
							m := op.Record(gtx.Ops)
							d := layout.Inset{Top: 4}.Layout(gtx, func(gtx C) D {
								return statusRow(gtx, th, status, working, env.Online)
							})
							call := m.Stop()
							d.Size.Y = mixPx(0, d.Size.Y, show)
							defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
							call.Add(gtx.Ops)
							return d
						}),
						layout.Rigid(func(gtx C) D {
							if after := afterLine(env); after != "" {
								return statusRow(gtx, th, after, false, env.Online)
							}
							return D{}
						}),
						layout.Rigid(func(gtx C) D {
							if !rows {
								return D{}
							}
							return c.queueRows(gtx, th, env)
						}),
						layout.Rigid(func(gtx C) D { return c.composerShelf(gtx, th, env) }),
						layout.Rigid(func(gtx C) D { return c.fieldRow(gtx, th, env, st, lists, grow) }),
					)
				})
			}),
			layout.Rigid(func(gtx C) D {
				if k.note == "" && env.Online {
					return D{}
				}
				hint := composerHint(k.note, env.Online, false)
				return layout.Inset{Left: 16, Right: 16, Top: 6}.Layout(gtx, func(gtx C) D {
					return label(gtx, th, th.UIFont, 13, th.Muted, 1, hint)
				})
			}),
		)
	})
}

func toggle(cur, menu string) string {
	if cur == menu {
		return ""
	}
	return menu
}

// composerToolRow is the row above the message box: attach and clipboard on
// the left when enabled, and the Crew button at the right end when the tab has
// Crew lanes.
func (c *chatView) composerToolRow(gtx C, th *theme.Theme, env chatEnv, withAttach bool) D {
	showAttach := withAttach && (env.Attach || c.cmp.attachment != nil)
	showCrew := c.hasCrew(env)
	if !showAttach && !showCrew {
		return D{}
	}
	return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				if !showAttach {
					return D{}
				}
				return c.attachments(gtx, th, env)
			}),
			layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 0)} }),
			layout.Rigid(func(gtx C) D {
				if !showCrew {
					return D{}
				}
				return c.crewButton(gtx, th, env)
			}),
		)
	})
}

// crewButton is the Crew button at the right end of the composer's tool row:
// a 44dp touch target around a quiet chip with the people icon, lane count,
// and an amber dot when a worker needs you or a blue spinner while one works.
func (c *chatView) crewButton(gtx C, th *theme.Theme, env chatEnv) D {
	if !c.hasCrew(env) {
		return D{}
	}
	if c.sheet.chip.Clicked(gtx) {
		c.sheet.open = true
	}
	count, _, badge := crewStatus(c.crewItems)
	return c.sheet.chip.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(fmt.Sprintf("Crew, %d", count)).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		hitH, chipH := gtx.Dp(crewHit), gtx.Dp(34)
		fill := th.Surface
		if c.sheet.chip.Pressed() || c.sheet.open {
			fill = th.SurfaceSecondary
		}
		gtx.Constraints.Min = image.Point{}
		m := op.Record(gtx.Ops)
		cd := box(gtx, fill, th.BorderSubtle, theme.RadiusCard, layout.Inset{Left: 10, Right: 11}, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(0, chipH)
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					switch badge {
					case crewBadgeNeedsYou:
						return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D { return circle(gtx, th.Yellow, 8) })
					case crewBadgeWorking:
						col := th.Readable(th.Blue, fill)
						return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D {
							if env.Online {
								return spinner(gtx, 14, col)
							}
							return glyph(gtx, icLoader, 14, col)
						})
					default:
						return D{}
					}
				}),
				layout.Rigid(func(gtx C) D { return glyph(gtx, icPeople, 16, th.Muted) }),
				layout.Rigid(layout.Spacer{Width: 6}.Layout),
				layout.Rigid(func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 14, th.Fg, 1, strconv.Itoa(count))
				}),
			)
		})
		call := m.Stop()
		w := max(cd.Size.X, hitH)
		h := max(cd.Size.Y, hitH)
		off := op.Offset(image.Pt((w-cd.Size.X)/2, (h-cd.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		off.Pop()
		return D{Size: image.Pt(w, h)}
	})
}

// Lucide shield-check and quote paths for the composer controls and quote shelf.
const (
	icShieldCheck = "M12 3 5 6v6c0 4 3 7 7 9 4-2 7-5 7-9V6zM9 12l2 2 4-4"
	icQuoteMark   = "M16 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1a2 2 0 0 1-2 2 1 1 0 0 0-1 1v2a1 1 0 0 0 1 1 6 6 0 0 0 6-6V5a2 2 0 0 0-2-2zM5 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1a2 2 0 0 1-2 2 1 1 0 0 0-1 1v2a1 1 0 0 0 1 1 6 6 0 0 0 6-6V5a2 2 0 0 0-2-2z"
)

// addQuote puts a reply's text into the composer as a chatin quote part,
// the way the desktop window's chatin.AddQuote does.
func (c *chatView) addQuote(gtx C, seq int64, src string) bool {
	k := &c.cmp
	src = strings.Trim(src, "\n")
	switch {
	case strings.TrimSpace(src) == "":
		return false
	case utf8.RuneCountInString(src) > chatin.MaxQuote:
		k.note = "That reply is too long to quote; copy it instead"
		return false
	}
	tok := k.draft.AddPart(chatin.Part{Kind: chatin.PartQuote, Text: src, Src: chatin.Source{Item: strconv.FormatInt(seq, 10)}})
	r := []rune(k.ed.Text())
	s, e := k.ed.Selection()
	if lo := min(s, e); lo > 0 && lo <= len(r) && !unicode.IsSpace(r[lo-1]) {
		tok = " " + tok
	}
	k.ed.Insert(tok + " ")
	k.note = ""
	if gtx.Ops != nil {
		gtx.Execute(key.FocusCmd{Tag: &k.ed})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	return true
}

// removeQuote removes tok and its part from the draft and editor text.
func (k *composer) removeQuote(tok string) {
	text := k.ed.Text()
	for {
		i := strings.Index(text, tok)
		if i < 0 {
			break
		}
		j := i + len(tok)
		if strings.HasPrefix(text[j:], " ") {
			j++
		}
		text = text[:i] + text[j:]
	}
	setDraft(&k.ed, text)
	k.draft.Sync(text)
}

// pickPicture starts picking a picture from the gallery or clipboard.
func (c *chatView) pickPicture(env chatEnv, fromClip bool) {
	k := &c.cmp
	if !env.Attach || k.sending || k.loadingImage || env.PickImage == nil {
		return
	}
	k.loadingImage = true
	pane := c.pane
	env.PickImage(fromClip, func(data []byte, err error) {
		if c.pane != pane {
			return
		}
		k.loadingImage = false
		c.setPicture(data, err)
	})
}

// composerShelf renders attached picture thumbnails and quoted reply pills
// inside the top of the floating composer box.
func (c *chatView) composerShelf(gtx C, th *theme.Theme, env chatEnv) D {
	k := &c.cmp
	hasImg := k.attachment != nil || k.loadingImage || k.inserts > 0
	hasParts := len(k.draft.Parts) > 0
	if !hasImg && !hasParts {
		return D{}
	}
	for _, p := range k.draft.Parts {
		if k.item("qrm:" + p.Token()).Clicked(gtx) {
			k.removeQuote(p.Token())
			break
		}
	}
	var rows []layout.FlexChild
	if hasImg {
		canRemove := k.attachment != nil && !k.sending
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: 14, Right: 10, Top: 10}.Layout(gtx, func(gtx C) D {
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D {
						if k.attachment == nil {
							return D{}
						}
						s := gtx.Dp(48)
						sz := image.Pt(s, s)
						rad := gtx.Dp(10)
						paint.FillShape(gtx.Ops, th.BorderSubtle, clip.UniformRRect(image.Rectangle{Max: sz}, rad).Op(gtx.Ops))
						inner := clip.UniformRRect(image.Rectangle{Max: sz}.Inset(1), max(0, rad-1))
						defer inner.Push(gtx.Ops).Pop()
						paint.FillShape(gtx.Ops, th.Surface, inner.Op(gtx.Ops))
						gtx.Constraints = layout.Exact(sz)
						return widget.Image{Src: k.attachment.thumb, Fit: widget.Cover}.Layout(gtx)
					}),
					layout.Rigid(func(gtx C) D {
						if k.attachment == nil {
							return D{}
						}
						semantic.LabelOp("Remove picture").Add(gtx.Ops)
						return roundButtonWhen(gtx, th, &k.removeImage, "x", 16, th.Muted, canRemove)
					}),
					layout.Rigid(func(gtx C) D {
						if !k.loadingImage && k.inserts == 0 {
							return D{}
						}
						return layout.Inset{Left: 4}.Layout(gtx, func(gtx C) D {
							return spinner(gtx, 16, th.Readable(th.Primary, th.SurfaceSecondary))
						})
					}),
				)
			})
		}))
	}
	if len(k.draft.Parts) > 0 {
		var pills []layout.Widget
		for _, p := range k.draft.Parts {
			p := p
			rm := k.item("qrm:" + p.Token())
			pills = append(pills, func(gtx C) D {
				preview := chatin.FirstLine(p.Text)
				return box(gtx, th.SurfaceElevated, color.NRGBA{}, 14, layout.Inset{Left: 10, Right: 4, Top: 4, Bottom: 4}, func(gtx C) D {
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D {
							return sidebar.IconPath(gtx, icQuoteMark, gtx.Dp(13), th.Readable(th.Purple, th.SurfaceElevated))
						}),
						layout.Rigid(layout.Spacer{Width: 6}.Layout),
						layout.Rigid(func(gtx C) D {
							gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(180))
							text := p.Name()
							if preview != "" {
								text += " · " + preview
							}
							return label(gtx, th, th.UIFont, 12.5, th.Fg, 1, text)
						}),
						layout.Rigid(func(gtx C) D {
							return padTap(gtx, rm, 0, func(gtx C, pressed bool) D {
								semantic.LabelOp("Remove " + p.Name()).Add(gtx.Ops)
								s := gtx.Dp(26)
								if pressed {
									paint.FillShape(gtx.Ops, th.Pressed, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
								}
								is := gtx.Dp(13)
								o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
								glyph(gtx, "x", 13, th.Muted)
								o.Pop()
								return D{Size: image.Pt(s, s)}
							})
						}),
					)
				})
			})
		}
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: 14, Right: 14, Top: 10}.Layout(gtx, func(gtx C) D {
				return wrap(gtx, 6, pills)
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

// fieldRow is the text field and its tools: one row at rest, with +, the
// field, the model and Send, and at grow 1 the field over a row of all of
// them. Each piece slides between its two places.
func (c *chatView) fieldRow(gtx C, th *theme.Theme, env chatEnv, st sendState, lists [3][]string, grow float32) D {
	k, t := &c.cmp, env.Tab
	hasModels, hasEfforts, hasModes := len(lists[0]) > 0, len(lists[1]) > 0, len(lists[2]) > 0
	hasChip := hasModels || hasEfforts
	rest := k.grow.To() == 0
	full, tap, edge, sp := gtx.Constraints.Max.X, gtx.Dp(minTap), gtx.Dp(6), gtx.Dp(4)

	type piece struct {
		x     int
		alpha float32
		call  op.CallOp
	}
	var tools []piece
	add := func(maxW int, w layout.Widget) (*piece, int) {
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(max(0, maxW), tap)}
		m := op.Record(gtx.Ops)
		d := w(g)
		tools = append(tools, piece{alpha: 1, call: m.Stop()})
		return &tools[len(tools)-1], d.Size.X
	}
	left, right := edge, full-edge-tap
	if env.Attach {
		canAttach := env.Online && !k.sending && !k.loadingImage
		p, _ := add(tap, func(gtx C) D {
			return cmpCircleButton(gtx, th, &k.plusBtn, canAttach, k.menu == "attach", "Add picture", func(gtx C) D {
				return glyph(gtx, "plus", 20, th.Fg)
			})
		})
		p.x = left
		left += tap + sp
	}
	p, _ := add(tap, func(gtx C) D { return sendButton(gtx, th, &k.send, st) })
	p.x = right
	// The field at rest ends where the one tool shown beside Send starts,
	// and keeps room for its hint at large text.
	restEnd, room := right-sp, gtx.Sp(15.5)*9/2
	// place puts a tool w wide between its place at rest, before Send, and
	// at in the open row. One that has no place at rest fades instead.
	place := func(p *piece, w, at int, shown bool) {
		if !shown || restEnd-w-sp-left < room {
			p.x, p.alpha = at, grow
			return
		}
		p.x = mixPx(restEnd-w, at, grow)
		restEnd -= w + sp
	}
	at := left
	if hasModes && (grow > 0 || !hasChip) {
		p, w := add(tap, func(gtx C) D { return c.modeButton(gtx, th, t, env.Online) })
		place(p, w, at, !hasChip)
	}
	if hasModes {
		at += tap + sp
	}
	if hasChip {
		p, w := add(mixPx(full*2/5, right-sp-at, grow), func(gtx C) D {
			return c.modelEffortChip(gtx, th, t, hasModels, hasEfforts, env.Online, rest)
		})
		place(p, w, at, true)
	}

	hint := placeholder(t)
	if rest && !answerable(t) {
		hint, _, _ = strings.Cut(hint, " ") // Message, or Queue
	}
	fx := mixPx(left, 0, grow)
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(mixPx(restEnd, full, grow)-fx, 0), Max: image.Pt(mixPx(restEnd, full, grow)-fx, gtx.Constraints.Max.Y)}
	o := op.Offset(image.Pt(fx, mixPx(edge, 0, grow))).Push(gtx.Ops)
	fh := c.drawField(g, th, t, hint, grow).Size.Y
	o.Pop()

	restH, openH := fh+2*edge, fh+tap+edge
	y := mixPx((restH-tap)/2, openH-edge-tap, grow)
	for _, p := range tools {
		if p.alpha == 0 {
			continue
		}
		o := op.Offset(image.Pt(p.x, y)).Push(gtx.Ops)
		fade := paint.PushOpacity(gtx.Ops, p.alpha)
		p.call.Add(gtx.Ops)
		fade.Pop()
		o.Pop()
	}
	return D{Size: image.Pt(full, mixPx(restH, openH, grow))}
}

// cmpCircleButton is a bare icon in a 44dp touch target, on a 38dp circle
// while pressed or open: the + and mode buttons inside the composer.
func cmpCircleButton(gtx C, th *theme.Theme, b *widget.Clickable, live, open bool, a11y string, icon layout.Widget) D {
	draw := func(gtx C) D {
		if a11y != "" {
			semantic.LabelOp(a11y).Add(gtx.Ops)
		}
		hitW, hitH, s := gtx.Dp(minTap), gtx.Dp(minTap), gtx.Dp(38)
		ox, oy := (hitW-s)/2, (hitH-s)/2
		rect := image.Rect(ox, oy, ox+s, oy+s)
		if fill := toolFill(th, live && b.Pressed(), live && open); fill.A > 0 {
			paint.FillShape(gtx.Ops, fill, clip.Ellipse(rect).Op(gtx.Ops))
		}
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(s, s)}
		d := icon(g)
		call := m.Stop()
		off := op.Offset(image.Pt((hitW-d.Size.X)/2, (hitH-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		off.Pop()
		return D{Size: image.Pt(hitW, hitH)}
	}
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.45).Pop()
		return draw(gtx)
	}
	return b.Layout(gtx, func(gtx C) D { return press(gtx, b, draw) })
}

// toolFill is what a composer tool draws under itself: nothing at rest.
func toolFill(th *theme.Theme, pressed, open bool) color.NRGBA {
	switch {
	case pressed:
		return theme.Mix(th.SurfaceElevated, th.Fg, 0.12)
	case open:
		return theme.Mix(th.SurfaceElevated, th.Primary, 0.22)
	}
	return color.NRGBA{}
}

// modeTint picks the permission shield's color from the active mode.
func modeTint(th *theme.Theme, mode string) color.NRGBA {
	switch mode {
	case "plan":
		return th.Blue
	case "bypassPermissions", "full-access":
		return th.Red
	default:
		return th.Yellow
	}
}

// modeButton draws the permission mode shield inside the box.
func (c *chatView) modeButton(gtx C, th *theme.Theme, t remote.Tab, online bool) D {
	k := &c.cmp
	pk := k.pending("mode")
	shown := k.modeShown(t.Mode)
	if pk != nil {
		shown = pk.value
	}
	a11y := "Permission mode: " + modeShort(shown)
	return cmpCircleButton(gtx, th, &k.modeChip, online, k.menu == "mode", a11y, func(gtx C) D {
		if pk != nil {
			return spinner(gtx, 16, th.Readable(th.Blue, th.SurfaceElevated))
		}
		return sidebar.IconPath(gtx, icShieldCheck, gtx.Dp(18), modeTint(th, shown))
	})
}

// modelEffortLabel formats the combined "Model · Effort" chip text.
func modelEffortLabel(modelLabel, rawEffort string, hasModels, hasEfforts bool) string {
	m := strings.TrimSpace(modelLabel)
	e := ""
	if hasEfforts && rawEffort != "" && rawEffort != "default" {
		e = chatin.EffortName(rawEffort)
	}
	switch {
	case m != "" && e != "":
		return m + " · " + e
	case m != "":
		return m
	case e != "":
		return e
	case hasModels:
		return "Model"
	case hasEfforts:
		return "Effort"
	default:
		return ""
	}
}

// modelEffortChip draws the combined "Model · Effort" button inside the
// composer box, cut to the width it gets; at rest it is the model alone.
func (c *chatView) modelEffortChip(gtx C, th *theme.Theme, t remote.Tab, hasModels, hasEfforts, online, rest bool) D {
	k := &c.cmp
	pm, pe := k.pending("model"), k.pending("effort")
	pend := pm != nil || pe != nil
	open := k.menu == "model" || k.menu == "effort"
	mName := ""
	if hasModels {
		mName = k.modelShown(c.currentModel(t))
		if pm != nil {
			mName = modelName(pm.value)
		}
	}
	eRaw := ""
	if hasEfforts {
		eRaw = k.effortShown(t.Effort)
		if pe != nil {
			eRaw = pe.value
		}
	}
	text := modelEffortLabel(mName, eRaw, hasModels, hasEfforts)
	face, chevron := text, unit.Dp(19)
	if rest {
		face, chevron = modelEffortLabel(mName, eRaw, hasModels, hasEfforts && !hasModels), 0
	}
	gtx.Constraints.Min = image.Point{}
	draw := func(gtx C) D {
		semantic.LabelOp(text).Add(gtx.Ops)
		hit, pillH := gtx.Dp(44), gtx.Dp(38)
		m := op.Record(gtx.Ops)
		cd := layout.Inset{Left: 8, Right: 8}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.Y = pillH
			fg := th.Fg
			if pend {
				fg = th.Readable(th.Blue, th.SurfaceElevated)
			}
			// Reserve space for the leading icon (16+6dp) and the chevron.
			labelMax := max(0, gtx.Constraints.Max.X-gtx.Dp(22+chevron))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					if pend {
						return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D { return spinner(gtx, 14, fg) })
					}
					p := model.Provider(t.Agent)
					if p == "" {
						return D{}
					}
					return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D {
						return sidebar.AgentMark(gtx, p, gtx.Dp(16), th.Fg)
					})
				}),
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Max.X = labelMax
					return label(gtx, th, weight(th.UIFont, font.Medium), 14, fg, 1, face)
				}),
				layout.Rigid(func(gtx C) D {
					if rest {
						return D{}
					}
					return layout.Inset{Left: 5}.Layout(gtx, func(gtx C) D { return glyph(gtx, icDown, 14, th.Muted) })
				}),
			)
		})
		call := m.Stop()
		y := (hit - cd.Size.Y) / 2
		rect := image.Rectangle{Min: image.Pt(0, y), Max: image.Pt(cd.Size.X, y+cd.Size.Y)}
		if fill := toolFill(th, online && k.modelChip.Pressed(), online && open); fill.A > 0 {
			paint.FillShape(gtx.Ops, fill, clip.UniformRRect(rect, rect.Dy()/2).Op(gtx.Ops))
		}
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return D{Size: image.Pt(cd.Size.X, hit)}
	}
	var d D
	if !online {
		st := paint.PushOpacity(gtx.Ops, 0.45)
		d = draw(gtx)
		st.Pop()
	} else {
		d = k.modelChip.Layout(gtx, func(gtx C) D { return press(gtx, &k.modelChip, draw) })
	}
	k.chipW[0] = d.Size.X
	return d
}

// cmpFrame pads the floating composer box over the chat's Surface sheet.
func (c *chatView) cmpFrame(gtx C, th *theme.Theme, w layout.Widget) D {
	return layout.Inset{Left: 12, Right: 12, Top: 4, Bottom: 12}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return w(gtx)
	})
}

// strip is the 34dp queued line: a clock, the count and the oldest text;
// red with an alert when a message was not sent. A non-nil open puts Open
// screen at its end.
func strip(gtx C, th *theme.Theme, bold, rest string, bad bool, open *widget.Clickable) D {
	col, ic := th.Readable(th.Blue, th.Surface), icClock
	if bad {
		col, ic = th.Readable(th.Red, th.Surface), icAlert
	}
	return layout.Inset{Left: 6, Right: 6, Bottom: 6}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.Y = gtx.Dp(28)
		return midFlex(gtx,
			layout.Rigid(func(gtx C) D { return glyph(gtx, ic, 16, col) }),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.SemiBold), 14, col, 1, bold) }),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Flexed(1, func(gtx C) D {
				gtx.Constraints.Min.X = 0
				lines, text := 1, rest
				if bold == "Waiting:" {
					lines = 0
				}
				if bad {
					text = sentence(text)
				}
				return label(gtx, th, th.UIFont, 14, th.Muted, lines, text)
			}),
			layout.Rigid(func(gtx C) D {
				if open == nil {
					return D{}
				}
				return linkButton(gtx, th, open, "Open screen")
			}),
		)
	})
}

// msgBox is the floating 28dp rounded box around the field and toolbar,
// on SurfaceSecondary with a field's outline and a floating shadow.
func msgBox(gtx C, th *theme.Theme, focused, off bool, w layout.Widget) D {
	m := op.Record(gtx.Ops)
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	d := w(gtx)
	call := m.Stop()
	rect, r := image.Rectangle{Max: d.Size}, gtx.Dp(28)
	fill, ring := th.SurfaceSecondary, fieldLine
	if off {
		fill = theme.Mix(th.Surface, th.SurfaceSecondary, 0.55)
	}
	if focused && !off {
		ring = theme.Mix(th.SurfaceSecondary, th.Primary, 0.7)
		halo := gtx.Dp(3)
		paint.FillShape(gtx.Ops, alpha(th.Primary, 0.2), clip.UniformRRect(rect.Inset(-halo), r+halo).Op(gtx.Ops))
	}
	kit.Surface(gtx, rect, r, kit.Floating, ring, fill)
	call.Add(gtx.Ops)
	return d
}

func alpha(c color.NRGBA, a float32) color.NRGBA {
	c.A = uint8(float32(c.A) * a)
	return c
}

// fieldSize is the draft's type.
const fieldSize unit.Sp = 15.5

// oneSkill reports whether t's agent expands only a message's first
// /skill, as Claude Code does in a chat pitwall runs.
func oneSkill(t remote.Tab) bool { return t.Chat && t.Agent == string(model.ProviderClaude) }

// drawField is the editor: one line at rest, growing to six, then
// scrolling inside with its top edge faded. A tap anywhere in it focuses
// the editor, which brings up the soft keyboard. Its padding goes from
// the one-row box's at grow 0 to the open box's at 1.
func (c *chatView) drawField(gtx C, th *theme.Theme, t remote.Tab, hint string, grow float32) D {
	k := &c.cmp
	mix := func(rest, open unit.Dp) unit.Dp { return rest + (open-rest)*unit.Dp(grow) }
	return k.field.Layout(gtx, func(gtx C) D {
		return layout.Inset{Left: mix(8, 18), Right: mix(4, 18), Top: mix(10, 14), Bottom: mix(10, 8)}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			gtx.Constraints.Min.Y = gtx.Dp(24)
			gtx.Constraints.Max.Y = gtx.Dp(6 * 23)
			col := th.Fg
			if k.sending {
				col = th.Muted
			}
			d := layout.Stack{}.Layout(gtx,
				layout.Stacked(func(gtx C) D {
					if k.ed.Len() > 0 {
						return D{}
					}
					return label(gtx, th, th.UIFont, fieldSize, th.Muted, 1, hint)
				}),
				layout.Stacked(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					d := k.ed.Layout(gtx, th.Shaper, th.UIFont, fieldSize, colorOp(gtx, col), colorOp(gtx, theme.Mix(th.SurfaceSecondary, th.Primary, 0.35)))
					edge := gtx.Dp(theme.Space2XS) // a chip reaches past its word, but not past a field scrolled
					defer clip.Rect{Min: image.Pt(-edge, -edge), Max: d.Size.Add(image.Pt(edge, edge))}.Push(gtx.Ops).Pop()
					c.slashes.Chips(gtx, th, &k.ed, th.SurfaceSecondary, fieldSize, model.Provider(t.Agent), c.slashes.cmds, oneSkill(t))
					return d
				}),
			)
			if d.Size.Y >= gtx.Constraints.Max.Y {
				fade(gtx, th.SurfaceSecondary, image.Pt(d.Size.X, gtx.Dp(22)))
			}
			return d
		})
	})
}

// fade draws col fading out downward over size, at the top.
func fade(gtx C, col color.NRGBA, size image.Point) {
	defer clip.Rect{Min: image.Pt(0, -gtx.Dp(12)), Max: size}.Push(gtx.Ops).Pop()
	clear := col
	clear.A = 0
	paint.LinearGradientOp{Stop1: layout.FPt(image.Pt(0, -gtx.Dp(12))), Stop2: layout.FPt(image.Pt(0, size.Y)), Color1: col, Color2: clear}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

// sendButton is the 44dp round button inside the box:
// arrow-up, a clock to queue, a square to stop, or a spinner while sending.
func sendButton(gtx C, th *theme.Theme, c *widget.Clickable, st sendState) D {
	live := st == sendReady || st == sendQueue || st == sendStop
	draw := func(gtx C) D {
		semantic.LabelOp(sendLabel(st)).Add(gtx.Ops)
		hitW, hitH := gtx.Dp(minTap), gtx.Dp(minTap)
		rect := image.Rect(0, 0, hitW, hitH)
		var fill, fg, ring color.NRGBA
		switch st {
		case sendIdle:
			fill, fg = th.SurfaceElevated, th.Muted
		case sendReady:
			fill, fg = th.Primary, th.OnPrimary
			if c.Pressed() {
				fill = theme.Mix(th.Primary, color.NRGBA{A: 0xff}, 0.22)
				halo := gtx.Dp(3)
				paint.FillShape(gtx.Ops, alpha(th.Primary, 0.25), clip.Ellipse(rect.Inset(-halo)).Op(gtx.Ops))
			}
		case sendQueue:
			fill, fg, ring = theme.Mix(th.SurfaceSecondary, th.Primary, 0.24), th.Readable(th.Blue, th.SurfaceSecondary), theme.Mix(th.SurfaceSecondary, th.Primary, 0.7)
			if c.Pressed() {
				fill = theme.Mix(th.SurfaceSecondary, th.Primary, 0.4)
			}
		case sendSending:
			fill, fg = theme.Mix(th.SurfaceSecondary, th.Primary, 0.55), th.OnPrimary
		case sendOff:
			fg, ring = theme.Mix(th.SurfaceSecondary, th.TextQuiet, 0.55), th.BorderStrong
		case sendStop:
			fill, fg = th.Fg, th.Bg
			if c.Pressed() {
				fill = theme.Mix(th.Fg, th.Bg, 0.25)
			}
		}
		if ring.A > 0 {
			paint.FillShape(gtx.Ops, ring, clip.Ellipse(rect).Op(gtx.Ops))
			w := gtx.Dp(1.5)
			if st == sendOff {
				w = gtx.Dp(1)
			}
			if fill.A == 0 {
				fill = th.SurfaceSecondary
			}
			paint.FillShape(gtx.Ops, fill, clip.Ellipse(rect.Inset(w)).Op(gtx.Ops))
		} else {
			paint.FillShape(gtx.Ops, fill, clip.Ellipse(rect).Op(gtx.Ops))
		}
		is := gtx.Dp(20)
		off := op.Offset(image.Pt((hitW-is)/2, (hitH-is)/2)).Push(gtx.Ops)
		switch st {
		case sendQueue:
			glyph(gtx, icClock, 20, fg)
		case sendSending:
			spinner(gtx, 20, fg)
		case sendStop:
			sq, r := gtx.Dp(13), gtx.Dp(3)
			o := (is - sq) / 2
			paint.FillShape(gtx.Ops, fg, clip.UniformRRect(image.Rect(o, o, o+sq, o+sq), r).Op(gtx.Ops))
		default:
			glyph(gtx, icUp, 20, fg)
		}
		off.Pop()
		return D{Size: image.Pt(hitW, hitH)}
	}
	if !live {
		return draw(gtx)
	}
	return c.Layout(gtx, func(gtx C) D { return press(gtx, c, draw) })
}

// sendLabel names what the send button does in st, for screen readers.
func sendLabel(st sendState) string {
	switch st {
	case sendQueue:
		return "Queue"
	case sendStop:
		return "Stop"
	case sendSending:
		return "Sending"
	}
	return "Send"
}

// effortGlyph is five rising bars, level of them lit in col.
func effortGlyph(gtx C, th *theme.Theme, level int, col color.NRGBA) D {
	w, h := gtx.Dp(18), gtx.Dp(14)
	px := float32(w) / 18
	for i := range 5 {
		x := float32(i) * 3.7
		bh := float32(i)*2.6 + 3.6
		y := 12 - float32(i)*2.6 - 1.6
		c := theme.Mix(th.SurfaceElevated, th.Fg, 0.18)
		if i < level {
			c = col
		}
		r := image.Rect(int(x*px), int(y*px), int((x+2.6)*px), int((y+bh)*px))
		paint.FillShape(gtx.Ops, c, clip.UniformRRect(r, int(1.1*px)).Op(gtx.Ops))
	}
	return D{Size: image.Pt(w, h)}
}

// sendDraft sends the box's text: Sending, then Queued or Sent, until the
// transcript has it. On a failure the text stays in the box.
func (c *chatView) sendDraft(env chatEnv) {
	k := &c.cmp
	raw := k.ed.Text()
	expanded := k.draft.Expand(raw)
	p := model.Provider(env.Tab.Agent)
	text := c.slashes.Apply(p, c.slashes.cmds, oneSkill(env.Tab), expanded)
	attachment := k.attachment
	k.sending, k.notSent = true, ""
	pane := c.pane
	pend := c.data.Send(text)
	pend.Image = attachment != nil
	tabUpdates := c.tabUpdates
	var id uint64
	env.Do(func(ctx context.Context, api chatAPI) (err error) {
		if attachment != nil {
			a, ok := api.(imageAPI)
			if !ok {
				return fmt.Errorf("images are unavailable")
			}
			if attachment.remote == "" {
				attachment.remote, err = a.Upload(ctx, pane, attachment.data)
				if err != nil {
					return err
				}
			}
			id, err = a.SendImage(ctx, pane, text, attachment.remote)
		} else {
			id, err = api.Send(ctx, pane, text)
		}
		return err
	}, func(err error) {
		if c.pane != pane {
			return
		}
		k.sending = false
		if err != nil {
			c.data.Drop(pend)
			k.notSent = err.Error()
			return
		}
		if k.attachment == attachment {
			k.attachment = nil
		}
		if k.ed.Text() == raw {
			k.ed.SetText("")
			k.draft.Clear()
			c.slashes.ResetPicks()
		}
		if c.data.Has(pend) { // else the transcript showed it before this answer
			tab := env.Tab
			if c.tabUpdates != tabUpdates {
				tab = c.tab
			}
			c.data.Sent(pend, id, tab, env.now())
			if c.tabUpdates != tabUpdates {
				c.data.Update(tab, env.now()) // the queue can drain before the HTTP answer arrives
			}
		}
		c.list.Position = layout.Position{BeforeEnd: false}
	})
}

// firePick types the oldest waiting pick once the agent sits idle. One
// goes in at a time; the next goes on a later frame.
func (c *chatView) firePick(env chatEnv) {
	k := &c.cmp
	if len(k.picks) == 0 || k.picking || !env.Online || !idle(env.Tab) || env.Do == nil {
		return
	}
	p := k.picks[0]
	k.picking = true
	pane := c.pane
	env.Do(func(ctx context.Context, api chatAPI) error { return api.Command(ctx, pane, p.what, p.value) }, func(err error) {
		if c.pane != pane {
			return
		}
		k.picking = false
		k.picks = slices.DeleteFunc(k.picks, func(q *pick) bool { return q == p })
		if err != nil {
			k.note = sentence(err.Error())
			return
		}
		k.note = ""
		switch p.what {
		case "model":
			k.model, k.modelAt, k.pickedUntil[0] = p.value, c.currentModel(env.Tab), env.now().Add(pickHold)
		case "effort":
			k.effort, k.effortAt, k.pickedUntil[1] = p.value, env.Tab.Effort, env.now().Add(pickHold)
		default:
			k.mode, k.modeAt, k.pickedUntil[2] = p.value, env.Tab.Mode, env.now().Add(pickHold)
		}
	})
}

// menus draws the Model & Effort sheet, or the open menu (Mode, Attach or
// Paste) over a scrim, anchored above the composer at top.
func (c *chatView) menus(gtx C, th *theme.Theme, env chatEnv, top int) {
	k := &c.cmp
	lists := chipLists(env.Tab, env.Models, env.Efforts)
	c.modelEffortSheet(gtx, th, env, lists[0], lists[1])
	if k.menu == "" || k.menu == "model" || k.menu == "effort" {
		return
	}
	if k.scrim.Clicked(gtx) {
		k.menu = ""
		return
	}
	switch k.menu {
	case "attach":
		c.attachMenu(gtx, th, env, top)
		return
	}
	var values []string
	var width unit.Dp
	which := 2
	current := ""
	switch k.menu {
	case "paste":
		values, width, which = []string{"Paste"}, 160, 0
	default:
		values, width, which, current = lists[2], 248, 2, k.modeShown(env.Tab.Mode)
		if p := k.pending("mode"); p != nil {
			current = p.value
		}
	}
	for _, v := range values {
		if k.menu == "paste" && k.item(k.menu+":"+v).Clicked(gtx) {
			k.menu = ""
			c.paste(gtx, env)
			gtx.Execute(op.InvalidateCmd{})
			return
		}
		if k.item(k.menu + ":" + v).Clicked(gtx) {
			if v != current {
				k.choose(&pick{what: "mode", value: v})
				k.note = ""
			}
			k.menu = ""
			gtx.Execute(op.InvalidateCmd{})
			return
		}
	}
	k.scrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: gtx.Constraints.Max}.Op())
		return D{Size: gtx.Constraints.Max}
	})
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(gtx.Dp(width), 0))
	g.Constraints.Max.Y = max(gtx.Dp(80), top-gtx.Dp(12))
	d := layout.UniformInset(6).Layout(g, func(gtx C) D {
		gtx.Constraints.Min.Y = 0
		children := []layout.FlexChild{layout.Rigid(func(gtx C) D {
			if k.menu == "paste" {
				return D{}
			}
			return layout.Inset{Left: 12, Right: 12, Top: 4, Bottom: 6}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.SemiBold), 13, th.Muted, 1, "Permission mode")
			})
		})}
		for _, v := range values {
			v := v
			name, on := v, false
			if k.menu != "paste" {
				name, on = chatin.ModeName(v), v == current
			}
			children = append(children, layout.Rigid(func(gtx C) D {
				return menuItem(gtx, th, k.item(k.menu+":"+v), which, v, name, "", on)
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
	call := m.Stop()
	x := gtx.Dp(12)
	if k.menu == "mode" && env.Attach {
		x = gtx.Dp(12 + 44 + 6)
	}
	anchor := image.Rect(x, top, x+gtx.Dp(44), top+gtx.Dp(48))
	p := kit.Place(anchor, d.Size, image.Rectangle{Max: gtx.Constraints.Max}, kit.BelowStart, gtx.Dp(6), gtx.Dp(12))
	defer op.Offset(p).Push(gtx.Ops).Pop()
	kit.Surface(gtx, image.Rectangle{Max: d.Size}, gtx.Dp(20), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	(&widget.Clickable{}).Layout(gtx, func(gtx C) D { return D{Size: d.Size} })
	call.Add(gtx.Ops)
}

// attachMenu draws the + picture menu (Choose picture / Paste picture).
func (c *chatView) attachMenu(gtx C, th *theme.Theme, env chatEnv, top int) {
	k := &c.cmp
	if k.item("attach:choose").Clicked(gtx) {
		k.menu = ""
		c.pickPicture(env, false)
		gtx.Execute(op.InvalidateCmd{})
		return
	}
	if k.item("attach:paste").Clicked(gtx) {
		k.menu = ""
		c.pickPicture(env, true)
		gtx.Execute(op.InvalidateCmd{})
		return
	}
	k.scrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: gtx.Constraints.Max}.Op())
		return D{Size: gtx.Constraints.Max}
	})
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(gtx.Dp(224), 0))
	g.Constraints.Max.Y = max(gtx.Dp(80), top-gtx.Dp(12))
	d := layout.UniformInset(6).Layout(g, func(gtx C) D {
		gtx.Constraints.Min.Y = 0
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return attachMenuItem(gtx, th, k.item("attach:choose"), "image", "Choose picture")
			}),
			layout.Rigid(func(gtx C) D {
				return attachMenuItem(gtx, th, k.item("attach:paste"), "clipboard", "Paste picture")
			}),
		)
	})
	call := m.Stop()
	anchor := image.Rect(gtx.Dp(12), top, gtx.Dp(56), top+gtx.Dp(48))
	p := kit.Place(anchor, d.Size, image.Rectangle{Max: gtx.Constraints.Max}, kit.BelowStart, gtx.Dp(6), gtx.Dp(12))
	defer op.Offset(p).Push(gtx.Ops).Pop()
	kit.Surface(gtx, image.Rectangle{Max: d.Size}, gtx.Dp(20), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	(&widget.Clickable{}).Layout(gtx, func(gtx C) D { return D{Size: d.Size} })
	call.Add(gtx.Ops)
}

func attachMenuItem(gtx C, th *theme.Theme, b *widget.Clickable, icon, name string) D {
	return b.Layout(gtx, func(gtx C) D {
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(48))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return glyph(gtx, icon, 18, th.Muted) }),
				layout.Rigid(layout.Spacer{Width: 12}.Layout),
				layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15.5, th.Fg, 1, name) }),
			)
		})
		call := m.Stop()
		if b.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceElevated, th.Fg, 0.08), clip.UniformRRect(image.Rectangle{Max: d.Size}, gtx.Dp(10)).Op(gtx.Ops))
		}
		call.Add(gtx.Ops)
		return d
	})
}

// modelEffortSheet draws the one sheet that picks the model and the effort.
func (c *chatView) modelEffortSheet(gtx C, th *theme.Theme, env chatEnv, models, efforts []string) {
	k := &c.cmp
	on := k.menu == "model" || k.menu == "effort"
	if !k.sheet.up(on) {
		return
	}
	turn := c.currentModel(env.Tab)
	inUse, listed := k.modelShown(turn), false
	curModel := inUse
	if p := k.pending("model"); p != nil {
		curModel = modelName(p.value)
	}
	curEffort := k.effortShown(env.Tab.Effort)
	if p := k.pending("effort"); p != nil {
		curEffort = p.value
	}
	if !k.sheet.shown {
		k.effortPill.Rest(float32(slices.Index(efforts, curEffort)))
	}
	choose := func(what, v string, change bool) {
		if change {
			k.choose(&pick{what: what, value: v})
			k.note = ""
		}
		k.menu, on = "", false
	}
	var rows []layout.Widget
	for _, v := range models {
		name := modelName(v)
		listed = listed || name == inUse
		if k.item("model:"+v).Clicked(gtx) && on {
			choose("model", v, name != curModel || v == "default")
			curModel = name
		}
	}
	if len(models) > 0 && inUse != "" && !listed {
		b := k.item("model in use")
		if b.Clicked(gtx) && on {
			// Its id is not on offer, so staying on it is all a tap can do.
			if !k.picking {
				k.picks = slices.DeleteFunc(k.picks, func(p *pick) bool { return p.what == "model" })
				curModel = inUse
			}
			k.menu, on = "", false
		}
		rows = append(rows, func(gtx C) D {
			return sheetRow(gtx, th, b, curModel == inUse, inUse, "In use, no longer listed for new chats", nil)
		})
	}
	for _, v := range models {
		name, note := modelName(v), sentence(modelNote(v, turn))
		rows = append(rows, func(gtx C) D {
			return sheetRow(gtx, th, k.item("model:"+v), v != "default" && name == curModel, name, note, nil)
		})
	}
	for i, v := range efforts {
		if k.item("effort:"+v).Clicked(gtx) && on {
			if !slices.Contains(efforts, curEffort) {
				k.effortPill.Rest(float32(i)) // no pill to slide from
			}
			choose("effort", v, v != curEffort)
			curEffort = v
		}
	}
	title := "Model"
	if len(models) == 0 {
		title = "Effort"
	}
	if len(efforts) > 0 {
		rows = append(rows, func(gtx C) D {
			return layout.Inset{Left: 18, Right: 18, Top: 14, Bottom: 8}.Layout(gtx, func(gtx C) D {
				return midFlex(gtx,
					layout.Flexed(1, func(gtx C) D {
						if len(models) == 0 {
							return D{}
						}
						return label(gtx, th, weight(th.UIFont, font.Medium), 13, th.Muted, 1, "Effort")
					}),
					layout.Rigid(func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.Medium), 13, th.Muted, 1, "Higher thinks longer")
					}),
				)
			})
		}, func(gtx C) D {
			return layout.Inset{Left: sheetPad, Right: sheetPad}.Layout(gtx, func(gtx C) D {
				return k.effortBar(gtx, th, efforts, slices.Index(efforts, curEffort))
			})
		})
	}
	if open := k.sheet.layout(gtx, th, on, &k.menuList, sheetTitle(th, title, ""), rows); open != on {
		k.menu = map[bool]string{true: "model"}[open]
	}
}

// effortBar is the efforts side by side, with a pill that slides to the
// one at cur, -1 for none.
func (k *composer) effortBar(gtx C, th *theme.Theme, efforts []string, cur int) D {
	size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(52))
	in := gtx.Dp(4)
	cell := float32(size.X-2*in) / float32(len(efforts))
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(image.Rectangle{Max: size}, size.Y/2).Op(gtx.Ops))
	if cur >= 0 {
		k.effortPill.Go(gtx.Now, float32(cur), anim.Quick)
		x := float32(in) + cell*k.effortPill.Get(gtx)
		o := op.Affine(f32.AffineId().Offset(f32.Pt(x, float32(in)))).Push(gtx.Ops)
		pill := image.Rect(0, 0, int(cell), size.Y-2*in)
		paint.FillShape(gtx.Ops, th.Primary, clip.UniformRRect(pill, min(gtx.Dp(20), pill.Dx()/2)).Op(gtx.Ops))
		o.Pop()
	}
	text := func(v string) string {
		if v == "xhigh" {
			return "Extra"
		}
		return chatin.EffortName(v)
	}
	// why: large system text would cut the words, so they all shrink to fit.
	sp, widest := unit.Sp(13.5), 0
	for _, v := range efforts {
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(1<<20, size.Y)}
		widest = max(widest, label(g, th, weight(th.UIFont, font.SemiBold), sp, th.Fg, 1, text(v)).Size.X)
		m.Stop()
	}
	if room := cell - float32(gtx.Dp(6)); float32(widest) > room {
		sp *= unit.Sp(room / float32(widest))
	}
	for i, v := range efforts {
		x0, x1 := in+int(cell*float32(i)), in+int(cell*float32(i+1))
		o := op.Offset(image.Pt(x0, 0)).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Exact(image.Pt(x1-x0, size.Y))
		k.item("effort:"+v).Layout(g, func(gtx C) D {
			semantic.LabelOp(chatin.EffortName(v)).Add(gtx.Ops)
			semantic.SelectedOp(i == cur).Add(gtx.Ops)
			return layout.Center.Layout(gtx, func(gtx C) D {
				if i == cur {
					return label(gtx, th, weight(th.UIFont, font.SemiBold), sp, th.OnPrimary, 1, text(v))
				}
				return label(gtx, th, weight(th.UIFont, font.Medium), sp, th.Muted, 1, text(v))
			})
		})
		o.Pop()
	}
	return D{Size: size}
}

// menuItem is a 52dp row of a menu: the effort glyph or nothing, the name
// with a note under it, and a check on the current one.
func menuItem(gtx C, th *theme.Theme, b *widget.Clickable, which int, value, name, note string, on bool) D {
	return b.Layout(gtx, func(gtx C) D {
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(52))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					if which != 1 {
						return D{}
					}
					return layout.Inset{Right: 12}.Layout(gtx, func(gtx C) D {
						return effortGlyph(gtx, th, effortLevel(value), th.Readable(th.Blue, th.SurfaceElevated))
					})
				}),
				layout.Flexed(1, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 16.5, th.Fg, 1, name) }),
						layout.Rigid(func(gtx C) D {
							if note == "" {
								return D{}
							}
							return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, note)
						}),
					)
				}),
				layout.Rigid(func(gtx C) D {
					if !on {
						return D{}
					}
					return glyph(gtx, icCheck, 18, th.Readable(th.Primary, th.SurfaceElevated))
				}),
			)
		})
		call := m.Stop()
		fill := color.NRGBA{}
		switch {
		case b.Pressed():
			fill = theme.Mix(th.SurfaceElevated, th.Fg, 0.08)
		case on:
			fill = theme.Mix(th.SurfaceElevated, th.Primary, 0.15)
		}
		if fill.A > 0 {
			paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rectangle{Max: d.Size}, gtx.Dp(8)).Op(gtx.Ops))
		}
		call.Add(gtx.Ops)
		return d
	})
}

// setDraft puts s in ed with the caret at its end, where typing goes on.
func setDraft(ed *widget.Editor, s string) {
	ed.SetText(s)
	n := ed.Len()
	ed.SetCaret(n, n)
}
