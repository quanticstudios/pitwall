package mdview

import (
	"testing"

	"gioui.org/io/key"
)

func TestFindAll(t *testing.T) {
	doc := Parse([]byte("Needle and NEEDLE\n\n| a | needle |\n|-|-|\n\n```\nno\nneedle\n```\n"))
	hits := findAll(doc, "needle")
	want := []hit{{part{0, 0}, 0, 6}, {part{0, 0}, 11, 17}, {part{1, 2}, 0, 6}, {part{2, -1}, 3, 9}}
	if len(hits) != len(want) {
		t.Fatalf("hits %+v", hits)
	}
	for i := range want {
		if hits[i] != want[i] {
			t.Errorf("hit %d %+v, want %+v", i, hits[i], want[i])
		}
	}
	if findAll(doc, "") != nil {
		t.Errorf("an empty search found something")
	}
}

// TestFindBar: Ctrl+F opens the find bar, its text scrolls to the first
// match, Enter to the next, inside a closed fold too; Escape closes the
// bar and then the reader.
func TestFindBar(t *testing.T) {
	src := "needle at the top\n\n" + longTail() + "<details>\n<summary>More</summary>\n\nthe second needle\n\n</details>\n"
	rd := newReader(t, src, 400)
	rd.r.Queue(key.Event{Name: "F", Modifiers: key.ModShortcut, State: key.Press})
	rd.frame()
	if !rd.v.find.on {
		t.Fatal("Ctrl+F did not open the find bar")
	}
	rd.v.find.ed.SetText("needle")
	rd.frame()
	if len(rd.v.find.hits) != 2 || rd.v.scroll != 0 {
		t.Fatalf("hits %+v, scroll %d", rd.v.find.hits, rd.v.scroll)
	}
	rd.r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	rd.frame()
	rd.frame()
	last := len(rd.v.d.blocks) - 1
	if rd.v.find.cur != 1 || !rd.v.d.Shown(last) || rd.v.scroll == 0 {
		t.Errorf("Enter: current %d, fold shown %v, scroll %d", rd.v.find.cur, rd.v.d.Shown(last), rd.v.scroll)
	}
	rd.r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	rd.frame()
	if rd.v.find.on || !rd.v.On() {
		t.Errorf("Escape: find %v, reader %v", rd.v.find.on, rd.v.On())
	}
	rd.r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	rd.frame()
	if rd.v.On() {
		t.Errorf("a second Escape left the reader open")
	}
}
