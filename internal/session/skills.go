package session

import (
	"slices"
	"strings"
	"unicode"

	"github.com/quanticstudios/pitwall/internal/model"
)

// CommandSpan is a slash command or skill token in a prompt that the
// provider will run: rune offsets [Start, End) in the text, the matched
// token without trailing sentence punctuation, and the canonical command
// Name.
type CommandSpan struct {
	Start, End int
	Token      string
	Name       string
}

// IsSkill reports whether c is a user, project, plugin or system skill
// rather than a built-in or terminal-only command.
func (c Command) IsSkill() bool {
	return !c.Terminal && (c.Source == "user" || c.Source == "project" || c.Source == "plugin" || c.Source == "system")
}

// leadingSlashOnly reports whether provider p runs a /skill only when it
// appears at the start of the prompt (verified on agy 1.5.20 and Claude
// Code 2.1.332). Mid-text /skill mentions for these providers are
// rewritten to the front on send.
func leadingSlashOnly(p model.Provider) bool {
	return p == "" || p == model.ProviderClaude || p == model.ProviderAntigravity
}

// CommandSpans returns every command or skill token in text that provider
// p will execute, either directly or after RewriteSkills.
func CommandSpans(p model.Provider, cmds []Command, text string) []CommandSpan {
	if len(cmds) == 0 || text == "" {
		return nil
	}
	r := []rune(text)
	first, hasFirst := firstRawWord(r)
	if !hasFirst {
		return nil
	}
	firstTok, firstEnd := trimPunct(first)
	startsSlash := isSlashToken(firstTok)

	if p == model.ProviderCodex {
		// Codex 0.172.0 runs leading /built-in commands and $skill
		// anywhere in the prompt, and treats /skill as plain text.
		if startsSlash {
			if c, ok := matchCommand(firstTok[1:], cmds, false); ok && !c.IsSkill() {
				return []CommandSpan{{Start: first.start, End: firstEnd, Token: firstTok, Name: c.Name}}
			}
		}
		var out []CommandSpan
		for _, w := range scanWords(r) {
			tok, end := trimPunct(w)
			if len(tok) > 1 && tok[0] == '$' {
				if c, ok := matchCommand(tok[1:], cmds, true); ok {
					out = append(out, CommandSpan{Start: w.start, End: end, Token: tok, Name: c.Name})
				}
			}
		}
		return out
	}

	if startsSlash {
		c, ok := matchCommand(firstTok[1:], cmds, false)
		if !ok {
			return nil
		}
		out := []CommandSpan{{Start: first.start, End: firstEnd, Token: firstTok, Name: c.Name}}
		if !c.IsSkill() || !leadingSlashOnly(p) {
			return out
		}
		// Both agy and Claude Code's TUI stack contiguous leading /skills.
		prevEnd := first.end
		for _, w := range scanWords(r) {
			if w.start <= first.start {
				continue
			}
			if !allSpace(r[prevEnd:w.start]) {
				break
			}
			tok, end := trimPunct(w)
			if !isSlashToken(tok) {
				break
			}
			sc, ok := matchCommand(tok[1:], cmds, true)
			if !ok {
				break
			}
			out = append(out, CommandSpan{Start: w.start, End: end, Token: tok, Name: sc.Name})
			prevEnd = w.end
		}
		return out
	}

	if !leadingSlashOnly(p) {
		return nil
	}
	var out []CommandSpan
	for _, w := range scanWords(r) {
		tok, end := trimPunct(w)
		if !isSlashToken(tok) {
			continue
		}
		if c, ok := matchCommand(tok[1:], cmds, true); ok {
			out = append(out, CommandSpan{Start: w.start, End: end, Token: tok, Name: c.Name})
		}
	}
	return out
}

// RewriteSkills rewrites text so mid-text /skill mentions run on
// providers that only recognize a /skill at the start of the prompt
// (Antigravity and Claude Code). It prepends each distinct mid-text skill
// as "/name " ahead of text, leaving the user's text otherwise unchanged.
// Prompts that already start with a /command, prompts with no mid-text
// skills, and Codex prompts (which natively run $skill anywhere) are
// returned unchanged.
func RewriteSkills(p model.Provider, cmds []Command, text string) string {
	if !leadingSlashOnly(p) || len(cmds) == 0 || text == "" {
		return text
	}
	r := []rune(text)
	first, hasFirst := firstRawWord(r)
	if !hasFirst {
		return text
	}
	if firstTok, _ := trimPunct(first); isSlashToken(firstTok) {
		return text
	}
	spans := CommandSpans(p, cmds, text)
	if len(spans) == 0 {
		return text
	}
	var prefix []string
	seen := map[string]bool{}
	for _, sp := range spans {
		key := strings.ToLower(sp.Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		prefix = append(prefix, "/"+sp.Name)
	}
	return strings.Join(prefix, " ") + " " + text
}

// AllowMidSlash reports whether a /word after prefix before (the text
// before the /word's rune index) should open the / skill menu for
// provider p. Codex uses $skill mid-draft; for leading-slash providers, a
// prompt that already begins with a /command only allows another /skill
// immediately after contiguous leading /skills (stacking), not later in
// prose where RewriteSkills leaves leading-command prompts untouched.
func AllowMidSlash(p model.Provider, cmds []Command, before string) bool {
	if !leadingSlashOnly(p) {
		return false
	}
	fields := strings.Fields(before)
	if len(fields) == 0 {
		return true
	}
	if !isSlashToken(trimPunctStr(fields[0])) {
		return true
	}
	for _, f := range fields {
		tok := trimPunctStr(f)
		if !isSlashToken(tok) {
			return false
		}
		if _, ok := matchCommand(tok[1:], cmds, true); !ok {
			return false
		}
	}
	return true
}

type wordSpan struct {
	start, end int
	raw        string
}

func firstRawWord(r []rune) (wordSpan, bool) {
	i := 0
	for i < len(r) && unicode.IsSpace(r[i]) {
		i++
	}
	if i >= len(r) {
		return wordSpan{}, false
	}
	s := i
	for i < len(r) && !unicode.IsSpace(r[i]) {
		i++
	}
	return wordSpan{start: s, end: i, raw: string(r[s:i])}, true
}

func isSlashToken(tok string) bool {
	return len(tok) > 1 && tok[0] == '/' && !strings.ContainsAny(tok[1:], "/\\")
}

func matchCommand(name string, cmds []Command, skillsOnly bool) (Command, bool) {
	if name == "" || strings.ContainsAny(name, "/\\") {
		return Command{}, false
	}
	for _, c := range cmds {
		if skillsOnly && !c.IsSkill() {
			continue
		}
		if strings.EqualFold(c.Name, name) || slices.ContainsFunc(c.Aliases, func(a string) bool { return strings.EqualFold(a, name) }) {
			return c, true
		}
	}
	return Command{}, false
}

const trailingPunct = ".,;:!?)]}"

func trimPunct(w wordSpan) (string, int) {
	end := w.end
	s := w.raw
	for len(s) > 0 && strings.ContainsRune(trailingPunct, rune(s[len(s)-1])) {
		s = s[:len(s)-1]
		end--
	}
	return s, end
}

func trimPunctStr(s string) string {
	for len(s) > 0 && strings.ContainsRune(trailingPunct, rune(s[len(s)-1])) {
		s = s[:len(s)-1]
	}
	return s
}

func allSpace(r []rune) bool {
	for _, c := range r {
		if !unicode.IsSpace(c) {
			return false
		}
	}
	return true
}

// scanWords yields whitespace-delimited words in r outside fenced code
// blocks, markdown blockquotes (which chatin's expanded quotes use), and
// balanced inline backtick spans.
func scanWords(r []rune) []wordSpan {
	var out []wordSpan
	var fenceChar rune
	fenceLen := 0
	atLineStart := true
	for i := 0; i < len(r); {
		if atLineStart {
			j := i
			spaces := 0
			for j < len(r) && r[j] == ' ' && spaces < 3 {
				j++
				spaces++
			}
			if fenceLen == 0 {
				if ch, n := fenceRun(r, j); n >= 3 && (ch == '~' || !lineHasRune(r, j+n, '`')) {
					fenceChar, fenceLen = ch, n
					i = nextLine(r, i)
					continue
				}
			} else {
				if ch, n := fenceRun(r, j); ch == fenceChar && n >= fenceLen && restOfLineSpace(r, j+n) {
					fenceChar, fenceLen = 0, 0
				}
				i = nextLine(r, i)
				continue
			}
			// Skip markdown blockquotes (including expanded assistant quotes).
			q := i
			for q < len(r) && (r[q] == ' ' || r[q] == '\t') {
				q++
			}
			if q < len(r) && r[q] == '>' {
				i = nextLine(r, i)
				continue
			}
			atLineStart = false
		}
		if r[i] == '\n' {
			i++
			atLineStart = true
			continue
		}
		if unicode.IsSpace(r[i]) {
			i++
			continue
		}
		s := i
		for i < len(r) && !unicode.IsSpace(r[i]) {
			if r[i] == '`' {
				n := 0
				for i+n < len(r) && r[i+n] == '`' {
					n++
				}
				if closeAt := findClosingTicks(r, i+n, n); closeAt >= 0 {
					if i > s {
						out = append(out, wordSpan{start: s, end: i, raw: string(r[s:i])})
					}
					i = closeAt + n
					// Consume any text glued to the closing backtick so it cannot look whitespace-preceded.
					for i < len(r) && !unicode.IsSpace(r[i]) && r[i] != '`' {
						i++
					}
					s = i
					continue
				}
				i += n
				continue
			}
			i++
		}
		if i > s {
			out = append(out, wordSpan{start: s, end: i, raw: string(r[s:i])})
		}
	}
	return out
}

func fenceRun(r []rune, i int) (rune, int) {
	if i >= len(r) || (r[i] != '`' && r[i] != '~') {
		return 0, 0
	}
	ch := r[i]
	n := 0
	for i+n < len(r) && r[i+n] == ch {
		n++
	}
	return ch, n
}

func lineHasRune(r []rune, i int, target rune) bool {
	for i < len(r) && r[i] != '\n' {
		if r[i] == target {
			return true
		}
		i++
	}
	return false
}

func restOfLineSpace(r []rune, i int) bool {
	for i < len(r) && r[i] != '\n' {
		if r[i] != ' ' && r[i] != '\t' && r[i] != '\r' {
			return false
		}
		i++
	}
	return true
}

func nextLine(r []rune, i int) int {
	for i < len(r) {
		if r[i] == '\n' {
			return i + 1
		}
		i++
	}
	return len(r)
}

func findClosingTicks(r []rune, from, n int) int {
	for i := from; i < len(r); i++ {
		if r[i] == '\n' && i+1 < len(r) && r[i+1] == '\n' {
			return -1
		}
		if r[i] != '`' {
			continue
		}
		run := 0
		for i+run < len(r) && r[i+run] == '`' {
			run++
		}
		if run == n {
			return i
		}
		i += run - 1
	}
	return -1
}
