package panel

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"gioui.org/layout"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/parliament"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// A parliament in the Council tab: Convene's second choice, and a view of
// its own once it runs. Its Council.Seats are its jobs, by job ID.

// parliamentDepths are the depths Convene offers, with what each costs.
var parliamentDepths = []struct{ key, label, cost string }{
	{"auto", "Auto", "Picks the depth by the question. At most 18 agent turns."},
	{"quick", "Quick", "A proposal, an opposing case and a ruling. At most 7 agent turns, 20 minutes."},
	{"standard", "Standard", "Four separate views, one fact check and one debate. At most 12 agent turns, 40 minutes."},
	{"deep", "Deep", "Six separate views, two fact checks and two debate rounds. At most 18 agent turns, an hour."},
}

// followUpChip is the context chip that goes on from the last ruling. It
// starts off: the next question is often about something else.
const followUpChip = "ruling"

// chipOn reports whether context chip key is picked.
func (cn *councilUI) chipOn(key string) bool { return cn.off[key] == (key == followUpChip) }

// asksYou reports whether c ended in a question for the user.
func asksYou(c *Council) bool {
	return c != nil && c.Run != nil && c.Run.Ruling != nil && c.Run.Ruling.Verdict == "needs_input"
}

// parliamentOn reports whether Convene starts a parliament.
func (p *Panel) parliamentOn(in *Input) bool { return p.cn.parliament && in.Convene.Parliament }

// conveneChips are the context chips Convene shows.
func (p *Panel) conveneChips(in *Input) []CouncilChip {
	out := in.Convene.Context
	if c := in.Council; p.parliamentOn(in) && c != nil && c.Run != nil && c.Run.Ruling != nil {
		out = append(out[:len(out):len(out)], CouncilChip{Key: followUpChip, Label: "The last ruling"})
	}
	return out
}

// parliamentPick is Convene's choice of a council or a parliament.
func (d *drawer) parliamentPick() layout.Widget {
	cn := &d.p.cn
	on := d.p.parliamentOn(d.in)
	txt := "Every seat answers the same question, then the chair writes one verdict."
	if on {
		txt = "The seats take roles. One argues against, disputes are checked, and a Speaker rules."
	}
	return stack(6, func(gtx layout.Context) layout.Dimensions {
		gap := gtx.Dp(6)
		w := (gtx.Constraints.Max.X - gap) / 2
		return row(gtx, part{w: fixed(w, d.segButton(&cn.asCouncil, "Council", !on))}, part{gap: gap, w: fixed(w, d.segButton(&cn.asParliament, "Parliament", on))})
	}, d.prose(d.th.UIFont, d.th.Sp(theme.Small), d.c.muted, txt, 0))
}

// depthPick is Convene's depth, under it what that depth costs.
func (d *drawer) depthPick() layout.Widget {
	cur := parliamentDepths[0]
	depth := cmp.Or(d.p.cn.depth, d.in.Convene.Depth)
	for _, x := range parliamentDepths {
		if x.key == depth {
			cur = x
		}
	}
	cost := cur.cost
	if m := d.in.Convene.MinDepth; m == "standard" || m == "deep" {
		cost += " Settings holds every run to " + m + " or deeper."
	}
	return stack(0, d.lbl("Depth"), func(gtx layout.Context) layout.Dimensions {
		gap := gtx.Dp(6)
		w := (gtx.Constraints.Max.X - gap*(len(parliamentDepths)-1)) / len(parliamentDepths)
		var cols []part
		for i, x := range parliamentDepths {
			cols = append(cols, part{gap: gapIf(i > 0, gap), w: fixed(w, d.segButton(clickOf(&d.p.cn.depths, x.key), x.label, x.key == cur.key))})
		}
		return row(gtx, cols...)
	}, pad(6, 0, 0, 0, d.prose(d.th.UIFont, d.th.Sp(theme.Small), d.c.muted, cost, 0)))
}

// parliamentView is a parliament, sitting or over.
func (d *drawer) parliamentView(c *Council) []layout.Widget {
	th, run := d.th, c.Run
	if c.Sitting() {
		d.p.tick, d.p.live = true, true
	}
	items := []layout.Widget{
		pad(0, 0, 12, 0, d.councilQuestion(c)),
		pad(0, 0, 12, 0, d.councilSteps(c)),
	}
	if c.Verdict != nil {
		if q := run.Ruling.Question; q != nil {
			items = append(items, pad(0, 0, 12, 0, stack(0, d.lbl("It needs your answer"), d.prose(th.UIFont, th.Sp(theme.Body), d.c.fg, *q, 0))))
		}
		items = append(items, pad(0, 0, 14, 0, d.verdictCard(c)))
		if o, how := parliament.StrongestObjection(run); o != "" && !d.p.cn.open["V"] { // the open card has it too
			items = append(items, pad(0, 0, 16, 0, stack(2, d.lbl("Strongest objection"),
				d.inlineProse(th.Sp(theme.Body), d.c.fg, plainBody(o), 0), d.inlineProse(th.Sp(theme.Small), d.c.muted, plainBody(how), 0))))
		}
	}
	items = append(items, pad(0, 0, 10, 0, d.card(d.rolesList(c))))
	for i, s := range parliament.Record(run) {
		items = append(items, d.recordSection(s, i > 0))
	}
	return items
}

// recordSection is one part of the record behind a heading that opens it.
func (d *drawer) recordSection(s parliament.Section, line bool) layout.Widget {
	key := "R:" + s.Key
	btn, open := clickOf(&d.p.cn.more, key), d.p.cn.open["R:"+s.Key]
	return func(gtx layout.Context) layout.Dimensions {
		var ws []layout.Widget
		if line {
			ws = append(ws, d.hairline)
		}
		chev := "chevron-right"
		if open {
			chev = "chevron-down"
		}
		ws = append(ws, func(gtx layout.Context) layout.Dimensions {
			return clickable(gtx, btn, pad(9, 0, 9, 0, func(gtx layout.Context) layout.Dimensions {
				cols := []part{
					{w: func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, chev, gtx.Dp(14), d.c.muted) }},
					{gap: gtx.Dp(6), flex: true, w: d.text(medium(d.th.UIFont), d.th.Sp(theme.Body), d.c.fg, s.Title, 1)},
				}
				if s.Count > 0 {
					cols = append(cols, part{gap: gtx.Dp(8), w: d.text(d.th.UIFont, d.th.Sp(theme.Small), d.c.muted, fmt.Sprint(s.Count), 1)})
				}
				return rowMid(gtx, cols...)
			}))
		})
		if open {
			ws = append(ws, pad(0, 0, 12, 20, d.markdown(key, s.Text)))
		}
		return stack(0, ws...)(gtx)
	}
}

// rolesList has a line for every turn. Who sat in a role shows once the run
// is over, so a name colors nobody's reading of the views.
func (d *drawer) rolesList(c *Council) layout.Widget {
	var ws []layout.Widget
	for _, j := range c.Run.Jobs {
		if j.State == model.JobRepairing {
			continue // its repair has the line
		}
		w := pad(5, 12, 5, 12, d.roleLine(c.Run, j))
		if j.Pane != "" {
			btn, inner := clickOf(&d.p.cn.peekSeat, j.ID), w
			w = func(gtx layout.Context) layout.Dimensions { return clickable(gtx, btn, inner) }
		}
		ws = append(ws, w)
	}
	return pad(5, 0, 5, 0, stack(0, ws...))
}

func (d *drawer) roleLine(run *model.Parliament, j model.ParliamentJob) layout.Widget {
	th, role := d.th, j.Role
	word, icon, col := "Done", "check", d.c.green
	switch j.State {
	case model.JobQueued:
		word, icon = "Starting", ""
	case model.JobRunning:
		word, _, _ = workingCell(1, d.in.CouncilLive[j.ID], d.in.CouncilCalls[j.ID], d.in.Now.Sub(j.Started), d.in.Now)
		icon = ""
	case model.JobFailed:
		word, icon, col = "Failed: "+j.Why, "circle-alert", d.c.yellow
	case model.JobCancelled:
		word, icon, col = "Stopped", "x", d.c.muted
	}
	if j.State == model.JobDone && j.Why != "" { // a ruling that broke a rule
		word, icon, col = "Refused", "circle-alert", d.c.yellow
	}
	if run.First != nil && j.Role == "speaker" && j.State == model.JobDone && j.ID == run.Jobs[len(run.Jobs)-1].ID {
		word = "Close call, read again"
	}
	if j.For != "" {
		role = run.Job(j.For).Role
		switch j.State {
		case model.JobRunning, model.JobQueued:
			word = "Correcting its form"
		case model.JobDone:
			word = "Form corrected"
		}
	}
	took := ""
	if !j.Started.IsZero() {
		end := j.Ended
		if end.IsZero() {
			end = d.in.Now
		}
		took = clock(end.Sub(j.Started).Truncate(time.Second))
	}
	return func(gtx layout.Context) layout.Dimensions {
		cols := []part{
			{w: func(gtx layout.Context) layout.Dimensions {
				if icon == "" {
					return Spinner(gtx, gtx.Dp(13), th.Surface, d.c.primary, d.t)
				}
				return sidebar.Icon(gtx, icon, gtx.Dp(13), col)
			}},
			{gap: gtx.Dp(8), w: d.text(medium(th.UIFont), th.Sp(theme.Body), d.c.fg, model.ParliamentRole(role), 1)},
		}
		if run.State.Over() {
			cols = append(cols, part{gap: gtx.Dp(8), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, j.Seat, 1)})
		}
		cols = append(cols, part{gap: gtx.Dp(8), flex: true, w: func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.E.Layout(gtx, d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, word, 1))
		}}, part{gap: gtx.Dp(8), w: d.text(th.MonoFont, th.Sp(theme.Small), d.c.quiet, took, 1)})
		return rowMid(gtx, cols...)
	}
}

// parliamentStepInfo is councilStepInfo for a parliament.
func parliamentStepInfo(c *Council, agent string, now time.Time) (labels []string, doneCount, active int, nowText string, emphasis bool) {
	labels = []string{"Views", "Disputes", "Ruling", "Queued"}
	run, who := c.Run, cmp.Or(agent, "the agent")
	if len(run.Submissions) > 0 {
		doneCount = 1
	}
	if run.Docket != nil && (run.State.Over() || run.State == model.ParlJudging || run.State == model.ParlValidating) {
		doneCount = 2
	}
	switch run.State {
	case model.ParlCompleted:
		if !c.SentAt.IsZero() {
			return labels, 4, -1, fmt.Sprintf("Queued for %s, the tab's agent, to check against the code.", who), false
		}
		return labels, 3, 3, fmt.Sprintf("Held. It goes to %s when you send it.", who), false
	case model.ParlCancelled:
		return labels, doneCount, -1, fmt.Sprintf("You stopped it at %s. Every session it started closed.", clock(c.Elapsed(now))), true
	case model.ParlFailed:
		return labels, doneCount, -1, "No ruling: " + strings.TrimSuffix(run.FailWhy, ".") + ".", true
	}
	return labels, doneCount, doneCount, fmt.Sprintf("%s. %d of at most %d turns used.", parliament.Progress(run), run.Calls, run.CallCap), false
}

// parliamentNotice is CouncilNotice for a parliament.
func parliamentNotice(c *Council, agent string, now time.Time) (string, bool) {
	who := cmp.Or(agent, "agent")
	switch {
	case c.Sitting():
		return fmt.Sprintf("Parliament · %s · %s", parliament.Progress(c.Run), clock(c.Elapsed(now))), true
	case c.Verdict == nil:
		return "", false // as a council that gave none
	case c.Run.Ruling.Verdict == "needs_input":
		return "Parliament needs your answer", false
	case !c.SentAt.IsZero():
		return fmt.Sprintf("Ruling queued for %s · %s", who, parliament.Verdict(c.Run)), false
	}
	return fmt.Sprintf("Ruling ready for %s · %s", who, parliament.Verdict(c.Run)), false
}
