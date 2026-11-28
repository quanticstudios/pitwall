package sidebar

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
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
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// A tab lists under its row, one compact sub-row each, its agent panes
// when it has two or more, then the worker tabs that hang under it
// (model.State.Root): the agent's mark, the pane's or worker's title, its
// state pill, and Allow and Deny or Request changes… on the one asking.

// subIndent is where a sub-row starts in its tab's width, past the tab's
// mark, so the sub-rows' marks line up with the tab's title.
const subIndent unit.Dp = 24

// chevronDur is how long a disclosure chevron takes to turn.
const chevronDur = 150 * time.Millisecond

// subRow is a sub-row's input state: its click area, Allow and Deny, its
// tag for a right click, and its eased fill.
type subRow struct {
	click, allow, deny, plan widget.Clickable
	choices                  choices
	ctx                      int
	easedFill
}

// subEntry is one sub-row: an agent pane of its tab, or a worker tab.
type subEntry struct {
	pane   model.AgentPane
	worker *model.Workspace // nil for an agent pane
}

// id is the pane's id, or the worker tab's.
func (e subEntry) id() string {
	if e.worker != nil {
		return e.worker.ID
	}
	return e.pane.Pane.ID
}

// act is the entry's activity: the pane's, or the worker tab's row's.
func (v *view) act(e subEntry) *model.Activity {
	if e.worker != nil {
		return v.activity[e.worker.ID]
	}
	return e.pane.Activity
}

// prompt is what e's sub-row answers: a pane's activity, or for a worker
// the most urgent of its agents' that asks for an answer, which its row's
// state, an error say, may outrank. Else the row's activity.
func (v *view) prompt(e subEntry) *model.Activity {
	if e.worker == nil {
		return e.pane.Activity
	}
	var p *model.Activity
	for i := range v.st.Activities {
		if a := &v.st.Activities[i]; a.WorkspaceID == e.worker.ID && asking(a) {
			p = urgent(p, a)
		}
	}
	if p == nil {
		return v.act(e)
	}
	return p
}

// subsOf is tab id's sub-rows, folded or not: its agent panes when it has
// two or more, then its workers unless they have rows of their own.
func (v *view) subsOf(id string) []subEntry {
	var out []subEntry
	for _, ap := range v.agents[id] {
		out = append(out, subEntry{pane: ap})
	}
	kids := v.subKids(id)
	for i := range kids {
		out = append(out, subEntry{worker: &kids[i]})
	}
	return out
}

// subKids is tab id's workers that are its sub-rows: none when workers
// have rows of their own.
func (v *view) subKids(id string) []model.Workspace {
	if v.separate {
		return nil
	}
	return v.kids[id]
}

// sub is tab tab's sub-row id.
func (v *view) sub(tab, id string) (subEntry, bool) {
	for _, e := range v.subsOf(tab) {
		if e.id() == id {
			return e, true
		}
	}
	return subEntry{}, false
}

// subTab is the tab a sub-row's keys and menu act on: the worker itself,
// or an agent pane's tab.
func subTab(e elem) string {
	if e.worker {
		return e.id
	}
	return e.parent
}

func (r *subRow) hovered() bool {
	return r.click.Hovered() || r.allow.Hovered() || r.deny.Hovered() || r.plan.Hovered() || r.choices.hovered()
}

func (s *Sidebar) sub(pane string) *subRow {
	if s.subs == nil {
		s.subs = map[string]*subRow{}
	}
	r := s.subs[pane]
	if r == nil {
		r = &subRow{}
		s.subs[pane] = r
	}
	return r
}

// autoFoldThreshold is the maximum number of sub-rows shown expanded by
// default; larger fleets auto-fold until the user expands them.
const autoFoldThreshold = 4

// isFolded reports whether tab id's sub-rows are folded away: explicit user
// toggle when set, otherwise auto-folded for fleets larger than 4.
func (s *Sidebar) isFolded(v *view, id string) bool {
	if explicit, set := s.folded[id]; set {
		return explicit
	}
	return len(v.subsOf(id)) > autoFoldThreshold
}

// shownSubs is tab id's sub-rows as drawn: all of them, or while folded only
// those that ask for an answer and the worker on screen.
func (s *Sidebar) shownSubs(v *view, id string) []subEntry {
	all := v.subsOf(id)
	if !s.isFolded(v, id) {
		return all
	}
	var out []subEntry
	for _, e := range all {
		if asking(v.prompt(e)) || e.worker != nil && e.worker.ID == v.active {
			out = append(out, e)
		}
	}
	return out
}

// foldSummaryKey is the key in s.subs for tab id's folded summary chip.
func foldSummaryKey(id string) string { return "\x00fold:" + id }

// showFoldSummary reports whether tab id shows the compact folded summary chip
// under its parent row: folded with at least one hidden sub-row.
func (s *Sidebar) showFoldSummary(v *view, id string) bool {
	if !s.isFolded(v, id) {
		return false
	}
	return len(v.subsOf(id)) > len(s.shownSubs(v, id))
}

// foldSummaryHeight is the vertical slot reserved for the folded summary chip.
func foldSummaryHeight(gtx layout.Context, th *theme.Theme) int {
	_, l2 := rowLines(gtx, th)
	return max(gtx.Dp(22), l2+gtx.Dp(5)) + gtx.Dp(4)
}

// foldSummaryText summarizes subs by state: "1 blocked · 7 working · 4 done".
func foldSummaryText(v *view, subs []subEntry) string {
	var blocked, working, done int
	for _, e := range subs {
		a, p := v.act(e), v.prompt(e)
		switch {
		case asking(p) || (a != nil && a.State == model.StateError):
			blocked++
		case a != nil && (a.State == model.StateWorking || a.State == model.StateConnecting || a.State == model.StateTerminalRunning):
			working++
		default:
			done++
		}
	}
	var parts []string
	if blocked > 0 {
		parts = append(parts, strconv.Itoa(blocked)+" blocked")
	}
	if working > 0 {
		parts = append(parts, strconv.Itoa(working)+" working")
	}
	if done > 0 {
		parts = append(parts, strconv.Itoa(done)+" done")
	}
	return strings.Join(parts, " · ")
}

// foldSummaryChip draws the compact clickable summary chip under a folded
// parent row, toggling expansion on click.
func (s *Sidebar) foldSummaryChip(gtx layout.Context, v *view, id string) layout.Dimensions {
	th := v.th
	_, l2 := rowLines(gtx, th)
	chipH := max(gtx.Dp(22), l2+gtx.Dp(5))
	totalH := chipH + gtx.Dp(4)
	w := gtx.Constraints.Max.X
	maxW := max(w-gtx.Dp(subIndent)-gtx.Dp(4), 0)
	fr := s.sub(foldSummaryKey(id))
	summary := foldSummaryText(v, v.subsOf(id))

	o := op.Offset(image.Pt(gtx.Dp(subIndent), gtx.Dp(2))).Push(gtx.Ops)
	bg := theme.Mix(th.Sidebar, th.Fg, 0.045)
	if fr.click.Hovered() {
		bg = theme.Mix(th.Sidebar, th.Fg, 0.09)
	}
	border := theme.Mix(th.Sidebar, th.Fg, 0.08)
	px := gtx.Dp(7)
	cg := gtx
	cg.Constraints = layout.Constraints{Max: image.Pt(maxW, chipH)}
	clickable(cg, &fr.click, func(gtx layout.Context) layout.Dimensions {
		m := op.Record(gtx.Ops)
		ig := gtx
		ig.Constraints = layout.Constraints{Max: image.Pt(max(maxW-2*px, 0), chipH)}
		d := hrowFit(ig, chipH, gtx.Dp(6),
			item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
				col := th.Readable(th.Muted, bg)
				if fr.click.Hovered() {
					col = th.Fg
				}
				return label(gtx, th, th.UIFont, th.Sp(theme.Caption), col, summary)
			}},
			item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, medium(th.UIFont), th.Sp(theme.Caption), th.Readable(th.Primary, bg), "Show all")
			}},
		)
		call := m.Stop()
		sz := image.Pt(min(d.Size.X+2*px, maxW), chipH)
		rect := image.Rectangle{Max: sz}
		rr := gtx.Dp(5)
		paint.FillShape(gtx.Ops, bg, clip.UniformRRect(rect, rr).Op(gtx.Ops))
		kit.Border(gtx, rect, rr, max(gtx.Dp(1), 1), border)
		co := op.Offset(image.Pt(px, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		co.Pop()
		return layout.Dimensions{Size: sz}
	})
	o.Pop()
	return layout.Dimensions{Size: image.Pt(w, totalH)}
}

// asking reports whether a waits on the user's answer: an approval, a
// question or a plan.
func asking(a *model.Activity) bool {
	return a != nil && (a.State == model.StatePendingApproval || a.State == model.StateAwaitingInput || a.State == model.StatePlanReady)
}

// subAnswering reports whether e's sub-row shows Allow and Deny.
func (s *Sidebar) subAnswering(v *view, e subEntry) bool {
	a := v.prompt(e)
	return s.Answers && a != nil && remote.Answerable(*a)
}

// subPlanning reports whether e's sub-row shows Request changes… for its
// agent's plan.
func subPlanning(v *view, e subEntry) bool {
	a := v.prompt(e)
	return a != nil && a.State == model.StatePlanReady
}

// subAsks reports whether e's sub-row has a second line, for Allow and
// Deny, Request changes… or a question's options.
func (s *Sidebar) subAsks(v *view, e subEntry) bool {
	a := v.prompt(e)
	return s.subAnswering(v, e) || subPlanning(v, e) || a != nil && a.State == model.StateAwaitingInput && len(a.Buttons) > 0
}

// answerHeight is the answer buttons' height: answerH, or more
// for a large ui_size.
func answerHeight(gtx layout.Context, th *theme.Theme) int {
	return max(gtx.Dp(answerH), gtx.Sp(th.Sp(theme.Caption)*1.6))
}

// subPad is the space above and below a flat sub-row's line, in dp: 26dp
// rows at the default size. subCardMargin is the vertical margin around an
// elevated asking sub-row card.
const (
	subPad        = 4
	subCardMargin = 2
)

// subRowHeight is a sub-row's height: flat single line when !card, or an
// elevated stacked card (line 1 + 1dp hairline + optional mono detail +
// optional answer pills) when card.
func subRowHeight(gtx layout.Context, th *theme.Theme, card, hasDetail, answering bool) int {
	line := gtx.Sp(th.Sp(theme.Small) * 1.5)
	if !card {
		return line + 2*gtx.Dp(subPad)
	}
	h := 2*gtx.Dp(subCardMargin) + gtx.Dp(5) + line + gtx.Dp(5)
	if !hasDetail && !answering {
		return h
	}
	_, l2 := rowLines(gtx, th)
	h += max(gtx.Dp(1), 1) + gtx.Dp(5)
	if hasDetail {
		h += l2
		if answering {
			h += gtx.Dp(5)
		}
	}
	if answering {
		h += answerHeight(gtx, th)
	}
	h += gtx.Dp(6)
	return h
}

// subHeight is a sub-row's height: flat single line, or an elevated asking
// card with detail and answer pills when answering.
func subHeight(gtx layout.Context, th *theme.Theme, answering bool) int {
	return subRowHeight(gtx, th, answering, answering, answering)
}

// subEntryHeight is sub-row e's laid-out height in v.
func (s *Sidebar) subEntryHeight(gtx layout.Context, v *view, e subEntry, ghost bool) int {
	p := v.prompt(e)
	card := !ghost && asking(p)
	answering := !ghost && s.subAsks(v, e)
	hasDetail := card && p != nil && clampDetail(p.Detail) != ""
	return subRowHeight(gtx, v.th, card, hasDetail, answering)
}

// paneAgent is the agent running in ap.
func paneAgent(ap model.AgentPane) model.Provider {
	if !model.IsAgent(ap.Pane.Provider) && ap.Activity != nil {
		return ap.Activity.Provider
	}
	return ap.Pane.Provider
}

// paneTitle is what an agent pane's sub-row calls it: its own title,
// unless that only names the agent, else its first prompt, else the
// agent's name.
func paneTitle(ap model.AgentPane) string {
	agent := AgentName(paneAgent(ap))
	t := strings.TrimSpace(ap.Pane.Title)
	switch strings.ToLower(t) {
	case "", "~", "claude", "claude code", "codex", "pi", "π", "omp":
	default:
		if !strings.EqualFold(t, agent) {
			return t
		}
	}
	if ap.Pane.Prompt != "" {
		return ap.Pane.Prompt
	}
	return agent
}

// subRowAt draws sub-row e under tab, the lifted copy when ghost, with
// isLast controlling whether the rounded tree connector stops at the curve or
// continues down to the next sibling. It reports whether its dot animates.
func (s *Sidebar) subRowAt(gtx layout.Context, v *view, tab string, e subEntry, ghost, isLast bool) (layout.Dimensions, bool) {
	th := v.th
	r := s.sub(e.id())
	a, p := v.act(e), v.prompt(e)
	card := !ghost && asking(p)
	answering := !ghost && s.subAsks(v, e)
	detail := ""
	if card && p != nil {
		detail = clampDetail(p.Detail)
	}
	hasDrawer := card && (detail != "" || answering)
	w := gtx.Constraints.Max.X
	h := subRowHeight(gtx, th, card, detail != "", answering)
	line, pad, inset := gtx.Sp(th.Sp(theme.Small)*1.5), gtx.Dp(subPad), gtx.Dp(8)
	_, l2 := rowLines(gtx, th)
	rect := image.Rect(gtx.Dp(subIndent), 0, w-gtx.Dp(4), h)
	size := rect.Size()
	rr := gtx.Dp(theme.RadiusControl)
	margin, cardTopPad := 0, pad
	if card {
		rr = gtx.Dp(7)
		margin, cardTopPad = gtx.Dp(subCardMargin), gtx.Dp(5)
	}
	cardRect := image.Rect(0, margin, size.X, size.Y-margin)
	markY := margin + cardTopPad + line/2

	focused := !ghost && tab == v.active && e.id() == s.Pane
	if e.worker != nil {
		focused = !ghost && e.worker.ID == v.active
	}
	hovered := !ghost && (r.hovered() || s.menuWS == e.id())
	accent := th.Yellow
	if p != nil && p.State == model.StatePlanReady {
		accent = th.Purple
	}
	base := th.Sidebar
	ring := color.NRGBA{}
	switch {
	case ghost:
		base = tileHover(th, th.SurfaceSecondary)
	case card:
		base = theme.Mix(th.Sidebar, accent, 0.10)
		ring = theme.Mix(th.Sidebar, accent, 0.24)
		if hovered {
			base = tileHover(th, base)
		}
	case hovered:
		base = tileHover(th, th.Sidebar)
	case focused:
		base = theme.Mix(th.Sidebar, th.Primary, 0.12)
	case e.worker != nil && s.selected[e.worker.ID]:
		base = theme.Mix(th.Sidebar, th.Primary, 0.1)
	}
	cursor := !ghost && s.cursorOn('a', e.id())
	if cursor {
		base = cursorFill(th, base, focused)
	}
	subGuide(gtx, th, rect.Min.X, markY, h, isLast)
	defer op.Offset(rect.Min).Push(gtx.Ops).Pop()
	drawerY := margin + cardTopPad + line + cardTopPad
	drawerBg := base
	if !ghost {
		base = r.fill(gtx, base, hovered)
		if base != th.Sidebar {
			paint.FillShape(gtx.Ops, base, clip.UniformRRect(cardRect, rr).Op(gtx.Ops))
		}
		if hasDrawer {
			drawerBg = drawerFill(th, base)
			c := clip.UniformRRect(cardRect, rr).Push(gtx.Ops)
			paint.FillShape(gtx.Ops, drawerBg, clip.Rect{Min: image.Pt(0, drawerY), Max: image.Pt(size.X, cardRect.Max.Y)}.Op())
			paint.FillShape(gtx.Ops, tileHairline(th, base), clip.Rect{Min: image.Pt(0, drawerY), Max: image.Pt(size.X, drawerY+max(gtx.Dp(1), 1))}.Op())
			c.Pop()
		}
		if cursor {
			cursorRing(gtx, th, cardRect, rr)
		} else {
			drawTileRing(gtx, cardRect, rr, ring)
			if gtx.Focused(&r.click) {
				g := gtx.Dp(3)
				kit.FocusRing(gtx, th, cardRect.Inset(g), max(rr-g, 0))
			}
		}
	}
	// Stacked drawer: line 2 gets full-width mono detail, line 3 gets full-width pills.
	drawerContentY := drawerY + max(gtx.Dp(1), 1) + gtx.Dp(5)
	answerY := drawerContentY
	if detail != "" {
		answerY += l2 + gtx.Dp(5)
	}
	answerG := gtx
	answerG.Constraints = layout.Constraints{Max: image.Pt(max(size.X-2*inset, 0), answerHeight(gtx, th))}
	content := func(gtx layout.Context) layout.Dimensions {
		g := gtx
		g.Constraints = layout.Exact(image.Pt(size.X-2*inset, line))
		o := op.Offset(image.Pt(inset, margin+cardTopPad)).Push(gtx.Ops)
		col := theme.Mix(base, th.Fg, 0.85)
		nameFont := medium(th.UIFont)
		if focused || ghost || card || model.Tier(a) == model.TierAttention {
			col = th.Fg
		}
		if card {
			nameFont = semibold(th.UIFont)
		}
		items := []item{
			{w: func(gtx layout.Context) layout.Dimensions {
				// A 13dp mark in a 14dp slot, as the mock's worker rows.
				o := op.Offset(image.Pt(gtx.Dp(0.5), gtx.Dp(0.5))).Push(gtx.Ops)
				s.subMark(gtx, v, e, base)
				o.Pop()
				return layout.Dimensions{Size: image.Pt(gtx.Dp(14), gtx.Dp(14))}
			}},
			{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
				if (e.worker != nil && s.renaming == e.worker.ID || s.replying == e.id()) && !ghost {
					return s.renameField(gtx, th)
				}
				return label(gtx, th, nameFont, th.Sp(theme.Small), col, subTitle(e))
			}},
		}
		if e.worker != nil {
			// A worker on another machine than the tab it hangs under names it.
			if host := s.hostOf(e.worker.ID); host != s.hostOf(v.rootOf[e.worker.ID]) {
				items = append(items, item{opt: true, w: func(gtx layout.Context) layout.Dimensions { return HostChip(gtx, th, s.Hosts, host, base) }})
			}
		}
		prog := e.pane.Pane.Program
		if prog != nil && agentReport(v.st, e.pane.Pane) {
			prog = nil
		}
		if e.worker != nil {
			prog = v.program[e.worker.ID]
		}
		if prog != nil && stateOnly(*prog) {
			prog = nil // the pill beside it already says the state
		}
		if prog != nil {
			// A build the agent runs: its name and progress, before the agent's dot.
			items = append(items, item{opt: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Readable(StateColor(th, prog.Activity()), base), ProgramChip(*prog))
			}})
		}
		if a != nil {
			// Only the dot: the tab's line 2 counts their states once.
			m := markOf(th, *a)
			items = append(items, item{right: true, w: func(gtx layout.Context) layout.Dimensions { return stateDot(gtx, m, base, v.t(s)) }})
		}
		hrow(g, line, gtx.Dp(8), items...)
		o.Pop()
		if detail != "" {
			g.Constraints = layout.Exact(image.Pt(size.X-2*inset, l2))
			o := op.Offset(image.Pt(inset, drawerContentY)).Push(gtx.Ops)
			label(g, th, th.MonoFont, th.Sp(theme.Caption), th.Readable(accent, drawerBg), detail)
			o.Pop()
		}
		return layout.Dimensions{Size: size}
	}
	cg := gtx
	cg.Constraints = layout.Exact(size)
	if ghost {
		content(cg)
		return layout.Dimensions{Size: image.Pt(w, h)}, false
	}
	area := clip.Rect(cardRect).Push(gtx.Ops)
	event.Op(gtx.Ops, &r.ctx)
	clickable(cg, &r.click, content)
	area.Pop()
	if answering {
		o := op.Offset(image.Pt(inset, answerY)).Push(gtx.Ops)
		answerArea(answerG, th, answerBtns{allow: &r.allow, deny: &r.deny, plan: &r.plan, choices: &r.choices}, *p, drawerBg)
		o.Pop()
	}
	if e.worker != nil && s.menuWS == e.worker.ID {
		// A worker's menu is its tab's, below its sub-row's right end; the
		// menu places itself from where it is drawn, at the anchor.
		btn := gtx.Dp(24)
		pos := image.Pt(size.X-btn, margin)
		at := s.rowAt.Add(rect.Min).Add(pos)
		o := op.Offset(pos).Push(gtx.Ops)
		m := op.Record(gtx.Ops)
		s.menu(gtx, v, *e.worker, image.Rectangle{Min: at, Max: at.Add(image.Pt(btn, line+2*cardTopPad))})
		op.Defer(gtx.Ops, m.Stop())
		o.Pop()
	}
	return layout.Dimensions{Size: image.Pt(w, h)}, model.Pulses(a) && !anim.Reduced()
}

// subGuide draws an opaque 1dp rounded tree connector: a continuous vertical
// trunk from the top of the sub-row curving with a 6dp radius into the mark
// center at (x, y), continuing to h when !isLast and stopping cleanly at the
// curve when isLast.
func subGuide(gtx layout.Context, th *theme.Theme, x, y, h int, isLast bool) {
	col := theme.Mix(th.Sidebar, th.Fg, 0.12)
	lw := float32(max(gtx.Dp(1), 1))
	x0 := float32(x-gtx.Dp(12)) + lw/2
	x1 := float32(x - gtx.Dp(2))
	y1 := float32(y) - lw/2
	r := min(float32(gtx.Dp(6)), max(y1, 0), max(x1-x0, 0))
	const k = 0.5523 // a cubic's control distance for a quarter circle
	if !isLast {
		var trunk clip.Path
		trunk.Begin(gtx.Ops)
		trunk.MoveTo(f32.Pt(x0, 0))
		trunk.LineTo(f32.Pt(x0, float32(h)))
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: trunk.End(), Width: lw}.Op())
	}
	var p clip.Path
	p.Begin(gtx.Ops)
	if isLast {
		p.MoveTo(f32.Pt(x0, 0))
		p.LineTo(f32.Pt(x0, max(y1-r, 0)))
	} else {
		p.MoveTo(f32.Pt(x0, max(y1-r, 0)))
	}
	p.CubeTo(f32.Pt(x0, y1-r+k*r), f32.Pt(x0+r-k*r, y1), f32.Pt(x0+r, y1))
	p.LineTo(f32.Pt(x1, y1))
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: lw}.Op())
}

// subTitle is what a sub-row calls its pane or worker.
func subTitle(e subEntry) string {
	if e.worker != nil {
		return Title(*e.worker)
	}
	return paneTitle(e.pane)
}

// subMark is a sub-row's 12dp mark: the agent's, or for a worker
// without one its state's glyph or a shell's.
func (s *Sidebar) subMark(gtx layout.Context, v *view, e subEntry, base color.NRGBA) layout.Dimensions {
	th := v.th
	if e.worker == nil {
		return AgentMark(gtx, paneAgent(e.pane), gtx.Dp(12), th.Fg)
	}
	if ag := v.agent[e.worker.ID]; ag != "" {
		return AgentMark(gtx, ag, gtx.Dp(12), th.Fg)
	}
	if a := v.act(e); a != nil {
		return stateGlyph(gtx, th, a.State, base, v.t(s))
	}
	return drawIcon(gtx, icTerminal, gtx.Dp(12), th.Muted, 0)
}

// ghostSubs draws tab id's sub-rows under its lifted row and returns
// their height.
func (s *Sidebar) ghostSubs(gtx layout.Context, v *view, id string) int {
	subs := s.shownSubs(v, id)
	if len(subs) == 0 {
		return 0
	}
	y := subsTop(gtx)
	for i, e := range subs {
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		d, _ := s.subRowAt(gtx, v, id, e, true, i == len(subs)-1)
		o.Pop()
		y += d.Size.Y
	}
	return y + subsBottom(gtx)
}

// foldChip is the unified clickable worker fold+count pill on line 2 of a tab
// with sub-rows: [chevron + icPeople + N], tinted blue when any worker works
// and subtle muted otherwise.
func (s *Sidebar) foldChip(gtx layout.Context, v *view, id string, base color.NRGBA, ghost bool) layout.Dimensions {
	th := v.th
	r := s.row(id)
	_, l2 := rowLines(gtx, th)
	n, working := v.workerChip(id)
	open := !s.isFolded(v, id)
	draw := func(gtx layout.Context) layout.Dimensions {
		hovered := !ghost && r.fold.Hovered()
		var bg color.NRGBA
		if working {
			if hovered {
				bg = theme.Mix(base, th.Blue, 0.20)
			} else {
				bg = theme.Mix(base, th.Blue, 0.12)
			}
		} else {
			if hovered {
				bg = theme.Mix(base, th.Fg, 0.10)
			} else {
				bg = theme.Mix(base, th.Fg, 0.05)
			}
		}
		col := chipColor(th, working, bg)
		if !working && hovered {
			col = th.Fg
		}
		pl, pr := gtx.Dp(4), gtx.Dp(5)
		m := op.Record(gtx.Ops)
		gtx.Constraints.Min = image.Point{}
		d := hrowFit(gtx, l2, gtx.Dp(3),
			item{w: func(gtx layout.Context) layout.Dimensions {
				return chevron(gtx, &r.foldT, open, gtx.Dp(10), col)
			}},
			item{w: func(gtx layout.Context) layout.Dimensions {
				return drawIcon(gtx, icPeople, gtx.Dp(11), col, 0)
			}},
			item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, semibold(th.MonoFont), th.Sp(theme.Caption), col, strconv.Itoa(n))
			}},
		)
		call := m.Stop()
		sz := image.Pt(d.Size.X+pl+pr, l2)
		paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: sz}, gtx.Dp(5)).Op(gtx.Ops))
		o := op.Offset(image.Pt(pl, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return layout.Dimensions{Size: sz}
	}
	if ghost {
		return draw(gtx)
	}
	return clickable(gtx, &r.fold, draw)
}

// chipColor is the worker chip's color on base: Blue while any of the
// tab's sub-rows works, else Muted.
func chipColor(th *theme.Theme, working bool, base color.NRGBA) color.NRGBA {
	if working {
		return th.Readable(th.Blue, base)
	}
	return th.Readable(th.Muted, base)
}

// workerChip is how many sub-rows tab id has and whether any works:
// Working in the foreground, or Connecting.
func (v *view) workerChip(id string) (n int, working bool) {
	subs := v.subsOf(id)
	for _, e := range subs {
		if a := v.act(e); a != nil && markOf(v.th, *a).loud && model.Tier(a) != model.TierAttention {
			working = true
		}
	}
	return len(subs), working
}

// chevron draws a disclosure chevron size px wide in col, turning from
// right to down over chevronDur as open becomes true, and back.
func chevron(gtx layout.Context, t *anim.Value, open bool, size int, col color.NRGBA) layout.Dimensions {
	to := float32(0)
	if open {
		to = 1
	}
	t.Set(gtx.Now, to, chevronDur)
	return drawIcon(gtx, icChevronRight, size, col, t.Get(gtx)*math.Pi/2)
}

// subEvents turns clicks on the sub-rows into events: a click on a worker
// is a click on its tab's row, a plain click on a pane focuses it in its
// tab, Allow and Deny answer its prompt, Request changes… opens the field
// for a reply to its plan, a right click opens a worker's tab menu. It
// forgets the sub-rows no longer listed.
func (s *Sidebar) subEvents(gtx layout.Context, v *view, dropped bool) {
	live := map[string]bool{}
	for _, ws := range v.st.Workspaces {
		tab := ws.ID
		subs := v.subsOf(tab)
		if len(subs) > 0 {
			fk := foldSummaryKey(tab)
			live[fk] = true
			if fr := s.subs[fk]; fr != nil {
				for fr.click.Clicked(gtx) {
					if !dropped {
						if s.folded == nil {
							s.folded = map[string]bool{}
						}
						s.folded[tab] = !s.isFolded(v, tab)
					}
				}
			}
		}
		for _, e := range subs {
			id := e.id()
			live[id] = true
			r := s.sub(id)
			for {
				c, ok := r.click.Update(gtx)
				if !ok {
					break
				}
				switch {
				case dropped:
				case e.worker != nil:
					s.click(v, id, c.Modifiers)
				default:
					s.clickPane(v, tab, id, c.Modifiers)
				}
			}
			var asking *model.Activity
			if s.subAnswering(v, e) {
				asking = v.prompt(e)
			}
			s.promptClicks(gtx, &r.allow, &r.deny, &r.choices, asking)
			for r.plan.Clicked(gtx) {
				if subPlanning(v, e) {
					s.startReply(id, v.prompt(e).PaneID)
				}
			}
			s.choiceClicks(gtx, &r.choices, v.prompt(e), func() {
				if e.worker != nil {
					s.click(v, id, 0)
				} else {
					s.clickPane(v, tab, id, 0)
				}
			})
			for {
				ev, ok := gtx.Event(pointer.Filter{Target: &r.ctx, Kinds: pointer.Press})
				if !ok {
					break
				}
				if pe, ok := ev.(pointer.Event); ok && pe.Buttons == pointer.ButtonSecondary && e.worker != nil {
					s.toggleMenu(id)
				}
			}
		}
	}
	for id, r := range s.subs {
		if !live[id] {
			delete(s.subs, id)
			continue
		}
		for _, c := range []*widget.Clickable{&r.click, &r.allow, &r.deny, &r.plan} {
			for {
				if _, ok := c.Update(gtx); !ok {
					break
				}
			}
		}
	}
	// why: a fold is the user's choice and outlives the view. The view
	// holds one session of one host, so a tab missing from it may only be
	// on another session or host the window switched to, and forgetting
	// its fold there unfolded it on the way back.
	// ponytail: one entry per folded tab for the window's life; prune by
	// tabs every host closed if that ever matters.
}

// clickPane is a click on pane's sub-row in tab: Ctrl and Shift select the
// tab as a click on its row does, Alt peeks at the pane, a plain click
// shows the tab with that pane focused.
func (s *Sidebar) clickPane(v *view, tab, pane string, mods key.Modifiers) {
	if mods.Contain(key.ModAlt) {
		s.events = append(s.events, Peek{WorkspaceID: tab, PaneID: pane})
		return
	}
	if mods.Contain(key.ModShortcut) || mods.Contain(key.ModShift) {
		s.click(v, tab, mods)
		return
	}
	clear(s.selected)
	s.anchor = tab
	s.events = append(s.events, SelectWorkspace{WorkspaceID: tab, PaneID: pane})
}
