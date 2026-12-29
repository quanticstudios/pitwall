package mdview

import (
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// hit is a match of the find bar's text: runes [lo, hi) of the text key
// names, in block key.Block.
type hit struct {
	key    part
	lo, hi int
}

// finder is the reader's find bar: its text, the matches in the file
// and which one is current.
type finder struct {
	on    bool
	ed    widget.Editor
	q     string // the text hits are for
	gen   int    // the View.docGen hits are for
	hits  []hit
	m     map[part][][2]int // hits by text, built once per hits
	cur   int
	jump  bool // scroll to the current hit
	close widget.Clickable
}

// texts is each text of doc the reader draws selectable, by key, in
// order: a paragraph's or heading's, a table's cells, a code block's.
func texts(doc []Block, each func(key part, s string)) {
	for i := range doc {
		b := &doc[i]
		switch b.Kind {
		case Para, Heading:
			if !b.Summary {
				each(part{i, 0}, Detab(plain(b.Spans)))
			}
		case Code:
			each(part{i, -1}, Detab(b.Text))
		case Mermaid:
			if b.Graph == nil {
				each(part{i, -1}, Detab(b.Text))
			}
		case Table:
			cols := 0
			for _, r := range b.Rows {
				cols = max(cols, len(r))
			}
			for ri, r := range b.Rows {
				for c, cell := range r {
					each(part{i, 1 + ri*cols + c}, Detab(plain(cell)))
				}
			}
		}
	}
}

// findAll is every match of q in doc's texts, case ignored, in order.
func findAll(doc []Block, q string) []hit {
	needle := []rune(strings.ToLower(q))
	if len(needle) == 0 {
		return nil
	}
	var out []hit
	texts(doc, func(key part, s string) {
		rs := []rune(s)
		for k := range rs {
			rs[k] = unicode.ToLower(rs[k])
		}
		for k := 0; k+len(needle) <= len(rs); {
			if slices.Equal(rs[k:k+len(needle)], needle) {
				out = append(out, hit{key, k, k + len(needle)})
				k += len(needle)
				continue
			}
			k++
		}
	})
	return out
}

// open shows the find bar with its text selected, so typing replaces it.
func (f *finder) open(gtx gl.Context) {
	f.on = true
	f.ed.SetCaret(f.ed.Len(), 0)
	gtx.Execute(key.FocusCmd{Tag: &f.ed})
}

// step moves to the next match, or the one before for back.
func (f *finder) step(back bool) {
	if len(f.hits) == 0 {
		return
	}
	if back {
		f.cur = (f.cur + len(f.hits) - 1) % len(f.hits)
	} else {
		f.cur = (f.cur + 1) % len(f.hits)
	}
	f.jump = true
}

// update finds the editor's text again, with find, when it or the file
// changed.
func (f *finder) update(gen int, find func(q string) []hit) {
	q := f.ed.Text()
	if q == f.q && gen == f.gen {
		return
	}
	// a reload keeps the place; new text goes to its first match
	f.jump = q != f.q && q != ""
	f.q, f.gen, f.hits, f.m = q, gen, find(q), nil
	if f.jump || f.cur >= len(f.hits) {
		f.cur = 0
	}
	f.jump = f.jump && len(f.hits) > 0
}

// marks gives d the matches to paint, by text.
func (f *finder) marks(d *Doc) {
	d.marks, d.markCur = nil, hit{key: part{-1, 0}}
	if !f.on || len(f.hits) == 0 {
		return
	}
	if f.m == nil {
		f.m = map[part][][2]int{}
		for _, h := range f.hits {
			f.m[h.key] = append(f.m[h.key], [2]int{h.lo, h.hi})
		}
	}
	d.marks = f.m
	d.markCur = f.hits[f.cur]
}

// paintMarks fills the matches in key's text behind it, the current one
// stronger.
func (d *Doc) paintMarks(gtx gl.Context, th *theme.Theme, key part, sl *widget.Selectable, rg []widget.Region) []widget.Region {
	ms := d.marks[key]
	if len(ms) == 0 {
		return rg
	}
	soft, strong := theme.Mix(th.Bg, th.Yellow, 0.3), theme.Mix(th.Bg, th.Yellow, 0.65)
	for _, m := range ms {
		c := soft
		if d.markCur.key == key && d.markCur.lo == m[0] {
			c = strong
		}
		rg = sl.Regions(m[0], m[1], rg[:0])
		for _, g := range rg {
			paint.FillShape(gtx.Ops, c, clip.UniformRRect(g.Bounds, gtx.Dp(2)).Op(gtx.Ops))
		}
	}
	return rg
}

// bar draws the find bar at the top right of area: the editor, "n of m"
// and the close button.
func (f *finder) bar(gtx gl.Context, th *theme.Theme, area image.Rectangle) {
	for f.close.Clicked(gtx) {
		f.on = false
	}
	if !f.on {
		return
	}
	pad := gtx.Dp(theme.SpaceS)
	w := min(gtx.Dp(360), area.Dx()-2*pad)
	if w <= 0 {
		return
	}
	h := gtx.Dp(36)
	r := image.Rect(area.Max.X-pad-w, area.Min.Y+pad, area.Max.X-pad, area.Min.Y+pad+h)
	t := op.Offset(r.Min).Push(gtx.Ops)
	defer t.Pop()
	kit.Surface(gtx, image.Rectangle{Max: r.Size()}, gtx.Dp(theme.RadiusControl), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	is := gtx.Dp(14)
	it := op.Offset(image.Pt(pad, (h-is)/2)).Push(gtx.Ops)
	sidebar.Icon(gtx, "search", is, th.Muted)
	it.Pop()
	// right to left: close, count, then the editor in what is left
	cg := gtx
	cg.Constraints = gl.Constraints{Max: r.Size()}
	m := op.Record(gtx.Ops)
	cd := kit.IconButton(cg, th, &f.close, kit.Ghost, kit.Small, func(gtx gl.Context, c color.NRGBA, size int) { sidebar.Icon(gtx, "x", size, c) })
	call := m.Stop()
	x := w - gtx.Dp(theme.SpaceXS) - cd.Size.X
	ct := op.Offset(image.Pt(x, (h-cd.Size.Y)/2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	ct.Pop()
	count := ""
	switch {
	case f.q == "":
	case len(f.hits) == 0:
		count = "No matches"
	default:
		count = strconv.Itoa(f.cur+1) + " of " + strconv.Itoa(len(f.hits))
		if len(f.hits) == maxHits {
			count += "+"
		}
	}
	if count != "" {
		lg := gtx
		lg.Constraints = gl.Constraints{Max: image.Pt(w/2, h)}
		m := op.Record(gtx.Ops)
		dl := widget.Label{MaxLines: 1}.Layout(lg, th.Shaper, th.UIFont, th.Sp(theme.Small), count, colorCall(gtx, th.TextQuiet))
		call := m.Stop()
		x -= dl.Size.X + pad
		lt := op.Offset(image.Pt(x, (h-dl.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		lt.Pop()
	}
	ex := pad + is + pad
	eg := gtx
	eg.Constraints = gl.Constraints{Max: image.Pt(max(x-pad-ex, 1), h)}
	m = op.Record(gtx.Ops)
	f.ed.SingleLine = true
	ed := f.ed.Layout(eg, th.Shaper, th.UIFont, th.Sp(theme.Body), colorCall(gtx, th.Fg), colorCall(gtx, theme.Mix(th.Surface, th.Primary, 0.35)))
	call = m.Stop()
	et := op.Offset(image.Pt(ex, (h-ed.Size.Y)/2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	et.Pop()
	if f.ed.Len() == 0 {
		hg := eg
		lt := op.Offset(image.Pt(ex, (h-ed.Size.Y)/2)).Push(gtx.Ops)
		widget.Label{MaxLines: 1}.Layout(hg, th.Shaper, th.UIFont, th.Sp(theme.Body), "Find in file", colorCall(gtx, th.TextQuiet))
		lt.Pop()
	}
}
