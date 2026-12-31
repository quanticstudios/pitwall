package mobile

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// A /skill draws as a purple chip in the draft, in a message on its way
// and in one sent, as on the desktop; a path, a word the agent has no
// command for, and the word the caret is in stay text. With
// PITWALL_SLASH_SHOTS set it writes the frames as PNGs there.
func TestSkillChips(t *testing.T) {
	th := Theme()
	const w, h, scale = 400, 500, 2
	win, err := headless.NewWindow(w*scale, h*scale)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	draftFill, _ := th.Chip(th.Purple, th.SurfaceSecondary)
	sentFill, _ := th.Chip(th.Purple, bubbleFill(th))
	wayFill := color.NRGBA{R: 38, G: 47, B: 73, A: 255} // sentFill at 60%, as the GPU blends it
	for _, tc := range []struct {
		name, draft, sent, pending string
		caret                      int
		want                       color.NRGBA // the chip's fill
		chip                       bool
	}{
		{"draft", "/review lets get it done", "", "", 24, draftFill, true},
		{"draft-caret-after", "/review", "", "", 7, draftFill, true},
		{"draft-caret-before", "/review", "", "", 0, draftFill, true},
		{"draft-caret-in", "/review lets go", "", "", 3, draftFill, false},
		{"draft-unknown", "/nope lets go", "", "", 13, draftFill, false},
		{"sent", "", "/ux-ui:pro-design lets get it done", "", 0, sentFill, true},
		{"sent-markdown", "", "please run /review on `main.go`\n\n- one\n- /tmp/x", "", 0, sentFill, true},
		{"sent-path", "", "look at /tmp/x and a/b", "", 0, sentFill, false},
		{"pending", "", "", "/review lets get it done", 0, wayFill, true},
	} {
		c := newChat("p1")
		c.slashes.cmds = phoneCommands
		var es []flow.Entry
		if tc.sent != "" {
			es = append(es, flow.Entry{Seq: 1, Kind: flow.EntryUser, Text: tc.sent})
		}
		es = append(es, flow.Entry{Seq: 2, Kind: flow.EntryAssistant, Text: "On it."})
		c.reset(phone.Entries{Entries: es})
		if tc.pending != "" {
			c.data.Send(tc.pending).Sent = true
		}
		env := chatEnv{Online: true, Open: true, Tab: remote.Tab{Item: remote.Item{Pane: "p1", Agent: "claude", State: "completed", Tab: "skills"}, Send: true}}
		var r input.Router
		var ops op.Ops
		setDraft(&c.cmp.ed, tc.draft)
		c.cmp.ed.SetCaret(tc.caret, tc.caret)
		for i := range 4 {
			ops.Reset()
			c.layout(layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
				Constraints: layout.Exact(image.Pt(w*scale, h*scale)), Now: time.Unix(1e9+int64(i), 0)}, th, env)
			r.Frame(&ops)
			if tc.draft != "" {
				r.Source().Execute(key.FocusCmd{Tag: &c.cmp.ed})
			}
		}
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, w*scale, h*scale))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		n, caret := 0, 0 // caret: white pixels on the draft's line, where a chip alone has none
		for i := 0; i < len(img.Pix); i += 4 {
			d := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
			if d(img.Pix[i], tc.want.R) <= 2 && d(img.Pix[i+1], tc.want.G) <= 2 && d(img.Pix[i+2], tc.want.B) <= 2 {
				n++
			}
			if y := i / 4 / (w * scale); y > 815 && y < 875 && img.Pix[i] == th.Fg.R && img.Pix[i+1] == th.Fg.G && img.Pix[i+2] == th.Fg.B {
				caret++
			}
		}
		if got := n > 300; got != tc.chip {
			t.Errorf("%s: %d pixels of the chip's fill, want a chip %t", tc.name, n, tc.chip)
		}
		if tc.draft == "/review" && caret < 30 {
			t.Errorf("%s: %d pixels of the caret show", tc.name, caret)
		}
		if dir := os.Getenv("PITWALL_SLASH_SHOTS"); dir != "" {
			f, err := os.Create(filepath.Join(dir, "skill-"+tc.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, img)
			f.Close()
		}
	}
}
