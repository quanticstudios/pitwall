package vt

import (
	"context"
	"reflect"
	"testing"
)

func TestSearchContextAndASCII(t *testing.T) {
	for _, query := range []string{"error", "Error", "e", " ", "absent"} {
		text := "Error error ERROR in old output"
		f := NewFinder(query)
		want := f.Row(nil, 42, cellsOf(text))
		if got := f.asciiRow(nil, 42, text, len(text)); !reflect.DeepEqual(got, want) {
			t.Fatalf("ASCII %q: %v, want %v", query, got, want)
		}
	}
	e := New(80, 3, nil)
	feed(e, "漢字 error old\r\nASCII error old\r\nnew\r\nnew\r\nnew\r\n")
	s := e.(interface {
		SearchContext(context.Context, string, int) ([]SearchLine, bool)
	})
	got, more := s.SearchContext(context.Background(), "error", 10)
	if len(got) != 2 || more || got[0].Match.Col != 5 || got[0].Text != "漢字 error old" || got[1].Text != "ASCII error old" {
		t.Fatalf("excerpts %+v more=%v", got, more)
	}
	want, _ := e.Search("error", 10)
	for i, l := range got {
		if l.Match != want[i] {
			t.Errorf("match %+v, want %+v", l.Match, want[i])
		}
	}
	feed(e, "\x1b[?1049hfullscreen app")
	got, _ = s.SearchContext(context.Background(), "error", 10)
	if len(got) != 2 || !got[0].Hidden || !got[1].Hidden {
		t.Fatalf("hidden history %+v", got)
	}
	if local, _ := e.Search("error", 10); len(local) != 0 {
		t.Fatal("pane find searched behind the alternate screen")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, _ := s.SearchContext(ctx, "error", 10); len(got) != 0 {
		t.Fatal("cancelled query returned matches")
	}
}

// eAcute is e and a combining acute accent: one cell, two runes.
var eAcute = "e" + string(rune(0x301))

// cellsOf lays s out as cells: CJK takes two columns, and a combining accent
// joins the cell before it.
func cellsOf(s string) []Cell {
	var cells []Cell
	for _, r := range s {
		switch {
		case r == 0x301:
			cells[len(cells)-1].Content += string(r)
		case r >= 0x2e80:
			cells = append(cells, Cell{Content: string(r), Width: 2}, Cell{})
		default:
			cells = append(cells, Cell{Content: string(r), Width: 1})
		}
	}
	return cells
}

func TestFinderRow(t *testing.T) {
	type m = Match
	for _, tc := range []struct {
		text, query string
		want        []Match
	}{
		{"Error error ERROR", "error", []m{{7, 0, 5}, {7, 6, 5}, {7, 12, 5}}},
		{"Error error ERROR", "Error", []m{{7, 0, 5}}}, // a capital turns case on
		{"Error error ERROR", "ERR", []m{{7, 12, 3}}},
		{"aaaa", "aa", []m{{7, 0, 2}, {7, 2, 2}}}, // left to right, not overlapping
		{"漢字 error 漢字", "error", []m{{7, 5, 5}}},
		{"漢字 error 漢字", "字", []m{{7, 2, 2}, {7, 13, 2}}},
		{"漢字 error 漢字", "漢字", []m{{7, 0, 4}, {7, 11, 4}}},
		{"r 漢字", "r 漢", []m{{7, 0, 4}}},
		{"caf" + eAcute + " cafe", "cafe", []m{{7, 5, 4}}}, // not the first: its e has an accent
		{"caf" + eAcute + " cafe", "caf\u00e9", nil},       // a composed é is another string
		{"caf" + eAcute, "caf" + eAcute, []m{{7, 0, 4}}},
		{"ÉCOLE école", "école", []m{{7, 0, 5}, {7, 6, 5}}},
		{"anything", "", nil},
	} {
		got := NewFinder(tc.query).Row(nil, 7, cellsOf(tc.text))
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q in %q: %v, want %v", tc.query, tc.text, got, tc.want)
		}
	}
	// A cell with no content is a blank.
	if got := NewFinder("a b").Row(nil, 0, []Cell{{Content: "a", Width: 1}, {Width: 1}, {Content: "b", Width: 1}}); len(got) != 1 {
		t.Errorf("blank cell: %v", got)
	}
}

func TestSearch(t *testing.T) {
	e := New(10, 3, nil)
	feed(e, lines("L", 0, 6))
	// L0-L3 scrolled off; the screen shows L4, L5 and the cursor's row.
	if e.ScrollbackLen() != 4 || e.ScrollbackPushed() != 4 {
		t.Fatalf("history %d, pushed %d", e.ScrollbackLen(), e.ScrollbackPushed())
	}
	got, more := e.Search("l", 100)
	var lines []uint64
	for _, m := range got {
		lines = append(lines, m.Line)
	}
	if !reflect.DeepEqual(lines, []uint64{0, 1, 2, 3, 4, 5}) || more {
		t.Fatalf("lines %v, more %v", lines, more)
	}
	// Row y of SnapshotAt(off) shows line ScrollbackPushed()-off+y.
	for _, m := range got {
		off := max(0, 4-int(m.Line))
		g := e.SnapshotAt(off)
		y := int(m.Line) - (4 - off)
		if c := g.At(m.Col, y); c.Content != "L" {
			t.Errorf("match %v: row %d shows %q", m, y, screenText(g))
		}
	}

	got, more = e.Search("L", 4)
	if len(got) != 4 || got[0].Line != 2 || got[3].Line != 5 || !more {
		t.Fatalf("limit 4: %v, more %v", got, more)
	}
	if got, more = e.Search("L", 6); len(got) != 6 || more {
		t.Fatalf("limit 6: %v, more %v", got, more)
	}

	// New output scrolls lines off; their numbers stay.
	feed(e, "x\r\ny\r\n")
	if got, _ = e.Search("L5", 10); len(got) != 1 || got[0].Line != 5 {
		t.Fatalf("after scrolling: %v", got)
	}

	// The alt screen searches only itself.
	feed(e, "\x1b[?1049hL9 alt")
	if got, _ = e.Search("L", 10); !reflect.DeepEqual(got, []Match{{Line: e.ScrollbackPushed(), Col: 0, Cols: 1}}) {
		t.Fatalf("alt screen: %v", got)
	}
}

// TestSearchAfterReflow checks match numbers stay what ScrollbackPushed
// says after a resize rewraps history: narrowing makes more history rows
// than lines were ever pushed, and widening fewer. Row y of SnapshotAt(off)
// still shows line ScrollbackPushed()-off+y.
func TestSearchAfterReflow(t *testing.T) {
	e := New(10, 3, nil)
	feed(e, "L0-456789\r\nL1-456789\r\nL2-456789\r\nL3-456789\r\nL4")
	for _, w := range []int{5, 3, 10, 20} {
		e.Resize(w, 3)
		pushed, n := e.ScrollbackPushed(), e.ScrollbackLen()
		if uint64(n) > pushed {
			t.Fatalf("at %d cols: %d history rows, %d pushed", w, n, pushed)
		}
		got, _ := e.Search("L", 100)
		if len(got) != 5 {
			t.Fatalf("at %d cols: %v", w, got)
		}
		for _, m := range got {
			off := max(0, min(n, int(int64(pushed-m.Line))))
			g, y := e.SnapshotAt(off), int(int64(m.Line-pushed))+off
			if c := g.At(m.Col, y); c.Content != "L" {
				t.Errorf("at %d cols: match %v not at row %d of %q", w, m, y, screenText(g))
			}
		}
		for i := 1; i < len(got); i++ {
			if got[i].Line <= got[i-1].Line {
				t.Fatalf("at %d cols: lines out of order %v", w, got)
			}
		}
	}
}

// TestSearchAcrossWraps: a query that a soft wrap splits over two rows is
// found, on the row it starts on, with Cols running into the next row; a
// hard line break still splits it, on screen and in history.
func TestSearchAcrossWraps(t *testing.T) {
	e := New(10, 3, nil)
	// "https://example.com/x" wraps after 10 columns; "split" + CRLF + "here"
	// does not.
	feed(e, "https://example.com/x\r\nsplit\r\nhere\r\n")
	want := []Match{{Line: 0, Col: 0, Cols: 21}}
	if got, _ := e.Search("https://example.com/x", 10); !reflect.DeepEqual(got, want) {
		t.Fatalf("across the wrap: %v, want %v", got, want)
	}
	if got, _ := e.Search("ple.com", 10); !reflect.DeepEqual(got, []Match{{Line: 1, Col: 2, Cols: 7}}) {
		t.Fatalf("inside the second row: %v", got)
	}
	if got, _ := e.Search("example", 10); !reflect.DeepEqual(got, []Match{{Line: 0, Col: 8, Cols: 7}}) {
		t.Fatalf("over the first wrap: %v", got)
	}
	if got, _ := e.Search("splithere", 10); len(got) != 0 {
		t.Fatalf("across a line break: %v", got)
	}
	// Scrolled into history, packed as ASCII, it still matches.
	feed(e, "a\r\nb\r\nc\r\nd\r\n")
	if got, _ := e.Search("example", 10); !reflect.DeepEqual(got, []Match{{Line: 0, Col: 8, Cols: 7}}) {
		t.Fatalf("in history: %v", got)
	}

	// A styled row in history keeps cells; the wrap still joins.
	e = New(6, 2, nil)
	feed(e, "\x1b[1m漢字abcd\x1b[0mef\r\nx\r\ny\r\nz\r\n") // 漢字ab|cdef
	if got, _ := e.Search("bcd", 10); !reflect.DeepEqual(got, []Match{{Line: 0, Col: 5, Cols: 3}}) {
		t.Fatalf("styled history: %v", got)
	}
}

func TestFinderWrapped(t *testing.T) {
	f := NewFinder("abc")
	cells := cellsOf("xxab" + "cxxabc")
	// The row is 4 cells; the rest is the row it wraps into.
	got := f.Wrapped(nil, 3, cells, 4)
	if want := []Match{{Line: 3, Col: 2, Cols: 3}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("wrapped: %v, want %v (a match starting in the next row is that row's)", got, want)
	}
}
