package mobile

import (
	"image"
	"image/color"
	"strconv"
	"strings"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Shared chrome measurements in real dp, matching the mobile layout spec.
const (
	roundBtnSize      unit.Dp = 44
	sheetRadius       unit.Dp = 30
	cardRadius        unit.Dp = 22
	pillBtnH          unit.Dp = 44
	floatBoxH         unit.Dp = 56
	floatBoxGap       unit.Dp = 8
	floatClear        unit.Dp = 80 // bottom padding inside a list so the last item clears the floating box
	bottomNavH        unit.Dp = 68
	shellCollapsedGap unit.Dp = 10 // gap under top bar once the large title band collapses
)

const (
	icShellMenu = "M5 8h14M7 16h10"
	icShellBack = "M19 12H5M11 6l-6 6 6 6"
)

func realDp(gtx C) C {
	gtx.Metric.PxPerDp /= zoom
	gtx.Metric.PxPerSp /= zoom
	return gtx
}

func zoomedDp(gtx C) C {
	gtx.Metric.PxPerDp *= zoom
	gtx.Metric.PxPerSp *= zoom
	return gtx
}

func shellMenuIcon(gtx C, col color.NRGBA, size int) {
	sidebar.IconPath(gtx, icShellMenu, size, col)
}

func shellBackIcon(gtx C, col color.NRGBA, size int) {
	sidebar.IconPath(gtx, icShellBack, size, col)
}

// shellMoreIcon draws three stacked dots in a size-square box.
func shellMoreIcon(gtx C, col color.NRGBA, size int) {
	r := max(int(float32(size)*1.8/24+0.5), 1)
	cx := size / 2
	for _, y := range []int{size * 5 / 24, size * 12 / 24, size * 19 / 24} {
		paint.FillShape(gtx.Ops, col, clip.Ellipse(image.Rect(cx-r, y-r, cx+r, y+r)).Op(gtx.Ops))
	}
}

// circleButton draws a round icon button of side dp on fill with fg icon.
func circleButton(gtx C, th *theme.Theme, c *widget.Clickable, side, iconSize unit.Dp, fill, fg color.NRGBA, desc string, draw func(C, color.NRGBA, int)) D {
	s := gtx.Dp(side)
	is := gtx.Dp(iconSize)
	return c.Layout(gtx, func(gtx C) D {
		if desc != "" {
			semantic.LabelOp(desc).Add(gtx.Ops)
		}
		pointer.CursorPointer.Add(gtx.Ops)
		return press(gtx, c, func(gtx C) D {
			bg := fill
			if c.Pressed() {
				bg = theme.Mix(bg, th.Fg, 0.1)
			}
			if bg.A > 0 {
				paint.FillShape(gtx.Ops, bg, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
			}
			o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
			draw(gtx, fg, is)
			o.Pop()
			return D{Size: image.Pt(s, s)}
		})
	})
}

// topRoundButton is the 44dp SurfaceSecondary round icon button used in top bars.
func topRoundButton(gtx C, th *theme.Theme, c *widget.Clickable, desc string, draw func(C, color.NRGBA, int)) D {
	return circleButton(gtx, th, c, roundBtnSize, 20, th.SurfaceSecondary, th.Fg, desc, draw)
}

// shellTopBar lays out the top row of 44dp round buttons over the page
// background, with an optional mid widget (such as the collapsed title)
// between the leading and trailing buttons.
func shellTopBar(gtx C, lead, mid layout.Widget, trail ...layout.Widget) D {
	return layout.Inset{Top: 6, Left: 14, Right: 14}.Layout(gtx, func(gtx C) D {
		kids := make([]layout.FlexChild, 0, 4+len(trail)*2)
		if lead != nil {
			kids = append(kids, layout.Rigid(lead))
		}
		kids = append(kids, layout.Flexed(1, func(gtx C) D {
			w := gtx.Constraints.Max.X
			if mid == nil {
				return D{Size: image.Pt(w, 0)}
			}
			d := layout.Inset{Left: 12, Right: 8}.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min = image.Point{}
				return layout.W.Layout(gtx, mid)
			})
			return D{Size: image.Pt(w, d.Size.Y)}
		}))
		for i, w := range trail {
			if w == nil {
				continue
			}
			if i > 0 {
				kids = append(kids, layout.Rigid(layout.Spacer{Width: 8}.Layout))
			}
			kids = append(kids, layout.Rigid(w))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, kids...)
	})
}

// shellCollapsedTitle draws the 20dp semibold title that folds into shellTopBar
// once the list scrolls. When c is non-nil (Agents and Tabs), tapping it opens
// the session switcher and a quiet chevron hints at the menu.
func shellCollapsedTitle(gtx C, th *theme.Theme, title string, alpha float32, c *widget.Clickable) D {
	if alpha <= 0 {
		return D{}
	}
	if alpha < 1 {
		defer paint.PushOpacity(gtx.Ops, alpha).Pop()
	}
	draw := func(gtx C) D {
		gtx.Constraints.Min = image.Point{}
		kids := []layout.FlexChild{
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.SemiBold), 20, th.Fg, 1, title)
			}),
		}
		if c != nil {
			kids = append(kids,
				layout.Rigid(layout.Spacer{Width: 5}.Layout),
				layout.Rigid(func(gtx C) D {
					return sidebar.Icon(gtx, "chevron-down", gtx.Dp(14), th.Muted)
				}),
			)
		}
		return midFlex(gtx, kids...)
	}
	if c == nil {
		return draw(gtx)
	}
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(title + " — switch session").Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 4, Right: 6}.Layout(gtx, draw)
		call := m.Stop()
		size := image.Pt(d.Size.X, max(d.Size.Y, gtx.Dp(roundBtnSize)))
		if c.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(12)).Op(gtx.Ops))
		}
		defer op.Offset(image.Pt(0, (size.Y-d.Size.Y)/2)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return D{Size: size}
	})
}

// listScrollOffset returns how many pixels a vertical list has scrolled
// through its top collapse spacer of height travel. Positions past item 0
// clamp to travel; negative overscroll clamps to 0.
func listScrollOffset(pos layout.Position, travel int) int {
	if travel <= 0 {
		return 0
	}
	if pos.First > 0 {
		return travel
	}
	return min(max(pos.Offset, 0), travel)
}

// titleCollapseFraction maps scroll offset over the collapsible band height
// (travel) to [0, 1]. Under reduced motion it switches cleanly between 0 and 1
// at the midpoint without intermediate interpolation.
func titleCollapseFraction(offset, travel int, reduced bool) float32 {
	if travel <= 0 || offset <= 0 {
		return 0
	}
	if reduced {
		if offset*2 >= travel {
			return 1
		}
		return 0
	}
	if offset >= travel {
		return 1
	}
	return float32(offset) / float32(travel)
}

// layoutListWithHeadPad lays out list with an optional headPad-pixel invisible
// top spacer at index 0 to drive a collapsing title, and returns the scroll
// offset through that spacer.
func layoutListWithHeadPad(gtx C, list *layout.List, headPad, n int, el func(C, int) D) (D, int) {
	list.Axis = layout.Vertical
	if headPad <= 0 {
		d := list.Layout(gtx, n, func(gtx C, i int) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return el(gtx, i)
		})
		return d, 0
	}
	d := list.Layout(gtx, n+1, func(gtx C, i int) D {
		if i == 0 {
			return D{Size: image.Pt(gtx.Constraints.Max.X, headPad)}
		}
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return el(gtx, i-1)
	})
	return d, listScrollOffset(list.Position, headPad)
}

// collapsibleShell describes a list screen whose large title band collapses
// smoothly into shellTopBar as its sheet scrolls.
type collapsibleShell struct {
	title      string
	sub        layout.Widget
	titleClick *widget.Clickable
	lead       layout.Widget
	trail      []layout.Widget
	banners    layout.Widget
	body       func(gtx C, headPad int) int
	bottom     layout.Widget
}

// shellCollapsible draws the top bar, collapsible large title band, optional
// banners, rising rounded sheet, and optional bottom navigation bar. It lays
// out body first so this frame's fresh scroll offset drives the collapse with
// no one-frame lag or content jump.
func shellCollapsible(gtx C, th *theme.Theme, s collapsibleShell) {
	full := gtx.Constraints.Max
	fillMax(gtx, th.Bg)

	var navCall op.CallOp
	navH := 0
	if s.bottom != nil {
		ng := gtx
		ng.Constraints = layout.Constraints{Max: full}
		m := op.Record(gtx.Ops)
		d := s.bottom(ng)
		navCall = m.Stop()
		navH = d.Size.Y
	}

	topBarH := gtx.Dp(6 + roundBtnSize)
	collapsedGap := gtx.Dp(shellCollapsedGap)

	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(full.X, max(full.Y-topBarH-navH, 0))}
	mTitle := op.Record(gtx.Ops)
	titleD := shellTitleBlock(tg, th, s.title, s.sub)
	titleCall := mTitle.Stop()
	travel := max(titleD.Size.Y-collapsedGap, 0)

	var bannerCall op.CallOp
	bannerH := 0
	if s.banners != nil {
		bg := gtx
		bg.Constraints = layout.Constraints{Max: image.Pt(full.X, max(full.Y-topBarH-collapsedGap-navH, 0))}
		m := op.Record(gtx.Ops)
		d := s.banners(bg)
		bannerCall = m.Stop()
		bannerH = d.Size.Y
	}

	areaY := topBarH + collapsedGap
	listH := max(full.Y-navH-areaY-bannerH, 0)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(full.X, listH))
	mBody := op.Record(gtx.Ops)
	scrollPx := s.body(bg, travel)
	bodyCall := mBody.Stop()

	reduced := anim.Reduced()
	frac := titleCollapseFraction(scrollPx, travel, reduced)
	sheetTop := max(travel-scrollPx, 0)

	var largeAlpha, smallAlpha float32
	var titleSlideY int
	if reduced {
		largeAlpha = 1 - frac
		smallAlpha = frac
	} else {
		largeAlpha = min(max(1-frac*1.35, 0), 1)
		smallAlpha = min(max((frac-0.2)/0.8, 0), 1)
		titleSlideY = -int(float32(scrollPx) * 0.25)
	}

	if largeAlpha > 0 && sheetTop > 0 {
		maxY := areaY + sheetTop
		if bannerH == 0 {
			maxY += gtx.Dp(sheetRadius)
		}
		cl := clip.Rect{Min: image.Pt(0, topBarH), Max: image.Pt(full.X, min(maxY, full.Y-navH))}.Push(gtx.Ops)
		off := op.Offset(image.Pt(0, topBarH+titleSlideY)).Push(gtx.Ops)
		if largeAlpha < 1 {
			opac := paint.PushOpacity(gtx.Ops, largeAlpha)
			titleCall.Add(gtx.Ops)
			opac.Pop()
		} else {
			titleCall.Add(gtx.Ops)
		}
		off.Pop()
		cl.Pop()
	}

	if bannerH > 0 {
		off := op.Offset(image.Pt(0, areaY+sheetTop)).Push(gtx.Ops)
		bannerCall.Add(gtx.Ops)
		off.Pop()
	}

	sheetY := areaY + sheetTop + bannerH
	sheetBottom := full.Y - navH
	if sheetBottom > sheetY {
		r := gtx.Dp(sheetRadius)
		borderH := max(gtx.Dp(1), 1)
		sheetRect := image.Rect(0, sheetY, full.X, sheetBottom)
		paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.RRect{Rect: sheetRect, NW: r, NE: r}.Op(gtx.Ops))
		inner := image.Rect(0, sheetY+borderH, full.X, sheetBottom)
		paint.FillShape(gtx.Ops, th.Surface, clip.RRect{Rect: inner, NW: r, NE: r}.Op(gtx.Ops))
		cl := clip.RRect{Rect: inner, NW: r, NE: r}.Push(gtx.Ops)
		off := op.Offset(image.Pt(0, areaY+bannerH)).Push(gtx.Ops)
		bodyCall.Add(gtx.Ops)
		off.Pop()
		cl.Pop()
	}

	topGtx := gtx
	topGtx.Constraints = layout.Constraints{Max: image.Pt(full.X, topBarH)}
	var mid layout.Widget
	if smallAlpha > 0 {
		mid = func(gtx C) D {
			return shellCollapsedTitle(gtx, th, s.title, smallAlpha, s.titleClick)
		}
	}
	shellTopBar(topGtx, s.lead, mid, s.trail...)

	if navH > 0 {
		off := op.Offset(image.Pt(0, full.Y-navH)).Push(gtx.Ops)
		navCall.Add(gtx.Ops)
		off.Pop()
	}
}

// shellTitleBlock draws the 32sp bold large title and optional subtitle row under it.
func shellTitleBlock(gtx C, th *theme.Theme, title string, sub layout.Widget) D {
	bottom := unit.Dp(16)
	if sub != nil {
		bottom = 14
	}
	return layout.Inset{Top: 14, Left: 20, Right: 20, Bottom: bottom}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		kids := []layout.FlexChild{
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.Bold), 32, th.Fg, 1, title)
			}),
		}
		if sub != nil {
			kids = append(kids,
				layout.Rigid(layout.Spacer{Height: 8}.Layout),
				layout.Rigid(sub),
			)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
	})
}

// shellSection draws a quiet Muted 13sp section label with an optional leading
// dot and right-aligned mono note (count or latency).
func shellSection(gtx C, th *theme.Theme, dot color.NRGBA, title, right string, rightCol color.NRGBA, first bool) D {
	top := unit.Dp(20)
	if first {
		top = 18
	}
	if rightCol.A == 0 {
		rightCol = th.Muted
	}
	return layout.Inset{Top: top, Bottom: 6, Left: 20, Right: 20}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		var kids []layout.FlexChild
		if dot.A > 0 {
			kids = append(kids, layout.Rigid(func(gtx C) D {
				s := gtx.Dp(7)
				paint.FillShape(gtx.Ops, dot, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
				return D{Size: image.Pt(s+gtx.Dp(8), s)}
			}))
		}
		kids = append(kids, layout.Flexed(1, func(gtx C) D {
			return label(gtx, th, th.UIFont, 13, th.Muted, 1, title)
		}))
		if right != "" {
			kids = append(kids, layout.Rigid(func(gtx C) D {
				return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
					return label(gtx, th, th.MonoFont, 12, rightCol, 1, right)
				})
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, kids...)
	})
}

// shellBadge draws a red count pill with Bg text, matching the spec's 20dp badge.
func shellBadge(gtx C, th *theme.Theme, n int, small bool) D {
	sp := unit.Sp(12)
	h := gtx.Dp(20)
	px := gtx.Dp(6)
	if small {
		sp = 10.5
		h = gtx.Dp(17)
		px = gtx.Dp(5)
	}
	m := op.Record(gtx.Ops)
	d := label(gtx, th, weight(th.UIFont, font.SemiBold), sp, th.Bg, 1, strconv.Itoa(n))
	call := m.Stop()
	size := image.Pt(max(h, d.Size.X+2*px), h)
	paint.FillShape(gtx.Ops, th.Red, clip.UniformRRect(image.Rectangle{Max: size}, h/2).Op(gtx.Ops))
	defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: size}
}

// statePill draws a 22dp rounded pill for tab states and inline actions.
func statePill(gtx C, th *theme.Theme, bg, fg color.NRGBA, text string) D {
	return statePillContent(gtx, th, bg, fg, text, "")
}

func statePillContent(gtx C, th *theme.Theme, bg, fg color.NRGBA, text, icon string) D {
	h, px := gtx.Dp(22), gtx.Dp(9)
	if icon != "" {
		px = gtx.Dp(7)
	}
	maxWidth := gtx.Constraints.Max.X
	gtx.Constraints.Min.X = 0
	gtx.Constraints.Max.X = max(0, maxWidth-2*px)
	m := op.Record(gtx.Ops)
	drawText := func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.Medium), 12, fg, 1, text) }
	var d D
	if icon == "" {
		d = drawText(gtx)
	} else {
		gtx.Constraints.Min = image.Point{}
		d = midFlex(gtx,
			layout.Rigid(func(gtx C) D { return sidebar.Icon(gtx, icon, gtx.Dp(14), fg) }),
			layout.Rigid(layout.Spacer{Width: 3}.Layout),
			layout.Rigid(drawText),
		)
	}
	call := m.Stop()
	size := image.Pt(min(maxWidth, d.Size.X+2*px), h)
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: size}, h/2).Op(gtx.Ops))
	defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: size}
}

func clickableIconPill(gtx C, th *theme.Theme, c *widget.Clickable, bg, fg color.NRGBA, text, icon, description string) D {
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(description).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		fill := bg
		if c.Pressed() {
			fill = theme.Mix(fill, fg, 0.16)
		}
		return statePillContent(gtx, th, fill, fg, text, icon)
	})
}

// minTap is the least a control takes to tap, in real dp.
const minTap unit.Dp = 44

// padTap lays out draw, a control drawn smaller than minTap, with c's tap
// area grown around it to minTap square and by at least padX each side,
// past the size it returns, draw's own. Callers keep 2*padX between such
// controls, so their tap areas never overlap.
func padTap(gtx C, c *widget.Clickable, padX unit.Dp, draw func(gtx C, pressed bool) D) D {
	gtx.Constraints.Min = image.Point{}
	m := op.Record(gtx.Ops)
	d := draw(gtx, false)
	m.Stop()
	px := max(gtx.Dp(padX), (gtx.Dp(minTap)-d.Size.X+1)/2)
	py := max(0, (gtx.Dp(minTap)-d.Size.Y+1)/2)
	defer op.Offset(image.Pt(-px, -py)).Push(gtx.Ops).Pop()
	c.Layout(gtx, func(gtx C) D {
		pointer.CursorPointer.Add(gtx.Ops)
		off := op.Offset(image.Pt(px, py)).Push(gtx.Ops)
		press(gtx, c, func(gtx C) D { return draw(gtx, c.Pressed()) })
		off.Pop()
		return D{Size: d.Size.Add(image.Pt(2*px, 2*py))}
	})
	return d
}

// tapPill draws a 22dp state pill that acts as a button, with padTap's
// tap area.
func tapPill(gtx C, th *theme.Theme, c *widget.Clickable, padX unit.Dp, bg, fg color.NRGBA, text string) D {
	return padTap(gtx, c, padX, func(gtx C, pressed bool) D {
		semantic.LabelOp(text).Add(gtx.Ops)
		fill := bg
		if pressed {
			fill = theme.Mix(fill, fg, 0.16)
		}
		return statePill(gtx, th, fill, fg, text)
	})
}

// pillButton draws a 40dp-tall full-radius button used in Needs you cards.
func pillButton(gtx C, th *theme.Theme, c *widget.Clickable, bg, fg color.NRGBA, text string, chev, live bool) D {
	draw := func(gtx C) D {
		h := gtx.Dp(pillBtnH)
		fill := bg
		if live && c.Pressed() {
			fill = theme.Mix(fill, th.Fg, 0.1)
		}
		m := op.Record(gtx.Ops)
		mg := gtx
		mg.Constraints.Min = image.Point{}
		var kids []layout.FlexChild
		kids = append(kids, layout.Rigid(func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, font.SemiBold), 14, fg, 1, text)
		}))
		if chev {
			kids = append(kids,
				layout.Rigid(layout.Spacer{Width: 4}.Layout),
				layout.Rigid(func(gtx C) D { return sidebar.Icon(gtx, "chevron-right", gtx.Dp(16), fg) }),
			)
		}
		content := midFlex(mg, kids...)
		call := m.Stop()
		w := max(gtx.Constraints.Min.X, content.Size.X+gtx.Dp(32))
		if gtx.Constraints.Max.X > 0 && w > gtx.Constraints.Max.X {
			w = gtx.Constraints.Max.X
		}
		size := image.Pt(w, h)
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rectangle{Max: size}, h/2).Op(gtx.Ops))
		defer op.Offset(size.Sub(content.Size).Div(2)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return D{Size: size}
	}
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.45).Pop()
		return draw(gtx)
	}
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(text).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		return press(gtx, c, draw)
	})
}

// quietPillButton draws a 40dp-tall borderless Muted button ("Later", "Why?").
func quietPillButton(gtx C, th *theme.Theme, c *widget.Clickable, text string, live bool) D {
	draw := func(gtx C) D {
		h := gtx.Dp(pillBtnH)
		m := op.Record(gtx.Ops)
		content := label(gtx, th, weight(th.UIFont, font.Medium), 14, th.Muted, 1, text)
		call := m.Stop()
		size := image.Pt(content.Size.X+gtx.Dp(20), h)
		if live && c.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.UniformRRect(image.Rectangle{Max: size}, h/2).Op(gtx.Ops))
		}
		defer op.Offset(size.Sub(content.Size).Div(2)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return D{Size: size}
	}
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.45).Pop()
		return draw(gtx)
	}
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(text).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		return press(gtx, c, draw)
	})
}

// bottomFade paints a vertical fade from transparent to Surface over the
// bottom h dp of the sheet so scrolling rows melt behind the floating box.
func bottomFade(gtx C, th *theme.Theme, h unit.Dp) {
	size := gtx.Constraints.Max
	fh := min(gtx.Dp(h), size.Y)
	if fh <= 0 {
		return
	}
	y0 := size.Y - fh
	solidY := y0 + fh*55/100
	clear := th.Surface
	clear.A = 0
	cl := clip.Rect{Min: image.Pt(0, y0), Max: size}.Push(gtx.Ops)
	paint.LinearGradientOp{
		Stop1:  layout.FPt(image.Pt(0, y0)),
		Stop2:  layout.FPt(image.Pt(0, solidY)),
		Color1: clear,
		Color2: th.Surface,
	}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	cl.Pop()
}

// floatingPromptBox draws the 56dp floating pill composer over a list screen.
// It returns true when the user tapped +, tapped the send arrow, or submitted
// the editor so the caller can open the New tab screen with the typed text.
func floatingPromptBox(gtx C, th *theme.Theme, add, boxClick, send *widget.Clickable, ed *widget.Editor, placeholder string) (D, bool) {
	ed.SingleLine = true
	ed.Submit = true
	open := false
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			open = true
		}
	}
	if add.Clicked(gtx) || send.Clicked(gtx) {
		open = true
	}
	if boxClick.Clicked(gtx) {
		gtx.Execute(key.FocusCmd{Tag: ed})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	hasText := strings.TrimSpace(ed.Text()) != ""
	sendBg, sendFg := th.SurfaceElevated, th.Muted
	if hasText {
		sendBg, sendFg = th.Primary, th.OnPrimary
	}
	h := gtx.Dp(floatBoxH)
	r := h / 2
	d := layout.Inset{Left: 12, Right: 12, Bottom: floatBoxGap}.Layout(gtx, func(gtx C) D {
		w := gtx.Constraints.Max.X
		rect := image.Rect(0, 0, w, h)
		// Soft drop shadow + 1px Elevated ring + SurfaceSecondary pill fill.
		shadow := rect.Add(image.Pt(0, gtx.Dp(4)))
		paint.FillShape(gtx.Ops, color.NRGBA{A: 72}, clip.UniformRRect(shadow, r).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(rect, r).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(rect.Inset(1), r-1).Op(gtx.Ops))

		g := gtx
		g.Constraints = layout.Exact(image.Pt(w, h))
		layout.UniformInset(6).Layout(g, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return circleButton(gtx, th, add, minTap, 20, th.SurfaceElevated, th.Fg, placeholder, icon("plus"))
				}),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return boxClick.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(minTap))
						return layout.W.Layout(gtx, func(gtx C) D {
							gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
							return layout.Stack{}.Layout(gtx,
								layout.Stacked(func(gtx C) D {
									if ed.Len() > 0 {
										return D{}
									}
									return label(gtx, th, th.UIFont, 15, th.Muted, 1, placeholder)
								}),
								layout.Stacked(func(gtx C) D {
									gtx.Constraints.Min.X = gtx.Constraints.Max.X
									return ed.Layout(gtx, th.Shaper, th.UIFont, 15, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.SurfaceSecondary, th.Primary, 0.35)))
								}),
							)
						})
					})
				}),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Rigid(func(gtx C) D {
					return circleButton(gtx, th, send, minTap, 20, sendBg, sendFg, "Start", icon("arrow-up"))
				}),
			)
		})
		return D{Size: image.Pt(w, h)}
	})
	return d, open
}

// shellSearchBar draws an inline search input inside a list sheet.
func shellSearchBar(gtx C, th *theme.Theme, ed *widget.Editor, boxClick, clearBtn *widget.Clickable, hint string) D {
	ed.SingleLine = true
	if clearBtn.Clicked(gtx) {
		ed.SetText("")
	}
	if boxClick.Clicked(gtx) {
		gtx.Execute(key.FocusCmd{Tag: ed})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	return layout.Inset{Left: 14, Right: 14, Top: 14, Bottom: 4}.Layout(gtx, func(gtx C) D {
		ring := th.SurfaceElevated
		if gtx.Focused(ed) {
			ring = theme.Mix(th.SurfaceSecondary, th.Primary, 0.65)
		}
		return box(gtx, th.SurfaceSecondary, ring, 14, layout.Inset{Left: 12, Right: 6, Top: 4, Bottom: 4}, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(36))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Right: 8}.Layout(gtx, func(gtx C) D {
						return sidebar.Icon(gtx, "search", gtx.Dp(16), th.Muted)
					})
				}),
				layout.Flexed(1, func(gtx C) D {
					return boxClick.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return layout.Stack{}.Layout(gtx,
							layout.Stacked(func(gtx C) D {
								if ed.Len() > 0 {
									return D{}
								}
								return label(gtx, th, th.UIFont, 14.5, th.Muted, 1, hint)
							}),
							layout.Stacked(func(gtx C) D {
								gtx.Constraints.Min.X = gtx.Constraints.Max.X
								return ed.Layout(gtx, th.Shaper, th.UIFont, 14.5, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.SurfaceSecondary, th.Primary, 0.35)))
							}),
						)
					})
				}),
				layout.Rigid(func(gtx C) D {
					if ed.Len() == 0 {
						return D{}
					}
					return padTap(gtx, clearBtn, 0, func(gtx C, pressed bool) D {
						semantic.LabelOp("Clear search").Add(gtx.Ops)
						sz, is := gtx.Dp(32), gtx.Dp(16)
						if pressed {
							paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceSecondary, th.Fg, 0.1), clip.Ellipse(image.Rect(0, 0, sz, sz)).Op(gtx.Ops))
						}
						o := op.Offset(image.Pt((sz-is)/2, (sz-is)/2)).Push(gtx.Ops)
						sidebar.Icon(gtx, "x", is, th.Muted)
						o.Pop()
						return D{Size: image.Pt(sz, sz)}
					})
				}),
			)
		})
	})
}
