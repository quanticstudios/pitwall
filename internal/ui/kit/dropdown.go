package kit

import (
	"image"
	"image/color"
	"strings"
	"time"
	"unicode"

	"gioui.org/f32"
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
	Btn      *widget.Clickable
	Label    string
	Sub      string                                               // optional second line in a quieter color
	Detail   string                                               // right-aligned in a quieter color, such as a count
	Icon     func(gtx layout.Context, size int) layout.Dimensions // optional leading icon
	Disabled bool                                                 // drawn quieter; cannot be clicked or picked by keyboard
	Header   bool                                                 // non-selectable group header row
}

func (it DropdownItem) pickable() bool { return !it.Header && !it.Disabled }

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
// it. Up and Down move a keyboard row, Home and End go to the first and
// last (without Search, where they move the caret), PageUp and PageDown a
// list's height, typing letters goes to the next row they start (without
// Search), Enter picks it, Esc closes, and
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
	// Search, when set, draws a filter field at the top of the list. The
	// caller filters items from Search.Text(); Arrow, Enter and Esc work
	// while Search has focus.
	Search      *widget.Editor
	Placeholder string
	Empty       string  // shown when items is empty
	MaxHeight   unit.Dp // caps the scrollable list height when > 0

	opened        time.Time
	focus         bool       // take the keyboard on the next frame
	prev          event.Tag  // what had the keyboard before
	hi            int        // the keyboard row
	keyed         bool       // an arrow key moved hi: draw it
	searchChanged bool       // Search text changed this frame; reset hi to first pickable
	pendingKeys   []key.Name // nav/confirm keys drained before Search.Update so Editor doesn't swallow them
	backdrop      int
	blocker       int
	panel         int
	list          layout.List
	rect          image.Rectangle // where Layout last drew the list
	typed         string          // type-ahead: letters typed in the last second
	typedAt       time.Time
}

// Open readies d for a list opening now: the keyboard moves to it on its
// next Layout, starting on the picked row.
func (d *Dropdown) Open(now time.Time) {
	d.opened, d.focus, d.hi, d.keyed, d.searchChanged, d.pendingKeys = now, true, -1, false, false, nil
	d.list.Position = layout.Position{}
}

// Rect is where Layout last drew the list, in its coordinates.
func (d *Dropdown) Rect() image.Rectangle { return d.rect }

// Close gives the keyboard back to what had it before the list opened,
// if the list still has it. Layout does this itself when it reports done.
func (d *Dropdown) Close(gtx layout.Context) {
	d.focus = false
	if gtx.Source.Focused(d) || (d.Search != nil && gtx.Source.Focused(d.Search)) {
		gtx.Execute(key.FocusCmd{Tag: d.prev})
	}
}

// dropdownRowH is a single-line row's height.
const (
	dropdownRowH    unit.Dp = 30
	dropdownSubRowH unit.Dp = 46
	dropdownHdrRowH unit.Dp = 28
	dropdownSearchH unit.Dp = 34
	dropdownSearchG unit.Dp = 6
)

// DropdownSize is the size of the list of n rows, w wide, in st.
func DropdownSize(gtx layout.Context, w, n int, st DropdownStyle) image.Point {
	return image.Pt(w, 2*gtx.Dp(st.Pad)+n*gtx.Dp(dropdownRowH))
}

func dropdownItemHeight(gtx layout.Context, i int, it DropdownItem) int {
	switch {
	case it.Header:
		h := gtx.Dp(dropdownHdrRowH)
		if i > 0 {
			h += gtx.Dp(4)
		}
		return h
	case it.Sub != "":
		return gtx.Dp(dropdownSubRowH)
	default:
		return gtx.Dp(dropdownRowH)
	}
}

func firstPickable(items []DropdownItem) int {
	for i, it := range items {
		if it.pickable() {
			return i
		}
	}
	return -1
}

func stepPickable(items []DropdownItem, cur, delta int) int {
	n := len(items)
	if n == 0 {
		return -1
	}
	i := cur
	if delta > 0 {
		if i < 0 {
			i = -1
		}
		for range n {
			i = (i + 1) % n
			if items[i].pickable() {
				return i
			}
		}
		return -1
	}
	if i < 0 {
		i = 0
	}
	for range n {
		i = (i + n - 1) % n
		if items[i].pickable() {
			return i
		}
	}
	return -1
}

// UpdateSearch drains pending edits on d.Search and returns its current text.
// Call it before building filtered items so Enter in the same frame picks the
// first matching item rather than a stale pre-filter row.
func (d *Dropdown) UpdateSearch(gtx layout.Context) string {
	if d.Search == nil {
		return ""
	}
	// Pull navigation/confirm keys before Editor.Update consumes them.
	for {
		ev, ok := gtx.Event(
			key.Filter{Focus: d.Search, Name: key.NameUpArrow},
			key.Filter{Focus: d.Search, Name: key.NameDownArrow},
			key.Filter{Focus: d.Search, Name: key.NameReturn},
			key.Filter{Focus: d.Search, Name: key.NameEnter},
			key.Filter{Focus: d.Search, Name: key.NameEscape},
			key.Filter{Focus: d.Search, Name: key.NamePageUp},
			key.Filter{Focus: d.Search, Name: key.NamePageDown},
		)
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			d.pendingKeys = append(d.pendingKeys, e.Name)
		}
	}
	d.Search.SingleLine = true
	d.Search.Submit = false
	for {
		ev, ok := d.Search.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.ChangeEvent); ok {
			d.list.Position = layout.Position{}
			d.searchChanged = true
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	return d.Search.Text()
}

// Layout draws the list with its top-left at at, w wide, over everything
// else (it is deferred), with row sel picked (-1 for none). It returns the
// row picked this frame, or -1, and whether the list should close: after
// a pick, a press outside it or Esc.
func (d *Dropdown) Layout(gtx layout.Context, th *theme.Theme, at image.Point, w int, items []DropdownItem, sel int, st DropdownStyle) (picked int, done bool) {
	picked = -1
	for i := range items {
		if !items[i].pickable() || items[i].Btn == nil {
			continue
		}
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
	focusTag := event.Tag(d)
	if d.Search != nil {
		focusTag = d.Search
	}
	if d.focus {
		d.focus = false
		d.hi = sel
		if d.Search != nil {
			d.hi = firstPickable(items)
			d.keyed = d.hi >= 0
		} else if d.hi >= 0 && (d.hi >= len(items) || !items[d.hi].pickable()) {
			d.hi = firstPickable(items)
		}
		d.prev = gtx.Source.Focus()
		gtx.Execute(key.FocusCmd{Tag: focusTag})
	}
	if d.Search != nil {
		d.UpdateSearch(gtx)
		if d.searchChanged {
			d.searchChanged = false
			d.hi = firstPickable(items)
			d.keyed = d.hi >= 0
		}
	}
	if d.Search != nil && (d.hi < 0 || d.hi >= len(items) || !items[d.hi].pickable()) {
		d.hi = firstPickable(items)
		d.keyed = d.hi >= 0
	}
	previous := d.hi
	if p, closed := d.keys(gtx, focusTag, items); closed {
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
	searchBlock := 0
	if d.Search != nil {
		searchBlock = gtx.Dp(dropdownSearchH) + gtx.Dp(dropdownSearchG)
	}
	listH := 0
	for i, it := range items {
		listH += dropdownItemHeight(gtx, i, it)
	}
	if len(items) == 0 && d.Empty != "" {
		listH = gtx.Dp(36)
	}
	if d.MaxHeight > 0 {
		listH = min(listH, gtx.Dp(d.MaxHeight))
	}
	minH := 2*pad + searchBlock + min(len(items), 1)*rowH
	if len(items) == 0 && d.Empty != "" {
		minH = 2*pad + searchBlock + gtx.Dp(36)
	}
	rect := dropdownRect(at, image.Pt(w, 2*pad+searchBlock+listH), d.Anchor, d.Bounds, gtx.Dp(8), minH)
	d.rect = rect
	end := func() {}
	if st.Rise > 0 {
		end = PopIn(gtx, anim.At(gtx, d.opened, anim.Menu), rect, st.Rise)
	}
	Surface(gtx, rect, gtx.Dp(theme.RadiusPopover), st.Level, th.BorderStrong, st.Fill)
	pa := clip.Rect(rect).Push(gtx.Ops)
	event.Op(gtx.Ops, &d.panel)
	if d.Search == nil {
		event.Op(gtx.Ops, d)
	}
	pa.Pop()
	if d.hi != previous && d.hi >= 0 && (d.hi < d.list.Position.First || d.hi >= d.list.Position.First+d.list.Position.Count) {
		d.list.ScrollTo(d.hi)
	}

	in := image.Rect(rect.Min.X+pad, rect.Min.Y+pad, rect.Max.X-pad, rect.Max.Y-pad)
	if d.Search != nil {
		sh := gtx.Dp(dropdownSearchH)
		so := op.Offset(in.Min).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(in.Dx(), sh))
		d.drawSearch(sg, th, st)
		so.Pop()
		in.Min.Y += searchBlock
	}
	if in.Dy() > 0 {
		o := op.Offset(in.Min).Push(gtx.Ops)
		cl := clip.Rect{Max: in.Size()}.Push(gtx.Ops)
		if len(items) == 0 && d.Empty != "" {
			eg := gtx
			eg.Constraints = layout.Constraints{Max: image.Pt(max(0, in.Dx()-gtx.Dp(16)), in.Dy())}
			eo := op.Offset(image.Pt(gtx.Dp(8), gtx.Dp(8))).Push(gtx.Ops)
			widget.Label{}.Layout(eg, th.Shaper, th.UIFont, th.Sp(theme.Small), d.Empty, colorOp(gtx, th.TextQuiet))
			eo.Pop()
		} else {
			lg := gtx
			lg.Constraints = layout.Exact(in.Size())
			d.list.Axis = layout.Vertical
			d.list.Layout(lg, len(items), func(gtx layout.Context, i int) layout.Dimensions {
				it := items[i]
				h := dropdownItemHeight(gtx, i, it)
				g := gtx
				g.Constraints = layout.Exact(image.Pt(in.Dx(), h))
				if it.Header {
					d.headerRow(g, th, i > 0, it)
					return layout.Dimensions{Size: g.Constraints.Max}
				}
				if it.Disabled || it.Btn == nil {
					d.row(g, th, it, false, false, st)
					return layout.Dimensions{Size: g.Constraints.Max}
				}
				return Clickable(g, it.Btn, func(gtx layout.Context) layout.Dimensions {
					d.row(gtx, th, it, i == sel, d.keyed && i == d.hi || it.Btn.Hovered(), st)
					return layout.Dimensions{Size: g.Constraints.Max}
				})
			})
		}
		cl.Pop()
		o.Pop()
	}
	end()
	op.Defer(gtx.Ops, m.Stop())
	return picked, done
}

func (d *Dropdown) drawSearch(gtx layout.Context, th *theme.Theme, st DropdownStyle) {
	sz := gtx.Constraints.Max
	r := gtx.Dp(theme.RadiusControl)
	border := th.BorderStrong
	if gtx.Focused(d.Search) {
		border = theme.Mix(st.Fill, th.Primary, 0.7)
	}
	paint.FillShape(gtx.Ops, border, clip.UniformRRect(image.Rectangle{Max: sz}, r).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(image.Rect(1, 1, sz.X-1, sz.Y-1), max(0, r-1)).Op(gtx.Ops))
	// Magnifier icon on the left.
	is := gtx.Dp(14)
	io := op.Offset(image.Pt(gtx.Dp(9), (sz.Y-is)/2)).Push(gtx.Ops)
	var path clip.Path
	path.Begin(gtx.Ops)
	s := float32(is) / 16
	c := f32.Pt(7*s, 7*s)
	path.MoveTo(c.Add(f32.Pt(4.5*s, 0)))
	path.ArcTo(c, c, 6.2832)
	path.MoveTo(f32.Pt(10.3*s, 10.3*s))
	path.LineTo(f32.Pt(13.5*s, 13.5*s))
	paint.FillShape(gtx.Ops, th.TextQuiet, clip.Stroke{Path: path.End(), Width: 1.5 * s}.Op())
	io.Pop()

	x := gtx.Dp(30)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(max(0, sz.X-x-gtx.Dp(8)), sz.Y))
	eo := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
	if d.Search.Len() == 0 && d.Placeholder != "" {
		layout.W.Layout(eg, func(gtx layout.Context) layout.Dimensions {
			return dropdownText(gtx, th, th.UIFont, th.Sp(theme.Body), th.TextQuiet, d.Placeholder, gtx.Constraints.Max.X)
		})
	}
	layout.W.Layout(eg, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
		return d.Search.Layout(gtx, th.Shaper, th.UIFont, th.Sp(theme.Body), colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.Surface, th.Primary, 0.35)))
	})
	eo.Pop()
}

func (d *Dropdown) headerRow(gtx layout.Context, th *theme.Theme, extraTop bool, it DropdownItem) {
	sz := gtx.Constraints.Max
	top := 0
	if extraTop {
		top = gtx.Dp(4)
	}
	bodyH := sz.Y - top
	left := gtx.Dp(8)
	if it.Icon != nil {
		is := gtx.Dp(14)
		o := op.Offset(image.Pt(left, top+(bodyH-is)/2+gtx.Dp(1))).Push(gtx.Ops)
		it.Icon(gtx, is)
		o.Pop()
		left += is + gtx.Dp(7)
	}
	m := op.Record(gtx.Ops)
	td := dropdownText(gtx, th, th.UIFont, th.Sp(theme.Small), th.TextQuiet, it.Label, sz.X-left-gtx.Dp(8))
	call := m.Stop()
	o := op.Offset(image.Pt(left, top+(bodyH-td.Size.Y)/2+gtx.Dp(1))).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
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
	} else if r.Min.X < lo.X {
		r = r.Add(image.Pt(min(lo.X-r.Min.X, hi.X-r.Max.X), 0))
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
	left, right := inset, sz.X-inset
	if it.Icon != nil {
		is := gtx.Dp(16)
		o := op.Offset(image.Pt(left, (sz.Y-is)/2)).Push(gtx.Ops)
		it.Icon(gtx, is)
		if it.Disabled {
			veil := st.Fill
			veil.A = 0x88
			paint.FillShape(gtx.Ops, veil, clip.Rect{Max: image.Pt(is, is)}.Op())
		}
		o.Pop()
		left += is + gtx.Dp(10)
	}
	if on && st.Check != nil {
		is := gtx.Dp(14)
		o := op.Offset(image.Pt(right-is, (sz.Y-is)/2)).Push(gtx.Ops)
		st.Check(gtx, is, th.Primary)
		o.Pop()
		right -= is + inset
	} else if it.Detail != "" {
		m := op.Record(gtx.Ops)
		dd := dropdownText(gtx, th, th.UIFont, th.Sp(theme.Small), th.TextQuiet, it.Detail, right-left)
		call := m.Stop()
		o := op.Offset(image.Pt(right-dd.Size.X, (sz.Y-dd.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		right -= dd.Size.X + inset
	}
	f := th.UIFont
	if (on && st.Check != nil) || it.Sub != "" {
		f.Weight = font.Medium
	}
	fg := th.Fg
	if it.Disabled {
		fg = th.TextQuiet
	}
	w := max(0, right-left)
	if it.Sub == "" {
		m := op.Record(gtx.Ops)
		td := dropdownText(gtx, th, f, th.Sp(theme.Body), fg, it.Label, w)
		call := m.Stop()
		o := op.Offset(image.Pt(left, (sz.Y-td.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return
	}
	m1 := op.Record(gtx.Ops)
	td := dropdownText(gtx, th, f, th.Sp(theme.Body), fg, it.Label, w)
	c1 := m1.Stop()
	m2 := op.Record(gtx.Ops)
	sd := dropdownText(gtx, th, th.UIFont, th.Sp(theme.Small), th.TextQuiet, it.Sub, w)
	c2 := m2.Stop()
	gap := gtx.Dp(2)
	top := (sz.Y - (td.Size.Y + gap + sd.Size.Y)) / 2
	o := op.Offset(image.Pt(left, top)).Push(gtx.Ops)
	c1.Add(gtx.Ops)
	o.Pop()
	o = op.Offset(image.Pt(left, top+td.Size.Y+gap)).Push(gtx.Ops)
	c2.Add(gtx.Ops)
	o.Pop()
}

func dropdownText(gtx layout.Context, th *theme.Theme, f font.Font, size unit.Sp, c color.NRGBA, s string, w int) layout.Dimensions {
	gtx.Constraints = layout.Constraints{Max: image.Pt(max(w, 0), gtx.Constraints.Max.Y)}
	return widget.Label{MaxLines: 1, WrapPolicy: text.WrapGraphemes}.Layout(gtx, th.Shaper, f, size, s, colorOp(gtx, c))
}

// keys moves the keyboard row over items. It returns the row Enter
// picked, or -1, and whether Enter or Esc closed the list.
func (d *Dropdown) keys(gtx layout.Context, target event.Tag, items []DropdownItem) (int, bool) {
	var filters []event.Filter
	if target == d {
		filters = append(filters, key.FocusFilter{Target: target})
	}
	for _, k := range []key.Name{key.NameUpArrow, key.NameDownArrow, key.NameReturn, key.NameEnter, key.NameEscape, key.NameHome, key.NameEnd, key.NamePageUp, key.NamePageDown} {
		filters = append(filters, key.Filter{Focus: target, Name: k})
	}
	if target == d {
		filters = append(filters, key.Filter{Focus: target, Optional: key.ModShift}) // type-ahead letters
	}
	names := d.pendingKeys
	d.pendingKeys = nil
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			names = append(names, e.Name)
		}
	}
	for _, name := range names {
		switch name {
		case key.NameEscape:
			return -1, true
		case key.NameReturn, key.NameEnter:
			if d.hi >= 0 && d.hi < len(items) && items[d.hi].pickable() {
				return d.hi, true
			}
		case key.NameUpArrow:
			if next := stepPickable(items, d.hi, -1); next >= 0 {
				d.keyed = true
				d.hi = next
			}
		case key.NameDownArrow:
			if next := stepPickable(items, d.hi, 1); next >= 0 {
				d.keyed = true
				d.hi = next
			}
		case key.NameHome, key.NameEnd, key.NamePageUp, key.NamePageDown:
			page := max(d.list.Position.Count-1, 1)
			step := map[key.Name]int{key.NameHome: -len(items), key.NameEnd: len(items), key.NamePageUp: -page, key.NamePageDown: page}[name]
			if next := walkPickable(items, d.hi, step); next >= 0 {
				d.keyed = true
				d.hi = next
			}
		default:
			if next := d.typeAhead(gtx.Now, items, string(name)); next >= 0 {
				d.keyed = true
				d.hi = next
			}
		}
	}
	return -1, false
}

// walkPickable is the pickable row up to |step| pickable rows from cur,
// toward the end for a positive step, stopping at the first or last
// instead of wrapping; -1 when there is none.
func walkPickable(items []DropdownItem, cur, step int) int {
	dir := 1
	if step < 0 {
		dir, step = -1, -step
	}
	best := -1
	if cur >= 0 && cur < len(items) && items[cur].pickable() {
		best = cur
	}
	i := cur
	if i < 0 && dir < 0 {
		i = len(items)
	}
	for i += dir; i >= 0 && i < len(items) && step > 0; i += dir {
		if items[i].pickable() {
			best, step = i, step-1
		}
	}
	return best
}

// typeAhead adds key name k, a letter or digit, to what was typed in the
// last second and returns the next pickable row whose label starts with
// it, from the keyboard row on; -1 for another key or no match.
func (d *Dropdown) typeAhead(now time.Time, items []DropdownItem, k string) int {
	r := []rune(k)
	if len(r) != 1 || !unicode.IsLetter(r[0]) && !unicode.IsDigit(r[0]) {
		return -1
	}
	if now.Sub(d.typedAt) > time.Second {
		d.typed = ""
	}
	d.typed, d.typedAt = d.typed+strings.ToLower(k), now
	from := max(d.hi, 0)
	if len([]rune(d.typed)) == 1 {
		from++ // a single letter again cycles through the rows it starts
	}
	for j := range len(items) {
		i := (from + j) % len(items)
		if items[i].pickable() && strings.HasPrefix(strings.ToLower(items[i].Label), d.typed) {
			return i
		}
	}
	return -1
}
