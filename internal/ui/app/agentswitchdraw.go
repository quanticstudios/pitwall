package app

import (
	"fmt"
	"image"
	"strings"

	"gioui.org/io/event"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// agentDraw is the agent switcher's pointer tags and its rows' clicks.
type agentDraw struct {
	backdrop, card int
	rows           []widget.Clickable
}

// drawAgentSwitcher draws the agent switcher over a dimmed window once its
// chord is held past agentListDelay: the agent tabs most recent first, the
// highlighted one ringed, the keys along the bottom. A press outside the
// card cancels it.
func (u *ui) drawAgentSwitcher(gtx gl.Context, st *model.State) {
	s, th := &u.nav.agents, u.th
	if !s.isOpen() {
		return
	}
	if !s.visible(gtx.Now) {
		gtx.Execute(op.InvalidateCmd{At: s.openedAt.Add(agentListDelay)})
		return
	}
	if s.shownAt.IsZero() {
		s.shownAt = gtx.Now
	}
	t := anim.At(gtx, s.shownAt, anim.Overlay)
	if u.backdrop(gtx, t, &u.agentDraw.backdrop) {
		s.close()
		return
	}
	var rows []model.Workspace
	sel := -1
	for i, id := range s.ids {
		if w := findWorkspace(st, id); w != nil {
			if i == s.sel {
				sel = len(rows)
			}
			rows = append(rows, *w)
		}
	}

	if len(u.agentDraw.rows) < len(rows) {
		u.agentDraw.rows = make([]widget.Clickable, len(rows))
	}
	for i := range rows {
		for u.agentDraw.rows[i].Clicked(gtx) {
			s.close()
			u.nav.selectWorkspace(st, rows[i].ID, "")
			gtx.Execute(op.InvalidateCmd{})
			return
		}
	}

	size := gtx.Constraints.Max
	pad, rowH, gap, footH := gtx.Dp(16), gtx.Dp(52), gtx.Dp(4), gtx.Dp(44)
	tc, tsz := textCall(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, "Agents")
	head := pad + tsz.Y + gtx.Dp(12)
	w := min(gtx.Dp(560), size.X-gtx.Dp(48))
	h := min(head+max(1, len(rows))*(rowH+gap)-gap+pad+footH, size.Y-gtx.Dp(64))
	defer u.overlayCard(gtx, t, w, h, &u.agentDraw.card)()

	o := op.Offset(image.Pt(pad, pad)).Push(gtx.Ops)
	tc.Add(gtx.Ops)
	o.Pop()
	cc, _ := textCall(gtx, th, th.UIFont, th.Sp(theme.Body), th.Muted, fmt.Sprint(len(rows)))
	o = op.Offset(image.Pt(pad+tsz.X+gtx.Dp(8), pad+gtx.Dp(2))).Push(gtx.Ops)
	cc.Add(gtx.Ops)
	o.Pop()

	listTop, listBot := head, h-footH-pad
	listW := w - 2*pad
	listRect := image.Rect(0, listTop, w, listBot)
	s.list.handleScroll(gtx, listRect, len(rows), rowH, gap)
	hy := s.list.update(gtx, sel, len(rows), rowH, gap, listTop, listBot-listTop)
	hl := image.Rect(pad, hy, pad+listW, hy+rowH)
	lc := clip.Rect(listRect).Push(gtx.Ops)
	event.Op(gtx.Ops, &s.list.tag) // on the list's clip, so the wheel reaches it over the rows
	if sel >= 0 {
		u.highlight(gtx, hl, false)
	}
	for i, ws := range rows {
		ry := listTop + i*(rowH+gap) - s.list.scroll
		if ry+rowH < listTop || ry > listBot {
			continue
		}
		o := op.Offset(image.Pt(pad, ry)).Push(gtx.Ops)
		rg := gtx
		rg.Constraints = gl.Exact(image.Pt(listW, rowH))
		kit.Clickable(rg, &u.agentDraw.rows[i], func(gtx gl.Context) gl.Dimensions {
			u.agentRow(gtx, st, ws, image.Pt(listW, rowH))
			return gl.Dimensions{Size: image.Pt(listW, rowH)}
		})
		o.Pop()
	}
	if sel >= 0 {
		u.highlight(gtx, hl, true)
	}
	if len(rows) == 0 {
		drawText(gtx, th, image.Pt(pad+gtx.Dp(12), listTop+gtx.Dp(12)), th.UIFont, th.Sp(theme.Body), th.Muted, "No agent tab is open.")
	}
	lc.Pop()

	paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.08), clip.Rect{Min: image.Pt(1, h-footH), Max: image.Pt(w-1, h-footH+1)}.Op())
	o = op.Offset(image.Pt(pad, h-footH)).Push(gtx.Ops)
	u.drawHints(gtx, footH, [][2]string{{"Tab ↓", "down"}, {"Shift+Tab ↑", "up"}, {"Let go of " + modName(s.mods), "switch"}, {"Esc", "cancel"}})
	o.Pop()
}

// agentRow draws agent tab ws as one row: its agent mark, its title, its
// session and host muted below, and its state chip on the right.
func (u *ui) agentRow(gtx gl.Context, st *model.State, ws model.Workspace, size image.Point) {
	th := u.th
	px := gtx.Dp(12)
	mark := gtx.Dp(18)
	x := px
	o := op.Offset(image.Pt(x, (size.Y-mark)/2)).Push(gtx.Ops)
	sidebar.TabMark(gtx, st, ws, mark, th.Muted, th.Fg)
	o.Pop()
	x += mark + gtx.Dp(12)

	right := size.X - px
	var acts []model.Activity
	for _, a := range st.Activities {
		if a.WorkspaceID == ws.ID {
			acts = append(acts, a)
		}
	}
	if a := model.Aggregate(acts); a != nil {
		bg, fg := chipColors(th, a.State)
		c, cs := chip(gtx, th, bg, theme.Transparent, fg, sidebar.PillText(*a))
		right -= cs.X
		o := op.Offset(image.Pt(right, (size.Y-cs.Y)/2)).Push(gtx.Ops)
		c.Add(gtx.Ops)
		o.Pop()
		right -= gtx.Dp(12)
	}

	var where []string
	if sn := st.Session(ws.SessionID); sn != nil {
		where = append(where, sn.Name)
	}
	if h := u.hostOf(ws.ID); h != "" {
		where = append(where, h)
	}
	tg := gtx
	tg.Constraints.Max.X = max(0, right-x)
	nc, nsz := textCall(tg, th, semibold(th.UIFont), th.Sp(theme.Body), th.Fg, tabTitle(ws))
	wc, wsz := textCall(tg, th, th.UIFont, th.Sp(theme.Small), th.Muted, strings.Join(where, " · "))
	y := (size.Y - nsz.Y - wsz.Y - gtx.Dp(2)) / 2
	o = op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	nc.Add(gtx.Ops)
	o.Pop()
	o = op.Offset(image.Pt(x, y+nsz.Y+gtx.Dp(2))).Push(gtx.Ops)
	wc.Add(gtx.Ops)
	o.Pop()
}

// modName is the modifier whose release switches, as the keys name it.
func modName(m key.Modifiers) string {
	for _, n := range []struct {
		m    key.Modifiers
		name string
	}{{key.ModCtrl, "Ctrl"}, {key.ModAlt, "Alt"}, {key.ModSuper, "Super"}, {key.ModCommand, "Cmd"}} {
		if m&n.m != 0 {
			return n.name
		}
	}
	return "the key"
}
