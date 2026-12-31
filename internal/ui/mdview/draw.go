package mdview

import (
	"cmp"
	"image"
	"image/color"
	"math"
	"path/filepath"
	"slices"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/x/richtext"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Doc draws parsed blocks: the reader's file, or an agent's reply in the
// phone's chat. It keeps each block's link, click and scroll state until
// Set gives it other blocks.
type Doc struct {
	// Follow runs a link clicked in the blocks; nil leaves links inert.
	Follow func(link string)
	// Picture is what an image shows, for a block width pixels wide; nil
	// shows each image's name instead.
	Picture func(im Img, width int) Pic
	// Size is the body text's size; zero is the reader's, the type
	// scale's Title step.
	Size unit.Sp
	// NoteSize is the size of Mermaid fallback notes and missing-image
	// chips; zero keeps the theme's Body step.
	NoteSize unit.Sp
	// Code is inline code's color; zero is the reader's, purple toward Fg.
	Code color.NRGBA
	// CodeFill, when set, puts inline code on a pill of that color, as
	// the chat's paragraphs draw it.
	CodeFill color.NRGBA
	// Surface is what the text sits on, which a /skill chip tints; zero is
	// the theme's Surface.
	Surface color.NRGBA
	// Hug makes paragraphs, and Layout, as wide as their text, for a
	// bubble around them.
	Hug bool
	// Leading is the line height as a multiple of a text's size; zero
	// keeps the reader's, 1.4 times the font's own line height.
	Leading float32
	// Cell, when set, draws a table's cell at row and col of block in
	// the width gtx gives, at size, bold on the header row and aligned
	// by al: the chat draws it as its own selectable text. nil draws it
	// here.
	Cell func(gtx gl.Context, block, row, col int, size unit.Sp, header bool, al text.Alignment) gl.Dimensions
	// Select makes text and code selectable, a drag selecting and Ctrl+C
	// copying, highlights code blocks and gives each a Copy button: the
	// reader's. Off, a drag on the phone scrolls.
	Select bool

	blocks  []Block
	th      *theme.Theme
	metric  unit.Metric
	mono    float32
	texts   map[part]*richtext.InteractiveText
	styles  map[part][]richtext.SpanStyle // texts' spans styled, by the same key
	clicks  map[part]*widget.Clickable    // image links
	graphs  map[*Graph]placed
	wide    map[int]*Sideways
	tips    map[part]*hoverTip // missing images' tooltips
	natural map[int][]int      // a table's columns, unwrapped
	cellOps op.Ops
	cellTxt richtext.InteractiveText
	// The <details> folds: each one's summary block, the reader's
	// toggles and their clicks, by fold number.
	sums  map[int]int
	open  map[int]bool
	folds map[int]*widget.Clickable
	// With Select: the texts by key, code blocks' at N -1; the one with
	// key focus last frame; the link under the pointer; code blocks'
	// Copy buttons and the last one clicked.
	sels        map[part]*selText
	focused     *widget.Selectable
	hover       string
	copies      map[int]*widget.Clickable
	copiedAt    time.Time
	copiedBlock int
	// marks are the find bar's matches by text, markCur the current one.
	marks   map[part][][2]int
	markCur hit
	// zoom, when set, opens block's image n, or its flowchart for -1, in
	// the reader's lightbox. source has the flowcharts shown as their
	// source, by block; shape counts its changes, which change heights.
	zoom    func(block, n int)
	source  map[int]bool
	srcBtns map[int]*widget.Clickable
	shape   int
	// below is how far the view's bottom is under the block drawn, 0
	// when not known: a tooltip that does not fit there goes above.
	below int
}

// part is a text or image link in block Block: N 0 is the block's own
// text, a table's cell N-1 counting by rows, an image block's image N.
type part struct{ Block, N int }

// placed is a flowchart's layout, for the node sizes, gap and rank it
// was placed with.
type placed struct {
	sizes     []image.Point
	gap, rank int
	pl        Placed
}

// Pic is an image as a block shows it: Img at Size once loaded, else a
// panel with its name in its place and Note, why, in its tooltip.
type Pic struct {
	Img  paint.ImageOp
	Size image.Point
	Note string
}

// Sideways is a code block's or a table's sideways scroll, when it is
// wider than the column.
type Sideways struct {
	// Fade, when set, is the color the content's cut edges fade into, so
	// a cut line reads as one that goes on.
	Fade color.NRGBA
	g    gesture.Scroll
	x    int
	bar  int // the bar's tag
	grab int // where on the thumb the pointer took it
}

// Set makes b the blocks drawn, dropping the old ones' state.
func (d *Doc) Set(b []Block) {
	d.blocks = b
	d.texts, d.styles, d.clicks, d.wide, d.natural, d.graphs, d.tips = nil, nil, nil, nil, nil, nil, nil
	d.sums, d.open, d.folds, d.sels, d.copies = nil, nil, nil, nil, nil
	d.source, d.srcBtns = nil, nil
}

// Update is Set for the same document reloaded or still streaming: it
// keeps the folds the reader opened or shut.
func (d *Doc) Update(b []Block) {
	open := d.open
	d.Set(b)
	d.open = open
}

// Blocks are the blocks drawn.
func (d *Doc) Blocks() []Block { return d.blocks }

// prep follows a change of theme or scale.
func (d *Doc) prep(gtx gl.Context, th *theme.Theme) {
	if d.th != th || d.metric != gtx.Metric {
		d.th, d.metric, d.mono, d.natural, d.styles, d.sels = th, gtx.Metric, MonoScale(th), nil, nil, nil
	}
}

func (d *Doc) size(th *theme.Theme) unit.Sp {
	if d.Size != 0 {
		return d.Size
	}
	return th.Sp(theme.Title)
}

func (d *Doc) noteSize(th *theme.Theme) unit.Sp {
	if d.NoteSize > 0 {
		return d.NoteSize
	}
	return th.Sp(theme.Body)
}

// lineHeight is a text's LineHeight and LineHeightScale at size.
func (d *Doc) lineHeight(size unit.Sp) (unit.Sp, float32) {
	if d.Leading > 0 {
		return size, d.Leading
	}
	return 0, 1.4
}

// Layout draws every block top to bottom, gtx.Constraints.Max.X wide.
func (d *Doc) Layout(gtx gl.Context, th *theme.Theme) gl.Dimensions {
	d.prep(gtx, th)
	body := gtx.Sp(d.size(th))
	y, wide := 0, 0
	shown := d.shown()
	for k, i := range shown {
		t := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		dims := d.Block(gtx, th, i)
		t.Pop()
		wide = max(wide, dims.Size.X)
		next := -1
		if k+1 < len(shown) {
			next = shown[k+1]
		}
		g := gap(d.blocks, i, next, body)
		d.bars(gtx, th, i, next, image.Pt(0, y), dims.Size.Y, dims.Size.Y+g)
		y += dims.Size.Y + g
	}
	if !d.Hug {
		wide = gtx.Constraints.Max.X
	}
	return gl.Dimensions{Size: image.Pt(wide, y)}
}

// shown is the blocks that show, in order: those in no closed fold.
func (d *Doc) shown() []int {
	out := make([]int, 0, len(d.blocks))
	for i := range d.blocks {
		if d.Shown(i) {
			out = append(out, i)
		}
	}
	return out
}

// gap is the space after block i, before block next; none when next is
// -1, the end.
func gap(doc []Block, i, next, body int) int {
	if next < 0 {
		return 0
	}
	b, n := &doc[i], &doc[next]
	switch {
	case n.Kind == Heading && n.Level <= 2:
		return body * 2
	case n.Kind == Heading:
		return body * 3 / 2
	case b.Kind == Heading:
		return body * 3 / 4
	case b.Indent > 0 && n.Indent > 0 && n.Kind == Para && b.Kind == Para:
		return body / 4
	}
	return body
}

// bars draws the block quote bars beside block i at at, own high, or
// joined high for a quote block next, the one drawn after, is in too.
func (d *Doc) bars(gtx gl.Context, th *theme.Theme, i, next int, at image.Point, own, joined int) {
	for q := 1; q <= d.blocks[i].Quote; q++ {
		h := own
		if next >= 0 && d.blocks[next].Quote >= q {
			h = joined
		}
		x := at.X + d.depth(i)*gtx.Dp(foldIndent) + (q-1)*gtx.Dp(16)
		paint.FillShape(gtx.Ops, th.BorderStrong, clip.Rect{Min: image.Pt(x, at.Y), Max: image.Pt(x+gtx.Dp(3), at.Y+h)}.Op())
	}
}

// indent is how far block b sits right of the column's edge.
func indent(gtx gl.Context, b *Block) int {
	return b.Quote*gtx.Dp(16) + b.Indent*gtx.Dp(24)
}

// Block draws block i at the origin, gtx.Constraints.Max.X wide, and
// returns its size.
func (d *Doc) Block(gtx gl.Context, th *theme.Theme, i int) gl.Dimensions {
	d.prep(gtx, th)
	b := &d.blocks[i]
	in := indent(gtx, b) + d.depth(i)*gtx.Dp(foldIndent)
	w := gtx.Constraints.Max.X - in
	if w <= 0 {
		return gl.Dimensions{}
	}
	t := op.Offset(image.Pt(in, 0)).Push(gtx.Ops)
	defer t.Pop()
	gtx.Constraints = gl.Constraints{Max: image.Pt(w, 1<<24)}
	body := d.size(th)
	fg := th.Fg
	if b.Quote > 0 {
		fg = th.Muted
	}
	var dims gl.Dimensions
	switch b.Kind {
	case Para:
		if b.Summary {
			dims = d.summary(gtx, th, i, b, fg)
			break
		}
		dims = d.text(gtx, th, part{i, 0}, b.Spans, body, fg, false)
		d.marker(gtx, th, b)
	case Heading:
		scale := map[int]float32{1: 1.75, 2: 1.45, 3: 1.2, 4: 1.05}[b.Level]
		c := fg
		if scale == 0 {
			scale = 1
			if b.Level == 6 {
				c = th.Muted
			}
		}
		dims = d.text(gtx, th, part{i, 0}, b.Spans, body*unit.Sp(scale), c, true)
		if b.Level <= 2 {
			y := dims.Size.Y + gtx.Dp(theme.SpaceS)
			paint.FillShape(gtx.Ops, th.BorderSubtle, clip.Rect{Min: image.Pt(0, y), Max: image.Pt(w, y+1)}.Op())
			dims.Size.Y = y + 1
		}
	case Code:
		dims = d.code(gtx, th, i, b.Text, b.Lang)
	case Mermaid:
		if b.Graph != nil && !d.source[i] {
			dims = d.graph(gtx, th, b.Graph)
			if d.zoom != nil {
				d.zoomClick(gtx, part{i, -1}, image.Point{}, dims.Size)
			}
			if d.Select {
				d.sourceButton(gtx, th, i, w)
			}
			break
		}
		if b.Graph != nil { // its source, by the button that shows it
			dims = d.code(gtx, th, i, b.Text, "")
			d.sourceButton(gtx, th, i, w-gtx.Dp(theme.SpaceXS)-gtx.Dp(24))
			break
		}
		noteSize := d.noteSize(th)
		nh := gtx.Sp(noteSize) * 3 / 2
		label(gtx, th, image.Point{}, nh, w, th.UIFont, noteSize, th.TextQuiet, b.Note)
		ct := op.Offset(image.Pt(0, nh)).Push(gtx.Ops)
		cd := d.code(gtx, th, i, b.Text, "")
		ct.Pop()
		dims = gl.Dimensions{Size: image.Pt(w, nh+cd.Size.Y)}
	case Table:
		dims = d.table(gtx, th, i, b)
	case Rule:
		h := gtx.Dp(theme.SpaceS)
		paint.FillShape(gtx.Ops, th.BorderStrong, clip.Rect{Min: image.Pt(0, h), Max: image.Pt(w, h+1)}.Op())
		dims.Size = image.Pt(w, 2*h+1)
	case Images:
		dims = d.images(gtx, th, i, b)
	}
	switch {
	case b.Kind == Table: // a table is as wide as it shows
	case d.Hug && b.Kind == Para:
	default:
		dims.Size.X = w
	}
	return dims
}

// marker draws a list item's bullet, number or task box left of it.
func (d *Doc) marker(gtx gl.Context, th *theme.Theme, b *Block) {
	if b.Marker == "" {
		return
	}
	gw := gtx.Dp(22)
	line := gtx.Sp(d.size(th)) * 7 / 5
	if d.Leading > 0 {
		line = int(float32(gtx.Sp(d.size(th))) * d.Leading)
	}
	if b.Task != 0 {
		s := gtx.Dp(14)
		r := image.Rect(-gw+gtx.Dp(2), (line-s)/2, -gw+gtx.Dp(2)+s, (line-s)/2+s)
		rr := clip.UniformRRect(r, gtx.Dp(3))
		if b.Task == 2 {
			paint.FillShape(gtx.Ops, th.Primary, rr.Op(gtx.Ops))
			t := op.Offset(r.Min.Add(image.Pt(gtx.Dp(1), gtx.Dp(1)))).Push(gtx.Ops)
			sidebar.Icon(gtx, "check", s-gtx.Dp(2), th.OnPrimary)
			t.Pop()
		} else {
			kit.Border(gtx, r, gtx.Dp(3), gtx.Dp(1.5), th.Muted)
		}
		return
	}
	// why: "100." is wider than the gutter; it reaches left of it, as a browser's outside marker does, instead of cutting to "1…".
	wide := 3 * gw
	lg := gtx
	lg.Constraints = gl.Constraints{Min: image.Pt(wide, 0), Max: image.Pt(wide, line)}
	t := op.Offset(image.Pt(-gtx.Dp(6)-wide, 0)).Push(gtx.Ops)
	lh, ls := d.lineHeight(d.size(th))
	widget.Label{Alignment: text.End, MaxLines: 1, LineHeight: lh, LineHeightScale: ls}.Layout(lg, th.Shaper, th.UIFont, d.size(th), b.Marker, colorCall(gtx, th.Muted))
	t.Pop()
}

// state is the click state of the text key names.
func (d *Doc) state(key part) *richtext.InteractiveText {
	st := d.texts[key]
	if st == nil {
		if d.texts == nil {
			d.texts = map[part]*richtext.InteractiveText{}
		}
		st = &richtext.InteractiveText{}
		d.texts[key] = st
	}
	return st
}

// clicked runs the links clicked in st.
func (d *Doc) clicked(gtx gl.Context, st *richtext.InteractiveText) {
	for {
		span, ev, ok := st.Update(gtx)
		if !ok {
			return
		}
		if u, _ := span.Get("url").(string); ev.Type == richtext.Click && u != "" && d.Follow != nil {
			d.Follow(u)
		}
	}
}

// text draws spans wrapped to the width, taking link clicks; key names
// its click state.
func (d *Doc) text(gtx gl.Context, th *theme.Theme, key part, spans []Span, size unit.Sp, c color.NRGBA, heading bool) gl.Dimensions {
	if d.Select {
		return d.selText(gtx, th, key, spans, size, c, heading, text.Start, 0)
	}
	return d.richText(gtx, th, key, spans, size, c, heading)
}

// richText is text without selection.
func (d *Doc) richText(gtx gl.Context, th *theme.Theme, key part, spans []Span, size unit.Sp, c color.NRGBA, heading bool) gl.Dimensions {
	st := d.state(key)
	d.clicked(gtx, st)
	lh, ls := d.lineHeight(size)
	return richtext.TextStyle{State: st, Styles: d.styled(key, th, spans, size, c, heading), Shaper: th.Shaper, LineHeight: lh, LineHeightScale: ls}.Layout(gtx)
}

// styled is d.rich of the text key names, styled once for its blocks
// and theme.
func (d *Doc) styled(key part, th *theme.Theme, spans []Span, size unit.Sp, c color.NRGBA, heading bool) []richtext.SpanStyle {
	if s, ok := d.styles[key]; ok {
		return s
	}
	if d.styles == nil {
		d.styles = map[part][]richtext.SpanStyle{}
	}
	s := d.rich(th, spans, size, c, heading)
	d.styles[key] = s
	return s
}

// rich is spans styled for the reader.
func (d *Doc) rich(th *theme.Theme, spans []Span, size unit.Sp, c color.NRGBA, heading bool) []richtext.SpanStyle {
	link := th.Readable(th.Blue, th.Bg)
	code := th.Readable(theme.Mix(th.Fg, th.Purple, 0.45), th.Bg)
	if d.Code != (color.NRGBA{}) {
		code = d.Code
	}
	out := make([]richtext.SpanStyle, 0, len(spans))
	for _, s := range spans {
		f, sz, col := th.UIFont, size, c
		if heading {
			f.Weight = font.SemiBold
		}
		if g, scale, ok := SpanFont(th, f, s, d.mono); ok {
			f, sz = g, size*unit.Sp(scale)
		}
		if s.Mono {
			col = code
		}
		if s.Strike {
			col = th.TextQuiet
		}
		ss := richtext.SpanStyle{Font: f, Size: sz, Color: col, Content: Detab(s.Text)}
		if s.Mono && d.CodeFill != (color.NRGBA{}) {
			// no-break spaces are the pill's sides
			ss.Content = "\u00a0" + ss.Content + "\u00a0"
			ss.Background, ss.Radius, ss.PadY = d.CodeFill, theme.RadiusControl, theme.Space2XS
		}
		if s.Skill {
			ss.Content = "\u00a0" + NoBreak(ss.Content) + "\u00a0"
			ss.Background, ss.Color = th.Chip(th.Purple, cmp.Or(d.Surface, th.Surface))
			ss.Radius, ss.PadY = theme.RadiusControl, theme.Space2XS
		}
		if s.Link != "" {
			ss.Color, ss.Interactive = link, true
			ss.Set("url", s.Link)
		}
		out = append(out, ss)
	}
	return GluePunct(out)
}

// code draws a code block on a panel, its lines unwrapped: a line wider
// than the column scrolls sideways. With Select it is highlighted as
// lang, selectable, and has a Copy button.
func (d *Doc) code(gtx gl.Context, th *theme.Theme, i int, s, lang string) gl.Dimensions {
	w := gtx.Constraints.Max.X
	pad := gtx.Dp(theme.SpaceM)
	lg := gtx
	lg.Constraints = gl.Constraints{Max: image.Pt(1<<20, 1<<24)}
	m := op.Record(gtx.Ops)
	t := op.Offset(image.Pt(pad, pad)).Push(gtx.Ops)
	size := d.size(th) * 0.875
	lh, ls := d.lineHeight(size)
	var dl gl.Dimensions
	if d.Select {
		st := d.codeState(th, i, s, lang)
		sl := &st.sl
		sl.SetText(st.txt)
		sl.Styles, sl.Colors, sl.LineHeight, sl.LineHeightScale = st.styles, st.colors, lh, ls
		tm := op.Record(gtx.Ops)
		dl = sl.Layout(lg, th.Shaper, th.MonoFont, size, colorCall(gtx, th.Fg), colorCall(gtx, selColor(th)))
		tc := tm.Stop()
		st.rg = d.paintMarks(gtx, th, part{i, -1}, sl, st.rg)
		tc.Add(gtx.Ops)
		if sl.Focused() {
			d.focused = sl
		}
	} else {
		dl = widget.Label{LineHeight: lh, LineHeightScale: ls}.Layout(lg, th.Shaper, th.MonoFont, size, Detab(s), colorCall(gtx, th.Fg))
	}
	t.Pop()
	call := m.Stop()
	h := dl.Size.Y + 2*pad
	rad := gtx.Dp(theme.RadiusPopover)
	kit.FillRound(gtx, image.Rect(0, 0, w, h), rad, th.Surface)
	extra := d.sideways(gtx, th, i, w, h, max(w, dl.Size.X+2*pad), rad, call)
	frame(gtx, image.Pt(w, h), rad, th.BorderSubtle)
	if d.Select {
		in := gtx.Dp(theme.SpaceXS)
		d.copyButton(gtx, th, i, w-in, in, s) // the source, tabs and all
	}
	return gl.Dimensions{Size: image.Pt(w, h+extra)}
}

// sideways draws content, cw wide and h high, in a strip w wide at the
// origin. Wider than w, it scrolls by a sideways swipe, a sideways wheel
// or the bar it draws under it, and sideways returns the bar's height.
func (d *Doc) sideways(gtx gl.Context, th *theme.Theme, key, w, h, cw, rad int, content op.CallOp) int {
	if cw <= w {
		cl := clip.UniformRRect(image.Rect(0, 0, cw, h), rad).Push(gtx.Ops)
		content.Add(gtx.Ops)
		cl.Pop()
		return 0
	}
	if d.wide == nil {
		d.wide = map[int]*Sideways{}
	}
	s := d.wide[key]
	if s == nil {
		s = &Sideways{}
		d.wide[key] = s
	}
	s.Fade = th.Bg
	if d.blocks[key].Kind != Table {
		s.Fade = th.Surface
	}
	return s.Layout(gtx, th, w, h, cw, rad, content)
}

// Layout draws content, cw wide and h high, in a strip w wide at the
// origin, its corners rounded by rad. Wider than w, it scrolls by a
// sideways swipe, a sideways wheel or the bar it draws under it, kept
// clear of the corners, and Layout returns the bar's height.
func (s *Sideways) Layout(gtx gl.Context, th *theme.Theme, w, h, cw, rad int, content op.CallOp) int {
	over := cw - w
	if over <= 0 {
		content.Add(gtx.Ops)
		return 0
	}
	s.x = min(max(s.x, 0), over)
	dx := s.g.Update(gtx.Metric, gtx.Source, gtx.Now, gesture.Horizontal, pointer.ScrollRange{Min: -s.x, Max: over - s.x}, pointer.ScrollRange{})
	s.x = min(max(s.x+dx, 0), over)
	bh, in := gtx.Dp(theme.SpaceS+theme.Space2XS), gtx.Dp(theme.Space2XS+1)
	track := w - 2*rad // the bar keeps clear of rounded corners
	thumb := max(gtx.Dp(theme.Space2XL), track*w/cw)
	free := max(track-thumb, 1)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &s.bar, Kinds: pointer.Press | pointer.Drag})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			px := int(e.Position.X)
			if e.Kind == pointer.Press {
				// a press on the thumb drags it from there, one beside it
				// centers it under the pointer
				s.grab = thumb / 2
				if at := px - rad - free*s.x/over; at >= 0 && at < thumb {
					s.grab = at
				}
			}
			s.x = min(max((px-rad-s.grab)*over/free, 0), over)
		}
	}
	cl := clip.UniformRRect(image.Rect(0, 0, w, h), rad).Push(gtx.Ops)
	s.g.Add(gtx.Ops)
	t := op.Offset(image.Pt(-s.x, 0)).Push(gtx.Ops)
	content.Add(gtx.Ops)
	t.Pop()
	if s.Fade.A != 0 {
		fw := min(gtx.Dp(theme.SpaceL), w/4)
		clear := s.Fade
		clear.A = 0
		if s.x > 0 {
			fade(gtx, image.Rect(0, 0, fw, h), s.Fade, clear)
		}
		if s.x < over {
			fade(gtx, image.Rect(w-fw, 0, w, h), clear, s.Fade)
		}
	}
	cl.Pop()
	x := rad + free*s.x/over
	r := image.Rect(x, h+in, x+thumb, h+bh-in)
	paint.FillShape(gtx.Ops, theme.Mix(th.Bg, th.Fg, 0.22), clip.UniformRRect(r, r.Dy()/2).Op(gtx.Ops))
	bar := clip.Rect{Min: image.Pt(0, h), Max: image.Pt(w, h+bh)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &s.bar)
	pointer.CursorDefault.Add(gtx.Ops)
	bar.Pop()
	return bh
}

// fade fills r with a gradient from left's color at its left edge to
// right's at its right.
func fade(gtx gl.Context, r image.Rectangle, left, right color.NRGBA) {
	defer clip.Rect(r).Push(gtx.Ops).Pop()
	paint.LinearGradientOp{Stop1: f32.Pt(float32(r.Min.X), 0), Color1: left, Stop2: f32.Pt(float32(r.Max.X), 0), Color2: right}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

// minColumn is the narrowest a table's column gets before the table
// scrolls sideways: about a dozen characters.
//
// ponytail: one width for every column; a column's longest word would
// keep a path from breaking, at the cost of measuring each word.
const minColumn unit.Dp = 112

func (d *Doc) table(gtx gl.Context, th *theme.Theme, i int, b *Block) gl.Dimensions {
	w := gtx.Constraints.Max.X
	cols := 0
	for _, r := range b.Rows {
		cols = max(cols, len(r))
	}
	if cols == 0 {
		return gl.Dimensions{}
	}
	px, py := gtx.Dp(theme.SpaceM), gtx.Dp(theme.SpaceS)
	size := d.size(th) * 0.9375
	natural := d.natural[i]
	if len(natural) != cols {
		// Natural widths, measured without wrapping, once per theme and scale.
		natural = make([]int, cols)
		mgtx := gtx.Disabled()
		for ri, r := range b.Rows {
			for c, cell := range r {
				d.cellOps.Reset()
				mgtx.Ops = &d.cellOps
				mgtx.Constraints = gl.Constraints{Max: image.Pt(1<<20, 1<<20)}
				dm := richtext.TextStyle{State: &d.cellTxt, Styles: d.rich(th, cell, size, th.Fg, ri == 0), Shaper: th.Shaper}.Layout(mgtx)
				natural[c] = max(natural[c], dm.Size.X+2*px+1)
			}
		}
		if d.natural == nil {
			d.natural = map[int][]int{}
		}
		d.natural[i] = natural
	}
	widths := fitColumns(natural, w, gtx.Dp(minColumn))
	tw := 0
	for _, cw := range widths {
		tw += cw
	}
	m := op.Record(gtx.Ops)
	y := 0
	line := th.BorderSubtle
	calls := make([]op.CallOp, cols)
	for ri, r := range b.Rows {
		if ri > 0 {
			paint.FillShape(gtx.Ops, line, clip.Rect{Min: image.Pt(0, y), Max: image.Pt(tw, y+1)}.Op())
			y++
		}
		h := 0
		for c := range cols {
			var cell []Span
			if c < len(r) {
				cell = r[c]
			}
			cg := gtx
			cg.Constraints = gl.Constraints{Min: image.Pt(widths[c]-2*px, 0), Max: image.Pt(widths[c]-2*px, 1<<24)}
			al := text.Start
			if c < len(b.Align) {
				al = map[byte]text.Alignment{'c': text.Middle, 'r': text.End}[b.Align[c]]
			}
			cm := op.Record(gtx.Ops)
			var dm gl.Dimensions
			if d.Cell != nil && c < len(r) {
				dm = d.Cell(cg, i, ri, c, size, ri == 0, al)
			} else {
				key := part{i, 1 + ri*cols + c}
				if d.Select {
					dm = d.selText(cg, th, key, cell, size, th.Fg, ri == 0, al, 1.2)
				} else {
					st := d.state(key)
					d.clicked(gtx, st)
					dm = richtext.TextStyle{State: st, Styles: d.styled(key, th, cell, size, th.Fg, ri == 0), Shaper: th.Shaper, Alignment: al, LineHeightScale: 1.2}.Layout(cg)
				}
			}
			calls[c] = cm.Stop()
			h = max(h, dm.Size.Y)
		}
		rh := h + 2*py
		if ri == 0 {
			paint.FillShape(gtx.Ops, th.Surface, clip.Rect{Min: image.Pt(0, y), Max: image.Pt(tw, y+rh)}.Op())
		}
		x := 0
		for c := range cols {
			t := op.Offset(image.Pt(x+px, y+py)).Push(gtx.Ops)
			calls[c].Add(gtx.Ops)
			t.Pop()
			x += widths[c]
		}
		y += rh
	}
	x := 0
	for c := 0; c < cols-1; c++ {
		x += widths[c]
		paint.FillShape(gtx.Ops, line, clip.Rect{Min: image.Pt(x, 0), Max: image.Pt(x+1, y)}.Op())
	}
	call := m.Stop()
	rad := gtx.Dp(theme.RadiusPopover)
	extra := d.sideways(gtx, th, i, w, y, tw, rad, call)
	frame(gtx, image.Pt(min(tw, w), y), rad, line)
	return gl.Dimensions{Size: image.Pt(min(tw, w), y+extra)} // as wide as it shows: a chat's selection fills only it
}

// frame rings a box of size sz at the origin, corners rad: a crisp 1 px
// line inside its edge.
func frame(gtx gl.Context, sz image.Point, rad int, c color.NRGBA) {
	kit.EdgeRound(gtx, image.Rectangle{Max: sz}, rad, 1, c)
}

// fitColumns shares w between columns of the natural widths: each gets
// its natural width when all fit, else the narrow ones keep theirs and
// the rest share what is left, never under least.
func fitColumns(natural []int, w, least int) []int {
	out := make([]int, len(natural))
	sum := 0
	for _, n := range natural {
		sum += n
	}
	if sum <= w {
		copy(out, natural)
		return out
	}
	left, open := w, len(natural)
	fixed := make([]bool, len(natural))
	for changed := true; changed && open > 0; {
		changed = false
		share := left / open
		for c, n := range natural {
			if !fixed[c] && n <= share {
				out[c], fixed[c] = n, true
				left -= n
				open--
				changed = true
			}
		}
	}
	for c := range natural {
		if !fixed[c] {
			out[c] = max(left/max(open, 1), min(least, natural[c]))
		}
	}
	return out
}

// zoomClick makes a box sz at at a click that opens p in the lightbox:
// p.N is an image's index, -1 for a flowchart.
func (d *Doc) zoomClick(gtx gl.Context, p part, at, sz image.Point) {
	c := d.clicks[p]
	if c == nil {
		if d.clicks == nil {
			d.clicks = map[part]*widget.Clickable{}
		}
		c = &widget.Clickable{}
		d.clicks[p] = c
	}
	for c.Clicked(gtx) {
		d.zoom(p.Block, p.N)
	}
	t := op.Offset(at).Push(gtx.Ops)
	cg := gtx
	cg.Constraints = gl.Exact(sz)
	kit.Clickable(cg, c, func(gtx gl.Context) gl.Dimensions { return gl.Dimensions{Size: sz} })
	t.Pop()
}

// sourceButton draws the button that shows flowchart i as its source,
// or back as a chart, its right edge at right.
func (d *Doc) sourceButton(gtx gl.Context, th *theme.Theme, i, right int) {
	if d.srcBtns == nil {
		d.srcBtns = map[int]*widget.Clickable{}
	}
	c := d.srcBtns[i]
	if c == nil {
		c = &widget.Clickable{}
		d.srcBtns[i] = c
	}
	for c.Clicked(gtx) {
		if d.source == nil {
			d.source = map[int]bool{}
		}
		d.source[i] = !d.source[i]
		d.shape++
		gtx.Execute(op.InvalidateCmd{})
	}
	path := "m16 18 6-6-6-6M8 6l-6 6 6 6" // code
	if d.source[i] {
		path = "M3 3h7v7H3zM14 14h7v7h-7zM10 6.5h4v11" // two boxes and a line: the chart
	}
	m := op.Record(gtx.Ops)
	bd := kit.IconButton(gtx, th, c, kit.Ghost, kit.Small, func(gtx gl.Context, col color.NRGBA, size int) {
		sidebar.IconPath(gtx, path, size, col)
	})
	call := m.Stop()
	in := gtx.Dp(theme.SpaceXS)
	t := op.Offset(image.Pt(right-in-bd.Size.X, in)).Push(gtx.Ops)
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(image.Rectangle{Max: bd.Size}, gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
	call.Add(gtx.Ops)
	t.Pop()
}

// imgName is what an image is called in a line in its place.
func imgName(im Img) string {
	if im.Alt != "" {
		return im.Alt
	}
	return filepath.Base(im.Src)
}

func (d *Doc) images(gtx gl.Context, th *theme.Theme, i int, b *Block) gl.Dimensions {
	w := gtx.Constraints.Max.X
	sp := gtx.Dp(theme.SpaceS)
	x, y, rowH := 0, 0, 0
	for k, im := range b.Imgs {
		pic := Pic{Note: "Image not available"}
		if d.Picture != nil {
			pic = d.Picture(im, w)
		}
		var sz image.Point
		var draw func(at image.Point)
		rad := gtx.Dp(theme.RadiusPopover)
		if pic.Size != (image.Point{}) {
			sz = image.Pt(gtx.Dp(unit.Dp(pic.Size.X)), gtx.Dp(unit.Dp(pic.Size.Y)))
			if sz.X > w {
				sz = image.Pt(w, sz.Y*w/sz.X)
			}
			draw = func(at image.Point) {
				t := op.Offset(at).Push(gtx.Ops)
				cl := clip.UniformRRect(image.Rectangle{Max: sz}, rad).Push(gtx.Ops)
				s := float32(sz.X) / float32(pic.Size.X)
				a := op.Affine(f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(s, s))).Push(gtx.Ops)
				pic.Img.Add(gtx.Ops)
				paint.PaintOp{}.Add(gtx.Ops)
				a.Pop()
				cl.Pop()
				frame(gtx, sz, rad, th.BorderSubtle)
				t.Pop()
			}
		} else {
			// A panel in the image's place: its icon and its name, and why it
			// is not shown in a tooltip.
			px, py := gtx.Dp(theme.SpaceM), gtx.Dp(theme.SpaceS)
			chipSize := d.noteSize(th)
			is := gtx.Sp(chipSize)
			lg := gtx
			lg.Constraints = gl.Constraints{Max: image.Pt(max(0, w-2*px-is-py), 1<<24)}
			m := op.Record(gtx.Ops)
			dl := widget.Label{}.Layout(lg, th.Shaper, th.UIFont, chipSize, imgName(im), colorCall(gtx, th.TextQuiet))
			call := m.Stop()
			tip := d.tip(part{i, k})
			sz = image.Pt(dl.Size.X+2*px+is+py, dl.Size.Y+2*py)
			draw = func(at image.Point) {
				t := op.Offset(at).Push(gtx.Ops)
				r := image.Rectangle{Max: sz}
				paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(r, gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
				it := op.Offset(image.Pt(px, py+(dl.Size.Y-is)/2)).Push(gtx.Ops)
				sidebar.Icon(gtx, "image", is, th.TextQuiet)
				it.Pop()
				lt := op.Offset(image.Pt(px+is+py, py)).Push(gtx.Ops)
				call.Add(gtx.Ops)
				lt.Pop()
				below := 0
				if d.below > 0 {
					below = d.below - at.Y
				}
				tip.layout(gtx, th, sz, pic.Note, -at.X, w-at.X, below)
				t.Pop()
			}
		}
		if x > 0 && x+sz.X > w {
			x, y, rowH = 0, y+rowH+sp, 0
		}
		at := image.Pt(x, y)
		draw(at)
		if im.Link == "" && d.zoom != nil && pic.Size != (image.Point{}) {
			d.zoomClick(gtx, part{i, k}, at, sz)
		}
		if im.Link != "" {
			c := d.clicks[part{i, k}]
			if c == nil {
				if d.clicks == nil {
					d.clicks = map[part]*widget.Clickable{}
				}
				c = &widget.Clickable{}
				d.clicks[part{i, k}] = c
			}
			for c.Clicked(gtx) {
				if d.Follow != nil {
					d.Follow(im.Link)
				}
			}
			t := op.Offset(at).Push(gtx.Ops)
			cg := gtx
			cg.Constraints = gl.Exact(sz)
			kit.Clickable(cg, c, func(gtx gl.Context) gl.Dimensions {
				return gl.Dimensions{Size: sz}
			})
			t.Pop()
		}
		x += sz.X + sp
		rowH = max(rowH, sz.Y)
	}
	return gl.Dimensions{Size: image.Pt(w, y+rowH)}
}

// graph draws a flowchart on a panel, scaled down to the width.
func (d *Doc) graph(gtx gl.Context, th *theme.Theme, g *Graph) gl.Dimensions {
	w := gtx.Constraints.Max.X
	pad := gtx.Dp(theme.SpaceL)
	fs := th.Sp(theme.Body)
	panel := th.Surface
	fill := theme.Mix(panel, th.Primary, 0.14)
	ring := theme.Mix(panel, th.Primary, 0.65)
	edge := th.Muted

	lgtx := gtx
	lgtx.Constraints = gl.Constraints{Max: image.Pt(gtx.Dp(180), 1<<20)}
	n := len(g.Nodes)
	calls := make([]op.CallOp, n)
	texts := make([]image.Point, n)
	sizes := make([]image.Point, n)
	px, py := gtx.Dp(14), gtx.Dp(8)
	for k, nd := range g.Nodes {
		m := op.Record(gtx.Ops)
		dl := widget.Label{Alignment: text.Middle}.Layout(lgtx, th.Shaper, th.UIFont, fs, nd.Label, colorCall(gtx, th.Fg))
		calls[k], texts[k] = m.Stop(), dl.Size
		s := dl.Size.Add(image.Pt(2*px, 2*py))
		switch nd.Shape {
		case Diamond:
			s = image.Pt(dl.Size.X+2*dl.Size.Y+2*px, 5*dl.Size.Y/2+2*py)
		case Circle:
			side := max(s.X, s.Y)
			s = image.Pt(side, side)
		case Stadium:
			s.X += s.Y / 2
		}
		sizes[k] = s
	}
	elabels := make([]op.CallOp, len(g.Edges))
	esizes := make([]image.Point, len(g.Edges))
	widest := 0
	for k, e := range g.Edges {
		if e.Label == "" {
			continue
		}
		m := op.Record(gtx.Ops)
		dl := widget.Label{Alignment: text.Middle}.Layout(lgtx, th.Shaper, th.UIFont, th.Sp(theme.Small), e.Label, colorCall(gtx, th.Muted))
		elabels[k], esizes[k] = m.Stop(), dl.Size
		widest = max(widest, dl.Size.X)
	}
	rank := gtx.Dp(44)
	if widest > 0 {
		if g.Dir == "LR" || g.Dir == "RL" {
			rank = max(rank, widest+gtx.Dp(32))
		} else {
			rank = max(rank, 3*gtx.Sp(th.Sp(theme.Small))+gtx.Dp(24))
		}
	}
	// why: placing a big chart takes milliseconds, too long for each
	// frame; the nodes' sizes follow the theme and scale.
	gap := gtx.Dp(28)
	c, ok := d.graphs[g]
	if !ok || c.gap != gap || c.rank != rank || !slices.Equal(c.sizes, sizes) {
		c = placed{sizes, gap, rank, g.Layout(sizes, gap, rank)}
		if d.graphs == nil {
			d.graphs = map[*Graph]placed{}
		}
		d.graphs[g] = c
	}
	pl := c.pl
	// Subgraphs' boxes, around their nodes and the subgraphs in them,
	// a title line above; the chart grows to hold them.
	gpad, gtitle := gtx.Dp(theme.SpaceS), gtx.Sp(th.Sp(theme.Small))*3/2
	boxes := make([]image.Rectangle, len(g.Groups))
	for k := len(g.Groups) - 1; k >= 0; k-- {
		for _, nd := range g.Groups[k].Nodes {
			boxes[k] = boxes[k].Union(pl.Nodes[nd])
		}
		if !boxes[k].Empty() {
			boxes[k] = image.Rect(boxes[k].Min.X-gpad, boxes[k].Min.Y-gpad-gtitle, boxes[k].Max.X+gpad, boxes[k].Max.Y+gpad)
			if p := g.Groups[k].Parent; p >= 0 {
				boxes[p] = boxes[p].Union(boxes[k])
			}
		}
	}
	bounds := image.Rectangle{Max: pl.Size}
	for _, b := range boxes {
		bounds = bounds.Union(b)
	}
	scale := min(float32(1), float32(w-2*pad)/float32(max(bounds.Dx(), 1)))
	dw, dh := int(float32(bounds.Dx())*scale), int(float32(bounds.Dy())*scale)
	r := image.Rect(0, 0, w, dh+2*pad)
	rad := gtx.Dp(theme.RadiusPopover)
	paint.FillShape(gtx.Ops, panel, clip.UniformRRect(r, rad).Op(gtx.Ops))
	kit.Border(gtx, r, rad, 1, th.BorderSubtle) // the lightbox scales it
	cl := clip.UniformRRect(r, rad).Push(gtx.Ops)
	defer cl.Pop()
	a := op.Affine(f32.Affine2D{}.Offset(f32.Pt(float32(-bounds.Min.X), float32(-bounds.Min.Y))).Scale(f32.Point{}, f32.Pt(scale, scale)).Offset(f32.Pt(float32((w-dw)/2), float32(pad)))).Push(gtx.Ops)
	defer a.Pop()
	for k, b := range boxes {
		if b.Empty() {
			continue
		}
		rr := clip.UniformRRect(b, gtx.Dp(theme.RadiusCard))
		paint.FillShape(gtx.Ops, theme.Mix(panel, th.Fg, 0.04), rr.Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.BorderSubtle, clip.Stroke{Path: rr.Path(gtx.Ops), Width: float32(max(1, gtx.Dp(1)))}.Op())
		lg := lgtx
		lg.Constraints = gl.Constraints{Max: image.Pt(max(b.Dx()-2*gpad, 0), gtitle)}
		t := op.Offset(b.Min.Add(image.Pt(gpad, gpad/2))).Push(gtx.Ops)
		widget.Label{MaxLines: 1, Truncator: "…"}.Layout(lg, th.Shaper, semibold(th.UIFont), th.Sp(theme.Small), g.Groups[k].Label, colorCall(gtx, th.Muted))
		t.Pop()
	}

	stroke := float32(gtx.Dp(1.5))
	head := float32(gtx.Dp(8))
	for k, e := range g.Edges {
		pts := pl.Lines[k]
		if len(pts) < 2 {
			continue
		}
		fp := make([]f32.Point, len(pts))
		for j, p := range pts {
			fp[j] = f32.Pt(float32(p.X), float32(p.Y))
		}
		width := stroke
		if e.Thick {
			width *= 2
		}
		if e.Head {
			tip, from := fp[len(fp)-1], fp[len(fp)-2]
			dir := unitVec(tip.Sub(from))
			fp[len(fp)-1] = tip.Sub(dir.Mul(head * 0.8))
			arrowHead(gtx, edge, tip, dir, head)
		}
		polyline(gtx, edge, fp, width, e.Dotted)
	}
	for k, nd := range g.Nodes {
		nr := pl.Nodes[k]
		shape(gtx, nd.Shape, nr, fill, ring, stroke)
		c := nr.Min.Add(nr.Size().Sub(texts[k]).Div(2))
		t := op.Offset(c).Push(gtx.Ops)
		calls[k].Add(gtx.Ops)
		t.Pop()
	}
	for k := range g.Edges {
		if esizes[k] == (image.Point{}) || len(pl.Lines[k]) < 2 {
			continue
		}
		pts := pl.Lines[k]
		m := len(pts) / 2
		mid := pts[m-1].Add(pts[m]).Div(2)
		if len(pts)%2 == 1 {
			mid = pts[m]
		}
		lr := image.Rectangle{Min: mid.Sub(esizes[k].Div(2)), Max: mid.Sub(esizes[k].Div(2)).Add(esizes[k])}
		paint.FillShape(gtx.Ops, panel, clip.UniformRRect(lr.Inset(-gtx.Dp(theme.SpaceXS)), gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
		t := op.Offset(lr.Min).Push(gtx.Ops)
		elabels[k].Add(gtx.Ops)
		t.Pop()
	}
	return gl.Dimensions{Size: r.Max}
}

func unitVec(p f32.Point) f32.Point {
	l := float32(math.Hypot(float64(p.X), float64(p.Y)))
	if l == 0 {
		return f32.Point{}
	}
	return p.Div(l)
}

func polyline(gtx gl.Context, c color.NRGBA, pts []f32.Point, width float32, dotted bool) {
	var p clip.Path
	p.Begin(gtx.Ops)
	if !dotted {
		p.MoveTo(pts[0])
		for _, q := range pts[1:] {
			p.LineTo(q)
		}
	} else {
		dash, space := width*3, width*2.5
		for k := 1; k < len(pts); k++ {
			a, b := pts[k-1], pts[k]
			dv := unitVec(b.Sub(a))
			l := float32(math.Hypot(float64(b.X-a.X), float64(b.Y-a.Y)))
			for s := float32(0); s < l; s += dash + space {
				p.MoveTo(a.Add(dv.Mul(s)))
				p.LineTo(a.Add(dv.Mul(min(s+dash, l))))
			}
		}
	}
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: p.End(), Width: width}.Op())
}

func arrowHead(gtx gl.Context, c color.NRGBA, tip, dir f32.Point, size float32) {
	n := f32.Pt(-dir.Y, dir.X)
	base := tip.Sub(dir.Mul(size))
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(tip)
	p.LineTo(base.Add(n.Mul(size / 2)))
	p.LineTo(base.Sub(n.Mul(size / 2)))
	p.Close()
	paint.FillShape(gtx.Ops, c, clip.Outline{Path: p.End()}.Op())
}

func shape(gtx gl.Context, s Shape, r image.Rectangle, fill, ring color.NRGBA, width float32) {
	var path clip.PathSpec
	switch s {
	case Diamond:
		c := r.Min.Add(r.Max).Div(2)
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(f32.Pt(float32(c.X), float32(r.Min.Y)))
		p.LineTo(f32.Pt(float32(r.Max.X), float32(c.Y)))
		p.LineTo(f32.Pt(float32(c.X), float32(r.Max.Y)))
		p.LineTo(f32.Pt(float32(r.Min.X), float32(c.Y)))
		p.Close()
		path = p.End()
	case Circle:
		path = clip.Ellipse(r).Path(gtx.Ops)
	default:
		rad := gtx.Dp(theme.RadiusControl)
		switch s {
		case Round:
			rad = gtx.Dp(theme.RadiusCard)
		case Stadium:
			rad = r.Dy() / 2
		}
		path = clip.UniformRRect(r, rad).Path(gtx.Ops)
	}
	paint.FillShape(gtx.Ops, fill, clip.Outline{Path: path}.Op())
	paint.FillShape(gtx.Ops, ring, clip.Stroke{Path: path, Width: width}.Op())
}

// tipPlace is where a tooltip box goes for a target sz at the origin:
// under it, moved left to end by right but never left of left, and above
// it when a positive below leaves no room under it.
func tipPlace(sz, box image.Point, left, right, below, gap int) image.Point {
	x := max(min(0, right-box.X), left)
	y := sz.Y + gap
	if below > 0 && y+box.Y > below {
		y = -gap - box.Y
	}
	return image.Pt(x, y)
}

// tipDelay is how long the pointer rests on a missing image before its
// tooltip shows, as the type spec sets for tooltips.
const tipDelay = 500 * time.Millisecond

// hoverTip is a tooltip's hover state: whether the pointer is on its
// target, and since when.
type hoverTip struct {
	h     gesture.Hover
	since time.Time
}

// tip is part p's tooltip state, made the first time.
func (d *Doc) tip(p part) *hoverTip {
	t := d.tips[p]
	if t == nil {
		if d.tips == nil {
			d.tips = map[part]*hoverTip{}
		}
		t = &hoverTip{}
		d.tips[p] = t
	}
	return t
}

// layout takes hover over a target sz at the origin and, once the
// pointer has rested on it for tipDelay, draws text under it over
// everything, as pitwall's tooltips look: wrapped and kept between left
// and right, and above the target when it does not fit below, a
// positive below.
func (t *hoverTip) layout(gtx gl.Context, th *theme.Theme, sz image.Point, text string, left, right, below int) {
	cl := clip.Rect{Max: sz}.Push(gtx.Ops)
	on := t.h.Update(gtx.Source)
	t.h.Add(gtx.Ops)
	cl.Pop()
	if !on || text == "" {
		t.since = time.Time{}
		return
	}
	if t.since.IsZero() {
		t.since = gtx.Now
	}
	if gtx.Now.Sub(t.since) < tipDelay {
		gtx.Execute(op.InvalidateCmd{At: t.since.Add(tipDelay)})
		return
	}
	m := op.Record(gtx.Ops)
	lg := gtx
	pad := image.Pt(gtx.Dp(theme.SpaceS), gtx.Dp(theme.SpaceXS))
	lg.Constraints = gl.Constraints{Max: image.Pt(max(right-left-2*pad.X, 1), 1<<20)}
	lc := op.Record(gtx.Ops)
	dl := widget.Label{MaxLines: 4, Truncator: "…"}.Layout(lg, th.Shaper, th.UIFont, th.Sp(theme.Small), text, colorCall(gtx, th.Fg))
	call := lc.Stop()
	box := dl.Size.Add(pad.Mul(2))
	o := op.Offset(tipPlace(sz, box, left, right, below, gtx.Dp(theme.SpaceXS))).Push(gtx.Ops)
	kit.Surface(gtx, image.Rectangle{Max: box}, gtx.Dp(theme.RadiusControl), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	lo := op.Offset(pad).Push(gtx.Ops)
	call.Add(gtx.Ops)
	lo.Pop()
	o.Pop()
	op.Defer(gtx.Ops, m.Stop())
}
