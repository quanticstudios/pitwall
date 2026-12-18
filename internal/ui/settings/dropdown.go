package settings

import (
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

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
		w, h := gtx.Dp(160), p.ctl(gtx, 32)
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
			p.ddKit.Search, p.ddKit.Placeholder, p.ddKit.Empty, p.ddKit.MaxHeight = nil, "", "", 0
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

// dropdownSpec configures richDropdown: optional icons, subtitles, groups,
// disabled items and search over the shared kit.Dropdown.
type dropdownSpec struct {
	triggerW, popW unit.Dp // 0 triggerW fits trigger content; 0 popW matches trigger width
	alignRight     bool
	search         bool
	placeholder    string
	empty          string
	maxHeight      unit.Dp
	trigger        func(gtx gl.Context, maxW int) gl.Dimensions
	open           func(q string) (items []kit.DropdownItem, sel int, pick func(int))
}

func (p *Page) richDropdown(ddKey string, spec dropdownSpec) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		th := p.th
		c := p.btn("dd:" + ddKey)
		for c.Clicked(gtx) {
			if p.dd == ddKey {
				p.dd = ""
				p.ddKit.Close(gtx)
			} else {
				p.dd, p.conflict, p.rec = ddKey, nil, slot{}
				if spec.search {
					p.ddFilter.SetText("")
				}
				p.ddKit.Open(gtx.Now)
				p.ddAt.scroll = p.list.Position
			}
		}
		h := p.ctl(gtx, 32)
		padL, padR, is, gap := gtx.Dp(10), gtx.Dp(10), gtx.Dp(14), gtx.Dp(8)
		var w int
		if spec.triggerW > 0 {
			w = min(gtx.Dp(spec.triggerW), gtx.Constraints.Max.X)
		}
		contentMax := max(0, gtx.Constraints.Max.X-padL-padR-is-gap)
		if w > 0 {
			contentMax = max(0, w-padL-padR-is-gap)
		}
		m := op.Record(gtx.Ops)
		tg := gtx
		tg.Constraints = gl.Constraints{Max: image.Pt(contentMax, h)}
		td := spec.trigger(tg, contentMax)
		call := m.Stop()
		if w == 0 {
			w = min(gtx.Constraints.Max.X, padL+td.Size.X+gap+is+padR)
		}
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
			o := op.Offset(image.Pt(padL, (h-td.Size.Y)/2)).Push(gtx.Ops)
			call.Add(gtx.Ops)
			o.Pop()
			o = op.Offset(image.Pt(w-padR-is, (h-is)/2)).Push(gtx.Ops)
			icon(gtx, th.Muted, is, chevronGlyph)
			o.Pop()
			defer clip.Rect{Max: image.Pt(w, h)}.Push(gtx.Ops).Pop()
			pointer.CursorPointer.Add(gtx.Ops)
			return gl.Dimensions{Size: image.Pt(w, h)}
		})
		if at := p.ddAt.scroll; p.dd == ddKey && (p.list.Position.First != at.First || p.list.Position.Offset != at.Offset) {
			p.dd = ""
			p.ddKit.Close(gtx)
		}
		if p.dd == ddKey {
			q := ""
			if spec.search {
				p.ddKit.Search = &p.ddFilter
				p.ddKit.Placeholder = spec.placeholder
				p.ddKit.Empty = spec.empty
				q = strings.TrimSpace(p.ddKit.UpdateSearch(gtx))
			} else {
				p.ddKit.Search, p.ddKit.Placeholder, p.ddKit.Empty = nil, "", ""
			}
			p.ddKit.MaxHeight = spec.maxHeight
			items, sel, pick := spec.open(q)
			if p.ddInvalidate { // open is still loading its items
				p.ddInvalidate = false
				gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(150 * time.Millisecond)})
			}
			popW := w
			if spec.popW > 0 {
				popW = gtx.Dp(spec.popW)
			}
			at := image.Pt(0, h+gtx.Dp(4))
			if spec.alignRight && popW > w {
				at.X = w - popW
			}
			p.ddKit.Anchor = image.Rect(0, 0, w, h)
			p.ddKit.Bounds = p.ddAt.bounds(gtx, c)
			i, done := p.ddKit.Layout(gtx, th, at, popW, items, sel, p.dropStyle())
			if done {
				p.dd = ""
			}
			if i >= 0 && pick != nil {
				pick(i)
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
