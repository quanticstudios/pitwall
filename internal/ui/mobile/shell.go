package mobile

import (
	"image"
	"image/color"
	"math"
	"strconv"

	"gioui.org/f32"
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

	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Shared chrome measurements in real dp, matching the mobile layout spec.
const (
	roundBtnSize unit.Dp = 44
	sheetRadius  unit.Dp = 26
	cardRadius   unit.Dp = 20
	pillBtnH     unit.Dp = 44
	headerH      unit.Dp = 64
	dockH        unit.Dp = 60
	dockMargin   unit.Dp = 12
	floatClear   unit.Dp = 96 // bottom padding inside a list so the last item clears the dock
)

const (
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

// bigText reports whether the phone's text size is so large that rows stack
// what they set side by side.
func bigText(gtx C) bool { return gtx.Metric.PxPerSp > 1.5*gtx.Metric.PxPerDp }

// capText holds text to most times its normal size, for controls that
// share one row.
func capText(gtx C, most float32) C {
	gtx.Metric.PxPerSp = min(gtx.Metric.PxPerSp, most*gtx.Metric.PxPerDp)
	return gtx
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

// listScrollOffset returns how many pixels a vertical list has scrolled
// through its top spacer of height travel. Positions past item 0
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

// layoutListWithHeadPad lays out list with an optional headPad-pixel invisible
// top spacer at index 0, and returns the scroll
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

// collapsibleShell describes a list screen: a one-row header over a rounded
// sheet that runs to the window's bottom, under the dock. headPad is 0, as
// the header keeps its height.
type collapsibleShell struct {
	title   string
	sub     layout.Widget // beside the title, such as the session chip
	lead    layout.Widget
	trail   []layout.Widget
	banners layout.Widget
	body    func(gtx C, headPad int) int
	bottom  layout.Widget
}

func shellCollapsible(gtx C, th *theme.Theme, s collapsibleShell) {
	full := gtx.Constraints.Max
	fillMax(gtx, th.Bg)
	hg := gtx
	hg.Constraints = layout.Constraints{Max: full}
	y := shellHeader(hg, th, s).Size.Y
	if s.banners != nil {
		off := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		y += s.banners(hg).Size.Y
		off.Pop()
	}

	// The dock goes on top but lays out first: the body reads its height.
	var dock D
	m := op.Record(gtx.Ops)
	if s.bottom != nil {
		dock = s.bottom(hg)
	}
	call := m.Stop()

	if y < full.Y {
		r := gtx.Dp(sheetRadius)
		sheet := image.Rect(0, y, full.X, full.Y)
		roundedSheet(gtx, th, sheet, r, max(gtx.Dp(1), 1), func() {
			defer op.Offset(image.Pt(0, y)).Push(gtx.Ops).Pop()
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(full.X, full.Y-y))
			s.body(bg, 0)
		})
	}

	if dock.Size.Y == 0 {
		return
	}
	bottomFade(hg, th, 120)
	defer op.Offset(image.Pt(0, full.Y-dock.Size.Y)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}

// roundedSheet draws w on the Surface sheet over Bg, under an edge line, with
// top corners of radius r.
// why: the corners go over w instead of clipping it. Text inside a rounded
// clip as large as the screen costs the GPU a pass of its own, and the clip
// itself another screen of pixels, on every frame.
func roundedSheet(gtx C, th *theme.Theme, sheet image.Rectangle, r, line int, w func()) {
	paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.Rect{Min: sheet.Min, Max: image.Pt(sheet.Max.X, sheet.Min.Y+line)}.Op())
	in := sheet
	in.Min.Y += line
	cl := clip.Rect(in).Push(gtx.Ops)
	paint.Fill(gtx.Ops, th.Surface)
	w()
	cl.Pop()
	for _, right := range []bool{false, true} {
		corner(gtx, th.SurfaceElevated, sheet, r, line, right)
		corner(gtx, th.Bg, sheet, r, 0, right)
	}
}

// roundTop fills rect, its top corners round. why: only the strip with the
// corners is a path, which the GPU draws twice.
func roundTop(gtx C, col color.NRGBA, rect image.Rectangle, r int) {
	top := rect
	top.Max.Y = min(rect.Min.Y+r, rect.Max.Y)
	paint.FillShape(gtx.Ops, col, clip.RRect{Rect: top, NW: r, NE: r}.Op(gtx.Ops))
	rect.Min.Y = top.Max.Y
	paint.FillShape(gtx.Ops, col, clip.Rect(rect).Op())
}

// corner fills what a round top corner of sheet leaves of its square, with
// the arc down pixels lower.
func corner(gtx C, col color.NRGBA, sheet image.Rectangle, r, down int, right bool) {
	const iq = 1 - 4*(math.Sqrt2-1)/3
	x, s := float32(sheet.Min.X), float32(1)
	if right {
		x, s = float32(sheet.Max.X), -1
	}
	y, d, n := float32(sheet.Min.Y), float32(down), float32(r)
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(f32.Pt(x, y))
	p.LineTo(f32.Pt(x+s*n, y))
	p.LineTo(f32.Pt(x+s*n, y+d))
	p.CubeTo(f32.Pt(x+s*n*iq, y+d), f32.Pt(x, y+d+n*iq), f32.Pt(x, y+d+n))
	p.Close()
	paint.FillShape(gtx.Ops, col, clip.Outline{Path: p.End()}.Op())
}

// shellHeader draws the lead button, the title, what goes beside it and the
// trailing buttons in one row, taller only when large text needs it.
func shellHeader(gtx C, th *theme.Theme, s collapsibleShell) D {
	gtx = capText(gtx, 1.3)
	in := layout.Inset{Left: 20, Right: 14}
	var kids []layout.FlexChild
	if s.lead != nil {
		in.Left = 14
		kids = append(kids, layout.Rigid(s.lead), layout.Rigid(layout.Spacer{Width: 12}.Layout))
	}
	kids = append(kids,
		layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.Bold), 26, th.Fg, 1, s.title) }),
		layout.Flexed(1, func(gtx C) D {
			w := gtx.Constraints.Max.X
			if s.sub == nil {
				return D{Size: image.Pt(w, 0)}
			}
			gtx.Constraints.Min = image.Point{}
			d := layout.Inset{Left: 10, Right: 8}.Layout(gtx, s.sub)
			return D{Size: image.Pt(w, d.Size.Y)}
		}))
	for i, w := range s.trail {
		if i > 0 {
			kids = append(kids, layout.Rigid(layout.Spacer{Width: 8}.Layout))
		}
		kids = append(kids, layout.Rigid(w))
	}
	m := op.Record(gtx.Ops)
	d := in.Layout(gtx, func(gtx C) D { return layout.Flex{Alignment: layout.Middle}.Layout(gtx, kids...) })
	call := m.Stop()
	h := max(gtx.Dp(headerH), d.Size.Y+gtx.Dp(20))
	defer op.Offset(image.Pt(0, (h-d.Size.Y)/2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: image.Pt(gtx.Constraints.Max.X, h)}
}

// shellSection draws a quiet section label, in col when it has one, with a
// right-aligned note (count or latency).
func shellSection(gtx C, th *theme.Theme, col color.NRGBA, title, right string, rightCol color.NRGBA, first bool) D {
	top := unit.Dp(14)
	if first {
		top = 18
	}
	if col.A == 0 {
		col = th.Muted
	}
	if rightCol.A == 0 {
		rightCol = th.Muted
	}
	return layout.Inset{Top: top, Bottom: 8, Left: 20, Right: 20}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		f := weight(th.UIFont, font.Medium)
		kids := []layout.FlexChild{layout.Flexed(1, func(gtx C) D {
			return label(gtx, th, f, 13, th.Readable(col, th.Surface), 1, title)
		})}
		if right != "" {
			kids = append(kids, layout.Rigid(func(gtx C) D {
				return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
					return label(gtx, th, f, 13, rightCol, 1, right)
				})
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, kids...)
	})
}

// shellBadge draws a red count pill with Bg text, 18dp or as tall as its
// text needs.
func shellBadge(gtx C, th *theme.Theme, n int) D {
	m := op.Record(gtx.Ops)
	gtx.Constraints.Min = image.Point{}
	d := label(gtx, th, weight(th.UIFont, font.Bold), 12, th.Bg, 1, strconv.Itoa(n))
	call := m.Stop()
	h := max(gtx.Dp(18), d.Size.Y)
	size := image.Pt(max(h, d.Size.X+2*gtx.Dp(5)), h)
	paint.FillShape(gtx.Ops, th.Red, clip.UniformRRect(image.Rectangle{Max: size}, h/2).Op(gtx.Ops))
	defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: size}
}

// statePill draws a 22dp rounded pill for tab states and inline actions.
func statePill(gtx C, th *theme.Theme, bg, fg color.NRGBA, text string) D {
	return statePillContent(gtx, th, bg, fg, text, nil)
}

func statePillContent(gtx C, th *theme.Theme, bg, fg color.NRGBA, text string, icon layout.Widget) D {
	px := gtx.Dp(9)
	if icon != nil {
		px = gtx.Dp(7)
	}
	maxWidth := gtx.Constraints.Max.X
	gtx.Constraints.Min.X = 0
	gtx.Constraints.Max.X = max(0, maxWidth-2*px)
	m := op.Record(gtx.Ops)
	drawText := func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.Medium), 12, fg, 1, text) }
	var d D
	if icon == nil {
		d = drawText(gtx)
	} else {
		gtx.Constraints.Min = image.Point{}
		d = midFlex(gtx,
			layout.Rigid(icon),
			layout.Rigid(layout.Spacer{Width: 3}.Layout),
			layout.Rigid(drawText),
		)
	}
	call := m.Stop()
	h := max(gtx.Dp(22), d.Size.Y+gtx.Dp(4))
	size := image.Pt(min(maxWidth, d.Size.X+2*px), h)
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: size}, h/2).Op(gtx.Ops))
	defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: size}
}

// minTap is the least a control takes to tap, in real dp.
const minTap unit.Dp = 44

// padTap lays out draw, a control drawn smaller than minTap, with c's tap
// area grown around it to minTap square and by at least padX each side,
// past the size it returns, draw's own. Callers keep 2*padX between such
// controls, so their tap areas never overlap.
func padTap(gtx C, c *widget.Clickable, padX unit.Dp, draw func(gtx C, pressed bool) D) D {
	return padTapH(gtx, c, padX, minTap, draw)
}

// padTapH is padTap with a tap area h high.
func padTapH(gtx C, c *widget.Clickable, padX, h unit.Dp, draw func(gtx C, pressed bool) D) D {
	gtx.Constraints.Min = image.Point{}
	m := op.Record(gtx.Ops)
	d := draw(gtx, false)
	m.Stop()
	px := max(gtx.Dp(padX), (gtx.Dp(minTap)-d.Size.X+1)/2)
	py := max(0, (gtx.Dp(h)-d.Size.Y+1)/2)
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
		h := max(gtx.Dp(pillBtnH), content.Size.Y+gtx.Dp(16))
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

// bottomFade paints a vertical fade from transparent to Surface over the
// bottom h dp of the sheet so scrolling rows melt behind the dock.
// Taps and drags go through it to the rows.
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
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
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
