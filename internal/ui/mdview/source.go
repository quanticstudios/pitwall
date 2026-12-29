package mdview

import (
	"image"
	"image/color"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/charmbracelet/x/ansi"

	"github.com/quanticstudios/pitwall/internal/ui/syntax"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const (
	// tabStop is how many cells apart a tab's stops are.
	tabStop = 4
	// maxLex is how many runes of a file get colors.
	//
	// shortcut: a longer file is plain after this, lex by the screen if
	// files this long turn out to be read.
	maxLex = 4 << 20
	// maxCols is how much of one line is drawn. Past it an x no longer
	// fits a float32 to the pixel.
	//
	// shortcut: a longer line is cut on screen, wrap long lines if they
	// turn out to be read; find and copy take all of it.
	maxCols = 1 << 19
	// maxHits is how many matches find keeps.
	maxHits = 100_000
	// multiClick is the longest gap between the presses of a double click.
	multiClick = 400 * time.Millisecond
)

// source is a file as its numbered lines, made once off the window's
// goroutine and only read after. Offsets are bytes of text.
type source struct {
	text  string // its line ends as \n, no byte order mark
	lower string // text to find in, each byte where text has it
	lines []int32
	toks  []srcToken
	cols  int // the widest line, in cells
}

type srcToken struct {
	start, end int32
	kind       syntax.Kind
}

func newSource(path, text string) *source {
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	s := &source{text: text, lines: []int32{0}}
	for i := 0; ; {
		n := strings.IndexByte(text[i:], '\n')
		if n < 0 || i+n+1 == len(text) { // the last line's end starts no other
			break
		}
		i += n + 1
		s.lines = append(s.lines, int32(i))
	}
	for i := range s.lines {
		s.cols = max(s.cols, s.col(i, len(text)))
	}
	s.lower = strings.Map(func(r rune) rune {
		if l := unicode.ToLower(r); utf8.RuneLen(l) == utf8.RuneLen(r) {
			return l
		}
		return r
	}, text)
	toks := syntax.LexN(syntax.FromPath(path), text, maxLex)
	s.toks = make([]srcToken, len(toks))
	at, n := 0, 0 // a byte of text, and how many runes are before it
	seek := func(to int) int32 {
		for ; n < to; n++ {
			_, w := utf8.DecodeRuneInString(text[at:])
			at += w
		}
		return int32(at)
	}
	for i, t := range toks {
		s.toks[i] = srcToken{seek(t.Start), seek(t.End), t.Kind}
	}
	return s
}

// line is where line i starts and ends, its line end left out.
func (s *source) line(i int) (from, to int) {
	from, to = int(s.lines[i]), len(s.text)
	if i+1 < len(s.lines) {
		to = int(s.lines[i+1])
	}
	if to > from && s.text[to-1] == '\n' {
		to--
	}
	return from, to
}

// lineAt is the line offset off is on.
func (s *source) lineAt(off int) int {
	return sort.Search(len(s.lines), func(i int) bool { return int(s.lines[i]) > off }) - 1
}

// cellsOf is how many cells r takes at column col. hidden is a rune that
// would not show, or would reorder the text around it, drawn as a dot.
func cellsOf(r rune, col int) (n int, hidden bool) {
	switch {
	case r == '\t':
		return tabStop - col%tabStop, false
	case r >= ' ' && r < 0x7f:
		return 1, false
	case unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r):
		return 1, true
	}
	return ansi.StringWidth(string(r)), false
}

// col is the column of offset off on line i, the line's end for one past
// it.
func (s *source) col(i, off int) int {
	from, to := s.line(i)
	return advanceColumn(s.text[from:min(max(off, from), to)], 0, maxCols)
}

func advanceColumn(text string, c, limit int) int {
	for _, r := range text {
		n, _ := cellsOf(r, c)
		if c += n; c >= limit {
			return limit
		}
	}
	return c
}

// offset is the place on line i nearest to x, in cells.
func (s *source) offset(i int, x float32) int {
	from, to := s.line(i)
	c := 0
	for k, r := range s.text[from:to] {
		n, _ := cellsOf(r, c)
		if x < float32(c)+float32(n)/2 {
			return from + k
		}
		c += n
	}
	return to
}

// find is every match of q, case ignored, up to maxHits.
func (s *source) find(q string) []hit {
	q = strings.ToLower(q)
	if q == "" {
		return nil
	}
	var out []hit
	for at := 0; len(out) < maxHits; {
		n := strings.Index(s.lower[at:], q)
		if n < 0 {
			break
		}
		out = append(out, hit{lo: at + n, hi: at + n + len(q)})
		at += n + len(q)
	}
	return out
}

// word is the word at off, or the one rune there that is not of a word.
func (s *source) word(off int) (from, to int) {
	from, to = off, off
	for {
		r, n := utf8.DecodeLastRuneInString(s.text[:from])
		if n == 0 || !isWord(r) {
			break
		}
		from -= n
	}
	for {
		r, n := utf8.DecodeRuneInString(s.text[to:])
		if n == 0 || !isWord(r) {
			break
		}
		to += n
	}
	if from == to && to < len(s.text) && s.text[to] != '\n' {
		_, n := utf8.DecodeRuneInString(s.text[to:])
		to += n
	}
	return from, to
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// srcView is how the reader shows a source: its place sideways, its
// selection and its last sizes, for the keys.
type srcView struct {
	src *source
	gen int
	x   Sideways
	tag int
	// The selection runs from anchor to head, whichever is first; both are
	// -1 before the first press.
	anchor, head int
	dragging     bool
	ptr          f32.Point // where the drag is, in the text's strip
	clicks       int
	pressed      time.Duration
	pressAt      f32.Point

	cw            float64 // a cell, the font's own advance: a rounded one would leave gaps between runs
	lh, top, rows int     // a line, the first line's y, the strip's height
	width         int     // the strip's

	pal   [syntax.Header + 1]color.NRGBA
	palTh *theme.Theme
}

func (sv *srcView) reset(src *source, gen int) {
	sv.src, sv.gen, sv.x.x = src, gen, 0
	sv.anchor, sv.head, sv.dragging, sv.clicks = -1, -1, false, 0
}

// selection is the text selected, in order.
func (sv *srcView) selection() (from, to int) {
	return min(sv.anchor, sv.head), max(sv.anchor, sv.head)
}

// srcKeys are the keys the source takes beside the reader's own.
func srcKeys(tag event.Tag) []event.Filter {
	out := []event.Filter{
		key.Filter{Focus: tag, Name: "C", Required: key.ModShortcut},
		key.Filter{Focus: tag, Name: "A", Required: key.ModShortcut},
		key.Filter{Focus: tag, Name: key.NameLeftArrow, Optional: key.ModShift},
		key.Filter{Focus: tag, Name: key.NameRightArrow, Optional: key.ModShift},
	}
	for _, n := range []key.Name{key.NameUpArrow, key.NameDownArrow, key.NameHome, key.NameEnd} {
		out = append(out, key.Filter{Focus: tag, Name: n, Required: key.ModShift})
	}
	return out
}

// srcKey runs a key of srcKeys, and reports whether e was one: arrows
// scroll sideways, and with Shift move the selection's end.
func (v *View) srcKey(gtx gl.Context, e key.Event) bool {
	sv := &v.sv
	if sv.src == nil {
		return false
	}
	shift := e.Modifiers.Contain(key.ModShift)
	switch e.Name {
	case "C":
		if from, to := sv.selection(); from < to {
			gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(sv.src.text[from:to]))})
		}
		return true
	case "A":
		sv.anchor, sv.head = 0, len(sv.src.text)
		return true
	case key.NameLeftArrow, key.NameRightArrow:
		if !shift {
			d := gtx.Dp(40)
			if e.Name == key.NameLeftArrow {
				d = -d
			}
			sv.x.x += d // Sideways keeps it in range
			return true
		}
	case key.NameUpArrow, key.NameDownArrow, key.NameHome, key.NameEnd:
		if !shift {
			return false
		}
	default:
		return false
	}
	sv.extend(e.Name, v.mark.From-1, v.scroll)
	v.reveal(sv.head)
	return true
}

func (sv *srcView) extend(name key.Name, i, scroll int) {
	s := sv.src
	if sv.head < 0 { // from the marked line, or the first one shown
		if i < 0 || i >= len(s.lines) {
			i = min(max(scroll-sv.top, 0)/max(sv.lh, 1), len(s.lines)-1)
		}
		sv.anchor = int(s.lines[i])
		sv.head = sv.anchor
	}
	i = s.lineAt(sv.head)
	from, to := s.line(i)
	switch name {
	case key.NameLeftArrow:
		_, n := utf8.DecodeLastRuneInString(s.text[:sv.head])
		sv.head -= n
	case key.NameRightArrow:
		_, n := utf8.DecodeRuneInString(s.text[sv.head:])
		sv.head += n
	case key.NameHome:
		sv.head = from
	case key.NameEnd:
		sv.head = to
	case key.NameUpArrow:
		if i == 0 {
			sv.head = 0
		} else {
			sv.head = s.offset(i-1, float32(s.col(i, sv.head)))
		}
	case key.NameDownArrow:
		if i == len(s.lines)-1 {
			sv.head = to
		} else {
			sv.head = s.offset(i+1, float32(s.col(i, sv.head)))
		}
	}
}

// reveal scrolls no further than shows offset off.
func (v *View) reveal(off int) {
	sv := &v.sv
	i := sv.src.lineAt(off)
	y := sv.top + i*sv.lh
	v.scroll = min(max(v.scroll, y+sv.lh-sv.rows), y)
	x, two := sv.px(sv.src.col(i, off)), sv.px(2)
	sv.x.x = max(min(max(sv.x.x, x+two-sv.width), x-two), 0)
}

// sourceBody draws the source in area: its lines' numbers, which stay
// put, and its text, which scrolls sideways when a line is wider.
func (v *View) sourceBody(gtx gl.Context, th *theme.Theme, area image.Rectangle) {
	sv := &v.sv
	s := sv.src
	size := v.d.size(th) * 0.875 // as a code block's
	zero := sv.measure(gtx, th, size)
	sv.lh = int(float32(gtx.Sp(size))*1.4 + 0.5)
	sv.top = gtx.Dp(theme.SpaceM)
	numW := sv.px(max(len(strconv.Itoa(len(s.lines))), 3)) + gtx.Dp(theme.SpaceL+theme.SpaceS)
	strip := image.Rect(area.Min.X+numW+gtx.Dp(theme.SpaceM), area.Min.Y, area.Max.X-gtx.Dp(14), area.Max.Y)
	if strip.Dx() < sv.px(1) {
		return
	}
	cw := sv.px(s.cols + 2)
	h := area.Dy()
	if cw > strip.Dx() {
		h -= gtx.Dp(theme.SpaceS + theme.Space2XS) // Sideways' bar
	}
	sv.width, sv.rows = strip.Dx(), h
	total := sv.top + len(s.lines)*sv.lh + gtx.Dp(64)
	v.viewH = h
	maxScroll := max(total-h, 0)

	if v.toMark {
		v.toMark = false
		if n := v.mark.From; n > len(s.lines) {
			v.note = filepath.Base(v.path) + " has no line " + strconv.Itoa(n) + ", it ends at " + strconv.Itoa(len(s.lines))
			v.scroll = maxScroll
		} else if n > 0 {
			v.scroll, sv.x.x = sv.top+(n-1)*sv.lh-h/3, 0
		}
	}
	if v.find.on {
		v.find.update(v.docGen, s.find)
	}
	if v.find.on && v.find.jump && len(v.find.hits) > 0 {
		at := v.find.hits[v.find.cur]
		v.reveal(at.hi)
		v.reveal(at.lo)
		v.scroll = sv.top + s.lineAt(at.lo)*sv.lh - h/3
	}
	v.find.jump = false

	defer clip.Rect(area).Push(gtx.Ops).Pop()
	v.scroll = min(max(v.scroll, 0), maxScroll)
	d := v.scr.Update(gtx.Metric, gtx.Source, gtx.Now, gesture.Vertical, pointer.ScrollRange{}, pointer.ScrollRange{Min: -v.scroll, Max: maxScroll - v.scroll})
	v.scroll = min(max(v.scroll+d, 0), maxScroll)
	v.scr.Add(gtx.Ops)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &v.tag, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			gtx.Execute(key.FocusCmd{Tag: &v.tag})
		}
	}
	event.Op(gtx.Ops, &v.tag)
	v.srcPointer(gtx, maxScroll)

	first := max(v.scroll-sv.top, 0) / sv.lh
	last := min((v.scroll-sv.top+h)/sv.lh, len(s.lines)-1)
	rowY := func(i int) int { return sv.top + i*sv.lh - v.scroll }
	marked := func(i int) bool { return i+1 >= v.mark.From && i+1 <= v.mark.To && v.mark.From > 0 }
	bg, num := theme.Mix(th.Bg, th.Primary, 0.16), theme.Mix(th.Bg, th.Primary, 0.3) // as the diff view's line
	for i := first; i <= last; i++ {
		y := area.Min.Y + rowY(i)
		c := th.TextQuiet
		if marked(i) {
			paint.FillShape(gtx.Ops, bg, clip.Rect{Min: image.Pt(area.Min.X+numW, y), Max: image.Pt(area.Max.X, y+sv.lh)}.Op())
			paint.FillShape(gtx.Ops, num, clip.Rect{Min: image.Pt(area.Min.X, y), Max: image.Pt(area.Min.X+numW, y+sv.lh)}.Op())
			c = th.Fg
		}
		no := strconv.Itoa(i + 1)
		sv.run(gtx, th, th.MonoFont, size, c, zero, image.Pt(area.Min.X+numW-gtx.Dp(theme.SpaceS)-sv.px(len(no)), y), no)
	}

	x0 := sv.x.x
	m := op.Record(gtx.Ops)
	// why: Sideways moves what was recorded, so a few cells beside the
	// strip are there for it to move in.
	from, to := max(int(float64(x0)/sv.cw)-16, 0), int(float64(x0+strip.Dx())/sv.cw)+16
	hits := v.find.hits
	if !v.find.on {
		hits = nil
	}
	for i := first; i <= last; i++ {
		v.srcLine(gtx, th, size, zero, i, rowY(i), from, to, hits)
	}
	txt := clip.Rect{Min: image.Pt(max(x0-strip.Dx(), 0), 0), Max: image.Pt(x0+2*strip.Dx(), h)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &sv.tag)
	pointer.CursorText.Add(gtx.Ops)
	txt.Pop()
	content := m.Stop()
	t := op.Offset(strip.Min).Push(gtx.Ops)
	box := clip.Rect{Max: image.Pt(strip.Dx(), area.Dy())}.Push(gtx.Ops)
	sv.x.Fade = th.Bg
	sv.x.Layout(gtx, th, strip.Dx(), h, cw, 0, content)
	box.Pop()
	t.Pop()
	if cw <= strip.Dx() {
		sv.x.x = 0
	}
	if sv.x.x != x0 {
		gtx.Execute(op.InvalidateCmd{})
	}
	if s.text == "" {
		label(gtx, th, strip.Min, sv.top*2+sv.lh, strip.Dx(), th.UIFont, v.d.size(th), th.TextQuiet, "This file is empty.")
	}
	v.scrollbar(gtx, th, image.Rect(area.Min.X, area.Min.Y, area.Max.X, area.Min.Y+h), total, maxScroll)
	v.find.bar(gtx, th, area)
}

// measure sets the size of a cell, and returns a digit's size, which
// every run on a line shares its baseline with.
func (sv *srcView) measure(gtx gl.Context, th *theme.Theme, size unit.Sp) gl.Dimensions {
	mg := gtx.Disabled()
	mg.Ops = new(op.Ops)
	mg.Constraints = gl.Constraints{Max: image.Pt(1<<20, 1<<20)}
	digits := func(s string) gl.Dimensions {
		return widget.Label{MaxLines: 1}.Layout(mg, th.Shaper, th.MonoFont, size, s, op.CallOp{})
	}
	sv.cw = max(float64(digits(hundred).Size.X)/float64(len(hundred)), 1)
	return digits("0")
}

var hundred = strings.Repeat("0", 100)

// px is the x of column col, from the text's left edge.
func (sv *srcView) px(col int) int { return int(math.Round(float64(col) * sv.cw)) }

// run draws s on the line at, on the baseline of zero, a digit.
func (sv *srcView) run(gtx gl.Context, th *theme.Theme, f font.Font, size unit.Sp, c color.NRGBA, zero gl.Dimensions, at image.Point, s string) {
	g := gtx
	g.Constraints = gl.Constraints{Max: image.Pt(1<<20, 1<<20)}
	m := op.Record(gtx.Ops)
	d := widget.Label{MaxLines: 1}.Layout(g, th.Shaper, f, size, s, colorCall(gtx, c))
	call := m.Stop()
	base := (sv.lh-zero.Size.Y)/2 + zero.Size.Y - zero.Baseline
	t := op.Offset(at.Add(image.Pt(0, base-d.Size.Y+d.Baseline))).Push(gtx.Ops)
	call.Add(gtx.Ops)
	t.Pop()
}

// srcLine draws line i's cells [c0, c1) at y: find's matches and the
// selection behind its text.
func (v *View) srcLine(gtx gl.Context, th *theme.Theme, size unit.Sp, zero gl.Dimensions, i, y, c0, c1 int, hits []hit) {
	sv := &v.sv
	s := sv.src
	if sv.palTh != th {
		sv.pal, sv.palTh = synColors(th), th
	}
	from, to := s.line(i)
	fill := func(a, b int, c color.NRGBA) {
		a, b = max(a, c0), min(b, c1)
		if a < b {
			paint.FillShape(gtx.Ops, c, clip.Rect{Min: image.Pt(sv.px(a), y), Max: image.Pt(sv.px(b), y+sv.lh)}.Op())
		}
	}
	// Matches never overlap. Count each cell once and stop at the viewport.
	at, col := from, 0
	limit := min(c1, maxCols)
	for k := sort.Search(len(hits), func(k int) bool { return hits[k].hi > from }); k < len(hits) && hits[k].lo < to && col < limit; k++ {
		lo, hi := max(from, hits[k].lo), min(to, hits[k].hi)
		start := advanceColumn(s.text[at:lo], col, limit)
		col = advanceColumn(s.text[lo:hi], start, limit)
		at = hi
		mix := float32(0.3)
		if k == v.find.cur {
			mix = 0.65
		}
		fill(start, col, theme.Mix(th.Bg, th.Yellow, mix))
	}
	if a, b := sv.selection(); a < b && a <= to && b > from {
		end := s.col(i, b)
		if b > to { // its line end too
			end++
		}
		fill(s.col(i, a), end, selColor(th))
	}

	tk := sort.Search(len(s.toks), func(k int) bool { return int(s.toks[k].end) > from })
	var kind, runKind syntax.Kind
	runAt, runCol := -1, 0 // the run being gathered: its first byte and column
	flush := func(end int) {
		if runAt >= 0 {
			f := th.MonoFont
			if runKind == syntax.Comment {
				f.Style = font.Italic
			}
			sv.run(gtx, th, f, size, sv.pal[runKind], zero, image.Pt(sv.px(runCol), y), s.text[runAt:end])
		}
		runAt = -1
	}
	c := 0
	for k, r := range s.text[from:to] {
		n, hidden := cellsOf(r, c)
		if c >= min(c1, maxCols) {
			flush(from + k)
			return
		}
		at := from + k
		for tk < len(s.toks) && int(s.toks[tk].end) <= at {
			tk++
		}
		kind = syntax.Plain
		if tk < len(s.toks) && int(s.toks[tk].start) <= at {
			kind = s.toks[tk].kind
		}
		switch {
		case c+n <= c0 && n > 0:
		case hidden:
			flush(at)
			sv.run(gtx, th, th.MonoFont, size, th.TextQuiet, zero, image.Pt(sv.px(c), y), "·")
		case r == '\t', r == ' ' && runAt < 0:
			flush(at)
		default:
			// why: a wide rune's font may not advance it by two cells, so
			// each starts a run at its own column.
			if runAt < 0 || kind != runKind || n > 1 {
				flush(at)
				runAt, runCol, runKind = at, c, kind
			}
		}
		c += n
	}
	flush(to)
}

// srcPointer follows the mouse in the text: a press puts the selection
// there, a drag extends it and scrolls past an edge, a double click takes
// the word and a triple one the line.
func (v *View) srcPointer(gtx gl.Context, maxScroll int) {
	sv := &v.sv
	s := sv.src
	at := func() int {
		i := min(max((int(sv.ptr.Y)+v.scroll-sv.top)/sv.lh, 0), len(s.lines)-1)
		return s.offset(i, (sv.ptr.X+float32(sv.x.x))/float32(sv.cw))
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &sv.tag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Press:
			if e.Buttons != pointer.ButtonPrimary {
				continue
			}
			sv.ptr = e.Position.Sub(f32.Pt(float32(sv.x.x), 0))
			near := sv.ptr.Sub(sv.pressAt)
			if d := float32(gtx.Dp(4)); sv.clicks == 0 || e.Time-sv.pressed > multiClick || max(near.X, -near.X, near.Y, -near.Y) > d {
				sv.clicks = 0
			}
			sv.clicks, sv.pressed, sv.pressAt = sv.clicks%3+1, e.Time, sv.ptr
			off := at()
			switch {
			case sv.clicks == 2:
				sv.anchor, sv.head = s.word(off)
			case sv.clicks == 3:
				i := s.lineAt(off)
				sv.anchor, sv.head = s.line(i)
			case e.Modifiers.Contain(key.ModShift) && sv.anchor >= 0:
				sv.head, sv.dragging = off, true
			default:
				sv.anchor, sv.head, sv.dragging = off, off, true
			}
		case pointer.Drag:
			sv.ptr = e.Position.Sub(f32.Pt(float32(sv.x.x), 0))
			if sv.dragging {
				sv.head = at()
			}
		default:
			sv.dragging = false
		}
	}
	if !sv.dragging {
		return
	}
	past := func(p float32, size int) int { return min(int(p), 0) + max(int(p)-size, 0) }
	if dy, dx := past(sv.ptr.Y, sv.rows), past(sv.ptr.X, sv.width); dx != 0 || dy != 0 {
		v.scroll = min(max(v.scroll+dy/4, 0), maxScroll)
		sv.x.x = min(max(sv.x.x+dx/4, 0), max(sv.px(s.cols+2)-sv.width, 0))
		sv.head = at()
		gtx.Execute(op.InvalidateCmd{})
	}
}
