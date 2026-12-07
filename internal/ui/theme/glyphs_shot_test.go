//go:build !android

package theme

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"gioui.org/font"
	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
)

// TestGlyphShot renders Latin Extended-A text and UI symbols with ONLY the
// embedded UI fonts (no system fonts) across Regular, Medium, SemiBold and
// Bold weights, writing a PNG when PITWALL_GLYPH_SHOT is set.
func TestGlyphShot(t *testing.T) {
	out := os.Getenv("PITWALL_GLYPH_SHOT")
	if out == "" {
		t.Skip("set PITWALL_GLYPH_SHOT to render the glyph verification PNG")
	}
	faces := append(embeddedGeistFaces(), embeddedSymbolFaces()...)
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces), text.WithTabularFigures())
	base := font.Font{Typeface: uiFamily + ", " + symbolFamily}

	const scale = 2
	size := image.Pt(780*scale, 430*scale)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()

	bg := Hex("#111318")
	fg := Hex("#f3f4f6")
	muted := Hex("#9ca3af")

	type row struct {
		label  string
		weight font.Weight
		text   string
	}
	const sample = "Preskočite, šanse, sadržaj, plaćenog, prođete"
	const syms = "Gemini 4 Neon → Sol medium ✓ ● …"
	rows := []row{
		{"Regular 400", font.Normal, sample},
		{"Medium 500", font.Medium, sample},
		{"SemiBold 600", font.SemiBold, sample},
		{"Bold 700", font.Bold, sample},
		{"Capitals 700", font.Bold, "ČŠŽĆĐ  čšžćđ  Preskočite"},
		{"Symbols 400", font.Normal, syms},
		{"Symbols 700", font.Bold, syms},
		{"UI runes 400", font.Normal, "← ↑ → ↓ · × − • ‹ › □ ■ ▾ ❯   Choose an answer ▾"},
	}

	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: scale, PxPerSp: scale},
		Constraints: layout.Exact(size),
	}
	paint.FillShape(gtx.Ops, bg, clip.Rect{Max: size}.Op())
	colorCall := func(c color.NRGBA) op.CallOp {
		m := op.Record(gtx.Ops)
		paint.ColorOp{Color: c}.Add(gtx.Ops)
		return m.Stop()
	}

	layout.UniformInset(24).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		var children []layout.FlexChild
		for _, r := range rows {
			r := r
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Bottom: 14}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							gtx.Constraints.Min.X = gtx.Dp(120)
							gtx.Constraints.Max.X = gtx.Dp(120)
							return widget.Label{MaxLines: 1}.Layout(gtx, shaper, base, 13, r.label, colorCall(muted))
						}),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							f := base
							f.Weight = r.weight
							return widget.Label{MaxLines: 1}.Layout(gtx, shaper, f, 20, r.text, colorCall(fg))
						}),
					)
				})
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})

	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
