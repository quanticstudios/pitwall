package app

import (
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Ported from aide's WorkspaceSwitcherOverlay (workspace-switcher mode): a
// 288dp floating card, 16dp from the right edge, vertically centred, fading
// and sliding in over 120ms.

// groupName is the name of w's group, "Tabs" for an ungrouped one.
func groupName(st *model.State, w model.Workspace) string {
	g := groupOf(st, w)
	for _, p := range st.Projects {
		if p.ID == g {
			return p.Name
		}
	}
	return "Tabs"
}

// textCall records one line of text, cut to the constraints' width.
func textCall(gtx gl.Context, th *theme.Theme, f font.Font, size unit.Sp, c color.NRGBA, s string) (op.CallOp, image.Point) {
	m := op.Record(gtx.Ops)
	mat := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	matCall := mat.Stop()
	gtx.Constraints.Min = image.Point{}
	dims := widget.Label{MaxLines: 1}.Layout(gtx, th.Shaper, f, size, s, matCall)
	return m.Stop(), dims.Size
}

// drawText draws one line with its top-left at p and returns its height.
func drawText(gtx gl.Context, th *theme.Theme, p image.Point, f font.Font, size unit.Sp, c color.NRGBA, s string) int {
	gtx.Constraints.Max.X -= p.X
	call, sz := textCall(gtx, th, f, size, c, s)
	defer op.Offset(p).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return sz.Y
}

func semibold(f font.Font) font.Font { f.Weight = font.SemiBold; return f }

// chipColors follows aide's WorkspaceStateBadges.
func chipColors(th *theme.Theme, s model.AgentState) (bg, fg color.NRGBA) {
	fg = th.Green
	switch s {
	case model.StatePendingApproval, model.StateAwaitingInput:
		fg = th.Yellow
	case model.StateError:
		fg = th.Red
	case model.StateWorking, model.StateConnecting:
		fg = th.Blue
	case model.StatePlanReady:
		fg = th.Purple
	}
	bg = fg
	bg.A = 0x26 // the -soft tokens are 15% alpha
	return bg, fg
}

// chip records a rounded label and returns it with its size.
func chip(gtx gl.Context, th *theme.Theme, bg, border, fg color.NRGBA, s string) (op.CallOp, image.Point) {
	m := op.Record(gtx.Ops)
	if bg.A == 0xff { // over a translucent fill the result depends on what is under it
		fg = th.Readable(fg, bg)
	}
	call, ts := textCall(gtx, th, semibold(th.UIFont), th.Sp(theme.Caption), fg, s)
	pad := image.Pt(gtx.Dp(7), gtx.Dp(2))
	sz := ts.Add(pad.Mul(2))
	r := sz.Y / 2
	if border.A > 0 {
		paint.FillShape(gtx.Ops, border, clip.UniformRRect(image.Rectangle{Max: sz}, r).Op(gtx.Ops))
	}
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rect(1, 1, sz.X-1, sz.Y-1), r-1).Op(gtx.Ops))
	o := op.Offset(pad).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return m.Stop(), sz
}

func (u *ui) drawSwitcher(gtx gl.Context, st *model.State) {
	th := u.th
	ws := u.nav.visible(st)
	if len(ws) == 0 {
		return
	}
	ease := anim.At(gtx, u.shownAt, anim.Menu)
	for i := range min(len(ws), len(u.tabRows)) {
		for u.tabRows[i].Clicked(gtx) {
			u.nav.selectWorkspace(st, ws[i].ID, "")
			u.nav.pinned = false
			gtx.Execute(op.InvalidateCmd{})
			return
		}
	}
	if len(u.tabRows) < len(ws) {
		u.tabRows = make([]widget.Clickable, len(ws))
	}

	activities := map[string][]model.Activity{}
	for _, a := range st.Activities {
		activities[a.WorkspaceID] = append(activities[a.WorkspaceID], a)
	}

	pad := gtx.Dp(12)
	width := gtx.Dp(288)
	inner := width - 2*pad
	cgtx := gtx
	cgtx.Constraints = gl.Constraints{Max: image.Pt(inner, gtx.Constraints.Max.Y)}

	// Record the card body first; its height places the card.
	body := op.Record(gtx.Ops)
	y := 0
	project := ""
	if w := findWorkspace(st, u.nav.workspace); w != nil {
		project = groupName(st, *w)
	}
	y += drawText(cgtx, th, image.Pt(0, y), semibold(th.UIFont), th.Sp(theme.Caption), th.Muted, "TAB SWITCHER")
	y += gtx.Dp(4)
	titleY := y
	y += drawText(cgtx, th, image.Pt(0, y), semibold(th.UIFont), th.Sp(theme.Large), th.Fg, project)
	kx := inner
	b := u.nav.bind()
	keys := b.Global["pin_switcher"]
	if b.Hold == 0 {
		keys = b.Global["switcher"]
	}
	var caps []string
	if len(keys) > 0 {
		caps = strings.Split(keys[0].String(), "+")
	}
	for _, k := range slices.Backward(caps) {
		call, sz := chip(cgtx, th, th.SurfaceElevated, th.Border, th.TermFg, k)
		kx -= sz.X
		o := op.Offset(image.Pt(kx, titleY-gtx.Dp(8))).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		kx -= gtx.Dp(4)
	}
	y += pad
	headCall := body.Stop()
	listTop := y

	// The rows are recorded from 0 and scroll under the header.
	list := op.Record(gtx.Ops)
	y = 0
	curTop, curBot := 0, 0
	lastGroup := "-"
	for i, w := range ws {
		if g := groupOf(st, w); g != lastGroup {
			lastGroup = g
			if i > 0 {
				y += gtx.Dp(6)
			}
			y += drawText(cgtx, th, image.Pt(gtx.Dp(4), y), semibold(th.UIFont), th.Sp(theme.Caption), th.Muted,
				strings.ToUpper(groupName(st, w)))
			y += gtx.Dp(4)
		}
		rowPad := image.Pt(gtx.Dp(12), gtx.Dp(8))
		current := w.ID == u.nav.workspace
		nameC := th.Muted
		if current {
			nameC = th.Fg
		}

		// Right side: the activity chip, then the Alt+digit index.
		rgtx := cgtx
		var chips []op.CallOp
		var sizes []image.Point
		// aide wraps up to two chips onto a second line; 288dp only fits one
		// beside the name, so show the one that needs attention most.
		if a := model.Aggregate(activities[w.ID]); a != nil {
			bg, fg := chipColors(th, a.State)
			c, s := chip(rgtx, th, bg, theme.Transparent, fg, sidebar.PillText(*a))
			chips, sizes = append(chips, c), append(sizes, s)
		}
		c, s := chip(rgtx, th, th.SurfaceElevated, th.Border, th.Muted, strconv.Itoa(i+1))
		chips, sizes = append(chips, c), append(sizes, s)
		chipsW := 0
		for _, s := range sizes {
			chipsW += s.X + gtx.Dp(6)
		}

		mark := gtx.Dp(14)
		markW := mark + gtx.Dp(8)
		lgtx := cgtx
		lgtx.Constraints.Max.X = max(0, inner-2*rowPad.X-chipsW-markW)
		title := tabTitle(w)
		nameCall, nameSz := textCall(lgtx, th, semibold(th.UIFont), th.Sp(theme.Large), nameC, title)
		where := w.Branch
		if where == "" {
			where = model.ShortPath(w.Path)
		}
		if ag := sidebar.AgentOf(st, w); ag != "" {
			where = sidebar.AgentName(ag) + " · " + where
		}
		brCall, brSz := textCall(lgtx, th, th.MonoFont, th.Sp(theme.Caption), th.Muted, where)
		rowH := nameSz.Y + brSz.Y + 2*rowPad.Y
		if current {
			curTop, curBot = y, y+rowH
			paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(image.Rect(0, y, inner, y+rowH), gtx.Dp(4)).Op(gtx.Ops))
		} else if u.tabRows[i].Hovered() {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.SurfaceElevated, 0.5), clip.UniformRRect(image.Rect(0, y, inner, y+rowH), gtx.Dp(4)).Op(gtx.Ops))
		}
		rg := cgtx
		rg.Constraints = gl.Exact(image.Pt(inner, rowH))
		ro := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		kit.Clickable(rg, &u.tabRows[i], func(gtx gl.Context) gl.Dimensions { return gl.Dimensions{Size: gtx.Constraints.Max} })
		ro.Pop()
		mo := op.Offset(image.Pt(rowPad.X, y+rowPad.Y+(nameSz.Y-mark)/2)).Push(gtx.Ops)
		sidebar.TabMark(gtx, st, w, mark, th.Muted, th.Fg)
		mo.Pop()
		o := op.Offset(image.Pt(rowPad.X+markW, y+rowPad.Y)).Push(gtx.Ops)
		nameCall.Add(gtx.Ops)
		op.Offset(image.Pt(0, nameSz.Y)).Add(gtx.Ops)
		brCall.Add(gtx.Ops)
		o.Pop()
		x := inner - rowPad.X
		for j := len(chips) - 1; j >= 0; j-- {
			x -= sizes[j].X
			o := op.Offset(image.Pt(x, y+(rowH-sizes[j].Y)/2)).Push(gtx.Ops)
			chips[j].Add(gtx.Ops)
			o.Pop()
			x -= gtx.Dp(6)
		}
		y += rowH + gtx.Dp(4)
	}
	listCall := list.Stop()

	h := min(listTop+y+2*pad, gtx.Constraints.Max.Y-2*pad)
	view := h - 2*pad - listTop
	for {
		e, ok := gtx.Event(pointer.Filter{Target: &u.tabScrollTag, Kinds: pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}})
		if !ok {
			break
		}
		if pe, ok := e.(pointer.Event); ok {
			u.tabScroll += int(pe.Scroll.Y)
		}
	}
	if u.tabCur != u.nav.workspace {
		u.tabCur = u.nav.workspace
		u.tabScroll = followScroll(u.tabScroll, curTop, curBot, view, y)
	} else {
		u.tabScroll = max(0, min(u.tabScroll, y-view))
	}
	x := gtx.Constraints.Max.X - gtx.Dp(16) - width + int(float32(gtx.Dp(12))*(1-ease))
	top := (gtx.Constraints.Max.Y - h) / 2
	defer paint.PushOpacity(gtx.Ops, ease).Pop()
	defer op.Offset(image.Pt(x, top)).Push(gtx.Ops).Pop()

	card := image.Rectangle{Max: image.Pt(width, h)}
	r := gtx.Dp(theme.RadiusCard)
	// floating-surface: a soft drop shadow, a 16% white hairline, popover fill.
	kit.Surface(gtx, card, r, kit.Floating, theme.Mix(th.Surface, th.Fg, 0.16), th.Surface)
	defer clip.UniformRRect(card.Inset(1), r-1).Push(gtx.Ops).Pop()
	defer op.Offset(image.Pt(pad, pad)).Push(gtx.Ops).Pop()
	headCall.Add(gtx.Ops)
	defer clip.Rect{Min: image.Pt(-pad, listTop), Max: image.Pt(inner+pad, h-2*pad)}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &u.tabScrollTag)
	defer op.Offset(image.Pt(0, listTop-u.tabScroll)).Push(gtx.Ops).Pop()
	listCall.Add(gtx.Ops)
}

// followScroll is scroll moved just enough to show the rows top to bot
// of a list total tall in a view that tall, and kept inside the list.
func followScroll(scroll, top, bot, view, total int) int {
	scroll = max(0, min(scroll, total-view))
	if bot > scroll+view {
		scroll = bot - view
	}
	if top < scroll {
		scroll = top
	}
	return max(0, min(scroll, total-view))
}
