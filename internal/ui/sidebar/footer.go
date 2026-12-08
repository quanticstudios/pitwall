package sidebar

import (
	"image"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// ToggleSkillshare is a click on the footer's skillshare button.
type ToggleSkillshare struct{}

// icSkillshare names skillshare's mark: drawIcon draws drawMark for it.
const icSkillshare = "skillshare-mark"

const (
	footTipDelay = 500 * time.Millisecond
	footTipChain = 300 * time.Millisecond
)

var loadModeOptions = [3]struct {
	mode  string
	label string
}{
	{config.MachineLoadAlways, "Always"},
	{config.MachineLoadWarn, "When overloaded"},
	{config.MachineLoadOff, "Off"},
}

// footer: any machine load warning cards and per-machine load rows, the plan
// limits' meter when it shows, any keyboard hints, then one left-aligned row
// of quiet icon buttons (settings, skillshare when installed, detached tabs,
// machine load) and the update icon alone on the right when an update is ready.
func (s *Sidebar) footer(gtx layout.Context, v *view) layout.Dimensions {
	th := v.th
	w := gtx.Constraints.Max.X
	px, btn := gtx.Dp(8), gtx.Dp(28)
	paint.FillShape(gtx.Ops, th.Border, clip.Rect{Max: image.Pt(w, 1)}.Op())
	top := 0
	localLoad := v.load
	if !v.loadSet && v.st != nil {
		localLoad = v.st.Load
	}
	dy, rects := s.loadSection(gtx, th, localLoad, w, px, 1+px)
	top += dy
	if len(s.Limits) > 0 {
		mh := gtx.Dp(20)
		off := op.Offset(image.Pt(px+gtx.Dp(8), 1+px+top)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints.Max.X = w - 2*px - gtx.Dp(16)
		s.limitMeter(mg, th, mh)
		if s.profileLimitRows() {
			mh *= len(s.Limits)
		}
		top += mh
		off.Pop()
	}
	if s.Hints != nil {
		off := op.Offset(image.Pt(px+gtx.Dp(8), 1+px+top)).Push(gtx.Ops)
		hg := gtx
		hg.Constraints = layout.Constraints{Max: image.Pt(w-2*px-gtx.Dp(16), gtx.Constraints.Max.Y)}
		top += s.Hints(hg).Size.Y + gtx.Dp(4)
		off.Pop()
	}
	defer op.Offset(image.Pt(0, top)).Push(gtx.Ops).Pop()
	h := 1 + 2*px + btn + top
	shift := image.Pt(0, s.height-h)
	s.setLoadRects(rects, shift)

	gap := gtx.Dp(4)
	type footBtn struct {
		c    *widget.Clickable
		icon string
		tip  string
	}
	left := make([]footBtn, 0, 4)
	left = append(left, footBtn{&s.settings, icSettings, "Settings"})
	if s.Skillshare {
		left = append(left, footBtn{&s.skillshareBt, icSkillshare, "Skillshare"})
	}
	left = append(left,
		footBtn{&s.detached, icDetach, "Detached tabs"},
		footBtn{&s.loadModeBt, icBarChart, "Machine load"},
	)

	rowOrigin := image.Pt(0, s.height-h+top)
	rowY := rowOrigin.Y + 1 + px
	var tipBtn *widget.Clickable
	var tipText string
	var tipAnchor image.Rectangle
	drawBtn := func(bx int, b footBtn) {
		anchor := image.Rectangle{Min: image.Pt(bx, rowY), Max: image.Pt(bx+btn, rowY+btn)}
		off := op.Offset(image.Pt(bx, 1+px)).Push(gtx.Ops)
		iconButton(gtx, th, b.c, b.icon, btn, gtx.Dp(14), true)
		if b.c == &s.skillshareBt && s.SkillshareWaiting > 0 {
			countBadge(gtx, th, btn, s.SkillshareWaiting)
		}
		if b.c == &s.detached && s.detachedOpen {
			m := op.Record(gtx.Ops)
			s.detachedMenu(gtx, v, anchor)
			op.Defer(gtx.Ops, m.Stop())
		}
		if b.c == &s.loadModeBt && s.loadModeOpen {
			m := op.Record(gtx.Ops)
			s.loadModeMenu(gtx, th, anchor)
			op.Defer(gtx.Ops, m.Stop())
		}
		off.Pop()
		if !s.menuOpen() && !s.Touch && b.c.Hovered() && b.tip != "" {
			tipBtn, tipText, tipAnchor = b.c, b.tip, anchor
		}
	}
	for i, b := range left {
		drawBtn(px+i*(btn+gap), b)
	}
	if s.Update != "" {
		drawBtn(w-px-btn, footBtn{&s.upgrade, icRefresh, s.Update})
	}
	s.footerTip(gtx, th, w, rowOrigin, tipBtn, tipText, tipAnchor)
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// footerTip draws the hovered footer button's tooltip above anchor once
// footTipDelay has elapsed, or immediately while chaining from another tooltip.
func (s *Sidebar) footerTip(gtx layout.Context, th *theme.Theme, w int, origin image.Point, c *widget.Clickable, tip string, anchor image.Rectangle) {
	if c == nil || tip == "" {
		s.footTipOf = nil
		return
	}
	if s.footTipOf != c {
		s.footTipOf, s.footTipSince = c, gtx.Now
	}
	ready := gtx.Now.Sub(s.footTipSince) >= footTipDelay ||
		(!s.footTipShown.IsZero() && gtx.Now.Sub(s.footTipShown) <= footTipChain)
	if !ready {
		gtx.Execute(op.InvalidateCmd{At: s.footTipSince.Add(footTipDelay)})
		return
	}
	s.footTipShown = gtx.Now
	m := op.Record(gtx.Ops)
	lm := op.Record(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Constraints{Max: image.Pt(max(w-gtx.Dp(16), 0), gtx.Dp(24))}
	d := label(lg, th, th.UIFont, th.Sp(theme.Small), th.Fg, tip)
	textCall := lm.Stop()
	pad := image.Pt(gtx.Dp(theme.SpaceS), gtx.Dp(theme.SpaceXS))
	box := d.Size.Add(pad.Mul(2))
	at := kit.Place(anchor, box, image.Rect(0, 0, w, s.height), kit.Above, gtx.Dp(6), gtx.Dp(8))
	o := op.Offset(at.Sub(origin)).Push(gtx.Ops)
	kit.Surface(gtx, image.Rectangle{Max: box}, gtx.Dp(theme.RadiusControl), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	o2 := op.Offset(pad).Push(gtx.Ops)
	textCall.Add(gtx.Ops)
	o2.Pop()
	o.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// loadModeMenu lists the [sidebar] machine_load options above anchor, its
// trigger's rect in the sidebar.
func (s *Sidebar) loadModeMenu(gtx layout.Context, th *theme.Theme, anchor image.Rectangle) {
	s.catcher(gtx)
	cur := s.loadMode()
	w, p, headH, rowH := gtx.Dp(188), gtx.Dp(4), gtx.Dp(28), gtx.Dp(32)
	size := image.Pt(w, 2*p+headH+len(loadModeOptions)*rowH)
	at := kit.Place(anchor, size, s.bounds(), kit.Above, gtx.Dp(8), gtx.Dp(8)).Sub(anchor.Min)
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer s.popIn(gtx, s.menuAt, size)()
	floatingSurface(gtx, th, size)
	s.blockClicks(gtx, size)

	off := op.Offset(image.Pt(p+gtx.Dp(8), p)).Push(gtx.Ops)
	hg := gtx
	hg.Constraints = layout.Exact(image.Pt(w-2*p-gtx.Dp(16), headH))
	hrow(hg, headH, 0, item{w: func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Small), th.Muted, "Machine load")
	}})
	off.Pop()

	entries := make([]menuEntry, len(loadModeOptions))
	for i, opt := range loadModeOptions {
		entries[i] = menuEntry{c: &s.loadModeItem[i], text: opt.label}
		icon, iconCol := "", th.Muted
		if opt.mode == cur {
			icon, iconCol = icCheck, th.Primary
		}
		s.menuRow(gtx, th, &s.loadModeItem[i], image.Pt(p, p+headH+i*rowH), image.Pt(w-2*p, rowH), icon, iconCol, opt.label, th.Fg, "", false)
	}
	s.noteMenu(entries)
}

// detachedMenu lists the detached tabs above anchor, its trigger's rect in
// the sidebar, each with its agent state, Attach, and Kill behind a second
// click.
func (s *Sidebar) detachedMenu(gtx layout.Context, v *view, anchor image.Rectangle) {
	th := v.th
	s.catcher(gtx)
	var detached []model.Workspace
	for _, ws := range v.st.Workspaces {
		if ws.Detached {
			detached = append(detached, ws)
		}
	}
	acts := map[string][]model.Activity{}
	for _, a := range v.st.TabShared(v.st.Activities) {
		acts[a.WorkspaceID] = append(acts[a.WorkspaceID], a)
	}
	w, p, rowH, headH := gtx.Dp(300), gtx.Dp(4), gtx.Dp(44), gtx.Dp(30)
	n := max(len(detached), 1)
	size := image.Pt(w, 2*p+headH+n*rowH)
	at := kit.Place(anchor, size, s.bounds(), kit.Above, gtx.Dp(8), gtx.Dp(8)).Sub(anchor.Min)
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer s.popIn(gtx, s.menuAt, size)()
	floatingSurface(gtx, th, size)

	s.blockClicks(gtx, size)
	inner := image.Pt(w-2*p-gtx.Dp(16), headH)
	off := op.Offset(image.Pt(p+gtx.Dp(8), p)).Push(gtx.Ops)
	hg := gtx
	hg.Constraints = layout.Exact(inner)
	hrow(hg, headH, 0, item{w: func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Small), th.Muted, "Detached tabs")
	}})
	off.Pop()
	top := p + headH
	if len(detached) == 0 {
		off := op.Offset(image.Pt(p+gtx.Dp(8), top)).Push(gtx.Ops)
		gtx.Constraints = layout.Exact(image.Pt(inner.X, rowH))
		hrow(gtx, rowH, 0, item{w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, "Detach keeps a tab running out of the list")
		}})
		off.Pop()
		return
	}
	for i, ws := range detached {
		kill := s.killBtn[ws.ID]
		if kill == nil {
			kill = &widget.Clickable{}
			s.killBtn[ws.ID] = kill
		}
		at := s.attachBtn[ws.ID]
		if at == nil {
			at = &widget.Clickable{}
			s.attachBtn[ws.ID] = at
		}
		a := model.Aggregate(acts[ws.ID])
		state, stateCol := "idle", th.Muted
		if a != nil {
			state, stateCol = PillText(*a), StateColor(th, a.State)
		}
		off := op.Offset(image.Pt(p+gtx.Dp(8), top+i*rowH)).Push(gtx.Ops)
		gtx := gtx
		gtx.Constraints = layout.Exact(image.Pt(w-2*p-gtx.Dp(12), rowH))
		items := []item{
			{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Body), th.Fg, Title(ws))
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, th.UIFont, th.Sp(theme.Caption), stateCol, state)
					}),
				)
			}},
			{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, at, kit.Ghost, kit.Small, "Attach")
			}},
		}
		if s.killArmed == ws.ID {
			items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, kill, kit.Danger, kit.Small, "Kill")
			}})
		} else {
			items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
				return iconButton(gtx, th, kill, icPower, gtx.Dp(28), gtx.Dp(14), true)
			}})
		}
		hrow(gtx, rowH, gtx.Dp(4), items...)
		off.Pop()
	}
}
