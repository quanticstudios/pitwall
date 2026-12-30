package sidebar

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// subAsksAny reports whether tab id has sub-rows and any of them is asking
// for the user's input. Because shownSubs always keeps every asking sub-row,
// this matches checking shownSubs without needing sidebar fold state.
func (v *view) subAsksAny(id string) bool {
	for _, e := range v.subsOf(id) {
		if asking(v.prompt(e)) {
			return true
		}
	}
	return false
}

// rowActivity is the activity a tab's parent row renders with. When a tab has
// sub-rows and any shown sub-row is asking, the parent stays calm on its own
// activity (or non-asking panes for multi-agent tabs) so only the asking
// sub-row elevates. v.activity[id] is unchanged for group summaries and inbox.
func (v *view) rowActivity(id string) *model.Activity {
	if v.subAsksAny(id) {
		own := v.ownActivity(id)
		if v.agents[id] != nil && asking(own) {
			var calm []model.Activity
			for _, ap := range v.agents[id] {
				if ap.Activity != nil && !asking(ap.Activity) {
					calm = append(calm, *ap.Activity)
				}
			}
			return model.Aggregate(calm)
		}
		return own
	}
	return v.activity[id]
}

// workspaceRow draws tab ws's row: its agent's mark or its state icon,
// title and pill, then the branch with its diff stats, port and PR chips
// (or the folder) and the time, or "Merged", which the "…" menu trigger and
// "×", after Archive once merged, cover on hover. A ghost row is the
// lifted copy under the pointer: no input, no hover buttons, its fill left
// to the caller. A digit other than "" takes the place of the mark or icon.
func (s *Sidebar) workspaceRow(gtx layout.Context, v *view, ws model.Workspace, ghost bool, digit string) (layout.Dimensions, bool) {
	th := v.th
	r := s.row(ws.ID)
	a := v.rowActivity(ws.ID)
	isActive := ws.ID == v.active
	stats, hasStats := v.st.Stats[ws.ID]
	pr, hasPR := v.st.PRs[ws.ID]
	merged := hasPR && pr.State == model.PRMerged
	title := Title(ws)

	w := gtx.Constraints.Max.X
	l1, l2 := rowLines(gtx, th)
	h := rowHeight(gtx, th) + v.linesHeight(gtx, ws.ID)
	if !ghost {
		h += s.actsHeight(gtx, v, ws.ID)
	}
	subs := len(v.subsOf(ws.ID)) > 0
	fleet := s.fleet(v, ws.ID)
	if fleet {
		h += fleetHeight(gtx, th)
	}
	rect := image.Rect(0, 0, w, h)
	rr := gtx.Dp(tileRadius)

	// Allow and Deny answer the tab's own agent, not a worker folded in.
	own := v.ownActivity(ws.ID)
	answering := s.answering(v, ws.ID, ghost, own)
	planning := s.planning(v, ws.ID, ghost, own)
	askingRow := s.replyable(v, ws.ID, ghost, own)
	restart := !ghost && !answering && !planning && !askingRow && s.Restartable != nil && s.Restartable(ws.ID)
	acting := answering || planning || askingRow || restart
	why := whyLine(a)
	prog := v.showProgram(ws.ID, why)
	_, isCard := cardAccent(th, a)
	hasDrawer := !ghost && isCard && (why != "" || answering || planning || askingRow)

	pad := gtx.Dp(8)
	lineGap := gtx.Dp(4)
	if hasDrawer {
		pad = gtx.Dp(6)
		lineGap = gtx.Dp(2)
	}

	animating := (model.Pulses(a) || ws.Council.Sitting()) && !ghost && !anim.Reduced()
	hovered := !ghost && r.hovered()
	selected := s.selected[ws.ID] && !ghost
	base := tileStyle(th, a, selected || isActive && !ghost)
	ring := color.NRGBA{}
	if !ghost {
		ring = tileRing(th, a, selected || isActive)
	}
	if hovered {
		base = tileHover(th, base)
	}
	unseen := v.unseen[ws.ID]
	if ghost {
		unseen = nil
	} else if unseen != nil && v.subAsksAny(ws.ID) && (unseen.WorkspaceID != ws.ID || v.agents[ws.ID] != nil && asking(unseen)) {
		unseen = nil
	}
	// The active row's fill keeps clear of state tints; an action card is tinted already.
	if unseen != nil && !isActive && !isCard {
		base = theme.Mix(base, StateColor(th, unseen.State), 0.1)
	}
	if ws.Color != "" {
		base = theme.Mix(base, th.ProjectColor(ws.Color), 0.1)
	}
	cursor := !ghost && s.cursorOn('s', ws.ID)
	if cursor {
		base = cursorFill(th, base, isActive)
	}
	drawerY := rowHeight(gtx, th) - gtx.Dp(8)
	if prog != nil {
		drawerY += gtx.Dp(statusGap) + l2
	}
	drawerY += statusHeight(gtx, th, ws.Status)
	drawerBg := base
	if ghost {
		base = th.SurfaceSecondary
	} else {
		base = r.fill(gtx, base, hovered)
		r.tile = base
		drawTile(gtx, th, rect, base)
		if hasDrawer {
			drawerBg = drawerFill(th, base)
			c := clip.UniformRRect(rect, rr).Push(gtx.Ops)
			paint.FillShape(gtx.Ops, drawerBg, clip.Rect{Min: image.Pt(0, drawerY), Max: image.Pt(w, h)}.Op())
			paint.FillShape(gtx.Ops, tileHairline(th, base), clip.Rect{Min: image.Pt(0, drawerY), Max: image.Pt(w, drawerY+max(gtx.Dp(1), 1))}.Op())
			c.Pop()
		}
		if !cursor {
			drawTileRing(gtx, rect, rr, ring)
		}
	}
	if cursor {
		cursorRing(gtx, th, rect, rr)
	} else if !ghost && gtx.Focused(&r.click) {
		g := gtx.Dp(3)
		kit.FocusRing(gtx, th, rect.Inset(g), rr-g)
	}
	if unseen != nil {
		// Something here wants the user: an accent bar down the left edge.
		bar := image.Rect(gtx.Dp(2), gtx.Dp(10), gtx.Dp(5), h-gtx.Dp(10))
		paint.FillShape(gtx.Ops, StateColor(th, unseen.State), clip.UniformRRect(bar, bar.Dx()/2).Op(gtx.Ops))
	}

	// "…" then "×" show on hover in place of line 2's state. The ×'s strokes
	// end at the content's right inset; its 24dp hit area runs past them.
	showMore := !ghost && !s.Touch && ((hovered && !s.drag.active) || s.menuWS == ws.ID)
	btn, glyph := gtx.Dp(24), gtx.Dp(16)
	x := (btn-glyph)/2 + glyph/4 // the button's edge to the ×'s edge
	settle := showMore && s.settleShows(v, ws.ID) && !answering && !planning && !askingRow
	// The answers sit in the full-width drawer on action cards, or aligned with
	// line 2 for standalone Restart.
	left := gtx.Dp(12)
	answerX := left + gtx.Dp(20)
	answerW := max(w-2*left-gtx.Dp(20), 0)
	answerBase := base
	if hasDrawer {
		answerX = left
		answerW = max(w-2*left, 0)
		answerBase = drawerBg
	}
	answerG := gtx
	answerG.Constraints = layout.Constraints{Max: image.Pt(answerW, answerHeight(gtx, th))}
	answerY := rowHeight(gtx, th) - gtx.Dp(8) + v.linesHeight(gtx, ws.ID) + gtx.Dp(actsGap)
	content := func(gtx layout.Context) layout.Dimensions {
		// pl-3 pr-3
		inner := w - 2*left
		gtx.Constraints = layout.Exact(image.Pt(inner, l1))
		off := op.Offset(image.Pt(left, pad)).Push(gtx.Ops)
		nameCol, bold := titleStyle(th, a)
		nameFont := medium(th.UIFont)
		if bold || isActive || ghost {
			nameCol, nameFont = th.Fg, semibold(th.UIFont)
		}
		if s.hostDown(ws.ID) {
			nameCol = th.Readable(th.Muted, base) // offline: the last state the window had
		}
		items := []item{
			{w: func(gtx layout.Context) layout.Dimensions {
				if digit != "" {
					return gotoDigit(gtx, th, digit, isActive, base)
				}
				return s.stateIcon(gtx, v, ws, a, isActive, base)
			}},
			{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
				if (s.renaming == ws.ID || s.replying == ws.ID) && !ghost {
					return s.renameField(gtx, th)
				}
				return label(gtx, th, nameFont, th.Sp(theme.Body), nameCol, title)
			}},
		}
		if ws.Pinned {
			items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
				return drawIcon(gtx, icPin, gtx.Dp(11), th.Readable(th.Muted, base), 0)
			}})
		}
		if v.cold[ws.ID] {
			// Quiet: the prompt cache ran out, so the next message re-reads the context.
			items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
				return drawIcon(gtx, icClock, gtx.Dp(11), th.Readable(th.TextQuiet, base), 0)
			}})
		}
		if ws.Profile != "" {
			items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
				col := th.Primary
				if c := s.Profiles[ws.Profile].Color; c != "" {
					col = theme.Hex(string(c))
				}
				d := gtx.Dp(6)
				paint.FillShape(gtx.Ops, col, clip.Ellipse(image.Rect(0, 0, d, d)).Op(gtx.Ops))
				return layout.Dimensions{Size: image.Pt(d, d)}
			}})
		}
		// pl-5 under the name, text-[11px] muted; the time quieter, both kept
		// at 4.5:1 on the row.
		muted := th.Readable(th.Muted, base)
		quiet := th.Readable(th.TextQuiet, base)
		host, down := s.hostOf(ws.ID), s.hostDown(ws.ID)
		inRepo := ws.Branch != ""
		if c := ws.Council; c.Sitting() {
			items = append(items, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return councilChip(gtx, th, v.t(s), c, base)
			}})
		}
		// The right column's line 1: compact timestamp or status text.
		if txt, col := s.timeText(v, ws, a, inRepo && merged, down, host, muted, quiet); txt != "" {
			items = append(items, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Caption), col, txt)
			}})
		}
		hrow(gtx, l1, gtx.Dp(8), items...)
		off.Pop()

		if v.remote[ws.ID] {
			// Under the agent's mark, soft so it never outshouts the pill.
			sz := gtx.Dp(12)
			off = op.Offset(image.Pt(left, pad+l1+lineGap+(l2-sz)/2)).Push(gtx.Ops)
			drawIcon(gtx, icRadio, sz, theme.Mix(base, th.Green, 0.6), 0)
			off.Pop()
		}
		gtx.Constraints = layout.Exact(image.Pt(inner-gtx.Dp(20), l2))
		off = op.Offset(image.Pt(left+gtx.Dp(20), pad+l1+lineGap)).Push(gtx.Ops)
		where := ws.Branch
		if !inRepo {
			where = model.ShortPath(v.st.LivePath(ws))
		}
		var line []item
		if subs {
			line = append(line, item{w: func(gtx layout.Context) layout.Dimensions {
				return s.foldChip(gtx, v, ws.ID, base, ghost)
			}})
		}
		// The inbox mixes groups: each row names its own.
		if g := v.groupOf(ws.ID); v.inbox && g != "" {
			if p, ok := v.projects[g]; ok {
				line = append(line, item{w: func(gtx layout.Context) layout.Dimensions { return s.groupTag(gtx, v, p, muted) }})
			} else if v.projects == nil {
				if i := slices.IndexFunc(v.st.Projects, func(p model.Project) bool { return p.ID == g }); i >= 0 {
					line = append(line, item{w: func(gtx layout.Context) layout.Dimensions { return s.groupTag(gtx, v, v.st.Projects[i], muted) }})
				}
			}
		}
		// A machine's line names it in the tree; a worker under a parent
		// of another machine names its own.
		if host != "" && !v.sectioned && !s.AllHosts || v.rootOf[ws.ID] != "" && host != s.hostOf(v.rootOf[ws.ID]) {
			line = append(line, item{w: func(gtx layout.Context) layout.Dimensions { return HostChip(gtx, th, s.Hosts, host, base) }})
		}
		if down && own != nil && model.Tier(own) == model.TierAttention {
			where = answerLater(host)
		}
		// On a desktop, Allow and Deny leave it a few letters at most (a phone's row has room),
		// and the hover card has it; a title that says the same ("~" for
		// home) needs no second word.
		if where != title {
			// It keeps a readable start before the chips after it get room,
			// and cuts the rest, in the inbox beside its group tag too.
			line = append(line, item{shrink: true, min: gtx.Dp(56), w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), muted, where)
			}})
		}
		// The port chip, the PR chip and the radar mark give way, in that
		// order, to Allow and Deny or a long time; the hover card has them
		// all. The diff lives in the hover card and the board, not here.

		// The first open port of the tab's block, else of a server the tab
		// started: a dev server. On a remote host it shows only when a local
		// dev proxy forwards that host's ports.
		if port, _ := tabPort(v.st, ws.ID); port > 0 && !s.HidePorts && (s.tabHost(ws.ID) == "" || s.RemoteDevProxyPort > 0) {
			line = append(line, item{opt: true, w: func(gtx layout.Context) layout.Dimensions {
				if ghost {
					return PortChip(gtx, th, port, base, false)
				}
				return clickable(gtx, &r.port, func(gtx layout.Context) layout.Dimensions { return PortChip(gtx, th, port, base, r.port.Hovered()) })
			}})
		}
		if inRepo && hasPR {
			line = append(line, item{opt: true, w: func(gtx layout.Context) layout.Dimensions {
				if ghost {
					return PRChip(gtx, th, pr, base)
				}
				return clickable(gtx, &r.pr, func(gtx layout.Context) layout.Dimensions { return PRChip(gtx, th, pr, base) })
			}})
		}
		line = append(line, mergeGreenMark(v, ws.AutoMerge)...)
		line = append(line, radarMark(v, ws.ID)...)
		if inRepo && hasStats && stats.MergeStatus == model.MergeConflicts {
			// The hover card says it in words.
			line = append(line, item{opt: true, w: func(gtx layout.Context) layout.Dimensions {
				return drawIcon(gtx, icGitMerge, gtx.Dp(11), th.Red, 0)
			}})
		}
		switch {
		case showMore:
			n := 2
			if merged {
				n++ // Archive
			}
			if settle {
				n++
			}
			line = append(line, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(n*btn-x, 0)}
			}})
		case a != nil && down:
			line = append(line, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return stateWord(gtx, th, stateMark{word: "Offline", dot: th.Muted, ring: true}, base, l2, 0)
			}})
		case a != nil && !v.seenDone(ws.ID, a):
			m := markOf(th, *a)
			line = append(line, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return stateWord(gtx, th, m, base, l2, v.t(s))
			}})
		}
		hrow(gtx, l2, gtx.Dp(6), line...)
		off.Pop()
		y := pad + l1 + lineGap + l2
		if prog != nil {
			y += gtx.Dp(statusGap)
			gtx.Constraints = layout.Exact(image.Pt(inner-gtx.Dp(20), l2))
			off = op.Offset(image.Pt(left+gtx.Dp(20), y)).Push(gtx.Ops)
			programLine(gtx, th, *prog, base, muted, l2)
			off.Pop()
			y += l2
		}
		if ws.Status != "" {
			// Under line 2, in its column and color.
			y += gtx.Dp(statusGap)
			gtx.Constraints = layout.Exact(image.Pt(inner-gtx.Dp(20), l2))
			off = op.Offset(image.Pt(left+gtx.Dp(20), y)).Push(gtx.Ops)
			label(gtx, th, th.UIFont, th.Sp(theme.Caption), muted, ws.Status)
			off.Pop()
			y += l2
		}
		if why != "" {
			if hasDrawer {
				// Full-width mono command/reason inside the card drawer.
				gtx.Constraints = layout.Exact(image.Pt(inner, l2))
				off = op.Offset(image.Pt(left, drawerY+gtx.Dp(3))).Push(gtx.Ops)
				label(gtx, th, th.MonoFont, th.Sp(theme.Caption), th.Readable(markOf(th, *a).dot, drawerBg), why)
				off.Pop()
				y = drawerY + gtx.Dp(statusGap) + l2
			} else {
				// Non-drawer fallback (e.g. ghost).
				y += gtx.Dp(statusGap)
				gtx.Constraints = layout.Exact(image.Pt(inner-gtx.Dp(20), l2))
				off = op.Offset(image.Pt(left+gtx.Dp(20), y)).Push(gtx.Ops)
				label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Readable(markOf(th, *a).dot, base), why)
				off.Pop()
				y += l2
			}
		}
		if acting {
			y += gtx.Dp(actsGap) + answerHeight(gtx, th) // drawn over the row below
		}
		if fleet {
			off = op.Offset(image.Pt(left, y)).Push(gtx.Ops)
			gtx.Constraints = layout.Exact(image.Pt(inner, fleetHeight(gtx, th)))
			s.fleetStrip(gtx, v, ws.ID, base, ghost)
			off.Pop()
		}
		return layout.Dimensions{Size: rect.Size()}
	}
	cg := gtx
	cg.Constraints = layout.Exact(rect.Size())
	if ghost {
		content(cg)
		return layout.Dimensions{Size: rect.Size()}, false
	}
	area := clip.Rect(rect).Push(gtx.Ops)
	event.Op(gtx.Ops, &r.ctx)
	clickable(cg, &r.click, content)
	area.Pop()

	// "×" at the right of line 2, centred on it, and "…" before it. The ×
	// has no hidden hit area: a stray click there must not close the tab.
	pos := image.Pt(w-left+x-btn, pad+l1+lineGap+(l2-btn)/2)
	if answering || planning || askingRow {
		off := op.Offset(image.Pt(answerX, answerY)).Push(gtx.Ops)
		answerArea(answerG, th, answerBtns{allow: &r.allow, deny: &r.deny, plan: &r.plan, reply: &r.reply, choices: &r.choices}, *own, answerBase)
		off.Pop()
	} else if restart {
		off := op.Offset(image.Pt(answerX, answerY)).Push(gtx.Ops)
		pillButton(&r.restart, th, answerBase, answerHeight(gtx, th), "Restart", th.Blue)(answerG)
		off.Pop()
	}
	if showMore {
		off := op.Offset(pos).Push(gtx.Ops)
		iconButton(gtx, th, &r.close, icX, btn, glyph, true)
		off.Pop()
	}
	pos.X -= btn
	off := op.Offset(pos).Push(gtx.Ops)
	if showMore {
		iconButton(gtx, th, &r.more, icEllipsis, btn, glyph, false)
	} else if !s.Touch {
		// Keep the hit area so the hidden button still opens the menu.
		clickable(gtx, &r.more, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(btn, btn)}
		})
	}
	if s.menuWS == ws.ID {
		m := op.Record(gtx.Ops)
		s.menu(gtx, v, ws, image.Rectangle{Min: s.rowAt.Add(pos), Max: s.rowAt.Add(pos).Add(image.Pt(btn, btn))})
		op.Defer(gtx.Ops, m.Stop())
	}
	off.Pop()
	if settle {
		pos.X -= btn
		icon := icSettle
		if !ws.Settled.IsZero() {
			icon = icUnsettle
		}
		if !r.settle.Pressed() {
			r.settleSaw = v.rowKey(ws.ID)
		}
		off := op.Offset(pos).Push(gtx.Ops)
		iconButton(gtx, th, &r.settle, icon, btn, glyph, true)
		off.Pop()
	}
	if s.reply.ws == ws.ID {
		m := op.Record(gtx.Ops)
		s.replySheet(gtx, v, ws, own, rect.Add(s.rowAt))
		op.Defer(gtx.Ops, m.Stop())
	}
	if showMore && merged {
		pos.X -= btn
		off := op.Offset(pos).Push(gtx.Ops)
		iconButton(gtx, th, &r.archive, icArchive, btn, glyph, true)
		off.Pop()
	}
	return layout.Dimensions{Size: rect.Size()}, animating
}

// timeText is the right column's line 1 and its color: the time, or a
// snooze's wake, a held draft, queued messages, Merged, when a down host
// was last seen, or a working agent's quiet spell, in that order.
func (s *Sidebar) timeText(v *view, ws model.Workspace, a *model.Activity, merged, down bool, host string, muted, quiet color.NRGBA) (string, color.NRGBA) {
	switch {
	case v.inbox && ws.SnoozedUntil.After(v.now):
		return "Wakes " + wakeText(v.now, ws.SnoozedUntil), quiet
	case v.isDraftHeld(ws):
		// A message waits for the user, which matters more than the time or Merged.
		return "Waits: your draft", muted
	case v.tabQueueLabel(ws) != "":
		return v.tabQueueLabel(ws), muted
	case merged:
		return "Merged", v.th.Purple
	case down:
		return s.lastSeen(host, v.now), quiet
	case waitingText(v.now, a) != "":
		return waitingText(v.now, a), muted
	case QuietText(v.now, a) != "":
		// A working agent that repeats an error or whose screen stays still says so in place of the time.
		return QuietText(v.now, a), muted
	}
	return shortTime(v.now, ws.UpdatedAt), quiet
}

// Title is what a tab's row shows: the name the user gave it, else its
// Label (what it is doing).
func Title(ws model.Workspace) string {
	if ws.NameSet || ws.Label == "" {
		return ws.Name
	}
	return ws.Label
}

func (v *view) t(s *Sidebar) float64 {
	if anim.Reduced() {
		return 0
	}
	return v.now.Sub(s.epoch).Seconds()
}

func (v *view) isDraftHeld(ws model.Workspace) bool {
	if v.draftHeld != nil {
		return v.draftHeld[ws.ID]
	}
	return draftHeld(v.st, ws)
}

func (v *view) tabQueueLabel(ws model.Workspace) string {
	if v.queueLabel != nil {
		return v.queueLabel[ws.ID]
	}
	return QueueLabel(v.st, ws)
}

// stateIcon is renderWorkspaceStateIcon: a 12px glyph per agent state.
func (s *Sidebar) stateIcon(gtx layout.Context, v *view, ws model.Workspace, a *model.Activity, isActive bool, base color.NRGBA) layout.Dimensions {
	th := v.th
	sz := gtx.Dp(12)
	if face := FaceFor(v.st, ws.Lane.Agent, ws.Lane.Face); face != nil {
		// Draw the 16dp named-agent face centred on the 12dp slot so titles
		// stay aligned, with the agent family mark as a corner badge.
		d := gtx.Dp(Face16)
		off := op.Offset(image.Pt((sz-d)/2, (sz-d)/2)).Push(gtx.Ops)
		DrawFace(gtx, th, s.faceCache(), s.faceHost(ws.ID), *face, v.agent[ws.ID], d, base, 1)
		off.Pop()
		return layout.Dimensions{Size: image.Pt(sz, sz)}
	}
	if ag := v.agent[ws.ID]; ag != "" {
		if f := s.tabFavicon(v, ws); f != nil {
			return badged(gtx, f, func(gtx layout.Context, size int) { AgentMark(gtx, ag, size, th.Fg) }, base)
		}
		// The mark draws at 14dp, centred on the 12dp slot the titles align to.
		off := op.Offset(image.Pt(-gtx.Dp(1), -gtx.Dp(1))).Push(gtx.Ops)
		AgentMark(gtx, ag, gtx.Dp(14), th.Fg)
		off.Pop()
		return layout.Dimensions{Size: image.Pt(sz, sz)}
	}
	if a == nil && ws.Monitor {
		col := th.Muted
		if isActive {
			col = th.Primary
		}
		return drawIcon(gtx, icActivity, sz, col, 0)
	}
	if a == nil {
		if f := s.tabFavicon(v, ws); f != nil {
			// A shell in a repo: the repo's icon, at the agent mark's size.
			off := op.Offset(image.Pt(-gtx.Dp(1), -gtx.Dp(1))).Push(gtx.Ops)
			f.draw(gtx, gtx.Dp(14))
			off.Pop()
			return layout.Dimensions{Size: image.Pt(sz, sz)}
		}
		col := th.Muted
		if isActive {
			col = th.Primary
		}
		if ws.Branch == "" {
			return drawIcon(gtx, icTerminal, sz, col, 0) // an idle shell
		}
		return drawIcon(gtx, icGitBranch, sz, col, 0)
	}
	return stateGlyph(gtx, th, a.State, base, v.t(s))
}

// StateGlyph draws the 12px glyph the sidebar shows for state, unanimated,
// for lists outside the sidebar.
func StateGlyph(gtx layout.Context, th *theme.Theme, state model.AgentState, base color.NRGBA) layout.Dimensions {
	return stateGlyph(gtx, th, state, base, 0)
}

// stateGlyph is the 12px glyph for state, at t seconds into its pulse or
// spin.
func stateGlyph(gtx layout.Context, th *theme.Theme, state model.AgentState, base color.NRGBA, t float64) layout.Dimensions {
	sz := gtx.Dp(12)
	switch state {
	case model.StateError:
		return drawIcon(gtx, icCircleAlert, sz, th.Red, 0)
	case model.StatePendingApproval:
		return drawIcon(gtx, icCircleAlert, sz, th.Yellow, 0)
	case model.StateAwaitingInput:
		return drawIcon(gtx, icCircleHelp, sz, th.Yellow, 0)
	case model.StateWorking:
		d := gtx.Dp(6)
		off := op.Offset(image.Pt((sz-d)/2, (sz-d)/2)).Push(gtx.Ops)
		paint.FillShape(gtx.Ops, theme.Mix(base, th.Blue, pulse(t)), clip.Ellipse{Max: image.Pt(d, d)}.Op(gtx.Ops))
		off.Pop()
		return layout.Dimensions{Size: image.Pt(sz, sz)}
	case model.StateConnecting:
		_, frac := math.Modf(t) // animate-spin: 1s linear
		return drawIcon(gtx, icLoader, sz, th.Blue, float32(frac*2*math.Pi))
	case model.StateWatching:
		return drawIcon(gtx, icEye, sz, th.Blue, 0)
	case model.StatePROpen:
		return drawIcon(gtx, icGitPullRequest, sz, th.StatePROpen, 0)
	case model.StateCompleted:
		return drawIcon(gtx, icCircleCheck, sz, th.Green, 0)
	case model.StatePlanReady:
		return drawIcon(gtx, icCircleCheck, sz, th.Purple, 0)
	case model.StateTerminalRunning:
		return drawIcon(gtx, icTerminal, sz, th.Green, 0)
	case model.StateParked:
		return drawIcon(gtx, icPower, sz, th.Muted, 0)
	}
	return drawIcon(gtx, icGitBranch, sz, StateColor(th, state), 0)
}

// gotoDigit is a row's goto_tab digit while its modifier is held: a small
// keycap centred on the 12dp icon slot, so the title does not move.
func gotoDigit(gtx layout.Context, th *theme.Theme, digit string, isActive bool, base color.NRGBA) layout.Dimensions {
	sz, d := gtx.Dp(12), gtx.Dp(16)
	fill, col := theme.Mix(base, th.Fg, 0.1), th.Fg
	if isActive {
		fill, col = th.Primary, th.OnPrimary
	}
	off := op.Offset(image.Pt((sz-d)/2, (sz-d)/2)).Push(gtx.Ops)
	paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rect(0, 0, d, d), gtx.Dp(4)).Op(gtx.Ops))
	centered(gtx, image.Pt(d, d), func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Caption), col, digit)
	})
	off.Pop()
	return layout.Dimensions{Size: image.Pt(sz, sz)}
}

// pill is ActivityPill: rounded-full, px-1.5 py-px, 10px semibold, a pulsing
// dot while the agent works. Watching is an outline with an eye, so it
// reads apart from Working without a color of its own.
func pill(gtx layout.Context, v *view, s *Sidebar, a model.Activity, base color.NRGBA) layout.Dimensions {
	return statePill(gtx, v.th, v.t(s), a, PillText(a), StateColor(v.th, a.State), base)
}

// statePill is pill reading text in col, at t seconds into the pulse.
func statePill(gtx layout.Context, th *theme.Theme, t float64, a model.Activity, text string, col, base color.NRGBA) layout.Dimensions {
	soft := float32(0.14)
	if a.State == model.StatePlanReady {
		soft = 0.15
	}
	bg := theme.Mix(base, col, soft)
	watching := a.State == model.StateWatching
	if watching {
		bg = base
	}
	_, h := rowLines(gtx, th) // line 2's height: 16.5dp at the default size
	m := op.Record(gtx.Ops)
	gtx.Constraints.Min = image.Point{}
	gtx.Constraints.Max.Y = h
	off := op.Offset(image.Pt(gtx.Dp(7), 0)).Push(gtx.Ops)
	var items []item
	if model.Pulses(&a) {
		items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
			d := gtx.Dp(6)
			paint.FillShape(gtx.Ops, theme.Mix(bg, col, pulse(t)), clip.Ellipse{Max: image.Pt(d, d)}.Op(gtx.Ops))
			return layout.Dimensions{Size: image.Pt(d, d)}
		}})
	}
	if watching {
		items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
			return drawIcon(gtx, icEye, gtx.Dp(10), col, 0)
		}})
	}
	items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Caption), th.Readable(col, bg), text)
	}})
	d := hrowFit(gtx, h, gtx.Dp(4), items...)
	off.Pop()
	call := m.Stop()
	size := image.Pt(d.Size.X+gtx.Dp(14), h)
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: size}, h/2).Op(gtx.Ops))
	if watching {
		kit.Border(gtx, image.Rectangle{Max: size}, h/2, gtx.Dp(1), theme.Mix(base, col, 0.45))
	}
	call.Add(gtx.Ops)
	return layout.Dimensions{Size: size}
}

func (s *Sidebar) renameField(gtx layout.Context, th *theme.Theme) layout.Dimensions {
	s.editorLaidOut = true
	switch {
	case s.focusEditor:
		gtx.Execute(key.FocusCmd{Tag: &s.editor})
		s.focusEditor, s.selectAll = false, true
	case s.selectAll && gtx.Focused(&s.editor):
		// Gaining focus drops the selection SetCaret made; select the
		// whole name again so typing replaces it, unless typing came first.
		if s.editor.Text() == s.renameFrom {
			s.editor.SetCaret(s.editor.Len(), 0)
		}
		s.selectAll = false
	}
	h := gtx.Constraints.Max.Y
	w := gtx.Constraints.Max.X
	rect := image.Rect(0, 0, w, h)
	paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(rect, gtx.Dp(4)).Op(gtx.Ops))
	kit.Border(gtx, rect, gtx.Dp(4), 1, theme.Mix(th.SurfaceSecondary, th.Primary, 0.6))
	gtx.Constraints = layout.Exact(image.Pt(w-gtx.Dp(8), h))
	off := op.Offset(image.Pt(gtx.Dp(4), 0)).Push(gtx.Ops)
	centered(gtx, image.Pt(w-gtx.Dp(8), h), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		if s.replying != "" && s.editor.Len() == 0 {
			label(gtx, th, th.UIFont, th.Sp(theme.Body), th.Readable(th.Muted, th.SurfaceSecondary), "What to change")
		}
		return s.editor.Layout(gtx, th.Shaper, semibold(th.UIFont), th.Sp(theme.Body), material(gtx, th.Fg), material(gtx, theme.Mix(th.SurfaceSecondary, th.Primary, 0.35)))
	})
	off.Pop()
	return layout.Dimensions{Size: rect.Size()}
}

// PillText is a tab pill's label: the command a busy terminal runs, when
// an agent a usage limit stopped resumes ("Resumes 15:04", with the
// weekday on another day), else aide's label for the state.
func PillText(a model.Activity) string {
	if a.State == model.StateTerminalRunning && a.Detail != "" {
		return a.Detail
	}
	if r := a.Resumes.Local(); !a.Resumes.IsZero() {
		if y, m, d := time.Now().Date(); r.Year() != y || r.Month() != m || r.Day() != d {
			return r.Format("Resumes Mon 15:04")
		}
		return r.Format("Resumes 15:04")
	}
	return model.PillLabel(a)
}

// pulse is Tailwind's animate-pulse opacity: 1 -> .5 -> 1 every 2s.
func pulse(t float64) float32 {
	return float32(0.75 + 0.25*math.Cos(t*math.Pi))
}

// StateColor is the accent aide uses for a state's pill, dot and icon, and
// the color of the attention ring on a pane.
func StateColor(th *theme.Theme, s model.AgentState) color.NRGBA {
	switch s {
	case model.StateError:
		return th.Red
	case model.StatePendingApproval, model.StateAwaitingInput:
		return th.Yellow
	case model.StateWorking, model.StateConnecting, model.StateWatching:
		return th.Blue
	case model.StatePROpen:
		return th.StatePROpen
	case model.StatePlanReady:
		return th.Purple
	case model.StateParked:
		return th.Muted
	}
	return th.Green
}

// statusGap is the space between line 2 and a status line, in dp.
const statusGap = 2

// statusHeight is what a status line adds to a row: statusGap and a line
// 2 high; 0 without one.
func statusHeight(gtx layout.Context, th *theme.Theme, status string) int {
	if status == "" {
		return 0
	}
	_, l2 := rowLines(gtx, th)
	return gtx.Dp(statusGap) + l2
}

// QueueLabel is how many messages ws's chats queued, as "2 queued", or
// "2 held" when one of them waits for the user; "" for none.
func QueueLabel(st *model.State, ws model.Workspace) string {
	n, held := 0, false
	add := func(id string) {
		q := st.ChatQueues[id]
		n, held = n+q.N, held || q.Held != ""
	}
	if ws.Chat != "" {
		add(ws.Chat)
	}
	for _, ap := range st.AgentPanes(ws) {
		add(ap.Pane.ID)
	}
	switch {
	case n == 0:
		return ""
	case held:
		return fmt.Sprintf("%d held", n)
	}
	return fmt.Sprintf("%d queued", n)
}

// draftHeld reports whether the user's draft holds messages to an agent of ws.
func draftHeld(st *model.State, ws model.Workspace) bool {
	return slices.ContainsFunc(st.AgentPanes(ws), func(ap model.AgentPane) bool { return st.DraftHeld[ap.Pane.ID] })
}

func waitingText(now time.Time, a *model.Activity) string {
	if !asking(a) || a.Notice || a.UpdatedAt.IsZero() {
		return ""
	}
	age := shortTime(now, a.UpdatedAt)
	if age == "now" {
		return "Waiting"
	}
	return "Waiting " + age
}

// QuietText is what a working activity says in place of the time: "same
// error 7×" while it keeps failing the same way (Repeats), else "quiet 20m"
// once its screen has been still since QuietSince, else "".
func QuietText(now time.Time, a *model.Activity) string {
	if a == nil || a.State != model.StateWorking {
		return ""
	}
	if a.Repeats > 0 {
		return fmt.Sprintf("same error %d×", a.Repeats)
	}
	if a.QuietSince.IsZero() {
		return ""
	}
	d := now.Sub(a.QuietSince)
	if d >= time.Hour {
		return fmt.Sprintf("quiet %dh", int(d.Hours()))
	}
	return fmt.Sprintf("quiet %dm", int(d.Minutes()))
}

// shortTime returns compact relative timestamps for row line 1 ("now", "42s",
// "3m", "1h", "4d"), leaving relTime / RelTime unchanged for hover cards and
// external callers.
func shortTime(now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	sec := int(now.Sub(t) / time.Second)
	switch {
	case sec < 5:
		return "now"
	case sec < 60:
		return fmt.Sprintf("%ds", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm", sec/60)
	case sec < 86400:
		return fmt.Sprintf("%dh", sec/3600)
	}
	return fmt.Sprintf("%dd", sec/86400)
}

// relTime ports aide's formatRelativeTime.
func relTime(now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	sec := int(now.Sub(t) / time.Second)
	switch {
	case sec < 5:
		return "just now"
	case sec < 60:
		return fmt.Sprintf("%ds ago", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm ago", sec/60)
	case sec < 86400:
		return fmt.Sprintf("%dh ago", sec/3600)
	}
	return fmt.Sprintf("%dd ago", sec/86400)
}
