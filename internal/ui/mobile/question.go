package mobile

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func (c *chatView) terminalQuestion(gtx C, th *theme.Theme, env chatEnv, done func(string) func(error)) []layout.Widget {
	q, k := env.Tab.Question, &c.card
	answer := func(option int, text string) {
		if k.busy || !env.Online {
			return
		}
		k.busy = true
		env.Do(func(ctx context.Context, api chatAPI) error {
			a, ok := api.(interface {
				Question(context.Context, string, string, int, string) error
			})
			if !ok {
				return errors.New("questions are unavailable")
			}
			return a.Question(ctx, env.Tab.Pane, q.ID, option, text)
		}, done(""))
	}
	agent := agentName(env.Tab.Agent)
	if agent == "" {
		agent = "The agent"
	}
	var w []layout.Widget
	if len(q.Tabs) > 0 {
		var chips []layout.Widget
		for i, tab := range q.Tabs {
			lbl := tab.Label
			if tab.Answered {
				lbl = "✓ " + lbl
			}
			cur := i == q.Index
			chips = append(chips, func(gtx C) D { return stepPillStatic(gtx, th, lbl, cur, tab.Answered) })
		}
		w = append(w, func(gtx C) D {
			return layout.Inset{Left: 12, Right: 12, Bottom: 4}.Layout(gtx, func(gtx C) D {
				return wrap(gtx, 6, chips)
			})
		})
	} else {
		hdr := agent + " asks"
		if q.Total > 1 {
			hdr = fmt.Sprintf("Question %d of %d", q.Index+1, q.Total)
		}
		w = append(w, func(gtx C) D {
			return layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, hdr)
			})
		})
	}
	w = append(w, func(gtx C) D {
		return layout.Inset{Left: 12, Right: 12, Top: 4, Bottom: 8}.Layout(gtx, func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, font.SemiBold), 16, th.Fg, 0, q.Prompt)
		})
	})
	live := !k.busy && env.Online
	for i, o := range q.Options {
		if k.questionBtns[i].Clicked(gtx) {
			answer(i, "")
		}
		opt, idx := o, i
		w = append(w, func(gtx C) D {
			return questionOptionRow(gtx, th, &k.questionBtns[idx], opt.Selected, q.Multi, live, opt.Label, opt.Description)
		})
	}
	btnWrap := func(inner layout.Widget) layout.Widget {
		return func(gtx C) D {
			return layout.Inset{Left: 6, Right: 6, Top: 8}.Layout(gtx, inner)
		}
	}
	if q.Other {
		w = append(w, btnWrap(func(gtx C) D { return cardField(gtx, th, &k.other, &k.otherBox, typeHint(len(q.Options))) }))
		canSendOther := live && strings.TrimSpace(k.other.Text()) != ""
		if k.otherSend.Clicked(gtx) && canSendOther {
			answer(-2, k.other.Text())
		}
		if len(q.Options) == 0 || strings.TrimSpace(k.other.Text()) != "" {
			w = append(w, btnWrap(func(gtx C) D { return cardButton(gtx, th, &k.otherSend, true, canSendOther, "Send") }))
		}
	}
	if q.Submit {
		if k.submit.Clicked(gtx) {
			answer(-1, "")
		}
		w = append(w, btnWrap(func(gtx C) D { return cardButton(gtx, th, &k.submit, true, live, "Submit") }))
	}
	if q.CanBack || q.CanNext {
		if k.qBack.Clicked(gtx) && q.CanBack {
			answer(-3, "")
		}
		if k.qNext.Clicked(gtx) && q.CanNext {
			answer(-4, "")
		}
		switch {
		case q.CanBack && q.CanNext:
			w = append(w, btnWrap(func(gtx C) D { return twoButtons(gtx, th, &k.qBack, "Back", &k.qNext, "Next", live) }))
		case q.CanBack:
			w = append(w, btnWrap(func(gtx C) D { return cardButton(gtx, th, &k.qBack, false, live, "Back") }))
		case q.CanNext:
			w = append(w, btnWrap(func(gtx C) D { return cardButton(gtx, th, &k.qNext, false, live, "Next") }))
		}
	}
	return w
}
