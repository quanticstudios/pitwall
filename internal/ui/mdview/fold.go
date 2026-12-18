package mdview

import (
	"image"
	"image/color"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// foldIndent is how far a <details> body sits right of the fold it is
// in: its summary's chevron, so the body lines up with the summary text.
const foldIndent unit.Dp = 20

// summaryOf is the index of fold f's summary block, -1 for none.
func (d *Doc) summaryOf(f int) int {
	if d.sums == nil {
		d.sums = map[int]int{}
		for i, b := range d.blocks {
			if b.Summary {
				d.sums[b.Fold] = i
			}
		}
	}
	if i, ok := d.sums[f]; ok {
		return i
	}
	return -1
}

// isOpen reports whether fold f's body shows when its parents' do: as
// the reader toggled it, else as its <details> starts.
func (d *Doc) isOpen(f int) bool {
	if o, ok := d.open[f]; ok {
		return o
	}
	s := d.summaryOf(f)
	return s < 0 || d.blocks[s].Open
}

// Shown reports whether block i shows: every <details> it is in is open.
// A summary shows when the folds around its own do.
func (d *Doc) Shown(i int) bool {
	b := &d.blocks[i]
	f := b.Fold
	if b.Summary {
		f = b.Parent
	}
	for f != 0 {
		s := d.summaryOf(f)
		if s < 0 {
			return true
		}
		if !d.isOpen(f) {
			return false
		}
		f = d.blocks[s].Parent
	}
	return true
}

// depth is how many folds block i sits in, its own summary's not
// counted.
func (d *Doc) depth(i int) int {
	b := &d.blocks[i]
	f := b.Fold
	if b.Summary {
		f = b.Parent
	}
	n := 0
	for f != 0 {
		s := d.summaryOf(f)
		if s < 0 {
			break
		}
		n++
		f = d.blocks[s].Parent
	}
	return n
}

// reveal opens every fold block i is in, so a link to it lands on it.
func (d *Doc) reveal(i int) {
	b := &d.blocks[i]
	f := b.Fold
	if b.Summary {
		f = b.Parent
	}
	for f != 0 {
		s := d.summaryOf(f)
		if s < 0 {
			return
		}
		d.setOpen(f, true)
		f = d.blocks[s].Parent
	}
}

func (d *Doc) setOpen(f int, o bool) {
	if d.open == nil {
		d.open = map[int]bool{}
	}
	d.open[f] = o
}

// summary draws block i, a <details> summary: a chevron, then its text;
// a click anywhere on the row opens or closes the fold.
func (d *Doc) summary(gtx gl.Context, th *theme.Theme, i int, b *Block, fg color.NRGBA) gl.Dimensions {
	if d.folds == nil {
		d.folds = map[int]*widget.Clickable{}
	}
	c := d.folds[b.Fold]
	if c == nil {
		c = &widget.Clickable{}
		d.folds[b.Fold] = c
	}
	for c.Clicked(gtx) {
		d.setOpen(b.Fold, !d.isOpen(b.Fold))
		gtx.Execute(op.InvalidateCmd{})
	}
	in := gtx.Dp(foldIndent)
	w := gtx.Constraints.Max.X
	tg := gtx
	tg.Constraints.Max.X = max(w-in, 0)
	m := op.Record(gtx.Ops)
	td := d.richText(tg, th, part{i, 0}, b.Spans, d.size(th), fg, false)
	call := m.Stop()
	sz := image.Pt(w, td.Size.Y)
	return kit.Clickable(gtx, c, func(gtx gl.Context) gl.Dimensions {
		if c.Hovered() {
			pad := gtx.Dp(theme.Space2XS)
			paint.FillShape(gtx.Ops, th.Hover, clip.UniformRRect(image.Rect(-pad, -pad, min(in+td.Size.X+gtx.Dp(theme.SpaceS), w)+pad, sz.Y+pad), gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
		}
		chev := "chevron-right"
		if d.isOpen(b.Fold) {
			chev = "chevron-down"
		}
		is := gtx.Dp(14)
		line := min(td.Size.Y, gtx.Sp(d.size(th))*7/5)
		t := op.Offset(image.Pt(0, (line-is)/2)).Push(gtx.Ops)
		sidebar.Icon(gtx, chev, is, th.Muted)
		t.Pop()
		t = op.Offset(image.Pt(in, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		t.Pop()
		return gl.Dimensions{Size: sz}
	})
}
