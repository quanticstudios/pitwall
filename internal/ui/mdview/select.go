package mdview

import (
	"image"
	"image/color"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/font"
	"gioui.org/io/clipboard"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/syntax"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// selText is a text drawn selectable: its runes, the ranges that take
// another font, color, link or strike line, and the links' clicks.
type selText struct {
	sl     widget.Selectable
	txt    string
	styles []text.Style
	colors []widget.TextColor
	links  []linkRun
	strike [][2]int
	clicks map[[2]int]*widget.Clickable // by link and region
	rg     []widget.Region
}

// linkRun is runes [lo, hi) of a text, a link to url.
type linkRun struct {
	lo, hi int
	url    string
}

// selState is key's selectable text, made from spans the first time
// after Set or a change of theme.
func (d *Doc) selState(key part, th *theme.Theme, spans []Span, base font.Font, size unit.Sp, c color.NRGBA) *selText {
	if st := d.sels[key]; st != nil {
		return st
	}
	if d.sels == nil {
		d.sels = map[part]*selText{}
	}
	st := &selText{}
	link := th.Readable(th.Blue, th.Bg)
	code := th.Readable(theme.Mix(th.Fg, th.Purple, 0.45), th.Bg)
	if d.Code != (color.NRGBA{}) {
		code = d.Code
	}
	var b strings.Builder
	n := 0
	for _, s := range spans {
		t := Detab(s.Text)
		k := utf8.RuneCountInString(t)
		if f, scale, ok := SpanFont(th, base, s, d.mono); ok {
			st.styles = append(st.styles, text.Style{Start: n, End: n + k, Font: f, Scale: scale})
		}
		col := c
		switch {
		case s.Link != "":
			col = link
			st.links = append(st.links, linkRun{n, n + k, s.Link})
		case s.Mono:
			col = code
		case s.Strike:
			col = th.TextQuiet
		}
		if s.Strike {
			st.strike = append(st.strike, [2]int{n, n + k})
		}
		if col != c {
			st.colors = append(st.colors, widget.TextColor{Start: n, End: n + k, Color: col})
		}
		b.WriteString(t)
		n += k
	}
	st.txt = b.String()
	d.sels[key] = st
	return st
}

// selColor is a selection's highlight, as the chat's.
func selColor(th *theme.Theme) color.NRGBA { return theme.Mix(th.Bg, th.Primary, 0.42) }

// selText draws spans selectable, wrapped to the width: a drag selects,
// and Ctrl+C copies the selection. Links are clickable, underlined under
// the pointer, and name themselves in d.hover; struck text has its line.
func (d *Doc) selText(gtx gl.Context, th *theme.Theme, key part, spans []Span, size unit.Sp, c color.NRGBA, heading bool, al text.Alignment, lineScale float32) gl.Dimensions {
	base := th.UIFont
	if heading {
		base.Weight = font.SemiBold
	}
	st := d.selState(key, th, spans, base, size, c)
	sl := &st.sl
	sl.SetText(st.txt)
	sl.Styles, sl.Colors, sl.Alignment = st.styles, st.colors, al
	sl.LineHeight, sl.LineHeightScale = d.lineHeight(size)
	if lineScale > 0 {
		sl.LineHeight, sl.LineHeightScale = 0, lineScale
	}
	if al == text.Start {
		gtx.Constraints.Min.X = 0
	}
	tm := op.Record(gtx.Ops)
	dims := sl.Layout(gtx, th.Shaper, base, size, colorCall(gtx, c), colorCall(gtx, selColor(th)))
	tc := tm.Stop()
	st.rg = d.paintMarks(gtx, th, key, sl, st.rg) // under the text
	tc.Add(gtx.Ops)
	if sl.Focused() {
		d.focused = sl
	}
	em := gtx.Sp(size)
	thin := max(1, gtx.Dp(1))
	for _, r := range st.strike {
		st.rg = sl.Regions(r[0], r[1], st.rg[:0])
		for _, g := range st.rg {
			y := g.Bounds.Max.Y - g.Baseline - em*27/100
			paint.FillShape(gtx.Ops, th.TextQuiet, clip.Rect{Min: image.Pt(g.Bounds.Min.X, y), Max: image.Pt(g.Bounds.Max.X, y+thin)}.Op())
		}
	}
	lc := th.Readable(th.Blue, th.Bg)
	for li, l := range st.links {
		st.rg = sl.Regions(l.lo, l.hi, st.rg[:0])
		hovered := false
		for j := range st.rg {
			hovered = hovered || st.click(li, j).Hovered()
		}
		for j, g := range st.rg {
			ck := st.click(li, j)
			for ck.Clicked(gtx) {
				if d.Follow != nil {
					d.Follow(l.url)
				}
			}
			if hovered {
				y := g.Bounds.Max.Y - g.Baseline + gtx.Dp(theme.Space2XS)
				paint.FillShape(gtx.Ops, lc, clip.Rect{Min: image.Pt(g.Bounds.Min.X, y), Max: image.Pt(g.Bounds.Max.X, y+thin)}.Op())
			}
			t := op.Offset(g.Bounds.Min).Push(gtx.Ops)
			cg := gtx
			cg.Constraints = gl.Exact(g.Bounds.Size())
			kit.Clickable(cg, ck, func(gtx gl.Context) gl.Dimensions { return gl.Dimensions{Size: gtx.Constraints.Min} })
			t.Pop()
		}
		if hovered {
			d.hover = l.url
		}
	}
	return dims
}

// click is link li's region j's click.
func (st *selText) click(li, j int) *widget.Clickable {
	if st.clicks == nil {
		st.clicks = map[[2]int]*widget.Clickable{}
	}
	c := st.clicks[[2]int{li, j}]
	if c == nil {
		c = &widget.Clickable{}
		st.clicks[[2]int{li, j}] = c
	}
	return c
}

// synColors is each token kind's color on a code block, the theme's
// terminal palette as the chat's code cards map it.
func synColors(th *theme.Theme) [syntax.Header + 1]color.NRGBA {
	on := func(c color.NRGBA) color.NRGBA { return th.Readable(c, th.Surface) }
	return [syntax.Header + 1]color.NRGBA{
		syntax.Plain:   th.Fg,
		syntax.Keyword: on(th.ANSI[5]),
		syntax.String:  on(th.ANSI[2]),
		syntax.Number:  on(th.ANSI[3]),
		syntax.Func:    on(th.ANSI[4]),
		syntax.Type:    on(th.ANSI[6]),
		syntax.Comment: th.Muted,
		syntax.Tag:     on(th.ANSI[1]),
		syntax.Punct:   theme.Mix(th.Fg, th.Muted, 0.6),
		syntax.Added:   on(th.Green),
		syntax.Removed: on(th.Red),
		syntax.Hunk:    on(th.Blue),
		syntax.Header:  th.Muted,
	}
}

// codeState is block i's code, detabbed and highlighted in lang, made
// once after Set or a change of theme.
func (d *Doc) codeState(th *theme.Theme, i int, src, lang string) *selText {
	key := part{i, -1}
	if st := d.sels[key]; st != nil {
		return st
	}
	if d.sels == nil {
		d.sels = map[part]*selText{}
	}
	st := &selText{txt: Detab(src)}
	pal := synColors(th)
	it := th.MonoFont
	it.Style = font.Italic
	for _, t := range syntax.Lex(lang, st.txt) {
		st.colors = append(st.colors, widget.TextColor{Start: t.Start, End: t.End, Color: pal[t.Kind]})
		if t.Kind == syntax.Comment {
			st.styles = append(st.styles, text.Style{Start: t.Start, End: t.End, Font: it, Scale: 1})
		}
	}
	d.sels[key] = st
	return st
}

// copiedFor is how long a code block's Copy button shows its check.
const copiedFor = 1500 * time.Millisecond

// copyButton draws block i's Copy button with its right edge at right,
// top at top; a click puts src on the clipboard.
func (d *Doc) copyButton(gtx gl.Context, th *theme.Theme, i, right, top int, src string) {
	if d.copies == nil {
		d.copies = map[int]*widget.Clickable{}
	}
	c := d.copies[i]
	if c == nil {
		c = &widget.Clickable{}
		d.copies[i] = c
	}
	for c.Clicked(gtx) {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(src))})
		d.copiedAt, d.copiedBlock = gtx.Now, i
	}
	ic := "clipboard"
	if d.copiedBlock == i && !d.copiedAt.IsZero() {
		if left := copiedFor - gtx.Now.Sub(d.copiedAt); left > 0 {
			ic = "check"
			gtx.Execute(op.InvalidateCmd{At: d.copiedAt.Add(copiedFor)})
		}
	}
	m := op.Record(gtx.Ops)
	bd := kit.IconButton(gtx, th, c, kit.Ghost, kit.Small, func(gtx gl.Context, col color.NRGBA, size int) {
		sidebar.Icon(gtx, ic, size, col)
	})
	call := m.Stop()
	t := op.Offset(image.Pt(right-bd.Size.X, top)).Push(gtx.Ops)
	r := image.Rectangle{Max: bd.Size}
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(r, gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
	call.Add(gtx.Ops)
	t.Pop()
}
