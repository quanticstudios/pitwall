package mdview

import (
	"path/filepath"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestLightbox: a click on a flowchart opens it in the lightbox, the
// wheel zooms it, a drag pans it and Escape closes the lightbox, not the
// reader.
func TestLightbox(t *testing.T) {
	rd := newReader(t, "```mermaid\ngraph TD\nA --> B\nB --> C\n```\n", 500)
	p := rd.top(0).Add(f32.Pt(100, 40))
	click(&rd.r, p)
	rd.frame()
	rd.frame()
	if !rd.v.box.on || rd.v.box.block != 0 || rd.v.box.n != -1 {
		t.Fatalf("lightbox %+v", rd.v.box)
	}
	rd.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(300, 250), Scroll: f32.Pt(0, -120)})
	rd.frame()
	if rd.v.box.zoom <= 1 {
		t.Errorf("a wheel up left the zoom at %v", rd.v.box.zoom)
	}
	at := f32.Pt(300, 300)
	rd.r.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at.Add(f32.Pt(40, 10))},
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at.Add(f32.Pt(60, 20))},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at.Add(f32.Pt(60, 20))},
	)
	rd.frame()
	if rd.v.box.pan == (f32.Point{}) {
		t.Errorf("a drag did not pan")
	}
	rd.r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	rd.frame()
	if rd.v.box.on || !rd.v.On() {
		t.Errorf("Escape: lightbox %v, reader %v", rd.v.box.on, rd.v.On())
	}
}

// TestMermaidSource: a flowchart's source button shows it as code, and
// the reader measures it again.
func TestMermaidSource(t *testing.T) {
	rd := newReader(t, "```mermaid\ngraph TD\nA --> B\nB --> C\nC --> D\n```\n", 500)
	chart := rd.v.heights[0]
	col := float32(600) - 2*rd.top(0).X
	in := float32(rd.gtx.Dp(theme.SpaceXS))
	click(&rd.r, rd.top(0).Add(f32.Pt(col-in-10, in+10)))
	rd.frame()
	rd.frame()
	if !rd.v.d.source[0] || rd.v.heights[0] == chart {
		t.Fatalf("source %v, height %d then %d", rd.v.d.source[0], chart, rd.v.heights[0])
	}
}

func TestBoxSource(t *testing.T) {
	var v View
	v.path = filepath.Join(t.TempDir(), "doc.md")
	v.d.Set(Parse([]byte("![a](img/a.png) ![b](https://example.com/b.png)\n")))
	v.box.show(0, 0)
	if got, want := v.boxSource(), filepath.Join(filepath.Dir(v.path), "img", "a.png"); got != want {
		t.Errorf("local image: %q, want %q", got, want)
	}
	v.box.show(0, 1)
	if got := v.boxSource(); got != "https://example.com/b.png" {
		t.Errorf("remote image: %q", got)
	}
}

// TestLightboxHoldsKeys: while the lightbox is open, J and Ctrl+F do
// not reach the reader behind it.
func TestLightboxHoldsKeys(t *testing.T) {
	rd := newReader(t, "```mermaid\ngraph TD\nA --> B\nB --> C\n```\n\n"+longTail(), 500)
	click(&rd.r, rd.top(0).Add(f32.Pt(100, 40)))
	rd.frame()
	rd.frame()
	if !rd.v.box.on {
		t.Fatal("setup: the lightbox did not open")
	}
	rd.r.Queue(key.Event{Name: "J", State: key.Press}, key.Event{Name: "F", Modifiers: key.ModShortcut, State: key.Press})
	rd.frame()
	if rd.v.scroll != 0 || rd.v.find.on {
		t.Errorf("behind the lightbox: scroll %d, find bar %v", rd.v.scroll, rd.v.find.on)
	}
}
