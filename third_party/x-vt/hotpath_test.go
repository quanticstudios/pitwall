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
