package anim

import (
	"math"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
)

// The phone app's two speeds, as spring responses in seconds. They are
// Material 3's standard spatial springs, stiffness 1400 and 700: a move at
// Quick is 95% there after about 130ms, one at Move after about 180ms.
// Nothing in the phone app is slower.
const (
	Quick float32 = 0.17 // small things: a tab pill, a chevron, a count
	Move  float32 = 0.24 // screens, sheets, cards, bubbles
)

// The damping ratios. Only what a finger threw may overshoot.
const (
	Firm   float32 = 1    // no overshoot
	Thrown float32 = 0.85 // a card let go: a slight overshoot
)

// Spring is a value on a spring. A new target takes over from where the
// value is and how fast it moves, so a move can turn around midway.
type Spring struct {
	x, v     float32 // the value and its speed per second at start
	to       float32
	resp     float32
	damp     float32
	start    time.Time // zero while at rest
}

// Rest puts the value at x, still. A drag calls it for every move.
func (s *Spring) Rest(x float32) { *s = Spring{x: x, to: x} }

// Go sends the value to to at a response of resp seconds, keeping its
// speed. The target it already has changes nothing.
func (s *Spring) Go(now time.Time, to, resp float32) {
	if to == s.to {
		return
	}
	_, v, _ := s.eval(now)
	s.Throw(now, to, v, resp, Firm)
}

// Throw sends the value to to starting at v units per second, such as a
// finger's speed as it lets go.
func (s *Spring) Throw(now time.Time, to, v, resp, damp float32) {
	if Reduced() {
		s.Rest(to)
		return
	}
	x, _, _ := s.eval(now)
	*s = Spring{x: x, v: v, to: to, resp: resp, damp: damp, start: now}
}

// To is where the value goes.
func (s *Spring) To() float32 { return s.to }

// Eval is the value at now and whether it still moves.
func (s *Spring) Eval(now time.Time) (float32, bool) {
	x, _, moving := s.eval(now)
	return x, moving
}

// Get is the value at gtx.Now, asking for the next frame while it moves.
func (s *Spring) Get(gtx layout.Context) float32 {
	x, moving := s.Eval(gtx.Now)
	if moving {
		gtx.Execute(op.InvalidateCmd{})
	}
	return x
}

func (s *Spring) eval(now time.Time) (x, v float32, moving bool) {
	if s.start.IsZero() {
		return s.x, 0, false
	}
	w := 2 * math.Pi / float64(s.resp)
	z := float64(s.damp)
	t := max(now.Sub(s.start).Seconds(), 0)
	if z*w*t > 10 || Reduced() { // within 0.05% of the way
		return s.to, 0, false
	}
	d, v0 := float64(s.x-s.to), float64(s.v)
	e := math.Exp(-z * w * t)
	if z >= 1 {
		b := v0 + w*d
		return s.to + float32((d+b*t)*e), float32((v0 - w*b*t) * e), true
	}
	wd := w * math.Sqrt(1-z*z)
	b := (v0 + z*w*d) / wd
	sin, cos := math.Sincos(wd * t)
	p := d*cos + b*sin
	return s.to + float32(p*e), float32((wd*(b*cos-d*sin) - z*w*p) * e), true
}

// Project is how far a value let go at v units per second glides, for
// picking the end a throw is closest to.
func Project(v float32) float32 { return v / 1000 * 0.995 / (1 - 0.995) }

// Band is how far something follows a finger that has gone over units past
// its end, in a view of size units: less and less.
func Band(over, size float32) float32 {
	if size <= 0 {
		return 0
	}
	a := float32(math.Abs(float64(over)))
	return over * size * 0.55 / (size + 0.55*a)
}
