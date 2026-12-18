package mdview

import (
	"context"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestTipPlace(t *testing.T) {
	sz, box := image.Pt(80, 20), image.Pt(200, 30)
	cases := []struct {
		name               string
		left, right, below int
		want               image.Point
	}{
		{"room", -10, 400, 0, image.Pt(0, 24)},
		{"right edge", -100, 120, 0, image.Pt(-80, 24)},
		{"narrow column", -10, 120, 0, image.Pt(-10, 24)},
		{"bottom", -10, 400, 50, image.Pt(0, -34)},
		{"fits below", -10, 400, 80, image.Pt(0, 24)},
	}
	for _, c := range cases {
		if got := tipPlace(sz, box, c.left, c.right, c.below, 4); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestSidewaysGrab: dragging the bar's thumb from where it was taken
// moves it by the drag, without the thumb first jumping to center under
// the pointer.
func TestSidewaysGrab(t *testing.T) {
	th := theme.Dark()
	var s Sideways
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Source: r.Source()}
	const w, h, cw = 400, 100, 1600
	frame := func() {
		ops.Reset()
		s.Layout(gtx, th, w, h, cw, 0, op.CallOp{})
		r.Frame(&ops)
	}
	frame()
	thumb := max(gtx.Dp(theme.Space2XL), w*w/cw) // 100
	y := float32(h + 4)
	p := f32.Pt(5, y) // near the thumb's left end, at x 0
	r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
	)
	frame()
	if s.x != 0 {
		t.Fatalf("a press on the thumb moved it to %d", s.x)
	}
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p.Add(f32.Pt(30, 0))})
	frame()
	over, free := cw-w, w-thumb
	if want := 30 * over / free; s.x != want {
		t.Errorf("a 30 px drag scrolled to %d, want %d", s.x, want)
	}
}

// TestLinkNotes: a link the reader cannot follow says why in the header,
// and the note clears itself.
func TestLinkNotes(t *testing.T) {
	rd := newReader(t, "# Top\n\n[gone](#nowhere) [js](javascript:alert(1))\n", 400)
	rd.v.follow("#nowhere")
	rd.frame()
	if !strings.Contains(rd.v.note, "#nowhere") {
		t.Errorf("a missing heading: note %q", rd.v.note)
	}
	rd.v.follow("#top")
	rd.frame()
	rd.v.follow("javascript:alert(1)")
	if !strings.Contains(rd.v.note, "javascript:") {
		t.Errorf("an unsupported scheme: note %q", rd.v.note)
	}
	rd.frame()
	rd.gtx.Now = rd.gtx.Now.Add(noteFor)
	rd.frame()
	if rd.v.note != "" {
		t.Errorf("the note stayed: %q", rd.v.note)
	}
	rd.v.follow("javascript:alert(1)")
	rd.frame()
	if rd.v.note == "" {
		t.Errorf("the same note again did not show")
	}

	var phone View
	phone.Fetch = func(context.Context, string) ([]byte, error) { return []byte("x"), nil }
	phone.path = "/w/doc.md"
	phone.follow("notes.txt")
	if !strings.Contains(phone.note, "notes.txt") {
		t.Errorf("a file on the computer: note %q", phone.note)
	}
}

// TestLinkHover: the pointer on a link names it at the bottom left.
func TestLinkHover(t *testing.T) {
	rd := newReader(t, "[a link](https://example.com/page) and words\n", 400)
	p := rd.top(0).Add(f32.Pt(10, 8))
	rd.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	rd.frame()
	rd.frame()
	if rd.v.d.hover != "https://example.com/page" {
		t.Errorf("hover %q", rd.v.d.hover)
	}
	rd.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p.Add(f32.Pt(0, 200))})
	rd.frame()
	rd.frame()
	if rd.v.d.hover != "" {
		t.Errorf("hover stayed %q off the link", rd.v.d.hover)
	}
}

// TestStrike: struck text gets its line over the runes it covers.
func TestStrike(t *testing.T) {
	th := theme.Dark()
	var d Doc
	d.Select = true
	d.Set(Parse([]byte("keep ~~gone~~ kept\n")))
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(400, 1<<20)}}
	d.Layout(gtx, th)
	st := d.sels[part{0, 0}]
	if st == nil || len(st.strike) != 1 {
		t.Fatalf("strike runs: %+v", st)
	}
	r := st.strike[0]
	if got := string([]rune(st.txt)[r[0]:r[1]]); got != "gone" {
		t.Errorf("struck %q", got)
	}
	if rg := st.sl.Regions(r[0], r[1], nil); len(rg) == 0 {
		t.Errorf("no region to strike")
	}
}
