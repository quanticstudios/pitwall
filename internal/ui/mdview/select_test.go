package mdview

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// reader is a View open on a file of src, drawn 600 by h through a
// router, with what a test needs to point at its blocks.
type reader struct {
	t   *testing.T
	v   *View
	r   input.Router
	ops op.Ops
	gtx layout.Context
	th  *theme.Theme
}

func newReader(t *testing.T, src string, h int) *reader {
	t.Helper()
	p := filepath.Join(t.TempDir(), "doc.md")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	rd := &reader{t: t, v: &View{}, th: theme.Dark()}
	if err := rd.v.Open(p, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rd.v.Close)
	rd.gtx = layout.Context{Ops: &rd.ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(600, h)), Source: rd.r.Source()}
	rd.frame()
	return rd
}

func (rd *reader) frame() {
	rd.ops.Reset()
	rd.gtx.Now = rd.gtx.Now.Add(20 * time.Millisecond)
	rd.v.Keys(rd.gtx)
	rd.v.Layout(rd.gtx, rd.th)
	rd.r.Frame(&rd.ops)
}

// top is block i's top left on the window, the reader scrolled to 0.
func (rd *reader) top(i int) f32.Point {
	v := rd.v
	body := rd.gtx.Sp(v.d.size(rd.th))
	side := rd.gtx.Dp(theme.SpaceXL)
	col := min(600-2*side, body*36)
	y := rd.gtx.Dp(44) + 1 + rd.gtx.Dp(theme.SpaceXL) - v.scroll
	shown := v.d.shown()
	for k, j := range shown {
		if j == i {
			break
		}
		y += v.heights[j] + gap(v.d.blocks, j, shown[k+1], body)
	}
	return f32.Pt(float32((600-col)/2), float32(y))
}

// TestReaderSelects: a drag over a paragraph selects its text and Ctrl+C
// copies it; the reader's keys still scroll while that text has the
// focus; a code block is highlighted, and its Copy button copies the
// source with its tabs.
func TestReaderSelects(t *testing.T) {
	src := "Hello selectable world\n\n```go\nfunc main() {\n\tprintln(\"hi\")\n}\n```\n\n" + longTail()
	rd := newReader(t, src, 400)
	p := rd.top(0).Add(f32.Pt(2, 8))
	rd.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p.Add(f32.Pt(120, 0))},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p.Add(f32.Pt(120, 0))},
	)
	rd.frame()
	rd.frame()
	st := rd.v.d.sels[part{0, 0}]
	if st == nil || st.sl.SelectedText() == "" {
		t.Fatalf("a drag selected nothing")
	}
	sel := st.sl.SelectedText()
	rd.r.Queue(key.Event{Name: "C", Modifiers: key.ModShortcut, State: key.Press})
	rd.frame()
	if _, got, ok := rd.r.WriteClipboard(); !ok || string(got) != sel {
		t.Errorf("Ctrl+C copied %q (%v), want %q", got, ok, sel)
	}
	rd.r.Queue(key.Event{Name: "J", State: key.Press})
	rd.frame()
	if rd.v.scroll == 0 {
		t.Errorf("J did not scroll while the selection had the focus")
	}
	rd.r.Queue(key.Event{Name: key.NameHome, State: key.Press})
	rd.frame()

	cs := rd.v.d.sels[part{1, -1}]
	if cs == nil || len(cs.sl.Colors) == 0 {
		t.Fatalf("the go block is not highlighted")
	}
	b := rd.top(1)
	in := float32(rd.gtx.Dp(theme.SpaceXS))
	col := float32(600) - 2*b.X
	at := f32.Pt(b.X+col-in-8, b.Y+in+8)
	click(&rd.r, at)
	rd.frame()
	if _, got, ok := rd.r.WriteClipboard(); !ok || string(got) != "func main() {\n\tprintln(\"hi\")\n}" {
		t.Errorf("Copy copied %q (%v)", got, ok)
	}
}

func longTail() string {
	s := ""
	for range 60 {
		s += "More text to scroll past.\n\n"
	}
	return s
}

// selectFirst drags over block 0's first words so its text takes the focus.
func (rd *reader) selectFirst() {
	p := rd.top(0).Add(f32.Pt(2, 8))
	rd.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p.Add(f32.Pt(120, 0))},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p.Add(f32.Pt(120, 0))},
	)
	rd.frame()
	rd.frame()
	if rd.v.d.focused == nil {
		rd.t.Fatal("a drag did not give the text the focus")
	}
}

// TestReaderFocusTakeBack: when the selected text scrolls away the
// reader takes the focus back so J/K keep working, but when another
// widget (the palette, the sidebar) took the focus the reader leaves it.
func TestReaderFocusTakeBack(t *testing.T) {
	rd := newReader(t, "Hello selectable world\n\n"+longTail(), 400)
	rd.selectFirst()
	rd.r.Queue(key.Event{Name: key.NameEnd, State: key.Press})
	rd.frame()
	rd.frame()
	if !rd.gtx.Focused(&rd.v.tag) {
		t.Fatal("the reader did not take the focus back when the selection scrolled away")
	}

	rd = newReader(t, "Hello selectable world\n\n"+longTail(), 400)
	rd.selectFirst()
	var other int
	rd.gtx.Execute(key.FocusCmd{Tag: &other})
	for range 3 {
		rd.ops.Reset()
		rd.v.Keys(rd.gtx)
		rd.v.Layout(rd.gtx, rd.th)
		event.Op(rd.gtx.Ops, &other)
		for {
			if _, ok := rd.gtx.Event(key.FocusFilter{Target: &other}, key.Filter{Focus: &other, Name: "X"}); !ok {
				break
			}
		}
		rd.r.Frame(&rd.ops)
		if !rd.gtx.Focused(&other) {
			t.Fatalf("the reader took the focus from another widget (reader focused %v)", rd.gtx.Focused(&rd.v.tag))
		}
	}
}
