package agent

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// Popup is a menu or dialog an agent draws over its prompt and waits on:
// folder trust, an opt-in, a picker, a tip that wants Enter.
type Popup struct {
	Title string // its heading as shown
	Body  string // one line under the heading: its question, or its first line
	// Heading is every line of text above its options, Title first.
	Heading []string
	text    []string // the rows above its options, whole: Heading cuts wide gaps
	// Options are its answers in screen order, wrapped labels joined.
	Options []PopupOption
	Cursor  int // the highlighted option, -1 when none is
	// Sideways is a slider: Left and Right move its cursor, not Up and Down.
	Sideways bool
}

// PopupOption is one answer of a Popup.
type PopupOption struct {
	Label string
	// Key picks the option: pressed at once when Direct, else once the
	// cursor has moved onto it.
	Key    string
	Direct bool
	// Text is a row that opens a text field, such as "Type something.": no
	// button presses it.
	Text bool
}

// Key names, as gioui.org/io/key spells them.
const (
	keyEnter = "⏎"
	keySpace = "Space"
)

// popupStyle is how one agent draws its popups.
type popupStyle struct {
	cursors string // the glyphs that mark the highlighted row
	// numCursors are the glyphs that mark a numbered row, "" for cursors.
	numCursors string
	rules      string // the dashes of the full-width rule a popup starts below
	digits     bool   // a numbered row's digit picks it
	toggle     string // the key that ticks a checkbox the cursor is on
	// crop reads a dialog drawn over the transcript from the cursor's
	// column, as Codex centres some over old text.
	crop bool
}

var popupStyles = map[model.Provider]popupStyle{
	// The trust dialog ignores digits, but it is unnumbered.
	model.ProviderClaude: {cursors: "❯", rules: "─▔", digits: true},
	// Codex's numbers are not shortcuts.
	model.ProviderCodex: {cursors: "›>", toggle: keySpace, crop: true},
	// agy's sign-in menus ignore their numbers; arrows work everywhere.
	model.ProviderAntigravity: {cursors: ">›", numCursors: ">", rules: "─", toggle: keySpace},
}

var (
	numbered   = regexp.MustCompile(`^(\d{1,2})\.\s+(\S.*)$`)
	checkbox   = regexp.MustCompile(`^(?:\[[ xX✔✓]\]|[☐☑☒])\s`)
	textRow    = regexp.MustCompile(`(?i)^(?:type something|type to |tell (?:claude|codex|antigravity cli) what|(?:yes|no), and tell |write-in)|:$`)
	scrollMark = regexp.MustCompile(`^(?:[↑↓](?:\s+\d+ more)?|\[\d+-\d+ of \d+ items\]|⋯ \d+ more)$`)
	// hintStart is how a footer of key hints starts.
	hintStart  = regexp.MustCompile(`^(?:keyboard:\s*)?(?:press\s+)?(?:enter|esc|tab|space|↑/↓|↑|↓|←/→|ctrl\+\S+|shift\+\S+|\^\S|\? /|left/right|space/enter|[systkqnf] )`)
	submitVerb = regexp.MustCompile(`(?i)\benter\s+((?:save|submit|confirm)(?: all)?)\b`)
	pressEnter = regexp.MustCompile(`(?i)^press enter to (continue)$`)
	pressYN    = regexp.MustCompile(`(?i)^press y to (.+?) or n to (.+?)\.?$`)
	agyYN      = regexp.MustCompile(`^y (.+?) · n (.+?)(?: · esc .*)?$`)
)

// ReadPopup reads the popup at the bottom of agent p's screen g: its title,
// its options in screen order and how to pick each. Only rows below the
// popup's top rule, or its block of text, are read, and a list counts only
// with a footer of key hints under it, so transcript text that quotes a
// numbered list never reads as one.
func ReadPopup(p model.Provider, g vt.Grid) (*Popup, bool) {
	st, ok := popupStyles[p]
	if !ok || g.Rows == 0 {
		return nil, false
	}
	rows := make([][]rune, g.Rows)
	for y := range rows {
		rows[y] = []rune(rowText(g, y))
	}
	r := popupReader{st: st, rows: rows, cols: g.Cols}
	if pp := r.list(); pp != nil {
		return pp, true
	}
	if pp := r.slider(); pp != nil {
		return pp, true
	}
	if pp := r.keys(); pp != nil {
		return pp, true
	}
	return nil, false
}

type popupReader struct {
	st   popupStyle
	rows [][]rune // the screen, uncropped
	cols int
	view [][]rune // rows cropped at the cursor's column
	crop int      // the column view starts at
}

// row is cropped row y as a string.
func (r *popupReader) row(y int) string { return string(r.view[y]) }

func indentOf(s string) int { return len([]rune(s)) - len([]rune(strings.TrimLeft(s, " "))) }

func emptyRow(s string) bool { return strings.TrimSpace(s) == "" }

// fullRule reports a rule of the agent's dashes across the whole width.
func (r *popupReader) fullRule(y int) bool {
	row := r.rows[y]
	// why: agy rules off a user message at 60 columns; a popup's spans the pane.
	if r.st.rules == "" || len(row) < min(r.cols-1, 70) || row[0] == ' ' {
		return false
	}
	for _, c := range row {
		if !strings.ContainsRune(r.st.rules, c) {
			return false
		}
	}
	return true
}

// cursorsIn lists the columns of row y where a highlighted option starts:
// a cursor glyph then a space and text. Only the first glyph counts, after
// a box edge, unless the agent centres dialogs over its transcript.
func (r *popupReader) cursorsIn(y int) []int {
	row := r.rows[y]
	var out []int
	for x := 0; x+2 < len(row); x++ {
		// A dialog centred over the transcript may touch the text beside it.
		touch := r.st.crop && x+3 < len(row) && unicode.IsDigit(row[x+2]) && row[x+3] == '.'
		if strings.ContainsRune(r.st.cursors, row[x]) && row[x+1] == ' ' && (x == 0 || row[x-1] == ' ' || touch) {
			if t := strings.TrimSpace(string(row[x+1:])); t != "" {
				out = append(out, x)
			}
		}
		if !r.st.crop && row[x] != ' ' && row[x] != '│' && row[x] != '┃' {
			break
		}
	}
	return out
}

// list reads a list with a highlighted row, trying each cursor from the
// bottom up: the lowest that has a footer under it is the popup.
func (r *popupReader) list() *Popup {
	for y := len(r.rows) - 1; y >= 0; y-- {
		cs := r.cursorsIn(y)
		for i := len(cs) - 1; i >= 0; i-- {
			if pp := r.listAt(y, cs[i]); pp != nil {
				return pp
			}
		}
	}
	return nil
}

// optSpan is one option's rows: its first, and its last with wraps and notes.
type optSpan struct {
	first, last int
	label       string
	n           int // its number, 0 for none
}

func (r *popupReader) listAt(cy, cx int) *Popup {
	crop := 0
	if r.st.crop {
		crop = cx
	}
	r.view = make([][]rune, len(r.rows))
	for y, row := range r.rows {
		if len(row) > crop {
			r.view[y] = row[crop:]
		} else {
			r.view[y] = nil
		}
	}
	r.crop = crop
	cx -= crop
	head := r.row(cy)
	rest := strings.TrimLeft(string([]rune(head)[cx+1:]), " ")
	labelCol := len([]rune(head)) - len([]rune(rest))
	var opts []optSpan
	cursor := -1
	if m := numbered.FindStringSubmatch(rest); m != nil {
		if r.st.numCursors != "" && !strings.ContainsRune(r.st.numCursors, []rune(head)[cx]) {
			return nil // another agent's numbered menu
		}
		opts, cursor = r.numberedList(cy, labelCol)
	} else {
		opts, cursor = r.plainList(cy, labelCol)
	}
	if cursor < 0 || len(opts) == 0 || opts[0].n == 0 && len(opts) < 2 {
		return nil // a lone unnumbered row is a text field or a prompt
	}
	numeric := true
	for _, o := range opts {
		numeric = numeric && strings.TrimLeft(o.label, "0123456789") != o.label
	}
	if numeric {
		return nil // a document's line numbers under a line cursor
	}
	end := opts[len(opts)-1].last
	footer, ok := r.footerBelow(opts[0].first, end+1)
	if !ok {
		return nil
	}
	lines, text, ok := r.headingFrom(opts[0].first, r.st.rules == "─▔", footer != "")
	if !ok || len(lines) == 0 && r.st.rules != "─▔" || r.fieldAbove(opts[0].first) {
		return nil
	}
	pp := newPopup(lines, text, cursor)
	checks := false
	for _, o := range opts {
		po := PopupOption{Label: o.label, Key: keyEnter}
		switch {
		case textRow.MatchString(o.label):
			po.Text = true
		case checkbox.MatchString(o.label):
			checks = true
			if r.st.toggle != "" {
				po.Key = r.st.toggle
			}
		}
		if r.st.digits && o.n > 0 && !po.Text {
			po.Key, po.Direct = strconv.Itoa(o.n), true
		}
		pp.Options = append(pp.Options, po)
	}
	if checks && r.st.toggle != "" {
		if m := submitVerb.FindStringSubmatch(footer); m != nil {
			pp.Options = append(pp.Options, PopupOption{Label: capitalize(m[1]), Key: keyEnter, Direct: true})
		}
	}
	return pp
}

// numberedList reads the numbered rows around cursor row cy whose number
// sits in the cursor row's column, counting up by one; rows between them
// are wraps, notes or blank.
func (r *popupReader) numberedList(cy, numCol int) ([]optSpan, int) {
	num := func(y int) (int, string, bool) {
		s := r.row(y)
		if len([]rune(s)) <= numCol {
			return 0, "", false
		}
		pre := string([]rune(s)[:numCol])
		if t := strings.TrimSpace(pre); t != "" && !strings.ContainsAny(t, "↑↓"+r.st.cursors) || len([]rune(t)) > 1 {
			return 0, "", false
		}
		m := numbered.FindStringSubmatch(string([]rune(s)[numCol:]))
		if m == nil {
			return 0, "", false
		}
		n, _ := strconv.Atoi(m[1])
		return n, m[2], true
	}
	n0, _, ok := num(cy)
	if !ok {
		return nil, -1
	}
	start, n := cy, n0
	for y := cy - 1; y >= 0 && n > 1; y-- {
		if k, _, ok := num(y); ok {
			if k != n-1 {
				break
			}
			start, n = y, k
			continue
		}
		if s := r.row(y); !emptyRow(s) && indentOf(s) <= numCol || r.fullRule(y) {
			break
		}
	}
	var out []optSpan
	cursor := -1
	want := n
	for y := start; y < len(r.view); {
		k, label, ok := num(y)
		if !ok || k != want {
			break
		}
		sp := optSpan{first: y, last: y, n: k}
		if y == cy {
			cursor = len(out)
		}
		sp.label, sp.last = r.joinLabel(y, label, numCol)
		out = append(out, sp)
		want++
		// The next option may follow blank rows.
		next := sp.last + 1
		for next < len(r.view) && emptyRow(r.row(next)) {
			next++
		}
		if next >= len(r.view) {
			break
		}
		if k, _, ok := num(next); !ok || k != want {
			break
		}
		y = next
	}
	return out, cursor
}

// plainList reads the unnumbered rows around cursor row cy that start in
// the cursor row's label column, up to a blank row.
func (r *popupReader) plainList(cy, labelCol int) ([]optSpan, int) {
	glyphCol := labelCol - 2
	opt := func(y int) (string, bool) {
		s := r.row(y)
		if y == cy {
			return strings.TrimSpace(string([]rune(s)[labelCol:])), true
		}
		if emptyRow(s) || indentOf(s) != labelCol || glyphCol < 0 {
			return "", false
		}
		return strings.TrimSpace(s), true
	}
	inside := func(y int) bool { // a wrap, a note or a scroll mark
		s := r.row(y)
		return !emptyRow(s) && (indentOf(s) > labelCol || scrollMark.MatchString(strings.TrimSpace(s)))
	}
	start := cy
	for y := cy - 1; y >= 0; y-- {
		if _, ok := opt(y); ok {
			start = y
		} else if !inside(y) || r.fullRule(y) {
			break
		}
	}
	var out []optSpan
	cursor := -1
	for y := start; y < len(r.view); {
		label, ok := opt(y)
		if !ok {
			if inside(y) {
				y++
				continue
			}
			break
		}
		if scrollMark.MatchString(label) {
			y++
			continue
		}
		if y == cy {
			cursor = len(out)
		}
		sp := optSpan{first: y}
		sp.label, sp.last = r.joinLabel(y, label, labelCol)
		out = append(out, sp)
		y = sp.last + 1
	}
	return out, cursor
}

// joinLabel is an option's label from its first row y: up to a second
// column of description, and joined with the rows it wrapped onto when it
// ran to the right margin. last is its last row, notes under it included.
func (r *popupReader) joinLabel(y int, label string, col int) (string, int) {
	last := y
	box := checkbox.FindString(label)
	label = label[len(box):]
	described := false
	if i := strings.Index(label, "  "); i > 0 {
		label, described = strings.TrimSpace(label[:i]), true
	}
	wrapped := func(k int) bool { return !described && r.wraps(k-1, k) }
	for k := y + 1; k < len(r.view); k++ {
		s := r.row(k)
		if emptyRow(s) || r.fullRule(k) {
			break
		}
		// A wrap goes on in the label's column, or at the edge for agy.
		deeper := indentOf(s) > col || indentOf(s) == 0 && wrapped(k) && !strings.ContainsRune(r.st.cursors, []rune(s)[0])
		if !deeper || numbered.MatchString(strings.TrimSpace(s)) && indentOf(s) <= col+1 {
			break
		}
		if k == last+1 && wrapped(k) {
			label += " " + strings.TrimSpace(s)
		}
		last = k
	}
	return box + label, last
}

// wraps reports whether row y ran into the right margin, so row next goes
// on with it: next's first word would not have fit on y.
func (r *popupReader) wraps(y, next int) bool {
	w, _ := words(string(r.rows[next]))
	return len(w) > 0 && len(r.rows[y])+1+len([]rune(w[0])) > r.cols-1
}

// footerBelow finds the row of key hints under a list, from row y: past
// notes and blank rows, but not past a rule or a prompt, which mean the
// list is transcript, and with no rule under it either, as the prompt box
// of an agent drawing a popup is gone or above it. Claude Code's list may
// lose its footer off a short screen; with no rule under it, it is still
// the popup.
func (r *popupReader) footerBelow(first, y int) (string, bool) {
	for ; y < len(r.view); y++ {
		if r.fullRule(y) || r.composer(y) && r.crop <= 2 {
			return "", false
		}
		if f := strings.TrimSpace(r.row(y)); hintRow(f) {
			for k := y + 1; k < len(r.rows); k++ {
				if r.fullRule(k) {
					return "", false
				}
				// Codex draws a dialog over its transcript, its composer
				// below; text quoted in the transcript has none beside it.
				if r.composer(k) && !r.overText(first, y) {
					return "", false
				}
			}
			return f, true
		}
	}
	return "", r.st.rules == "─▔"
}

// fieldAbove reports a text field over the options on row first, such as
// Codex's "Rename › Review": a row that starts with a one-word label, then
// a cursor glyph and its text. The field owns Enter, so the list under it is
// not what a key would pick.
func (r *popupReader) fieldAbove(first int) bool {
	from, _ := r.dialogTop(first)
	for y := max(from, 0); y < first; y++ {
		row := []rune(strings.TrimSpace(string(r.rows[y])))
		x := 0
		for x < len(row) && unicode.IsLetter(row[x]) {
			x++
		}
		if x > 0 && x+3 < len(row) && row[x] == ' ' && strings.ContainsRune(r.st.cursors, row[x+1]) && row[x+2] == ' ' && row[x+3] != ' ' {
			return true
		}
	}
	return false
}

// composer reports Codex's prompt row on row y.
func (r *popupReader) composer(y int) bool {
	row := r.rows[y]
	return r.st.crop && len(row) > 1 && row[0] == '›' && row[1] == ' '
}

// overText reports a dialog cropped out of rows that hold other text left
// of it, past a gap: its own rows, from its heading over its first option's
// row first to row y.
func (r *popupReader) overText(first, y int) bool {
	from, _ := r.dialogTop(first)
	for k := max(from, 0); k <= y; k++ {
		n := len(r.rows[k]) - len(r.view[k])
		if n <= 0 || strings.TrimSpace(string(r.rows[k][:n])) == "" {
			continue
		}
		// A gap parts the dialog from the text under it; a list's "1. "
		// runs into its own heading.
		if r.rows[k][n-1] == ' ' || strings.HasPrefix(string(r.view[k]), "  ") {
			return true
		}
	}
	return false
}

// hintRow reports a footer of key hints, not a busy hint or a note.
func hintRow(s string) bool {
	low := strings.ToLower(strings.TrimLeft(s, " │┃"))
	if strings.HasPrefix(low, "esc to interrupt") || strings.HasPrefix(low, "? for shortcuts") || strings.HasPrefix(low, "press ctrl+c again") {
		return false
	}
	if !hintStart.MatchString(low) {
		return false
	}
	if c := low[0]; c >= 'a' && c <= 'z' && low[1] == ' ' {
		return strings.Contains(low, "·") // "s to use this session only · ..."
	}
	return strings.Contains(low, "·") || strings.Contains(low, "  ") ||
		strings.HasPrefix(low, "press ") || strings.HasPrefix(low, "keyboard:") || len(strings.Fields(low)) <= 3
}

// heading is the title and body of a popup whose first option is on row
// first: below the agent's full rule, or for agy the header over it, or
// the block of text above, up to two blank rows or a transcript line.
func (r *popupReader) heading(first int, needRule bool) (lines, text []string, ok bool) {
	return r.headingFrom(first, needRule, false)
}

// headingFrom is heading; screen lets Claude Code's popup with no rule
// over it count when its text starts at the top of the screen, as its
// onboarding does.
func (r *popupReader) headingFrom(first int, needRule, screen bool) (lines, text []string, ok bool) {
	from, top := r.dialogTop(first)
	if needRule && top < 0 && !(screen && from == 0) {
		return nil, nil, false // Claude Code draws every list under a rule
	}
	for y := from; y < first; y++ {
		if s := cutColumns(r.row(y)); s != "" && hasWord(s) {
			lines = append(lines, s)
		}
		if s := strings.TrimSpace(r.row(y)); s != "" {
			text = append(text, s)
		}
	}
	// agy names a tool prompt over its rule: "Command", "Question".
	if r.st.rules == "─" && top > 0 {
		if h := cutColumns(r.row(top - 1)); h != "" && !strings.HasPrefix(h, ">") && !r.fullRule(top-1) && hasWord(h) {
			lines = append([]string{h}, lines...)
			text = append([]string{h}, text...)
		}
	}
	return lines, text, true
}

// dialogTop is the first row of the popup whose first option is on row
// first, and its top rule's row, -1 when it has none.
func (r *popupReader) dialogTop(first int) (from, top int) {
	for y := first - 1; y >= 0; y-- {
		if r.fullRule(y) {
			return y + 1, y
		}
	}
	return r.blockTop(first), -1
}

// newPopup is a popup with heading lines: the first is its title, and its
// body is the question it ends on, else its second line.
func newPopup(lines, text []string, cursor int) *Popup {
	pp := &Popup{Heading: lines, text: text, Cursor: cursor}
	if len(lines) == 0 {
		return pp
	}
	pp.Title = lines[0]
	if q := lines[len(lines)-1]; len(lines) > 1 && strings.HasSuffix(q, "?") {
		pp.Body = q
	} else if len(lines) > 1 {
		pp.Body = lines[1]
	}
	return pp
}

// Ident is the popup's text without its cursor: the whole rows over its
// options, and its options. Two popups with one title, such as Codex's
// folder access for two folders, differ in it.
func (pp *Popup) Ident() string {
	var b strings.Builder
	for _, l := range pp.text {
		b.WriteString(l + "\n")
	}
	for _, o := range pp.Options {
		b.WriteString("- " + o.Label + "\n")
	}
	return b.String()
}

// blockTop is the first row of the text above row first: up past single
// blank rows, stopping at two, at a transcript bullet or at the top.
func (r *popupReader) blockTop(first int) int {
	y := first - 1
	for y >= 0 && emptyRow(r.row(y)) {
		y--
	}
	top := y + 1
	for ; y >= 0; y-- {
		s := strings.TrimSpace(r.row(y))
		if s == "" {
			if y == 0 || emptyRow(r.row(y-1)) {
				break
			}
			continue
		}
		// A transcript line starts at the left edge with a bullet; a dialog
		// centred over the transcript is read from its own column.
		edge := r.view[y]
		if r.crop <= 2 {
			edge = r.rows[y]
		}
		if len(edge) > 0 && strings.ContainsRune("•›■●⎿", edge[0]) {
			break
		}
		// The dialog's text starts two columns in from its cursor's.
		if row := r.rows[y]; r.crop > 2 && len(row) > r.crop+1 && (row[r.crop] != ' ' || row[r.crop+1] != ' ') {
			break // transcript text running under the dialog's column
		}
		top = y
	}
	return top
}

// cutColumns is s trimmed, up to a wide gap: text beside it is another
// column, or what a dialog is drawn over.
func cutColumns(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "   "); i > 0 {
		s = s[:i]
	}
	return s
}

func hasWord(s string) bool {
	return strings.ContainsFunc(s, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) })
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return string(unicode.ToUpper(r[0])) + string(r[1:])
}

// slider reads a scale of levels: Claude Code's ▲ under its rule of levels,
// agy's ◉ on its gauge. The level under the mark is the cursor.
func (r *popupReader) slider() *Popup {
	r.view = r.rows
	for y := len(r.rows) - 2; y >= 0; y-- {
		row := string(r.rows[y])
		mark := strings.IndexAny(row, "▲◉")
		if mark < 0 || !strings.ContainsAny(row, "─━") {
			continue
		}
		col := len([]rune(row[:mark]))
		rs := []rune(row)
		from, to := col, col
		for from > 0 && strings.ContainsRune("─━●◉○▲", rs[from-1]) {
			from--
		}
		for to+1 < len(rs) && strings.ContainsRune("─━●◉○▲", rs[to+1]) {
			to++
		}
		var levels []string
		var cols []int
		ws, wc := words(string(r.rows[y+1]))
		for i, w := range ws {
			if wc[i] >= from-3 && wc[i] <= to {
				levels, cols = append(levels, w), append(cols, wc[i])
			}
		}
		if len(levels) < 2 {
			return nil
		}
		if _, ok := r.footerBelow(y, y+2); !ok {
			return nil
		}
		lines, text, ok := r.heading(y, r.st.rules == "─▔")
		if !ok {
			return nil
		}
		pp := newPopup(lines, text, -1)
		pp.Sideways = true
		best := 1 << 30
		for i, l := range levels {
			pp.Options = append(pp.Options, PopupOption{Label: l, Key: keyEnter})
			if d := abs(cols[i] + len([]rune(l))/2 - col); d < best {
				best, pp.Cursor = d, i
			}
		}
		return pp
	}
	return nil
}

// words splits s into its words and their starting columns.
func words(s string) ([]string, []int) {
	var ws []string
	var cols []int
	rs := []rune(s)
	for x := 0; x < len(rs); {
		if rs[x] == ' ' {
			x++
			continue
		}
		start := x
		for x < len(rs) && rs[x] != ' ' {
			x++
		}
		ws = append(ws, string(rs[start:x]))
		cols = append(cols, start)
	}
	return ws, cols
}

// keys reads a popup with no list that a single key answers, on its
// bottom rows: "Press Enter to continue", "Press y to run or n to cancel",
// agy's "y open editor · n cancel".
func (r *popupReader) keys() *Popup {
	r.view = r.rows
	for y := len(r.rows) - 1; y >= 0; y-- {
		s := strings.TrimSpace(string(r.rows[y]))
		if s == "" || agyStrip(s) {
			continue
		}
		var opts []PopupOption
		if m := pressEnter.FindStringSubmatch(s); m != nil {
			opts = []PopupOption{{Label: capitalize(m[1]), Key: keyEnter, Direct: true}}
		} else if m := pressYN.FindStringSubmatch(s); m != nil {
			opts = []PopupOption{{Label: capitalize(m[1]), Key: "y", Direct: true}, {Label: capitalize(m[2]), Key: "n", Direct: true}}
		} else if m := agyYN.FindStringSubmatch(s); m != nil && r.st.rules == "─" {
			opts = []PopupOption{{Label: capitalize(m[1]), Key: "y", Direct: true}, {Label: capitalize(m[2]), Key: "n", Direct: true}}
		} else {
			return nil
		}
		lines, text, ok := r.heading(y, false)
		if !ok || len(lines) == 0 {
			return nil
		}
		pp := newPopup(lines, text, -1)
		pp.Options = opts
		return pp
	}
	return nil
}

// agyStrip reports agy's status strip on its bottom row: its mode, model
// and effort at the right edge, "esc to cancel" or a hint at the left.
func agyStrip(s string) bool {
	return strings.Contains(s, " · ") && (strings.HasPrefix(s, "auto · ") || strings.HasPrefix(s, "plan · ") ||
		strings.HasPrefix(s, "default · ") || strings.HasPrefix(s, "accept-edits · ") || strings.Contains(s, "      "))
}

// trustTitles are the titles of each agent's folder-trust prompt, the
// dialog it opens in a folder it has not trusted yet, across versions.
var trustTitles = map[model.Provider][]string{
	model.ProviderClaude:      {"Trust this folder?", "Accessing workspace:"},
	model.ProviderCodex:       {"Folder access"},
	model.ProviderAntigravity: {"Accessing workspace:"},
}

// TrustPopup is agent p's folder-trust prompt on screen g: its Body is the
// folder, its Options the agent's own answers.
func TrustPopup(p model.Provider, g vt.Grid) (*Popup, bool) {
	pp, ok := ReadPopup(p, g)
	if !ok || !slices.Contains(trustTitles[p], pp.Title) {
		return nil, false
	}
	return pp, true
}

// PopupRule is the ScreenTrace rule of a state read from a popup.
const PopupRule = "popup/title"

// WaitingPopup is the popup on agent p's screen g that no other path
// answers: not a question, which has its own reader, and not a permission
// prompt, whose first option is a Yes and another a No. A plan the
// screen rules catch first never reaches it.
func WaitingPopup(p model.Provider, g vt.Grid) (*Popup, bool) {
	pp, ok := ReadPopup(p, g)
	if !ok || ReadQuestion(p, g) != nil || permissionPrompt(p, pp) {
		return nil, false
	}
	return pp, true
}

// permissionPrompt reports a popup that asks Yes or No first, where
// Allow's key picks the Yes. Claude Code's Allow presses 1, so its Yes and
// No dialog with no digits, such as making auto mode the default, is a
// popup like any other.
func permissionPrompt(p model.Provider, pp *Popup) bool {
	if len(pp.Options) < 2 || !yesNo(pp.Options[0].Label, "yes") {
		return false
	}
	if p == model.ProviderClaude && pp.Options[0].Key != "1" {
		return false
	}
	for _, o := range pp.Options[1:] {
		if yesNo(o.Label, "no") {
			return true
		}
	}
	return false
}

// yesNo reports whether label starts with the word w.
func yesNo(label, w string) bool {
	low := strings.ToLower(label)
	return strings.HasPrefix(low, w) && (len(low) == len(w) || !unicode.IsLetter(rune(low[len(w)])))
}

// Find is the index of the one option a button can pick under label: not a
// text field, and no other option shows the same label. It is -1 otherwise.
func (pp *Popup) Find(label string) int {
	at := -1
	for i, o := range pp.Options {
		if o.Label == label {
			if at >= 0 || o.Text {
				return -1
			}
			at = i
		}
	}
	return at
}

// Next is the key that goes toward picking option i now, and whether it
// only moves the cursor. An option's own key picks it, unless the cursor
// sits on a text field, which would type a digit; with the cursor on the
// option its key confirms it; otherwise an arrow moves one row toward it.
func (pp *Popup) Next(i int) (k string, moves bool) {
	o := pp.Options[i]
	onText := pp.Cursor >= 0 && pp.Options[pp.Cursor].Text
	if pp.Cursor == i || pp.Cursor < 0 || o.Direct && !onText {
		return o.Key, false
	}
	switch {
	case pp.Sideways && i < pp.Cursor:
		return "←", true
	case pp.Sideways:
		return "→", true
	case i < pp.Cursor:
		return "↑", true
	}
	return "↓", true
}
