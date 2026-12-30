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

	"github.com/quanticstudios/pitwall/internal/model"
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

// ringSize is stateRing's side. A 28dp icon leaves the ring a 4dp gap.
const ringSize unit.Dp = 40

// ringSpins is how many turns, of a second each, a working ring makes.
const ringSpins = 20

// ringShape is how stateRing tells t's state: the ring's color, its dashes
// (0 for a full ring), how much of each dash is drawn, and whether it turns.
func ringShape(th *theme.Theme, t remote.Tab, online bool) (col color.NRGBA, dashes int, fill float32, turns bool) {
	faint := theme.Mix(th.Surface, th.Fg, 0.16)
	if !online {
		return faint, 0, 1, false
	}
	switch groupOf(t) {
	case needsYou:
		return th.Yellow, 9, 0.62, false
	case blocked:
		return th.Red, 17, 0.45, false
	case working:
		return th.Blue, 1, 0.58, true
	}
	if t.Exited || t.State == "" || t.State == string(model.StateParked) {
		return faint, 0, 1, false
	}
	return sidebar.StateColor(th, model.AgentState(t.State)), 0, 1, false
}

// stateRing draws w, a row's icon, in the middle of a 40dp ring that shows
// t's state by shape as well as color. Only a working agent's ring turns, for
// ringSpins turns from the time spin: a list left open must not redraw for as
// long as an agent works.
func stateRing(gtx C, th *theme.Theme, t remote.Tab, online bool, spin time.Time, w layout.Widget) D {
	size := gtx.Dp(ringSize)
	col, dashes, fill, turns := ringShape(th, t, online)
	line := 2.2 * gtx.Metric.PxPerDp
	mid := f32.Pt(float32(size)/2, float32(size)/2)
	r := mid.X - 1.8*gtx.Metric.PxPerDp
	at := func(a float64) f32.Point {
		sin, cos := math.Sincos(a)
		return mid.Add(f32.Pt(r*float32(cos), r*float32(sin)))
	}
	var turn float64
	if at := gtx.Now.Sub(spin).Seconds(); turns && at >= 0 && at < ringSpins && !anim.Reduced() {
		turn = at * 2 * math.Pi
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
	}
	var p clip.Path
	p.Begin(gtx.Ops)
	step := 2 * math.Pi / float64(max(dashes, 1))
	for i := range max(dashes, 1) {
		a := turn - math.Pi/2 + float64(i)*step
		p.MoveTo(at(a))
		p.ArcTo(mid, mid, float32(step)*fill)
	}
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: line}.Op())

	gtx.Constraints = layout.Constraints{Max: image.Pt(size, size)}
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	defer op.Offset(image.Pt(size, size).Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: image.Pt(size, size)}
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
