package review

import (
	"slices"
	"strings"
	"testing"
)

// mixed is a diff with a deleted pair, a deleted line with no partner, a
// lone addition and a deleted line replaced by two added ones.
func mixed() []Line {
	return []Line{
		{' ', 1, 1, "a"},
		{'-', 2, 0, "b"}, // pairs with 3
		{'-', 3, 0, "c"}, // no partner
		{'+', 0, 2, "B"},
		{' ', 4, 3, "d"},
		{'+', 0, 4, "e"}, // alone
		{'-', 5, 0, "f"}, // pairs with 7
		{'+', 0, 5, "F"},
		{'+', 0, 6, "G"}, // no partner
	}
}

// TestPairs pairs the nth deleted line of a run with the nth added line
// right after it, as a side-by-side diff lines them up.
func TestPairs(t *testing.T) {
	want := []int{-1, 3, -1, 1, -1, -1, 7, 6, -1}
	if got := Pairs(mixed()); !slices.Equal(got, want) {
		t.Errorf("pairs %v, want %v", got, want)
	}
}

// TestSplit puts each paired added line beside its deleted line, on that
// line's row, and keeps every other row.
func TestSplit(t *testing.T) {
	ls := mixed()
	rows := Split(Rows(ls, 3, nil), Pairs(ls))
	var got []string
	for _, r := range rows {
		s := string(r.Kind)
		if r.Kind == 'l' {
			s = ls[r.Line].Text
			if r.Pair > 0 {
				s += "|" + ls[r.Pair].Text
			}
		}
		got = append(got, s)
	}
	if want := "h a b|B c d e f|F G"; strings.Join(got, " ") != want {
		t.Errorf("split rows %q, want %q", strings.Join(got, " "), want)
	}
}

// TestWords marks the words that differ between a deleted line and the
// added one it became, in rune columns, and nothing when the lines share
// nothing or one is too long to diff.
func TestWords(t *testing.T) {
	for _, c := range []struct {
		a, b   string
		da, db []Span
	}{
		{"foo(a, b)", "foo(a, c)", []Span{{7, 8}}, []Span{{7, 8}}},
		{"héllo world", "héllo there", []Span{{6, 11}}, []Span{{6, 11}}},
		{"x := 1", "x := 1 + y", nil, []Span{{6, 10}}},
		{"a  b", "a b", []Span{{1, 3}}, []Span{{1, 2}}},
		{"abc", "xyz", nil, nil},   // nothing in common
		{"same", "same", nil, nil}, // nothing changed
		{"", "added", nil, nil},    // nothing in common
		{"old_name(x)", "new_name(x)", []Span{{0, 8}}, []Span{{0, 8}}},
	} {
		da, db := Words(c.a, c.b)
		if !slices.Equal(da, c.da) || !slices.Equal(db, c.db) {
			t.Errorf("Words(%q, %q) = %v %v, want %v %v", c.a, c.b, da, db, c.da, c.db)
		}
	}
	long := strings.Repeat("w ", maxWordTokens)
	if da, db := Words(long+"a", long+"b"); da != nil || db != nil {
		t.Errorf("a line over %d tokens got %v %v", maxWordTokens, da, db)
	}
}
