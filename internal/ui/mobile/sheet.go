package mobile

import (
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/font"
	"gioui.org/io/event"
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
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const (
	bottomSheetRadius unit.Dp = 28
	sheetPad          unit.Dp = 16
	// dragSlop is gesture.Scroll's, so the sheet and its list decide on the
	// same event which of them a finger moves.
	dragSlop unit.Dp = 3
)

// sheet is a bottom sheet over a screen: a grabber, a title and rows that
// scroll. Its owner keeps whether it is open and passes that to layout,
// which also draws it on its way out.
type sheet struct {
	on    bool
	shown bool        // drawn last frame
	pos   anim.Spring // how far it is open, 0 to 1, and over 1 pulled past its top
	scrim widget.Clickable

	// Last frame's top edge, head and height, in pixels, which touches are
	// read against.
	top, head, h int

	held, drag bool // a finger is on it, and moves it
	grip       bool // the finger moves it wherever the rows are scrolled
	pid        pointer.ID
	from, base float32 // the finger's y and the sheet's offset as the drag began
	trail      []fingerAt
}

// fingerAt is where a finger was at a time.
type fingerAt struct {
	at time.Duration
	y  float32
}

// up reports whether there is a sheet to draw: open, or still leaving.
func (s *sheet) up(on bool) bool { return on || s.shown }

// layout draws the sheet in real dp, with rows in list, and returns whether
// it is open now: a flick or a tap on the dimmed area closes it, and a
// finger that catches it on its way out can open it again.
func (s *sheet) layout(gtx C, th *theme.Theme, on bool, list *layout.List, title layout.Widget, rows []layout.Widget) bool {
	if on != s.on {
		s.on, s.held, s.drag = on, false, false
	}
	n := len(rows) + 1 // the last is the space under them
	s.touch(gtx, list, n)
	if s.scrim.Clicked(gtx) {
		s.on = false
	}
	if !s.held {
		s.pos.Go(gtx.Now, map[bool]float32{true: 1}[s.on], anim.Move)
	}
	open := s.pos.Get(gtx)
	_, moving := s.pos.Eval(gtx.Now)
	if s.shown = s.on || s.held || moving; !s.shown {
		return false
	}

	full := gtx.Constraints.Max
	list.Axis = layout.Vertical
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(full.X, 0), Max: image.Pt(full.X, full.Y*9/10)}
	d := layout.Flex{Axis: layout.Vertical}.Layout(g,
		layout.Rigid(func(gtx C) D {
			d := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					bar := image.Pt(gtx.Dp(36), gtx.Dp(4))
					size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(24))
					defer op.Offset(size.Sub(bar).Div(2)).Push(gtx.Ops).Pop()
					paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceSecondary, th.Fg, 0.25), clip.UniformRRect(image.Rectangle{Max: bar}, bar.Y/2).Op(gtx.Ops))
					return D{Size: size}
				}),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Left: sheetPad, Right: sheetPad, Bottom: 10}.Layout(gtx, title)
				}),
			)
			s.head = d.Size.Y
			return d
		}),
		layout.Rigid(func(gtx C) D {
			return list.Layout(gtx, n, func(gtx C, i int) D {
				if i == len(rows) {
					return D{Size: image.Pt(0, gtx.Dp(sheetPad))}
				}
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return rows[i](gtx)
			})
		}),
	)
	call := m.Stop()
	s.h = d.Size.Y
	s.top = full.Y - int(math.Round(float64(open*float32(s.h))))

	paint.FillShape(gtx.Ops, color.NRGBA{A: uint8(0x99 * min(max(open, 0), 1))}, clip.Rect{Max: full}.Op())
	// why: the touch area stays still while the sheet moves, so positions
	// compare. On its way out only the sheet itself takes touches.
	area := clip.Rect{Max: full}
	if !s.on {
		area.Min.Y = min(s.top, full.Y)
	}
	defer area.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, s)
	if s.on && s.top > 0 {
		g := gtx
		g.Constraints = layout.Exact(image.Pt(full.X, s.top))
		s.scrim.Layout(g, func(gtx C) D {
			semantic.LabelOp("Close").Add(gtx.Ops)
			return D{Size: gtx.Constraints.Max}
		})
	}
	defer op.Offset(image.Pt(0, s.top)).Push(gtx.Ops).Pop()
	r := gtx.Dp(bottomSheetRadius)
	// The fill goes on under the window's edge, which a pull past the top shows.
	rect := image.Rect(0, 0, full.X, max(d.Size.Y, full.Y-s.top))
	paint.FillShape(gtx.Ops, th.BorderStrong, clip.RRect{Rect: rect, NW: r, NE: r}.Op(gtx.Ops))
	in := clip.RRect{Rect: image.Rect(0, 1, rect.Max.X, rect.Max.Y), NW: r, NE: r}
	paint.FillShape(gtx.Ops, th.SurfaceSecondary, in.Op(gtx.Ops))
	defer in.Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return s.on
}

// touch follows a finger. The grabber and title always move the sheet; the
// rows do once they are scrolled to their top and the finger goes down, or
// when they all fit.
func (s *sheet) touch(gtx C, list *layout.List, n int) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: s, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel})
		if !ok {
			return
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		y := float32(math.Round(float64(e.Position.Y)))
		switch e.Kind {
		case pointer.Press:
			if s.held || int(y) < s.top {
				continue
			}
			x, moving := s.pos.Eval(gtx.Now)
			if moving {
				s.pos.Rest(x) // caught midway
			}
			s.held, s.drag, s.pid, s.from = true, false, e.PointerID, y
			s.grip = moving || int(y) < s.top+s.head
			s.trail = s.trail[:0]
		case pointer.Drag:
			if !s.held || e.PointerID != s.pid {
				continue
			}
			if !s.drag {
				d := y - s.from
				if max(d, -d) < float32(gtx.Dp(dragSlop)) {
					continue
				}
				p := list.Position
				atTop := p.First == 0 && p.Offset <= 0
				fits := atTop && p.Count == n && p.OffsetLast >= 0
				if !s.grip && !(atTop && d > 0) && !fits {
					s.held = false // the rows scroll
					continue
				}
				x, _ := s.pos.Eval(gtx.Now)
				s.drag, s.from, s.base = true, y, (1-x)*float32(s.h)
				gtx.Execute(pointer.GrabCmd{Tag: s, ID: e.PointerID})
			}
			s.trail = append(s.trail, fingerAt{e.Time, y})
			off, h := s.base+y-s.from, float32(max(s.h, 1))
			if off < 0 {
				off = anim.Band(off, h)
			}
			s.pos.Rest(1 - off/h)
		case pointer.Release, pointer.Cancel:
			if !s.held || e.Kind == pointer.Release && e.PointerID != s.pid {
				continue
			}
			s.held = false
			if !s.drag {
				continue
			}
			s.drag = false
			var v float32
			if e.Kind == pointer.Release {
				v = fingerSpeed(s.trail, e.Time)
			}
			x, _ := s.pos.Eval(gtx.Now)
			h := float32(max(s.h, 1))
			if s.on = (1-x)*h+anim.Project(v) <= 0.4*h; s.on {
				s.pos.Throw(gtx.Now, 1, -v/h, anim.Move, anim.Thrown)
			} else {
				s.pos.Throw(gtx.Now, 0, -v/h, anim.Move, anim.Firm)
			}
		}
	}
}

// fingerSpeed is the pixels per second of a finger let go at now, from the
// last 80ms: none for one that stopped first.
func fingerSpeed(trail []fingerAt, now time.Duration) float32 {
	for len(trail) > 0 && now-trail[0].at > 80*time.Millisecond {
		trail = trail[1:]
	}
	if len(trail) < 2 {
		return 0
	}
	a, b := trail[0], trail[len(trail)-1]
	if b.at <= a.at {
		return 0
	}
	return (b.y - a.y) / float32((b.at - a.at).Seconds())
}

// sheetTitle is a sheet's title over sub, "" for none.
func sheetTitle(th *theme.Theme, s, sub string) layout.Widget {
	return func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.SemiBold), 20, th.Fg, 1, s) }),
			layout.Rigid(func(gtx C) D {
				if sub == "" {
					return D{}
				}
				return layout.Inset{Top: 3}.Layout(gtx, func(gtx C) D { return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, sub) })
			}),
		)
	}
}

// sheetRow is a row to pick in a sheet, filled while it is the current one:
// its name over a note, then trail at the end, or a check on the current one.
func sheetRow(gtx C, th *theme.Theme, c *widget.Clickable, on bool, name, note string, trail layout.Widget) D {
	return layout.Inset{Left: 8, Right: 8}.Layout(gtx, func(gtx C) D {
		return c.Layout(gtx, func(gtx C) D {
			semantic.SelectedOp(on).Add(gtx.Ops)
			f := th.UIFont
			if on {
				f = weight(f, font.SemiBold)
				trail = func(gtx C) D { return glyph(gtx, icCheck, 20, th.Readable(th.Primary, th.SurfaceElevated)) }
			}
			m := op.Record(gtx.Ops)
			d := layout.Inset{Left: 14, Right: 14, Top: 6, Bottom: 6}.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(36))
				return midFlex(gtx,
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return label(gtx, th, f, 16, th.Fg, 1, name) }),
							layout.Rigid(func(gtx C) D {
								if note == "" {
									return D{}
								}
								return label(gtx, th, th.UIFont, 13, th.Muted, 2, note)
							}),
						)
					}),
					layout.Rigid(func(gtx C) D {
						if trail == nil {
							return D{}
						}
						return layout.Inset{Left: 12}.Layout(gtx, trail)
					}),
				)
			})
			call := m.Stop()
			var fill color.NRGBA
			switch {
			case c.Pressed():
				fill = th.Pressed
			case on:
				fill = th.SurfaceElevated
			}
			if fill.A > 0 {
				paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rectangle{Max: d.Size}, gtx.Dp(14)).Op(gtx.Ops))
			}
			call.Add(gtx.Ops)
			return d
		})
	})
}

// sheetField is a text field in a sheet, 48dp at one line, focused by a tap
// anywhere in it.
func sheetField(gtx C, th *theme.Theme, ed *widget.Editor, fs *widget.Clickable, hint string, f font.Font) D {
	ring := fieldLine
	if gtx.Focused(ed) {
		ring = theme.Mix(th.Bg, th.Primary, 0.6)
	}
	if fs.Clicked(gtx) {
		gtx.Execute(key.FocusCmd{Tag: ed})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	return fs.Layout(gtx, func(gtx C) D {
		return box(gtx, th.Surface, ring, 16, layout.Inset{Left: 14, Right: 14, Top: 13, Bottom: 13}, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, max(gtx.Constraints.Min.Y, gtx.Dp(22)))
			return layout.Stack{}.Layout(gtx,
				layout.Stacked(func(gtx C) D {
					if ed.Len() > 0 {
						return D{}
					}
					return label(gtx, th, f, 16, th.Readable(th.TextQuiet, th.Surface), 1, hint)
				}),
				layout.Stacked(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return ed.Layout(gtx, th.Shaper, f, 16, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.Bg, th.Primary, 0.35)))
				}),
			)
		})
	})
}
