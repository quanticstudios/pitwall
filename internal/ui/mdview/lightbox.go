package mdview

import (
	"image"
	"image/color"
	"io"
	"math"
	"strings"

	"gioui.org/f32"
	"gioui.org/gesture"
	"gioui.org/io/clipboard"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// lightbox shows one image or flowchart over the whole reader, fitted
// to it: the wheel zooms, a drag pans, Escape or its close button shuts
// it, and for an image a Copy button copies where it comes from.
type lightbox struct {
	on       bool
	block, n int // the block, and its image's index; -1 for a flowchart
	zoom     float32
	pan      f32.Point
	last     f32.Point // the drag's last point
	drag     gesture.Drag
	scr      gesture.Scroll
	closeBtn widget.Clickable
	copyBtn  widget.Clickable
}

// maxZoom and minZoom bound the lightbox's zoom.
const maxZoom, minZoom = 8, 0.25

// show opens the lightbox on block's image n, or its flowchart for -1.
func (b *lightbox) show(block, n int) {
	*b = lightbox{on: true, block: block, n: n, zoom: 1}
}

// zoomBy changes the zoom for a wheel's dy pixels, down zooming out.
func (b *lightbox) zoomBy(dy int) {
	b.zoom = min(max(b.zoom*float32(math.Exp(-float64(dy)/400)), minZoom), maxZoom)
}

// layout draws the lightbox over area. src is where its image comes
// from, for Copy.
func (b *lightbox) layout(gtx gl.Context, th *theme.Theme, d *Doc, area image.Rectangle, src string) {
	for b.closeBtn.Clicked(gtx) {
		b.on = false
	}
	for b.copyBtn.Clicked(gtx) {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(src))})
	}
	if !b.on || b.block >= len(d.blocks) {
		b.on = false
		return
	}
	t := op.Offset(area.Min).Push(gtx.Ops)
	defer t.Pop()
	size := area.Size()
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	scrim := th.Bg
	scrim.A = 235
	paint.FillShape(gtx.Ops, scrim, clip.Rect{Max: size}.Op())

	if dy := b.scr.Update(gtx.Metric, gtx.Source, gtx.Now, gesture.Vertical, pointer.ScrollRange{}, pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}); dy != 0 {
		b.zoomBy(dy)
	}
	for {
		e, ok := b.drag.Update(gtx.Metric, gtx.Source, gesture.Both)
		if !ok {
			break
		}
		switch e.Kind {
		case pointer.Press:
			b.last = e.Position
		case pointer.Drag:
			b.pan = b.pan.Add(e.Position.Sub(b.last))
			b.last = e.Position
		}
	}
	b.scr.Add(gtx.Ops)
	b.drag.Add(gtx.Ops)
	pointer.CursorGrab.Add(gtx.Ops)

	// The content, recorded at its own size, then fitted to 90% of the
	// area, zoomed and panned about the middle.
	m := op.Record(gtx.Ops)
	var csz image.Point
	bl := &d.blocks[b.block]
	switch {
	case b.n < 0 && bl.Graph != nil:
		cg := gtx
		cg.Constraints = gl.Constraints{Max: image.Pt(size.X*9/10, 1<<24)}
		cg = cg.Disabled() // the flowchart's own clicks stay in the column
		csz = d.graph(cg, th, bl.Graph).Size
	case b.n >= 0 && b.n < len(bl.Imgs) && d.Picture != nil:
		pic := d.Picture(bl.Imgs[b.n], size.X)
		if pic.Size == (image.Point{}) {
			break
		}
		csz = pic.Size
		pic.Img.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
	}
	call := m.Stop()
	if csz.X > 0 && csz.Y > 0 {
		fit := min(float32(size.X)*0.9/float32(csz.X), float32(size.Y)*0.9/float32(csz.Y))
		if b.n >= 0 {
			fit = min(fit, float32(gtx.Dp(1))*4) // a small image grows, but not past 4x
		}
		s := fit * b.zoom
		at := f32.Pt((float32(size.X)-float32(csz.X)*s)/2, (float32(size.Y)-float32(csz.Y)*s)/2).Add(b.pan)
		a := op.Affine(f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(s, s)).Offset(at)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		a.Pop()
	}

	// Buttons, top right: copy for an image, close.
	pad := gtx.Dp(theme.SpaceS)
	icon := func(name string) func(gtx gl.Context, c color.NRGBA, size int) {
		return func(gtx gl.Context, c color.NRGBA, size int) { sidebar.Icon(gtx, name, size, c) }
	}
	x := size.X - pad
	place := func(c *widget.Clickable, name string) {
		m := op.Record(gtx.Ops)
		bd := kit.IconButton(gtx, th, c, kit.Ghost, kit.Medium, icon(name))
		call := m.Stop()
		x -= bd.Size.X
		t := op.Offset(image.Pt(x, pad)).Push(gtx.Ops)
		paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(image.Rectangle{Max: bd.Size}, gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
		call.Add(gtx.Ops)
		t.Pop()
		x -= gtx.Dp(theme.SpaceXS)
	}
	place(&b.closeBtn, "x")
	if b.n >= 0 && src != "" {
		place(&b.copyBtn, "clipboard")
	}
}
