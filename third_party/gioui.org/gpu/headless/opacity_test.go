package headless

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// pitwall: rows each under an opacity, as the sidebar draws them, at rest
// (1) and fading (0.5, all inside one fading group).
func BenchmarkOpacity(b *testing.B) {
	for _, tc := range []struct {
		name  string
		alpha float32
	}{{"idle", 1}, {"fading", 0.5}} {
		b.Run(tc.name, func(b *testing.B) {
			w, err := NewWindow(400, 800)
			if err != nil {
				b.Skip(err)
			}
			defer w.Release()
			var ops op.Ops
			img := image.NewRGBA(image.Rect(0, 0, 1, 1))
			draw := func() {
				ops.Reset()
				group := paint.PushOpacity(&ops, tc.alpha)
				for y := 0; y < 800; y += 8 {
					fo := paint.PushOpacity(&ops, tc.alpha)
					paint.FillShape(&ops, color.NRGBA{R: uint8(y), G: 0x80, A: 0xff}, clip.Rect(image.Rect(10, y, 390, y+6)).Op())
					fo.Pop()
				}
				group.Pop()
				if err := w.Frame(&ops); err != nil {
					b.Fatal(err)
				}
				if err := w.Screenshot(img); err != nil {
					b.Fatal(err)
				}
			}
			draw()
			for b.Loop() {
				draw()
			}
		})
	}
}

// pitwall: an opacity of 1 draws as no opacity at all, alone or between
// two fading ones, and a full-window fill under it still clears.
func TestOpacityPixels(t *testing.T) {
	w, err := NewWindow(64, 64)
	if err != nil {
		t.Skip(err)
	}
	defer w.Release()
	red := color.NRGBA{R: 0xff, A: 0xff}
	shot := func(f func(o *op.Ops)) color.RGBA {
		var o op.Ops
		paint.Fill(&o, color.NRGBA{B: 0xff, A: 0xff})
		f(&o)
		if err := w.Frame(&o); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 64, 64))
		if err := w.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img.RGBAAt(32, 32)
	}
	square := func(o *op.Ops) {
		paint.FillShape(o, red, clip.Rect(image.Rect(16, 16, 48, 48)).Op())
	}
	under := func(alphas ...float32) func(o *op.Ops) {
		return func(o *op.Ops) {
			var pops []paint.OpacityStack
			for _, a := range alphas {
				pops = append(pops, paint.PushOpacity(o, a))
			}
			square(o)
			for i := len(pops) - 1; i >= 0; i-- {
				pops[i].Pop()
			}
		}
	}
	if got, want := shot(under(1)), shot(square); got != want {
		t.Errorf("opacity 1: %v, want %v", got, want)
	}
	if got, want := shot(under(0.5, 1, 0.5)), shot(under(0.5, 0.5)); got != want {
		t.Errorf("0.5, 1, 0.5: %v, want %v as 0.5, 0.5", got, want)
	}
	// Sibling layers inside one fading group, then a whole-window fill
	// under opacity 1 that covers them all.
	if got, want := shot(func(o *op.Ops) {
		g := paint.PushOpacity(o, 0.5)
		under(0.5)(o)
		under(0.5)(o)
		g.Pop()
		fo := paint.PushOpacity(o, 1)
		paint.Fill(o, color.NRGBA{G: 0xff, A: 0xff})
		fo.Pop()
	}), (color.RGBA{G: 0xff, A: 0xff}); got != want {
		t.Errorf("fill under opacity 1: %v, want %v", got, want)
	}
	if got := shot(func(o *op.Ops) {
		g := paint.PushOpacity(o, 0.5)
		under(0.5)(o)
		under(0.5)(o)
		g.Pop()
	}); got == (color.RGBA{B: 0xff, A: 0xff}) {
		t.Errorf("nested fading layers drew nothing: %v", got)
	}
}
