package anim

import (
	"math"
	"testing"
	"time"
)

func TestSpring(t *testing.T) {
	t0 := time.Unix(100, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	var s Spring
	s.Rest(0)
	s.Go(t0, 100, Move)
	if x, _ := s.Eval(at(180)); x < 94 || x > 100 {
		t.Errorf("Move after 180ms = %v, want about 95", x)
	}
	if x, moving := s.Eval(at(600)); x != 100 || moving {
		t.Errorf("Move after 600ms = %v, moving %v", x, moving)
	}

	// Turning around midway keeps the value and its speed.
	x0, v0, _ := s.eval(at(60))
	s.Go(at(60), 0, Move)
	x1, v1, _ := s.eval(at(60))
	if math.Abs(float64(x0-x1)) > 0.01 || math.Abs(float64(v0-v1)) > 1 {
		t.Errorf("turning around jumped from %v at %v to %v at %v", x0, v0, x1, v1)
	}
	if x, _ := s.Eval(at(70)); x <= x0 {
		t.Errorf("after turning around the value is %v, want past %v first", x, x0)
	}

	// The analytic speed is the slope of the value, thrown or firm.
	for _, damp := range []float32{Firm, Thrown} {
		s.Rest(0)
		s.Throw(t0, 100, 900, Move, damp)
		a, v, _ := s.eval(at(50))
		b, _, _ := s.eval(at(51))
		if math.Abs(float64((b-a)*1000-v)) > 40 {
			t.Errorf("damping %v: speed %v, slope %v", damp, v, (b-a)*1000)
		}
	}

	SetReduced(true)
	defer SetReduced(false)
	s.Rest(0)
	s.Go(t0, 100, Move)
	if x, moving := s.Eval(t0); x != 100 || moving {
		t.Errorf("under reduce_motion = %v, moving %v", x, moving)
	}
}
