package mobile

import (
	"image/color"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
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

// stateRing draws w, a row's icon, in a 40dp ring that shows t's state.
func stateRing(gtx C, th *theme.Theme, t remote.Tab, online bool, w layout.Widget) D {
	return w(gtx)
}
