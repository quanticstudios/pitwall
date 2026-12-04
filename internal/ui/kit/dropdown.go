package kit

import (
	"image"
	"image/color"
	"time"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// DropdownItem is one row of an open Dropdown. Btn is the row's
// clickable, owned by the caller so it keeps its id across frames.
type DropdownItem struct {
	Btn    *widget.Clickable
	Label  string
	Detail string // right-aligned in a quieter color, such as a count
}

// DropdownStyle is how a Dropdown's list draws.
type DropdownStyle struct {
	Level       int         // the panel's elevation
	Fill, Hover color.NRGBA // the panel's fill and a hovered row's
	Pad         unit.Dp     // between the panel's edge and its rows
	Radius      unit.Dp     // a hovered or picked row's corner
	Rise        unit.Dp     // how far it rises as it pops in; 0 draws it at once
	Check       IconFunc    // when set, the picked row reads medium and ends in it
}

// Dropdown is the open list of a dropdown control: rows of choices that
// close on a press anywhere outside, which still reaches what is under
// it. Up and Down move a keyboard row, Enter picks it, Esc closes, and
// closing gives the keyboard back to what had it before. The caller owns
// whether it is open and draws the trigger; call Open when it opens and
// Close when it shuts the list itself.
type Dropdown struct {
	// Block is where a press outside the list closes it without reaching
	// what is under, in Layout's coordinates. Zero blocks nowhere.
	Block image.Rectangle
	// Bounds, when not empty, is the area the list stays in, in Layout's
	// coordinates, such as the window: a list that runs past its foot
	// opens above Anchor when there is more room there, and a list taller
	// than its room scrolls. Zero leaves the list at Layout's at, whole.
	Bounds image.Rectangle
	// Anchor is the trigger, in Layout's coordinates, that a list flips
	// above; empty never flips.
	Anchor image.Rectangle

	opened   time.Time
	focus    bool      // take the keyboard on the next frame
	prev     event.Tag // what had the keyboard before
	hi       int       // the keyboard row
	keyed    bool      // an arrow key moved hi: draw it
	backdrop int
	blocker  int
	panel    int
	list     layout.List
	rect     image.Rectangle // where Layout last drew the list
}

// Open readies d for a list opening now: the keyboard moves to it on its
// next Layout, starting on the picked row.
func (d *Dropdown) Open(now time.Time) {
	d.opened, d.focus, d.hi, d.keyed = now, true, -1, false
	d.list.Position = layout.Position{}
}

// Rect is where Layout last drew the list, in its coordinates.
func (d *Dropdown) Rect() image.Rectangle { return d.rect }

// Close gives the keyboard back to what had it before the list opened,
// if the list still has it. Layout does this itself when it reports done.
func (d *Dropdown) Close(gtx layout.Context) {
	d.focus = false
	if gtx.Source.Focused(d) {
		gtx.Execute(key.FocusCmd{Tag: d.prev})
	}
}

// dropdownRowH is a row's height.
const dropdownRowH unit.Dp = 30

// DropdownSize is the size of the list of n rows, w wide, in st.
func DropdownSize(gtx layout.Context, w, n int, st DropdownStyle) image.Point {
	return image.Pt(w, 2*gtx.Dp(st.Pad)+n*gtx.Dp(dropdownRowH))
}

// Layout draws the list with its top-left at at, w wide, over everything
// else (it is deferred), with row sel picked (-1 for none). It returns the
// row picked this frame, or -1, and whether the list should close: after
// a pick, a press outside it or Esc.
func (d *Dropdown) Layout(gtx layout.Context, th *theme.Theme, at image.Point, w int, items []DropdownItem, sel int, st DropdownStyle) (picked int, done bool) {
	picked = -1
	for i := range items {
		for items[i].Btn.Clicked(gtx) {
			picked, done = i, true
		}
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &d.backdrop, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			done = true
		}
	}
	for _, tag := range []event.Tag{&d.panel, &d.blocker} {
		for {
			if _, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press}); !ok {
				break
			}
		}
	}
	if d.focus {
		d.focus = false
		d.hi = sel
		d.prev = gtx.Source.Focus()
		gtx.Execute(key.FocusCmd{Tag: d})
	}
	previous := d.hi
	if p, closed := d.keys(gtx, len(items)); closed {
		done = true
		if p >= 0 {
			picked = p
		}
	}
	if done {
		d.Close(gtx)
	}

	m := op.Record(gtx.Ops)
	if !d.Block.Empty() {
		bl := clip.Rect(d.Block).Push(gtx.Ops)
		event.Op(gtx.Ops, &d.blocker)
		bl.Pop()
	}
	bg := clip.Rect{Min: image.Pt(-1<<14, -1<<14), Max: image.Pt(1<<14, 1<<14)}.Push(gtx.Ops)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, &d.backdrop)
	pass.Pop()
	bg.Pop()
	pad, rowH := gtx.Dp(st.Pad), gtx.Dp(dropdownRowH)
	rect := dropdownRect(at, DropdownSize(gtx, w, len(items), st), d.Anchor, d.Bounds, gtx.Dp(8), 2*pad+min(len(items), 1)*rowH)
	d.rect = rect
	end := func() {}
	if st.Rise > 0 {
		end = PopIn(gtx, anim.At(gtx, d.opened, anim.Menu), rect, st.Rise)
	}
	Surface(gtx, rect, gtx.Dp(theme.RadiusPopover), st.Level, th.BorderStrong, st.Fill)
	pa := clip.Rect(rect).Push(gtx.Ops)
	event.Op(gtx.Ops, &d.panel)
	event.Op(gtx.Ops, d)
	pa.Pop()
	if d.hi != previous && d.hi >= 0 && (d.hi < d.list.Position.First || d.hi >= d.list.Position.First+d.list.Position.Count) {
		d.list.ScrollTo(d.hi)
	}
	in := image.Rect(rect.Min.X+pad, rect.Min.Y+pad, rect.Max.X-pad, rect.Max.Y-pad)
	o := op.Offset(in.Min).Push(gtx.Ops)
	cl := clip.Rect{Max: in.Size()}.Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(in.Size())
	d.list.Axis = layout.Vertical
	d.list.Layout(lg, len(items), func(gtx layout.Context, i int) layout.Dimensions {
		it := items[i]
		g := gtx
		g.Constraints = layout.Exact(image.Pt(in.Dx(), rowH))
		return Clickable(g, it.Btn, func(gtx layout.Context) layout.Dimensions {
			d.row(gtx, th, it, i == sel, d.keyed && i == d.hi || it.Btn.Hovered(), st)
			return layout.Dimensions{Size: g.Constraints.Max}
		})
	})
	cl.Pop()
	o.Pop()
	end()
	op.Defer(gtx.Ops, m.Stop())
	return picked, done
}

// dropdownRect is where a list of size opens at at: as it is without
// bounds; else kept margin inside them, above anchor when that has more
// room than below, and no taller than its room but never under minH.
func dropdownRect(at, size image.Point, anchor, bounds image.Rectangle, margin, minH int) image.Rectangle {
	r := image.Rectangle{Min: at, Max: at.Add(size)}
	if bounds.Empty() {
		return r
	}
	lo, hi := bounds.Min.Add(image.Pt(margin, margin)), bounds.Max.Sub(image.Pt(margin, margin))
	if r.Max.X > hi.X {
		r = r.Add(image.Pt(max(hi.X-r.Max.X, lo.X-r.Min.X), 0))
	}
	if r.Max.Y <= hi.Y {
		return r
	}
	below := hi.Y - at.Y
	if !anchor.Empty() {
		top := anchor.Min.Y - (at.Y - anchor.Max.Y) // as far above the anchor as at is below it
		if above := top - lo.Y; above > below {
			r.Max.Y = top
			r.Min.Y = top - min(size.Y, above)
			return r
		}
	}
	r.Max.Y = at.Y + max(min(size.Y, below), minH)
	return r
}

// row draws one row in the size of gtx's constraints.
func (d *Dropdown) row(gtx layout.Context, th *theme.Theme, it DropdownItem, on, hot bool, st DropdownStyle) {
	sz := gtx.Constraints.Max
	r := gtx.Dp(st.Radius)
	if on {
		paint.FillShape(gtx.Ops, th.SelectedBg, clip.UniformRRect(image.Rectangle{Max: sz}, r).Op(gtx.Ops))
	} else if hot {
		paint.FillShape(gtx.Ops, st.Hover, clip.UniformRRect(image.Rectangle{Max: sz}, r).Op(gtx.Ops))
	}
	inset := gtx.Dp(8)
	right := sz.X - inset
	if on && st.Check != nil {
		is := gtx.Dp(14)
		o := op.Offset(image.Pt(right-is, (sz.Y-is)/2)).Push(gtx.Ops)
		st.Check(gtx, is, th.Primary)
		o.Pop()
		right -= is + inset
	}
	if it.Detail != "" {
		m := op.Record(gtx.Ops)
		dd := dropdownText(gtx, th, th.UIFont, th.Sp(theme.Small), th.TextQuiet, it.Detail, right)
		call := m.Stop()
		o := op.Offset(image.Pt(right-dd.Size.X, (sz.Y-dd.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		right -= dd.Size.X + inset
	}
	f := th.UIFont
	if on && st.Check != nil {
		f.Weight = font.Medium
	}
	m := op.Record(gtx.Ops)
	td := dropdownText(gtx, th, f, th.Sp(theme.Body), th.Fg, it.Label, right-inset)
	call := m.Stop()
	o := op.Offset(image.Pt(inset, (sz.Y-td.Size.Y)/2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
}

func dropdownText(gtx layout.Context, th *theme.Theme, f font.Font, size unit.Sp, c color.NRGBA, s string, w int) layout.Dimensions {
	gtx.Constraints = layout.Constraints{Max: image.Pt(max(w, 0), gtx.Constraints.Max.Y)}
	return widget.Label{MaxLines: 1, WrapPolicy: text.WrapGraphemes}.Layout(gtx, th.Shaper, f, size, s, colorOp(gtx, c))
}

// keys moves the keyboard row over n rows. It returns the row Enter
// picked, or -1, and whether Enter or Esc closed the list.
func (d *Dropdown) keys(gtx layout.Context, n int) (int, bool) {
	filters := []event.Filter{key.FocusFilter{Target: d}}
	for _, k := range []key.Name{key.NameUpArrow, key.NameDownArrow, key.NameReturn, key.NameEnter, key.NameEscape} {
		filters = append(filters, key.Filter{Focus: d, Name: k})
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return -1, false
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		switch e.Name {
		case key.NameEscape:
			return -1, true
		case key.NameReturn, key.NameEnter:
			if d.hi >= 0 && d.hi < n {
				return d.hi, true
			}
		case key.NameUpArrow:
			if n == 0 {
				continue
			}
			d.keyed = true
			d.hi = (max(d.hi, 0) + n - 1) % n
		case key.NameDownArrow:
			if n == 0 {
				continue
			}
			d.keyed = true
			d.hi = (d.hi + 1) % n
		}
	}
}
