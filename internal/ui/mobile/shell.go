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

	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Shared chrome measurements in real dp, matching the mobile layout spec.
const (
	roundBtnSize unit.Dp = 44
	sheetRadius  unit.Dp = 30
	cardRadius   unit.Dp = 22
	pillBtnH     unit.Dp = 40
	floatBoxH    unit.Dp = 56
	floatBoxGap  unit.Dp = 8
	floatClear   unit.Dp = 80 // bottom padding inside a list so the last item clears the floating box
	bottomNavH   unit.Dp = 68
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
}

// topRoundButton is the 44dp SurfaceSecondary round icon button used in top bars.
func topRoundButton(gtx C, th *theme.Theme, c *widget.Clickable, desc string, draw func(C, color.NRGBA, int)) D {
	return circleButton(gtx, th, c, roundBtnSize, 20, th.SurfaceSecondary, th.Fg, desc, draw)
}

// shellTopBar lays out the top row of 44dp round buttons over the page background.
func shellTopBar(gtx C, lead layout.Widget, trail ...layout.Widget) D {
	return layout.Inset{Top: 6, Left: 14, Right: 14}.Layout(gtx, func(gtx C) D {
		kids := make([]layout.FlexChild, 0, 2+len(trail)*2)
		if lead != nil {
			kids = append(kids, layout.Rigid(lead))
		}
		kids = append(kids, layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 0)} }))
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

// shellSheet draws the rounded Surface sheet with 30dp top corners and a 1dp
// SurfaceElevated top edge, clipping its body inside the sheet.
func shellSheet(gtx C, th *theme.Theme, body layout.Widget) D {
	size := gtx.Constraints.Max
	r := gtx.Dp(sheetRadius)
	rect := image.Rectangle{Max: size}
	// Draw the 1dp curved top edge by painting SurfaceElevated then shifting Surface down 1dp.
	borderH := max(gtx.Dp(1), 1)
	paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.RRect{Rect: rect, NW: r, NE: r}.Op(gtx.Ops))
	inner := image.Rect(0, borderH, size.X, size.Y)
	paint.FillShape(gtx.Ops, th.Surface, clip.RRect{Rect: inner, NW: r, NE: r}.Op(gtx.Ops))
	defer clip.RRect{Rect: inner, NW: r, NE: r}.Push(gtx.Ops).Pop()
	return body(gtx)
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
	h := gtx.Dp(22)
	px := gtx.Dp(9)
	m := op.Record(gtx.Ops)
	d := label(gtx, th, weight(th.UIFont, font.Medium), 12, fg, 1, text)
	call := m.Stop()
	size := image.Pt(d.Size.X+2*px, h)
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: size}, h/2).Op(gtx.Ops))
	defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: size}
}

// clickableStatePill wraps statePill in a clickable with a pressed tint.
func clickableStatePill(gtx C, th *theme.Theme, c *widget.Clickable, bg, fg color.NRGBA, text string) D {
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(text).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		fill := bg
		if c.Pressed() {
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
		return draw(gtx)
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
		return draw(gtx)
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
					return circleButton(gtx, th, add, 42, 20, th.SurfaceElevated, th.Fg, placeholder, icon("plus"))
				}),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return boxClick.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(42))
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
					return circleButton(gtx, th, send, 42, 20, sendBg, sendFg, "Start", icon("arrow-up"))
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
					return circleButton(gtx, th, clearBtn, 32, 16, color.NRGBA{}, th.Muted, "Clear search", icon("x"))
				}),
			)
		})
	})
}
