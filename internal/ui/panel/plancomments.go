package panel

import (
	"cmp"
	"image"
	"slices"
	"strconv"
	"strings"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// A plan waiting for approval takes comments on its blocks, as the review
// view takes them on a diff's lines: a click on a paragraph, list item,
// heading, table or code line opens a field under it, and Send N comments
// sends them all as one change request through Refine's path (decideWhy
// with a reason), never an approval. The comments live on the chat's
// Transcript, which the app keeps per chat, so they outlast scrolling,
// the panel closing and tab switches. A plan is its text: a TUI pane's
// request id follows its hooks' times and can change while the same plan
// waits, so a new id with the same text keeps them.

// planAt is where a plan comment is: a block of the plan, and for a code
// block the line in it, -1 otherwise.
type planAt struct{ block, line int }

func (a planAt) cmp(b planAt) int {
	return cmp.Or(cmp.Compare(a.block, b.block), cmp.Compare(a.line, b.line))
}

// planNote is one comment on a plan.
type planNote struct {
	at    planAt
	quote string // what it is on, as the change request quotes it
	text  string
	edit  widget.Clickable
	del   widget.Clickable
}

// planEdit is the open comment field.
type planEdit struct {
	at                planAt
	quote             string
	ed                widget.Editor
	save, cancel, del widget.Clickable
}

// planDraft is the comments on the plan that waits.
type planDraft struct {
	id, text string
	notes    []*planNote
	sent     bool   // the notes went as the plan's change request
	answer   string // the decision the card sent otherwise, "" for none
	edit     *planEdit
	hits     map[planAt]*widget.Clickable
	send     widget.Clickable
}

// planText is what names plan p: its text, trimmed.
func planText(p *session.PlanApproval) string { return strings.TrimSpace(deref(p.Detail)) }

// planDraftFor is plan p's comments, made on first use.
func (t *Transcript) planDraftFor(p *session.PlanApproval) *planDraft {
	if t.plan == nil || t.plan.text != planText(p) {
		t.plan = &planDraft{id: p.ID, text: planText(p), hits: map[planAt]*widget.Clickable{}}
	}
	return t.plan
}

// syncPlan keeps the comments while their plan waits, under whatever id
// it has now, and drops them once it goes: with a line saying so when
// they were not sent.
func (t *Transcript) syncPlan(p *session.PlanApproval) {
	pd := t.plan
	if pd == nil {
		return
	}
	if p != nil && planText(p) == pd.text && (p.ID == pd.id || !t.sent[pd.id]) {
		pd.id = p.ID
		return
	}
	if n := len(pd.notes); n > 0 && !pd.sent {
		why := "The plan is no longer waiting for approval"
		switch {
		case pd.answer == "allow" || pd.answer == "allow-session":
			why = "The plan was approved"
		case pd.answer == "deny":
			why = "The plan was sent back without them"
		case p != nil:
			why = "A new plan replaced it"
		}
		t.done = append(t.done, resolved{id: "plan-notes:" + pd.id, line: plural(n, "plan comment") + " not sent", what: why, prose: true, denied: true,
			after: t.last, at: t.items, when: t.now})
	}
	t.plan = nil
}

// sendPlanNotes sends the plan's comments as one change request.
func (t *Transcript) sendPlanNotes() {
	pd := t.plan
	if pd == nil || len(pd.notes) == 0 || t.sent[pd.id] {
		return
	}
	pd.sent, pd.edit = true, nil
	t.decideWhy(pd.id, "deny", planPrompt(pd.notes))
}

// maxPlanQuote is how many runes of a block a comment quotes.
const maxPlanQuote = 120

// planQuote is s on one line, cut at maxPlanQuote runes.
func planQuote(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxPlanQuote {
		s = strings.TrimSpace(string(r[:maxPlanQuote-1])) + "…"
	}
	return s
}

// planPrompt is the change request notes become: each comment in plan
// order, numbered, after the block it is on. It reads the same squeezed
// onto one line, as a TUI's feedback field takes it.
func planPrompt(notes []*planNote) string {
	ns := slices.Clone(notes)
	slices.SortStableFunc(ns, func(a, b *planNote) int { return a.at.cmp(b.at) })
	var b strings.Builder
	b.WriteString("Please change the plan. My comments on it, in plan order:\n")
	for i, n := range ns {
		b.WriteString("\n" + strconv.Itoa(i+1) + `. On "` + n.quote + "\":\n")
		b.WriteString(strings.TrimSpace(n.text) + "\n")
	}
	b.WriteString("\nThen show me the revised plan.")
	return b.String()
}

// note is the comment at a, nil for none.
func (pd *planDraft) note(a planAt) *planNote {
	for _, n := range pd.notes {
		if n.at == a {
			return n
		}
	}
	return nil
}

// open opens the comment field at a, holding its comment when it has one.
func (t *Transcript) openPlanNote(a planAt, quote string) {
	pd := t.plan
	if pd == nil || t.sent[pd.id] {
		return
	}
	pe := &planEdit{at: a, quote: quote}
	pe.ed.Submit = true
	if n := pd.note(a); n != nil {
		pe.ed.SetText(n.text)
		pe.ed.SetCaret(pe.ed.Len(), pe.ed.Len())
	}
	pd.edit = pe
	t.typeIn = &pe.ed
}

// savePlanNote saves the open field's text as its comment; an empty one
// deletes it.
func (pd *planDraft) save() {
	pe := pd.edit
	if pe == nil {
		return
	}
	pd.edit = nil
	text := strings.TrimSpace(pe.ed.Text())
	if n := pd.note(pe.at); n != nil {
		if text == "" {
			pd.remove(n)
			return
		}
		n.text = text
		return
	}
	if text != "" {
		pd.notes = append(pd.notes, &planNote{at: pe.at, quote: pe.quote, text: text})
	}
}

func (pd *planDraft) remove(n *planNote) {
	pd.notes = slices.DeleteFunc(pd.notes, func(m *planNote) bool { return m == n })
	if pd.edit != nil && pd.edit.at == n.at {
		pd.edit = nil
	}
}

// planEvents takes the comment field's Enter and Esc.
func (d *cdraw) planEvents(gtx layout.Context, pd *planDraft) {
	pe := pd.edit
	if pe == nil {
		return
	}
	for {
		ev, ok := pe.ed.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			pd.save()
			return
		}
	}
	for {
		ev, ok := gtx.Event(key.Filter{Focus: &pe.ed, Name: key.NameEscape})
		if !ok {
			break
		}
		if k, ok := ev.(key.Event); ok && k.State == key.Press {
			pd.edit = nil
			return
		}
	}
}

// planTarget is a commentable piece of a block: where it is, drawn, and
// what a comment on it quotes.
type planTarget struct {
	at    planAt
	r     image.Rectangle
	quote string
}

// planTargets are block i's commentable pieces, drawn at x, y, w wide
// and dims high: the block whole, or a code block's lines.
func (d *cdraw) planTargets(r *reply, i, x, y, w int, dims layout.Dimensions) []planTarget {
	b := &r.blocks[i]
	box := image.Rect(x, y, x+w, y+dims.Size.Y)
	switch b.Kind {
	case mdview.Para, mdview.Heading:
		if b.Summary {
			return nil
		}
		return []planTarget{{at: planAt{i, -1}, r: box, quote: planQuote(r.paras[i].plain)}}
	case mdview.Table:
		return []planTarget{{at: planAt{i, -1}, r: box, quote: planQuote(strings.ReplaceAll(r.tables[i], "\t", " | "))}}
	case mdview.Code:
		g := d.code
		if g.n == 0 {
			return nil
		}
		lines := strings.Split(strings.TrimRight(b.Text, "\n"), "\n")
		var out []planTarget
		for j := 0; j < g.n && j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "" {
				continue
			}
			top := y + g.top + j*g.h/g.n
			out = append(out, planTarget{at: planAt{i, j}, r: image.Rect(x, top, x+w, y+g.top+(j+1)*g.h/g.n), quote: planQuote(lines[j])})
		}
		return out
	}
	return nil
}

// codeGeom is where the last code block drawn has its lines: the first's
// top, their height together, and how many show.
type codeGeom struct{ top, h, n int }

// planBlock lays out block i's comments while the plan card draws: a
// click target over each piece with a marker in the gutter to its left,
// then under the block its comments and the open field. It returns the
// height it added under the block, w wide.
func (d *cdraw) planBlock(gtx layout.Context, r *reply, i, x, y, w int, dims layout.Dimensions) int {
	pd, th := d.pd, d.th
	locked := d.t.sent[pd.id]
	gut := gtx.Dp(planGutter)
	for _, tg := range d.planTargets(r, i, x, y, w, dims) {
		c := pd.hits[tg.at]
		if c == nil {
			c = new(widget.Clickable)
			pd.hits[tg.at] = c
		}
		// why: a press that dragged out a selection selected text; it opens nothing.
		if c.Clicked(gtx) && !d.t.span.has() && !locked {
			d.t.openPlanNote(tg.at, tg.quote)
		}
		hit := image.Rect(tg.r.Min.X-gut, tg.r.Min.Y, tg.r.Max.X, tg.r.Max.Y)
		on := pd.note(tg.at) != nil || pd.edit != nil && pd.edit.at == tg.at
		if !locked && (c.Hovered() || on) {
			tint := th.Primary
			tint.A = 0x1a
			if c.Pressed() {
				tint.A = 0x30
			}
			if c.Hovered() || pd.edit != nil && pd.edit.at == tg.at {
				paint.FillShape(gtx.Ops, tint, clip.UniformRRect(tg.r.Inset(-gtx.Dp(2)), gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
			}
			col := th.Muted
			if on {
				col = th.Readable(th.Primary, th.Surface)
			}
			isz := gtx.Dp(12)
			lh := min(tg.r.Dy(), gtx.Sp(th.Sp(theme.Large))*145/100)
			at(gtx, image.Pt(tg.r.Min.X-gut+(gut-isz)/2, tg.r.Min.Y+(lh-isz)/2), func(gtx layout.Context) layout.Dimensions {
				return sidebar.IconPath(gtx, icMessage, isz, col)
			})
		}
		if locked {
			continue
		}
		at(gtx, hit.Min, func(gtx layout.Context) layout.Dimensions {
			pass := pointer.PassOp{}.Push(gtx.Ops)
			defer pass.Pop()
			return kit.Clickable(gtx, c, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: hit.Size()} })
		})
	}
	// The comments on this block and the open field, in line order.
	var under []layout.Widget
	var ns []*planNote
	for _, n := range pd.notes {
		if n.at.block == i {
			ns = append(ns, n)
		}
	}
	slices.SortFunc(ns, func(a, b *planNote) int { return a.at.cmp(b.at) })
	for _, n := range ns {
		if pd.edit != nil && pd.edit.at == n.at {
			continue
		}
		under = append(under, func(gtx layout.Context) layout.Dimensions { return d.planNoteCard(gtx, pd, n, locked) })
	}
	if pe := pd.edit; pe != nil && pe.at.block == i {
		under = append(under, func(gtx layout.Context) layout.Dimensions { return d.planField(gtx, pd, pe) })
	}
	if len(under) == 0 {
		return 0
	}
	gap := gtx.Dp(theme.SpaceS)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(min(w, gtx.Dp(720)), 1<<20)}
	ud := at(g, image.Pt(x, y+dims.Size.Y+gap), func(gtx layout.Context) layout.Dimensions { return vstack(gtx, gap, under...) })
	return ud.Size.Y + gap
}

// planGutter is the room left of a plan's blocks for their comment markers.
const planGutter = theme.SpaceXL

// icMessage is lucide's message-square: a comment's marker.
const icMessage = "M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"

// planNoteCard is a saved comment, as the review view draws one: what it
// is on, Edit and Delete, then its text. A click on it edits it.
func (d *cdraw) planNoteCard(gtx layout.Context, pd *planDraft, n *planNote, locked bool) layout.Dimensions {
	th := d.th
	if n.del.Clicked(gtx) && !locked {
		pd.remove(n)
		return layout.Dimensions{}
	}
	if n.edit.Clicked(gtx) && !locked {
		d.t.openPlanNote(n.at, n.quote)
	}
	label := "Comment"
	if n.at.line >= 0 {
		label += " on line " + strconv.Itoa(n.at.line+1)
	}
	if locked {
		label = "Sent"
	}
	fill := th.SurfaceElevated
	return kit.Clickable(gtx, &n.edit, func(gtx layout.Context) layout.Dimensions {
		if n.edit.Hovered() && !locked {
			fill = theme.Mix(fill, th.Fg, 0.04)
		}
		return kit.Boxed(gtx, fill, theme.Mix(fill, th.Fg, 0.1), func(gtx layout.Context) layout.Dimensions {
			return vstack(gtx, gtx.Dp(theme.Space2XS),
				func(gtx layout.Context) layout.Dimensions {
					w := gtx.Constraints.Max.X
					ld := d.lbl(gtx, medium(th.UIFont), th.Sp(theme.Small), th.Readable(th.Yellow, fill), label)
					if !locked {
						dc, dd := measure(gtx, func(gtx layout.Context) layout.Dimensions {
							return kit.Clickable(gtx, &n.del, func(gtx layout.Context) layout.Dimensions {
								c := th.Muted
								if n.del.Hovered() || n.del.Pressed() {
									c = th.Readable(th.Red, fill)
								}
								return d.lbl(gtx, th.UIFont, th.Sp(theme.Small), c, "Delete")
							})
						})
						at(gtx, image.Pt(w-dd.Size.X, 0), func(gtx layout.Context) layout.Dimensions { dc.Add(gtx.Ops); return dd })
					}
					return layout.Dimensions{Size: image.Pt(w, ld.Size.Y)}
				},
				func(gtx layout.Context) layout.Dimensions {
					return label2(gtx, th, d.body(th.Fg), n.text)
				})
		})
	})
}

// label2 is txt wrapped in st.
func label2(gtx layout.Context, th *theme.Theme, st tstyle, txt string) layout.Dimensions {
	return widget.Label{LineHeightScale: st.lh}.Layout(gtx, th.Shaper, st.f, st.size, txt, material(gtx, st.c))
}

// planField is the open comment field, as the review view's: what it
// comments on and its keys, the field, then Save, Cancel and, on a saved
// comment, Delete.
func (d *cdraw) planField(gtx layout.Context, pd *planDraft, pe *planEdit) layout.Dimensions {
	th := d.th
	if pe.save.Clicked(gtx) {
		pd.save()
	}
	if pe.cancel.Clicked(gtx) {
		pd.edit = nil
	}
	old := pd.note(pe.at)
	if pe.del.Clicked(gtx) && old != nil {
		pd.remove(old)
	}
	fill := th.SurfaceElevated
	hint := "Comment on " + strconv.Quote(planQuote(firstLine(pe.quote)))
	if r := []rune(hint); len(r) > 72 {
		hint = string(r[:71]) + "…\""
	}
	return kit.Boxed(gtx, fill, theme.Mix(fill, th.Primary, 0.6), func(gtx layout.Context) layout.Dimensions {
		return vstack(gtx, gtx.Dp(theme.SpaceS),
			func(gtx layout.Context) layout.Dimensions {
				return label2(gtx, th, d.small(th.Muted), hint+" · Enter saves · Esc cancels")
			},
			func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				dims := pe.ed.Layout(gtx, th.Shaper, th.UIFont, th.Sp(theme.Body), material(gtx, th.Fg), material(gtx, d.selColor()))
				if pe.ed.Len() == 0 {
					label(gtx, th, th.UIFont, th.Sp(theme.Body), th.Muted, "What should change here?", 1)
				}
				return dims
			},
			func(gtx layout.Context) layout.Dimensions {
				return hrow(gtx, gtx.Dp(theme.SpaceS),
					func(gtx layout.Context) layout.Dimensions { return d.keyButton(gtx, &pe.save, true, "Save", "", true) },
					func(gtx layout.Context) layout.Dimensions {
						return d.keyButton(gtx, &pe.cancel, false, "Cancel", "", true)
					},
					func(gtx layout.Context) layout.Dimensions {
						if old == nil {
							return layout.Dimensions{}
						}
						return d.keyButton(gtx, &pe.del, false, "Delete", "", true)
					})
			})
	})
}
