package mobile

import (
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Moves run on anim.Spring at anim.Quick or anim.Move, and fades take
// fadeFor. Nothing waits for a move to end before it takes a tap.
const (
	fadeFor  = 120 * time.Millisecond
	pressIn  = 90 * time.Millisecond
	pressOut = 120 * time.Millisecond
)

// fieldLine outlines a text field: 3.4:1 on SurfaceSecondary, over the 3:1
// a control's edge needs.
var fieldLine = color.NRGBA{R: 0x6b, G: 0x72, B: 0x80, A: 0xff}

// tick is a light vibration under the finger. The Android build sets it.
var tick = func() {}

// press draws w, the face of c, a little smaller while a finger holds it.
// It goes inside c.Layout, so the tap area keeps its size.
func press(gtx C, c *widget.Clickable, w layout.Widget) D {
	k := pressDepth(gtx, c)
	if k == 0 {
		return w(gtx)
	}
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	s := 1 - 0.03*k
	mid := layout.FPt(d.Size).Mul(0.5)
	defer op.Affine(f32.Affine2D{}.Scale(mid, f32.Pt(s, s))).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return d
}

// pressDepth is how far c is pressed in, from 0 to 1.
func pressDepth(gtx C, c *widget.Clickable) float32 {
	h := c.History()
	if len(h) == 0 || anim.Reduced() {
		return 0
	}
	p := h[len(h)-1]
	in, _ := anim.Progress(p.Start, gtx.Now, pressIn)
	if p.End.IsZero() {
		if in < 1 {
			gtx.Execute(op.InvalidateCmd{})
		}
		return in
	}
	in, _ = anim.Progress(p.Start, p.End, pressIn)
	return in * (1 - anim.At(gtx, p.End, pressOut))
}

// ringSize is stateRing's side. A 28dp icon leaves the ring a 5dp gap.
const ringSize unit.Dp = 40

// ringShape is the ring of an agent that waits on you: its color, its dashes,
// 0 for no ring, and how much of each is drawn.
func ringShape(th *theme.Theme, t remote.Tab, online bool) (col color.NRGBA, dashes int, fill float32) {
	if online {
		switch groupOf(t) {
		case needsYou:
			return th.Yellow, 9, 0.62
		case blocked:
			return th.Red, 17, 0.45
		}
	}
	return color.NRGBA{}, 0, 0
}

// stateRing draws w, a row's icon, in the middle of 40dp, in a ring if t waits
// on you. The other states are words alone, so the ring stands out.
func stateRing(gtx C, th *theme.Theme, t remote.Tab, online bool, w layout.Widget) D {
	size := gtx.Dp(ringSize)
	if col, dashes, fill := ringShape(th, t, online); dashes > 0 {
		mid := f32.Pt(float32(size)/2, float32(size)/2)
		line := 1.5 * gtx.Metric.PxPerDp
		r := mid.X - line/2
		at := func(a float64) f32.Point {
			sin, cos := math.Sincos(a)
			return mid.Add(f32.Pt(r*float32(cos), r*float32(sin)))
		}
		var p clip.Path
		p.Begin(gtx.Ops)
		step := 2 * math.Pi / float64(dashes)
		for i := range dashes {
			p.MoveTo(at(float64(i)*step - math.Pi/2))
			p.ArcTo(mid, mid, float32(step)*fill)
		}
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: line}.Op())
	}

	gtx.Constraints = layout.Constraints{Max: image.Pt(size, size)}
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	defer op.Offset(image.Pt(size, size).Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: image.Pt(size, size)}
}

const (
	pulseEvery = 2 * time.Second // one fade down and back
	pulseFor   = 10 * pulseEvery // why: a list left open must not redraw for as long as an agent works
)

// smooth asks for the next frame of something that turns or pulses for long.
// why: 10ms makes every frame of a 60Hz screen, where 1/60s would miss every
// other one, and holds a 120Hz screen to 60.
func smooth(gtx C) { gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(10 * time.Millisecond)}) }

// workingDot is the desktop sidebar's 6dp dot, fading to half and back for
// pulseFor from the time from.
func workingDot(gtx C, col color.NRGBA, from time.Time) D {
	if at := gtx.Now.Sub(from); at >= 0 && at < pulseFor && !anim.Reduced() {
		smooth(gtx)
		col.A = uint8(float64(col.A) * (0.75 + 0.25*math.Cos(2*math.Pi*at.Seconds()/pulseEvery.Seconds())))
	}
	size := image.Pt(gtx.Dp(6), gtx.Dp(6))
	paint.FillShape(gtx.Ops, col, clip.Ellipse{Max: size}.Op(gtx.Ops))
	return D{Size: size}
}

// fold is a part of a screen opening, 1, or shutting, 0.
type fold struct {
	s     anim.Spring
	drawn bool
	from  int // the height it opens from: 0, or what showed before Show all
	h     int // the height it last showed
}

// at is how far f is open this frame, sending it to open, and whether it
// moves. The first frame takes it as it is.
func (f *fold) at(gtx C, open bool) (float32, bool) {
	to := float32(0)
	if open {
		to = 1
	}
	if !f.drawn {
		f.drawn = true
		f.s.Rest(to)
	}
	x, moving := f.s.Eval(gtx.Now)
	if f.s.To() != to {
		f.from = 0
		f.s.Go(gtx.Now, to, anim.Move)
		moving = true
	}
	if moving {
		gtx.Execute(op.InvalidateCmd{})
	}
	return x, moving
}

// part draws w open by x, cut at its lower edge.
func (f *fold) part(gtx C, x float32, w layout.Widget) D {
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	d.Size.Y = max(f.from+int(float32(d.Size.Y-f.from)*x+0.5), 1) // why: a list skips first rows of no height, which then grow above its top
	f.h = d.Size.Y
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return d
}

// show draws w as far as f is open, sending it to open. What shuts takes no taps.
func (f *fold) show(gtx C, open bool, w layout.Widget) D {
	x, moving := f.at(gtx, open)
	if !open {
		gtx = gtx.Disabled()
	}
	switch {
	case moving:
		return f.part(gtx, x, w)
	case open:
		return w(gtx)
	}
	return D{}
}

// rows is a list's rows under one that folds them, open by x: all, none, or
// while they move one row, which leaves out what a view high does not show.
func (f *fold) rows(x float32, moving bool, view int, rows []layout.Widget) []layout.Widget {
	switch {
	case moving:
		return []layout.Widget{func(gtx C) D {
			return f.part(gtx, x, func(gtx C) D {
				y := 0
				for _, w := range rows {
					if y >= view {
						break
					}
					off := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
					y += w(gtx).Size.Y
					off.Pop()
				}
				return D{Size: image.Pt(gtx.Constraints.Max.X, y)}
			})
		}}
	case x > 0:
		return rows
	}
	return nil
}

// chevron is a fold's mark: it points right when shut and down at x 1.
func chevron(gtx C, x float32, size unit.Dp, col color.NRGBA) D {
	s := gtx.Dp(size)
	mid := f32.Pt(float32(s)/2, float32(s)/2)
	defer op.Affine(f32.AffineId().Rotate(mid, x*math.Pi/2)).Push(gtx.Ops).Pop()
	return sidebar.Icon(gtx, icRight, s, col)
}

// menuPop is how far a menu is in, sending it to open.
func menuPop(gtx C, s *anim.Spring, open bool) float32 {
	to := float32(0)
	if open {
		to = 1
	}
	s.Go(gtx.Now, to, anim.Quick)
	return min(max(s.Get(gtx), 0), 1)
}

// drawScrim is the shade under a menu x of the way in, which c taps away.
func drawScrim(gtx C, th *theme.Theme, c *widget.Clickable, x float32) {
	col, size := th.Scrim, gtx.Constraints.Max
	col.A = uint8(float32(col.A) * x)
	c.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, col, clip.Rect{Max: size}.Op())
		return D{Size: size}
	})
}

// popIn draws what follows, a menu's panel, x of the way out of its top
// right corner, until the func it returns.
func popIn(gtx C, x float32, size image.Point) func() {
	if x >= 1 {
		return func() {}
	}
	s := 0.94 + 0.06*x
	t := op.Affine(f32.AffineId().Scale(f32.Pt(float32(size.X), 0), f32.Pt(s, s))).Push(gtx.Ops)
	o := paint.PushOpacity(gtx.Ops, max(x, 0))
	return func() { o.Pop(); t.Pop() }
}

// fingerAt is where a finger was along its drag at a time.
type fingerAt struct {
	at time.Duration
	p  float32
}

// fingerSpeed is the pixels per second of a finger let go at now, from the
// last 80ms of its trail: none for one that stopped first.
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
	return (b.p - a.p) / float32((b.at - a.at).Seconds())
}
