package mdview

import (
	"os"
	"path/filepath"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
)

// TestForward: Back leaves a file Forward comes back to, at its scroll;
// a new link drops the files Forward had; Shift+Backspace goes forward.
func TestForward(t *testing.T) {
	rd := newReader(t, "[b](b.md) [c](c.md)\n\n"+longTail(), 400)
	dir := filepath.Dir(rd.v.Path())
	for _, n := range []string{"b.md", "c.md"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("# "+n+"\n\n"+longTail()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := rd.v.Path()
	rd.v.follow("b.md")
	rd.settle()
	rd.v.scroll = 120
	rd.frame()
	rd.v.Back()
	rd.settle()
	if rd.v.Path() != a || !rd.v.HasForward() {
		t.Fatalf("Back: at %s, forward %v", rd.v.Path(), rd.v.HasForward())
	}
	rd.r.Queue(key.Event{Name: key.NameDeleteBackward, Modifiers: key.ModShift, State: key.Press})
	rd.frame()
	if filepath.Base(rd.v.Path()) != "b.md" || rd.v.scroll != 120 || rd.v.HasForward() || !rd.v.HasBack() {
		t.Fatalf("Forward: at %s scroll %d, forward %v back %v", rd.v.Path(), rd.v.scroll, rd.v.HasForward(), rd.v.HasBack())
	}
	rd.v.Back()
	rd.v.follow("c.md")
	if rd.v.HasForward() {
		t.Errorf("a new link kept the forward files")
	}
}

// TestCopyPath: the header's Copy button copies the file's path.
func TestCopyPath(t *testing.T) {
	rd := newReader(t, "text\n", 400)
	// right to left: close, then copy (no OpenURL, so no open button)
	pad := rd.gtx.Dp(8)
	btn := 28
	x := 600 - pad - btn - rd.gtx.Dp(8) - btn/2
	click(&rd.r, f32.Pt(float32(x), 22))
	rd.frame()
	if _, got, ok := rd.r.WriteClipboard(); !ok || string(got) != rd.v.Path() {
		t.Errorf("copied %q (%v), want %q", got, ok, rd.v.Path())
	}
}
