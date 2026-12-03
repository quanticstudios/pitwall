package settings

import (
	"image"
	"image/color"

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
			p.ddAt.trigger(gtx, ddKey)
			return gl.Dimensions{Size: image.Pt(w, h)}
		})
		if at := p.ddAt.scroll; p.dd == ddKey && (p.list.Position.First != at.First || p.list.Position.Offset != at.Offset) {
			p.dd = "" // the page scrolled the trigger away from where the list would open
			p.ddKit.Close(gtx)
		}
		if p.dd == ddKey {
			// The list stays on the page once the pointer has shown where
			// the trigger is; opened from the keyboard first, it opens below.
			p.ddKit.Anchor, p.ddKit.Bounds = image.Rect(0, 0, w, h), image.Rectangle{}
			if p.ddAt.key == ddKey && p.ddAt.page != (image.Point{}) {
				p.ddKit.Bounds = image.Rectangle{Max: p.ddAt.page}.Sub(p.ddAt.origin)
			}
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

// dropAnchor finds a dropdown trigger's place on the page, which Gio does
// not tell a widget: the pointer moving over the trigger reaches both a
// pass-through handler over the page and one over the trigger, each in
// its own coordinates. They take moves, not presses, so they are no
// click targets.
type dropAnchor struct {
	page    image.Point // the page's size
	pageTag int
	tags    map[string]*int // a tag per trigger
	at      image.Point     // the pointer, in page coordinates
	key     string          // the trigger origin is for
	origin  image.Point     // its top-left on the page
	scroll  gl.Position     // the page's scroll when the list opened
}

// track reads where the pointer is on the page; call it before the
// page's content.
func (a *dropAnchor) track(gtx gl.Context) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &a.pageTag, Kinds: pointer.Move})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			a.at = e.Position.Round()
		}
	}
}

// layer puts the page's pass-through handler over its content.
func (a *dropAnchor) layer(gtx gl.Context) {
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	defer clip.Rect{Max: a.page}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &a.pageTag)
}

// trigger notes the origin of trigger ddKey from the pointer moving over
// it; call it inside the trigger's clip.
func (a *dropAnchor) trigger(gtx gl.Context, ddKey string) {
	if a.tags == nil {
		a.tags = map[string]*int{}
	}
	tag := a.tags[ddKey]
	if tag == nil {
		tag = new(int)
		a.tags[ddKey] = tag
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Move})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			a.key, a.origin = ddKey, a.at.Sub(e.Position.Round())
		}
	}
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, tag)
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
