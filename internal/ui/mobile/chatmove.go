package mobile

import (
	"image"
	"image/color"
	"math"
	"slices"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

// The log's moves: a sent message rising into place, and a tool row or a
// Worked line opening and shutting. Each changes a row's height in the
// list, so the rows around it move along.

// riseBy is how far under its place a sent message starts.
const riseBy unit.Dp = 26

// logMoves is what moves in the log.
type logMoves struct {
	rise    anim.Spring    // the newest sent message, from 0 to 1 in its place
	rose    *phone.Pending // the message rise moves
	riseSeq int64          // its entry, once the transcript shows it
	rising  bool           // rise starts with the next frame

	unfold  *workRow // the Worked line opening or shutting, nil for none
	folding bool     // a row changes its height: the next frame holds the rows above it
	lead    int      // pixels over a chat shorter than its view, which hold it in place
}

// fold is a part of a row opening, 1, or shutting, 0.
type fold struct {
	s     anim.Spring
	drawn bool
	from  int // the height it opens from: 0, or what showed before Show all
	h     int // the height it last showed
}

// workRow is a turn's Worked line's click and whether it is open.
type workRow struct {
	click     widget.Clickable
	open      bool
	shutting  bool // its rows stay in the list until they shut
	fold      fold
	x         float32 // the fold this frame
	view      int     // the log's height
	sum, full int     // its rows' height so far this frame, and in the last one, 0 unknown
}

// foldAt is how far f is open this frame, sending it to open. A change
// shows from the next frame on, once holdRows holds the tapped row.
func (c *chatView) foldAt(gtx C, f *fold, open bool) float32 {
	to := float32(0)
	if open {
		to = 1
	}
	if !f.drawn {
		f.drawn = true
		f.s.Rest(to)
	}
	x, moving := f.s.Eval(gtx.Now)
	if f.s.To() != to {
		f.from = 0
		f.s.Go(gtx.Now, to, anim.Move)
		moving = true
	}
	c.moveOn(gtx, moving)
	return x
}

// foldMore opens f further, from the height it shows.
func (c *chatView) foldMore(gtx C, f *fold) float32 {
	f.from = f.h
	f.s.Rest(0)
	f.s.Go(gtx.Now, 1, anim.Move)
	c.moveOn(gtx, true)
	return 0
}

func (c *chatView) moveOn(gtx C, moving bool) {
	if moving {
		c.folding = true
		gtx.Execute(op.InvalidateCmd{})
	}
}

// part draws w open by x, cut at its lower edge.
func (f *fold) part(gtx C, x float32, w layout.Widget) D {
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	d.Size.Y = f.from + int(float32(d.Size.Y-f.from)*x+0.5)
	f.h = d.Size.Y
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return d
}

// toggleWork opens or shuts a Worked line.
func (c *chatView) toggleWork(w *workRow) {
	if p := c.unfold; p != nil && p != w {
		p.shutting = false
	}
	w.open, w.full = !w.open, 0
	w.shutting = !w.open
	c.unfold = w
	c.gen++
}

// startMoves starts the move of a message just sent, and ends the one of a
// Worked line that has opened or shut.
func (c *chatView) startMoves(gtx C) {
	// why: only the newest, or two on their way would take the move from each other in every frame.
	for _, p := range slices.Backward(c.data.Pending) {
		if onItsWay(p) {
			c.rising = c.rising || p != c.rose
			c.rose = p
			break
		}
	}
	if c.rising {
		c.rising = false
		c.rise.Rest(0)
		c.rise.Go(gtx.Now, 1, anim.Move)
	}
	if w := c.unfold; w != nil {
		var moving bool
		w.x, moving = w.fold.s.Eval(gtx.Now)
		w.sum, w.view = 0, gtx.Constraints.Max.Y
		if moving {
			c.folding = true
		} else {
			w.shutting = false
			c.gen++
			c.unfold = nil
		}
		gtx.Execute(op.InvalidateCmd{})
	}
}

// holdRows keeps the rows above one that changes its height where they
// are: at its end the list would hold the end instead.
func (c *chatView) holdRows() {
	p := &c.list.Position
	switch {
	case c.folding:
		if p.First == 0 && p.Offset < 0 {
			c.lead -= p.Offset
			p.Offset = 0
		}
		p.BeforeEnd = true
	case !p.BeforeEnd:
		c.lead = 0 // the list sits on its end, so nothing moves
	}
	c.folding = false
}

// unfoldRows are the list's rows after lo, through hi, which hold the ones
// of the Worked line that moves.
func (c *chatView) unfoldRows() (lo, hi int) {
	if c.unfold == nil || c.data.None || c.data.Gone {
		return 0, 0
	}
	at := slices.IndexFunc(c.rows, func(r logRow) bool {
		return r.kind == rowWork && c.works[c.turns[r.i].key] == c.unfold
	})
	if at < 0 {
		return 0, 0
	}
	for hi = at + 1; hi < len(c.rows) && c.rows[hi].kind != rowWork; hi++ {
	}
	return at + 1, hi // why: row 0 of the list is the space over the first entry
}

// reveal draws row, the next of w's, as far as w is open. Rows past a
// view's height are off the screen and stay out until w is open.
func (w *workRow) reveal(gtx C, row layout.Widget) D {
	if w.sum >= w.view {
		return D{}
	}
	full := w.full
	if full == 0 {
		full = w.view
	}
	m := op.Record(gtx.Ops)
	d := row(gtx)
	call := m.Stop()
	h := min(max(int(w.x*float32(full)+0.5)-w.sum, 0), d.Size.Y)
	w.sum += d.Size.Y
	d.Size.Y = h
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return d
}

// foldEnd notes how tall the moving Worked line's rows are.
func (c *chatView) foldEnd() {
	if w := c.unfold; w != nil {
		w.full = min(w.sum, w.view)
	}
}

// riseSettled hands the move of a sent message over to its entry, and
// starts it for one the log did not show while it was on its way.
func (c *chatView) riseSettled(sent []*phone.Pending) {
	for _, p := range sent {
		if c.data.Has(p) || p != c.rose && slices.ContainsFunc(c.data.Pending, onItsWay) {
			continue // a newer one has the move
		}
		for _, e := range slices.Backward(c.data.Entries) {
			if e.Kind == flow.EntryUser {
				c.riseSeq = e.Seq
				break
			}
		}
		if p != c.rose {
			c.rose, c.rising = p, true
		}
	}
}

// riseAt is the list's row of the sent message on its way up, -1 for none.
func (c *chatView) riseAt(now time.Time) int {
	if _, moving := c.rise.Eval(now); !moving || c.data.None || c.data.Gone {
		return -1
	}
	i := 1 + len(c.rows)
	for _, p := range c.data.Pending {
		if p == c.rose {
			return i
		}
		if onItsWay(p) {
			i++
		}
	}
	return 1 + slices.IndexFunc(c.rows, func(r logRow) bool {
		return r.kind == rowEntry && c.data.Entries[r.i].Seq == c.riseSeq
	}) // why: 0, for no such row, is the space over the first entry
}

// riseRow draws row, a sent message, on its way up into its place.
func (c *chatView) riseRow(gtx C, row layout.Widget) D {
	x := c.rise.Get(gtx)
	m := op.Record(gtx.Ops)
	d := row(gtx)
	call := m.Stop()
	defer op.Offset(image.Pt(0, int(float32(gtx.Dp(riseBy))*(1-x)))).Push(gtx.Ops).Pop()
	defer paint.PushOpacity(gtx.Ops, min(2*x, 1)).Pop()
	call.Add(gtx.Ops)
	d.Size.Y = max(int(float32(d.Size.Y)*x+0.5), 1) // why: a last row of no height takes the list off its end
	return d
}

// chevron points right at 0 and down at 1.
func chevron(gtx C, x float32, col color.NRGBA) D {
	mid := float32(gtx.Dp(16)) / 2
	defer op.Affine(f32.AffineId().Rotate(f32.Pt(mid, mid), x*math.Pi/2)).Push(gtx.Ops).Pop()
	return glyph(gtx, icRight, 16, col)
}
