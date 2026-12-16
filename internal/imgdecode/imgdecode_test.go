package imgdecode

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.NRGBA{R: 200, G: 80, B: 40, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDecodeAndFit(t *testing.T) {
	// Decode caps longest side to MaxSide; DecodeFit caps width to maxWidth too.
	wide := testPNG(t, 3000, 1500)
	img, err := Decode(wide, 0)
	if err != nil || img.Bounds().Size() != image.Pt(MaxSide, MaxSide/2) {
		t.Fatalf("Decode wide = (%v, %v), want %dx%d", img, err, MaxSide, MaxSide/2)
	}
	img, err = DecodeFit(wide, 480)
	if err != nil || img.Bounds().Size() != image.Pt(480, 240) {
		t.Fatalf("DecodeFit wide = (%v, %v), want 480x240", img, err)
	}

	// Tall image with narrow width still respects MaxSide.
	tall := testPNG(t, 200, 3000)
	img, err = DecodeFit(tall, 1280)
	if err != nil || img.Bounds().Dy() != MaxSide {
		t.Fatalf("DecodeFit tall = (%v, %v), want height %d", img, err, MaxSide)
	}

	// Header claiming more than MaxPixels is refused before full decode.
	b := testPNG(t, 1, 1)
	ihdr := b[8+8 : 8+8+13]
	binary.BigEndian.PutUint32(ihdr[0:], 10000)
	binary.BigEndian.PutUint32(ihdr[4:], 10000)
	binary.BigEndian.PutUint32(b[8+8+13:], crc32.ChecksumIEEE(b[8+4:8+8+13]))
	if _, err := Decode(b, 0); err == nil || !strings.Contains(err.Error(), "too many pixels") {
		t.Fatalf("huge PNG: %v, want pixel limit error", err)
	}

	// SVG respects width, scale(s) workaround, and safety checks.
	svg := []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" width="200" height="100" viewBox="0 0 20 10"><g transform="scale(2)"><rect width="10" height="5" fill="#2266cc"/></g></svg>`)
	img, err = DecodeFit(svg, 100)
	if err != nil || img.Bounds().Size() != image.Pt(100, 50) {
		t.Fatalf("SVG = (%v, %v), want 100x50", img, err)
	}
	unsafe := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><use href="#a"/></svg>`)
	if _, err := DecodeFit(unsafe, 100); err == nil || !strings.Contains(err.Error(), "SVG") {
		t.Fatalf("unsafe SVG = %v, want SVG error", err)
	}
	if _, err := Decode([]byte("not an image"), 0); err == nil {
		t.Fatal("garbage decoded without error")
	}
}
