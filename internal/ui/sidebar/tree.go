package sidebar

import (
	"fmt"
	"image"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// rowLines are a tab row's line heights, 1.5 times its body and caption
// text, so the row grows with [font] ui_size.
func rowLines(gtx layout.Context, th *theme.Theme) (l1, l2 int) {
	return gtx.Sp(th.Sp(theme.Body) * 1.5), gtx.Sp(th.Sp(theme.Caption) * 1.5)
}

// rowHeight is a tab row's height: py-2, line 1, gap-1, line 2, py-2.
func rowHeight(gtx layout.Context, th *theme.Theme) int {
	l1, l2 := rowLines(gtx, th)
	return gtx.Dp(8) + l1 + gtx.Dp(4) + l2 + gtx.Dp(8)
}

// place lays the tree out in content pixels, top-level items in order: a
// run of ungrouped tabs between pt-1 and pb-1, gap-0.5 apart; a group as
// its separator (unless first), 6dp, its header and, when expanded, its tabs
// laid out the same way. It returns the elements and the height.
func (s *Sidebar) place(gtx layout.Context, v *view) ([]elem, int) {
	var out []elem
	rowH := rowHeight(gtx, v.th)
	y := 0
	s.queue = s.queue[:0]
	run := false // inside a run of tab rows
	in := 0      // a host's section's indent (HostSections)
	var row func(id, g, root string)
	row = func(id, g, root string) {
		y += gtx.Dp(tileGap) // each tab is its own tile
		x := in
		if g != "" {
			x += gtx.Dp(groupIndent)
		}
		if root != "" {
			x += gtx.Dp(kidIndent)
		}
		h := rowH + v.linesHeight(gtx, id) + s.actsHeight(gtx, v, id)
		if s.fleet(v, id) {
			h += fleetHeight(gtx, v.th)
		}
		out = append(out, elem{kind: 's', id: id, parent: root, group: g, x: x, top: y, bot: y + h})
		y, run = y+h, true
		y = s.placeSubs(gtx, v, id, g, x, y, &out)
		for _, k := range s.kidsShown(v, id) {
			row(k.ID, g, id)
		}
	}
	endRun := func() {
		if run {
			y, run = y+gtx.Dp(4), false
		}
	}
	items := func(ids []string) {
		for i, id := range ids {
			if !v.groups[id] {
				row(id, "", "")
				continue
			}
			endRun()
			top := y
			if i > 0 {
				y += gtx.Dp(6) + 1 // mt-1.5 border-t
			}
			y += gtx.Dp(6) // pt-1.5, the first group's too
			head := y
			y += gtx.Dp(32)
			out = append(out, elem{kind: 'g', id: id, group: id, x: in, top: top, bot: y, head: head})
			if s.isExpanded(id) {
				for _, ws := range v.byProject[id] {
					row(ws.ID, id, "")
				}
				if len(v.byProject[id]) == 0 {
					y += gtx.Dp(8) // an empty group keeps its pt-1 pb-1
				}
				endRun()
			}
			y = s.placeQueue(gtx, v, id, len(out)-1, y)
		}
		endRun()
	}
	if !v.sectioned {
		items(v.top)
		y = s.placeQueue(gtx, v, "", len(out)-1, y)
		return out, y + gtx.Dp(6) // pb-1.5
	}
	// A shared session: each machine's line, then its items, which the
	// line's machine owns; this machine's queue ends its section.
	for k, h := range v.hosts {
		top := y
		y += s.machineGap(gtx, k == 0)
		head := y
		y += s.machineHeight(gtx)
		from := len(out)
		out = append(out, elem{kind: 'm', id: h, host: h, top: top, bot: y, head: head})
		if s.sectionFolded(v, h) {
			continue
		}
		in = 0
		if s.HostSections && h != "" {
			in = gtx.Dp(machineIndent)
		}
		items(v.partOf(h))
		if h == "" {
			y = s.placeQueue(gtx, v, "", len(out)-1, y)
		}
		for j := from; j < len(out); j++ {
			out[j].host = h
		}
	}
	return out, y + gtx.Dp(6) // pb-1.5
}

// placeSubs appends tab id's shown sub-rows from y, x in, in group g, to
// out, reserving room for a folded summary chip when sub-rows are hidden,
// and returns the y below them.
func (s *Sidebar) placeSubs(gtx layout.Context, v *view, id, g string, x, y int, out *[]elem) int {
	if s.showFoldSummary(v, id) {
		y += foldSummaryHeight(gtx, v.th)
	}
	subs := s.shownSubs(v, id)
	if len(subs) > 0 {
		y += subsTop(gtx)
	}
	for _, e := range subs {
		h := s.subEntryHeight(gtx, v, e, false)
		*out = append(*out, elem{kind: 'a', id: e.id(), parent: id, worker: e.worker != nil, group: g, x: x, top: y, bot: y + h})
		y += h
	}
	if len(subs) > 0 {
		y += subsBottom(gtx)
	}
	return y
}

// noteExpands starts the entrance of a group's rows when it opens, after
// the first frame.
func (s *Sidebar) noteExpands(now time.Time, v *view) {
	first := s.wasExpanded == nil
	if first {
		s.wasExpanded, s.expandAt = map[string]bool{}, map[string]time.Time{}
	}
	for _, p := range v.st.Projects {
		on := s.isExpanded(p.ID)
		if on && !s.wasExpanded[p.ID] && !first {
			s.expandAt[p.ID] = now
		}
		s.wasExpanded[p.ID] = on
	}
}

// tree draws the elements, each at its slide offset, the carried ones
// under the pointer instead. It reports whether an agent animation runs
// and whether rows or a drag are moving.
func (s *Sidebar) tree(gtx layout.Context, v *view, top int) (layout.Dimensions, bool, bool) {
	place := s.place
	if v.inbox {
		place = s.placeInbox
	}
	elems, total := place(gtx, v)
	s.elems, s.inboxDrawn = elems, v.inbox
	s.noteExpands(gtx.Now, v)
	s.cardAt = ""
	s.cursorFrame(gtx, v, elems, total)
	offs, moving := s.animate(gtx, elems, total)
	s.sliding = moving
	animating := false
	byID := v.byID
	if byID == nil {
		byID = make(map[string]model.Workspace, len(v.st.Workspaces))
		for _, ws := range v.st.Workspaces {
			byID[ws.ID] = ws
		}
	}
	viewH := gtx.Constraints.Max.Y
	d := s.list.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		w := gtx.Constraints.Max.X
		viewTop := s.list.Position.Offset
		viewBot := viewTop + viewH
		inView := func(y0, y1 int) bool {
			return viewH <= 0 || (y1 > viewTop && y0 < viewBot)
		}
		n := 0 // rows so far, for their digits
		for i, e := range elems {
			digit := ""
			if e.kind == 's' {
				if n < len(s.Numbers) && s.Numbers[n] {
					digit = fmt.Sprint(n + 1)
				}
				n++
			}
			if s.drag.active && s.carried(e) {
				continue
			}
			y := e.top + int(offs[i]+0.5)
			ey1 := y + (e.bot - e.top)
			if e.kind == 'm' {
				if s.HostSections && e.host != "" {
					// The rule runs from the header to the section's last row.
					bot := ey1
					for j := i + 1; j < len(elems) && elems[j].kind != 'm'; j++ {
						if !(s.drag.active && s.carried(elems[j])) {
							bot = max(bot, elems[j].bot+int(offs[j]+0.5))
						}
					}
					if inView(y+e.head-e.top, bot) {
						sectionRule(gtx, v.th, s.Hosts, e.host, y+e.head-e.top, bot)
					}
				}
				if !inView(y, ey1) && s.hostColor != e.id {
					continue
				}
				x := 0
				if s.HostSections && e.host != "" {
					x = gtx.Dp(machineIndent) // inside its rule, as its rows are
				}
				o := op.Offset(image.Pt(x, y+e.head-e.top)).Push(gtx.Ops)
				hg := gtx
				hg.Constraints = layout.Exact(image.Pt(w-x, e.bot-e.head))
				s.machineHeader(hg, v, e.id)
				o.Pop()
				continue
			}
			if e.kind == 'h' {
				if !inView(y, ey1) {
					continue
				}
				o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
				hg := gtx
				hg.Constraints = layout.Exact(image.Pt(w, e.bot-e.top))
				sec := headerSection(e)
				s.sectionHeader(hg, v, sec, len(v.sections[sec]))
				o.Pop()
				continue
			}
			if e.kind == 'g' {
				if !inView(y, ey1) && s.groupMenu != e.id && s.appearance != e.id && s.renamingGroup != e.id {
					continue
				}
				if e.head > e.top {
					sy := y + gtx.Dp(6)
					paint.FillShape(gtx.Ops, theme.Mix(v.th.Sidebar, v.th.Border, 0.6), clip.Rect{Min: image.Pt(0, sy), Max: image.Pt(w, sy+1)}.Op())
				}
				s.rowAt = image.Pt(gtx.Dp(listPad)+e.x, top+y+e.head-e.top-s.list.Position.Offset)
				o := op.Offset(image.Pt(e.x, y+e.head-e.top)).Push(gtx.Ops)
				hg := gtx
				hg.Constraints.Max.X = w - e.x
				if p, ok := v.projects[e.id]; ok {
					s.projectHeader(hg, v, p)
				} else if v.projects == nil {
					for _, p := range v.st.Projects {
						if p.ID == e.id {
							s.projectHeader(hg, v, p)
						}
					}
				}
				o.Pop()
				continue
			}
			visBot := ey1
			if e.kind == 's' && s.showFoldSummary(v, e.id) {
				visBot += foldSummaryHeight(gtx, v.th)
			}
			vis := inView(y, visBot)
			if !vis && s.menuWS != e.id && s.renaming != e.id && s.replying != e.id && s.reply.ws != e.id && s.hover.shown != e.id {
				continue
			}
			s.rowAt = image.Pt(gtx.Dp(listPad)+e.x, top+y-s.list.Position.Offset)
			// A group's rows fade in as it opens, from 4dp up.
			t := float32(1)
			if at, ok := s.expandAt[e.group]; ok {
				t = anim.At(gtx, at, anim.Expand)
			}
			o := op.Offset(image.Pt(e.x, y-int(float32(gtx.Dp(4))*(1-t)))).Push(gtx.Ops)
			tab := e.id
			if e.kind == 'a' {
				tab = e.parent // a worker recedes with its parent
			}
			if s.receded(v, tab) {
				t *= recede
			}
			fade := paint.PushOpacity(gtx.Ops, t)
			rg := gtx
			rg.Constraints.Max.X = w - e.x
			var a bool
			if e.kind == 'a' {
				if se, ok := v.sub(e.parent, e.id); ok {
					isLast := i+1 >= len(elems) || elems[i+1].kind != 'a' || elems[i+1].parent != e.parent
					_, a = s.subRowAt(rg, v, e.parent, se, false, isLast)
				}
			} else {
				if e.parent != "" {
					workerGuide(rg, v.th, e.bot-e.top)
				}
				_, a = s.workspaceRow(rg, v, byID[e.id], false, digit)
				if s.showFoldSummary(v, e.id) {
					so := op.Offset(image.Pt(0, e.bot-e.top)).Push(gtx.Ops)
					s.foldSummaryChip(rg, v, e.id)
					so.Pop()
				}
			}
			fade.Pop()
			o.Pop()
			if (e.kind == 's' || e.worker) && e.id == s.hover.shown {
				s.cardAt, s.cardY = e.id, y
			}
			if vis {
				animating = animating || a
			}
		}
		qHead, qRow := queueHeights(gtx)
		for _, b := range s.queue {
			if s.drag.active && s.drag.kind == 'g' && s.drag.id == b.group {
				continue // the lifted group is drawn without it
			}
			y := b.top
			if b.after >= 0 {
				y += int(offs[b.after] + 0.5)
			}
			if !inView(y, y+qHead+len(b.tasks)*qRow+gtx.Dp(4)) {
				continue
			}
			o := op.Offset(image.Pt(b.x, y)).Push(gtx.Ops)
			s.drawQueue(gtx, v.th, b)
			o.Pop()
		}
		return layout.Dimensions{Size: image.Pt(w, total)}
	})
	if s.list.Position.Offset != s.scroll {
		s.hover.dismiss() // the rows moved under the pointer
	}
	s.cardY += top - s.list.Position.Offset
	s.scroll = s.list.Position.Offset
	if s.dragOverlay(gtx, v, d.Size) {
		moving = true
	}
	return d, animating, moving
}
