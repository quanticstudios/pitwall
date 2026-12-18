package review

import (
	"unicode"
	"unicode/utf8"
)

// Pairs matches each deleted line to the added line it became: in a run
// of deleted lines followed by a run of added ones, the nth deleted line
// pairs with the nth added line. pairs[i] is line i's partner, -1 for none.
func Pairs(lines []Line) []int {
	pairs := make([]int, len(lines))
	for i := range pairs {
		pairs[i] = -1
	}
	for i := 0; i < len(lines); {
		if lines[i].Kind != '-' {
			i++
			continue
		}
		del := i
		for i < len(lines) && lines[i].Kind == '-' {
			i++
		}
		add := i
		for i < len(lines) && lines[i].Kind == '+' {
			i++
		}
		for n := 0; del+n < add && add+n < i; n++ {
			pairs[del+n], pairs[add+n] = add+n, del+n
		}
	}
	return pairs
}

// Split is rows as a side-by-side diff draws them: an added line paired
// with a deleted one moves onto that line's row, as its Pair, and every
// other row stays.
func Split(rows []Row, pairs []int) []Row {
	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		if r.Kind == 'l' && r.Line < len(pairs) {
			if p := pairs[r.Line]; p >= 0 {
				if p < r.Line { // an added line: drawn beside its partner
					continue
				}
				r.Pair = p
			}
		}
		out = append(out, r)
	}
	return out
}

// Span is a run of a line's runes, From to To exclusive, in columns.
type Span struct{ From, To int }

// maxWordTokens is how many tokens a line may have for Words to diff it:
// the table Words fills grows with the square.
const maxWordTokens = 256

// Words is what differs between deleted line a and added line b, word by
// word: the runs of a's runes not in b, and of b's not in a, by a longest
// common subsequence of their tokens. A token is a run of letters, digits
// and underscores, a run of spaces, or any other rune. Both are nil when
// the lines are the same, share no token, or either has over
// maxWordTokens tokens.
func Words(a, b string) (da, db []Span) {
	ta, tb := tokens(a), tokens(b)
	if ta == nil || tb == nil {
		return nil, nil
	}
	n, m := len(ta)-1, len(tb)-1
	// lcs[i*(m+1)+j] is the common length of ta[i:] and tb[j:].
	lcs := make([]uint16, (n+1)*(m+1))
	at := func(i, j int) uint16 { return lcs[i*(m+1)+j] }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			switch {
			case a[ta[i].at:ta[i+1].at] == b[tb[j].at:tb[j+1].at]:
				lcs[i*(m+1)+j] = at(i+1, j+1) + 1
			default:
				lcs[i*(m+1)+j] = max(at(i+1, j), at(i, j+1))
			}
		}
	}
	if common := int(at(0, 0)); common == 0 || common == n && common == m {
		return nil, nil
	}
	add := func(spans []Span, from, to int) []Span {
		if k := len(spans); k > 0 && spans[k-1].To == from {
			spans[k-1].To = to
			return spans
		}
		return append(spans, Span{from, to})
	}
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && a[ta[i].at:ta[i+1].at] == b[tb[j].at:tb[j+1].at]:
			i, j = i+1, j+1
		case j < m && (i == n || at(i, j+1) >= at(i+1, j)):
			db = add(db, tb[j].col, tb[j+1].col)
			j++
		default:
			da = add(da, ta[i].col, ta[i+1].col)
			i++
		}
	}
	return da, db
}

// tok is where a token starts in its line: a byte offset and a rune column.
type tok struct{ at, col int }

// tokens is where s's tokens start, then one more at its end. Nil when s
// has over maxWordTokens tokens.
func tokens(s string) []tok {
	out := []tok{}
	kind := func(r rune) int {
		switch {
		case r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
			return 1
		case unicode.IsSpace(r):
			return 2
		}
		return 0
	}
	prev, col := -1, 0
	for i, r := range s {
		k := kind(r)
		if k == 0 || k != prev {
			if len(out) == maxWordTokens {
				return nil
			}
			out = append(out, tok{i, col})
		}
		prev = k
		col++
	}
	return append(out, tok{len(s), utf8.RuneCountInString(s)})
}
