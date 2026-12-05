package sidebar

import (
	"bytes"
	"cmp"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/webp"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/repoicon"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Standard face sizes in dp matching the roster design across pitwall.
const (
	Face16 unit.Dp = 16 // sidebar rows, worker sub-rows, inspector header
	Face20 unit.Dp = 20 // fleet lanes, station heads, company row, hover cards, crew
	Face32 unit.Dp = 32 // inspector cast, in-window notification toast, phone rows
	Face48 unit.Dp = 48 // desktop notification icon, phone sheet header
)

const (
	maxAvatarDim        = 4096
	maxAvatarPixels     = 16_000_000
	maxCachedPortraitPx = 192
	glyphRasterPx       = 128
)

var (
	builtinFaceOnce sync.Once
	builtinFaceMap  map[string]model.AgentFace
)

func builtinFaceLookup() map[string]model.AgentFace {
	builtinFaceOnce.Do(func() {
		agents := roster.Builtin()
		builtinFaceMap = make(map[string]model.AgentFace, len(agents))
		for _, a := range agents {
			builtinFaceMap[a.Name] = model.AgentFace{
				Name:  a.Name,
				Title: a.Title,
				Color: a.Color,
				Glyph: a.Glyph,
			}
		}
	})
	return builtinFaceMap
}

// fallbackFaceColors are deterministic colors for custom agents with no color set.
var fallbackFaceColors = []string{
	"#CF8A28", "#2BB3B1", "#6B95F2", "#8FA626",
	"#C273D3", "#46B07C", "#EA6A67", "#9A86F7",
}

// FaceFor resolves the visual identity of a named agent from an optional
// lane face, state roster faces, and built-in defaults. Returns nil when
// both name is empty and explicit is nil.
func FaceFor(st *model.State, name string, explicit *model.AgentFace) *model.AgentFace {
	var f model.AgentFace
	if explicit != nil {
		f = *explicit
	}
	f.Name = cmp.Or(f.Name, name)
	if f.Name == "" {
		return nil
	}
	if st != nil && st.Faces != nil {
		if sf, ok := st.Faces[f.Name]; ok {
			f.Title = cmp.Or(f.Title, sf.Title)
			f.Color = cmp.Or(f.Color, sf.Color)
			f.Glyph = cmp.Or(f.Glyph, sf.Glyph)
			f.Avatar = cmp.Or(f.Avatar, sf.Avatar)
		}
	}
	if bf, ok := builtinFaceLookup()[f.Name]; ok {
		f.Title = cmp.Or(f.Title, bf.Title)
		f.Color = cmp.Or(f.Color, bf.Color)
		f.Glyph = cmp.Or(f.Glyph, bf.Glyph)
	}
	if f.Color == "" {
		h := fnv.New32a()
		h.Write([]byte(f.Name))
		f.Color = fallbackFaceColors[int(h.Sum32())%len(fallbackFaceColors)]
	}
	return &f
}

type faceOpKey struct {
	size  int
	alpha uint8
}

type decodedFace struct {
	src        image.Image // nil when an avatar failed to decode or was empty
	isPortrait bool
	ops        map[faceOpKey]paint.ImageOp
	imgs       map[faceOpKey]*image.NRGBA
}

// FaceCache caches decoded portraits, rendered glyphs, and per-size scaled
// paint.ImageOps so nothing is decoded or rescaled per frame.
type FaceCache struct {
	// Fetch asks the daemon or phone server for portrait bytes by host and
	// content hash. ok is false while the request is in flight.
	Fetch func(host, hash string) (name string, data []byte, ok bool)
	// Invalidate wakes the window once a background portrait decode finishes.
	Invalidate func()

	mu       sync.Mutex
	avatars  map[string]*decodedFace // key: host + "\x00" + hash
	decoding map[string]bool         // key: host + "\x00" + hash while decoding off-thread
	glyphs   map[string]*decodedFace // key: color + "\x00" + glyph + "\x00" + label
	decodes  int                     // count of image decodes, for tests
}

// PutBytes seeds the cache with portrait bytes for host and hash (used by
// tests and callers that already hold validated bytes).
func (c *FaceCache) PutBytes(host, hash, name string, data []byte) {
	if c == nil || hash == "" {
		return
	}
	img := decodeFaceImage(name, data)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.avatars == nil {
		c.avatars = map[string]*decodedFace{}
	}
	c.decodes++
	c.avatars[host+"\x00"+hash] = &decodedFace{src: img, isPortrait: img != nil}
}

func (c *FaceCache) resolve(host string, face model.AgentFace) (*decodedFace, bool) {
	if face.Avatar == "" {
		return c.glyphEntry(face), false
	}
	key := host + "\x00" + face.Avatar
	c.mu.Lock()
	if d, ok := c.avatars[key]; ok {
		c.mu.Unlock()
		if d.src != nil {
			return d, true
		}
		// Portrait failed to decode or had empty bytes: fall back to glyph.
		return c.glyphEntry(face), false
	}
	if c.decoding[key] {
		c.mu.Unlock()
		return c.glyphEntry(face), false
	}
	fetch, inv := c.Fetch, c.Invalidate
	c.mu.Unlock()

	if fetch != nil {
		if name, data, ok := fetch(host, face.Avatar); ok {
			if len(data) == 0 {
				c.mu.Lock()
				if c.avatars == nil {
					c.avatars = map[string]*decodedFace{}
				}
				c.avatars[key] = &decodedFace{}
				c.mu.Unlock()
				return c.glyphEntry(face), false
			}
			c.mu.Lock()
			if d, exists := c.avatars[key]; exists {
				c.mu.Unlock()
				if d.src != nil {
					return d, true
				}
				return c.glyphEntry(face), false
			}
			if !c.decoding[key] {
				if c.decoding == nil {
					c.decoding = map[string]bool{}
				}
				c.decoding[key] = true
				raw := bytes.Clone(data)
				go func() {
					img := decodeFaceImage(name, raw)
					d := &decodedFace{src: img, isPortrait: img != nil}
					c.mu.Lock()
					if c.avatars == nil {
						c.avatars = map[string]*decodedFace{}
					}
					c.decodes++
					c.avatars[key] = d
					delete(c.decoding, key)
					c.mu.Unlock()
					if inv != nil {
						inv()
					}
				}()
			}
			c.mu.Unlock()
		}
	}
	return c.glyphEntry(face), false
}

func (c *FaceCache) glyphEntry(face model.AgentFace) *decodedFace {
	colHex := face.Color
	if colHex == "" {
		if resolved := FaceFor(nil, face.Name, &face); resolved != nil {
			colHex = resolved.Color
		}
	}
	glyph := strings.ToLower(strings.TrimSpace(face.Glyph))
	inits := faceInitials(face.Title, face.Name)
	key := colHex + "\x00" + glyph + "\x00" + inits

	c.mu.Lock()
	if d, ok := c.glyphs[key]; ok {
		c.mu.Unlock()
		return d
	}
	c.mu.Unlock()

	img := renderGlyphImage(colHex, glyph, inits)
	d := &decodedFace{src: img}

	c.mu.Lock()
	if c.glyphs == nil {
		c.glyphs = map[string]*decodedFace{}
	}
	if existing, ok := c.glyphs[key]; ok {
		c.mu.Unlock()
		return existing
	}
	c.glyphs[key] = d
	c.mu.Unlock()
	return d
}

func (c *FaceCache) imageAndOp(d *decodedFace, sizePx int, alpha float32) (*image.NRGBA, paint.ImageOp) {
	if d == nil || d.src == nil || sizePx <= 0 {
		return nil, paint.ImageOp{}
	}
	if alpha <= 0 {
		return nil, paint.ImageOp{}
	}
	if alpha > 1 {
		alpha = 1
	}
	ab := uint8(math.Round(float64(alpha) * 255))
	k := faceOpKey{size: sizePx, alpha: ab}

	c.mu.Lock()
	if opImg, ok := d.ops[k]; ok {
		img := d.imgs[k]
		c.mu.Unlock()
		return img, opImg
	}
	c.mu.Unlock()

	scaled := scaleCircleFace(d.src, sizePx, d.isPortrait, ab)
	opImg := paint.NewImageOp(scaled)

	c.mu.Lock()
	if d.ops == nil {
		d.ops = map[faceOpKey]paint.ImageOp{}
		d.imgs = map[faceOpKey]*image.NRGBA{}
	}
	d.ops[k] = opImg
	d.imgs[k] = scaled
	c.mu.Unlock()
	return scaled, opImg
}

// DrawFace draws face as a circular portrait or glyph on color at sizePx, with
// the family mark (provider) as a corner badge on a base knockout disc when
// provider is non-empty. Pass alpha <= 0 or >= 1 for full opacity.
func DrawFace(gtx layout.Context, th *theme.Theme, cache *FaceCache, host string, face model.AgentFace, provider model.Provider, sizePx int, base color.NRGBA, alpha float32) layout.Dimensions {
	if sizePx <= 0 {
		return layout.Dimensions{}
	}
	if alpha <= 0 || alpha > 1 {
		alpha = 1
	}
	if cache == nil {
		cache = &defaultFaceCache
	}
	entry, _ := cache.resolve(host, face)
	_, imgOp := cache.imageAndOp(entry, sizePx, alpha)
	if imgOp != (paint.ImageOp{}) {
		imgOp.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
	}
	if provider != "" {
		drawFaceBadge(gtx, th, provider, sizePx, base, alpha)
	}
	return layout.Dimensions{Size: image.Pt(sizePx, sizePx)}
}

var defaultFaceCache FaceCache

func (s *Sidebar) faceCache() *FaceCache {
	c := s.Faces
	if c == nil {
		if s.ownFaces == nil {
			s.ownFaces = &FaceCache{}
		}
		c = s.ownFaces
	}
	if c.Fetch == nil && s.AgentAvatars != nil {
		c.Fetch = s.AgentAvatars
	}
	return c
}

func (s *Sidebar) faceHost(id string) string {
	if s.HostOf != nil {
		return s.HostOf(id)
	}
	if s.IconHostOf != nil {
		return s.IconHostOf(id)
	}
	return ""
}

func badgeMetrics(sizePx int) (discD, markSz int) {
	discD = max(9, min(22, int(math.Round(float64(sizePx)*0.36))+4))
	pad := max(3, discD/4)
	markSz = max(6, discD-pad)
	return discD, markSz
}

func drawFaceBadge(gtx layout.Context, th *theme.Theme, provider model.Provider, sizePx int, base color.NRGBA, alpha float32) {
	discD, markSz := badgeMetrics(sizePx)
	c := image.Pt(sizePx-discD*3/8, sizePx-discD*3/8)
	r0 := image.Pt(discD/2, discD/2)
	r1 := image.Pt(discD-discD/2, discD-discD/2)
	paint.FillShape(gtx.Ops, base, clip.Ellipse{Min: c.Sub(r0), Max: c.Add(r1)}.Op(gtx.Ops))
	fg := color.NRGBA{R: 0xe8, G: 0xe8, B: 0xe8, A: 0xff}
	if th != nil {
		fg = th.Fg
	}
	if alpha < 1 {
		fg.A = uint8(float32(fg.A) * alpha)
	}
	off := op.Offset(c.Sub(image.Pt(markSz/2, markSz/2))).Push(gtx.Ops)
	AgentMark(gtx, provider, markSz, fg)
	off.Pop()
}

// RenderFacePNG renders face at sizePx (typically 48) as a circular PNG with
// an optional family corner badge for desktop notifications. The boolean
// reports whether a decoded portrait image was rendered (false means glyph).
func RenderFacePNG(cache *FaceCache, host string, face model.AgentFace, provider model.Provider, sizePx int, base color.NRGBA) ([]byte, bool, error) {
	if sizePx <= 0 {
		sizePx = 48
	}
	if cache == nil {
		cache = &defaultFaceCache
	}
	entry, usedPortrait := cache.resolve(host, face)
	img, _ := cache.imageAndOp(entry, sizePx, 1)
	if img == nil {
		return nil, false, fmt.Errorf("sidebar: could not render face for %q", face.Name)
	}
	out := image.NewNRGBA(image.Rect(0, 0, sizePx, sizePx))
	draw.Draw(out, out.Bounds(), img, image.Point{}, draw.Src)
	if provider != "" {
		drawBadgeRaster(out, provider, base)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, false, err
	}
	return buf.Bytes(), usedPortrait, nil
}

// drawBadgeRaster composites the family corner badge inside out's bounds for
// desktop notification icons.
func drawBadgeRaster(out *image.NRGBA, provider model.Provider, base color.NRGBA) {
	sz := out.Bounds().Dx()
	discD, markSz := badgeMetrics(sz)
	cx := float64(sz) - float64(discD)/2
	cy := float64(sz) - float64(discD)/2
	rad := float64(discD) / 2
	if base.A == 0 {
		base = color.NRGBA{R: 0x16, G: 0x16, B: 0x18, A: 0xff}
	}
	for y := max(0, int(cy-rad)-1); y < min(sz, int(cy+rad)+2); y++ {
		for x := max(0, int(cx-rad)-1); x < min(sz, int(cx+rad)+2); x++ {
			dist := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			cov := clamp01(rad + 0.5 - dist)
			if cov > 0 {
				blendPixel(out, x, y, base, cov)
			}
		}
	}
	markImg := rasterProviderMark(provider, markSz)
	if markImg != nil {
		x0 := int(math.Round(cx - float64(markSz)/2))
		y0 := int(math.Round(cy - float64(markSz)/2))
		draw.Draw(out, image.Rect(x0, y0, x0+markSz, y0+markSz), markImg, image.Point{}, draw.Over)
	}
}

func rasterProviderMark(p model.Provider, size int) image.Image {
	if size <= 0 {
		return nil
	}
	if p == model.ProviderAntigravity {
		antigravityRaster.once.Do(func() { antigravityRaster.src = antigravityRaster.decode() })
		if antigravityRaster.src == nil {
			return nil
		}
		dst := image.NewNRGBA(image.Rect(0, 0, size, size))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), antigravityRaster.src, antigravityRaster.src.Bounds(), xdraw.Over, nil)
		return dst
	}
	fg := "#ececec"
	var body string
	switch p {
	case model.ProviderCodex:
		body = fmt.Sprintf(`<path d=%q fill=%q/>`, icOpenAI, fg)
	case model.ProviderCursor:
		body = fmt.Sprintf(`<path d=%q fill=%q/>`, icCursor, fg)
	case model.ProviderOpenCode:
		body = fmt.Sprintf(`<path d=%q fill=%q/>`, icOpenCode, fg)
	case model.ProviderGemini:
		body = fmt.Sprintf(`<path d=%q fill="#8e75b2"/>`, icGemini)
	case model.ProviderAmp:
		body = fmt.Sprintf(`<path d=%q fill="#f34e3f"/>`, icAmp)
	case model.ProviderAider:
		body = fmt.Sprintf(`<path d=%q fill="#14b014"/>`, icAider)
	case model.ProviderOmp:
		body = fmt.Sprintf(`<path d=%q fill="#9b4dff"/>`, icOmp)
	case model.ProviderPi:
		body = fmt.Sprintf(`<path d=%q fill="#f09082"/><path d=%q fill="#4d9abf"/><path d=%q fill="#f1be58"/>`, icPi1, icPi2, icPi3)
	default:
		body = fmt.Sprintf(`<path d=%q fill="#d97757"/>`, icClaude)
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">%s</svg>`, body)
	src := decodeSVGAt([]byte(svg), max(48, size*2))
	if src == nil {
		return nil
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	return dst
}

// decodeFaceImage decodes PNG, WebP, JPEG, or safe SVG portrait bytes and
// immediately downscales large portraits to maxCachedPortraitPx so full-size
// originals are never held in memory. Returns nil on empty, oversized, unsafe,
// or corrupt input so callers fall back cleanly.
func decodeFaceImage(name string, b []byte) image.Image {
	if len(b) == 0 || len(b) > roster.MaxAvatarBytes {
		return nil
	}
	switch {
	case bytes.HasPrefix(b, pngMagic):
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil || !validAvatarBounds(cfg.Width, cfg.Height) {
			return nil
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			return nil
		}
		return boundPortrait(img)
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		cfg, err := webp.DecodeConfig(bytes.NewReader(b))
		if err != nil || !validAvatarBounds(cfg.Width, cfg.Height) {
			return nil
		}
		img, err := webp.Decode(bytes.NewReader(b))
		if err != nil {
			return nil
		}
		return boundPortrait(img)
	case len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
		if err != nil || !validAvatarBounds(cfg.Width, cfg.Height) {
			return nil
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			return nil
		}
		return boundPortrait(img)
	case isAvatarSVG(name, b):
		if err := repoicon.SVGSafe(b); err != nil {
			return nil
		}
		return decodeSVGAt(b, maxCachedPortraitPx)
	}
	return nil
}

// boundPortrait center-crops img to a square and caps it at maxCachedPortraitPx
// so every face size draws from one small image and the full-size decode is
// dropped right away.
func boundPortrait(img image.Image) image.Image {
	if img == nil {
		return nil
	}
	sb := img.Bounds()
	side := min(sb.Dx(), sb.Dy())
	if side <= 0 {
		return nil
	}
	if sb.Dx() == sb.Dy() && side <= maxCachedPortraitPx {
		return img
	}
	x0 := sb.Min.X + (sb.Dx()-side)/2
	y0 := sb.Min.Y + (sb.Dy()-side)/2
	crop := image.Rect(x0, y0, x0+side, y0+side)
	dstSide := min(side, maxCachedPortraitPx)
	dst := image.NewNRGBA(image.Rect(0, 0, dstSide, dstSide))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, crop, xdraw.Src, nil)
	return dst
}

func validAvatarBounds(w, h int) bool {
	return w > 0 && h > 0 && w <= maxAvatarDim && h <= maxAvatarDim && int64(w)*int64(h) <= maxAvatarPixels
}

func isAvatarSVG(name string, b []byte) bool {
	if strings.EqualFold(filepath.Ext(name), ".svg") {
		return true
	}
	trimmed := bytes.TrimSpace(b)
	return bytes.HasPrefix(trimmed, []byte("<svg")) || (bytes.HasPrefix(trimmed, []byte("<?xml")) && bytes.Contains(trimmed, []byte("<svg")))
}

// decodeSVGAt renders an SVG preserving aspect ratio inside a px square.
func decodeSVGAt(b []byte, px int) (img image.Image) {
	defer func() {
		if recover() != nil {
			img = nil
		}
	}()
	b = oneScale.ReplaceAll(b, []byte("scale(${1} ${1})"))
	icon, err := oksvg.ReadIconStream(bytes.NewReader(b), oksvg.IgnoreErrorMode)
	if err != nil || icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return nil
	}
	vb := icon.ViewBox
	// Cover-fit non-square viewBoxes into the square target.
	scale := max(float64(px)/vb.W, float64(px)/vb.H)
	tx := (float64(px) - vb.W*scale) / 2
	ty := (float64(px) - vb.H*scale) / 2
	icon.Transform = rasterx.Identity.Translate(tx, ty).Scale(scale, scale).Translate(-vb.X, -vb.Y)
	dst := image.NewRGBA(image.Rect(0, 0, px, px))
	icon.Draw(rasterx.NewDasher(px, px, rasterx.NewScannerGV(px, px, dst, dst.Bounds())), 1)
	return dst
}

// scaleCircleFace center-crops src to a square, scales to sizePx with
// CatmullRom, and applies an anti-aliased circular mask and alpha multiplier.
func scaleCircleFace(src image.Image, sizePx int, coverCrop bool, alphaByte uint8) *image.NRGBA {
	sb := src.Bounds()
	crop := sb
	if coverCrop && sb.Dx() != sb.Dy() {
		side := min(sb.Dx(), sb.Dy())
		x0 := sb.Min.X + (sb.Dx()-side)/2
		y0 := sb.Min.Y + (sb.Dy()-side)/2
		crop = image.Rect(x0, y0, x0+side, y0+side)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, sizePx, sizePx))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, xdraw.Src, nil)

	center := float64(sizePx) / 2
	rad := center
	alphaScale := float64(alphaByte) / 255
	for y := range sizePx {
		for x := range sizePx {
			dist := math.Hypot(float64(x)+0.5-center, float64(y)+0.5-center)
			cov := clamp01(rad + 0.35 - dist)
			o := dst.PixOffset(x, y)
			a := float64(dst.Pix[o+3]) * cov * alphaScale
			dst.Pix[o+3] = uint8(math.Round(a))
		}
	}
	return dst
}

// renderGlyphImage builds a glyphRasterPx circular face with a subtle radial
// sheen and either a built-in silhouette glyph, a lucide glyph, or 1-2 initials.
func renderGlyphImage(colHex, glyph, inits string) *image.NRGBA {
	bg := parseHexColor(colHex)
	ink := faceInkColor(bg)
	inkHex := fmt.Sprintf("#%02x%02x%02x", ink.R, ink.G, ink.B)
	bgHex := fmt.Sprintf("#%02x%02x%02x", bg.R, bg.G, bg.B)

	dst := image.NewNRGBA(image.Rect(0, 0, glyphRasterPx, glyphRasterPx))
	fillRadialDisc(dst, bg)

	if body := builtinGlyphSVG(glyph, bgHex, inkHex); body != "" {
		svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">%s</svg>`, body)
		if fg := decodeSVGAt([]byte(svg), glyphRasterPx); fg != nil {
			draw.Draw(dst, dst.Bounds(), fg, image.Point{}, draw.Over)
			return dst
		}
	}
	if d := lucideGlyphPath(glyph); d != "" {
		svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d=%q fill="none" stroke=%q stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>`, d, inkHex)
		if fg := decodeSVGAt([]byte(svg), glyphRasterPx*58/100); fg != nil {
			pad := (glyphRasterPx - fg.Bounds().Dx()) / 2
			draw.Draw(dst, image.Rect(pad, pad, pad+fg.Bounds().Dx(), pad+fg.Bounds().Dy()), fg, image.Point{}, draw.Over)
			return dst
		}
	}
	drawInitials(dst, inits, ink)
	return dst
}

// fillRadialDisc fills dst with bg and the roster's subtle top-left radial sheen.
func fillRadialDisc(dst *image.NRGBA, bg color.NRGBA) {
	sz := dst.Bounds().Dx()
	cx, cy := float64(sz)*0.38, float64(sz)*0.24
	rr := float64(sz) * 0.85
	for y := range sz {
		for x := range sz {
			t := clamp01(math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy) / rr)
			r, g, b := float64(bg.R), float64(bg.G), float64(bg.B)
			if t < 0.55 {
				// Blend toward white (+28% at center, fading to 0 at 0.55).
				w := 0.28 * (1 - t/0.55)
				r = r*(1-w) + 255*w
				g = g*(1-w) + 255*w
				b = b*(1-w) + 255*w
			} else {
				// Blend toward black (0 at 0.55, -22% at edge).
				k := 0.22 * ((t - 0.55) / 0.45)
				r *= 1 - k
				g *= 1 - k
				b *= 1 - k
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o] = uint8(math.Round(clamp(r, 0, 255)))
			dst.Pix[o+1] = uint8(math.Round(clamp(g, 0, 255)))
			dst.Pix[o+2] = uint8(math.Round(clamp(b, 0, 255)))
			dst.Pix[o+3] = 255
		}
	}
}

// builtinGlyphSVG returns the 64x64 SVG markup for the nine built-in roster
// glyphs (plus role-name aliases), matching the roster design page.
func builtinGlyphSVG(glyph, bgHex, inkHex string) string {
	switch glyph {
	case "headset", "orchestrator":
		return fmt.Sprintf(
			`<path d="M15 35 A17 17 0 0 1 49 35" fill="none" stroke=%q stroke-width="5.5" stroke-linecap="round"/>`+
				`<rect x="10.5" y="31" width="10" height="15" rx="4" fill=%q/>`+
				`<rect x="43.5" y="31" width="10" height="15" rx="4" fill=%q/>`+
				`<path d="M15.5 45 Q17 53.5 29 52.5" fill="none" stroke=%q stroke-width="4.2" stroke-linecap="round"/>`+
				`<circle cx="31" cy="52.3" r="4" fill=%q/>`,
			inkHex, inkHex, inkHex, inkHex, inkHex)
	case "pen", "designer":
		return fmt.Sprintf(
			`<rect x="21" y="9" width="22" height="6.5" rx="2.4" fill=%q/>`+
				`<path d="M32 56 L19.5 35 L23 17.5 L41 17.5 L44.5 35 Z" fill=%q/>`+
				`<path d="M32 54 L32 37" stroke=%q stroke-width="3.2" stroke-linecap="round"/>`+
				`<circle cx="32" cy="34" r="4" fill=%q/>`,
			inkHex, inkHex, bgHex, bgHex)
	case "code", "frontend":
		return fmt.Sprintf(
			`<path d="M23 18 L10 32 L23 46 M41 18 L54 32 L41 46 M36 13 L28 51" fill="none" stroke=%q stroke-width="6.2" stroke-linecap="round" stroke-linejoin="round"/>`,
			inkHex)
	case "gear", "engineer", "backend":
		var b strings.Builder
		for _, deg := range []int{0, 45, 90, 135, 180, 225, 270, 315} {
			fmt.Fprintf(&b, `<rect x="27.8" y="8.5" width="8.4" height="11" rx="2" fill=%q transform="rotate(%d 32 32)"/>`, inkHex, deg)
		}
		fmt.Fprintf(&b, `<circle cx="32" cy="32" r="13.5" fill=%q/><circle cx="32" cy="32" r="5.6" fill=%q/>`, inkHex, bgHex)
		return b.String()
	case "wrench", "mechanic":
		return fmt.Sprintf(
			`<g transform="rotate(-45 32 32)">`+
				`<rect x="27.5" y="27" width="9" height="30" rx="4.5" fill=%q/>`+
				`<circle cx="32" cy="20" r="12.5" fill=%q/>`+
				`<rect x="27.8" y="5" width="8.4" height="15" rx="1.6" fill=%q/>`+
				`</g>`,
			inkHex, inkHex, bgHex)
	case "eye", "reviewer":
		return fmt.Sprintf(
			`<path d="M6 32 Q32 8 58 32 Q32 56 6 32 Z" fill=%q/>`+
				`<circle cx="32" cy="32" r="10.5" fill=%q/>`+
				`<circle cx="32" cy="32" r="5" fill=%q/>`,
			inkHex, bgHex, inkHex)
	case "check", "qa":
		return fmt.Sprintf(
			`<path d="M13 33.5 L26.5 47 L51.5 19" fill="none" stroke=%q stroke-width="8" stroke-linecap="round" stroke-linejoin="round"/>`,
			inkHex)
	case "doc", "docs":
		return fmt.Sprintf(
			`<path d="M17 8.5 H38.5 L49 19 V55.5 H17 Z" fill=%q/>`+
				`<path d="M38.5 8.5 V19 H49" fill=%q opacity="0.55"/>`+
				`<path d="M23.5 29 H42.5 M23.5 37 H42.5 M23.5 45 H35" stroke=%q stroke-width="3.6" stroke-linecap="round"/>`,
			inkHex, bgHex, bgHex)
	case "search", "investigator":
		return fmt.Sprintf(
			`<circle cx="27" cy="27" r="13" fill="none" stroke=%q stroke-width="6.2"/>`+
				`<path d="M37 37 L51 51" stroke=%q stroke-width="8.5" stroke-linecap="round"/>`,
			inkHex, inkHex)
	}
	return ""
}

func lucideGlyphPath(name string) string {
	if name == "" {
		return ""
	}
	for _, ic := range projectIcons {
		if ic.name == name {
			return ic.d
		}
	}
	switch name {
	case "terminal":
		return icTerminal
	case "file":
		return icFile
	case "pencil":
		return icPencil
	case "settings":
		return icSettings
	}
	return ""
}

func drawInitials(dst *image.NRGBA, text string, ink color.NRGBA) {
	if text == "" {
		text = "?"
	}
	face := basicfont.Face7x13
	tw := len(text) * 7
	th := 13
	small := image.NewNRGBA(image.Rect(0, 0, tw+2, th+2))
	d := &font.Drawer{
		Dst:  small,
		Src:  image.NewUniform(ink),
		Face: face,
		Dot:  fixed.P(1, 12),
	}
	d.DrawString(text)
	// Scale crisply into the center 56% of the disc.
	sz := dst.Bounds().Dx()
	targetH := sz * 52 / 100
	targetW := targetH * small.Bounds().Dx() / small.Bounds().Dy()
	if maxW := sz * 70 / 100; targetW > maxW {
		targetW = maxW
		targetH = targetW * small.Bounds().Dy() / small.Bounds().Dx()
	}
	x0 := (sz - targetW) / 2
	y0 := (sz - targetH) / 2
	xdraw.CatmullRom.Scale(dst, image.Rect(x0, y0, x0+targetW, y0+targetH), small, small.Bounds(), xdraw.Over, nil)
}

func faceInitials(title, name string) string {
	src := strings.TrimSpace(cmp.Or(title, name))
	if src == "" {
		return "?"
	}
	words := strings.FieldsFunc(src, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(words) >= 2 {
		r1 := []rune(words[0])
		r2 := []rune(words[1])
		return strings.ToUpper(string([]rune{r1[0], r2[0]}))
	}
	if len(words) == 1 {
		rs := []rune(words[0])
		if len(rs) >= 2 {
			return strings.ToUpper(string(rs[:2]))
		}
		return strings.ToUpper(string(rs[:1]))
	}
	return "?"
}

func parseHexColor(s string) color.NRGBA {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 && len(s) != 8 {
		return color.NRGBA{R: 0x35, G: 0x50, B: 0x5e, A: 0xff}
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.NRGBA{R: 0x35, G: 0x50, B: 0x5e, A: 0xff}
	}
	if len(s) == 6 {
		return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
	}
	return color.NRGBA{R: uint8(v >> 24), G: uint8(v >> 16), B: uint8(v >> 8), A: uint8(v)}
}

func faceInkColor(bg color.NRGBA) color.NRGBA {
	lum := (int(bg.R)*299 + int(bg.G)*587 + int(bg.B)*114) / 1000
	if lum >= 110 {
		return color.NRGBA{R: 0x16, G: 0x10, B: 0x0f, A: 0xff}
	}
	return color.NRGBA{R: 0xf2, G: 0xf2, B: 0xf2, A: 0xff}
}

func blendPixel(dst *image.NRGBA, x, y int, c color.NRGBA, cov float64) {
	sa := (float64(c.A) / 255) * cov
	if sa <= 0 {
		return
	}
	o := dst.PixOffset(x, y)
	da := float64(dst.Pix[o+3]) / 255
	oa := sa + da*(1-sa)
	if oa <= 0 {
		return
	}
	dst.Pix[o] = uint8(math.Round((float64(c.R)*sa + float64(dst.Pix[o])*da*(1-sa)) / oa))
	dst.Pix[o+1] = uint8(math.Round((float64(c.G)*sa + float64(dst.Pix[o+1])*da*(1-sa)) / oa))
	dst.Pix[o+2] = uint8(math.Round((float64(c.B)*sa + float64(dst.Pix[o+2])*da*(1-sa)) / oa))
	dst.Pix[o+3] = uint8(math.Round(oa * 255))
}

func clamp01(v float64) float64 { return clamp(v, 0, 1) }

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
