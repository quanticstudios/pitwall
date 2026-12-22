package fleet

import (
	"image"
	"image/color"
	"strconv"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const (
	iconPRPath = "M6 4a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM6 16a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM18 16a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM6 8v8M18 16V9a3 3 0 0 0-3-3h-4m2-3-3 3 3 3"
)

func dropdownStyle(th *theme.Theme) kit.DropdownStyle {
	return kit.DropdownStyle{Level: 2, Fill: th.SurfaceSecondary, Hover: th.Hover, Pad: 4, Radius: theme.RadiusControl, Rise: 4}
}

// StateText is a lane's state as the card words it.
func StateText(l *graph.Lane) string {
	switch {
	case l.Queued:
		return "Queued"
	case needsYou(l):
		return "Needs you"
	case l.Attention == graph.AttentionFailed:
		return "Failed"
	case l.Stage == graph.StageMerged:
		return "Merged"
	case l.Stage == graph.StageCI:
		return "CI"
	case l.Stage == graph.StagePR:
		return "PR open"
	case l.Stage == graph.StagePushed:
		return "Pushed"
	case l.Stage == graph.StageClaimed:
		return "Claimed"
	case l.Local && l.State == model.LaneDone:
		return "Done"
	}
	return "Working"
}

// Lands says where a lane's work goes: "In group PR #652 into main".
func Lands(l *graph.Lane, base string) string {
	pr := func(r *graph.Ring) string {
		if r.PR > 0 {
			return "#" + strconv.Itoa(r.PR)
		}
		return "the planned PR"
	}
	if l.Ring != nil && l.Ring.Base != "" {
		base = l.Ring.Base
	}
	switch {
	case l.Local && (l.Ring == nil || l.Ring.PR == 0):
		return "Local only, stays on its branch"
	case l.Ring == nil:
		return "Into " + base + ", no PR yet"
	case l.Land == graph.LandGroup:
		return "In group PR " + pr(l.Ring) + " into " + base
	case l.Ring.Under != nil:
		if l.Ring.PR > 0 {
			return "PR " + pr(l.Ring) + ", stacked on " + pr(l.Ring.Under)
		}
		return "Next PR, stacked on " + pr(l.Ring.Under)
	}
	if l.Ring.PR > 0 {
		return "PR " + pr(l.Ring) + " into " + base
	}
	return "Its own PR into " + base
}

// lane finds id in the last diagram, with its repo's base.
func (v *View) lane(g graph.Graph, id string) (graph.LaneBox, string, bool) {
	for _, lb := range v.d.Lanes {
		if lb.Lane.ID != id {
			continue
		}
		for _, r := range g.Repos {
			for _, gr := range r.Groups {
				for _, l := range gr.Lanes {
					if l == lb.Lane {
						return lb, r.Base, true
					}
				}
			}
		}
		return lb, graph.UnknownBase, true
	}
	return graph.LaneBox{}, "", false
}

// drawCard draws the hover card of lane id beside its label, placed as
// the sidebar places its cards.
func (v *View) drawCard(gtx layout.Context, th *theme.Theme, f Frame, id string) {
	lb, base, ok := v.lane(f.Graph, id)
	if !ok {
		return
	}
	l := lb.Lane
	px := gtx.Metric.PxPerDp
	w := gtx.Dp(cardW)
	bg := th.SurfaceElevated
	m := op.Record(gtx.Ops)
	h := cardBody(gtx, th, bg, f, l, base, w, v.mapRect.Dy()-2*gtx.Dp(8))
	body := m.Stop()

	lab := lb.Label.Box
	anchor := image.Rectangle{
		Min: image.Pt(v.origin.X+int(lab.Min.X*px), v.origin.Y+int(lab.Min.Y*px)),
		Max: image.Pt(v.origin.X+int(lab.Max.X*px), v.origin.Y+int(lab.Max.Y*px)),
	}
	size := image.Pt(w, h)
	at := kit.Place(anchor, size, v.mapRect, kit.Beside, gtx.Dp(6), gtx.Dp(8))
	m = op.Record(gtx.Ops)
	o := op.Offset(at).Push(gtx.Ops)
	r := gtx.Dp(theme.RadiusPopover)
	kit.Surface(gtx, image.Rectangle{Max: size}.Inset(-1), r+1, kit.Raised, theme.Mix(th.Border, th.Fg, 0.08), bg)
	body.Add(gtx.Ops)
	o.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// cardBody draws a lane's card at the origin, w px wide, and returns its
// height in px. A crew too tall for maxH px shows the lanes that fit and
// how many more there are.
func cardBody(gtx layout.Context, th *theme.Theme, bg color.NRGBA, f Frame, l *graph.Lane, base string, w, maxH int) int {
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	W := float32(w) / p.px
	pad := float32(12)
	y := float32(11)
	muted := th.Readable(th.Muted, bg)
	inner := W - 2*pad
	// Head: face (or mark), ticket, and how long or when.
	ticketX := pad + 24
	if face := sidebar.FaceFor(nil, l.Agent, l.Face); face != nil {
		p.face(graph.Point{X: pad, Y: y - 1}, float32(sidebar.Face20), f.Faces, f.host(l.Workspace), *face, l.Driver.Provider, bg, 1)
		ticketX = pad + 28
	} else {
		p.mark(graph.Point{X: pad, Y: y + 1}, 16, l.Driver.Provider, 1)
	}
	ticket := l.Ticket
	if ticket == "" {
		ticket = l.Branch
	}
	ago := ""
	switch {
	case l.Queued:
		ago = "queued"
	case l.Stage == graph.StageMerged && !l.Start.IsZero():
		ago = l.Start.Add(l.Elapsed).Local().Format("15:04")
	case !l.Start.IsZero():
		ago = strconv.Itoa(int(laneElapsed(l, clockDelta(gtx.Now, f.Now)).Minutes())) + " min"
	}
	agoW := float32(0)
	if ago != "" {
		m := op.Record(gtx.Ops)
		agoW = p.text(graph.Point{}, th.UIFont, theme.Small, th.TextQuiet, ago)
		call := m.Stop()
		o := op.Offset(p.pt(graph.Point{X: W - pad - agoW, Y: y}).Round()).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
	}
	p.textW(graph.Point{X: ticketX, Y: y - 1}, semi(mono(th)), theme.Body, th.Fg, ticket, inner-(ticketX-pad)-agoW-8)
	y += 24
	if l.Title != "" {
		p.textW(graph.Point{X: pad, Y: y}, th.UIFont, theme.Body, th.Fg, l.Title, inner)
		y += 22
	}
	row := func(icon func(at graph.Point), draw func(x float32)) {
		icon(graph.Point{X: pad + 7, Y: y + 9})
		draw(pad + 22)
		y += 22
	}
	glyph := func(name string) func(graph.Point) {
		return func(at graph.Point) {
			o := op.Offset(p.pt(graph.Point{X: at.X - 7, Y: at.Y - 7}).Round()).Push(gtx.Ops)
			if name == "pr" {
				sidebar.IconPath(gtx, iconPRPath, int(p.dp(14)), muted)
			} else {
				sidebar.Icon(gtx, name, int(p.dp(14)), muted)
			}
			o.Pop()
		}
	}
	if l.Queued {
		if l.Onto != "" {
			row(glyph("git-branch"), func(x float32) {
				w := p.text(graph.Point{X: x, Y: y}, th.UIFont, theme.Body, muted, "starts on ")
				p.textW(graph.Point{X: x + w, Y: y}, mono(th), theme.Body, muted, l.Onto, W-pad-x-w)
			})
		}
		row(glyph("pr"), func(x float32) {
			p.textW(graph.Point{X: x, Y: y}, th.UIFont, theme.Body, muted, Lands(l, base), W-pad-x)
		})
		if len(l.WaitsFor) > 0 {
			row(glyph("clock"), func(x float32) {
				p.textW(graph.Point{X: x, Y: y}, th.UIFont, theme.Body, muted, "W"+l.WaitText()[1:], W-pad-x)
			})
		}
		drv := DriverText(l)
		if l.Lane != "" {
			drv += ", " + l.Lane + " lane"
		}
		row(func(at graph.Point) { p.mark(graph.Point{X: at.X - 7, Y: at.Y - 7}, 14, l.Driver.Provider, 1) }, func(x float32) {
			p.textW(graph.Point{X: x, Y: y}, th.UIFont, theme.Body, muted, drv, W-pad-x)
		})
		return int((y + 8) * p.px)
	}
	if path := f.Paths[l.ID]; path != "" {
		row(glyph("folder"), func(x float32) { p.textW(graph.Point{X: x, Y: y}, mono(th), theme.Body, muted, path, W-pad-x) })
	}
	if l.Branch != "" {
		row(glyph("git-branch"), func(x float32) {
			x += p.textW(graph.Point{X: x, Y: y}, mono(th), theme.Body, muted, l.Branch, W-pad-x-90) + 8
			if l.Additions > 0 || l.Deletions > 0 {
				x += p.text(graph.Point{X: x, Y: y}, mono(th), theme.Body, th.Readable(th.Green, bg), "+"+strconv.Itoa(l.Additions)) + 6
				p.text(graph.Point{X: x, Y: y}, mono(th), theme.Body, th.Readable(th.Red, bg), "-"+strconv.Itoa(l.Deletions))
			}
		})
	}
	row(glyph("pr"), func(x float32) {
		p.textW(graph.Point{X: x, Y: y}, th.UIFont, theme.Body, muted, Lands(l, base), W-pad-x)
	})
	delta := clockDelta(gtx.Now, f.Now)
	col := laneColorAt(th, l, delta)
	row(func(at graph.Point) {
		if stalled(l, delta) {
			p.ring(at, 4, 1.5, col, bg)
		} else {
			p.disc(at, 4, col)
		}
	}, func(x float32) {
		x += p.text(graph.Point{X: x, Y: y}, th.UIFont, theme.Body, th.Readable(col, bg), statePillText(l, delta))
		if d := DriverText(l); d != "" {
			p.textW(graph.Point{X: x, Y: y}, th.UIFont, theme.Body, muted, " · "+d, W-pad-x)
		}
	})
	if items := f.Crew[l.ID]; len(items) > 0 {
		y += 3
		paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rectangle{Min: p.pt(graph.Point{X: pad, Y: y}).Round(), Max: p.pt(graph.Point{X: W - pad, Y: y + 1}).Round()}).Op())
		y += 7
		p.text(graph.Point{X: pad, Y: y}, th.UIFont, theme.Small, th.TextQuiet, "Crew · "+strconv.Itoa(len(items)))
		y += 20
		lane := float32(sidebar.MiniLaneH)
		more := 0
		if fit := int((float32(maxH)/p.px - y - 10) / lane); fit < len(items) {
			more = len(items) - max(0, fit-1) // the last row that fits says how many more
			items = items[:len(items)-more]
		}
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(int(p.dp(inner)), 1<<16)}
		o := op.Offset(p.pt(graph.Point{X: pad, Y: y}).Round()).Push(gtx.Ops)
		d := sidebar.DrawMiniCrewFaces(g, th, bg, items, func(it crew.Item) model.Provider {
			if it.Worker == nil {
				return "" // a subagent: its state's dot
			}
			return f.Agents[it.Worker.ID]
		}, f.Faces, func(it crew.Item) (*model.AgentFace, string) {
			if it.Worker == nil || f.CrewFaces == nil {
				return nil, ""
			}
			return f.CrewFaces[it.Worker.ID], f.host(it.Worker.ID)
		}, f.Now)
		o.Pop()
		y += float32(d.Size.Y) / p.px
		if more > 0 {
			p.text(graph.Point{X: pad, Y: y + 2}, th.UIFont, theme.Small, th.TextQuiet, "and "+strconv.Itoa(more)+" more")
			y += lane
		}
	}
	return int((y + 10) * p.px)
}
