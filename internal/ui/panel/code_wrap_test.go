package panel

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestCodeBlockWrap: Wrap folds a long line inside the card, so the card
// grows taller; No wrap puts it back.
func TestCodeBlockWrap(t *testing.T) {
	s := codeReply("```go\nx := \"" + strings.Repeat("long ", 120) + "\"\ny := 2\nz := 3\n```\n")
	th := theme.Dark()
	var tr Transcript
	var ops op.Ops
	now := time.Now()
	frames := func() {
		for range 2 {
			transcriptFrame(&tr, th, s, &ops, now)
		}
	}
	frames()
	key := "a/0"
	flat := tr.list.Position.Length
	wk := tr.clicks["wrap:"+key]
	if wk == nil {
		t.Fatalf("the code block has no Wrap button; clicks %v", keys(tr.clicks))
	}
	wk.Click()
	frames()
	if got := tr.list.Position.Length; got <= flat {
		t.Fatalf("wrapped, the chat is %d px tall, want taller than %d", got, flat)
	}
	tr.clicks["wrap:"+key].Click()
	frames()
	if got := tr.list.Position.Length; got != flat {
		t.Fatalf("No wrap: the chat is %d px tall, want %d again", got, flat)
	}
}

// TestCodeBlockShot draws a numbered code block, wrapped and not, into
// PITWALL_UX1C_SHOTS when it is set, to look at.
func TestCodeBlockShot(t *testing.T) {
	dir := os.Getenv("PITWALL_UX1C_SHOTS")
	if dir == "" {
		t.Skip("PITWALL_UX1C_SHOTS not set")
	}
	src := "```go\nfunc main() {\n\tx := \"" + strings.Repeat("long ", 40) + "\"\n\tfmt.Println(x)\n\tfor i := range 3 {\n\t\tfmt.Println(i)\n\t}\n}\n```\n"
	for _, wrap := range []bool{false, true} {
		const w, h = 760, 360
		win, err := headless.NewWindow(w, h)
		if err != nil {
			t.Skip(err)
		}
		tr := &Transcript{Width: 720}
		var ops op.Ops
		s := codeReply(src)
		for i := range 4 {
			if i == 2 && wrap {
				tr.clicks["wrap:a/0"].Click()
			}
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h)), Now: time.Now()}
			tr.Layout(gtx, theme.Dark(), s, false)
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		win.Release()
		name := "code-nowrap.png"
		if wrap {
			name = "code-wrap.png"
		}
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, img)
		f.Close()
	}
}

// TestScrollShot draws a chat scrolled up while an approval waits: the
// scrollbar and the amber pill, into PITWALL_UX1C_SHOTS when it is set.
func TestScrollShot(t *testing.T) {
	dir := os.Getenv("PITWALL_UX1C_SHOTS")
	if dir == "" {
		t.Skip("PITWALL_UX1C_SHOTS not set")
	}
	const w, h = 900, 500
	win, err := headless.NewWindow(w, h)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	s := longChat(120)
	tr := &Transcript{Width: 600}
	var ops op.Ops
	for i := range 5 {
		if i == 2 {
			tr.page(key.NameHome, h)
			tr.page(key.NamePageDown, h)
		}
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h)), Now: time.Now()}
		tr.Layout(gtx, theme.Dark(), s, false)
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "scrolled.png"))
	if err != nil {
		t.Fatal(err)
	}
	png.Encode(f, img)
	f.Close()
}
