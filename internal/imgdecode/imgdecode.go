// Package imgdecode decodes raster images and SVGs under shared size and pixel
// limits, without UI dependencies so both the daemon and mdview can use it.
package imgdecode

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif" // the first frame
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"strings"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/quanticstudios/pitwall/internal/repoicon"
)

// Caps on what an image may cost.
const (
	MaxImageBytes = 20 << 20 // a local file
	MaxPixels     = 40e6     // decoded, before scaling
	MaxSide       = 2048     // longest side kept after decoding
)

var (
	svgStart      = regexp.MustCompile(`(?s)^\s*(<\?xml[^>]*>\s*)?(<!--.*?-->\s*)*(<!DOCTYPE[^>]*>\s*)?<svg\b`)
	oneScale      = regexp.MustCompile(`scale\(\s*([-+0-9.eE]+)\s*\)`)
	svgDims       = regexp.MustCompile(`(?s)<svg\b[^>]*`)
	svgWidthAttr  = regexp.MustCompile(`(?i)(?:^|\s)width\s*=\s*["']([^"']*)["']`)
	svgHeightAttr = regexp.MustCompile(`(?i)(?:^|\s)height\s*=\s*["']([^"']*)["']`)
)

// Decode decodes PNG, JPEG, GIF (its first frame), WebP or SVG bytes, refusing
// more than MaxPixels and scaling the longest side down to MaxSide (and SVGs
// down to svgWidth wide).
func Decode(b []byte, svgWidth int) (image.Image, error) {
	return decode(b, svgWidth, 0)
}

// DecodeFit decodes PNG, JPEG, GIF, WebP or SVG bytes, refusing more than
// MaxPixels and downscaling both width to maxWidth (when positive) and the
// longest side to MaxSide.
func DecodeFit(b []byte, maxWidth int) (image.Image, error) {
	return decode(b, maxWidth, maxWidth)
}

func decode(b []byte, svgWidth, maxWidth int) (image.Image, error) {
	if svgStart.Match(b) {
		return rasterSVG(b, svgWidth)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if float64(cfg.Width)*float64(cfg.Height) > MaxPixels {
		return nil, fmt.Errorf("%dx%d is too many pixels", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return downscale(img, maxWidth, MaxSide), nil
}

func downscale(img image.Image, maxWidth, maxSide int) image.Image {
	sz := img.Bounds().Size()
	w, h := sz.X, sz.Y
	if w <= 0 || h <= 0 {
		return img
	}
	if maxWidth > 0 && w > maxWidth {
		h = max(1, h*maxWidth/w)
		w = maxWidth
	}
	if maxSide > 0 && max(w, h) > maxSide {
		if h >= w {
			w = max(1, w*maxSide/h)
			h = maxSide
		} else {
			h = max(1, h*maxSide/w)
			w = maxSide
		}
	}
	if w == sz.X && h == sz.Y {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

// rasterSVG draws an SVG at its own size, scaled down to width and MaxSide.
//
// Adapted from internal/ui/sidebar/favicon.go: decodeSVG, which draws a
// fixed square.
func rasterSVG(b []byte, width int) (img image.Image, err error) {
	defer func() {
		if recover() != nil {
			img, err = nil, errors.New("SVG not drawn")
		}
	}()
	if err := repoicon.SVGSafe(b); err != nil {
		return nil, err
	}
	// workaround(oksvg be6e8873101c): it reads scale(s) as scale(s, 0).
	b = oneScale.ReplaceAll(b, []byte("scale(${1} ${1})"))
	icon, err := oksvg.ReadIconStream(bytes.NewReader(b), oksvg.IgnoreErrorMode)
	if err != nil || icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return nil, errors.New("SVG not drawn")
	}
	vb := icon.ViewBox
	w, h := vb.W, vb.H
	if ww, hh := svgSize(b); ww > 0 && hh > 0 {
		w, h = ww, hh
	}
	if width > 0 && w > float64(width) {
		w, h = float64(width), h*float64(width)/w
	}
	if s := float64(MaxSide) / max(w, h); s < 1 {
		w, h = w*s, h*s
	}
	if w*h > MaxPixels || w < 1 || h < 1 {
		return nil, errors.New("SVG not drawn")
	}
	iw, ih := int(w+0.5), int(h+0.5)
	// workaround(oksvg be6e8873101c): SetTarget moves by the viewBox's
	// origin in pixels, not in its own units; scale after moving.
	icon.Transform = rasterx.Identity.Scale(w/vb.W, h/vb.H).Translate(-vb.X, -vb.Y)
	dst := image.NewRGBA(image.Rect(0, 0, iw, ih))
	icon.Draw(rasterx.NewDasher(iw, ih, rasterx.NewScannerGV(iw, ih, dst, dst.Bounds())), 1)
	return dst, nil
}

// svgSize is the root element's width and height in pixels, 0 when it gives
// none or gives them in other units.
func svgSize(b []byte) (float64, float64) {
	tag := string(svgDims.Find(b))
	num := func(re *regexp.Regexp) float64 {
		m := re.FindStringSubmatch(tag)
		if m == nil {
			return 0
		}
		v := strings.TrimSuffix(m[1], "px")
		var f float64
		if _, err := fmt.Sscanf(v, "%g", &f); err != nil || strings.TrimLeft(v, "0123456789.") != "" {
			return 0
		}
		return f
	}
	return num(svgWidthAttr), num(svgHeightAttr)
}
