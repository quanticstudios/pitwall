package fleet

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/widget"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Train glyphs, lucide-style paths in a 24 box, from the mockup.
const (
	glyphAsk     = "M12 7v6M12 16.5v.01"
	glyphFailed  = "m8 8 8 8M16 8l-8 8"
	glyphWorking = "M12 4a8 8 0 1 0 8 8"
	glyphCI      = "M5 12h3l2-5 4 10 2-5h3"
	glyphPR      = "M7 4a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM7 16a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM17 16a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM7 8v8M17 16V9a3 3 0 0 0-3-3h-3"
	glyphDone    = "m6 12 4 4 8-8"
)

// pen draws in diagram dp onto px.
type pen struct {
	gtx layout.Context
	th  *theme.Theme
	px  float32
	// floor, when set, is where a halo's mask stops in dp: the top of the
	// next row's line, which large text would otherwise erase.
	floor float32
}

// above is p with its halos' masks stopping at y.
func (p pen) above(y float32) pen { p.floor = y; return p }

// nextLine is the top of the line a row below y carries.
func nextLine(y float32) float32 { return y + graph.Pitch - 5 }

func (p pen) pt(q graph.Point) f32.Point { return f32.Pt(q.X*p.px, q.Y*p.px) }
func (p pen) dp(v float32) float32       { return v * p.px }

// line strokes pts w dp wide; dash is on and off lengths in dp, nil for
// solid.
func (p pen) line(pts []graph.Point, w float32, c color.NRGBA, dash []float32) {
	if len(pts) < 2 {
		return
	}
	var path clip.Path
	path.Begin(p.gtx.Ops)
	if dash == nil {
		path.MoveTo(p.pt(pts[0]))
		for _, q := range pts[1:] {
			path.LineTo(p.pt(q))
		}
	} else {
		dashes(&path, pts, dash[0], dash[1], p)
	}
	paint.FillShape(p.gtx.Ops, c, clip.Stroke{Path: path.End(), Width: p.dp(w)}.Op())
	if dash == nil && w >= 4 {
		// Round the caps and joins: a dot at every vertex.
		for _, q := range pts {
			p.disc(q, w/2, c)
		}
	}
}

// dashes adds pts as on-off dashes to path.
func dashes(path *clip.Path, pts []graph.Point, on, off float32, p pen) {
	phase, drawing := float32(0), true
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		l := float32(math.Hypot(float64(b.X-a.X), float64(b.Y-a.Y)))
		for t := float32(0); t < l; {
			seg := on
			if !drawing {
				seg = off
			}
			step := min(seg-phase, l-t)
			if drawing {
				from := graph.Point{X: a.X + (b.X-a.X)*t/l, Y: a.Y + (b.Y-a.Y)*t/l}
				to := graph.Point{X: a.X + (b.X-a.X)*(t+step)/l, Y: a.Y + (b.Y-a.Y)*(t+step)/l}
				path.MoveTo(p.pt(from))
				path.LineTo(p.pt(to))
			}
			t += step
			phase += step
			if phase >= seg {
				phase, drawing = 0, !drawing
			}
		}
	}
}

func (p pen) disc(c graph.Point, r float32, col color.NRGBA) {
	q := p.pt(c)
	rr := p.dp(r)
	paint.FillShape(p.gtx.Ops, col, clip.Ellipse{Min: image.Pt(int(q.X-rr), int(q.Y-rr)), Max: image.Pt(int(math.Ceil(float64(q.X+rr))), int(math.Ceil(float64(q.Y+rr))))}.Op(p.gtx.Ops))
}

// ring fills a circle in fill with a w dp edge in edge.
func (p pen) ring(c graph.Point, r, w float32, edge, fill color.NRGBA) {
	p.disc(c, r+w/2, edge)
	p.disc(c, r-w/2, fill)
}

// dashedRing is a planned ring: a dashed circle.
func (p pen) dashedRing(c graph.Point, r, w float32, edge, fill color.NRGBA) {
	p.disc(c, r, fill)
	var pts []graph.Point
	for i := 0; i <= 48; i++ {
		a := float64(i) / 48 * 2 * math.Pi
		pts = append(pts, graph.Point{X: c.X + r*float32(math.Cos(a)), Y: c.Y + r*float32(math.Sin(a))})
	}
	p.line(pts, w, edge, []float32{3, 2.5})
}

// text draws s with its top-left at at, in dp, and returns its width in dp.
func (p pen) text(at graph.Point, f font.Font, size theme.Step, c color.NRGBA, s string) float32 {
	return p.textW(at, f, size, c, s, 1<<14)
}

// textW draws s no wider than w dp, cut with an ellipsis.
func (p pen) textW(at graph.Point, f font.Font, size theme.Step, c color.NRGBA, s string, w float32) float32 {
	if s == "" || w <= 0 {
		return 0
	}
	g := p.gtx
	g.Constraints = layout.Constraints{Max: image.Pt(int(p.dp(w)), 1<<14)}
	o := op.Offset(p.pt(at).Round()).Push(g.Ops)
	m := op.Record(g.Ops)
	paint.ColorOp{Color: c}.Add(g.Ops)
	col := m.Stop()
	d := widget.Label{MaxLines: 1, WrapPolicy: text.WrapGraphemes}.Layout(g, p.th.Shaper, f, p.th.Sp(size), s, col)
	o.Pop()
	return float32(d.Size.X) / p.px
}

// halo draws s as textW does over a bg patch, so a line under it does
// not run through its letters.
func (p pen) halo(at graph.Point, f font.Font, size theme.Step, c color.NRGBA, s string, w float32) float32 {
	m := op.Record(p.gtx.Ops)
	tw := p.textW(graph.Point{}, f, size, c, s, w)
	call := m.Stop()
	bottom := at.Y + float32(p.th.Sp(size))*1.4 - 1
	if p.floor > 0 {
		bottom = min(bottom, p.floor)
	}
	r := image.Rectangle{Min: p.pt(graph.Point{X: at.X - 3, Y: at.Y + 1}).Round(), Max: p.pt(graph.Point{X: at.X + tw + 3, Y: bottom}).Round()}
	paint.FillShape(p.gtx.Ops, p.th.Bg, clip.UniformRRect(r, int(p.dp(3))).Op(p.gtx.Ops))
	o := op.Offset(p.pt(at).Round()).Push(p.gtx.Ops)
	call.Add(p.gtx.Ops)
	o.Pop()
	return tw
}

// textC draws s centered on x with its top at y.
func (p pen) textC(x, y float32, f font.Font, size theme.Step, c color.NRGBA, s string) {
	m := op.Record(p.gtx.Ops)
	w := p.text(graph.Point{}, f, size, c, s)
	m.Stop()
	p.halo(graph.Point{X: x - w/2, Y: y}, f, size, c, s, 1<<14)
}

// icon draws lucide path d in a box s dp wide centered on c.
func (p pen) icon(c graph.Point, s float32, d string, col color.NRGBA) {
	o := op.Offset(p.pt(graph.Point{X: c.X - s/2, Y: c.Y - s/2}).Round()).Push(p.gtx.Ops)
	sidebar.IconPath(p.gtx, d, int(p.dp(s)), col)
	o.Pop()
}

// mark draws an agent's mark in a box s dp wide with its top-left at at.
func (p pen) mark(at graph.Point, s float32, a model.Provider, alpha float32) {
	if a == "" {
		return
	}
	g := p.gtx
	o := op.Offset(p.pt(at).Round()).Push(g.Ops)
	if alpha < 1 {
		defer paint.PushOpacity(g.Ops, alpha).Pop()
	}
	sidebar.AgentMark(g, a, int(p.dp(s)), p.th.Fg)
	o.Pop()
}

// mono and semi are the label faces.
func mono(th *theme.Theme) font.Font { return th.MonoFont }
func semi(f font.Font) font.Font     { f.Weight = font.SemiBold; return f }

// Map colors from the theme.
type palette struct {
	bg, guide, future, quiet, text, fg color.NRGBA
}

func colors(th *theme.Theme) palette {
	return palette{
		bg:     th.Bg,
		guide:  theme.Mix(th.Bg, th.Fg, 0.10),
		future: theme.Mix(th.Bg, th.Fg, 0.22),
		quiet:  th.TextQuiet,
		text:   theme.Mix(th.Bg, th.Fg, 0.88),
		fg:     th.Fg,
	}
}

// laneColor is a lane's line color: its attention first, then its state.
func laneColor(th *theme.Theme, l *graph.Lane) color.NRGBA {
	switch {
	case l.Queued:
		return th.TextQuiet
	case l.Attention == graph.AttentionNeedsYou:
		return th.Yellow
	case l.Attention == graph.AttentionFailed:
		return th.Red
	case l.Stage == graph.StageMerged:
		return th.Green
	case l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass, l.State == model.LanePROpen:
		return th.Purple
	case l.State == model.LaneDone, l.State == model.LaneIdle:
		return theme.Mix(th.Bg, th.Fg, 0.68)
	}
	return th.Blue
}

// finished is a lane whose agent is done before its PR: no train, its
// whole line drawn.
func finished(l *graph.Lane) bool {
	return l.Stage == graph.StageMerged || l.State == model.LaneDone && l.Stage < graph.StagePR && l.Attention == graph.AttentionNone
}

// TrainX is where a lane's train sits on its line, in dp, and whether it
// has one: Working moves toward Pushed with the timebox spent, CI waits at
// CI, green checks sit past it. A finished or queued lane has none.
func TrainX(d *graph.Diagram, lb graph.LaneBox) (float32, bool) {
	l := lb.Lane
	if l.Queued || finished(l) {
		return 0, false
	}
	x := d.StageX(l.Stage)
	switch l.Stage {
	case graph.StageWorking:
		f := float32(0.5)
		if l.Timebox > 0 {
			f = min(1, float32(l.Elapsed)/float32(l.Timebox))
		}
		x += f * 0.85 * (d.StageX(graph.StagePushed) - x)
	case graph.StagePR:
		x += 0.45 * (d.StageX(graph.StageCI) - x)
	case graph.StageCI:
		if l.Ring != nil && l.Ring.CI == model.CheckPass && l.Attention == graph.AttentionNone {
			x += 0.2 * (d.StageX(graph.StageMerged) - x)
		}
	}
	end := lb.Path[len(lb.Path)-1].X
	return min(x, end), true
}

// solidX is where a lane's solid line ends: at its train, at the end of
// its path once merged or once a group lane's push is in its group's PR,
// else at the stage a finished lane reached. The rest of the route is
// dashed.
func solidX(d *graph.Diagram, lb graph.LaneBox) float32 {
	if x, ok := TrainX(d, lb); ok {
		return x
	}
	end := lb.Path[len(lb.Path)-1].X
	if l := lb.Lane; l.Stage == graph.StageMerged || l.Land == graph.LandGroup && l.Stage >= graph.StagePushed {
		return end
	}
	return min(d.StageX(lb.Lane.Stage), end)
}

// pendingRun is the x range of a lane's own pull request's hatched CI run,
// as Crew draws CI, and whether it has one: PR to its train, or PR to CI
// beside a stacked ring, whose route stops at the ring.
func pendingRun(d *graph.Diagram, lb graph.LaneBox) (from, to float32, ok bool) {
	if !lb.Lane.HasCIHatch() {
		return 0, 0, false
	}
	return d.StageX(graph.StagePR), max(solidX(d, lb), d.StageX(graph.StageCI)), true
}

// split cuts path at x into the part before and the part after.
func split(path []graph.Point, x float32) (before, after []graph.Point) {
	before = []graph.Point{path[0]}
	for i := 1; i < len(path); i++ {
		a, b := path[i-1], path[i]
		if b.X <= x {
			before = append(before, b)
			continue
		}
		k := float32(1)
		if b.X != a.X {
			k = (x - a.X) / (b.X - a.X)
		}
		m := graph.Point{X: x, Y: a.Y + (b.Y-a.Y)*k}
		before = append(before, m)
		return before, append([]graph.Point{m}, path[i:]...)
	}
	return before, nil
}

// meta is the text by a lane's train: "38/30m · asks".
func meta(l *graph.Lane) string {
	min := func(d time.Duration) string { return strconv.Itoa(int(d.Minutes())) }
	box := ""
	if l.Timebox > 0 {
		box = "/" + min(l.Timebox)
	}
	switch {
	case l.Attention == graph.AttentionNeedsYou:
		return min(l.Elapsed) + box + "m · asks"
	case l.Attention == graph.AttentionFailed:
		// A lane past PR holds its own PR's ring, so its CI is the lane's.
		if l.Stage >= graph.StagePR && l.Ring != nil && l.Ring.CI == model.CheckFail {
			if l.Escalated {
				return "2nd red · respawn"
			}
			return "CI failed"
		}
		return "agent error"
	case l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass:
		return "checks green"
	case l.Stage == graph.StageCI:
		return "CI running"
	case l.Stage == graph.StagePR:
		return "PR open"
	case l.Stage == graph.StagePushed:
		return "pushed"
	case l.Stage == graph.StageClaimed:
		return "claimed"
	}
	return min(l.Elapsed) + box + "m"
}

// trainGlyph is the icon in a lane's train.
func trainGlyph(l *graph.Lane) string {
	switch {
	case l.Attention == graph.AttentionNeedsYou:
		return glyphAsk
	case l.Attention == graph.AttentionFailed:
		return glyphFailed
	case l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass:
		return glyphPR
	case l.Stage >= graph.StagePR:
		return glyphCI
	}
	return glyphWorking
}

// ink is an accent as label text: moved toward Fg until it reads on the
// map. Lines and marks keep the raw accent.
func ink(th *theme.Theme, c color.NRGBA) color.NRGBA { return th.Readable(c, th.Bg) }

// hatch draws pts' first to last point as a hatched CI segment, as Crew
// draws a running check.
func (p pen) hatch(pts []graph.Point, bg color.NRGBA) {
	if len(pts) < 2 {
		return
	}
	a, b := p.pt(pts[0]), p.pt(pts[len(pts)-1])
	h := p.dp(9)
	rect := image.Rect(int(a.X), int(a.Y-h/2), int(b.X), int(a.Y+h/2))
	sidebar.LaneSegment(p.gtx, p.th, rect, int(h/2), bg, model.LaneCI)
}

// train is a 11 dp station marker with glyph in it.
func (p pen) train(at graph.Point, c color.NRGBA, glyph string) {
	p.ring(at, 9.5, 3, p.th.Bg, c)
	p.icon(at, 14, glyph, p.th.Bg)
}

func (v *View) drawMap(gtx layout.Context, th *theme.Theme, f Frame) {
	d := &v.d
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	pc := colors(th)
	bottom := d.Height
	// Station guides and names.
	for _, s := range d.Stations {
		p.line([]graph.Point{{X: s.X, Y: 44}, {X: s.X, Y: bottom - 20}}, 1, pc.guide, []float32{2, 5})
		p.textC(s.X, 16, th.UIFont, theme.Large, th.Muted, s.Name)
	}
	for _, r := range d.Rails {
		p.line([]graph.Point{{X: r.X, Y: r.Y0}, {X: r.X, Y: r.Y1}}, 8, th.Green, nil)
		p.textC(r.Label.X, r.Label.Y-12, semi(th.UIFont), theme.Large, th.Fg, r.Base)
	}
	// Lines first, so rings, trains and labels sit on top of them.
	for _, rb := range d.Rings {
		v.drawTrunk(p, pc, rb)
	}
	trains := map[*graph.Lane]float32{}
	for _, lb := range d.Lanes {
		l := lb.Lane
		col := laneColor(th, l)
		w := float32(7)
		if l.ID == v.Selected {
			w = 9
		}
		if l.Queued {
			p.line(lb.Path, 2.5, pc.future, []float32{5, 5})
			continue
		}
		if x, ok := TrainX(d, lb); ok {
			trains[l] = x
		}
		reach := solidX(d, lb)
		before, after := split(lb.Path, reach)
		if from, to, ok := pendingRun(d, lb); ok {
			solid, _ := split(before, from)
			p.line(solid, w, col, nil)
			p.hatch([]graph.Point{{X: from, Y: lb.Y}, {X: to, Y: lb.Y}}, pc.bg)
		} else {
			p.line(before, w, col, nil)
		}
		p.line(after, 2.5, pc.future, []float32{5, 5})
		for _, s := range d.Stations[1:] {
			if s.X < reach-14 && s.X < lb.Path[len(lb.Path)-1].X-30 {
				p.line([]graph.Point{{X: s.X, Y: lb.Y - 8}, {X: s.X, Y: lb.Y + 8}}, 2.5, th.Fg, nil)
			}
		}
	}
	// Arrows go between the lines and the labels, as A+ layers them.
	if v.Messages != graph.MessagesOff {
		v.drawEdges(p, pc, f, trains)
	}
	// Group headers mask the arrows under them, as lane labels do.
	for _, h := range d.Headers {
		f := mono(th)
		if h.Text == graph.OwnGroup {
			f = th.UIFont
		}
		p := p.above(h.Floor)
		w := p.halo(graph.Point{X: h.Box.Min.X, Y: h.Box.Min.Y - 1}, f, theme.Large, th.Fg, h.Text, 1<<14)
		if h.PR > 0 {
			p.halo(graph.Point{X: h.Box.Min.X + w + 6, Y: h.Box.Min.Y - 1}, th.UIFont, theme.Large, th.Muted, "#"+strconv.Itoa(h.PR), 1<<14)
		}
	}
	for _, rb := range d.Rings {
		v.drawRing(p, pc, rb)
	}
	for _, lb := range d.Lanes {
		l := lb.Lane
		col := laneColor(th, l)
		start := lb.Path[0]
		if l.Queued {
			p.dashedRing(start, 5, 2.5, pc.quiet, pc.bg)
		} else {
			p.ring(start, 5, 3, col, pc.bg)
		}
		v.drawLabel(p, pc, lb)
		if l.Queued {
			p.halo(graph.Point{X: lb.Wait.Min.X, Y: lb.Wait.Min.Y - 2}, th.UIFont, theme.Body, th.Muted, l.WaitText(), lb.Wait.Max.X-lb.Wait.Min.X)
			continue
		}
		if l.Stage == graph.StageMerged {
			end := lb.Path[len(lb.Path)-1]
			p.ring(end, 5, 3, th.Green, pc.bg)
			txt := "merged"
			if !l.Start.IsZero() {
				txt += " " + l.Start.Add(l.Elapsed).Local().Format("15:04")
			}
			p.above(nextLine(lb.Y)).textC(d.StageX(graph.StageCI), lb.Y+12, th.UIFont, theme.Body, ink(th, th.Green), txt)
			continue
		}
		x, ok := trains[l]
		if !ok {
			continue
		}
		at := graph.Point{X: x, Y: lb.Y}
		p.train(at, col, trainGlyph(l))
		if _, _, ok := pendingRun(d, lb); ok && x < d.StageX(graph.StageCI)-40 {
			// A stacked lane's train sits at its ring: its text follows the
			// ring's "#PR" under the line, clear of the hatch.
			m := op.Record(p.gtx.Ops)
			w := p.text(graph.Point{}, th.UIFont, theme.Large, th.Fg, "#"+strconv.Itoa(l.Ring.PR))
			m.Stop()
			p.above(nextLine(lb.Y)).halo(graph.Point{X: x + 7 + w + 8, Y: lb.Y + 13}, th.UIFont, theme.Body, ink(th, col), meta(l), 1<<14)
		} else if x < d.StageX(graph.StageCI)-40 {
			p.halo(graph.Point{X: x + 17, Y: lb.Y - 9}, th.UIFont, theme.Body, ink(th, col), meta(l), 1<<14)
		} else {
			p.above(nextLine(lb.Y)).textC(x, lb.Y+15, th.UIFont, theme.Body, ink(th, col), meta(l))
		}
	}
	if v.Messages != graph.MessagesOff {
		v.drawNodes(p, pc, f)
	}
}

// drawTrunk draws a group ring's line into the rail: hatched while its CI
// runs, as Crew draws CI, then dashed to the rail; solid green once merged.
func (v *View) drawTrunk(p pen, pc palette, rb graph.RingBox) {
	if len(rb.Tail) < 2 {
		return
	}
	r := rb.Ring
	th := p.th
	if r.State == model.PRMerged {
		p.line(rb.Tail, 7, th.Green, nil)
		return
	}
	ciX := v.d.StageX(graph.StageCI)
	if r.Planned() {
		p.line(rb.Tail, 2.5, pc.future, []float32{5, 5})
		return
	}
	before, after := split(rb.Tail, ciX)
	switch r.CI {
	case model.CheckPending:
		p.hatch(before, pc.bg)
	case model.CheckFail:
		p.line(before, 7, th.Red, nil)
	case model.CheckPass:
		p.line(before, 7, th.Purple, nil)
	default:
		p.line(before, 7, theme.Mix(th.Bg, th.Fg, 0.68), nil)
	}
	p.line(after, 2.5, pc.future, []float32{5, 5})
}

func ringMeta(th *theme.Theme, r *graph.Ring) (string, color.NRGBA, string) {
	switch r.CI {
	case model.CheckPending:
		return "CI running", th.Blue, glyphCI
	case model.CheckFail:
		return "CI failed", th.Red, glyphFailed
	case model.CheckPass:
		return "checks green", th.Purple, glyphPR
	}
	return "", th.Muted, ""
}

func (v *View) drawRing(p pen, pc palette, rb graph.RingBox) {
	th := p.th
	r := rb.Ring
	if rb.HasBar {
		p.line([]graph.Point{rb.Bar[0], rb.Bar[1]}, 4, theme.Mix(th.Bg, th.Fg, 0.4), []float32{4, 4})
	}
	label := ""
	if r.PR > 0 {
		label = "#" + strconv.Itoa(r.PR)
	}
	switch {
	case r.Planned():
		p.dashedRing(rb.At, 9, 2.5, theme.Mix(th.Bg, th.Fg, 0.6), pc.bg)
		if rb.HasBar {
			label = "next PR"
		}
		p.halo(graph.Point{X: rb.At.X + 18, Y: rb.At.Y - 9}, th.UIFont, theme.Large, th.Muted, label, 1<<14)
		return
	case r.Group:
		p.ring(rb.At, 11, 3, th.Fg, pc.bg)
	default:
		p.ring(rb.At, 6, 2.5, theme.Mix(th.Bg, th.Fg, 0.6), pc.bg)
	}
	p.above(nextLine(rb.At.Y)).halo(graph.Point{X: rb.At.X + 7, Y: rb.Label.Min.Y}, th.UIFont, theme.Large, th.Fg, label, 1<<14)
	if r.Group && len(rb.Tail) > 1 && r.State != model.PRMerged {
		if txt, col, g := ringMeta(th, r); txt != "" {
			at := graph.Point{X: v.d.StageX(graph.StageCI), Y: rb.At.Y}
			p.train(at, col, g)
			p.above(nextLine(at.Y)).textC(at.X, at.Y+15, th.UIFont, theme.Body, ink(th, col), txt)
		}
	}
}

// drawLabel draws a lane's mark, ticket, title and driver as Layout fit
// them.
func (v *View) drawLabel(p pen, pc palette, lb graph.LaneBox) {
	th := p.th
	l := lb.Lane
	lab := lb.Label
	alpha, tc, ic, dc := float32(1), th.Fg, pc.text, th.Muted
	if l.Queued {
		alpha, tc, ic, dc = 0.5, pc.quiet, pc.quiet, pc.quiet
	}
	at := lab.Box.Min
	// Mask what runs under the label, arrows and station guides, as A+
	// strokes its text with the background.
	mask := image.Rectangle{Min: p.pt(graph.Point{X: at.X - 3, Y: at.Y}).Round(), Max: p.pt(graph.Point{X: lab.Box.Max.X + 3, Y: lab.Box.Max.Y}).Round()}
	paint.FillShape(p.gtx.Ops, pc.bg, clip.UniformRRect(mask, int(p.dp(3))).Op(p.gtx.Ops))
	p.mark(graph.Point{X: at.X, Y: at.Y + 1}, 16, l.Driver.Provider, alpha)
	x := at.X + 23
	y := at.Y - 1
	room := lab.Box.Max.X - x
	if lab.Ticket != "" {
		x += p.textW(graph.Point{X: x, Y: y}, mono(th), theme.Large, tc, lab.Ticket, room) + 8
	}
	if lab.Title != "" {
		x += p.textW(graph.Point{X: x, Y: y}, th.UIFont, theme.Large, ic, lab.Title, lab.Box.Max.X-x) + 10
	}
	if lab.Driver != "" {
		p.textW(graph.Point{X: x, Y: y}, th.UIFont, theme.Large, dc, DriverText(l), lab.Box.Max.X-x+40)
	}
}

// DriverText is a lane's driver as the map labels it: the short model name
// at its effort, "Sol xhigh → Opus high" after a respawn.
func DriverText(l *graph.Lane) string {
	short := func(id, effort, preset string) string {
		if id == "" {
			return preset
		}
		return chatin.DriverLabel(id, effort)
	}
	cur := short(l.Driver.Model, l.Driver.Effort, l.Driver.Preset)
	if l.Driver.PrevModel != "" || l.Driver.PrevPreset != "" {
		return short(l.Driver.PrevModel, l.Driver.PrevEffort, l.Driver.PrevPreset) + " → " + cur
	}
	return cur
}

// edgeColor is an arrow's color: the kind's color while fresh, grey after.
func edgeColor(th *theme.Theme, e graph.Edge, now time.Time) color.NRGBA {
	if now.Sub(e.Last) >= 10*time.Minute || e.Dim { // grey when nextChange's wakeup lands
		return theme.Mix(th.Bg, th.Fg, 0.35)
	}
	switch e.Kind {
	case "ci":
		return th.Red
	case "ask":
		return th.Yellow
	case "answer", "you":
		return th.Blue
	}
	return theme.Mix(th.Bg, th.Fg, 0.9)
}

// EdgeWidth is an arrow's width in dp for count messages.
func EdgeWidth(count int) float32 { return min(6, 1.6+float32(count-1)*1.4) }

func (v *View) drawEdges(p pen, pc palette, f Frame, trains map[*graph.Lane]float32) {
	th := p.th
	// An arrow meets a lane at its train, as the mockup draws it.
	at := map[string]graph.Point{}
	for _, lb := range v.d.Lanes {
		if x, ok := trains[lb.Lane]; ok {
			at[lb.Lane.ID] = graph.Point{X: x, Y: lb.Y}
		}
	}
	anchor := func(id string) (graph.Point, bool) {
		if q, ok := at[id]; ok {
			return q, true
		}
		return v.d.Anchor(id)
	}
	for _, e := range graph.Edges(f.Messages, v.Messages, f.Now, v.Selected) {
		a, ok1 := anchor(e.From)
		b, ok2 := anchor(e.To)
		if !ok1 || !ok2 {
			continue
		}
		dx, dy := b.X-a.X, b.Y-a.Y
		c := graph.Point{X: (a.X+b.X)/2 - dy*0.16, Y: (a.Y+b.Y)/2 + dx*0.16}
		cut := func(from, to graph.Point, r float32) graph.Point {
			vx, vy := from.X-to.X, from.Y-to.Y
			l := float32(math.Hypot(float64(vx), float64(vy)))
			if l == 0 {
				return to
			}
			return graph.Point{X: to.X + vx/l*r, Y: to.Y + vy/l*r}
		}
		if !isNode(e.From) {
			a = cut(c, a, 14)
		}
		if !isNode(e.To) {
			b = cut(c, b, 15)
		}
		col := edgeColor(th, e, f.Now)
		touch := e.From == v.Selected || e.To == v.Selected
		if !touch {
			col.A = uint8(float32(col.A) * 0.55)
		}
		var pts []graph.Point
		for i := 0; i <= 32; i++ {
			t := float32(i) / 32
			u := 1 - t
			pts = append(pts, graph.Point{X: u*u*a.X + 2*u*t*c.X + t*t*b.X, Y: u*u*a.Y + 2*u*t*c.Y + t*t*b.Y})
		}
		// Stop the line short of the head.
		head := float32(10)
		line := pts
		for len(line) > 2 && dist(line[len(line)-1], b) < head-2 {
			line = line[:len(line)-1]
		}
		var dash []float32
		if e.All {
			dash = []float32{6, 5}
		}
		p.line(line, EdgeWidth(e.Count), col, dash)
		v.arrowHead(p, c, b, head, col)
		if e.Count > 1 {
			m := pts[16]
			p.textC(m.X, m.Y-9, mono(th), theme.Body, theme.Mix(th.Bg, th.Fg, 0.8), strconv.Itoa(e.Count))
		}
	}
}

func dist(a, b graph.Point) float32 {
	return float32(math.Hypot(float64(a.X-b.X), float64(a.Y-b.Y)))
}

func (v *View) arrowHead(p pen, from, tip graph.Point, s float32, col color.NRGBA) {
	dx, dy := tip.X-from.X, tip.Y-from.Y
	l := float32(math.Hypot(float64(dx), float64(dy)))
	if l == 0 {
		return
	}
	ux, uy := dx/l, dy/l
	base := graph.Point{X: tip.X - ux*s, Y: tip.Y - uy*s}
	var path clip.Path
	path.Begin(p.gtx.Ops)
	path.MoveTo(p.pt(tip))
	path.LineTo(p.pt(graph.Point{X: base.X - uy*s/2, Y: base.Y + ux*s/2}))
	path.LineTo(p.pt(graph.Point{X: base.X + uy*s/2, Y: base.Y - ux*s/2}))
	path.Close()
	paint.FillShape(p.gtx.Ops, col, clip.Outline{Path: path.End()}.Op())
}

func isNode(id string) bool { return id == graph.NodeYou || id == graph.NodePitwall }

func (v *View) drawNodes(p pen, pc palette, f Frame) {
	th := p.th
	asks := false
	for _, l := range f.Graph.Lanes() {
		asks = asks || l.Attention == graph.AttentionNeedsYou
	}
	prov := map[string]model.Provider{}
	for _, o := range f.Graph.Orchestrators {
		prov[o.ID] = o.Provider
	}
	for _, n := range v.d.Nodes {
		r := image.Rectangle{Min: p.pt(n.Box.Min).Round(), Max: p.pt(n.Box.Max).Round()}
		rad := r.Dy() / 2
		edge := theme.Mix(th.Bg, th.Fg, 0.2)
		if n.ID == graph.NodeYou && asks {
			edge = th.Yellow
		}
		paint.FillShape(p.gtx.Ops, edge, clip.UniformRRect(r, rad).Op(p.gtx.Ops))
		paint.FillShape(p.gtx.Ops, th.Surface, clip.UniformRRect(r.Inset(max(1, int(p.dp(1.5)))), rad).Op(p.gtx.Ops))
		at := graph.Point{X: n.Box.Min.X + 12, Y: n.At.Y}
		if a := prov[n.ID]; a != "" {
			p.mark(graph.Point{X: at.X, Y: at.Y - 8}, 16, a, 1)
		} else {
			p.ring(graph.Point{X: at.X + 8, Y: at.Y}, 4.5, 2, edgeOr(th, n.ID == graph.NodeYou && asks), th.Surface)
		}
		p.textW(graph.Point{X: at.X + 24, Y: at.Y - 10}, semi(th.UIFont), theme.Large, th.Fg, n.Name, n.Box.Max.X-at.X-30)
	}
}

func edgeOr(th *theme.Theme, ask bool) color.NRGBA {
	if ask {
		return th.Yellow
	}
	return theme.Mix(th.Bg, th.Fg, 0.8)
}

// chip is a top bar count: a colored dot, the number and its word.
type chip struct {
	n    int
	word string
	col  color.NRGBA
}

// Chips counts the graph's lanes the way the top bar shows them.
func chips(th *theme.Theme, g graph.Graph) []chip {
	out := []chip{{word: "needs you", col: th.Yellow}, {word: "failed", col: th.Red}, {word: "working", col: th.Blue},
		{word: "PR open", col: th.Purple}, {word: "pushed", col: th.Muted}, {word: "merged", col: th.Green}, {word: "queued", col: th.TextQuiet}}
	for _, l := range g.Lanes() {
		i := 2
		switch {
		case l.Queued:
			i = 6
		case l.Attention == graph.AttentionNeedsYou:
			i = 0
		case l.Attention == graph.AttentionFailed:
			i = 1
		case l.Stage == graph.StageMerged:
			i = 5
		case l.Stage >= graph.StagePR:
			i = 3
		case l.Stage == graph.StagePushed:
			i = 4
		}
		out[i].n++
	}
	var kept []chip
	for _, c := range out {
		if c.n > 0 {
			kept = append(kept, c)
		}
	}
	return kept
}

func (v *View) drawBar(gtx layout.Context, th *theme.Theme, f Frame, r image.Rectangle) {
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect(r).Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(r.Min.X, r.Max.Y-max(1, gtx.Dp(1)), r.Max.X, r.Max.Y)).Op())
	o := op.Offset(r.Min).Push(gtx.Ops)
	defer o.Pop()
	h := float32(r.Dy()) / p.px
	mid := h / 2
	x := float32(18)
	x += p.text(graph.Point{X: x, Y: mid - 10}, semi(th.UIFont), theme.Large, th.Fg, "Fleet") + 14
	right := float32(r.Dx())/p.px - 18
	// Close [Esc] ends the bar, as the mockup's.
	{
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(r.Dx(), r.Dy())}
		d := kit.ButtonHint(g, th, &v.close, kit.Secondary, kit.Small, "Close", "Esc")
		call := m.Stop()
		right -= float32(d.Size.X) / p.px
		co := op.Offset(image.Pt(int(right*p.px), (r.Dy()-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		co.Pop()
		right -= 12
	}
	ddX := right - float32(ddW)
	if room := min(float32(180), ddX-110-x); room >= 80 {
		tr := image.Rectangle{Min: p.pt(graph.Point{X: x, Y: mid - 14}).Round(), Max: p.pt(graph.Point{X: x + room, Y: mid + 14}).Round()}
		v.drawScope(gtx, th, f, tr)
		x += room + 12
	}
	for _, c := range chips(th, f.Graph) {
		txt := strconv.Itoa(c.n) + " " + c.word
		m := op.Record(gtx.Ops)
		w := p.text(graph.Point{}, th.UIFont, theme.Small, th.Fg, txt)
		call := m.Stop()
		cw := w + 30
		if x+cw > ddX-130 {
			break
		}
		box := image.Rectangle{Min: p.pt(graph.Point{X: x, Y: mid - 12}).Round(), Max: p.pt(graph.Point{X: x + cw, Y: mid + 12}).Round()}
		paint.FillShape(gtx.Ops, th.Border, clip.UniformRRect(box, box.Dy()/2).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(box.Inset(1), box.Dy()/2-1).Op(gtx.Ops))
		p.disc(graph.Point{X: x + 12, Y: mid}, 3, c.col)
		to := op.Offset(p.pt(graph.Point{X: x + 20, Y: mid - 8}).Round()).Push(gtx.Ops)
		call.Add(gtx.Ops)
		to.Pop()
		x += cw + 6
	}

	// Messages [M] and its dropdown.
	lw := p.text(graph.Point{X: ddX - 98, Y: mid - 9}, th.UIFont, theme.Body, th.Muted, "Messages")
	kb := image.Rectangle{Min: p.pt(graph.Point{X: ddX - 98 + lw + 8, Y: mid - 10}).Round(), Max: p.pt(graph.Point{X: ddX - 98 + lw + 26, Y: mid + 10}).Round()}
	paint.FillShape(gtx.Ops, th.Border, clip.UniformRRect(kb, gtx.Dp(4)).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(kb.Inset(1), gtx.Dp(3)).Op(gtx.Ops))
	p.textC(ddX-98+lw+17, mid-8, mono(th), theme.Small, th.Muted, "M")

	tr := image.Rectangle{Min: p.pt(graph.Point{X: ddX, Y: mid - 14}).Round(), Max: p.pt(graph.Point{X: right, Y: mid + 14}).Round()}
	v.ddRect = tr.Add(r.Min)
	drawDropdownTrigger(gtx, th, tr, &v.ddBtn, MessageLabels[v.Messages], v.ddOpen)
	if v.ddOpen {
		items := make([]kit.DropdownItem, len(MessageLabels))
		for i := range items {
			items[i] = kit.DropdownItem{Btn: &v.ddRows[i], Label: MessageLabels[i]}
		}
		at := image.Pt(tr.Min.X, tr.Max.Y+gtx.Dp(4))
		picked, done := v.dd.Layout(gtx, th, at, tr.Dx(), items, int(v.Messages), dropdownStyle(th))
		if picked >= 0 {
			v.Messages = graph.Messages(picked)
		}
		if done {
			v.ddOpen = false
		}
	}
}

func (v *View) drawScope(gtx layout.Context, th *theme.Theme, f Frame, tr image.Rectangle) {
	for v.scopeBtn.Clicked(gtx) {
		v.scopeOpen = !v.scopeOpen
		if v.scopeOpen {
			v.ddOpen = false
			v.dd.Close(gtx)
			v.scopeMenu.Open(gtx.Now)
		} else {
			v.scopeMenu.Close(gtx)
		}
	}
	choices := f.Orchestrators
	if choices == nil {
		choices = f.Graph.Orchestrators
	}
	const all = "All orchestrators"
	sel, label := 0, all
	for i, o := range choices {
		if o.ID == v.Scope {
			sel, label = i+1, o.Name
		}
	}
	drawDropdownTrigger(gtx, th, tr, &v.scopeBtn, label, v.scopeOpen)
	if !v.scopeOpen {
		return
	}
	items := make([]kit.DropdownItem, len(choices)+1)
	for len(v.scopeRows) < len(items) {
		v.scopeRows = append(v.scopeRows, new(widget.Clickable))
	}
	items[0] = kit.DropdownItem{Btn: v.scopeRows[0], Label: all}
	for i, o := range choices {
		items[i+1] = kit.DropdownItem{Btn: v.scopeRows[i+1], Label: o.Name}
	}
	v.scopeMenu.Anchor, v.scopeMenu.Bounds = tr, image.Rectangle{Max: gtx.Constraints.Max}
	at := image.Pt(tr.Min.X, tr.Max.Y+gtx.Dp(4))
	picked, done := v.scopeMenu.Layout(gtx, th, at, max(tr.Dx(), gtx.Dp(180)), items, sel, dropdownStyle(th))
	if picked >= 0 && picked != sel {
		v.Scope, v.Selected, v.scroll, v.panX = "", "", 0, 0
		if picked > 0 {
			v.Scope = choices[picked-1].ID
		}
	}
	if done {
		v.scopeOpen = false
	}
}

func drawDropdownTrigger(gtx layout.Context, th *theme.Theme, tr image.Rectangle, btn *widget.Clickable, label string, open bool) {
	to := op.Offset(tr.Min).Push(gtx.Ops)
	g := gtx
	g.Constraints = layout.Exact(tr.Size())
	kit.Clickable(g, btn, func(gtx layout.Context) layout.Dimensions {
		sz := gtx.Constraints.Max
		ring := th.BorderStrong
		if btn.Hovered() || open {
			ring = theme.Mix(th.Bg, th.Fg, 0.45)
		}
		paint.FillShape(gtx.Ops, ring, clip.UniformRRect(image.Rectangle{Max: sz}, gtx.Dp(theme.RadiusControl)).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(image.Rectangle{Max: sz}.Inset(1), gtx.Dp(theme.RadiusControl)-1).Op(gtx.Ops))
		q := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
		hh := float32(sz.Y) / q.px
		q.textW(graph.Point{X: 10, Y: hh/2 - 9}, th.UIFont, theme.Body, th.Fg, label, float32(sz.X)/q.px-34)
		o := op.Offset(image.Pt(sz.X-gtx.Dp(22), (sz.Y-gtx.Dp(14))/2)).Push(gtx.Ops)
		sidebar.Icon(gtx, "chevron-down", gtx.Dp(14), th.Muted)
		o.Pop()
		return layout.Dimensions{Size: sz}
	})
	to.Pop()
}

func (v *View) drawTicker(gtx layout.Context, th *theme.Theme, f Frame, r image.Rectangle) {
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect(r).Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+max(1, gtx.Dp(1)))).Op())
	o := op.Offset(r.Min).Push(gtx.Ops)
	defer o.Pop()
	mid := float32(r.Dy()) / p.px / 2
	right := float32(r.Dx())/p.px - 14
	// Legend from the right.
	legend := func(txt string, draw func(x float32)) {
		m := op.Record(gtx.Ops)
		w := p.text(graph.Point{}, th.UIFont, theme.Small, th.Muted, txt)
		call := m.Stop()
		right -= w
		to := op.Offset(p.pt(graph.Point{X: right, Y: mid - 8}).Round()).Push(gtx.Ops)
		call.Add(gtx.Ops)
		to.Pop()
		right -= 30
		draw(right)
		right -= 18
	}
	legend("Stacked PR", func(x float32) {
		x += 16
		p.ring(graph.Point{X: x, Y: mid - 6}, 3.5, 1.8, th.Fg, th.Bg)
		p.line([]graph.Point{{X: x, Y: mid - 1}, {X: x, Y: mid + 2}}, 1.8, th.Muted, nil)
		p.dashedRing(graph.Point{X: x, Y: mid + 6}, 3.5, 1.5, th.Muted, th.Bg)
	})
	if v.Messages != graph.MessagesOff {
		lc := theme.Mix(th.Bg, th.Fg, 0.9)
		legend("To all", func(x float32) {
			p.line([]graph.Point{{X: x, Y: mid}, {X: x + 18, Y: mid}}, 2, lc, []float32{4, 3})
			v.arrowHead(p, graph.Point{X: x, Y: mid}, graph.Point{X: x + 26, Y: mid}, 8, lc)
		})
		legend("Message, width = count", func(x float32) {
			p.line([]graph.Point{{X: x, Y: mid}, {X: x + 18, Y: mid}}, 2, lc, nil)
			v.arrowHead(p, graph.Point{X: x, Y: mid}, graph.Point{X: x + 26, Y: mid}, 8, lc)
		})
	}
	x := float32(14)
	room := right - x
	if f.Last == nil {
		p.textW(graph.Point{X: x, Y: mid - 9}, th.UIFont, theme.Body, th.Muted, "No messages yet", room)
		return
	}
	m := f.Last
	for _, part := range []struct {
		s string
		f font.Font
		c color.NRGBA
	}{
		{m.At.Local().Format("15:04"), mono(th), th.Muted},
		{m.From + " → " + m.To, mono(th), th.Muted},
		{m.Text, th.UIFont, colors(th).text},
	} {
		w := p.textW(graph.Point{X: x, Y: mid - 9}, part.f, theme.Body, part.c, part.s, right-x-8)
		x += w + 10
		if x >= right {
			break
		}
	}
}
