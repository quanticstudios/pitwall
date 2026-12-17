package vt

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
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
