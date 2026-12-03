package settings

import (
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// dropdown is a dropdown of a few fixed values for table.k, labels
// naming opts, with cur picked; picking one saves it, as themePicker's
// list does.
func (p *Page) dropdown(table, k string, opts, labels []string, cur string) gl.Widget {
	return p.dropdownOf("pick:"+table+"."+k, opts, labels, cur, func(o string) { p.saveValue(table, k, config.Quote(o)) })
}

// dropdownOf is a dropdown keyed ddKey that runs pick with the option
// chosen when it is not cur. A cur that is no option shows as it is.
func (p *Page) dropdownOf(ddKey string, opts, labels []string, cur string, pick func(string)) gl.Widget {
	return p.dropdownWith(ddKey, opts, labels, cur, "", pick)
}

// promptDropdown is a dropdown that shows prompt, such as "Add preset",
// and runs pick with whichever option is chosen, one labeled as the
// prompt included.
func (p *Page) promptDropdown(ddKey string, opts, labels []string, prompt string, pick func(string)) gl.Widget {
	return p.dropdownWith(ddKey, opts, labels, "", prompt, pick)
}

func (p *Page) dropdownWith(ddKey string, opts, labels []string, cur, prompt string, pick func(string)) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		th := p.th
		c := p.btn("dd:" + ddKey)
		for c.Clicked(gtx) {
			if p.dd == ddKey {
				p.dd = ""
				p.ddKit.Close(gtx)
			} else {
				p.dd, p.conflict, p.rec = ddKey, nil, slot{}
				p.ddKit.Open(gtx.Now)
				p.ddAt.scroll = p.list.Position
			}
		}
		label, sel := cur, -1
		if prompt != "" {
			label = prompt
		}
		items := make([]kit.DropdownItem, len(opts))
		for i, o := range opts {
			items[i] = kit.DropdownItem{Btn: p.btn(ddKey + ":" + o), Label: labels[i]}
			if prompt == "" && o == cur {
				label, sel = labels[i], i
			}
		}
		w, h := gtx.Dp(160), gtx.Dp(32)
		d := c.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
			border := th.Border
			if c.Hovered() || p.dd == ddKey {
				border = theme.Mix(th.Border, th.Fg, 0.25)
			}
			if gtx.Focused(c) {
				kit.FocusRing(gtx, th, image.Rect(0, 0, w, h), gtx.Dp(theme.RadiusControl))
			}
			rrect(gtx, border, image.Rect(0, 0, w, h), gtx.Dp(theme.RadiusControl))
			rrect(gtx, th.SurfaceElevated, image.Rect(1, 1, w-1, h-1), gtx.Dp(theme.RadiusControl)-1)
			m := op.Record(gtx.Ops)
			td := p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, label)
			call := m.Stop()
			o := op.Offset(image.Pt(gtx.Dp(10), (h-td.Size.Y)/2)).Push(gtx.Ops)
			call.Add(gtx.Ops)
			o.Pop()
			is := gtx.Dp(14)
			o = op.Offset(image.Pt(w-gtx.Dp(10)-is, (h-is)/2)).Push(gtx.Ops)
			icon(gtx, th.Muted, is, chevronGlyph)
			o.Pop()
			defer clip.Rect{Max: image.Pt(w, h)}.Push(gtx.Ops).Pop()
			pointer.CursorPointer.Add(gtx.Ops)
			return gl.Dimensions{Size: image.Pt(w, h)}
		})
		if at := p.ddAt.scroll; p.dd == ddKey && (p.list.Position.First != at.First || p.list.Position.Offset != at.Offset) {
			p.dd = "" // the page scrolled the trigger away from where the list would open
			p.ddKit.Close(gtx)
		}
		if p.dd == ddKey {
			p.ddKit.Anchor = image.Rect(0, 0, w, h)
			p.ddKit.Bounds = p.ddAt.bounds(gtx, c)
			i, done := p.ddKit.Layout(gtx, th, image.Pt(0, h+gtx.Dp(4)), w, items, sel, p.dropStyle())
			if done {
				p.dd = ""
			}
			if i >= 0 && (prompt != "" || opts[i] != cur) {
				pick(opts[i])
			}
		}
		return d
	}
}

// dropAnchor locates a trigger relative to the page using the last frame.
type dropAnchor struct {
	page    image.Point
	pageTag int
	scroll  gl.Position
}

func (a *dropAnchor) layer(gtx gl.Context) {
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	defer clip.Rect{Max: a.page}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &a.pageTag)
}

func (a *dropAnchor) bounds(gtx gl.Context, trigger event.Tag) image.Rectangle {
	page, pageOK := gtx.Source.Transform(&a.pageTag)
	target, targetOK := gtx.Source.Transform(trigger)
	if !pageOK || !targetOK {
		return image.Rectangle{}
	}
	origin := page.Invert().Transform(target.Transform(f32.Point{})).Round()
	return image.Rectangle{Max: a.page}.Sub(origin)
}

// dropStyle is how settings' dropdown lists draw.
func (p *Page) dropStyle() kit.DropdownStyle {
	th := p.th
	return kit.DropdownStyle{
		Level: kit.Floating, Fill: th.SurfaceElevated, Hover: theme.Mix(th.SurfaceElevated, th.Fg, 0.06),
		Pad: 6, Radius: 4,
		Check: func(gtx gl.Context, size int, col color.NRGBA) gl.Dimensions { return icon(gtx, col, size, checkGlyph) },
	}
}
