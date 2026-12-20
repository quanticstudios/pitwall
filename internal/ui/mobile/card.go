package mobile

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// cardState is the card of what the open tab asks, kept while the tab
// asks the same thing, so typing survives a new list.
type cardState struct {
	key                              string
	detail                           layout.List
	scroll                           layout.List
	allow, deny, desktop, openScreen widget.Clickable
	reqs                             []*reqState
	busy                             bool
	note                             string
	bad                              bool
	questionBtns                     []widget.Clickable
	other                            widget.Editor
	otherBox                         widget.Clickable
	submit, otherSend                widget.Clickable
	qBack, qNext                     widget.Clickable
	draft                            string // the box's text when the terminal question came
}

// reqState is one of a chat tab's requests: an approval, a plan or a
// question, answered by its id.
type reqState struct {
	allow, session, deny, send widget.Clickable
	back, next                 widget.Clickable
	chips                      []widget.Clickable // per question step pill
	step                       int                // current question shown on multi-question cards
	tuiStep                    int                // last step synced from remote.Request.Step, -1 none
	reason                     widget.Editor
	reasonBox                  widget.Clickable
	opts                       [][]widget.Clickable // per question
	picked                     [][]string           // per question, the options tapped
	texts                      []widget.Editor
	textBoxes                  []widget.Clickable
	draft                      string // the box's text when the request came
	sent                       string // the answers, once sent: the card shows them
}

func cardKey(t remote.Tab) string {
	ids := make([]string, len(t.Requests))
	for i, r := range t.Requests {
		ids[i] = r.ID
	}
	qid := ""
	if t.Question != nil {
		qid = t.Question.ID
	}
	return fmt.Sprintf("%s|%d|%s|%s|%s|%s", t.Pane, t.At, t.State, strings.Join(ids, ","), qid, t.AllowBlocked)
}

// askCard is the card above the composer while the tab asks something:
// the command in view with Deny and Allow, a chat tab's approvals, plans
// and questions, or where to answer what the phone cannot.
func (c *chatView) askCard(gtx C, th *theme.Theme, env chatEnv) D {
	k, t := &c.card, env.Tab
	if key := cardKey(t); key != k.key {
		*k = cardState{key: key, detail: layout.List{Axis: layout.Vertical}, scroll: layout.List{Axis: layout.Vertical}, draft: c.cmp.ed.Text()}
		if t.Question != nil {
			k.questionBtns = make([]widget.Clickable, len(t.Question.Options))
		}
		for _, r := range t.Requests {
			rs := &reqState{
				tuiStep:   -1,
				chips:     make([]widget.Clickable, len(r.Questions)),
				picked:    make([][]string, len(r.Questions)),
				texts:     make([]widget.Editor, len(r.Questions)),
				textBoxes: make([]widget.Clickable, len(r.Questions)),
				opts:      make([][]widget.Clickable, len(r.Questions)),
				draft:     c.cmp.ed.Text(),
			}
			for i, q := range r.Questions {
				rs.opts[i] = make([]widget.Clickable, len(q.Options))
			}
			k.reqs = append(k.reqs, rs)
		}
	}
	for i, r := range t.Requests {
		if i < len(k.reqs) && r.Kind == "input" {
			syncReqState(k.reqs[i], r)
		}
	}
	done := func(msg string) func(error) {
		return func(err error) {
			k.busy = false
			if err != nil {
				k.note, k.bad = err.Error(), true
				return
			}
			k.note, k.bad = msg, false
		}
	}
	answer := func(allow bool) {
		k.busy = true
		pane, at := t.Pane, t.At
		env.Do(func(ctx context.Context, api chatAPI) error { return api.Answer(ctx, pane, at, allow) },
			done(map[bool]string{true: "Allowed.", false: "Denied."}[allow]))
	}
	if k.allow.Clicked(gtx) && !k.busy && env.Online && t.AllowBlocked == "" {
		answer(true)
	}
	if k.deny.Clicked(gtx) && !k.busy && env.Online {
		answer(false)
	}

	if k.desktop.Clicked(gtx) && !k.busy && env.Online && env.OpenDesktop != nil {
		k.busy = true
		env.OpenDesktop(done("Opened on desktop."))
	}
	live := !k.busy && env.Online
	agent := agentName(t.Agent)
	if agent == "" {
		agent = "The agent"
	}
	var w []layout.Widget
	if t.Question != nil {
		w = append(w, c.terminalQuestion(gtx, th, env, done)...)
	} else if len(t.Requests) > 0 {
		for i, r := range t.Requests {
			if i < len(k.reqs) {
				w = append(w, c.request(gtx, th, env, r, k.reqs[i], agent, done)...)
			}
		}
	} else {
		head := agent + " asks"
		switch t.State {
		case "pending-approval":
			head = agent + " wants to run"
		case "plan-ready":
			head = agent + " has a plan"
		case "error":
			head = agent + " stopped"
		}
		w = append(w, cardHead(th, head))
		switch {
		case t.Detail == "":
		case t.State == "pending-approval": // what it wants to run
			w = append(w, gap(10), func(gtx C) D {
				gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, gtx.Dp(220))
				return k.detail.Layout(gtx, 1, func(gtx C, _ int) D { return pre(gtx, th, t.Detail, 0) })
			})
		default: // a question, a plan or an error, in words
			w = append(w, gap(8), func(gtx C) D { return label(gtx, th, th.UIFont, 16, th.Fg, 8, t.Detail) })
		}
		switch {
		case t.Answer && t.AllowBlocked != "":
			w = append(w, gap(10), func(gtx C) D { return label(gtx, th, th.UIFont, 13.5, th.Muted, 0, t.AllowBlocked) }, gap(12), func(gtx C) D {
				return twoButtons(gtx, th, &k.deny, "Deny", &k.desktop, "Open on desktop", live)
			})
		case t.Answer:
			w = append(w, gap(12), func(gtx C) D {
				return twoButtons(gtx, th, &k.deny, "Deny", &k.allow, "Allow", live)
			})
			if k.note == "" {
				k.note = "Always allow is on the desktop sidebar."
			}
		case t.State == "awaiting-input" && t.Reply:
			if k.note == "" {
				k.note = "Type your answer below."
			}
		case t.State == "plan-ready":
			if k.note == "" {
				k.note = "Answer the plan in its tab or from the sidebar."
			}
		default:
			if screenAction(env) {
				if k.openScreen.Clicked(gtx) {
					c.scr.show()
				}
				w = append(w, gap(12), func(gtx C) D { return cardButton(gtx, th, &k.openScreen, true, true, "Open screen") })
				if k.note == "" {
					k.note = "Its screen shows a menu."
				}
			} else if k.note == "" {
				k.note = "Its screen shows a menu: answer it on the desktop."
			}
		}
	}
	qCard := isQuestionCard(t)
	if k.note != "" {
		col := th.Muted
		if k.bad {
			col = th.Readable(th.Red, th.SurfaceSecondary)
		}
		noteIn := layout.Inset{}
		if qCard {
			noteIn = layout.Inset{Left: 12, Right: 12}
		}
		w = append(w, gap(10), func(gtx C) D {
			return noteIn.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 13.5, col, 0, sentence(k.note))
			})
		})
	}
	return layout.Inset{Left: 14, Right: 14, Bottom: 4, Top: 6}.Layout(gtx, func(gtx C) D {
		ring := theme.Mix(th.SurfaceSecondary, th.Yellow, 0.35)
		pad := layout.UniformInset(14)
		if qCard {
			ring = color.NRGBA{}
			pad = layout.Inset{Left: 6, Right: 6, Top: 14, Bottom: 8}
		}
		if gtx.Constraints.Max.Y > 0 {
			gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, max(gtx.Dp(180), gtx.Constraints.Max.Y*52/100))
		}
		return box(gtx, th.SurfaceSecondary, ring, 22, pad, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			k.scroll.Axis = layout.Vertical
			return k.scroll.Layout(gtx, len(w), func(gtx C, i int) D {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return w[i](gtx)
			})
		})
	})
}

// isQuestionCard reports whether t's ask card is a pure question card
// (AskUserQuestion or a Codex/Claude terminal question).
func isQuestionCard(t remote.Tab) bool {
	if t.Question != nil {
		return true
	}
	return len(t.Requests) > 0 && !slices.ContainsFunc(t.Requests, func(r remote.Request) bool { return r.Kind != "input" })
}

// cardHead is the card's title with the alert icon in yellow.
func cardHead(th *theme.Theme, s string) layout.Widget {
	return func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return glyph(gtx, icAlert, 20, th.Yellow) }),
			layout.Rigid(layout.Spacer{Width: 9}.Layout),
			layout.Flexed(1, func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.SemiBold), 16, th.Fg, 2, s) }),
		)
	}
}

// pre is text the agent wants to run, in mono on the background.
func pre(gtx C, th *theme.Theme, s string, lines int) D {
	return box(gtx, th.Bg, th.BorderSubtle, theme.RadiusPopover, layout.Inset{Left: 12, Right: 12, Top: 10, Bottom: 10}, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return widget.Label{MaxLines: lines, Truncator: "…", LineHeight: 19.5, LineHeightScale: 1}.Layout(gtx, th.Shaper, th.MonoFont, 13.5, mdview.Detab(s), colorOp(gtx, th.Fg))
	})
}

// twoButtons is a row of two equal 48dp buttons, the right one primary.
func twoButtons(gtx C, th *theme.Theme, a *widget.Clickable, al string, b *widget.Clickable, bl string, live bool) D {
	return layout.Flex{}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D { return cardButton(gtx, th, a, false, live, al) }),
		layout.Rigid(layout.Spacer{Width: 10}.Layout),
		layout.Flexed(1, func(gtx C) D { return cardButton(gtx, th, b, true, live, bl) }),
	)
}

// cardButton is a 44dp pill button as wide as it is given: primary blue,
// or a neutral one on SurfaceElevated.
func cardButton(gtx C, th *theme.Theme, c *widget.Clickable, primary, live bool, s string) D {
	draw := func(gtx C) D {
		size := image.Pt(gtx.Constraints.Min.X, gtx.Dp(44))
		fill, fg := th.SurfaceElevated, th.Fg
		if primary {
			fill, fg = th.Primary, th.OnPrimary
		}
		if c.Pressed() {
			fill = theme.Mix(fill, th.Fg, 0.16)
		}
		r := gtx.Dp(20)
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rectangle{Max: size}, r).Op(gtx.Ops))
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints.Min = image.Point{}
		d := label(g, th, weight(th.UIFont, font.SemiBold), 15, fg, 1, s)
		call := m.Stop()
		o := op.Offset(image.Pt((size.X-d.Size.X)/2, (size.Y-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return D{Size: size}
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.5).Pop()
		return draw(gtx)
	}
	return c.Layout(gtx, draw)
}

// sessionOffered is whether r's card has Allow for this session: an
// approval whose prompt offers it, not a plan.
func sessionOffered(r remote.Request) bool { return r.Kind == "approval" && !r.NoSession }

// request is a chat tab's approval, plan or question, as the page shows it.
func (c *chatView) request(gtx C, th *theme.Theme, env chatEnv, r remote.Request, rs *reqState, agent string, done func(string) func(error)) []layout.Widget {
	k := &c.card
	chat := env.Tab.Pane
	if r.Kind != "input" {
		head := agent + " wants to run"
		if r.Kind == "plan" {
			head = agent + " has a plan"
		}
		w := []layout.Widget{cardHead(th, head)}
		if cmd := strings.Trim(strings.Join([]string{r.Tool, r.Command}, ": "), ": "); cmd != "" {
			w = append(w, gap(10), func(gtx C) D { return pre(gtx, th, cmd, 8) })
		}
		if r.Path != "" {
			w = append(w, gap(6), func(gtx C) D { return label(gtx, th, th.MonoFont, 13.5, th.Muted, 2, r.Path) })
		}
		if r.Detail != "" {
			w = append(w, gap(8), func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 10, r.Detail) })
		}
		approve := func(decision, msg string) {
			k.busy = true
			reason := ""
			if decision == "deny" {
				reason = strings.TrimSpace(rs.reason.Text())
			}
			id := r.ID
			env.Do(func(ctx context.Context, api chatAPI) error { return api.Approve(ctx, chat, id, decision, reason) }, done(msg))
		}
		if rs.allow.Clicked(gtx) && !k.busy && env.Online {
			approve("allow", "Allowed.")
		}
		if rs.session.Clicked(gtx) && !k.busy && env.Online && sessionOffered(r) {
			approve("allow-session", "Allowed for this session.")
		}
		if rs.deny.Clicked(gtx) && !k.busy && env.Online {
			approve("deny", "Denied.")
		}
		live := !k.busy && env.Online
		allow, deny, hint := "Allow", "Deny", "Reason to deny (optional)"
		if r.Kind == "plan" {
			allow, deny, hint = "Approve", "Keep planning", "What to change (optional)"
		}
		w = append(w, gap(12), func(gtx C) D { return cardField(gtx, th, &rs.reason, &rs.reasonBox, hint) },
			gap(10), func(gtx C) D { return twoButtons(gtx, th, &rs.deny, deny, &rs.allow, allow, live) })
		if sessionOffered(r) {
			w = append(w, gap(10), func(gtx C) D { return cardButton(gtx, th, &rs.session, false, live, "Allow for this session") })
		}
		return w
	}
	var w []layout.Widget
	live := !k.busy && env.Online
	answered := func() []layout.Widget {
		return append(w, func(gtx C) D {
			return layout.Inset{Left: 12, Right: 12, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 15, th.Muted, 2, "Answered: "+rs.sent)
			})
		})
	}
	if rs.sent != "" {
		return answered()
	}
	first := len(w)
	qs := r.Questions
	if len(qs) == 0 {
		return w
	}
	rs.step = min(max(rs.step, 0), len(qs)-1)
	i := rs.step
	q := qs[i]
	if len(qs) > 1 {
		var chips []layout.Widget
		for si, sq := range qs {
			if si < len(rs.chips) && rs.chips[si].Clicked(gtx) {
				rs.step = si
				k.note, k.bad = "", false
			}
			lbl := strings.TrimSpace(sq.Header)
			if lbl == "" {
				if si == rs.step {
					lbl = fmt.Sprintf("Question %d of %d", si+1, len(qs))
				} else {
					lbl = fmt.Sprintf("Question %d", si+1)
				}
			}
			ans := rs.answeredAt(si)
			if ans {
				lbl = "✓ " + lbl
			}
			cur := si == rs.step
			chips = append(chips, func(gtx C) D { return stepPill(gtx, th, &rs.chips[si], lbl, cur, ans) })
		}
		w = append(w, func(gtx C) D {
			return layout.Inset{Left: 12, Right: 12, Bottom: 4}.Layout(gtx, func(gtx C) D {
				return wrap(gtx, 6, chips)
			})
		})
	} else {
		hdr := strings.TrimSpace(q.Header)
		if hdr == "" {
			hdr = agent + " asks"
		}
		w = append(w, func(gtx C) D {
			return layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, hdr)
			})
		})
	}
	prompt := q.Prompt
	if prompt == "" {
		prompt = q.Header
	}
	w = append(w, func(gtx C) D {
		return layout.Inset{Left: 12, Right: 12, Top: 4, Bottom: 8}.Layout(gtx, func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, font.SemiBold), 16, th.Fg, 0, prompt)
		})
	})
	if len(q.Options) > 0 {
		preview := ""
		for j, o := range q.Options {
			if rs.opts[i][j].Clicked(gtx) && rs.sent == "" && live {
				rs.tap(i, q, o.Label)
				k.note, k.bad = "", false
				if !q.Multi {
					if i == len(qs)-1 && rs.complete() {
						c.sendInput(env, r, rs, done)
					} else if i < len(qs)-1 {
						rs.step = rs.nextStep(i)
					} else if o := rs.open(); o >= 0 {
						rs.step = o
					}
				}
			}
			on := slices.Contains(rs.picked[i], o.Label)
			if o.Preview != "" && (preview == "" || on) {
				preview = o.Preview
			}
			opt, idx, sel := o, j, on
			w = append(w, func(gtx C) D {
				return questionOptionRow(gtx, th, &rs.opts[i][idx], sel, q.Multi, live, opt.Label, opt.Description)
			})
		}
		if preview != "" {
			p := strings.TrimRight(preview, "\n")
			w = append(w, gap(6), func(gtx C) D {
				return layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
					return pre(gtx, th, p, 0)
				})
			})
		}
	}
	if len(q.Options) == 0 {
		w = append(w, gap(6), func(gtx C) D {
			return layout.Inset{Left: 8, Right: 8}.Layout(gtx, func(gtx C) D {
				return cardField(gtx, th, &rs.texts[i], &rs.textBoxes[i], "Answer")
			})
		})
	}
	if rs.back.Clicked(gtx) && rs.step > 0 {
		rs.step--
		k.note, k.bad = "", false
	}
	if rs.next.Clicked(gtx) {
		if !rs.answeredAt(rs.step) {
			k.note, k.bad = "Pick or type an answer.", true
		} else {
			k.note, k.bad = "", false
			rs.step = rs.nextStep(rs.step)
		}
	}
	if rs.send.Clicked(gtx) && live {
		c.sendInput(env, r, rs, done)
	}
	if rs.sent != "" { // sent this frame: no flash of the questions
		w = w[:first]
		return answered()
	}
	last := rs.step == len(qs)-1
	needAction := len(qs) > 1 || q.Multi || len(q.Options) == 0
	if needAction {
		btnWrap := func(inner layout.Widget) layout.Widget {
			return func(gtx C) D {
				return layout.Inset{Left: 6, Right: 6, Top: 8}.Layout(gtx, inner)
			}
		}
		switch {
		case len(qs) > 1 && rs.step > 0 && last:
			w = append(w, btnWrap(func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D { return cardButton(gtx, th, &rs.back, false, !k.busy, "Back") }),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Flexed(1, func(gtx C) D { return cardButton(gtx, th, &rs.send, true, live, "Send") }),
				)
			}))
		case len(qs) > 1 && rs.step > 0:
			w = append(w, btnWrap(func(gtx C) D { return twoButtons(gtx, th, &rs.back, "Back", &rs.next, "Next", !k.busy) }))
		case len(qs) > 1:
			w = append(w, btnWrap(func(gtx C) D { return cardButton(gtx, th, &rs.next, true, !k.busy, "Next") }))
		default:
			w = append(w, btnWrap(func(gtx C) D { return cardButton(gtx, th, &rs.send, true, live, "Send") }))
		}
	}
	return w
}

// syncReqState resizes rs to match r.Questions and follows a live TUI's
// step/answers when r.Step is reported.
func syncReqState(rs *reqState, r remote.Request) {
	n := len(r.Questions)
	for len(rs.picked) < n {
		i := len(rs.picked)
		rs.picked = append(rs.picked, nil)
		rs.texts = append(rs.texts, widget.Editor{})
		rs.opts = append(rs.opts, make([]widget.Clickable, len(r.Questions[i].Options)))
		rs.chips = append(rs.chips, widget.Clickable{})
	}
	if len(rs.picked) > n {
		rs.picked, rs.texts, rs.opts, rs.chips = rs.picked[:n], rs.texts[:n], rs.opts[:n], rs.chips[:n]
	}
	for i, q := range r.Questions {
		if len(rs.opts[i]) != len(q.Options) {
			rs.opts[i] = make([]widget.Clickable, len(q.Options))
		}
	}
	if r.Step != nil && n > 0 {
		sStep := min(max(*r.Step, 0), n-1)
		if sStep != rs.tuiStep {
			rs.tuiStep = sStep
			rs.step = sStep
		}
		for i, q := range r.Questions {
			if vals := r.Answered[q.ID]; len(vals) > 0 && len(rs.picked[i]) == 0 && strings.TrimSpace(rs.texts[i].Text()) == "" {
				rs.picked[i] = slices.Clone(vals)
			}
		}
	}
	if n > 0 && rs.step >= n {
		rs.step = n - 1
	}
}

func (rs *reqState) answeredAt(i int) bool {
	if i < 0 || i >= len(rs.picked) {
		return false
	}
	return len(rs.picked[i]) > 0 || strings.TrimSpace(rs.texts[i].Text()) != ""
}

func (rs *reqState) nextStep(i int) int {
	for j := i + 1; j < len(rs.picked); j++ {
		if !rs.answeredAt(j) {
			return j
		}
	}
	if i+1 < len(rs.picked) {
		return i + 1
	}
	return i
}

// stepPill is a clickable step header pill on a multi-question card,
// padded to a 44dp touch height while keeping the compact pill look.
func stepPill(gtx C, th *theme.Theme, c *widget.Clickable, s string, current, done bool) D {
	return c.Layout(gtx, func(gtx C) D {
		m := op.Record(gtx.Ops)
		d := stepPillFace(gtx, th, s, current, done, c.Pressed())
		call := m.Stop()
		h := max(d.Size.Y, gtx.Dp(44))
		o := op.Offset(image.Pt(0, (h-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return D{Size: image.Pt(d.Size.X, h)}
	})
}

func stepPillStatic(gtx C, th *theme.Theme, s string, current, done bool) D {
	return stepPillFace(gtx, th, s, current, done, false)
}

func stepPillFace(gtx C, th *theme.Theme, s string, current, done, pressed bool) D {
	m := op.Record(gtx.Ops)
	d := layout.Inset{Left: 12, Right: 12, Top: 6, Bottom: 6}.Layout(gtx, func(gtx C) D {
		fg, f := th.Muted, th.UIFont
		if current {
			fg, f = th.Fg, weight(th.UIFont, font.SemiBold)
		} else if done {
			fg = th.Fg
		}
		return label(gtx, th, f, 13.5, fg, 1, s)
	})
	call := m.Stop()
	fill, ring := th.Bg, th.BorderSubtle
	if current {
		fill, ring = th.SelectedBg, theme.Mix(th.SelectedBg, th.Primary, 0.55)
	} else if done {
		fill = th.SurfaceSecondary
	}
	if pressed {
		fill = theme.Mix(fill, th.Fg, 0.14)
	}
	r := d.Size.Y / 2
	paint.FillShape(gtx.Ops, ring, clip.UniformRRect(image.Rectangle{Max: d.Size}, r).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rectangle{Max: d.Size}.Inset(1), max(0, r-1)).Op(gtx.Ops))
	call.Add(gtx.Ops)
	return d
}

// tap picks option label of question i: a multiSelect question toggles
// it; a single-select one takes it alone, and the typed text goes, so the
// card shows what it sends.
func (rs *reqState) tap(i int, q session.Question, label string) {
	if q.Multi {
		if j := slices.Index(rs.picked[i], label); j >= 0 {
			rs.picked[i] = slices.Delete(rs.picked[i], j, j+1)
		} else {
			rs.picked[i] = append(rs.picked[i], label)
		}
		return
	}
	rs.picked[i] = []string{label}
	rs.texts[i].SetText("")
}

// open is the first question with neither a pick nor typed text, -1 for
// none.
func (rs *reqState) open() int {
	for i := range rs.picked {
		if len(rs.picked[i]) == 0 && strings.TrimSpace(rs.texts[i].Text()) == "" {
			return i
		}
	}
	return -1
}

// complete is whether every question has an answer.
func (rs *reqState) complete() bool { return len(rs.picked) > 0 && rs.open() < 0 }

// answers are the card's answers by question id: a single-select
// question's typed text instead of its pick, a multiSelect one's after
// its picks.
func (rs *reqState) answers(r remote.Request) map[string][]string {
	out := map[string][]string{}
	for i, q := range r.Questions {
		v := slices.Clone(rs.picked[i])
		if t := strings.TrimSpace(rs.texts[i].Text()); t != "" {
			if !q.Multi {
				v = nil
			}
			v = append(v, t)
		}
		out[q.ID] = v
	}
	return out
}

// sendInput answers request r with its card's answers once every
// question has one. The card shows them at once, and its questions come
// back with a note when the answer fails.
func (c *chatView) sendInput(env chatEnv, r remote.Request, rs *reqState, done func(string) func(error)) {
	k := &c.card
	if k.busy || rs.sent != "" || !env.Online {
		return
	}
	if !rs.complete() {
		k.note, k.bad = "Answer every question.", true
		return
	}
	answers := rs.answers(r)
	var shown []string
	for _, q := range r.Questions {
		shown = append(shown, answers[q.ID]...)
	}
	k.busy, rs.sent = true, strings.Join(shown, ", ")
	chat, id, finish := env.Tab.Pane, r.ID, done("")
	env.Do(func(ctx context.Context, api chatAPI) error { return api.Input(ctx, chat, id, answers) }, func(err error) {
		if err != nil {
			rs.sent = ""
		}
		finish(err)
	})
}

// untyped reports whether q takes no typed answer, as the folder trust
// card: the box's text never answers it.
func untyped(q session.Question) bool { return q.AllowCustomAnswer != nil && !*q.AllowCustomAnswer }

// answerFromBox takes the box's text as the answer to what the tab asks:
// a terminal question's typed row, or the open question of the newest of
// a chat tab's requests while it asks nothing else. A draft the box held
// before the question came, a slash command or an image never answers.
// It reports whether the text was taken.
func (c *chatView) answerFromBox(env chatEnv, text string, image bool) bool {
	k, t := &c.card, env.Tab
	if image || strings.TrimSpace(text) == "" || chatin.SlashCommand(text) || k.busy || !env.Online {
		return false
	}
	if q := t.Question; q != nil {
		if !q.Other || text == k.draft {
			return false
		}
		k.busy = true
		pane, id := t.Pane, q.ID
		env.Do(func(ctx context.Context, api chatAPI) error {
			a, ok := api.(interface {
				Question(context.Context, string, string, int, string) error
			})
			if !ok {
				return errors.New("questions are unavailable")
			}
			return a.Question(ctx, pane, id, -2, text)
		}, func(err error) {
			k.busy = false
			if err != nil {
				k.note, k.bad = err.Error(), true
			}
		})
		return true
	}
	n := len(t.Requests)
	if n == 0 || n != len(k.reqs) || slices.ContainsFunc(t.Requests, func(r remote.Request) bool { return r.Kind != "input" }) {
		return false
	}
	r, rs := t.Requests[n-1], k.reqs[n-1]
	if rs.sent != "" || text == rs.draft || len(r.Questions) == 0 || slices.ContainsFunc(r.Questions, untyped) {
		return false
	}
	i := rs.step
	if i < 0 || i >= len(r.Questions) {
		i = rs.open()
	}
	if i < 0 {
		i = len(r.Questions) - 1
	}
	rs.texts[i].SetText(strings.TrimSpace(text))
	if rs.complete() {
		c.sendInput(env, r, rs, func(string) func(error) {
			return func(err error) {
				k.busy = false
				if err != nil {
					k.note, k.bad = err.Error(), true
				}
			}
		})
	} else {
		rs.step = rs.nextStep(i)
	}
	return true
}

// questionOptionRow draws one grouped option row inside a question card:
// radio or checkbox on the left, title with optional description under it,
// and a yellow star at the right when the option is recommended.
func questionOptionRow(gtx C, th *theme.Theme, c *widget.Clickable, sel, multi, live bool, rawLabel, desc string) D {
	name, rec := model.Recommended(rawLabel)
	draw := func(gtx C) D {
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 12, Right: 12, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(24))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return optionIndicator(gtx, th, sel, multi) }),
				layout.Rigid(layout.Spacer{Width: 12}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							return label(gtx, th, weight(th.UIFont, font.Medium), 15, th.Fg, 0, name)
						}),
						layout.Rigid(func(gtx C) D {
							if strings.TrimSpace(desc) == "" {
								return D{}
							}
							return layout.Inset{Top: 2}.Layout(gtx, func(gtx C) D {
								return label(gtx, th, th.UIFont, 12.5, th.Muted, 0, desc)
							})
						}),
					)
				}),
				layout.Rigid(func(gtx C) D {
					if !rec {
						return D{}
					}
					return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
						return sidebar.Icon(gtx, "star", gtx.Dp(16), th.Yellow)
					})
				}),
			)
		})
		call := m.Stop()
		fill := color.NRGBA{}
		if sel {
			fill = th.SurfaceElevated
		}
		if live && c.Pressed() {
			base := th.SurfaceSecondary
			if sel {
				base = th.SurfaceElevated
			}
			fill = theme.Mix(base, th.Fg, 0.08)
		}
		if fill.A > 0 {
			paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rectangle{Max: d.Size}, gtx.Dp(16)).Op(gtx.Ops))
		}
		call.Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		return d
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.5).Pop()
		return draw(gtx)
	}
	return c.Layout(gtx, draw)
}

// optionIndicator draws a 20dp radio ring or checkbox for questionOptionRow.
func optionIndicator(gtx C, th *theme.Theme, sel, multi bool) D {
	s := gtx.Dp(20)
	rect := image.Rect(0, 0, s, s)
	if multi {
		r := gtx.Dp(5)
		if sel {
			paint.FillShape(gtx.Ops, th.Primary, clip.UniformRRect(rect, r).Op(gtx.Ops))
			is := gtx.Dp(14)
			o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
			glyph(gtx, icCheck, 14, th.OnPrimary)
			o.Pop()
		} else {
			w := max(1, gtx.Dp(2))
			paint.FillShape(gtx.Ops, th.Muted, clip.UniformRRect(rect, r).Op(gtx.Ops))
			paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(rect.Inset(w), max(0, r-w)).Op(gtx.Ops))
		}
		return D{Size: image.Pt(s, s)}
	}
	if sel {
		paint.FillShape(gtx.Ops, th.Primary, clip.Ellipse(rect).Op(gtx.Ops))
		w := max(2, gtx.Dp(6))
		paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.Ellipse(rect.Inset(w)).Op(gtx.Ops))
	} else {
		w := max(1, gtx.Dp(2))
		paint.FillShape(gtx.Ops, th.Muted, clip.Ellipse(rect).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.Ellipse(rect.Inset(w)).Op(gtx.Ops))
	}
	return D{Size: image.Pt(s, s)}
}

// wrap lays ws out in rows, gap apart, starting a row when one is full.
func wrap(gtx C, gap unit.Dp, ws []layout.Widget) D {
	g := gtx.Dp(gap)
	x, y, rowH, width := 0, 0, 0, 0
	for _, w := range ws {
		m := op.Record(gtx.Ops)
		cg := gtx
		cg.Constraints.Min = image.Point{}
		d := w(cg)
		call := m.Stop()
		if x > 0 && x+d.Size.X > gtx.Constraints.Max.X {
			x, y, rowH = 0, y+rowH+g, 0
		}
		o := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		x += d.Size.X + g
		rowH = max(rowH, d.Size.Y)
		width = max(width, x-g)
	}
	return D{Size: image.Pt(width, y+rowH)}
}

// cardField is a text field in the card, 48dp at one line, focused by a
// tap anywhere in it.
func cardField(gtx C, th *theme.Theme, ed *widget.Editor, fs *widget.Clickable, hint string) D {
	ring := th.BorderStrong
	if gtx.Focused(ed) {
		ring = theme.Mix(th.Bg, th.Primary, 0.7)
	}
	if fs.Clicked(gtx) {
		gtx.Execute(key.FocusCmd{Tag: ed})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	return fs.Layout(gtx, func(gtx C) D {
		return box(gtx, th.Bg, ring, 12, layout.Inset{Left: 14, Right: 14, Top: 13, Bottom: 13}, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Stack{}.Layout(gtx,
				layout.Stacked(func(gtx C) D {
					if ed.Len() > 0 {
						return D{}
					}
					return label(gtx, th, th.UIFont, 16, th.TextQuiet, 1, hint)
				}),
				layout.Stacked(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return ed.Layout(gtx, th.Shaper, th.UIFont, 16, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.Bg, th.Primary, 0.35)))
				}),
			)
		})
	})
}
