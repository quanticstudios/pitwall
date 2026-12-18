package panel

import (
	"bytes"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestKeptTextDrawsTheSame: a frame that changed nothing draws what the
// frame before drew, and selecting a code block shows and goes.
func TestKeptTextDrawsTheSame(t *testing.T) {
	const w, h = 800, 600
	win, err := headless.NewWindow(w, h)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	th := theme.Dark()
	s := codeChat(3)
	var tr Transcript
	var ops op.Ops
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	shot := func() []byte {
		ops.Reset()
		tr.Layout(layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h)), Now: now}, th, s, false)
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}
	shot()
	first := shot()
	if !bytes.Equal(shot(), first) {
		t.Fatal("an unchanged frame drew differently")
	}
	code := ""
	for k, sl := range tr.sels {
		if strings.HasPrefix(sl.Text(), "func f0") && tr.selAt[k] == tr.frame {
			code = k
		}
	}
	if code == "" {
		t.Fatal("no code block drawn")
	}
	tr.span.a, tr.span.b = selPos{code, 0}, selPos{code, len([]rune(tr.sels[code].Text()))}
	if bytes.Equal(shot(), first) {
		t.Fatal("the selection did not show")
	}
	tr.span.a, tr.span.b = selPos{}, selPos{}
	if !bytes.Equal(shot(), first) {
		t.Fatal("the selection stayed")
	}
}
