package fleet

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Train and message-node glyphs, lucide-style paths in a 24 box.
const (
	glyphAsk         = "M12 7v6M12 16.5v.01"
	glyphFailed      = "m8 8 8 8M16 8l-8 8"
	glyphWorking     = "M12 4a8 8 0 1 0 8 8"
	glyphIdle        = "M10 8v8M14 8v8"
	glyphCI          = "M5 12h3l2-5 4 10 2-5h3"
	glyphPR          = "M7 4a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM7 16a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM17 16a2 2 0 1 0 0 4a2 2 0 1 0 0-4zM7 8v8M17 16V9a3 3 0 0 0-3-3h-3"
	glyphDone        = "m6 12 4 4 8-8"
	glyphCircleCheck = "M2 12a10 10 0 1 0 20 0a10 10 0 1 0-20 0M9 12l2 2 4-4"
	glyphUser        = "M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2M12 3a4 4 0 1 0 0 8a4 4 0 1 0 0-8z"
	glyphAuto        = "M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z"

	workTick      = time.Second
	workSpinSteps = 4 // 90 deg per 1s tick, one turn every 4s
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

// overLine is the top of Body text that ends just above a line at y, at
// any text size.
func overLine(th *theme.Theme, y float32) float32 { return y - 8 - float32(th.Sp(theme.Body))*1.3 }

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
	p.iconRot(c, s, d, col, 0)
}

// iconRot draws lucide path d rotated clockwise by rot radians around c.
func (p pen) iconRot(c graph.Point, s float32, d string, col color.NRGBA, rot float32) {
	sz := int(p.dp(s))
	defer op.Offset(p.pt(graph.Point{X: c.X - s/2, Y: c.Y - s/2}).Round()).Push(p.gtx.Ops).Pop()
	if rot != 0 {
		mid := f32.Pt(float32(sz)/2, float32(sz)/2)
		defer op.Affine(f32.AffineId().Rotate(mid, rot)).Push(p.gtx.Ops).Pop()
	}
	sidebar.IconPath(p.gtx, d, sz, col)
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

// face draws a named agent's circular face at at (top-left in dp) of size s dp
// with an optional family corner badge over base.
func (p pen) face(at graph.Point, s float32, cache *sidebar.FaceCache, host string, face model.AgentFace, prov model.Provider, base color.NRGBA, alpha float32) {
	g := p.gtx
	o := op.Offset(p.pt(at).Round()).Push(g.Ops)
	sidebar.DrawFace(g, p.th, cache, host, face, prov, int(math.Round(float64(p.dp(s)))), base, alpha)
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

// needsYou reports whether l waits on the user (a prompt, question or form).
func needsYou(l *graph.Lane) bool {
	return l.Attention == graph.AttentionNeedsYou || l.State == model.LaneNeedsYou
}

// stalled reports whether l has been idle before PR past StallAfter at clock
// advance delta.
func stalled(l *graph.Lane, delta time.Duration) bool {
	return !l.Queued && l.State == model.LaneIdle && l.Stage < graph.StagePR &&
		l.Attention == graph.AttentionNone && laneStateFor(l, delta) >= graph.StallAfter
}

// laneColor is a lane's line color at build time.
func laneColor(th *theme.Theme, l *graph.Lane) color.NRGBA {
	return laneColorAt(th, l, 0)
}

// laneColorAt is a lane's line color at clock advance delta: attention first,
// then state (including idle crossing the stall threshold).
func laneColorAt(th *theme.Theme, l *graph.Lane, delta time.Duration) color.NRGBA {
	switch {
	case l.Queued:
		return th.TextQuiet
	case needsYou(l):
		return th.StateNeedsYou
	case l.Attention == graph.AttentionFailed:
		return th.StateFailed
	case l.Stage == graph.StageMerged:
		return th.StateMerged
	case l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass, l.State == model.LanePROpen:
		return th.StatePROpen
	case l.State == model.LaneDone:
		return th.StateDone
	case stalled(l, delta):
		return th.StateStalled
	case l.State == model.LaneIdle:
		return th.StateIdle
	}
	return th.StateWorking
}

// finished is a lane whose agent is done before its PR: no train, its
// whole line drawn.
func finished(l *graph.Lane) bool {
	return l.Stage == graph.StageMerged || l.State == model.LaneDone && l.Stage < graph.StagePR && l.Attention == graph.AttentionNone
}

// TrainX is where a lane's train sits on its line, in dp, and whether it
// has one: on the column of the stage the lane reached, capped at the end
// of its path. A finished or queued lane has none.
func TrainX(d *graph.Diagram, lb graph.LaneBox) (float32, bool) {
	l := lb.Lane
	if l.Queued || finished(l) {
		return 0, false
	}
	x := d.StageX(l.Stage)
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

// pathPoint returns the point on path at horizontal coordinate x.
func pathPoint(path []graph.Point, x float32) graph.Point {
	if len(path) == 0 {
		return graph.Point{}
	}
	if x <= path[0].X {
		return path[0]
	}
	before, _ := split(path, x)
	return before[len(before)-1]
}

type headKind uint8

const (
	headNone headKind = iota // queued task, not started yet
	headMerged
	headDone
	headStalled
	headTrain
)

type laneHeadInfo struct {
	kind  headKind
	at    graph.Point
	label string
}

// laneHead returns lb's head marker kind, position along lb.Path, and status
// label. Only queued lanes have headNone; every started worker gets a head and
// non-empty label at the stage it reached.
func laneHead(d *graph.Diagram, lb graph.LaneBox, trainX float32, hasTrain bool, delta time.Duration) laneHeadInfo {
	l := lb.Lane
	if l.Queued {
		return laneHeadInfo{}
	}
	end := lb.Path[len(lb.Path)-1]
	if l.Stage == graph.StageMerged {
		txt := "merged"
		if !l.Start.IsZero() {
			txt += " " + l.Start.Add(l.Elapsed).Local().Format("15:04")
		}
		return laneHeadInfo{kind: headMerged, at: end, label: txt}
	}
	if !hasTrain {
		x := min(d.StageX(l.Stage), end.X)
		return laneHeadInfo{kind: headDone, at: pathPoint(lb.Path, x), label: metaAt(l, delta)}
	}
	kind := headTrain
	if stalled(l, delta) {
		kind = headStalled
	}
	return laneHeadInfo{kind: kind, at: pathPoint(lb.Path, trainX), label: metaAt(l, delta)}
}

// meta is the text by a lane's head: stage (when beyond Working) plus current
// agent state and time in that state, e.g. "working 8m", "pushed · idle 12m",
// "needs you 3m".
func meta(l *graph.Lane) string { return metaAt(l, 0) }

// metaAt is meta with delta added to a running lane's time in its current state.
func metaAt(l *graph.Lane, delta time.Duration) string {
	dur := ""
	if m := int(laneStateFor(l, delta).Minutes()); m > 0 {
		dur = " " + strconv.Itoa(m) + "m"
	}
	var state string
	switch {
	case needsYou(l):
		state = "needs you" + dur
	case l.Attention == graph.AttentionFailed:
		// A lane past PR holds its own PR's ring, so its CI is the lane's.
		if l.Stage >= graph.StagePR && l.Ring != nil && l.Ring.CI == model.CheckFail {
			if l.Escalated {
				return "Respawned"
			}
			return "CI failed"
		}
		return "failed · agent error"
	case l.State == model.LaneDone:
		state = "done"
	case stalled(l, delta):
		state = "stalled" + dur
	case l.State == model.LaneIdle:
		state = "idle" + dur
	case dur == "" && l.Elapsed+delta < time.Minute:
		state = "just started"
	default:
		state = "working" + dur
	}
	switch l.Stage {
	case graph.StageCI:
		if l.Ring != nil && l.Ring.CI == model.CheckPass {
			if l.State == model.LanePROpen && !needsYou(l) {
				return "checks green"
			}
			return "checks green · " + state
		}
		if l.State == model.LaneCI && !needsYou(l) {
			return "CI running"
		}
		return "CI · " + state
	case graph.StagePR:
		if l.State == model.LanePROpen {
			return "PR open" + dur
		}
		return "PR · " + state
	case graph.StagePushed:
		return "pushed · " + state
	case graph.StageClaimed:
		return "claimed · " + state
	}
	return state
}

// workingHead reports whether l is actively working or running CI, so its head
// shows quiet activity unlike idle, needs-you, failed or finished lines.
func workingHead(l *graph.Lane) bool {
	return !l.Queued && !finished(l) && !needsYou(l) && l.Attention != graph.AttentionFailed &&
		(l.State == model.LaneWorking || l.State == model.LaneCI)
}

// workSpinAngle is the clockwise spinner angle in radians at now, advancing
// one 90-degree step per second, or 0 under reduce_motion.
func workSpinAngle(now time.Time) float32 {
	if anim.Reduced() {
		return 0
	}
	step := now.Unix() % workSpinSteps
	if step < 0 {
		step += workSpinSteps
	}
	return float32(step) * (math.Pi / 2)
}

// workPulseAlpha is the quiet halo blend factor in [0.10, 0.28] at now,
// driven by the same 1 s tick as the spinner, or 0 under reduce_motion.
func workPulseAlpha(now time.Time) float32 {
	if anim.Reduced() {
		return 0
	}
	step := now.Unix() % workSpinSteps
	if step < 0 {
		step += workSpinSteps
	}
	wave := 0.5 - 0.5*math.Cos(2*math.Pi*float64(step)/workSpinSteps)
	return float32(0.10 + 0.18*wave)
}

// nextWorkTick is the next whole-second boundary after now, always in (0, workTick].
func nextWorkTick(now time.Time) time.Time {
	d := workTick - time.Duration(now.Nanosecond())
	if d <= 0 {
		d = workTick
	}
	return now.Add(d)
}

// trainGlyph is the icon in a lane's train.
func trainGlyph(l *graph.Lane) string {
	switch {
	case needsYou(l):
		return glyphAsk
	case l.Attention == graph.AttentionFailed:
		return glyphFailed
	case l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass:
		return glyphPR
	case l.Stage >= graph.StagePR:
		return glyphCI
	case l.State == model.LaneIdle:
		return glyphIdle
	}
	return glyphWorking
}

// trainPos is lb's eased train X while it glides between stages, else TrainX.
func (v *View) trainPos(d *graph.Diagram, lb graph.LaneBox) (float32, bool) {
	if x, ok := v.trainX[lb.Lane.ID]; ok {
		return x, true
	}
	return TrainX(d, lb)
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
	p.trainRot(at, c, glyph, 0)
}

// trainRot draws train with glyph rotated clockwise by rot radians.
func (p pen) trainRot(at graph.Point, c color.NRGBA, glyph string, rot float32) {
	p.ring(at, 9.5, 3, p.th.Bg, c)
	p.iconRot(at, 14, glyph, p.th.Bg, rot)
}

func (v *View) drawMap(gtx layout.Context, th *theme.Theme, f Frame) {
	d := &v.d
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	pc := colors(th)
	bottom := d.Height
	if v.drawnH > 0 {
		bottom = v.drawnH
	}
	// Station guides and names.
	for _, s := range d.Stations {
		p.line([]graph.Point{{X: s.X, Y: 44}, {X: s.X, Y: bottom - 20}}, 1, pc.guide, []float32{2, 5})
		p.textC(s.X, 16, th.UIFont, theme.Large, th.Muted, s.Name)
	}
	for _, r := range d.Rails {
		p.line([]graph.Point{{X: r.X, Y: r.Y0}, {X: r.X, Y: r.Y1}}, 8, th.StateMerged, nil)
		p.textC(r.Label.X, r.Label.Y-12, semi(th.UIFont), theme.Large, th.Fg, r.Base)
	}
	// Lines first, so rings, trains and labels sit on top of them.
	for _, rb := range d.Rings {
		v.drawTrunk(p, pc, rb)
	}
	trains := map[*graph.Lane]float32{}
	for _, lb := range d.Lanes {
		l := lb.Lane
		col := laneColorAt(th, l, v.clock)
		w := float32(7)
		if l.ID == v.Selected {
			w = 9
		}
		if l.Queued {
			p.line(lb.Path, 2.5, pc.future, []float32{5, 5})
			continue
		}
		reach := solidX(d, lb)
		if x, ok := v.trainPos(d, lb); ok {
			trains[l] = x
			reach = x
		}
		before, after := split(lb.Path, reach)
		if from, to, ok := pendingRun(d, lb); ok {
			if tx, ok := trains[l]; ok {
				to = max(tx, d.StageX(graph.StageCI))
			}
			solid, _ := split(before, from)
			p.line(solid, w, col, nil)
			p.hatch([]graph.Point{{X: from, Y: lb.Y}, {X: to, Y: lb.Y}}, pc.bg)
		} else {
			p.line(before, w, col, nil)
		}
		p.line(after, 2.5, pc.future, []float32{5, 5})
		for _, s := range d.Stations[1:] {
			if s.Stage == graph.StagePR && l.Ring != nil {
				continue
			}
			if finished(l) && l.Stage != graph.StageMerged && s.Stage == l.Stage {
				continue
			}
			if s.X < reach-14 && s.X < lb.Path[len(lb.Path)-1].X-30 {
				// A station the lane has passed: a notch in its line.
				p.disc(graph.Point{X: s.X, Y: lb.Y}, 2.2, pc.bg)
			}
		}
	}
	// Arrows go between the lines and the labels, as A+ layers them.
	msgNow := f.Now
	if gtx.Now.After(msgNow) {
		msgNow = gtx.Now
	}
	var edges []graph.Edge
	if v.Messages != graph.MessagesOff {
		edges = graph.Edges(f.Messages, v.Messages, msgNow, v.Selected)
		v.drawEdges(p, pc, f, msgNow, trains, edges)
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
	measure := func(s string) float32 {
		m := op.Record(gtx.Ops)
		w := p.text(graph.Point{}, semi(th.UIFont), theme.Small, th.Fg, s)
		m.Stop()
		return w
	}
	pt := v.at(v.pointer)
	var tip handoff
	var tipLane graph.LaneBox
	hasTip := false
	live := false
	spinAngle := workSpinAngle(gtx.Now)
	pulseAlpha := workPulseAlpha(gtx.Now)
	for _, rb := range d.Rings {
		if v.drawRing(p, pc, rb, pulseAlpha) {
			live = true
		}
	}
	for _, lb := range d.Lanes {
		l := lb.Lane
		col := laneColorAt(th, l, v.clock)
		start := lb.Path[0]
		if l.Queued {
			p.dashedRing(start, 5, 2.5, pc.quiet, pc.bg)
		} else {
			p.ring(start, 5, 3, col, pc.bg)
		}
		x, hasTrain := trains[l]
		head := laneHead(d, lb, x, hasTrain, v.clock)
		working := hasTrain && workingHead(l)
		if working {
			live = true
			if pulseAlpha > 0 {
				// Drawn before the lane label so label text stays crisp above the halo.
				p.disc(head.at, 13, theme.Mix(pc.bg, col, pulseAlpha))
			}
		}
		v.drawLabel(p, pc, f, lb)
		if h, ok := v.drawHandoffs(p, pc, f, lb, handoffs(d, lb, measure), pt, v.inside); ok && h.Compact {
			tip, tipLane, hasTip = h, lb, true
		}
		switch head.kind {
		case headNone:
			p.halo(graph.Point{X: lb.Wait.Min.X, Y: lb.Wait.Min.Y - 2}, th.UIFont, theme.Body, th.Muted, l.WaitText(), lb.Wait.Max.X-lb.Wait.Min.X)
		case headMerged:
			p.ring(head.at, 5, 3, th.StateMerged, pc.bg)
			p.textC(d.StageX(graph.StageCI), overLine(th, lb.Y), th.UIFont, theme.Body, ink(th, th.StateMerged), head.label)
		case headDone:
			p.disc(head.at, 11, pc.bg)
			p.ring(head.at, 8.5, 2.5, col, pc.bg)
			p.icon(head.at, 11, glyphDone, ink(th, col))
			p.above(nextLine(head.at.Y)).halo(graph.Point{X: head.at.X + 17, Y: head.at.Y - 9}, th.UIFont, theme.Body, ink(th, col), head.label, 1<<14)
		case headStalled, headTrain:
			if head.kind == headStalled {
				p.disc(head.at, 11, pc.bg)
				p.ring(head.at, 8.5, 2.5, col, pc.bg)
				p.icon(head.at, 12, glyphIdle, ink(th, col))
			} else if face := sidebar.FaceFor(nil, l.Agent, l.Face); face != nil && !needsYou(l) && l.Attention != graph.AttentionFailed {
				p.ring(head.at, 11.5, 2.5, col, pc.bg)
				p.face(graph.Point{X: head.at.X - 10, Y: head.at.Y - 10}, float32(sidebar.Face20), f.Faces, f.host(l.Workspace), *face, l.Driver.Provider, pc.bg, 1)
			} else {
				glyph := trainGlyph(l)
				rot := float32(0)
				if working && glyph == glyphWorking {
					rot = spinAngle
				}
				p.trainRot(head.at, col, glyph, rot)
			}
			// Under the line belongs to the hand-offs and the ring's "#PR", so
			// text that has no room beside the train goes above the line.
			if _, _, ok := pendingRun(d, lb); ok && head.at.X < d.StageX(graph.StageCI)-40 {
				// A stacked lane's train sits at its ring, clear of the hatch.
				p.halo(graph.Point{X: head.at.X + 17, Y: overLine(th, head.at.Y)}, th.UIFont, theme.Body, ink(th, col), head.label, 1<<14)
			} else if head.at.X < d.StageX(graph.StageCI)-40 {
				p.halo(graph.Point{X: head.at.X + 17, Y: head.at.Y - 9}, th.UIFont, theme.Body, ink(th, col), head.label, 1<<14)
			} else {
				p.textC(head.at.X, overLine(th, head.at.Y), th.UIFont, theme.Body, ink(th, col), head.label)
			}
		}
	}
	if v.Messages != graph.MessagesOff {
		v.drawNodes(p, pc, f, edges)
	}
	if hasTip {
		drawHandoffTip(p, v.mapRect.Sub(v.origin), tipLane, tip)
	}
	if live && !anim.Reduced() {
		gtx.Execute(op.InvalidateCmd{At: nextWorkTick(gtx.Now)})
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
		p.line(rb.Tail, 7, th.StateMerged, nil)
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
		p.line(before, 7, th.StateFailed, nil)
	case model.CheckPass:
		p.line(before, 7, th.StatePROpen, nil)
	default:
		p.line(before, 7, th.StateIdle, nil)
	}
	p.line(after, 2.5, pc.future, []float32{5, 5})
}

func ringMeta(th *theme.Theme, r *graph.Ring) (string, color.NRGBA, string) {
	switch r.CI {
	case model.CheckPending:
		return "CI running", th.StateWorking, glyphCI
	case model.CheckFail:
		return "CI failed", th.StateFailed, glyphFailed
	case model.CheckPass:
		return "checks green", th.StatePROpen, glyphPR
	}
	return "", th.Muted, ""
}

func (v *View) drawRing(p pen, pc palette, rb graph.RingBox, pulseAlpha float32) bool {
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
		return false
	case r.Group:
		p.ring(rb.At, 11, 3, th.Fg, pc.bg)
	default:
		p.ring(rb.At, 6, 2.5, theme.Mix(th.Bg, th.Fg, 0.6), pc.bg)
	}
	p.above(nextLine(rb.At.Y)).halo(graph.Point{X: rb.At.X + 7, Y: rb.Label.Min.Y}, th.UIFont, theme.Large, th.Fg, label, 1<<14)
	if r.Group && len(rb.Tail) > 1 && r.State != model.PRMerged {
		if txt, col, g := ringMeta(th, r); txt != "" {
			at := graph.Point{X: v.d.StageX(graph.StageCI), Y: rb.At.Y}
			live := r.CI == model.CheckPending
			if live && pulseAlpha > 0 {
				p.disc(at, 13, theme.Mix(pc.bg, col, pulseAlpha))
			}
			p.train(at, col, g)
			p.above(nextLine(at.Y)).textC(at.X, at.Y+15, th.UIFont, theme.Body, ink(th, col), txt)
			return live
		}
	}
	return false
}

// drawLabel draws a lane's mark (or its current stage's face), ticket and
// title as Layout fit them.
func (v *View) drawLabel(p pen, pc palette, f Frame, lb graph.LaneBox) {
	th := p.th
	l := lb.Lane
	lab := lb.Label
	alpha, tc, ic := float32(1), th.Fg, pc.text
	if l.Queued {
		alpha, tc, ic = 0.5, pc.quiet, pc.quiet
	}
	at := lab.Box.Min
	// Mask what runs under the label, arrows and station guides, as A+
	// strokes its text with the background.
	mask := image.Rectangle{Min: p.pt(graph.Point{X: at.X - 3, Y: at.Y - 4}).Round(), Max: p.pt(graph.Point{X: lab.Box.Max.X + 3, Y: lab.Box.Max.Y + 1}).Round()}
	paint.FillShape(p.gtx.Ops, pc.bg, clip.UniformRRect(mask, int(p.dp(3))).Op(p.gtx.Ops))
	if face := sidebar.FaceFor(nil, l.Agent, l.Face); face != nil {
		prov := l.Driver.Provider
		if l.StageIndex >= 0 && l.StageIndex < len(l.Stages) {
			prov = cmp.Or(l.Stages[l.StageIndex].Provider, prov)
		}
		p.face(graph.Point{X: at.X, Y: at.Y - 4}, float32(sidebar.Face20), f.Faces, f.host(l.Workspace), *face, prov, pc.bg, alpha)
	} else {
		p.mark(graph.Point{X: at.X, Y: at.Y + 1}, 16, l.Driver.Provider, alpha)
	}
	x := at.X + graph.LaneIconW(l)
	y := at.Y - 1
	if lab.Ticket != "" {
		x += p.textW(graph.Point{X: x, Y: y}, mono(th), theme.Large, tc, lab.Ticket, lab.Box.Max.X-x) + 8
	}
	if lab.Title != "" {
		p.textW(graph.Point{X: x, Y: y}, th.UIFont, theme.Large, ic, lab.Title, lab.Box.Max.X-x)
	}
}

// Hand-off geometry under a lane's line, in dp.
const (
	hoFace = 14 // the small face
	hoGap  = 4  // face to text, and the least space between two hand-offs
	hoDrop = 14 // the line's y to the row's top, clear of a train's ring (11)
	hoChk  = 11 // a finished stage's check, its gap included
)

// handoff is where one stage of a lane began, drawn under its line: a
// small face and "Reviewer · Opus".
type handoff struct {
	Stage   int     // index in Lane.Stages; -1 on a lane without stages
	X       float32 // the face's left edge
	Text    string  // "Reviewer · Opus"
	More    string  // after the current stage: "+qa", or "+2" for more
	Done    bool    // a finished stage: dimmed, with a check
	Compact bool    // too close to a neighbour: the face alone, hover names it
	W       float32 // the width drawn, face and More included
}

// Name is the hand-off as hover reads it: "Engineer · Neon, done".
func (h handoff) Name() string {
	state := "now"
	if h.Done {
		state = "done"
	}
	if h.Text == "" {
		return state
	}
	return h.Text + ", " + state
}

// shortModel is a model's short name, "Neon" for gemini-4-neon, or
// preset when the id has none.
func shortModel(id, preset string) string {
	return cmp.Or(chatin.ShortModel(id), preset)
}

// respawned is cur after a respawn from prev: "Sol → Opus".
func respawned(prev, cur string) string {
	if prev == "" {
		return cur
	}
	return prev + " → " + cur
}

// handoffText is "Role · model" for stage i of l, or for l itself when i
// is -1. The current stage reads the lane's driver. A lane without stages
// reads "Sol → Opus" after a respawn; on a staged lane the previous
// driver is the last stage's, which has its own hand-off.
func handoffText(l *graph.Lane, i int) string {
	agent, face, model := l.Agent, l.Face, ""
	if i >= 0 {
		st := l.Stages[i]
		agent, face, model = st.Agent, st.Face, shortModel(st.Model, st.Driver)
	}
	if i < 0 || i == l.StageIndex {
		model = cmp.Or(shortModel(l.Driver.Model, l.Driver.Preset), model)
	}
	if len(l.Stages) == 0 {
		model = respawned(shortModel(l.Driver.PrevModel, l.Driver.PrevPreset), model)
	}
	// The title's first word: "QA", "Frontend" for "Frontend engineer".
	role := ""
	if face != nil {
		if w := strings.Fields(face.Title); len(w) > 0 {
			role = w[0]
		}
	}
	if r, n := utf8.DecodeRuneInString(agent); role == "" && n > 0 {
		role = string(unicode.ToUpper(r)) + agent[n:]
	}
	switch {
	case role == "":
		return model
	case model == "":
		return role
	}
	return role + " · " + model
}

// handoffs places lb's hand-offs under its line: each stage begun so far
// at the station where it began, the first at Claimed. A finished lane's
// are all done. Faces never
// overlap; two whose labels would touch, or a label that would run into
// the pull request ring or the rail, keep only their faces. measure gives
// a text's width at the label size. A queued lane has none.
func handoffs(d *graph.Diagram, lb graph.LaneBox, measure func(string) float32) []handoff {
	l := lb.Lane
	if l.Queued {
		return nil
	}
	type start struct {
		i  int
		at graph.Stage
	}
	starts := []start{{-1, graph.StageClaimed}}
	if len(l.Stages) > 0 {
		starts = starts[:0]
		for i := range min(l.StageIndex+1, len(l.Stages)) {
			at := l.Stages[i].At
			if i == 0 {
				at = graph.StageClaimed
			} else {
				at = max(at, graph.StageWorking)
			}
			starts = append(starts, start{i, at})
		}
	}
	// A hand-off at PR or later starts past the ring's "#PR" label.
	pastRing := float32(0)
	for _, rb := range d.Rings {
		if l.Ring != nil && rb.Ring == l.Ring {
			pastRing = rb.Label.Max.X + 6
		}
	}
	end := finished(l)
	freeAt := func(x float32) float32 {
		return d.FreeRight(graph.Rect{Min: graph.Point{X: x, Y: lb.Y + hoDrop}, Max: graph.Point{X: d.Width, Y: lb.Y + hoDrop + hoFace}})
	}
	out := make([]handoff, len(starts))
	for k, s := range starts {
		h := handoff{Stage: s.i, Text: handoffText(l, s.i), X: d.StageX(s.at) - 6, Done: end}
		if s.i >= 0 {
			h.Done = end || s.i < l.StageIndex
			if !h.Done {
				switch rest := len(l.Stages) - 1 - s.i; {
				case rest == 1 && l.Stages[s.i+1].Agent != "":
					h.More = "+" + l.Stages[s.i+1].Agent
				case rest == 1:
					h.More = "+1"
				case rest > 1:
					h.More = "+" + strconv.Itoa(rest)
				}
			}
		}
		if s.at >= graph.StagePR {
			h.X = max(h.X, pastRing)
		}
		if k > 0 {
			h.X = max(h.X, out[k-1].X+hoFace+hoGap)
		}
		h.W = hoFace + hoGap + measure(h.Text)
		if h.Done {
			h.W += hoChk
		}
		if h.More != "" {
			h.W += hoGap + measure(h.More)
		}
		out[k] = h
	}
	for k := range out {
		if out[k].X+out[k].W > freeAt(out[k].X) {
			out[k].Compact = true
		}
		if k+1 < len(out) && out[k+1].X-out[k].X < out[k].W+2*hoGap {
			out[k].Compact, out[k+1].Compact = true, true
		}
	}
	for k := range out {
		h := &out[k]
		if !h.Compact {
			continue
		}
		// Hover names a compact face; a "+qa" stays while it has room.
		h.W = hoFace
		if h.More != "" {
			if w := hoFace + 2*hoGap + measure(h.More); h.X+w <= freeAt(h.X) {
				h.W = w
			} else {
				h.More = ""
			}
		}
	}
	return out
}

// drawHandoffs draws lb's hand-offs under its line, and returns the one
// whose face the pointer at pt is over, if any, for its hover name.
func (v *View) drawHandoffs(p pen, pc palette, f Frame, lb graph.LaneBox, hs []handoff, pt graph.Point, over bool) (handoff, bool) {
	th := p.th
	l := lb.Lane
	y := lb.Y + hoDrop
	lp := p.above(nextLine(lb.Y))
	for _, h := range hs {
		alpha, col, ft := float32(1), th.Fg, semi(th.UIFont)
		if h.Done {
			alpha, col, ft = 0.55, th.Muted, th.UIFont
		}
		x := h.X
		face := sidebar.FaceFor(nil, l.Agent, l.Face)
		prov := l.Driver.Provider
		if h.Stage >= 0 {
			st := l.Stages[h.Stage]
			face = sidebar.FaceFor(nil, st.Agent, st.Face)
			if h.Done {
				prov = st.Provider
			} else {
				prov = cmp.Or(st.Provider, prov)
			}
		}
		p.disc(graph.Point{X: x + hoFace/2, Y: y + hoFace/2}, hoFace/2+1.5, pc.bg)
		if face != nil {
			p.face(graph.Point{X: x, Y: y}, hoFace, f.Faces, f.host(l.Workspace), *face, prov, pc.bg, alpha)
		} else {
			p.mark(graph.Point{X: x, Y: y}, hoFace, prov, alpha)
		}
		x += hoFace + hoGap
		switch {
		case !h.Compact:
			x += lp.halo(graph.Point{X: x, Y: y - 1}, ft, theme.Small, col, h.Text, 1<<14)
			if h.Done {
				p.icon(graph.Point{X: x + 2 + 4.5, Y: y + hoFace/2}, 9, glyphDone, th.Muted)
				x += hoChk
			}
		case h.Done:
			// No room beside the face: the check sits on its corner.
			c := graph.Point{X: h.X + hoFace - 1, Y: y + hoFace - 1}
			p.disc(c, 4.5, pc.bg)
			p.icon(c, 7, glyphDone, th.Muted)
		}
		if h.More != "" {
			lp.halo(graph.Point{X: x + hoGap, Y: y - 1}, th.UIFont, theme.Small, th.Muted, h.More, 1<<14)
		}
	}
	if !over {
		return handoff{}, false
	}
	return handoffAt(hs, y, pt)
}

// handoffAt is the hand-off in a row at y whose face covers pt.
func handoffAt(hs []handoff, y float32, pt graph.Point) (handoff, bool) {
	for _, h := range slices.Backward(hs) {
		if pt.X >= h.X && pt.X < h.X+hoFace && pt.Y >= y && pt.Y < y+hoFace {
			return h, true
		}
	}
	return handoff{}, false
}

// drawHandoffTip names a hand-off whose label was dropped, under its face,
// kept inside bounds, the map in p's px.
func drawHandoffTip(p pen, bounds image.Rectangle, lb graph.LaneBox, h handoff) {
	th := p.th
	m := op.Record(p.gtx.Ops)
	w := p.text(graph.Point{X: 8, Y: 3}, semi(th.UIFont), theme.Small, th.Fg, h.Name())
	call := m.Stop()
	y := lb.Y + hoDrop
	face := image.Rectangle{Min: p.pt(graph.Point{X: h.X - 6, Y: y}).Round(), Max: p.pt(graph.Point{X: h.X + hoFace, Y: y + hoFace}).Round()}
	size := image.Pt(int(p.dp(w+16)), int(p.dp(6+float32(th.Sp(theme.Small))*1.3)))
	at := kit.Place(face, size, bounds, kit.BelowStart, int(p.dp(4)), int(p.dp(4)))
	r := image.Rectangle{Min: at, Max: at.Add(size)}
	m = op.Record(p.gtx.Ops)
	kit.Surface(p.gtx, r, int(p.dp(float32(theme.RadiusPopover))), kit.Raised, theme.Mix(th.Border, th.Fg, 0.08), th.SurfaceElevated)
	o := op.Offset(r.Min).Push(p.gtx.Ops)
	call.Add(p.gtx.Ops)
	o.Pop()
	op.Defer(p.gtx.Ops, m.Stop())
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
	return respawned(short(l.Driver.PrevModel, l.Driver.PrevEffort, l.Driver.PrevPreset), short(l.Driver.Model, l.Driver.Effort, l.Driver.Preset))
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

// edgeLabel names what a message arrow carried in one short phrase.
func edgeLabel(e graph.Edge) string {
	var word string
	switch {
	case e.All:
		word = "to all"
	case e.Kind == "answer" || e.Kind == "you" || e.Kind == "form":
		word = "reply"
	case e.Kind == "ask":
		word = "asks"
	case e.Kind == "ci":
		word = "CI"
	case e.Kind == "nudge":
		word = "nudge"
	case e.Kind == "escalation" || e.Kind == "respawn":
		word = "respawn"
	case e.Kind == "brief":
		word = "brief"
	default:
		word = "sent"
	}
	if e.Count > 1 {
		return word + " ×" + strconv.Itoa(e.Count)
	}
	return word
}

func (v *View) drawEdges(p pen, pc palette, f Frame, now time.Time, trains map[*graph.Lane]float32, edges []graph.Edge) {
	th := p.th
	// An arrow meets a lane at its train (or eased position), and a node at its right edge.
	at := map[string]graph.Point{}
	for _, n := range v.d.Nodes {
		at[n.ID] = graph.Point{X: n.Box.Max.X, Y: n.At.Y}
	}
	for _, lb := range v.d.Lanes {
		if x, ok := trains[lb.Lane]; ok {
			at[lb.Lane.ID] = pathPoint(lb.Path, x)
		} else {
			end := lb.Path[len(lb.Path)-1]
			switch lb.Lane.Stage {
			case graph.StageMerged:
				at[lb.Lane.ID] = end
			case graph.StageQueued:
				at[lb.Lane.ID] = graph.Point{X: lb.Path[0].X, Y: lb.Y}
			default:
				at[lb.Lane.ID] = pathPoint(lb.Path, min(v.d.StageX(lb.Lane.Stage), end.X))
			}
		}
	}
	anchor := func(id string) (graph.Point, bool) {
		if q, ok := at[id]; ok {
			return q, true
		}
		return v.d.Anchor(id)
	}
	type drawnEdge struct {
		e     graph.Edge
		pts   []graph.Point
		col   color.NRGBA
		touch bool
		fresh bool
	}
	var drawn []drawnEdge
	for _, e := range edges {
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
		if !isNode(e.From) && !v.isOrchNode(f.Graph, e.From) {
			a = cut(c, a, 14)
		}
		if !isNode(e.To) && !v.isOrchNode(f.Graph, e.To) {
			b = cut(c, b, 15)
		}
		rawCol := edgeColor(th, e, now)
		touch := v.Selected != "" && (e.From == v.Selected || e.To == v.Selected)
		fresh := !e.Dim && now.Sub(e.Last) < 10*time.Minute
		col := rawCol
		if !touch && v.Selected != "" {
			col.A = uint8(float32(col.A) * 0.55)
		} else if !touch && !fresh {
			col.A = uint8(float32(col.A) * 0.65)
		}
		pts := make([]graph.Point, 0, 33)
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
		drawn = append(drawn, drawnEdge{e: e, pts: pts, col: rawCol, touch: touch, fresh: fresh})
	}
	// Label arrows without colliding with headers, lane labels, pills or other arrow labels.
	slices.SortStableFunc(drawn, func(a, b drawnEdge) int {
		rank := func(d drawnEdge) int {
			switch {
			case d.touch:
				return 0
			case d.fresh:
				return 1
			default:
				return 2
			}
		}
		return rank(a) - rank(b)
	})
	var used []graph.Rect
	for _, h := range v.d.Headers {
		used = append(used, graph.Rect{Min: graph.Point{X: h.Box.Min.X - 4, Y: h.Box.Min.Y - 2}, Max: graph.Point{X: h.Box.Max.X + 4, Y: h.Box.Max.Y + 2}})
	}
	for _, lb := range v.d.Lanes {
		used = append(used, graph.Rect{Min: graph.Point{X: lb.Label.Box.Min.X - 4, Y: lb.Label.Box.Min.Y - 2}, Max: graph.Point{X: lb.Label.Box.Max.X + 4, Y: lb.Label.Box.Max.Y + 2}})
		// Keep arrow labels off every lane line, train, meta text and queued wait text.
		x0, x1 := lb.Path[0].X-10, lb.Path[len(lb.Path)-1].X+10
		if tx, ok := trains[lb.Lane]; ok {
			x1 = max(x1, tx+110)
		}
		used = append(used, graph.Rect{Min: graph.Point{X: x0, Y: lb.Y - 12}, Max: graph.Point{X: x1, Y: lb.Y + 12}})
		if lb.Lane.Queued {
			used = append(used, graph.Rect{Min: graph.Point{X: lb.Wait.Min.X - 4, Y: lb.Wait.Min.Y - 2}, Max: graph.Point{X: lb.Wait.Max.X + 4, Y: lb.Wait.Max.Y + 2}})
		}
		if tx, ok := trains[lb.Lane]; ok && tx >= v.d.StageX(graph.StageCI)-40 {
			used = append(used, graph.Rect{Min: graph.Point{X: tx - 50, Y: lb.Y + 10}, Max: graph.Point{X: tx + 50, Y: lb.Y + 30}})
		}
	}
	for _, rb := range v.d.Rings {
		used = append(used, rb.Hit, rb.Label)
	}
	for _, n := range v.d.Nodes {
		used = append(used, n.Box)
	}
	overlapsAny := func(r graph.Rect) bool {
		for _, u := range used {
			if r.Overlaps(u) {
				return true
			}
		}
		return false
	}
	claimedX := v.d.StageX(graph.StageClaimed)
	for _, d := range drawn {
		if !d.touch && !d.fresh && d.e.Count <= 1 {
			continue
		}
		lab := edgeLabel(d.e)
		tc := th.Muted
		if d.fresh {
			tc = ink(th, d.col)
		}
		m := op.Record(p.gtx.Ops)
		w := p.text(graph.Point{}, th.UIFont, theme.Small, tc, lab)
		m.Stop()
		// Prefer open points in the corridor between the pills and Claimed,
		// then points near the middle of the curve clear of every line and label.
		var cands []int
		for _, idx := range []int{6, 8, 10, 4, 12, 26, 24, 22, 28, 20} {
			q := d.pts[idx]
			if q.X > 156 && q.X < claimedX-4 {
				cands = append(cands, idx)
			}
		}
		cands = append(cands, 16, 14, 18, 12, 20, 10, 22, 8, 24, 6, 26)
		placed := false
		for _, idx := range cands {
			q := d.pts[idx]
			if q.Y < 42 {
				continue
			}
			for _, dy := range []float32{0, 12, -12} {
				py := q.Y + dy
				if py < 42 {
					continue
				}
				box := graph.Rect{Min: graph.Point{X: q.X - w/2 - 4, Y: py - 9}, Max: graph.Point{X: q.X + w/2 + 4, Y: py + 9}}
				if !overlapsAny(box) {
					p.halo(graph.Point{X: q.X - w/2, Y: py - 8}, th.UIFont, theme.Small, tc, lab, 1<<14)
					used = append(used, box)
					placed = true
					break
				}
			}
			if placed {
				break
			}
		}
	}
}

func (v *View) isOrchNode(g graph.Graph, id string) bool {
	for _, o := range g.Orchestrators {
		if o.ID == id {
			return true
		}
	}
	return false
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

func (v *View) drawNodes(p pen, pc palette, f Frame, edges []graph.Edge) {
	th := p.th
	hdrX := float32(84)
	if len(v.d.Nodes) > 0 {
		hdrX = v.d.Nodes[0].At.X
	}
	p.textC(hdrX, 16, th.UIFont, theme.Large, th.Muted, "Messages")
	asks := false
	for _, l := range f.Graph.Lanes() {
		asks = asks || needsYou(l)
	}
	active := map[string]bool{}
	for _, e := range edges {
		active[e.From] = true
		active[e.To] = true
	}
	if asks {
		active[graph.NodeYou] = true
	}
	prov := map[string]model.Provider{}
	orchFace := map[string]*model.AgentFace{}
	for _, o := range f.Graph.Orchestrators {
		prov[o.ID] = o.Provider
		if of := sidebar.FaceFor(nil, o.Agent, o.Face); of != nil {
			orchFace[o.ID] = of
		}
	}
	bracketCol := theme.Mix(th.Bg, th.Fg, 0.24)
	nodeAt := map[string]graph.Node{}
	for _, n := range v.d.Nodes {
		nodeAt[n.ID] = n
	}
	// Bracket each orchestrator's contiguous row runs on the right edge of its pill.
	for _, o := range f.Graph.Orchestrators {
		runs := v.ownerSpan[o.ID]
		if len(runs) == 0 {
			continue
		}
		const spineX, tipX = float32(166), float32(174)
		n, vis := nodeAt[o.ID]
		best := 0
		if vis && len(runs) > 1 {
			bestDist := float32(math.MaxFloat32)
			for i, sp := range runs {
				mid := (sp[0] + sp[1]) / 2
				if d := float32(math.Abs(float64(mid - n.At.Y))); d < bestDist {
					bestDist, best = d, i
				}
			}
		}
		for i, sp := range runs {
			if sp[1]-sp[0] < 1 {
				fromX := spineX
				if vis && i == best && math.Abs(float64(n.At.Y-sp[0])) <= 12 {
					fromX = n.Box.Max.X
				}
				p.line([]graph.Point{{X: fromX, Y: sp[0]}, {X: tipX, Y: sp[0]}}, 1.5, bracketCol, nil)
				continue
			}
			y0, y1 := sp[0]-8, sp[1]+8
			if vis && i == best && n.At.Y >= y0 && n.At.Y <= y1 {
				p.line([]graph.Point{{X: n.Box.Max.X, Y: n.At.Y}, {X: spineX, Y: n.At.Y}}, 1.5, bracketCol, nil)
			}
			p.line([]graph.Point{{X: tipX, Y: y0}, {X: spineX, Y: y0}, {X: spineX, Y: y1}, {X: tipX, Y: y1}}, 1.5, bracketCol, nil)
		}
	}
	if len(f.Graph.Orchestrators) > 0 {
		if you, ok := nodeAt[graph.NodeYou]; ok {
			sepY := you.Box.Min.Y - 12
			p.line([]graph.Point{{X: you.Box.Min.X, Y: sepY}, {X: you.Box.Max.X, Y: sepY}}, 1, theme.Mix(th.Bg, th.Fg, 0.14), nil)
		}
	}
	for _, n := range v.d.Nodes {
		quiet := len(edges) > 0 && !active[n.ID]
		r := image.Rectangle{Min: p.pt(n.Box.Min).Round(), Max: p.pt(n.Box.Max).Round()}
		rad := int(p.dp(10))
		edge := theme.Mix(th.Bg, th.Fg, 0.24)
		fill := th.Surface
		titleCol := th.Fg
		roleCol := th.Muted
		iconCol := theme.Mix(th.Bg, th.Fg, 0.78)
		markAlpha := float32(1)
		if quiet {
			edge = theme.Mix(th.Bg, th.Fg, 0.12)
			fill = theme.Mix(th.Bg, th.Surface, 0.6)
			titleCol = th.Muted
			roleCol = th.TextQuiet
			iconCol = th.TextQuiet
			markAlpha = 0.55
		}
		if n.ID == graph.NodeYou && asks {
			edge = th.Yellow
			roleCol = ink(th, th.Yellow)
			iconCol = th.Yellow
		}
		paint.FillShape(p.gtx.Ops, edge, clip.UniformRRect(r, rad).Op(p.gtx.Ops))
		paint.FillShape(p.gtx.Ops, fill, clip.UniformRRect(r.Inset(max(1, int(p.dp(1.5)))), max(1, rad-1)).Op(p.gtx.Ops))

		var title, role string
		switch n.ID {
		case graph.NodeYou:
			title, role = "You", "your answers"
			if asks {
				role = "waiting on you"
			}
		case graph.NodePitwall:
			title, role = "Pitwall", "automation"
		default:
			title, role = n.Name, "orchestrator"
			if strings.EqualFold(n.Name, "orchestrator") {
				role = "lead tab"
			}
		}

		ix := n.Box.Min.X + 16
		switch {
		case n.ID == graph.NodeYou:
			p.icon(graph.Point{X: ix, Y: n.At.Y}, 15, glyphUser, iconCol)
		case n.ID == graph.NodePitwall:
			p.icon(graph.Point{X: ix, Y: n.At.Y}, 15, glyphAuto, iconCol)
		case orchFace[n.ID] != nil:
			p.face(graph.Point{X: ix - 10, Y: n.At.Y - 10}, float32(sidebar.Face20), f.Faces, f.host(n.ID), *orchFace[n.ID], prov[n.ID], fill, markAlpha)
		case prov[n.ID] != "":
			p.mark(graph.Point{X: ix - 8, Y: n.At.Y - 8}, 16, prov[n.ID], markAlpha)
		default:
			o := op.Offset(p.pt(graph.Point{X: ix - 7, Y: n.At.Y - 7}).Round()).Push(p.gtx.Ops)
			sidebar.Icon(p.gtx, "terminal", int(p.dp(14)), iconCol)
			o.Pop()
		}
		tx := n.Box.Min.X + 32
		tw := n.Box.Max.X - tx - 10
		p.textW(graph.Point{X: tx, Y: n.At.Y - 16}, semi(th.UIFont), theme.Body, titleCol, title, tw)
		p.textW(graph.Point{X: tx, Y: n.At.Y + 1}, th.UIFont, theme.Small, roleCol, role, tw)
	}
}

// drawCompanyRow renders the named-agent Company bar directly under the top
// bar, showing who is on now (full contrast) and who ran today (dimmed when
// currently idle).
func (v *View) drawCompanyRow(gtx layout.Context, th *theme.Theme, f Frame, r image.Rectangle) {
	if r.Empty() || len(f.Company) == 0 {
		return
	}
	bg := theme.Mix(th.Bg, th.Sidebar, 0.65)
	paint.FillShape(gtx.Ops, bg, clip.Rect(r).Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(r.Min.X, r.Max.Y-max(1, gtx.Dp(1)), r.Max.X, r.Max.Y)).Op())
	defer clip.Rect(r).Push(gtx.Ops).Pop()
	defer op.Offset(r.Min).Push(gtx.Ops).Pop()

	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	h := float32(r.Dy()) / p.px
	maxW := float32(r.Dx())/p.px - 16
	x := float32(16)

	// "Company" title on the left.
	lblY := (h - float32(th.Sp(theme.Small))*1.35) / 2
	x += p.text(graph.Point{X: x, Y: lblY}, semi(th.UIFont), theme.Small, th.Fg, "Company") + 16

	faceSz := float32(sidebar.Face20)
	faceY := (h - faceSz) / 2
	line1H := float32(th.Sp(theme.Small)) * 1.2
	line2H := float32(th.Sp(theme.Caption)) * 1.2
	textTop := (h - (line1H + line2H + 1)) / 2

	for i, m := range f.Company {
		title := cmp.Or(m.Face.Title, m.Face.Name)
		sub := fmt.Sprintf("%d today", m.Today)
		if m.On > 0 {
			sub = fmt.Sprintf("%d on, %d today", m.On, m.Today)
		}
		// Measure entry width to avoid half-clipped entries at narrow widths.
		rec := op.Record(gtx.Ops)
		tw1 := p.text(graph.Point{}, semi(th.UIFont), theme.Small, th.Fg, title)
		tw2 := p.text(graph.Point{}, th.UIFont, theme.Caption, th.Muted, sub)
		rec.Stop()
		entryW := faceSz + 7 + max(tw1, tw2)
		rem := len(f.Company) - i
		reserve := float32(0)
		if rem > 1 {
			reserve = 32 // room for "+N" if later entries overflow
		}
		if x+entryW+reserve > maxW && i > 0 {
			p.text(graph.Point{X: x, Y: lblY}, th.UIFont, theme.Small, th.Muted, fmt.Sprintf("+%d", rem))
			break
		}

		alpha := float32(1)
		titleCol := th.Fg
		subCol := th.Muted
		if m.On == 0 {
			alpha = 0.55
			titleCol = theme.Mix(bg, th.Fg, 0.55)
			subCol = theme.Mix(bg, th.Muted, 0.55)
		}
		p.face(graph.Point{X: x, Y: faceY}, faceSz, f.Faces, "", m.Face, "", bg, alpha)
		tx := x + faceSz + 7
		p.text(graph.Point{X: tx, Y: textTop}, semi(th.UIFont), theme.Small, titleCol, title)
		p.text(graph.Point{X: tx, Y: textTop + line1H + 1}, th.UIFont, theme.Caption, subCol, sub)
		x += entryW + 18
	}
}

// chip is a top bar count: a colored dot, the number and its word.
type chip struct {
	n    int
	word string
	col  color.NRGBA
}

// chips counts the graph's lanes the way the top bar shows them.
func chips(th *theme.Theme, g graph.Graph, delta time.Duration) []chip {
	out := []chip{
		{word: "needs you", col: th.StateNeedsYou},
		{word: "failed", col: th.StateFailed},
		{word: "stalled", col: th.StateStalled},
		{word: "working", col: th.StateWorking},
		{word: "PR open", col: th.StatePROpen},
		{word: "pushed", col: th.StateDone},
		{word: "done", col: th.StateDone},
		{word: "idle", col: th.StateIdle},
		{word: "merged", col: th.StateMerged},
		{word: "queued", col: th.TextQuiet},
	}
	for _, l := range g.Lanes() {
		i := 3
		switch {
		case l.Queued:
			i = 9
		case needsYou(l):
			i = 0
		case l.Attention == graph.AttentionFailed:
			i = 1
		case stalled(l, delta):
			i = 2
		case l.Stage == graph.StageMerged:
			i = 8
		case l.Stage >= graph.StagePR:
			i = 4
		case l.State == model.LaneIdle:
			i = 7
		case l.State == model.LaneDone && l.Stage == graph.StagePushed:
			i = 5
		case l.State == model.LaneDone:
			i = 6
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
	if room := min(float32(196), ddX-110-x); room >= 80 {
		tr := image.Rectangle{Min: p.pt(graph.Point{X: x, Y: mid - 14}).Round(), Max: p.pt(graph.Point{X: x + room, Y: mid + 14}).Round()}
		v.drawScope(gtx, th, f, tr)
		x += room + 12
	}
	for _, c := range chips(th, f.Graph, v.clock) {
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
		if c.word == "stalled" {
			p.ring(graph.Point{X: x + 12, Y: mid}, 3, 1.5, c.col, th.Surface)
		} else {
			p.disc(graph.Point{X: x + 12, Y: mid}, 3, c.col)
		}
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

func scopeChoice(scope string, fallbackAll bool, choices []graph.Orchestrator) (int, string) {
	label := "All orchestrators"
	if scope == "" && fallbackAll {
		label = "All (no workers here)"
	}
	for i, o := range choices {
		if o.ID == scope {
			return i + 1, o.Name
		}
	}
	return 0, label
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
	sel, label := scopeChoice(v.Scope, v.FallbackAll, choices)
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
	if picked >= 0 {
		if picked != sel {
			v.Scope, v.Selected, v.scroll, v.panX = "", "", 0, 0
			v.motion.reset()
			if picked > 0 {
				v.Scope = choices[picked-1].ID
			}
		}
		v.FallbackAll = false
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

type legendKind uint8

const (
	legendSwatch    legendKind = iota // rounded state bar
	legendHatch                       // striped CI bar
	legendCheckRing                   // green circle-check ring (done / pushed)
	legendLine                        // thick rounded line
	legendDash                        // dashed line
	legendRing                        // PR ring (white stack or grey single)
)

type legendItem struct {
	label string
	kind  legendKind
	col   color.NRGBA
	ringR float32
}

// legendStates lists each state actually drawn on g in design order so no color
// is left unexplained in the map legend.
func legendStates(th *theme.Theme, g graph.Graph) []legendItem {
	return legendStatesAt(th, g, 0)
}

func legendStatesAt(th *theme.Theme, g graph.Graph, delta time.Duration) []legendItem {
	var hasWorking, hasCI, hasPROpen, hasNeeds, hasFailed, hasPushed, hasDone, hasIdle, hasStalled, hasMerged, hasQueued bool
	for _, r := range g.Repos {
		for _, gr := range r.Groups {
			if rg := gr.Ring; rg != nil && rg.Group && !rg.Planned() {
				switch {
				case rg.State == model.PRMerged:
					hasMerged = true
				case rg.CI == model.CheckPending:
					hasCI = true
				case rg.CI == model.CheckFail:
					hasFailed = true
				case rg.CI == model.CheckPass:
					hasPROpen = true
				}
			}
			for _, l := range gr.Lanes {
				switch {
				case l.Queued:
					hasQueued = true
				case needsYou(l):
					hasNeeds = true
				case l.Attention == graph.AttentionFailed:
					hasFailed = true
				case l.Stage == graph.StageMerged:
					hasMerged = true
				case l.HasCIHatch() || (l.Stage == graph.StageCI && l.State == model.LaneCI):
					hasCI = true
				case l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass, l.State == model.LanePROpen:
					hasPROpen = true
				case l.State == model.LaneDone && l.Stage >= graph.StagePushed:
					hasPushed = true
				case l.State == model.LaneDone:
					hasDone = true
				case stalled(l, delta):
					hasStalled = true
				case l.State == model.LaneIdle:
					hasIdle = true
				default:
					hasWorking = true
				}
			}
		}
	}
	var out []legendItem
	add := func(ok bool, it legendItem) {
		if ok {
			out = append(out, it)
		}
	}
	add(hasWorking, legendItem{label: "Working", kind: legendSwatch, col: th.StateWorking})
	add(hasCI, legendItem{label: "CI", kind: legendHatch, col: th.StateWorking})
	add(hasPROpen, legendItem{label: "PR open", kind: legendSwatch, col: th.StatePROpen})
	add(hasNeeds, legendItem{label: "Needs you", kind: legendSwatch, col: th.StateNeedsYou})
	add(hasFailed, legendItem{label: "Failed", kind: legendSwatch, col: th.StateFailed})
	add(hasPushed, legendItem{label: "Pushed", kind: legendCheckRing, col: th.StateDone})
	add(hasDone, legendItem{label: "Done", kind: legendCheckRing, col: th.StateDone})
	add(hasIdle, legendItem{label: "Idle", kind: legendSwatch, col: th.StateIdle})
	add(hasStalled, legendItem{label: "Stalled", kind: legendRing, col: th.StateStalled, ringR: 4.5})
	add(hasMerged, legendItem{label: "Merged", kind: legendSwatch, col: th.StateMerged})
	add(hasQueued, legendItem{label: "Queued", kind: legendDash, col: th.TextQuiet})
	return out
}

// legendSymbols are the fixed map structure symbols from the Fleet design.
func legendSymbols(th *theme.Theme, g graph.Graph) []legendItem {
	pc := colors(th)
	base := "main"
	if len(g.Repos) == 1 && g.Repos[0].Base != "" && g.Repos[0].Base != graph.UnknownBase {
		base = g.Repos[0].Base
	}
	return []legendItem{
		{label: "Travelled, in its state", kind: legendLine, col: th.StateWorking},
		{label: "To go", kind: legendDash, col: pc.future},
		{label: "Stack PR", kind: legendRing, col: th.Fg, ringR: 4.5},
		{label: "Single PR", kind: legendRing, col: theme.Mix(th.Bg, th.Fg, 0.6), ringR: 3.5},
		{label: base, kind: legendLine, col: th.StateMerged},
	}
}

func legendSwatchW(kind legendKind) float32 {
	switch kind {
	case legendSwatch, legendHatch:
		return 14
	case legendCheckRing:
		return 12
	case legendRing:
		return 14
	default:
		return 20
	}
}

type legendRow struct {
	items []legendItem
	sepAt int // index in items before which a vertical divider draws, or -1
}

// legendRows packs state and symbol items onto one row when they fit in w dp,
// or states on row 1 and symbols on row 2 (wrapping within each if needed).
func (v *View) legendRows(gtx layout.Context, th *theme.Theme, g graph.Graph, w float32) []legendRow {
	states := legendStatesAt(th, g, v.clock)
	symbols := legendSymbols(th, g)
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	measure := func(it legendItem) float32 {
		var ops op.Ops
		gp := p
		gp.gtx.Ops = &ops
		tw := gp.text(graph.Point{}, th.UIFont, theme.Small, th.Muted, it.label)
		return legendSwatchW(it.kind) + 6 + tw
	}
	const gap, sepW = float32(14), float32(24)
	rowW := func(its []legendItem) float32 {
		var tot float32
		for i, it := range its {
			if i > 0 {
				tot += gap
			}
			tot += measure(it)
		}
		return tot
	}
	avail := max(float32(120), w-28)
	if len(states) == 0 {
		return wrapLegend(symbols, avail, gap, measure)
	}
	if rowW(states)+sepW+rowW(symbols) <= avail {
		all := make([]legendItem, 0, len(states)+len(symbols))
		all = append(all, states...)
		all = append(all, symbols...)
		return []legendRow{{items: all, sepAt: len(states)}}
	}
	rows := wrapLegend(states, avail, gap, measure)
	rows = append(rows, wrapLegend(symbols, avail, gap, measure)...)
	return rows
}

func wrapLegend(items []legendItem, avail, gap float32, measure func(legendItem) float32) []legendRow {
	var rows []legendRow
	var cur []legendItem
	var x float32
	for _, it := range items {
		iw := measure(it)
		if len(cur) > 0 && x+gap+iw > avail {
			rows = append(rows, legendRow{items: cur, sepAt: -1})
			cur, x = nil, 0
		}
		if len(cur) > 0 {
			x += gap
		}
		cur = append(cur, it)
		x += iw
	}
	if len(cur) > 0 {
		rows = append(rows, legendRow{items: cur, sepAt: -1})
	}
	return rows
}

func (v *View) legendHeight(gtx layout.Context, th *theme.Theme, f Frame, mapW int) int {
	if mapW <= 0 {
		return 0
	}
	rows := v.legendRows(gtx, th, f.Graph, float32(mapW)/gtx.Metric.PxPerDp)
	if len(rows) == 0 {
		return 0
	}
	const rowH, padY = float32(22), float32(12)
	return int(math.Round(float64((float32(len(rows))*rowH + padY) * gtx.Metric.PxPerDp)))
}

func (v *View) drawLegend(gtx layout.Context, th *theme.Theme, f Frame, r image.Rectangle) {
	if r.Empty() {
		return
	}
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect(r).Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+max(1, gtx.Dp(1)))).Op())
	o := op.Offset(r.Min).Push(gtx.Ops)
	defer o.Pop()

	rows := v.legendRows(gtx, th, f.Graph, float32(r.Dx())/p.px)
	const rowH, padY, gap = float32(22), float32(6), float32(14)
	for ri, row := range rows {
		mid := padY + float32(ri)*rowH + rowH/2
		x := float32(14)
		for i, it := range row.items {
			if i == row.sepAt {
				x += 12
				p.line([]graph.Point{{X: x, Y: mid - 6}, {X: x, Y: mid + 6}}, 1, th.BorderStrong, nil)
				x += 12
			} else if i > 0 {
				x += gap
			}
			sw := legendSwatchW(it.kind)
			switch it.kind {
			case legendSwatch:
				rect := image.Rectangle{
					Min: p.pt(graph.Point{X: x, Y: mid - 4}).Round(),
					Max: p.pt(graph.Point{X: x + sw, Y: mid + 4}).Round(),
				}
				paint.FillShape(gtx.Ops, it.col, clip.UniformRRect(rect, gtx.Dp(2)).Op(gtx.Ops))
			case legendHatch:
				rect := image.Rectangle{
					Min: p.pt(graph.Point{X: x, Y: mid - 4}).Round(),
					Max: p.pt(graph.Point{X: x + sw, Y: mid + 4}).Round(),
				}
				sidebar.LaneSegment(gtx, th, rect, gtx.Dp(2), th.Bg, model.LaneCI)
			case legendCheckRing:
				p.icon(graph.Point{X: x + sw/2, Y: mid}, 12, glyphCircleCheck, ink(th, it.col))
			case legendLine:
				p.line([]graph.Point{{X: x + 2, Y: mid}, {X: x + sw - 2, Y: mid}}, 4.5, it.col, nil)
			case legendDash:
				p.line([]graph.Point{{X: x, Y: mid}, {X: x + sw, Y: mid}}, 2.2, it.col, []float32{4, 3.5})
			case legendRing:
				p.ring(graph.Point{X: x + sw/2, Y: mid}, it.ringR, 2, it.col, th.Bg)
			}
			x += sw + 6
			x += p.text(graph.Point{X: x, Y: mid - 8}, th.UIFont, theme.Small, th.Muted, it.label)
		}
	}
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
