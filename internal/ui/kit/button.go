// Package kit holds the drawing pieces every surface shares: the button,
// popover placement and elevation, the tooltip and the scrollbar.
package kit

import (
	"image"
	"image/color"
	"sync"
	"time"

	"gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Kind is a button's emphasis.
type Kind uint8

const (
	Primary   Kind = iota // the action a dialog is for
	Secondary             // a bordered neutral button
	Ghost                 // muted text that fills on hover
	Danger                // a destructive action

	off Kind = 1 << 7
)

// Disabled is k drawn at half opacity, taking no clicks.
func (k Kind) Disabled() Kind { return k | off }

// When is k, disabled unless on.
func (k Kind) When(on bool) Kind {
	if on {
		return k
	}
	return k.Disabled()
}

// Size is a button's height.
type Size uint8

const (
	Small  Size = iota // 24dp, 12px text
	Medium             // 28dp, 13px text
	Large              // 32dp, 13px text
)

func (s Size) metrics(th *theme.Theme) (h, pad unit.Dp, ts unit.Sp) {
	switch s {
	case Small:
		return 24, 10, th.Sp(theme.Small)
	case Large:
		return 32, 14, th.Sp(theme.Body)
	}
	return 28, 10, th.Sp(theme.Body)
}

// look is how a button draws in its state this frame.
type look struct {
	fill, ring, fg color.NRGBA
	dy             int  // the label's press offset
	focus          bool // draw the focus ring
	live           bool // takes input
}

func lookOf(gtx layout.Context, th *theme.Theme, c *widget.Clickable, k Kind) look {
	l := look{live: k&off == 0}
	hovered, pressed := l.live && c.Hovered(), l.live && c.Pressed()
	l.focus = l.live && gtx.Focused(c)
	if pressed {
		l.dy = gtx.Dp(1)
	}
	tint := func(c color.NRGBA) color.NRGBA {
		switch {
		case pressed:
			return theme.Mix(c, th.Fg, 0.16)
		case hovered:
			return theme.Mix(c, th.Fg, 0.08)
		}
		return c
	}
	switch k &^ off {
	case Primary:
		l.fill, l.fg = tint(th.Primary), th.OnPrimary
		l.ring = l.fill
	case Danger:
		l.fill, l.fg = tint(th.Red), th.OnDanger
		l.ring = l.fill
	case Ghost:
		l.fg = th.Muted
		switch {
		case pressed:
			l.fill, l.ring, l.fg = th.Pressed, th.Pressed, th.Fg
		case hovered:
			l.fill, l.ring, l.fg = th.Hover, th.Hover, th.Fg
		}
	default:
		l.fill, l.fg = th.SurfaceSecondary, th.Fg
		switch {
		case pressed:
			l.fill = th.Pressed
		case hovered:
			l.fill = th.Hover
		}
		l.ring = theme.Mix(l.fill, th.Fg, 0.08)
	}
	return l
}

// fades holds each live button's eased colors, keyed by its clickable,
// because Button's signature has nowhere else to keep them.
var fades = struct {
	sync.Mutex
	m map[*widget.Clickable]*fade
}{m: map[*widget.Clickable]*fade{}}

type fade struct {
	fill, ring, fg anim.Color
	tip            Tooltip // IconButtonTip's
	seen           time.Time
}

// eased is l with its colors easing over anim.Hover from where c's last
// frame left them, so hover and press fills fade instead of jumping.
func eased(gtx layout.Context, c *widget.Clickable, l look) look {
	fades.Lock()
	defer fades.Unlock()
	f := fadeOf(gtx, c)
	l.fill = f.fill.Get(gtx, l.fill, anim.Hover)
	l.ring = f.ring.Get(gtx, l.ring, anim.Hover)
	l.fg = f.fg.Get(gtx, l.fg, anim.Hover)
	return l
}

// fadeOf is c's entry in fades, made on first use; call it holding fades.
func fadeOf(gtx layout.Context, c *widget.Clickable) *fade {
	f := fades.m[c]
	if f == nil {
		if len(fades.m) >= 256 { // drop buttons not drawn for a second
			for k, v := range fades.m {
				if gtx.Now.Sub(v.seen) > time.Second {
					delete(fades.m, k)
				}
			}
		}
		f = new(fade)
		fades.m[c] = f
	}
	f.seen = gtx.Now
	return f
}

// describe gives the current clip area a button's role, label and enabled
// state for screen readers.
func describe(gtx layout.Context, label string, live bool) {
	semantic.Button.Add(gtx.Ops)
	if label != "" {
		semantic.LabelOp(label).Add(gtx.Ops)
	}
	semantic.EnabledOp(live).Add(gtx.Ops)
}

// Button draws a button labeled label in c and returns its size. A
// pressed one moves its label down 1dp, a disabled one draws at half
// opacity and takes no input, and a focused one has a ring 2dp outside.
func Button(gtx layout.Context, th *theme.Theme, c *widget.Clickable, k Kind, s Size, label string) layout.Dimensions {
	return ButtonHint(gtx, th, c, k, s, label, "")
}

// ButtonHint is Button with hint, such as the key that does the same,
// after the label in a quieter color.
func ButtonHint(gtx layout.Context, th *theme.Theme, c *widget.Clickable, k Kind, s Size, label, hint string) layout.Dimensions {
	return button(gtx, th, c, k, s, label, hint, false)
}

// WideButton is Button as wide as the width given, its label centred: a
// phone screen's main action.
func WideButton(gtx layout.Context, th *theme.Theme, c *widget.Clickable, k Kind, s Size, label string) layout.Dimensions {
	return button(gtx, th, c, k, s, label, "", true)
}

func button(gtx layout.Context, th *theme.Theme, c *widget.Clickable, k Kind, s Size, label, hint string, wide bool) layout.Dimensions {
	h, pad, ts := s.metrics(th)
	gtx.Constraints.Min = image.Point{}
	l := lookOf(gtx, th, c, k)
	if l.live {
		l = eased(gtx, c, l)
	}
	m := op.Record(gtx.Ops)
	f := th.UIFont
	f.Weight = font.Medium
	td := widget.Label{MaxLines: 1, WrapPolicy: text.WrapGraphemes}.Layout(gtx, th.Shaper, f, ts, label, colorOp(gtx, l.fg))
	if hint != "" {
		x, under := td.Size.X+gtx.Dp(theme.SpaceS), l.fill
		if under.A == 0 { // a ghost button at rest
			under = th.Surface
		}
		o := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		hd := widget.Label{MaxLines: 1}.Layout(gtx, th.Shaper, th.UIFont, ts, hint, colorOp(gtx, theme.Mix(under, l.fg, 0.55)))
		o.Pop()
		td.Size.X = x + hd.Size.X
	}
	call := m.Stop()
	size := image.Pt(min(td.Size.X+2*gtx.Dp(pad), gtx.Constraints.Max.X), gtx.Dp(h))
	if wide {
		size.X = gtx.Constraints.Max.X
	}
	draw := func(gtx layout.Context) layout.Dimensions {
		describe(gtx, label, l.live)
		r := gtx.Dp(theme.RadiusControl)
		rect := image.Rectangle{Max: size}
		if l.focus {
			FocusRing(gtx, th, rect, r)
		}
		if l.ring.A > 0 {
			paint.FillShape(gtx.Ops, l.ring, clip.UniformRRect(rect, r).Op(gtx.Ops))
			paint.FillShape(gtx.Ops, l.fill, clip.UniformRRect(rect.Inset(1), r-1).Op(gtx.Ops))
		}
		o := op.Offset(size.Sub(td.Size).Div(2).Add(image.Pt(0, l.dy))).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return layout.Dimensions{Size: size}
	}
	if !l.live {
		defer paint.PushOpacity(gtx.Ops, 0.5).Pop()
		defer clip.Rect{Max: size}.Push(gtx.Ops).Pop() // the area describe labels
		return draw(gtx)
	}
	return Clickable(gtx, c, draw)
}

// Row draws buttons right-aligned in the width, gap apart, the first one
// rightmost, and returns the row's size.
func Row(gtx layout.Context, gap unit.Dp, buttons ...layout.Widget) layout.Dimensions {
	x, h := gtx.Constraints.Max.X, 0
	for i, b := range buttons {
		if i > 0 {
			x -= gtx.Dp(gap)
		}
		m := op.Record(gtx.Ops)
		d := b(gtx)
		call := m.Stop()
		x -= d.Size.X
		o := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		h = max(h, d.Size.Y)
	}
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h)}
}

// FocusRing outlines rect, with corner radius r, for keyboard focus: a
// 2dp ring 2dp outside it.
func FocusRing(gtx layout.Context, th *theme.Theme, rect image.Rectangle, r int) {
	g := gtx.Dp(2)
	path := clip.UniformRRect(rect.Inset(-g-g/2), r+g+g/2).Path(gtx.Ops)
	paint.FillShape(gtx.Ops, theme.Mix(th.Primary, th.Bg, 0.3), clip.Stroke{Path: path, Width: float32(g)}.Op())
}

func colorOp(gtx layout.Context, c color.NRGBA) op.CallOp {
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	return m.Stop()
}
