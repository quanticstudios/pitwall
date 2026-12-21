package agent

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// Question is the current page of a terminal question, including its selection.
type Question struct {
	ID      string           `json:"id"`
	Prompt  string           `json:"prompt"`
	Options []QuestionOption `json:"options"`
	Multi   bool             `json:"multi"`
	Other   bool             `json:"other"`
	Submit  bool             `json:"submit"`

	Index       int               `json:"index,omitempty"`
	Total       int               `json:"total,omitempty"`
	Review      bool              `json:"review,omitempty"`
	Tabs        []QuestionTab     `json:"tabs,omitempty"`
	CanBack     bool              `json:"canBack,omitempty"`
	CanNext     bool              `json:"canNext,omitempty"`
	StepPrompt  string            `json:"-"`
	AllPrompts  []string          `json:"-"`
	ReviewAns   map[string]string `json:"-"`
	Cursor      int               `json:"-"`
	OtherIndex  int               `json:"-"`
	SubmitIndex int               `json:"-"`
	Notes       bool              `json:"-"`
	Draft       bool              `json:"-"`
	WriteIn     bool              `json:"-"`
	// Inline is whether Other takes typed text in place, as on Codex's
	// queued question pages, with no notes field behind Tab.
	Inline bool `json:"-"`
	// Chat is whether Other is Claude Code's "Chat about this" row, which
	// its preview layout offers in place of "Type something": Enter there
	// drops the question, and the answer goes in as a message.
	Chat bool `json:"-"`
	// TabBoxes is whether Tabs carried explicit unchecked/checked boxes
	// (☐/☒/☑), so Answered=false reliably means unanswered.
	TabBoxes bool `json:"-"`
}

// QuestionTab is one tab in a multi-question header bar.
type QuestionTab struct {
	Label    string `json:"label"`
	Answered bool   `json:"answered,omitempty"`
}

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Selected    bool   `json:"selected"`
}

var (
	optionColumns    = regexp.MustCompile(`\s{2,}`)
	previewAfterText = regexp.MustCompile(`(\S)\s{2,}[┌│└├┬┴┼─].*$`)
	codexHeaderRe    = regexp.MustCompile(`^Question\s+(\d+)/(\d+)(?:\s+\((\d+)\s+unanswered\))?`)
	agyHeaderRe      = regexp.MustCompile(`^Question\s+(\d+)/(\d+):\s*(.+)$`)
	ruleRowRe        = regexp.MustCompile(`^[─━-]{8,}$`)
	reviewRowRe      = regexp.MustCompile(`^(\S.*?):\s{2,}(\S.*)$`)
	codexQueuedRe    = regexp.MustCompile(`^\? (\d+ questions?)(?: · |$)`)
	codexPageRe      = regexp.MustCompile(`^\d+ of \d+$`)
)

// codexQueuedTitle is whether row is the title of Codex's panel of queued
// follow-up inputs, the messages and questions held until the turn ends.
func codexQueuedTitle(row string) bool {
	t := strings.TrimSpace(row)
	return t == "• Queued follow-up inputs" || t == "Queued follow-up inputs"
}

// CodexQueued reads the banner Codex 0.179 shows over its input box while
// questions it asked mid-turn wait for Shift+Left to open them, and returns
// how many there are, as "2 questions". A banner quoted in the transcript
// has more under it than the input box.
func CodexQueued(g vt.Grid) (string, bool) {
	rows := screenRows(g)
	for y := len(rows) - 1; y >= 2; y-- {
		if strings.TrimSpace(rows[y]) != "shift+← to answer" {
			continue
		}
		m := codexQueuedRe.FindStringSubmatch(strings.TrimSpace(rows[y-1]))
		if m == nil {
			return "", false
		}
		titled := false
		for i := y - 2; i >= 0 && !blank(rows[i]) && !titled; i-- {
			titled = codexQueuedTitle(rows[i])
		}
		if !titled {
			return "", false
		}
		// The next drawn row is the input box, the screen's last prompt glyph.
		for i, l := range rows[y+1:] {
			if blank(l) {
				continue
			}
			if !codexGlyph(l) || slices.ContainsFunc(rows[y+2+i:], codexGlyph) {
				return "", false
			}
			break
		}
		return m[1], true
	}
	return "", false
}

// codexQueuedPage finds the rows of the page Codex opens its queued
// questions on: the panel's title over an "enter submit … skip" footer that
// is the screen's last row.
func codexQueuedPage(rows []string) (header, end int, ok bool) {
	end = len(rows) - 1
	for end >= 0 && blank(rows[end]) {
		end--
	}
	if end < 0 {
		return 0, 0, false
	}
	if t := strings.TrimSpace(rows[end]); !strings.HasPrefix(t, "enter submit") || !strings.Contains(t, "skip") {
		return 0, 0, false
	}
	header = end - 1
	for header >= 0 && !codexQueuedTitle(rows[header]) {
		header--
	}
	return header, end, header >= 0
}

// CodexQueuedPage reports whether g shows a page of Codex's queued
// questions, whether ReadQuestion can read it or not (a free-text one).
func CodexQueuedPage(g vt.Grid) bool {
	_, _, ok := codexQueuedPage(screenRows(g))
	return ok
}

// readCodexQueuedQuestion reads the page Codex 0.179 opens its queued
// questions on: "1 of 2" over all but the last one, the question, its
// options and an Other row that takes typed text in place of its label,
// then a footer that is the screen's last row.
func readCodexQueuedQuestion(rows []string) *Question {
	header, end, ok := codexQueuedPage(rows)
	if !ok {
		return nil
	}
	opts := formOptions(rows[header+1 : end])
	if len(opts) == 0 {
		return nil
	}
	var prompt []string
	for _, l := range rows[header+1 : header+1+opts[0].row] {
		if t := strings.TrimSpace(l); t != "" {
			prompt = append(prompt, t)
		}
	}
	if len(prompt) == 0 {
		return nil
	}
	q := &Question{Cursor: -1, OtherIndex: len(opts) - 1, SubmitIndex: -1, Other: true, Inline: true, Total: 1}
	q.Prompt = strings.Join(prompt, "\n")
	if codexPageRe.MatchString(prompt[0]) {
		prompt = prompt[1:]
	}
	q.StepPrompt = cmp.Or(strings.Join(prompt, "\n"), q.Prompt)
	for i, o := range opts {
		if o.cursor {
			q.Cursor = i
		}
		if i == q.OtherIndex {
			q.Draft = o.label != "Other" // why: typing on Other replaces its label
			continue
		}
		label, desc, _ := strings.Cut(o.label, "  ")
		q.Options = append(q.Options, QuestionOption{Label: label, Description: strings.TrimSpace(desc)})
	}
	if q.Cursor < 0 {
		return nil
	}
	sum := sha256.Sum256([]byte(strings.Join(rows[header:end+1], "\n")))
	q.ID = fmt.Sprintf("%x", sum[:16])
	return q
}

// ReadQuestion reads Claude Code's, Codex's, or Antigravity's active terminal
// question page, never transcript lists.
func ReadQuestion(provider model.Provider, g vt.Grid) *Question {
	switch provider {
	case model.ProviderCodex:
		return readCodexQuestion(g)
	case model.ProviderAntigravity:
		return readAgyQuestion(g)
	case model.ProviderClaude:
		return readClaudeQuestion(g)
	default:
		return nil
	}
}

func readClaudeQuestion(g vt.Grid) *Question {
	rows := screenRows(g)
	header, end := -1, -1
	var tabs []QuestionTab
	var hasSubmit, tabBoxes, seenOpt bool
	for y, l := range rows {
		if t, sub, boxes, ok := claudeAskHeader(rows, y); ok {
			header, tabs, hasSubmit, tabBoxes, seenOpt = y, t, sub, boxes, false
			continue
		}
		if header >= 0 {
			if optionLine.MatchString(l) {
				seenOpt = true
			}
			if seenOpt && menuHint(l) {
				end = y
				break
			}
		}
	}
	if header >= 0 && end < 0 && reviewPage(rows[header:], hasSubmit) {
		end = len(rows)
	}
	if header < 0 || end < 0 {
		return nil
	}
	q := &Question{Cursor: -1, OtherIndex: -1, SubmitIndex: -1, Tabs: tabs, TabBoxes: tabBoxes}
	previewCol := previewBoxCol(rows[header:end])
	// A preview box taller than the options starts on the header row, so
	// the header and prompt rows lose it as the option rows do.
	headerLine := stripPreview(rows[header], previewCol)
	if len(q.Tabs) > 0 {
		q.Total = len(q.Tabs)
	} else {
		q.Total = 1
	}
	q.CanBack = strings.Contains(headerLine, "←") || hasSubmit || len(q.Tabs) > 1
	q.CanNext = strings.Contains(headerLine, "→") || hasSubmit || len(q.Tabs) > 1

	opts := formOptions(rows[header+1 : end])
	if len(opts) < 2 {
		return nil
	}
	for _, l := range rows[header+1+opts[len(opts)-1].row+1:] {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "❯") || strings.HasPrefix(t, "›") {
			return nil
		}
	}
	first := header + 1 + opts[0].row
	above := make([]string, 0, first-header-1)
	prompt := make([]string, 0, first-header-1)
	for _, l := range rows[header+1 : first] {
		l = stripPreview(l, previewCol)
		above = append(above, l)
		// why: Claude Code 2.1.332 draws a │ bar down the left of a question's text.
		prompt = append(prompt, strings.TrimPrefix(strings.TrimLeft(l, " "), "│ "))
	}
	q.Prompt = strings.TrimSpace(strings.Join(prompt, "\n"))
	if q.Prompt == "" {
		return nil
	}
	q.StepPrompt = q.Prompt
	if reviewPage(rows[header:end], hasSubmit) {
		q.Review = true
		q.Index = q.Total
		q.CanNext = false
		q.ReviewAns = parseClaudeReview(above)
	}
	footer := ""
	if end < len(rows) {
		footer = strings.Join(rows[end:min(len(rows), end+2)], " ")
	}
	editingOther := strings.Contains(footer, "ctrl+g to edit")
	for oi, o := range opts {
		label := strings.TrimSpace(stripPreview(o.label, previewCol))
		if label == "Chat about this" {
			break
		}
		selected := strings.HasPrefix(label, "[✔]") || strings.HasPrefix(label, "[✓]")
		if strings.HasPrefix(label, "[ ]") || selected {
			q.Multi = true
			label = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(label, "[ ]"), "[✔]"), "[✓]"))
		}
		i := len(q.Options)
		if strings.HasPrefix(label, "Type something") || (editingOther && o.cursor && oi == len(opts)-1) ||
			(editingOther && o.cursor && oi+1 < len(opts) && strings.TrimSpace(stripPreview(opts[oi+1].label, previewCol)) == "Chat about this") {
			q.Other = true
			q.OtherIndex = i
			if !strings.HasPrefix(label, "Type something") {
				q.Draft = true
			}
		} else {
			desc := claudeOptionDesc(rows, header+1+o.row, end, previewCol)
			q.Options = append(q.Options, QuestionOption{Label: label, Description: desc, Selected: selected})
		}
		if o.cursor {
			q.Cursor = i
		}
	}
	submitIdx := len(q.Options)
	if q.Other {
		submitIdx++
	}
	for _, l := range rows[first:end] {
		t := strings.TrimSpace(l)
		cur := false
		if rest, ok := strings.CutPrefix(t, "❯"); ok {
			cur = true
			t = strings.TrimSpace(rest)
		}
		if t == "Submit" || t == "Next" {
			q.Submit = true
			q.SubmitIndex = submitIdx
			if cur {
				q.Cursor = submitIdx
			}
		}
	}
	if !q.Other && !q.Multi && slices.ContainsFunc(rows[first:end], func(l string) bool { return strings.TrimSpace(l) == "Chat about this" }) {
		q.Other, q.Chat, q.OtherIndex = true, true, len(q.Options)
	}
	if q.Cursor < 0 {
		return nil
	}
	sum := sha256.Sum256([]byte(strings.Join(rows[header:end], "\n")))
	q.ID = fmt.Sprintf("%x", sum[:16])
	return q
}

func claudeOptionDesc(rows []string, optRow, end, previewCol int) string {
	next := optRow + 1
	if next >= end {
		return ""
	}
	raw := strings.TrimSpace(stripPreview(rows[next], previewCol))
	if raw == "" || optionLine.MatchString(rows[next]) || ruleRowRe.MatchString(raw) || raw == "Submit" || raw == "Next" ||
		strings.HasPrefix(raw, "❯") || raw == "Chat about this" || strings.HasPrefix(raw, "Notes:") {
		return ""
	}
	return raw
}

// previewBoxCol returns the leftmost rune column (>= 6) of a right-hand
// preview box border ("┌─" or "└─" after at least two spaces) in rows, or -1
// when the page has no preview box.
func previewBoxCol(rows []string) int {
	col := -1
	for _, l := range rows {
		for _, mark := range []string{"┌─", "└─"} {
			for off := 0; ; {
				i := strings.Index(l[off:], mark)
				if i < 0 {
					break
				}
				pos := off + i
				if pos >= 2 && l[pos-2:pos] == "  " {
					if c := utf8.RuneCountInString(l[:pos]); c >= 6 && (col < 0 || c < col) {
						col = c
					}
				}
				off = pos + len(mark)
			}
		}
	}
	return col
}

// stripPreview removes a right-hand preview box column from row l without
// stripping Claude Code 2.1.339's indented question quote bar ("  │ ...").
func stripPreview(l string, previewCol int) string {
	if previewCol < 0 {
		return l
	}
	indent := len(l) - len(strings.TrimLeft(l, " "))
	if indent >= previewCol && previewBoxRow(strings.TrimSpace(l)) {
		return ""
	}
	return previewAfterText.ReplaceAllString(l, "$1")
}

func previewBoxRow(t string) bool {
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "│") {
		return strings.HasSuffix(t, "│") && strings.Count(t, "│") == 2
	}
	r := []rune(t)[0]
	return strings.ContainsRune("┌└├┬┴┼─", r)
}

// claudeAskHeader recognizes Claude Code's AskUserQuestion header row:
//   - <=2.1.332: checkbox tabs containing ☐, ☒, or ☑
//   - 2.1.339+ single question: "Ask · <Header>" under a horizontal rule
//   - 2.1.339+ multi-question: "Ask  <Tab1>  <Tab2>  ...  Submit" under a rule
func claudeAskHeader(rows []string, y int) (tabs []QuestionTab, hasSubmit, boxes, ok bool) {
	headerLine := previewAfterText.ReplaceAllString(rows[y], "$1")
	if strings.ContainsAny(headerLine, "☐☒☑") {
		return parseClaudeTabs(headerLine), strings.Contains(headerLine, "Submit"), true, true
	}
	if !aboveIsRuleOrTop(rows, y) {
		return nil, false, false, false
	}
	raw := strings.TrimSpace(headerLine)
	hasRight := strings.HasSuffix(raw, "→")
	s := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "←"), "→"))
	if rest, cut := strings.CutPrefix(s, "Ask · "); cut {
		rest = strings.TrimSpace(rest)
		if rest == "" {
			return nil, false, false, false
		}
		parts := optionColumns.Split(rest, -1)
		sub := isSubmitTab(parts[len(parts)-1])
		if len(parts) >= 2 && (sub || hasRight) {
			end := len(parts)
			if sub {
				end--
			}
			tabs = parseAskTabs(parts[:end])
			return tabs, sub, false, len(tabs) > 0
		}
		return []QuestionTab{{Label: rest}}, false, false, true
	}
	parts := optionColumns.Split(s, -1)
	if len(parts) < 2 || parts[0] != "Ask" {
		return nil, false, false, false
	}
	if isSubmitTab(parts[len(parts)-1]) && len(parts) >= 3 {
		tabs = parseAskTabs(parts[1 : len(parts)-1])
		return tabs, true, false, len(tabs) > 0
	}
	if hasRight {
		tabs = parseAskTabs(parts[1:])
		return tabs, false, false, len(tabs) > 0
	}
	return nil, false, false, false
}

func aboveIsRuleOrTop(rows []string, y int) bool {
	for i := y - 1; i >= 0; i-- {
		t := strings.TrimSpace(rows[i])
		if t == "" {
			continue
		}
		return ruleRowRe.MatchString(t)
	}
	return true
}

func isSubmitTab(tok string) bool {
	tok = strings.TrimSpace(strings.Trim(tok, "✓✔☒☑ "))
	return tok == "Submit"
}

func parseAskTabs(parts []string) []QuestionTab {
	var tabs []QuestionTab
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		trimmed := strings.TrimSpace(strings.Trim(p, "✓✔☒☑ "))
		if trimmed == "" {
			continue
		}
		tabs = append(tabs, QuestionTab{Label: trimmed, Answered: trimmed != p})
	}
	return tabs
}

func parseClaudeTabs(line string) []QuestionTab {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "←")
	s = strings.TrimSuffix(s, "→")
	if i := strings.Index(s, "✔"); i >= 0 {
		s = s[:i]
	}
	var tabs []QuestionTab
	for s != "" {
		i := strings.IndexAny(s, "☐☒☑")
		if i < 0 {
			break
		}
		r := []rune(s[i:])[0]
		answered := r == '☒' || r == '☑'
		rest := s[i+len(string(r)):]
		next := strings.IndexAny(rest, "☐☒☑")
		label := rest
		if next >= 0 {
			label = rest[:next]
			s = rest[next:]
		} else {
			s = ""
		}
		if label = strings.TrimSpace(label); label != "" {
			tabs = append(tabs, QuestionTab{Label: label, Answered: answered})
		}
	}
	return tabs
}

// parseClaudeReview reads the answers on Claude Code's review page: "● <question>"
// over "→ <answer>" up to 2.1.339, keyed by question; "<header>:  <answer>"
// from 2.1.352, keyed by header, a long answer wrapping under its column.
func parseClaudeReview(rows []string) map[string]string {
	out := map[string]string{}
	curQ, lastKey := "", ""
	for _, l := range rows {
		t := strings.TrimSpace(l)
		if rest, ok := strings.CutPrefix(t, "● "); ok {
			curQ = strings.TrimSpace(rest)
		} else if rest, ok := strings.CutPrefix(t, "→ "); ok && curQ != "" {
			out[curQ] = strings.TrimSpace(rest)
			curQ = ""
		} else if m := reviewRowRe.FindStringSubmatch(t); m != nil && curQ == "" {
			lastKey = m[1]
			out[lastKey] = m[2]
		} else if lastKey != "" && t != "" && strings.HasPrefix(l, "   ") {
			out[lastKey] += " " + t
		} else {
			lastKey = ""
		}
	}
	return out
}

func readCodexQuestion(g vt.Grid) *Question {
	rows := screenRows(g)
	if q := readCodexQueuedQuestion(rows); q != nil {
		return q
	}
	header, end := -1, -1
	for y, l := range rows {
		if strings.HasPrefix(strings.TrimSpace(l), "Question ") {
			header = y
		}
		if header >= 0 && strings.Contains(l, "enter to submit") {
			end = y
			break
		}
	}
	if header < 0 || end < 0 {
		return nil
	}
	opts := formOptions(rows[header+1 : end])
	if len(opts) < 2 {
		return nil
	}
	for _, l := range rows[end+1:] {
		if strings.HasPrefix(strings.TrimSpace(l), "›") {
			return nil
		}
	}
	q := &Question{Cursor: -1, OtherIndex: -1, SubmitIndex: -1, Other: true, Notes: strings.Contains(rows[end], "clear notes")}
	if m := codexHeaderRe.FindStringSubmatch(strings.TrimSpace(rows[header])); m != nil {
		cur, _ := strconv.Atoi(m[1])
		total, _ := strconv.Atoi(m[2])
		if cur >= 1 && total >= cur {
			q.Index = cur - 1
			q.Total = total
			q.CanBack = q.Index > 0
			q.CanNext = q.Index < q.Total-1
		}
	}
	if q.Total == 0 {
		q.Total = 1
	}
	q.Prompt = strings.TrimSpace(strings.Join(rows[header:header+1+opts[0].row], "\n"))
	q.StepPrompt = strings.TrimSpace(strings.Join(rows[header+1:header+1+opts[0].row], "\n"))
	if q.StepPrompt == "" {
		q.StepPrompt = q.Prompt
	}
	for i, o := range opts {
		parts := optionColumns.Split(o.label, 2)
		label := parts[0]
		desc := ""
		if len(parts) > 1 {
			desc = strings.TrimSpace(parts[1])
		}
		if strings.HasPrefix(label, "None of the above") {
			q.OtherIndex = i
		} else {
			q.Options = append(q.Options, QuestionOption{Label: label, Description: desc})
		}
		if o.cursor {
			q.Cursor = i
		}
	}
	if q.Notes {
		for _, l := range rows[header:end] {
			t := strings.TrimSpace(l)
			if strings.HasPrefix(t, "› ") && optionLine.FindStringSubmatch(l) == nil && t != "› Add notes" {
				q.Draft = true
			}
		}
	}
	if q.Cursor < 0 || q.OtherIndex < 0 {
		return nil
	}
	sum := sha256.Sum256([]byte(strings.Join(rows[header:end+1], "\n")))
	q.ID = fmt.Sprintf("%x", sum[:16])
	return q
}

func readAgyQuestion(g vt.Grid) *Question {
	rows := screenRows(g)
	header, end := -1, -1
	var cur, total int
	var prompt string
	for y, l := range rows {
		if m := agyHeaderRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			c, _ := strconv.Atoi(m[1])
			tot, _ := strconv.Atoi(m[2])
			if c >= 1 && tot >= c {
				header, end = y, -1
				cur, total, prompt = c, tot, strings.TrimSpace(m[3])
			}
			continue
		}
		if header >= 0 && end < 0 {
			low := strings.ToLower(strings.TrimSpace(l))
			if strings.HasPrefix(low, "↑/↓ navigate") && (strings.Contains(low, "enter select") || strings.Contains(low, "enter submit")) {
				end = y
			} else if low == "enter submit · esc back" {
				end = y
			}
		}
	}
	if header < 0 || end < 0 {
		return nil
	}
	// A prompt below the footer means this question is old transcript, not active.
	for _, l := range rows[end+1:] {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "> ") {
			return nil
		}
	}
	opts := formOptions(rows[header+1 : end])
	if len(opts) < 2 {
		return nil
	}
	q := &Question{
		Prompt:      prompt,
		StepPrompt:  prompt,
		Index:       cur - 1,
		Total:       total,
		Cursor:      -1,
		OtherIndex:  -1,
		SubmitIndex: -1,
	}
	footer := rows[end]
	if strings.EqualFold(strings.TrimSpace(footer), "enter submit · esc back") {
		for _, l := range rows[header+1 : end] {
			if strings.TrimSpace(l) == "Your answer:" {
				q.WriteIn = true
				break
			}
		}
	}
	q.CanBack = strings.Contains(footer, "← Back")
	q.CanNext = strings.Contains(footer, "→ Next")

	// Collect all question prompts printed above the Question divider ("? ...").
	var all []string
	seenDivider := false
	for y := header - 1; y >= 0; y-- {
		t := strings.TrimSpace(rows[y])
		if t == "" || t == "Question" || ruleRowRe.MatchString(t) {
			if ruleRowRe.MatchString(t) {
				seenDivider = true
			}
			continue
		}
		if rest, ok := strings.CutPrefix(t, "? "); ok && (seenDivider || len(all) > 0) {
			all = append(all, strings.TrimSpace(rest))
			continue
		}
		if len(all) > 0 {
			break
		}
		if seenDivider {
			break
		}
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if len(all) == total {
		q.AllPrompts = all
	}

	for _, o := range opts {
		label := o.label
		selected := strings.HasPrefix(label, "[x]") || strings.HasPrefix(label, "[X]") || strings.HasPrefix(label, "[✔]") || strings.HasPrefix(label, "[✓]")
		if strings.HasPrefix(label, "[ ]") || selected {
			q.Multi = true
			label = strings.TrimSpace(label[3:])
		}
		i := len(q.Options)
		if strings.HasPrefix(label, "Write-in") {
			q.Other = true
			q.OtherIndex = i
		} else {
			q.Options = append(q.Options, QuestionOption{Label: label, Selected: selected})
		}
		if o.cursor {
			q.Cursor = i
		}
	}
	if q.Multi && !q.WriteIn {
		q.Submit = true
	}
	if q.Cursor < 0 {
		return nil
	}
	sum := sha256.Sum256([]byte(strings.Join(rows[header:end+1], "\n")))
	q.ID = fmt.Sprintf("%x", sum[:16])
	return q
}

// reviewPage reports whether rows (starting at the header row) show the review
// of a question's answers, which Claude Code draws without a menu hint when
// the pane is short; 2.1.330 says only "Review your answers", earlier ones
// "Ready to submit your answers?" as well.
func reviewPage(rows []string, hasSubmit bool) bool {
	page := strings.Join(rows, "\n")
	if strings.Contains(page, "Ready to submit your answers?") ||
		strings.Contains(page, "Review your answers") && strings.Contains(page, "Submit answers") {
		return true
	}
	if !hasSubmit || len(rows) < 2 {
		return false
	}
	opts := formOptions(rows[1:])
	if len(opts) != 2 || strings.TrimSpace(opts[0].label) != "Submit answers" || strings.TrimSpace(opts[1].label) != "Cancel" {
		return false
	}
	return len(parseClaudeReview(rows[1:1+opts[0].row])) > 0
}
