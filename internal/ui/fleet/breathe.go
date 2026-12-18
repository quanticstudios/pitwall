package fleet

import (
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

// The working marker stays still; a ring around it breathes. Every marker
// in both views reads one clock, so they share a phase, and the window
// wakes BreathTick apart only while a frame drew one in view.
const (
	BreathTick   = 40 * time.Millisecond // 25 fps while a ring breathes in view; divides breathPeriod
	breathPeriod = 2400 * time.Millisecond
	// BreathStill is the ring's alpha under reduce_motion.
	BreathStill = 0.35
)

// BreathAlpha is the working ring's alpha at now: 0.12 + 0.43 × (0.5 −
// 0.5 cos(2πt / 2.4 s)), t rounded down to BreathTick, or BreathStill
// under reduce_motion.
func BreathAlpha(now time.Time) float32 {
	if anim.Reduced() {
		return BreathStill
	}
	t := now.UnixMilli() / BreathTick.Milliseconds() * BreathTick.Milliseconds()
	phase := float64(t%breathPeriod.Milliseconds()) / float64(breathPeriod.Milliseconds())
	return float32(0.12 + 0.43*(0.5-0.5*math.Cos(2*math.Pi*phase)))
}

// Breathe asks for the next breath frame when drew is set: the frame drew
// a working marker inside the visible area. It asks for nothing when drew
// is false or under reduce_motion, so a view that shows no marker costs no
// frames.
func Breathe(gtx layout.Context, drew bool) {
	if drew && !anim.Reduced() {
		gtx.Execute(op.InvalidateCmd{At: nextBreath(gtx.Now)})
	}
}

// nextBreath is the next BreathTick boundary after now.
func nextBreath(now time.Time) time.Time {
	return now.Truncate(BreathTick).Add(BreathTick)
}

// breathRing strokes the breathing ring, r dp around c, in col at the
// alpha BreathAlpha gives for now. Its inside stays clear, so the line
// shows through.
func (p pen) breathRing(c graph.Point, r float32, col color.NRGBA, now time.Time) {
	col.A = uint8(float32(col.A) * BreathAlpha(now))
	q, rr := p.pt(c), p.dp(r)
	e := clip.Ellipse{Min: image.Pt(int(q.X-rr), int(q.Y-rr)), Max: image.Pt(int(math.Ceil(float64(q.X+rr))), int(math.Ceil(float64(q.Y+rr))))}
	paint.FillShape(p.gtx.Ops, col, clip.Stroke{Path: e.Path(p.gtx.Ops), Width: p.dp(2)}.Op())
}
