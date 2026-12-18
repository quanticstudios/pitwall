package vt

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// fillRows writes a different text on every row, with a wide character and
// a colored blank, so moved rows are easy to tell apart.
func fillRows(e *Emulator) {
	for y := range e.Height() {
		_, _ = fmt.Fprintf(e, "\x1b[%d;1H\x1b[0mr%d中\x1b[41m \x1b[0mx", y+1, y)
	}
}

// TestLineMovesMatchCellCopy checks that IL, DL, SU and SD, which now rotate
// row headers when the scroll region spans every column, leave exactly the
// cells upstream's cell-by-cell copy does, blank rows included.
func TestLineMovesMatchCellCopy(t *testing.T) {
	const w, h = 8, 6
	for _, region := range []string{"", "\x1b[2;5r", "\x1b[?69h\x1b[2;7s\x1b[2;5r"} {
		for _, pen := range []string{"\x1b[0m", "\x1b[44m"} {
			for _, op := range []byte{'L', 'M', 'S', 'T'} {
				for _, row := range []int{1, 2, 4} {
					for _, n := range []int{1, 2, 9} {
						name := fmt.Sprintf("%q/%q/%c/row%d/n%d", region, pen, op, row, n)
						e := NewEmulator(w, h)
						fillRows(e)
						_, _ = e.WriteString(region + fmt.Sprintf("\x1b[%d;2H", row) + pen)

						s := e.scr
						ref := &uv.Buffer{Lines: make([]uv.Line, h)}
						for y, l := range s.buf.Lines {
							ref.Lines[y] = slices.Clone(l)
						}
						y, area := s.cur.Y, s.scroll
						inRegion := y >= area.Min.Y && y < area.Max.Y && s.cur.X >= area.Min.X && s.cur.X < area.Max.X
						switch op {
						case 'L':
							if inRegion {
								ref.InsertLineArea(y, n, s.blankCell(), area)
							}
						case 'M':
							if inRegion {
								ref.DeleteLineArea(y, n, s.blankCell(), area)
							}
						case 'S':
							ref.DeleteLineArea(area.Min.Y, n, s.blankCell(), area)
						case 'T':
							ref.InsertLineArea(area.Min.Y, n, s.blankCell(), area)
						}
						_, _ = fmt.Fprintf(e, "\x1b[%d%c", n, op)

						if !reflect.DeepEqual(s.buf.Lines, ref.Lines) {
							t.Errorf("%s: rows differ\n got %q\nwant %q", name, uv.Lines(s.buf.Lines).String(), uv.Lines(ref.Lines).String())
						}
						seen := map[*uv.Cell]bool{}
						for _, l := range s.buf.Lines {
							if seen[&l[0]] {
								t.Fatalf("%s: two rows share cells", name)
							}
							seen[&l[0]] = true
						}
					}
				}
			}
		}
	}
}

// TestScrollbackSink checks that a sink gets each main-screen line the
// scrollback would have kept, trimmed the same way and with its flags, while
// the scrollback itself stays empty, and that alt-screen scrolling never
// reaches it.
func TestScrollbackSink(t *testing.T) {
	const out = "a\x1b[41m \x1b[0m\r\nwrapped-over-the-margin\r\n中中中中中\r\n" +
		"\x1b[44m\x1b[2K\x1b[0m\r\n1\r\n2\r\n3\r\nkept\x1b[2J4\r\n5\r\n6\r\n7\r\n"
	want := NewEmulator(10, 3)
	_, _ = want.WriteString(out)

	got := NewEmulator(10, 3)
	var lines []uv.Line
	var flags []LineFlags
	sink := func(l uv.Line, f LineFlags) {
		if n := got.Scrollback().Len(); n != 0 {
			t.Fatalf("scrollback contains %d lines during sink callback", n)
		}
		lines = append(lines, slices.Clone(l))
		flags = append(flags, f)
	}
	got.SetScrollbackSink(sink)
	_, _ = got.WriteString(out)

	if n := got.Scrollback().Len(); n != 0 {
		t.Fatalf("scrollback kept %d lines with a sink", n)
	}
	if !reflect.DeepEqual(lines, want.Scrollback().Lines()) {
		t.Fatalf("sink lines:\n%q\nwant\n%q", lines, want.Scrollback().Lines())
	}
	if !reflect.DeepEqual(flags, want.Scrollback().Flags()) {
		t.Fatalf("sink flags %v, want %v", flags, want.Scrollback().Flags())
	}
	if !slices.Equal(termText(got), termText(want)) {
		t.Fatalf("screens differ: %q vs %q", termText(got), termText(want))
	}

	n := len(lines)
	_, _ = got.WriteString("\x1b[?1049h1\r\n2\r\n3\r\n4\r\n\x1b[2J\x1b[?1049l")
	if len(lines) != n {
		t.Fatalf("alt screen sent %d lines to the sink", len(lines)-n)
	}
	got.SetScrollbackSink(nil)
	_, _ = got.WriteString("wrapped-over-the-margin\r\n9\r\n10\r\n11\r\n")
	if len(lines) != n || got.Scrollback().Len() == 0 {
		t.Fatalf("after removing the sink: %d sink lines (want %d), scrollback %d", len(lines), n, got.Scrollback().Len())
	}
	buffered := slices.Clone(got.Scrollback().Lines())
	bufferedFlags := slices.Clone(got.Scrollback().Flags())
	got.SetScrollbackSink(sink)
	if !reflect.DeepEqual(lines[n:], buffered) || !slices.Equal(flags[n:], bufferedFlags) {
		t.Fatalf("drained %q %v, want %q %v", lines[n:], flags[n:], buffered, bufferedFlags)
	}
}

// TestAutoWrapMode checks DECAWM through every path that writes the modes:
// CSI ?7 l and h, a snapshot round trip and a reset.
func TestAutoWrapMode(t *testing.T) {
	row := func(e *Emulator, y int) string { return termText(e)[y] }

	e := NewEmulator(4, 2)
	_, _ = e.WriteString("\x1b[?7labcdef")
	if row(e, 0) != "abcf" || row(e, 1) != "    " {
		t.Fatalf("?7l: %q", termText(e))
	}

	data, err := e.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	r := NewEmulator(4, 2)
	if err := r.UnmarshalBinary(data); err != nil {
		t.Fatal(err)
	}
	_, _ = r.WriteString("\x1b[Hwxyz12")
	if row(r, 0) != "wxy2" || row(r, 1) != "    " {
		t.Fatalf("restored ?7l: %q", termText(r))
	}

	_, _ = r.WriteString("\x1b[?7h\x1b[Habcdef")
	if row(r, 0) != "abcd" || row(r, 1) != "ef  " {
		t.Fatalf("?7h: %q", termText(r))
	}

	_, _ = e.WriteString("\x1b[?7l\x1bcabcdef") // RIS resets the modes
	if row(e, 0) != "abcd" || row(e, 1) != "ef  " {
		t.Fatalf("after reset: %q", termText(e))
	}

	w := NewEmulator(4, 2)
	_, _ = w.WriteString("\x1b[?7l")
	if err := w.UnmarshalBinary(mustSnapshot(t, "\x1b[?7h")); err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("\x1b[Habcdef")
	if row(w, 0) != "abcd" || row(w, 1) != "ef  " {
		t.Fatalf("restored ?7h over ?7l: %q", termText(w))
	}
}

func mustSnapshot(t *testing.T, s string) []byte {
	t.Helper()
	e := NewEmulator(4, 2)
	_, _ = e.WriteString(s)
	data, err := e.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestWriteHotPathAllocs checks that the sequences a TUI repeats on every
// frame parse without allocating once the emulator is warm: non-ASCII text,
// DEC modes numbered 256 and up, and sequences no handler takes while no
// logger is set.
func TestWriteHotPathAllocs(t *testing.T) {
	for _, s := range []string{
		"\x1b[H─│⠼✳ é中 text",
		"\x1b[?2026h\x1b[?2026l\x1b[?2004h\x1b[?1004h\x1b[?1004l",
		"\x1b[5;7y", // CSI nobody handles
		"\x1b#9",    // ESC nobody handles
	} {
		e := NewEmulator(80, 24)
		_, _ = e.WriteString(s)
		if n := testing.AllocsPerRun(50, func() { _, _ = e.WriteString(s) }); n != 0 {
			t.Errorf("%q: %v allocs per write", s, n)
		}
	}
}

// TestGraphemeCacheCollisions writes more distinct characters than the
// grapheme cache holds, twice, so slots are reused, and checks every cell.
func TestGraphemeCacheCollisions(t *testing.T) {
	const w, h = 40, 20
	var want []string
	var b []rune
	for r := rune(0x4e00); len(b) < w/2*h; r += 7 {
		b = append(b, r)
	}
	for y := range h {
		want = append(want, string(b[y*w/2:(y+1)*w/2]))
	}
	e := NewEmulator(w, h)
	for range 2 {
		_, _ = e.WriteString("\x1b[H" + string(b))
	}
	for y, row := range want {
		got := ""
		for x := 0; x < w; x += 2 {
			got += e.CellAt(x, y).Content
		}
		if got != row {
			t.Fatalf("row %d: %q, want %q", y, got, row)
		}
	}
}

// TestDecMode checks that every number maps to the mode of that number.
func TestDecMode(t *testing.T) {
	for n := range 10000 {
		if m := decMode(n); m != ansi.DECMode(n) {
			t.Fatalf("decMode(%d) = %v", n, m)
		}
	}
}

// TestFillAreaMatchesCellByCell checks that Screen.FillArea leaves exactly
// the cells upstream's cell-by-cell fill does, for every span over rows of
// wide characters at both alignments, so wide characters cut at either edge
// are blanked the same way.
func TestFillAreaMatchesCellByCell(t *testing.T) {
	const w, h = 9, 2
	bg := &uv.Cell{Content: " ", Width: 1, Style: uv.Style{Bg: ansi.Red}}
	for _, c := range []*uv.Cell{nil, bg, {Content: "x", Width: 1}, {Content: "中", Width: 2}} {
		for x0 := 0; x0 <= w; x0++ {
			for x1 := x0; x1 <= w+1; x1++ {
				e := NewEmulator(w, h)
				_, _ = e.WriteString("中中中中a\r\nb中中中中")
				s := e.scr
				ref := &uv.Buffer{Lines: make([]uv.Line, h)}
				for y, l := range s.buf.Lines {
					ref.Lines[y] = slices.Clone(l)
				}
				area := uv.Rect(x0, 0, x1-x0, h)
				ref.FillArea(c, area)
				s.FillArea(c, area)
				if !reflect.DeepEqual(s.buf.Lines, ref.Lines) {
					t.Fatalf("cell %v, x %d..%d:\n got %q\nwant %q", c, x0, x1, uv.Lines(s.buf.Lines).String(), uv.Lines(ref.Lines).String())
				}
				for y := range h {
					if x1 > x0 && x0 < w && s.buf.Touched[y] == nil {
						t.Fatalf("x %d..%d: row %d not touched", x0, x1, y)
					}
				}
			}
		}
	}
}

// TestDisableTouched checks that an emulator that stops tracking touched
// lines reports none, yet ends with the same cells as one that tracks them,
// and still draws every row.
func TestDisableTouched(t *testing.T) {
	const out = "ab\x1b[41m\x1b[K中\r\n\x1b[0mx\x1b[2;1H\x1b[1Lline\x1b[?1049hal\x1b[2Jt\x1b[?1049lend"
	want := NewEmulator(8, 3)
	_, _ = want.WriteString(out)
	got := NewEmulator(8, 3)
	got.DisableTouched()
	_, _ = got.WriteString(out)
	if n := len(got.Touched()); n != 0 {
		t.Fatalf("%d touched lines after DisableTouched", n)
	}
	if !reflect.DeepEqual(got.scr.buf.Lines, want.scr.buf.Lines) {
		t.Fatalf("cells differ:\n got %q\nwant %q", uv.Lines(got.scr.buf.Lines).String(), uv.Lines(want.scr.buf.Lines).String())
	}
	drawn := uv.NewScreenBuffer(8, 3)
	got.Draw(drawn, drawn.Bounds())
	if s := drawn.String(); s != uv.Lines(want.scr.buf.Lines).String() {
		t.Fatalf("drew %q, want %q", s, uv.Lines(want.scr.buf.Lines).String())
	}
}
