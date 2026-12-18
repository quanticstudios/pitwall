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
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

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

func TestPaintSelReplaysOnlyUnchangedText(t *testing.T) {
	th := theme.Dark()
	var tr Transcript
	var sl widget.Selectable
	sl.SetText("hello")
	sl.Colors = []widget.TextColor{{End: 2, Color: th.Primary}}
	sl.Styles = []text.Style{{End: 2, Scale: 1}}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(200, 80))}
	st := tstyle{size: 14, c: th.Primary}
	draw := func() op.CallOp {
		call, _ := tr.paintSel(gtx, th.Shaper, &sl, st, th.Bg, sl.Text())
		return call
	}
	prev := draw()
	if draw() != prev {
		t.Fatal("unchanged text was recorded twice")
	}
	// All calls belong to one frame. A repaint must leave earlier calls intact.
	for _, change := range []struct {
		name  string
		apply func()
	}{
		{"color", func() { sl.Colors[0].Color.R++ }},
		{"style", func() { sl.Styles[0].Scale = 1.5 }},
		{"width", func() { gtx.Constraints = layout.Exact(image.Pt(100, 80)) }},
		{"theme", func() { st.c = th.Bg }},
		{"selection", func() { sl.SetCaret(0, 2) }},
	} {
		change.apply()
		next := draw()
		if next == prev || draw() != next {
			t.Fatalf("%s change should record once and then replay", change.name)
		}
		prev = next
	}
}

func TestPaintSelRecyclesAfterSkippedFrame(t *testing.T) {
	th := theme.Dark()
	var tr Transcript
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(200, 80))}
	draw := func(sl *widget.Selectable) op.CallOp {
		sl.SetText("hello")
		call, _ := tr.paintSel(gtx, th.Shaper, sl, tstyle{size: 14, c: th.Primary}, th.Bg, sl.Text())
		return call
	}
	nextFrame := func() {
		tr.frame++
		tr.paints.sweep(tr.frame)
	}
	var a, b, c widget.Selectable
	first := draw(&a)
	nextFrame()
	if draw(&b) == first {
		t.Fatal("recycled a buffer from the previous frame")
	}
	if draw(&a) != first {
		t.Fatal("did not replay the previous frame")
	}
	nextFrame()
	draw(&b)
	nextFrame()
	if draw(&c) != first {
		t.Fatal("did not reuse the skipped selectable's buffer")
	}
	if draw(&a) == first {
		t.Fatal("evicted selectable still refers to the reused buffer")
	}
}
