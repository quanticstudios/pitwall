package settings

import (
	"image"
	"image/color"
	"strings"

	"gioui.org/font"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func hex(c config.Color) color.NRGBA {
	if c == "" {
		return color.NRGBA{A: 0xff}
	}
	return theme.Hex(string(c))
}

// themeCards is aide's ThemePicker: a grid of preview cards, the current
// theme ringed in the accent color. A click applies the theme.
func (p *Page) themeCards(gtx gl.Context) gl.Dimensions {
	w := gtx.Constraints.Max.X
	cols := themeCols(gtx, w)
	gap := gtx.Dp(12)
	cw := (w - gap*(cols-1)) / cols
	y, rowH := 0, 0
	for i, t := range p.themes {
		c := p.btn("theme:" + t.Name)
		for c.Clicked(gtx) {
			if p.s.FollowSystem {
				p.save("appearance", "follow_system", nil)
			}
			if t.Name != p.s.ThemeName || p.s.FollowSystem {
				p.saveValue("theme", "name", config.Quote(t.Name))
			}
		}
		if i > 0 && i%cols == 0 {
			y, rowH = y+rowH+gap, 0
		}
		o := op.Offset(image.Pt((i%cols)*(cw+gap), y)).Push(gtx.Ops)
		g := gtx
		g.Constraints = gl.Constraints{Min: image.Pt(cw, 0), Max: image.Pt(cw, gtx.Constraints.Max.Y)}
		d := kit.Clickable(g, c, func(gtx gl.Context) gl.Dimensions {
			d := p.themeCard(gtx, t, cw, c.Hovered())
			if gtx.Focused(c) {
				kit.FocusRing(gtx, p.th, image.Rectangle{Max: d.Size}, gtx.Dp(8))
			}
			return d
		})
		o.Pop()
		rowH = max(rowH, d.Size.Y)
	}
	return gl.Dimensions{Size: image.Pt(w, y+rowH)}
}

func (p *Page) themeCard(gtx gl.Context, t config.NamedTheme, w int, hover bool) gl.Dimensions {
	th := p.th
	pad := gtx.Dp(8)
	tw := w - 2*pad
	thH := tw * 10 / 16
	// A custom theme's tag sits right of the name, which shortens to fit.
	var tag op.CallOp
	var tagD gl.Dimensions
	g := gtx
	g.Constraints.Max.X = tw
	if t.Custom {
		m := op.Record(gtx.Ops)
		tagD = p.text(gtx, th.UIFont, p.th.Sp(theme.Small), th.Muted, "custom")
		tag = m.Stop()
		g.Constraints.Max.X = max(0, tw-tagD.Size.X-gtx.Dp(8))
	}
	m := op.Record(gtx.Ops)
	name := p.text(g, weight(th.UIFont, font.Medium), p.th.Sp(theme.Body), th.Fg, t.Name)
	call := m.Stop()
	h := pad + thH + gtx.Dp(8) + name.Size.Y + pad
	sz := image.Pt(w, h)
	sel := t.Name == p.s.ThemeName
	ring, rw := th.Border, 1
	switch {
	case sel:
		ring, rw = th.Primary, gtx.Dp(2)
	case hover:
		ring = theme.Mix(th.Border, th.Fg, 0.25)
	}
	r := gtx.Dp(8)
	rrect(gtx, ring, image.Rectangle{Max: sz}, r)
	rrect(gtx, th.SurfaceSecondary, image.Rectangle{Max: sz}.Inset(rw), r-rw)

	o := op.Offset(image.Pt(pad, pad)).Push(gtx.Ops)
	thumbnail(gtx, t.Theme, image.Pt(tw, thH))
	o.Pop()
	o = op.Offset(image.Pt(pad, pad+thH+gtx.Dp(8))).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	if t.Custom {
		o := op.Offset(image.Pt(w-pad-tagD.Size.X, pad+thH+gtx.Dp(8))).Push(gtx.Ops)
		tag.Add(gtx.Ops)
		o.Pop()
	}
	return gl.Dimensions{Size: sz}
}

// thumbnail is aide's ThemeThumbnail: a sidebar of tab rows with status
// dots beside a terminal pane with a few colored lines.
func thumbnail(gtx gl.Context, t config.Theme, sz image.Point) {
	k := t.Colors
	defer clip.UniformRRect(image.Rectangle{Max: sz}, gtx.Dp(6)).Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, hex(k.Sidebar))
	u := float32(sz.Y) / 100 // layout in hundredths of the height
	px := func(v float32) int { return int(v*u + 0.5) }
	bar := func(x, y, w float32, c color.NRGBA) {
		rrect(gtx, c, image.Rect(px(x), px(y), px(x+w), px(y+5)), px(2.5))
	}
	side := float32(sz.X) * 0.3 / u
	// the selected tab's row
	rrect(gtx, hex(k.SurfaceSecondary), image.Rect(px(5), px(24), px(side-5), px(40)), px(4))
	for i, c := range []config.Color{k.Blue, k.Yellow, k.Green} {
		y := 12 + float32(i)*18
		rrect(gtx, hex(c), image.Rect(px(10), px(y), px(16), px(y+6)), px(3))
		bar(20, y+0.5, (side-30)*[]float32{0.8, 0.6, 0.7}[i], theme.Mix(hex(k.Sidebar), hex(k.Fg), []float32{0.5, 0.9, 0.5}[i]))
	}
	pane := image.Rect(px(side), px(6), sz.X-px(6), sz.Y-px(6))
	rrect(gtx, hex(t.Terminal.Background), pane, px(5))
	x0 := side + 8
	pw := float32(pane.Dx()) / u
	ansi := func(i int) color.NRGBA {
		if i < len(t.Terminal.ANSI) {
			return hex(t.Terminal.ANSI[i])
		}
		return hex(t.Terminal.Foreground)
	}
	fg := hex(t.Terminal.Foreground)
	bar(x0, 16, pw*0.15, ansi(2))
	bar(x0+pw*0.18, 16, pw*0.4, fg)
	bar(x0, 30, pw*0.6, theme.Mix(hex(t.Terminal.Background), fg, 0.6))
	bar(x0, 44, pw*0.25, ansi(4))
	bar(x0+pw*0.28, 44, pw*0.2, ansi(3))
	bar(x0, 58, pw*0.15, ansi(2))
	rrect(gtx, hex(t.Terminal.Cursor), image.Rect(px(x0+pw*0.18), px(57), px(x0+pw*0.18+4), px(64)), 0)
	// a card with the accent dot, like aide's
	card := image.Rect(pane.Max.X-px(36), pane.Max.Y-px(20), pane.Max.X-px(6), pane.Max.Y-px(6))
	rrect(gtx, hex(k.Surface), card, px(3))
	d := px(8)
	c := image.Pt(card.Max.X-px(5)-d, card.Min.Y+(card.Dy()-d)/2)
	rrect(gtx, hex(k.Primary), image.Rectangle{Min: c, Max: c.Add(image.Pt(d, d))}, d/2)
}

// followSystemToggle switches [appearance] follow_system. Turning it off keeps
// the currently active theme pinned in [theme] name when name was "system".
func (p *Page) followSystemToggle() gl.Widget {
	return p.switchOf("appearance.follow_system", p.s.FollowSystem, func() {
		if p.s.FollowSystem {
			p.save("appearance", "follow_system", nil)
			if p.s.ThemeName != "" {
				p.saveValue("theme", "name", config.Quote(p.s.ThemeName))
			}
		} else {
			p.saveValue("appearance", "follow_system", "true")
		}
	})
}

// themePicker is a dropdown of all available themes for [appearance] theme_light
// and theme_dark.
func (p *Page) themePicker(k, cur, def string) gl.Widget {
	ddKey := "theme:" + k
	id := "dd:" + ddKey
	dd := p.richDropdown(ddKey, dropdownSpec{
		triggerW: 240, maxHeight: 300,
		trigger: func(gtx gl.Context, maxW int) gl.Dimensions {
			th := p.th
			x, h := 0, p.ctl(gtx, 32)
			if t := p.findNamedTheme(cur); t != nil {
				sw := gtx.Dp(16)
				o := op.Offset(image.Pt(0, (h-sw)/2)).Push(gtx.Ops)
				themeSwatch(gtx, t.Theme, sw, th.Border)
				o.Pop()
				x = sw + gtx.Dp(8)
			}
			g := gtx
			g.Constraints.Max.X = max(0, maxW-x)
			m := op.Record(gtx.Ops)
			td := p.text(g, th.UIFont, th.Sp(theme.Body), th.Fg, cur)
			call := m.Stop()
			o := op.Offset(image.Pt(x, (h-td.Size.Y)/2)).Push(gtx.Ops)
			call.Add(gtx.Ops)
			o.Pop()
			return gl.Dimensions{Size: image.Pt(x+td.Size.X, h)}
		},
		open: func(string) ([]kit.DropdownItem, int, func(int)) {
			th, sel := p.th, -1
			items := make([]kit.DropdownItem, len(p.themes))
			for i, t := range p.themes {
				items[i] = kit.DropdownItem{Btn: p.btn("themeopt:" + k + ":" + t.Name), Label: t.Name,
					Icon: func(gtx gl.Context, size int) gl.Dimensions {
						themeSwatch(gtx, t.Theme, size, th.Border)
						return gl.Dimensions{Size: image.Pt(size, size)}
					}}
				if t.Custom {
					items[i].Detail = "custom"
				}
				if t.Name == cur {
					sel = i
				}
			}
			return items, sel, func(i int) {
				if name := p.themes[i].Name; name == def {
					p.save("appearance", k, nil)
				} else {
					p.saveValue("appearance", k, config.Quote(name))
				}
			}
		},
	})
	return func(gtx gl.Context) gl.Dimensions {
		for p.btn(id + "reset").Clicked(gtx) {
			p.save("appearance", k, nil)
		}
		return hstack(gtx, 4, p.resetSlot(id+"reset", cur != def), dd)
	}
}

func (p *Page) findNamedTheme(name string) *config.NamedTheme {
	for i := range p.themes {
		if p.themes[i].Name == name {
			return &p.themes[i]
		}
	}
	return nil
}

// themeSwatch draws a small rounded color chip: background, terminal canvas,
// and primary accent dot.
func themeSwatch(gtx gl.Context, t config.Theme, sz int, border color.NRGBA) {
	r := gtx.Dp(4)
	rrect(gtx, border, image.Rect(0, 0, sz, sz), r)
	in := image.Rect(1, 1, sz-1, sz-1)
	rrect(gtx, hex(t.Colors.Bg), in, max(0, r-1))
	pane := image.Rect(sz/3, 2, sz-2, sz-2)
	rrect(gtx, hex(t.Terminal.Background), pane, max(0, r-2))
	dot := max(4, sz/3)
	c := image.Pt(sz-2-dot-1, sz-2-dot-1)
	rrect(gtx, hex(t.Colors.Primary), image.Rectangle{Min: c, Max: c.Add(image.Pt(dot, dot))}, dot/2)
}

// fontPicker is a dropdown of installed families with a filter field.
func (p *Page) fontPicker(k, cur, def string) gl.Widget {
	id := "dd:" + k
	dd := p.richDropdown(k, dropdownSpec{
		triggerW: 240, popW: 280, maxHeight: 280, search: true, placeholder: "Filter fonts",
		trigger: func(gtx gl.Context, maxW int) gl.Dimensions {
			gtx.Constraints.Max.X = maxW
			return p.text(gtx, p.th.UIFont, p.th.Sp(theme.Body), p.th.Fg, cur)
		},
		open: func(q string) ([]kit.DropdownItem, int, func(int)) {
			fams := families(nil)
			p.ddKit.Empty = "No installed font matches"
			if fams == nil {
				p.ddKit.Empty = "Reading installed fonts…"
				p.ddInvalidate = true
			}
			q = strings.ToLower(q)
			var shown []string
			var items []kit.DropdownItem
			sel := -1
			for _, f := range fams {
				if !strings.Contains(strings.ToLower(f), q) {
					continue
				}
				if strings.EqualFold(f, cur) {
					sel = len(items)
				}
				shown = append(shown, f)
				items = append(items, kit.DropdownItem{Btn: p.btn("font:" + f), Label: f})
			}
			return items, sel, func(i int) {
				if f := shown[i]; strings.EqualFold(f, def) {
					p.save("font", k, nil)
				} else {
					p.saveValue("font", k, config.Quote(f))
				}
			}
		},
	})
	return func(gtx gl.Context) gl.Dimensions {
		for p.btn(id + "reset").Clicked(gtx) {
			p.save("font", k, nil)
		}
		return hstack(gtx, 4, p.resetSlot(id+"reset", !strings.EqualFold(cur, def)), dd)
	}
}
