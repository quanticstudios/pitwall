package sidebar

import (
	"image"
	"image/color"
	"strconv"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const (
	modeBarH  = 36
	chromeTop = headerH + modeBarH
	// icList is lucide list: the Tree segment's icon.
	icList = "M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01"
)

// modeBar draws the segmented Tree | Inbox control directly below the header.
func (s *Sidebar) modeBar(gtx layout.Context, v *view) layout.Dimensions {
	if s.TreeOnly {
		return layout.Dimensions{}
	}
	for s.treeBtn.Clicked(gtx) {
		if s.Inbox {
			s.Inbox = false
			s.closeMenus()
			clear(s.selected)
			s.events = append(s.events, SetView{Inbox: false})
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	for s.inboxBtn.Clicked(gtx) {
		if !s.Inbox {
			s.Inbox = true
			s.closeMenus()
			clear(s.selected)
			s.events = append(s.events, SetView{Inbox: true})
			gtx.Execute(op.InvalidateCmd{})
		}
	}

	th := v.th
	w := gtx.Constraints.Max.X
	h := gtx.Dp(modeBarH)
	px, pt, pb := gtx.Dp(8), gtx.Dp(6), gtx.Dp(2)
	box := image.Rect(px, pt, w-px, h-pb)
	r := gtx.Dp(8)
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(box, r).Op(gtx.Ops))
	kit.Border(gtx, box, r, gtx.Dp(1), th.BorderSubtle)

	inner := box.Inset(gtx.Dp(2))
	if inner.Dx() <= 0 || inner.Dy() <= 0 {
		return layout.Dimensions{Size: image.Pt(w, h)}
	}
	leftW := inner.Dx() / 2
	rightW := inner.Dx() - leftW
	segH := inner.Dy()

	off := op.Offset(inner.Min).Push(gtx.Ops)
	s.modeSegment(gtx, th, &s.treeBtn, !s.Inbox, image.Pt(leftW, segH), icList, "Tree", 0)
	off.Pop()

	off = op.Offset(image.Pt(inner.Min.X+leftW, inner.Min.Y)).Push(gtx.Ops)
	s.modeSegment(gtx, th, &s.inboxBtn, s.Inbox, image.Pt(rightW, segH), icInbox, "Inbox", blockedCount(v))
	off.Pop()

	return layout.Dimensions{Size: image.Pt(w, h)}
}

func (s *Sidebar) modeSegment(gtx layout.Context, th *theme.Theme, bt *widget.Clickable, active bool, size image.Point, icon, text string, badge int) layout.Dimensions {
	gtx.Constraints = layout.Exact(size)
	return clickable(gtx, bt, func(gtx layout.Context) layout.Dimensions {
		segR := gtx.Dp(6)
		rect := image.Rectangle{Max: size}
		bg := th.Surface
		col := th.Muted
		font := medium(th.UIFont)
		switch {
		case active:
			bg = th.SurfaceElevated
			col = th.Fg
			font = semibold(th.UIFont)
			paint.FillShape(gtx.Ops, bg, clip.UniformRRect(rect, segR).Op(gtx.Ops))
		case bt.Hovered():
			bg = theme.Mix(th.Surface, th.Fg, 0.05)
			col = th.Fg
			paint.FillShape(gtx.Ops, bg, clip.UniformRRect(rect, segR).Op(gtx.Ops))
		}
		items := []item{
			{w: func(gtx layout.Context) layout.Dimensions {
				return drawIcon(gtx, icon, gtx.Dp(13), col, 0)
			}},
			{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, font, th.Sp(theme.Small), col, text)
			}},
		}
		if badge > 0 {
			items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
				return modeBadge(gtx, th, bg, badge)
			}})
		}
		centered(gtx, size, func(gtx layout.Context) layout.Dimensions {
			return hrowFit(gtx, size.Y, gtx.Dp(5), items...)
		})
		return layout.Dimensions{Size: size}
	})
}

// modeBadge draws a compact yellow count chip on bg.
func modeBadge(gtx layout.Context, th *theme.Theme, bg color.NRGBA, n int) layout.Dimensions {
	chipBg, chipFg := th.Chip(th.Yellow, bg)
	m := op.Record(gtx.Ops)
	ld := label(gtx, th, semibold(th.UIFont), th.Sp(theme.Caption)*0.9, chipFg, strconv.Itoa(n))
	call := m.Stop()
	ch := gtx.Dp(16)
	cw := max(ch, ld.Size.X+gtx.Dp(10))
	size := image.Pt(cw, ch)
	paint.FillShape(gtx.Ops, chipBg, clip.UniformRRect(image.Rectangle{Max: size}, ch/2).Op(gtx.Ops))
	off := op.Offset(image.Pt((cw-ld.Size.X)/2, (ch-ld.Size.Y)/2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	off.Pop()
	return layout.Dimensions{Size: size}
}

// blockedCount is the number of live tabs and workers in the current session
// whose own activity waits on the user or errored, as the Inbox lists them.
// A snoozed or settled tab does not count. With workers folded into their
// parent's row (the default), its workers go with it; with SeparateWorkers
// each has its own row and counts on its own, as on the board.
func blockedCount(v *view) int {
	if v == nil {
		return 0
	}
	n := 0
	for id := range v.activity {
		if v.putAway(id) || !v.separate && v.rootOf[id] != "" && v.putAway(v.rootOf[id]) {
			continue
		}
		var a *model.Activity
		if v.acts != nil {
			a = model.Aggregate(v.acts[id])
		} else {
			a = v.ownActivity(id)
		}
		if isBlocked(a) {
			n++
		}
	}
	return n
}

func isBlocked(a *model.Activity) bool {
	if a == nil {
		return false
	}
	switch a.State {
	case model.StatePendingApproval, model.StateAwaitingInput, model.StatePlanReady, model.StateError:
		return true
	}
	return false
}

// putAway reports whether tab id is snoozed at v.now or settled.
func (v *view) putAway(id string) bool {
	w := v.st.Workspace(id)
	return w != nil && (w.SnoozedUntil.After(v.now) || !w.Settled.IsZero())
}
