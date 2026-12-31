package mdview

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SlashToken matches a /skill or /command at the start of a text.
var SlashToken = regexp.MustCompile(`^/[A-Za-z][\w:.-]*`)

// SkillRef is a /skill or /command token inside a plain span.
type SkillRef struct {
	Start, End int // byte offsets in the span
	Name       string
}

// isSkillTrail reports whether r is a valid right boundary for a /skill token:
// whitespace or trailing sentence/closing punctuation.
func isSkillTrail(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(".,;:!?)]}", r)
}

// SkillRefs returns every /skill or /command token in plain span t.
// A token matches SlashToken (/[A-Za-z][\w:.-]*), begins at the start of the
// paragraph (when prevOK) or after whitespace, and ends at the end of the
// paragraph, whitespace, or trailing sentence punctuation (checked against
// nextText when the token reaches the end of t). Slashes inside words, paths
// (a/b, docs/usage.md, /tmp/x) and URLs (https://x/y) do not match.
func SkillRefs(t string, prevOK bool, nextText string) []SkillRef {
	var out []SkillRef
	for pos := 0; pos < len(t); {
		idx := strings.IndexByte(t[pos:], '/')
		if idx < 0 {
			break
		}
		at := pos + idx
		leftOK := prevOK
		if at > 0 {
			prev, _ := utf8.DecodeLastRuneInString(t[:at])
			leftOK = unicode.IsSpace(prev)
		}
		if !leftOK {
			pos = at + 1
			continue
		}
		raw := SlashToken.FindString(t[at:])
		if raw == "" {
			pos = at + 1
			continue
		}
		rawEnd := at + len(raw)
		rightOK := true
		if rawEnd < len(t) {
			next, _ := utf8.DecodeRuneInString(t[rawEnd:])
			rightOK = isSkillTrail(next)
		} else if nextText != "" {
			next, _ := utf8.DecodeRuneInString(nextText)
			rightOK = isSkillTrail(next)
		}
		if !rightOK {
			pos = at + 1
			continue
		}
		cmd := strings.TrimRight(raw, ".:")
		if len(cmd) < 2 {
			pos = at + 1
			continue
		}
		out = append(out, SkillRef{Start: at, End: at + len(cmd), Name: cmd})
		pos = at + len(cmd)
	}
	return out
}

// NoBreak prevents UAX #14 line breaking inside a chip label (such as after /
// or - in "/ux-ui:ux-ui" or "/generate-html") by inserting a Word Joiner
// (U+2060) after characters that allow a break. The desktop's chip draws its name
// over the slot, and ctext maps the whole slot back to the original token.
func NoBreak(s string) string {
	const wj = "\u2060"
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i, r := range s {
		b.WriteRune(r)
		if i+utf8.RuneLen(r) < len(s) && (r == '/' || r == '-' || r == ':' || r == '.') {
			b.WriteString(wj)
		}
	}
	return b.String()
}

// MarkSkills makes each /skill or /command token in blocks' plain text a
// Skill span, and reports whether there is one.
func MarkSkills(blocks []Block) (found bool) {
	for i := range blocks {
		var out []Span
		spans, prevOK := blocks[i].Spans, true
		for j, s := range spans {
			last := 0
			if s == (Span{Text: s.Text}) {
				next := ""
				if j+1 < len(spans) {
					next = spans[j+1].Text
				}
				for _, r := range SkillRefs(s.Text, prevOK, next) {
					if r.Start > last {
						out = append(out, Span{Text: s.Text[last:r.Start]})
					}
					out, last, found = append(out, Span{Text: r.Name, Skill: true}), r.End, true
				}
			}
			if r, _ := utf8.DecodeLastRuneInString(s.Text); s.Text != "" {
				prevOK = unicode.IsSpace(r)
			}
			if s.Text = s.Text[last:]; s.Text != "" {
				out = append(out, s)
			}
		}
		blocks[i].Spans = out
	}
	return found
}
