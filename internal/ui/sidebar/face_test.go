package sidebar

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// greenWebP is an 8x8 solid green (20, 210, 60) lossless VP8L WebP image.
var greenWebP = []byte{
	82, 73, 70, 70, 30, 0, 0, 0, 87, 69, 66, 80, 86, 80, 56, 76,
	17, 0, 0, 0, 47, 7, 192, 1, 0, 7, 80, 233, 82, 148, 167, 255,
	129, 136, 232, 127, 0, 0,
}

func solidPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFaceAllBuiltinGlyphs(t *testing.T) {
	agents := roster.Builtin()
	seen := map[string]string{}
	for _, a := range agents {
		face := FaceFor(nil, a.Name, nil)
		if face == nil || face.Color != a.Color || face.Glyph != a.Glyph {
			t.Fatalf("%s: FaceFor = %+v", a.Name, face)
		}
		img := renderGlyphImage(face.Color, face.Glyph, faceInitials(face.Title, face.Name))
		// Verify both background color and dark ink pixels exist inside the circle.
		dark := 0
		for y := 16; y < glyphRasterPx-16; y++ {
			for x := 16; x < glyphRasterPx-16; x++ {
				p := img.NRGBAAt(x, y)
				if p.R < 50 && p.G < 50 && p.B < 50 {
					dark++
				}
			}
		}
		if dark < 150 {
			t.Errorf("%s (glyph %q): too few glyph ink pixels (%d), SVG may not have rasterized", a.Name, a.Glyph, dark)
		}
		// Ensure each built-in glyph produces a distinct image.
		scaled := scaleCircleFace(img, 32, false, 255)
		sig := string(scaled.Pix)
		if prev, dup := seen[sig]; dup {
			t.Errorf("%s rendered identically to %s", a.Name, prev)
		}
		seen[sig] = a.Name
	}
}

func TestFacePortraitFormatsAndFallback(t *testing.T) {
	face := model.AgentFace{Name: "designer", Title: "Designer", Color: "#CF8A28", Glyph: "pen"}

	// 1. Glyph fallback when Avatar is empty: amber disc pixels in center.
	var c FaceCache
	out, usedPortrait, err := RenderFacePNG(&c, "", face, "", 32, color.NRGBA{A: 255})
	if err != nil || usedPortrait {
		t.Fatalf("glyph RenderFacePNG: usedPortrait=%v err=%v", usedPortrait, err)
	}
	glyphImg, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode glyph PNG: %v", err)
	}
	// Corner outside the circle must be transparent.
	if _, _, _, a := glyphImg.At(0, 0).RGBA(); a != 0 {
		t.Errorf("corner pixel alpha = %d, want 0 (circular clip)", a)
	}

	// 2. PNG portrait replaces glyph.
	blueFace := face
	blueFace.Avatar = "hash-png"
	c.PutBytes("", "hash-png", "designer.png", solidPNG(t, 40, 20, color.NRGBA{R: 20, G: 80, B: 230, A: 255}))
	pngOut, usedPortrait, err := RenderFacePNG(&c, "", blueFace, "", 32, color.NRGBA{A: 255})
	if err != nil || !usedPortrait {
		t.Fatalf("png portrait RenderFacePNG: usedPortrait=%v err=%v", usedPortrait, err)
	}
	pngImg, _ := png.Decode(bytes.NewReader(pngOut))
	r, g, b, a := pngImg.At(16, 16).RGBA()
	if a == 0 || b>>8 < 200 || r>>8 > 50 || g>>8 > 110 {
		t.Errorf("PNG portrait center pixel = (%d,%d,%d,%d), want blue portrait", r>>8, g>>8, b>>8, a>>8)
	}

	// 3. WebP portrait decodes and replaces glyph.
	webpFace := face
	webpFace.Avatar = "hash-webp"
	c.PutBytes("", "hash-webp", "designer.webp", greenWebP)
	webpOut, usedPortrait, err := RenderFacePNG(&c, "", webpFace, "", 32, color.NRGBA{A: 255})
	if err != nil || !usedPortrait {
		t.Fatalf("webp portrait RenderFacePNG: usedPortrait=%v err=%v", usedPortrait, err)
	}
	webpImg, _ := png.Decode(bytes.NewReader(webpOut))
	r, g, b, a = webpImg.At(16, 16).RGBA()
	if a == 0 || g>>8 < 180 || r>>8 > 60 {
		t.Errorf("WebP portrait center pixel = (%d,%d,%d,%d), want green portrait", r>>8, g>>8, b>>8, a>>8)
	}

	// 4. SVG portrait decodes and replaces glyph.
	svgFace := face
	svgFace.Avatar = "hash-svg"
	redSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" fill="#d82030"/></svg>`)
	c.PutBytes("", "hash-svg", "designer.svg", redSVG)
	svgOut, usedPortrait, err := RenderFacePNG(&c, "", svgFace, "", 32, color.NRGBA{A: 255})
	if err != nil || !usedPortrait {
		t.Fatalf("svg portrait RenderFacePNG: usedPortrait=%v err=%v", usedPortrait, err)
	}
	svgImg, _ := png.Decode(bytes.NewReader(svgOut))
	r, g, b, a = svgImg.At(16, 16).RGBA()
	if a == 0 || r>>8 < 180 || g>>8 > 60 {
		t.Errorf("SVG portrait center pixel = (%d,%d,%d,%d), want red portrait", r>>8, g>>8, b>>8, a>>8)
	}

	// 5. Broken portrait bytes fall back cleanly to glyph on color.
	brokenFace := face
	brokenFace.Avatar = "hash-broken"
	c.PutBytes("", "hash-broken", "broken.png", []byte("not a png at all"))
	brokenOut, usedPortrait, err := RenderFacePNG(&c, "", brokenFace, "", 32, color.NRGBA{A: 255})
	if err != nil || usedPortrait {
		t.Fatalf("broken portrait RenderFacePNG: usedPortrait=%v err=%v", usedPortrait, err)
	}
	if !bytes.Equal(brokenOut, out) {
		t.Errorf("broken portrait did not fall back to exact glyph render")
	}

	// 6. Unsafe SVG with <use> is refused and falls back to glyph on color.
	unsafeFace := face
	unsafeFace.Avatar = "hash-unsafe-svg"
	c.PutBytes("", "hash-unsafe-svg", "bad.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><use href="#x"/></svg>`))
	unsafeOut, usedPortrait, err := RenderFacePNG(&c, "", unsafeFace, "", 32, color.NRGBA{A: 255})
	if err != nil || usedPortrait {
		t.Fatalf("unsafe svg RenderFacePNG: usedPortrait=%v err=%v", usedPortrait, err)
	}
	if !bytes.Equal(unsafeOut, out) {
		t.Errorf("unsafe SVG did not fall back to exact glyph render")
	}
}

func TestFaceCacheAsyncDecodeAndDownscale(t *testing.T) {
	largeBytes := solidPNG(t, 512, 384, color.NRGBA{R: 25, G: 110, B: 230, A: 255})
	fetches := 0
	done := make(chan struct{}, 2)
	cache := &FaceCache{
		Fetch: func(host, hash string) (string, []byte, bool) {
			fetches++
			if hash == "big" {
				return "big.png", largeBytes, true
			}
			return "", nil, true
		},
		Invalidate: func() {
			select {
			case done <- struct{}{}:
			default:
			}
		},
	}
	face := model.AgentFace{Name: "designer", Title: "Designer", Color: "#CF8A28", Glyph: "pen", Avatar: "big"}

	// First resolve on the UI thread kicks off async decode and returns the glyph.
	if _, portrait := cache.resolve("", face); portrait {
		t.Fatal("first resolve returned portrait synchronously; want glyph while decoding off-thread")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async portrait decode invalidation")
	}

	// Once decoded, resolve returns the portrait downscaled to <= maxCachedPortraitPx.
	entry, portrait := cache.resolve("", face)
	if !portrait || entry == nil || entry.src == nil {
		t.Fatalf("post-decode resolve = (%v, %v), want decoded portrait", entry, portrait)
	}
	b := entry.src.Bounds()
	if b.Dx() != maxCachedPortraitPx || b.Dy() != maxCachedPortraitPx {
		t.Fatalf("cached portrait bounds = %dx%d, want %dx%d", b.Dx(), b.Dy(), maxCachedPortraitPx, maxCachedPortraitPx)
	}

	// Scaling every standard face size reuses the single decode and single fetch.
	for _, sz := range []int{16, 20, 32, 48} {
		img, _ := cache.imageAndOp(entry, sz, 1)
		if img == nil || img.Bounds().Dx() != sz {
			t.Fatalf("size %d render failed: %v", sz, img)
		}
	}
	cache.mu.Lock()
	decodes := cache.decodes
	cache.mu.Unlock()
	if fetches != 1 || decodes != 1 {
		t.Errorf("fetches=%d decodes=%d, want 1 and 1", fetches, decodes)
	}
}

func TestFaceCacheDecodesOnceAndDrawsBadge(t *testing.T) {
	fetches := 0
	done := make(chan struct{}, 2)
	blueBytes := solidPNG(t, 24, 24, color.NRGBA{R: 30, G: 90, B: 220, A: 255})
	cache := &FaceCache{
		Fetch: func(host, hash string) (string, []byte, bool) {
			fetches++
			if hash == "h1" {
				return "p.png", blueBytes, true
			}
			return "", nil, true
		},
		Invalidate: func() {
			select {
			case done <- struct{}{}:
			default:
			}
		},
	}
	face := model.AgentFace{Name: "engineer", Title: "Engineer", Color: "#6B95F2", Glyph: "gear", Avatar: "h1"}
	base := color.NRGBA{R: 0x12, G: 0x12, B: 0x14, A: 0xff}
	th := theme.Dark()

	w, err := headless.NewWindow(48, 48)
	if err != nil {
		t.Skipf("headless window unavailable: %v", err)
	}
	defer w.Release()

	render := func(prov model.Provider) *image.RGBA {
		var ops op.Ops
		gtx := layout.Context{
			Ops:         &ops,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(48, 48)),
		}
		DrawFace(gtx, th, cache, "", face, prov, 32, base, 1)
		if err := w.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 48, 48))
		if err := w.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img
	}

	_ = render("") // triggers async decode while drawing glyph
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async portrait decode")
	}

	withoutBadge := render("")
	withBadge := render(model.ProviderClaude)
	_ = render(model.ProviderClaude) // fourth frame must reuse cached decode + op

	if fetches != 1 {
		t.Errorf("Fetch called %d times across frames, want 1", fetches)
	}
	cache.mu.Lock()
	decodes := cache.decodes
	cache.mu.Unlock()
	if decodes != 1 {
		t.Errorf("decodes = %d across frames, want 1", decodes)
	}

	// Compare lower-right badge region [20..34, 20..34]: Claude orange badge must differ.
	diffs := 0
	for y := 20; y < 34; y++ {
		for x := 20; x < 34; x++ {
			if withoutBadge.RGBAAt(x, y) != withBadge.RGBAAt(x, y) {
				diffs++
			}
		}
	}
	if diffs < 20 {
		t.Errorf("badge corner region only changed %d pixels; expected visible family corner badge", diffs)
	}
}

func TestParseHexColor(t *testing.T) {
	def := color.NRGBA{R: 0x35, G: 0x50, B: 0x5e, A: 0xff}
	for _, tc := range []struct {
		in   string
		want color.NRGBA
	}{
		{"#CF8A28", color.NRGBA{R: 0xcf, G: 0x8a, B: 0x28, A: 0xff}},
		{"2bb3b180", color.NRGBA{R: 0x2b, G: 0xb3, B: 0xb1, A: 0x80}},
		{"#123", def},
		{"#ZZZZZZ", def},
		{"", def},
	} {
		if got := parseHexColor(tc.in); got != tc.want {
			t.Errorf("parseHexColor(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}
