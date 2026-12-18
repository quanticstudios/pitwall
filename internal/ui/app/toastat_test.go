package app

import (
	"image"
	"testing"
)

// TestToastAt: the copy toast stays inside its pane when the pane is
// narrower or shorter than the toast.
func TestToastAt(t *testing.T) {
	for _, tc := range []struct {
		r    image.Rectangle
		box  image.Point
		want image.Point
	}{
		{image.Rect(100, 0, 500, 300), image.Pt(200, 30), image.Pt(200, 246)}, // centred, 24 up
		{image.Rect(100, 0, 220, 300), image.Pt(200, 30), image.Pt(100, 246)}, // narrow: from the left edge
		{image.Rect(0, 50, 400, 90), image.Pt(200, 30), image.Pt(100, 50)},    // short: from the top
	} {
		if got := toastAt(tc.r, tc.box, 24); got != tc.want {
			t.Errorf("toastAt(%v, %v) = %v, want %v", tc.r, tc.box, got, tc.want)
		}
	}
}
