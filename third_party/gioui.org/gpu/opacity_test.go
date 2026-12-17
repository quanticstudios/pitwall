package gpu

import (
	"image"
	"image/color"
	"math"
	"testing"

	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// pitwall: an opacity of 1 makes no layer, nested or not, and leaves a
// full-window fill free to clear.
func TestOpacityLayers(t *testing.T) {
	view := image.Pt(100, 100)
	collect := func(f func(o *op.Ops)) *drawOps {
		var o op.Ops
		f(&o)
		d := new(drawOps)
		d.reset(view)
		d.collect(&o, view)
		return d
	}
	square := func(o *op.Ops) {
		paint.FillShape(o, color.NRGBA{R: 0xff, A: 0xff}, clip.Rect(image.Rect(10, 10, 20, 20)).Op())
	}
	fill := func(o *op.Ops) { paint.Fill(o, color.NRGBA{G: 0xff, A: 0xff}) }

	d := collect(func(o *op.Ops) {
		fo := paint.PushOpacity(o, 1)
		square(o)
		fo.Pop()
	})
	if len(d.layers) != 0 || len(d.imageOps) != 1 {
		t.Errorf("opacity 1: %d layers, %d ops; want 0, 1", len(d.layers), len(d.imageOps))
	}

	d = collect(func(o *op.Ops) {
		a := paint.PushOpacity(o, 0.5)
		b := paint.PushOpacity(o, 1)
		c := paint.PushOpacity(o, 0.5)
		square(o)
		c.Pop()
		square(o)
		b.Pop()
		square(o)
		a.Pop()
	})
	if len(d.layers) != 2 {
		t.Fatalf("0.5, 1, 0.5: %d layers, want 2", len(d.layers))
	}
	if l := d.layers[0]; l.depth != 0 || l.parent != -1 || l.opStart != 0 || l.opEnd != 3 {
		t.Errorf("outer layer %+v", l)
	}
	if l := d.layers[1]; l.depth != 1 || l.parent != 0 || l.opStart != 0 || l.opEnd != 1 {
		t.Errorf("inner layer %+v", l)
	}
	if len(d.opacityStack) != 0 || len(d.opacityPushed) != 0 {
		t.Errorf("stacks left open: %v %v", d.opacityStack, d.opacityPushed)
	}

	// NaN is not 1: it keeps its layer, and its pop closes it.
	d = collect(func(o *op.Ops) {
		fo := paint.PushOpacity(o, float32(math.NaN()))
		square(o)
		fo.Pop()
	})
	if len(d.layers) != 1 || d.layers[0].opEnd != 1 || len(d.opacityStack) != 0 || len(d.opacityPushed) != 0 {
		t.Errorf("NaN: layers %+v, stacks %v %v", d.layers, d.opacityStack, d.opacityPushed)
	}

	d = collect(func(o *op.Ops) {
		fo := paint.PushOpacity(o, 1)
		fill(o)
		fo.Pop()
	})
	if !d.clear || len(d.imageOps) != 0 {
		t.Errorf("fill under opacity 1: clear %v, %d ops; want a clear", d.clear, len(d.imageOps))
	}
	d = collect(func(o *op.Ops) {
		fo := paint.PushOpacity(o, 0.5)
		fill(o)
		fo.Pop()
	})
	if d.clear || len(d.imageOps) != 1 {
		t.Errorf("fill under opacity 0.5: clear %v, %d ops; want no clear", d.clear, len(d.imageOps))
	}
	// A fill that clears drops the layers it scraps the ops of.
	d = collect(func(o *op.Ops) {
		fo := paint.PushOpacity(o, 0.5)
		square(o)
		fo.Pop()
		fill(o)
		square(o)
	})
	if !d.clear || len(d.layers) != 0 || len(d.imageOps) != 1 {
		t.Errorf("clear after a layer: clear %v, %d layers, %d ops; want a clear, 0, 1", d.clear, len(d.layers), len(d.imageOps))
	}
}

// pitwall: a page never holds a layer and its parent; any other run of
// layers shares one.
func TestPackLayersDepth(t *testing.T) {
	for _, tc := range []struct {
		depths []int
		pages  int
	}{
		{[]int{0, 0, 0}, 1},
		{[]int{0, 1, 1, 1}, 2},
		{[]int{0, 1, 0, 1}, 3},
		{[]int{0, 1, 2, 1, 1}, 3},
		{[]int{0, 1, 2, 2, 1, 2}, 4},
	} {
		var layers []opacityLayer
		var open []int // the latest layer at each depth
		for i, dep := range tc.depths {
			open = append(open[:dep], i)
			p := -1
			if dep > 0 {
				p = open[dep-1]
			}
			layers = append(layers, opacityLayer{opacity: 0.5, parent: p, depth: dep, clip: image.Rect(0, 0, 10, 10)})
		}
		r := renderer{layers: packer{maxDims: image.Pt(4096, 4096)}}
		layers = r.packLayers(layers)
		if got := len(r.layers.sizes); got != tc.pages {
			t.Errorf("depths %v: %d pages, want %d", tc.depths, got, tc.pages)
		}
		for i, l := range layers {
			if i > 0 && l.place.Idx < layers[i-1].place.Idx {
				t.Errorf("depths %v: layer %d on page %d, before %d", tc.depths, i, l.place.Idx, layers[i-1].place.Idx)
			}
			if l.parent >= 0 && layers[l.parent].place.Idx == l.place.Idx {
				t.Errorf("depths %v: layer %d on its parent's page %d", tc.depths, i, l.place.Idx)
			}
		}
	}
}
