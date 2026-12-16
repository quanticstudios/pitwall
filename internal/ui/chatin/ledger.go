package chatin

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Ledger's text column: at most LedgerTextMax wide, 28 dp from the pane's
// sides, and at least ledgerTextMin wide before the time and name gutter
// moves from beside the text to above it.
const (
	LedgerTextMax unit.Dp = 768
	ledgerTextMin unit.Dp = 420
	ledgerSidePad unit.Dp = theme.SpaceXL + theme.SpaceXS
)

// LedgerColumn is Ledger's text column in a pane full px wide, centered:
// its left edge x and width w, which the transcript's text and the
// composer card share so their edges line up. gutter is the time and name
// gutter's width in px. outside reports whether the gutter hangs left of
// the column; when the pane is too narrow for that, the column takes the
// pane less its sides and the gutter goes above each row's text.
func LedgerColumn(gtx layout.Context, full, gutter int) (x, w int, outside bool) {
	side := gtx.Dp(ledgerSidePad)
	if full < gtx.Dp(400) {
		side = min(side, max(gtx.Dp(theme.SpaceM), (full-gtx.Dp(260))/2))
	}
	maxW := gtx.Dp(LedgerTextMax)
	if w := min(maxW, full-2*(side+gutter)); gutter > 0 && w >= gtx.Dp(ledgerTextMin) {
		return (full - w) / 2, w, true
	}
	w = max(0, min(maxW, full-2*side))
	return (full - w) / 2, w, false
}

// attachEvents runs the round + attach button and its popover menu.
func (c *Composer) attachEvents(gtx layout.Context, env Env) {
	if c.attachBtn.Clicked(gtx) {
		c.toggle(gtx.Now, &c.attachBtn)
	}
	if !c.menu || c.which != &c.attachBtn {
		return
	}
	if c.click("attach:image").Clicked(gtx) {
		c.setMenu(gtx.Now, false)
		if env.ReadImage != nil {
			c.Reading(env, env.ReadImage)
		}
		gtx.Execute(key.FocusCmd{Tag: &c.ed})
	}
	if c.click("attach:file").Clicked(gtx) {
		c.setMenu(gtx.Now, false)
		c.insertTrigger("@")
		gtx.Execute(key.FocusCmd{Tag: &c.ed})
	}
	if c.click("attach:slash").Clicked(gtx) {
		c.setMenu(gtx.Now, false)
		if strings.TrimSpace(c.Text()) == "" {
			c.ed.Insert("/")
			c.draft.Sync(c.Text())
		}
		gtx.Execute(key.FocusCmd{Tag: &c.ed})
	}
}

// insertTrigger inserts tok (such as "@") at the caret, preceded by a space
// when the character before it is not whitespace, so the popover opens.
func (c *Composer) insertTrigger(tok string) {
	txt := c.Text()
	_, end := c.ed.Selection()
	r := []rune(txt)
	if end > 0 && end <= len(r) && r[end-1] != ' ' && r[end-1] != '\n' && r[end-1] != '\t' {
		c.ed.Insert(" " + tok)
	} else {
		c.ed.Insert(tok)
	}
	c.draft.Sync(c.Text())
}

// attachMenu is the attach popover's rows.
func (c *Composer) attachMenu(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	var kids []layout.FlexChild
	if env.Images && env.ReadImage != nil {
		kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return pointerRow(gtx, func(gtx layout.Context) layout.Dimensions {
				return iconMenuRow(gtx, th, c.click("attach:image"), "image", "Paste image", th.Fg, false)
			})
		}))
	}
	if env.Mentions != nil {
		kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return pointerRow(gtx, func(gtx layout.Context) layout.Dimensions {
				return iconMenuRow(gtx, th, c.click("attach:file"), "file", "Mention file (@)", th.Fg, false)
			})
		}))
	}
	if env.Commands && strings.TrimSpace(c.Text()) == "" {
		kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return pointerRow(gtx, func(gtx layout.Context) layout.Dimensions {
				return iconMenuRow(gtx, th, c.click("attach:slash"), "terminal", "Slash command (/)", th.Fg, false)
			})
		}))
	}
	if len(kids) == 0 {
		kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Left: theme.SpaceS, Right: theme.SpaceS, Top: theme.SpaceXS, Bottom: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return text(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, "Paste an image or type @ for files")
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
}

func pointerRow(gtx layout.Context, w layout.Widget) layout.Dimensions {
	d := w(gtx)
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	pointer.CursorPointer.Add(gtx.Ops)
	return d
}

// ledgerCard is Ledger's floating composer card (.dock .card): 12 dp radius,
// subtle border and shadow, focus ring when focused, taller text area on top,
// round attach + pill pickers + track context meter + round send/stop below.
func (c *Composer) ledgerCard(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	m := op.Record(gtx.Ops)
	c.barY = 0
	d := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { d := c.head(gtx, th, env); c.barY += d.Size.Y; return d }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { d := c.shelf(gtx, th); c.barY += d.Size.Y; return d }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := c.ledgerField(gtx, th, env)
			c.barY += d.Size.Y
			return d
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return c.ledgerBar(gtx, th, env) }),
	)
	c.cardSize = d.Size
	call := m.Stop()

	r := gtx.Dp(theme.RadiusCard)
	rect := image.Rectangle{Max: d.Size}
	kit.Shadow(gtx, rect, r, kit.Floating)
	ring := th.BorderStrong
	if gtx.Focused(&c.ed) {
		glow := gtx.Dp(3)
		glowCol := color.NRGBA{R: th.Primary.R, G: th.Primary.G, B: th.Primary.B, A: 0x24}
		paint.FillShape(gtx.Ops, glowCol, clip.UniformRRect(rect.Inset(-glow), r+glow).Op(gtx.Ops))
		ring = theme.Mix(th.Surface, th.Primary, 0.5)
	}
	paint.FillShape(gtx.Ops, ring, clip.UniformRRect(rect, r).Op(gtx.Ops))
	inner := clip.UniformRRect(rect.Inset(gtx.Dp(1)), max(0, r-gtx.Dp(1)))
	paint.FillShape(gtx.Ops, th.Surface, inner.Op(gtx.Ops))
	cl := inner.Push(gtx.Ops) // the head's rows fill to the rounded edge
	call.Add(gtx.Ops)
	cl.Pop()
	return d
}

// ledgerField is the Ledger card's text area: slightly roomier top padding
// and minimum height, matching the mock's .dock .ta.
func (c *Composer) ledgerField(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	return layout.Inset{Top: theme.SpaceM + theme.Space2XS, Bottom: theme.SpaceXS + theme.Space2XS, Left: theme.SpaceL, Right: theme.SpaceL}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		line := gtx.Sp(c.ed.LineHeight)
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, max(line, gtx.Dp(32)))
		gtx.Constraints.Max.Y = 10 * line
		size := th.Sp(theme.Large)
		if c.ed.Len() == 0 {
			lg := gtx
			lg.Constraints.Min = image.Point{}
			if sug := c.suggestion(env); sug != "" {
				c.suggestHint(lg, th, size, sug)
			} else {
				text(lg, th, th.UIFont, size, th.Muted, placeholder(env))
			}
		}
		d := c.ed.Layout(gtx, th.Shaper, th.UIFont, size, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.Surface, th.Primary, 0.35)))
		c.tokens(gtx, th)
		c.partTokens(gtx, th)
		c.mentionChips(gtx, th)
		c.slashChip(gtx, th, env)
		c.mentionAnchor(image.Pt(gtx.Dp(theme.SpaceL), c.barY+gtx.Dp(theme.SpaceM+theme.Space2XS)))
		c.slash.anchorAt(&c.ed, image.Pt(gtx.Dp(theme.SpaceL), c.barY+gtx.Dp(theme.SpaceM+theme.Space2XS)))
		return d
	})
}

// ledgerBar is Ledger's bottom control row inside the floating card: round
// attach button, round mode icon, model · effort chip, context ring, and
// round 32 dp Send/Stop button.
func (c *Composer) ledgerBar(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	now := gtx.Now
	if ModeOf(env.Snap) == ModeBypass {
		c.bypass = true
	}
	mode := c.mode.show(ModeOf(env.Snap), now)
	modeCol, modeIcon, modeTip := modeLook(th, mode)
	mdl := c.model.show(deref(env.Snap.Model), now)
	eff := c.effort.show(deref(env.Snap.Effort), now)
	label := modelChipLabel(env.Snap.Provider, mdl, eff)
	used, total, metered := Meter(env.Snap.Usage)
	fixed := fixedSettings(env.Snap)
	if c.anchors == nil {
		c.anchors = map[*widget.Clickable]image.Rectangle{}
	}
	rowH := gtx.Dp(36)
	x := gtx.Dp(theme.SpaceS)
	anchor := func(b *widget.Clickable, size image.Point, gap int) {
		y := c.barY + gtx.Dp(theme.Space2XS) + (rowH-size.Y)/2
		c.anchors[b] = image.Rectangle{Min: image.Pt(x, y), Max: image.Pt(x+size.X, y+size.Y)}
		x += size.X + gap
	}
	return layout.Inset{Top: theme.Space2XS, Left: theme.SpaceS, Right: theme.SpaceS, Bottom: theme.SpaceS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, rowH)
		left := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d := c.roundIconButton(gtx, th, &c.attachBtn, "plus", "Attach", pickFg(th))
				c.tip(gtx, th, &c.attachBtn, d.Size, "Attach", false)
				anchor(&c.attachBtn, d.Size, gtx.Dp(theme.SpaceXS))
				return d
			}),
			layout.Rigid(layout.Spacer{Width: theme.SpaceXS}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if fixed || modeUnknown(env.Snap) {
					return layout.Dimensions{}
				}
				d := c.roundIconButton(gtx, th, &c.modeBtn, modeIcon, ModeName(mode), modeCol)
				c.tip(gtx, th, &c.modeBtn, d.Size, modeTip, false)
				anchor(&c.modeBtn, d.Size, gtx.Dp(theme.SpaceXS))
				return d
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if fixed || modeUnknown(env.Snap) {
					return layout.Dimensions{}
				}
				return layout.Spacer{Width: theme.SpaceXS}.Layout(gtx)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if fixed {
					if mdl == "" {
						return layout.Dimensions{}
					}
					s := ModelName(mdl)
					if e := deref(env.Snap.Effort); e != "" {
						s += " · " + EffortName(e)
					}
					return layout.Inset{Left: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return text(gtx, th, medium(th.UIFont), th.Sp(theme.Small), th.Muted, s)
					})
				}
				d := c.pick(gtx, th, &c.modelBtn, "", label, th.Fg, true)
				c.tip(gtx, th, &c.modelBtn, d.Size, "Model and settings", false)
				anchor(&c.modelBtn, d.Size, 0)
				return d
			}),
		}
		chips := func(gtx layout.Context) layout.Dimensions {
			defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
			gtx.Constraints.Min.X = 0
			d := layout.Flex{Alignment: layout.Middle}.Layout(gtx, left...)
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, d.Size.Y)}
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, chips),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if metered {
					return c.meter(gtx, th, used, total)
				}
				if win, ok := meterWindow(env.Snap.Usage); ok {
					return c.meterUnknown(gtx, th, win)
				}
				return layout.Dimensions{}
			}),
			layout.Rigid(layout.Spacer{Width: theme.SpaceXS}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if b := c.button(env); b != ButtonQueue && b != ButtonSteer {
					return layout.Dimensions{}
				}
				return layout.Inset{Right: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					d := c.ledgerGhostStop(gtx, th)
					c.tip(gtx, th, &c.stopBtn, d.Size, "Stop (Esc)", true)
					return d
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				b := c.button(env)
				d := c.ledgerSend(gtx, th, b)
				c.tip(gtx, th, &c.sendBtn, d.Size, sendTip(env, b), true)
				return d
			}),
		)
	})
}

// roundIconButton is a 28 dp circular icon button for the control row.
func (c *Composer) roundIconButton(gtx layout.Context, th *theme.Theme, b *widget.Clickable, icon, label string, col color.NRGBA) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return kit.Clickable(gtx, b, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(label).Add(gtx.Ops)
		s, is := gtx.Dp(28), gtx.Dp(15)
		rect := image.Rectangle{Max: image.Pt(s, s)}
		if gtx.Focused(b) {
			kit.FocusRing(gtx, th, rect, s/2)
		}
		fill := theme.Transparent
		switch {
		case b.Pressed():
			fill = th.Pressed
		case b.Hovered() || b == c.which && c.menu:
			fill = th.Hover
		}
		if fill.A > 0 {
			paint.FillShape(gtx.Ops, fill, clip.UniformRRect(rect, s/2).Op(gtx.Ops))
		}
		o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
		sidebar.Icon(gtx, icon, is, col)
		o.Pop()
		defer clip.Rect(rect).Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: rect.Max}
	})
}

// ledgerSend is Ledger's 32 dp circular Send/Stop button (.dock .send).
func (c *Composer) ledgerSend(gtx layout.Context, th *theme.Theme, b Button) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return c.sendBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		s := gtx.Dp(32)
		rect := image.Rectangle{Max: image.Pt(s, s)}
		fill, fg := th.SurfaceElevated, th.Muted
		switch b {
		case ButtonStop:
			fill, fg = th.Fg, th.Bg
			semantic.LabelOp("Stop").Add(gtx.Ops)
		case ButtonQueue:
			fill, fg = th.Primary, th.OnPrimary
			semantic.LabelOp("Queue").Add(gtx.Ops)
		case ButtonSteer:
			fill, fg = th.Primary, th.OnPrimary
			semantic.LabelOp("Steer").Add(gtx.Ops)
		case ButtonSave:
			fill, fg = th.Primary, th.OnPrimary
			semantic.LabelOp("Save").Add(gtx.Ops)
		case ButtonSend:
			fill, fg = th.Primary, th.OnPrimary
			semantic.LabelOp("Send").Add(gtx.Ops)
		default:
			semantic.LabelOp("Send").Add(gtx.Ops)
		}
		live := b != ButtonSendOff
		switch {
		case c.sendBtn.Pressed() && live:
			fill = theme.Mix(fill, th.Bg, 0.2)
		case c.sendBtn.Hovered() && live:
			fill = theme.Mix(fill, th.Fg, 0.12)
		}
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(rect, s/2).Op(gtx.Ops))
		is := gtx.Dp(14)
		o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
		switch b {
		case ButtonStop:
			stopSquare(gtx, is, fg)
		case ButtonQueue:
			sidebar.Icon(gtx, "list-plus", is, fg)
		case ButtonSave:
			sidebar.Icon(gtx, "check", is, fg)
		default:
			sidebar.Icon(gtx, "arrow-up", is, fg)
		}
		o.Pop()
		if live {
			defer clip.Rect(rect).Push(gtx.Ops).Pop()
			pointer.CursorPointer.Add(gtx.Ops)
		}
		return layout.Dimensions{Size: rect.Max}
	})
}

func (c *Composer) ledgerGhostStop(gtx layout.Context, th *theme.Theme) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return c.stopBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Stop").Add(gtx.Ops)
		s := gtx.Dp(28)
		fill, fg := theme.Transparent, th.Muted
		switch {
		case c.stopBtn.Pressed():
			fill, fg = th.Pressed, th.Fg
		case c.stopBtn.Hovered():
			fill, fg = th.Hover, th.Fg
		}
		if fill.A > 0 {
			paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rectangle{Max: image.Pt(s, s)}, s/2).Op(gtx.Ops))
		}
		is := gtx.Dp(14)
		o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
		stopSquare(gtx, is, fg)
		o.Pop()
		defer clip.Rect{Max: image.Pt(s, s)}.Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: image.Pt(s, s)}
	})
}

// ledgerStatus is the composer's top status line: a transient note, a
// waiting state, the agent's live spinner row, or "Working…" with elapsed
// time while a turn runs without one. start is non-zero only for the
// fallback, so statusRow knows when to tick its clock.
func ledgerStatus(s *session.Snapshot, note string, noteOK bool, now time.Time) (icon, msg, tone string, start time.Time) {
	if note != "" {
		if noteOK {
			return "", note, "muted", time.Time{}
		}
		return "circle-alert", note, "red", time.Time{}
	}
	if s == nil {
		return "", "", "", time.Time{}
	}
	switch {
	case len(s.PendingApprovals) > 0:
		return "clock", "Waiting for approval", "yellow", time.Time{}
	case len(s.PendingUserInputs) > 0:
		return "clock", "Waiting for answer", "yellow", time.Time{}
	case s.PlanApproval != nil:
		return "clock", "Waiting for plan review", "yellow", time.Time{}
	case s.UsageLimit != nil:
		return "circle-alert", "Usage limit reached", "yellow", time.Time{}
	case s.Busy():
		// The agent's own spinner row, such as "Nesting… 9s · ↓ 232 tokens", says more than ours.
		for _, it := range s.Live {
			if it.ID == session.LiveStatus && it.TurnID != nil && it.Text != "" {
				return "clock", it.Text, "muted", time.Time{}
			}
		}
		start = busyStart(s)
		if !start.IsZero() && !now.IsZero() {
			if took := now.Sub(start); took >= time.Second {
				return "clock", "Working… " + workDuration(took), "muted", start
			}
		}
		return "clock", "Working…", "muted", start
	}
	return "", "", "", time.Time{}
}

// busyStart is when s's running turn started, zero if unknown.
func busyStart(s *session.Snapshot) time.Time {
	if s == nil {
		return time.Time{}
	}
	for i := len(s.Turns) - 1; i >= 0; i-- {
		t := &s.Turns[i]
		if t.State != session.TurnRunning {
			continue
		}
		if at := parseStamp(t.StartedAt); !at.IsZero() {
			return at
		}
		for j := range s.Content {
			if s.Content[j].TurnID != nil && *s.Content[j].TurnID == t.ID {
				if at := itemStamp(&s.Content[j]); !at.IsZero() {
					return at
				}
			}
		}
		break
	}
	if n := len(s.Content); n > 0 {
		if s.Content[n-1].Kind == session.KindUserPrompt {
			if at := itemStamp(&s.Content[n-1]); !at.IsZero() {
				return at
			}
		} else {
			first := n - 1
			for first > 0 && s.Content[first-1].Kind != session.KindUserPrompt {
				first--
			}
			if at := itemStamp(&s.Content[first]); !at.IsZero() {
				return at
			}
		}
	}
	return parseStamp(s.UpdatedAt)
}

func parseStamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func itemStamp(it *session.Item) time.Time {
	if t := parseStamp(it.CreatedAt); !t.IsZero() {
		return t
	}
	return parseStamp(it.UpdatedAt)
}

// workDuration formats an elapsed turn duration as 13s, 2m 05s, or 1h 05m.
func workDuration(d time.Duration) string {
	s := max(0, int(d/time.Second))
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh %02dm", s/3600, s/60%60)
}

// statusRow is the card's top line: the waiting or working state, or the
// agent's own spinner row, such as "Nesting… 9s · ↓ 232 tokens"; nothing
// while the agent is idle. Ledger puts the composer's note there too;
// Column keeps it under the card.
func (c *Composer) statusRow(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	note, ok := "", false
	if env.Ledger {
		note, ok = c.note, c.noteOK
	}
	ic, msg, tone, start := ledgerStatus(env.Snap, note, ok, gtx.Now)
	if msg == "" {
		return layout.Dimensions{}
	}
	w, h := gtx.Constraints.Max.X, gtx.Dp(28)
	col := th.Muted
	switch tone {
	case "yellow":
		col = th.Readable(th.Yellow, th.Surface)
	case "red":
		col = th.Readable(th.Red, th.Surface)
	}
	spinner := tone == "muted" && ic == "clock" && env.Snap.Busy()
	if spinner && !start.IsZero() && !gtx.Now.IsZero() {
		next := start.Add((max(0, gtx.Now.Sub(start))/time.Second + 1) * time.Second)
		if minAt := gtx.Now.Add(100 * time.Millisecond); next.Before(minAt) {
			next = minAt
		}
		gtx.Execute(op.InvalidateCmd{At: next})
	}
	lg := gtx
	lg.Constraints = layout.Constraints{Max: image.Pt(max(0, w-2*gtx.Dp(theme.SpaceM)), h)}
	o := op.Offset(image.Pt(gtx.Dp(theme.SpaceM), 0)).Push(gtx.Ops)
	var ws []layout.Widget
	switch {
	case spinner:
		ws = append(ws, func(gtx layout.Context) layout.Dimensions {
			return spinRing(gtx, gtx.Dp(12), th.Border, th.Readable(th.Primary, th.Surface))
		})
	case ic != "":
		ws = append(ws, func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, ic, gtx.Dp(12), col) })
	}
	ws = append(ws, func(gtx layout.Context) layout.Dimensions {
		return text(gtx, th, th.UIFont, th.Sp(theme.Small), col, msg)
	})
	row(lg, gtx.Dp(theme.SpaceS), h, ws...)
	o.Pop()
	return layout.Dimensions{Size: image.Pt(w, h)}
}
