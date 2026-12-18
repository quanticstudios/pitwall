package mdview

import (
	"image"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// outline is the reader's list of the file's headings: a click on one
// scrolls to it.
type outline struct {
	on    bool
	list  widget.List
	rows  []widget.Clickable
	heads []int // the headings' blocks
	gen   int   // the View.docGen heads are for
}

// tocDepth is the deepest heading the outline lists.
const tocDepth = 3

// headings is doc's headings down to tocDepth, by block.
func headings(doc []Block) []int {
	var out []int
	for i, b := range doc {
		if b.Kind == Heading && b.Level <= tocDepth && plain(b.Spans) != "" {
			out = append(out, i)
		}
	}
	return out
}

// layout draws the outline under the header at the left of area and
// returns the slug of a heading clicked, "" for none.
func (o *outline) layout(gtx gl.Context, th *theme.Theme, area image.Rectangle, doc []Block, gen int) string {
	if !o.on {
		return ""
	}
	if o.gen != gen || o.heads == nil {
		o.heads, o.gen = headings(doc), gen
		o.rows = make([]widget.Clickable, len(o.heads))
	}
	picked := ""
	for k := range o.rows {
		for o.rows[k].Clicked(gtx) {
			picked = doc[o.heads[k]].Slug
		}
	}
	if picked != "" {
		o.on = false
		return picked
	}
	pad := gtx.Dp(theme.SpaceS)
	w := min(gtx.Dp(300), area.Dx()-2*pad)
	if w <= 0 {
		return ""
	}
	rowH := gtx.Dp(30)
	h := min(max(len(o.heads), 1)*rowH+2*pad, area.Dy()-2*pad)
	r := image.Rect(area.Min.X+pad, area.Min.Y+pad, area.Min.X+pad+w, area.Min.Y+pad+h)
	t := op.Offset(r.Min).Push(gtx.Ops)
	defer t.Pop()
	box := image.Rectangle{Max: r.Size()}
	kit.Surface(gtx, box, gtx.Dp(theme.RadiusPopover), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	if len(o.heads) == 0 {
		label(gtx, th, image.Pt(2*pad, pad), rowH, w-4*pad, th.UIFont, th.Sp(theme.Body), th.TextQuiet, "No headings")
		return ""
	}
	defer clip.Rect(box).Push(gtx.Ops).Pop()
	lt := op.Offset(image.Pt(0, pad)).Push(gtx.Ops)
	defer lt.Pop()
	lg := gtx
	lg.Constraints = gl.Exact(image.Pt(w, h-2*pad))
	o.list.Axis = gl.Vertical
	o.list.Layout(lg, len(o.heads), func(gtx gl.Context, k int) gl.Dimensions {
		b := &doc[o.heads[k]]
		sz := image.Pt(w, rowH)
		return kit.Clickable(gtx, &o.rows[k], func(gtx gl.Context) gl.Dimensions {
			if o.rows[k].Hovered() {
				paint.FillShape(gtx.Ops, th.Hover, clip.Rect{Max: sz}.Op())
			}
			in := 2*pad + (b.Level-1)*gtx.Dp(14)
			f, c := th.UIFont, th.Muted
			if b.Level == 1 {
				f, c = semibold(f), th.Fg
			}
			label(gtx, th, image.Pt(in, 0), rowH, w-in-pad, f, th.Sp(theme.Body), c, plain(b.Spans))
			return gl.Dimensions{Size: sz}
		})
	})
	return ""
}
