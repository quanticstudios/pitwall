package logs

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

// Token is a key FindTokens found: its bytes in the text, and its Kind,
// such as "GitHub token".
type Token struct {
	Start, End int
	Kind       string
}

// FindTokens finds the keys in s that have one of Redact's well-known
// shapes, in order and apart. It is stricter than Redact, which may hide
// too much: a name such as sk-learn-examples, a commit hash, a UUID, a
// path or a placeholder is no key.
func FindTokens(s string) []Token {
	low := strings.ToLower(s)
	var out []Token
	for _, p := range patterns {
		if p.kind == "" || !slices.ContainsFunc(p.words, func(w string) bool { return strings.Contains(low, w) }) {
			continue
		}
		for _, m := range p.re.FindAllStringIndex(s, -1) {
			t := Token{m[0], m[1], p.kind}
			switch {
			case p.ok != nil && !p.ok(s[t.Start:t.End]):
			case p.kind == "API key" && (strings.HasSuffix(s[:t.Start], "/") || strings.HasPrefix(s[t.End:], "/")): // a folder's name
			case slices.ContainsFunc(out, func(o Token) bool { return t.Start < o.End && o.Start < t.End }):
			default:
				out = append(out, t)
			}
		}
	}
	slices.SortFunc(out, func(a, b Token) int { return cmp.Compare(a.Start, b.Start) })
	return out
}

var (
	pemBody  = regexp.MustCompile(`[A-Za-z0-9+/=]{40}`)
	alnumRun = regexp.MustCompile(`[A-Za-z0-9]{16,}`)
	hashOnly = regexp.MustCompile(`^ts[-_][0-9a-f]+$`)
)

// keyBody reports whether a PEM block holds a key, not only its header,
// as source code that looks for one does.
func keyBody(s string) bool { return pemBody.MatchString(s) }

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

// longRun reports whether s holds 16 letters and digits in a row, both
// among them: random text, where a name has words.
func longRun(s string) bool {
	return slices.ContainsFunc(alnumRun.FindAllString(s, -1), func(r string) bool {
		return hasDigit(r) && strings.Trim(r, "0123456789") != ""
	})
}

func notHash(s string) bool { return hasDigit(s) && !hashOnly.MatchString(s) }
