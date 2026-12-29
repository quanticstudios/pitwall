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

// TestFindSlash: "/" opens the find bar without typing itself into it,
// with or without a selection. Wayland and X11 send the key, then its
// text as an EditEvent to whatever holds the focus by then.
func TestFindSlash(t *testing.T) {
	// Shift: layouts where "/" is a shifted key
	for _, mods := range []key.Modifiers{0, key.ModShift} {
		for _, sel := range []bool{false, true} {
			rd := newReader(t, "Hello selectable world needle\n\n"+longTail(), 400)
			if sel {
				rd.selectFirst()
				rd.frame() // the reader hears the selection's keys a frame after the release
			}
			rd.r.Queue(key.Event{Name: "/", Modifiers: mods, State: key.Press}, key.EditEvent{Text: "/"})
			rd.frame()
			rd.frame()
			if !rd.v.find.on {
				t.Fatalf("selection %v, modifiers %v: / did not open the bar", sel, mods)
			}
			rd.r.Queue(key.EditEvent{Text: "abc"})
			rd.frame()
			if got := rd.v.find.ed.Text(); got != "abc" {
				t.Errorf("selection %v, modifiers %v: the bar holds %q after / and abc, want abc", sel, mods, got)
			}
		}
	}
}

// TestFindAfterSelect: Ctrl+F with a selection leaves the focus in the
// find bar, so typing goes there.
func TestFindAfterSelect(t *testing.T) {
	rd := newReader(t, "Hello selectable world needle\n\n"+longTail(), 400)
	rd.selectFirst()
	rd.frame() // the reader hears the selection's keys a frame after the release
	rd.r.Queue(key.Event{Name: "F", Modifiers: key.ModShortcut, State: key.Press})
	rd.frame()
	rd.frame()
	rd.r.Queue(key.EditEvent{Text: "abc"})
	rd.frame()
	if got := rd.v.find.ed.Text(); got != "abc" {
		t.Errorf("typed into the find bar after a selection: %q, want abc", got)
	}
}

// TestFindMarksOnce: the open bar hands the reader its matches each
// frame without building them again, and a new search rebuilds them.
func TestFindMarksOnce(t *testing.T) {
	doc := Parse([]byte("one needle\n\ntwo needle needle\n"))
	var f finder
	var d Doc
	f.on = true
	f.ed.SetText("needle")
	f.update(1, func(q string) []hit { return findAll(doc, q) })
	f.marks(&d)
	if n := testing.AllocsPerRun(20, func() { f.marks(&d) }); n != 0 {
		t.Errorf("marks allocates %v times a frame", n)
	}
	if len(d.marks[part{1, 0}]) != 2 {
		t.Fatalf("marks %v", d.marks)
	}
	f.ed.SetText("one")
	f.update(1, func(q string) []hit { return findAll(doc, q) })
	f.marks(&d)
	if len(d.marks) != 1 || len(d.marks[part{0, 0}]) != 1 {
		t.Errorf("after a new search: marks %v", d.marks)
	}
}

// typeText sends s as Gio's window does for typed text: an edit of the
// focused text's selection, then a caret after the new text.
func (rd *reader) typeText(s string) {
	sel := rd.r.EditorState().Selection.Range
	start := min(sel.Start, sel.End) + len([]rune(s))
	rd.r.Queue(key.EditEvent{Range: sel, Text: s}, key.SelectionEvent{Start: start, End: start})
}

// TestFindSlashReopen: "/" with an old search in the bar selects it, so
// typing replaces it, with or without a selection in the reader.
func TestFindSlashReopen(t *testing.T) {
	for _, sel := range []bool{false, true} {
		rd := newReader(t, "Hello selectable world needle\n\n"+longTail(), 400)
		slash := func() {
			rd.r.Queue(key.Event{Name: "/", State: key.Press})
			rd.typeText("/")
			rd.frame()
			rd.frame()
		}
		slash()
		rd.typeText("abc")
		rd.frame()
		rd.r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
		rd.frame()
		if sel {
			rd.selectFirst()
			rd.frame()
		}
		slash()
		rd.typeText("needle")
		rd.frame()
		if got := rd.v.find.ed.Text(); got != "needle" {
			t.Errorf("selection %v: / then needle over abc gives %q", sel, got)
		}
	}
}
