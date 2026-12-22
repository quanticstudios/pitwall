package fleet

import (
	"cmp"
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Mode is which of the fleet view's two views shows.
type Mode int

const (
	ModeTimeline Mode = iota // the lane map
	ModeTriage               // the list grouped by what each worker needs
)

// Row is what the Triage list says of a worker beyond the graph.
type Row struct {
	Ask    string // what a worker that needs you asks, in a few words: "asks to run a command"
	Detail string // the ask's detail for the row's second line: the command or the question
	CISent int    // how many times today pitwall sent the worker its failed checks
	Ahead  int    // commits a done worker's branch has past its base on origin, 0 when unknown
}

// CISends is how many times auto_send_failures sends a worker its failed
// checks before fleet.escalate takes over.
const CISends = 2

// Bucket is a Triage group.
type Bucket int

const (
	BucketNeedsYou Bucket = iota
	BucketInFlight
	BucketQueued
	BucketLanded
)

// BucketNames name the Triage groups in Bucket order.
var BucketNames = [...]string{"Needs you", "In flight", "Queued from the plan", "Landed today"}

// TriageGroup is one Triage group and its lanes in list order.
type TriageGroup struct {
	Bucket Bucket
	Lanes  []*graph.Lane
}

// bucketOf is the Triage group l belongs in.
func bucketOf(l *graph.Lane) Bucket {
	switch {
	case l.Queued:
		return BucketQueued
	case inNeedsYou(l):
		return BucketNeedsYou
	case l.Stage == graph.StageMerged:
		return BucketLanded
	}
	return BucketInFlight
}

// inNeedsYou reports whether l sits in Needs you: it asks, or it went silent.
func inNeedsYou(l *graph.Lane) bool { return needsYou(l) || l.Silent }

// stopped reports whether l's last turn ended without a report.
func stopped(l *graph.Lane) bool { return l.Silent || l.Idle == graph.IdleSilent }

// aheadText is "3 commits ahead", "" when unknown.
func aheadText(n int) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "1 commit ahead"
	}
	return strconv.Itoa(n) + " commits ahead"
}

// TriageGroups sorts g's lanes into the Triage groups, Needs you first,
// leaving out empty groups. Needs you puts silent workers below the ones
// asking; In flight puts failed workers first, then stalled or stopped
// ones; every group keeps the map's order otherwise.
func TriageGroups(g graph.Graph, delta time.Duration) []TriageGroup {
	var by [len(BucketNames)][]*graph.Lane
	for _, l := range g.Lanes() {
		b := bucketOf(l)
		by[b] = append(by[b], l)
	}
	urgency := func(l *graph.Lane) int {
		switch {
		case l.Attention == graph.AttentionFailed:
			return 0
		case stalled(l, delta), stopped(l):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(by[BucketInFlight], func(a, b *graph.Lane) int { return urgency(a) - urgency(b) })
	quiet := func(l *graph.Lane) int {
		if needsYou(l) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(by[BucketNeedsYou], func(a, b *graph.Lane) int { return quiet(a) - quiet(b) })
	var out []TriageGroup
	for b, ls := range by {
		if len(ls) > 0 {
			out = append(out, TriageGroup{Bucket: Bucket(b), Lanes: ls})
		}
	}
	return out
}

// triageOrder is the lane ids in Triage list order.
func triageOrder(g graph.Graph, delta time.Duration) []string {
	var ids []string
	for _, gr := range TriageGroups(g, delta) {
		for _, l := range gr.Lanes {
			ids = append(ids, l.ID)
		}
	}
	return ids
}

// Matches reports whether l's ticket, title, branch or role holds q,
// ignoring case; an empty q matches every lane.
func Matches(l *graph.Lane, q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	for _, s := range []string{l.Ticket, l.Title, l.Branch, l.Agent, l.CurrentStage} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

// filterGraph is g with only the lanes that match q, dropping groups and
// repos left empty.
func filterGraph(g graph.Graph, q string) graph.Graph {
	if strings.TrimSpace(q) == "" {
		return g
	}
	out := graph.Graph{Orchestrators: g.Orchestrators}
	for _, r := range g.Repos {
		nr := r
		nr.Groups = nil
		for _, gr := range r.Groups {
			ng := gr
			ng.Lanes = nil
			for _, l := range gr.Lanes {
				if Matches(l, q) {
					ng.Lanes = append(ng.Lanes, l)
				}
			}
			if len(ng.Lanes) > 0 {
				nr.Groups = append(nr.Groups, ng)
			}
		}
		if len(nr.Groups) > 0 {
			out.Repos = append(out.Repos, nr)
		}
	}
	return out
}

// findLane is lane id in g with its repo's base.
func findLane(g graph.Graph, id string) (*graph.Lane, string) {
	for _, r := range g.Repos {
		for _, gr := range r.Groups {
			for _, l := range gr.Lanes {
				if l.ID == id {
					return l, r.Base
				}
			}
		}
	}
	return nil, ""
}

// blocker is the lane queued lane l waits on first, nil when it is not
// on the map.
func blocker(g graph.Graph, l *graph.Lane) (*graph.Lane, graph.Wait) {
	if len(l.WaitsFor) == 0 {
		return nil, graph.Wait{}
	}
	w := l.WaitsFor[0]
	for _, o := range g.Lanes() {
		if o != l && (w.Task != "" && o.Task == w.Task && o.Owner == l.Owner || w.Task == "" && w.Ticket != "" && o.Ticket == w.Ticket ||
			!o.Queued && w.Task != "" && o.Workspace == w.Task) {
			return o, w
		}
	}
	return nil, w
}

// UntilText says what a queued lane waits for: "until ENG-3704 opens its PR".
func UntilText(l *graph.Lane) string {
	if len(l.WaitsFor) == 0 {
		return "waits for the orchestrator"
	}
	w := l.WaitsFor[0]
	who := cmp.Or(w.Ticket, w.Task)
	more := ""
	if n := len(l.WaitsFor) - 1; n > 0 {
		more = " and " + strconv.Itoa(n) + " more"
	}
	switch w.Until {
	case model.WaitPR:
		return "until " + who + " opens its PR" + more
	case model.WaitCI:
		return "until " + who + " passes CI" + more
	}
	return "until " + who + " merges" + more
}

// BlockerText is the live state of the lane l waits on: "ENG-3704 working 22m".
func BlockerText(g graph.Graph, l *graph.Lane, delta time.Duration) string {
	b, w := blocker(g, l)
	who := cmp.Or(w.Ticket, w.Task)
	switch {
	case who == "":
		return ""
	case b == nil:
		return who + " is not on the map"
	case b.Queued:
		return who + " is queued too"
	}
	return cmp.Or(b.Ticket, who) + " " + strings.ToLower(metaAt(b, delta))
}

// RoleText is a lane's role and model: "designer · Opus 5.5 high".
func RoleText(l *graph.Lane) string {
	role := l.Agent
	if s := l.CurrentStage; s != "" && s != "done" {
		role = s
	}
	parts := []string{}
	if role != "" {
		parts = append(parts, role)
	}
	if d := DriverText(l); d != "" {
		parts = append(parts, d)
	}
	s := strings.Join(parts, " · ")
	if n := len(l.Stages); n > 1 && l.StageIndex < n {
		s += ", stage " + strconv.Itoa(l.StageIndex+1) + " of " + strconv.Itoa(n)
	}
	return s
}

// prText is "#688" for a lane's pull request, "" for none.
func prText(l *graph.Lane) string {
	if l.Ring != nil && l.Ring.PR > 0 {
		return "#" + strconv.Itoa(l.Ring.PR)
	}
	return ""
}

// StateLine is a Triage row's state column: what to do or what is
// happening, then a quieter second line.
func StateLine(l *graph.Lane, r Row, g graph.Graph, delta time.Duration) (string, string) {
	mins := idleMins(l, delta)
	box := ""
	if l.Timebox > 0 {
		box = strconv.Itoa(int(laneElapsed(l, delta).Minutes())) + " of " + strconv.Itoa(int(l.Timebox.Minutes())) + " min"
	}
	join := func(s ...string) string {
		var keep []string
		for _, x := range s {
			if x != "" {
				keep = append(keep, x)
			}
		}
		return strings.Join(keep, " · ")
	}
	switch {
	case l.Queued:
		return "queued", cmp.Or(BlockerText(g, l, delta), cmp.Or(l.Lane, "no")+" lane")
	case needsYou(l):
		return cmp.Or(r.Ask, "asks you something"), "waiting " + mins
	case l.Attention == graph.AttentionFailed && l.Ring != nil && l.Ring.CI == model.CheckFail:
		s := "CI failed"
		if n := len(l.FailedChecks); n > 0 {
			s = l.FailedChecks[0]
			if n > 1 {
				s += " +" + strconv.Itoa(n-1)
			}
			s += " failed"
		}
		sent := ""
		switch {
		case l.Escalated:
			sent = "respawned"
		case r.CISent > 0:
			sent = "sent " + strconv.Itoa(min(r.CISent, CISends)) + "/" + strconv.Itoa(CISends)
		}
		return s, join(prText(l), sent, box)
	case l.Attention == graph.AttentionFailed:
		return "agent error", join(prText(l), box)
	case stopped(l):
		ended := "last turn ended without DONE"
		if !l.StateSince.IsZero() {
			ended = "last turn ended " + l.StateSince.Local().Format("15:04") + " without DONE"
		}
		return "stopped " + mins + ", no report", ended
	case l.Stage == graph.StageMerged:
		return strings.TrimSpace("merged " + prText(l)), ""
	case l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass:
		return "green, ready to merge", join(prText(l), box)
	case l.Stage == graph.StageCI:
		return "CI running", join(prText(l), box)
	case l.Stage == graph.StagePR:
		return "PR open", join(prText(l), box)
	case l.Idle == graph.IdleReported:
		return "reported " + mins, cmp.Or(quoted(l.ReportLine), box)
	case l.Idle == graph.IdleUnpushed:
		return "done " + mins + ", not pushed", join(aheadText(r.Ahead), box)
	case l.Idle == graph.IdleShell:
		return "background shell " + mins, "its turn ended with a shell still running"
	case stalled(l, delta):
		return "stalled " + mins, box
	case l.State == model.LaneDone && l.Local:
		return "done, local only", box
	case l.State == model.LaneDone:
		return "done, no PR yet", box
	case l.State == model.LaneIdle:
		return "idle " + mins, box
	case l.Stage == graph.StagePushed:
		return "pushed " + mins, box
	}
	return "working " + mins, box
}

// Triage sizes in dp: the mock's 56 px rows, 80 px with a button, and its
// 236 px track and 248 px state columns.
const (
	triColH    unit.Dp = 28
	triGroupH  unit.Dp = 30
	triRowH    unit.Dp = 56
	triAskH    unit.Dp = 80
	triLandedH unit.Dp = 40
	statusH    unit.Dp = 30
	trackW             = 236
	stateW             = 248
	textX              = 52
)

// triageUI is the Triage list's state between frames.
type triageUI struct {
	list      layout.List
	rows      map[string]*widget.Clickable
	asks      map[string]*widget.Clickable // each silent row's Ask for status
	ask       widget.Clickable             // the inspector's Ask for status
	act       Act                          // what a row's button asked this frame
	seg       [2]widget.Clickable          // the switch: Triage, Timeline
	filter    widget.Editor
	filtering bool // the filter field has the keyboard
	reveal    bool // scroll the selected row into view on the next frame
	blocker   widget.Clickable
	build     widget.Clickable
	back      widget.Clickable
	spec      widget.Clickable
	thumbs    [3]widget.Clickable // the sign-off's screenshots
	box       widget.Clickable    // the zoomed screenshot, over the view
	zoom      int                 // 1 + the zoomed screenshot's index, 0 for none
}

// selFill is the selected row's fill: a step from surface toward primary,
// #16233a-ish in aide-dark.
func selFill(th *theme.Theme) color.NRGBA { return theme.Mix(th.Surface, th.Primary, 0.12) }

// layoutTriage draws the Triage list, or the empty state, in r.
func (v *View) layoutTriage(gtx layout.Context, th *theme.Theme, f Frame, r image.Rectangle) {
	t := &v.tri
	if t.rows == nil {
		t.rows, t.asks = map[string]*widget.Clickable{}, map[string]*widget.Clickable{}
	}
	delta := clockDelta(gtx.Now, f.Now)
	groups := TriageGroups(f.Graph, delta)
	type item struct {
		group *TriageGroup
		lane  *graph.Lane
	}
	var items []item
	sel := -1
	for i := range groups {
		items = append(items, item{group: &groups[i]})
		for _, l := range groups[i].Lanes {
			if l.ID == v.Selected {
				sel = len(items)
			}
			items = append(items, item{lane: l})
		}
	}
	base := ""
	if len(f.Graph.Repos) > 0 {
		base = f.Graph.Repos[0].Base
	}
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect(r).Op())
	defer op.Offset(r.Min).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = layout.Exact(r.Size())
	defer clip.Rect{Max: r.Size()}.Push(gtx.Ops).Pop()
	if len(items) == 0 {
		v.drawEmpty(g, th, f)
		return
	}
	colH := g.Dp(triColH)
	drawColumns(g, th, base, r.Dx(), colH)
	if t.reveal && sel >= 0 {
		t.reveal = false
		pos := t.list.Position
		if sel <= pos.First || sel >= pos.First+pos.Count-1 {
			t.list.ScrollTo(max(0, sel-2))
		}
	}
	lg := g
	lg.Constraints = layout.Exact(image.Pt(r.Dx(), max(0, r.Dy()-colH)))
	o := op.Offset(image.Pt(0, colH)).Push(gtx.Ops)
	t.list.Axis = layout.Vertical
	finished := len(groups) == 1 && groups[0].Bucket == BucketLanded && strings.TrimSpace(v.Filter) == ""
	n := len(items)
	if finished {
		n++
	}
	t.list.Layout(lg, n, func(gtx layout.Context, i int) layout.Dimensions {
		if finished {
			if i == 0 {
				return drawFinished(gtx, th, len(groups[0].Lanes))
			}
			i--
		}
		it := items[i]
		if it.group != nil {
			return drawGroupHeader(gtx, th, *it.group)
		}
		return v.drawRow(gtx, th, f, it.lane, delta)
	})
	o.Pop()
}

// drawColumns is the list's column header: Worker, the track's stops and
// base, and State.
func drawColumns(gtx layout.Context, th *theme.Theme, base string, w, h int) {
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	W := float32(w) / p.px
	y := (float32(h)/p.px - float32(th.Sp(theme.Small))*1.3) / 2
	p.text(graph.Point{X: textX, Y: y}, th.UIFont, theme.Small, th.TextQuiet, "Worker")
	x0, sw := triCols(W)
	for i, s := range []string{"Claim", "Work", "Push", "PR", "CI"} {
		m := op.Record(gtx.Ops)
		tw := p.text(graph.Point{}, th.UIFont, theme.Caption, th.TextQuiet, s)
		call := m.Stop()
		at := op.Offset(p.pt(graph.Point{X: stopX(x0, i) - tw/2, Y: y + 1}).Round()).Push(gtx.Ops)
		call.Add(gtx.Ops)
		at.Pop()
	}
	m := op.Record(gtx.Ops)
	bw := p.text(graph.Point{}, semi(th.UIFont), theme.Caption, th.Muted, cmp.Or(base, "base"))
	call := m.Stop()
	at := op.Offset(p.pt(graph.Point{X: min(baseX(x0)-bw/2, W-sw-16-bw), Y: y + 1}).Round()).Push(gtx.Ops)
	call.Add(gtx.Ops)
	at.Pop()
	rtext(p, W-16, y, th.UIFont, theme.Small, th.TextQuiet, "State", sw)
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(0, h-max(1, gtx.Dp(1)), w, h)).Op())
}

// triCols are the track column's start and the state column's width in
// a list W dp wide. The state column gives way first, down to minStateW,
// then the text, so the three never overlap.
func triCols(W float32) (x0, sw float32) {
	const gap, minStateW = 16, 96
	x0 = max(textX+120, W-gap-stateW-gap-trackW)
	sw = min(stateW, W-gap-gap-(x0+trackW))
	if sw < minStateW {
		sw = minStateW
		x0 = max(textX, W-gap-sw-gap-trackW)
	}
	return x0, sw
}

// stopX is the x of track stop i (Claim to CI) in a track starting at x0.
func stopX(x0 float32, i int) float32 { return x0 + 8 + float32(i)*(trackW-40)/4 }

// baseX is the x of the base branch's bar in a track starting at x0.
func baseX(x0 float32) float32 { return x0 + trackW - 8 }

// rtext draws s right-aligned to x, no wider than w, and returns its width.
func rtext(p pen, x, y float32, f font.Font, size theme.Step, c color.NRGBA, s string, w float32) float32 {
	m := op.Record(p.gtx.Ops)
	tw := p.textW(graph.Point{}, f, size, c, s, w)
	call := m.Stop()
	o := op.Offset(p.pt(graph.Point{X: x - tw, Y: y}).Round()).Push(p.gtx.Ops)
	call.Add(p.gtx.Ops)
	o.Pop()
	return tw
}

// drawGroupHeader is a group's dot, name and count.
func drawGroupHeader(gtx layout.Context, th *theme.Theme, gr TriageGroup) layout.Dimensions {
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	w, h := gtx.Constraints.Max.X, th.Dp(gtx.Metric, triGroupH)
	W := float32(w) / p.px
	bg := theme.Mix(th.Bg, th.Surface, 0.5)
	paint.FillShape(gtx.Ops, bg, clip.Rect{Max: image.Pt(w, h)}.Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(0, h-max(1, gtx.Dp(1)), w, h)).Op())
	col := [...]color.NRGBA{th.StateNeedsYou, th.StateWorking, th.TextQuiet, th.StateMerged}[gr.Bucket]
	mid := float32(h) / p.px / 2
	p.disc(graph.Point{X: 22, Y: mid}, 3.5, col)
	y := mid - float32(th.Sp(theme.Body))*0.68
	x := float32(32)
	x += p.text(graph.Point{X: x, Y: y}, semi(th.UIFont), theme.Body, th.Fg, BucketNames[gr.Bucket]) + 8
	p.text(graph.Point{X: x, Y: y}, th.UIFont, theme.Body, th.Muted, strconv.Itoa(len(gr.Lanes)))
	if gr.Bucket == BucketNeedsYou {
		kx := W - 16
		kx -= rtext(p, kx, y+1, th.UIFont, theme.Small, th.Muted, "jumps here", 200) + 6
		keycap(p, kx, mid, "n", true)
	}
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// keycap draws key k in a small box ending at x (right) or starting at x,
// centered on y, and returns its width in dp.
func keycap(p pen, x, y float32, k string, right bool) float32 {
	th := p.th
	m := op.Record(p.gtx.Ops)
	tw := p.text(graph.Point{}, mono(th), theme.Caption, th.Muted, k)
	call := m.Stop()
	w := max(tw+8, 16)
	if right {
		x -= w
	}
	box := image.Rectangle{Min: p.pt(graph.Point{X: x, Y: y - 8}).Round(), Max: p.pt(graph.Point{X: x + w, Y: y + 8}).Round()}
	rr := int(p.dp(3))
	paint.FillShape(p.gtx.Ops, th.Border, clip.UniformRRect(box, rr).Op(p.gtx.Ops))
	paint.FillShape(p.gtx.Ops, th.Surface, clip.UniformRRect(box.Inset(1), max(0, rr-1)).Op(p.gtx.Ops))
	o := op.Offset(p.pt(graph.Point{X: x + (w-tw)/2, Y: y - float32(th.Sp(theme.Caption))*0.65}).Round()).Push(p.gtx.Ops)
	call.Add(p.gtx.Ops)
	o.Pop()
	return w
}

// drawRow draws lane l's row: face, title, ticket and role, the track,
// and the state column.
func (v *View) drawRow(gtx layout.Context, th *theme.Theme, f Frame, l *graph.Lane, delta time.Duration) layout.Dimensions {
	t := &v.tri
	btn := t.rows[l.ID]
	if btn == nil {
		btn = new(widget.Clickable)
		t.rows[l.ID] = btn
	}
	for btn.Clicked(gtx) {
		v.Selected = l.ID
		v.picked = l.ID
		gtx.Execute(key.FocusCmd{Tag: v})
	}
	ask := t.asks[l.ID]
	if l.Silent && ask == nil {
		ask = new(widget.Clickable)
		t.asks[l.ID] = ask
	}
	if ask != nil {
		for ask.Clicked(gtx) {
			v.Selected, v.picked = l.ID, l.ID
			if l.Silent {
				t.act = Act{Kind: ActAskStatus, Lane: l.ID}
			}
		}
	}
	landed := bucketOf(l) == BucketLanded
	w, h := gtx.Constraints.Max.X, th.Dp(gtx.Metric, triRowH)
	switch {
	case landed:
		h = th.Dp(gtx.Metric, triLandedH)
	case l.Silent:
		h = th.Dp(gtx.Metric, triAskH)
	}
	sz := image.Pt(w, h)
	selected := l.ID == v.Selected
	bg := th.Bg
	switch {
	case selected:
		bg = selFill(th)
		paint.FillShape(gtx.Ops, bg, clip.Rect{Max: sz}.Op())
		paint.FillShape(gtx.Ops, theme.Mix(bg, th.Primary, 0.6), clip.Stroke{Path: clip.Rect{Max: sz}.Path(), Width: float32(max(1, gtx.Dp(1)))}.Op())
	case btn.Hovered():
		bg = th.Surface
		paint.FillShape(gtx.Ops, bg, clip.Rect{Max: sz}.Op())
	}
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(0, h-max(1, gtx.Dp(1)), w, h)).Op())
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	W, H := float32(w)/p.px, float32(h)/p.px
	mid := H / 2
	x0, sw := triCols(W)
	textW := max(0, x0-16-textX)
	col := laneColorAt(th, l, delta)
	alpha := float32(1)
	if l.Queued {
		alpha = 0.6
	}
	if face := sidebar.FaceFor(nil, l.Agent, l.Face); face != nil {
		p.face(graph.Point{X: 16, Y: mid - 12}, 24, f.Faces, f.host(l.Workspace), *face, l.Driver.Provider, bg, alpha)
	} else {
		p.mark(graph.Point{X: 20, Y: mid - 8}, 16, l.Driver.Provider, alpha)
	}
	r := f.Rows[l.ID]
	line1 := mid - float32(th.Sp(theme.Body))*0.68
	if landed {
		x := float32(textX)
		if l.Ticket != "" {
			x += p.text(graph.Point{X: x, Y: line1 + 1}, mono(th), theme.Small, th.Muted, l.Ticket) + 10
		}
		p.textW(graph.Point{X: x, Y: line1}, th.UIFont, theme.Body, th.Fg, cmp.Or(l.Title, l.Branch), textW-(x-textX))
	} else {
		line1 = mid - float32(th.Sp(theme.Body))*1.3
		line2 := mid + 2
		title := cmp.Or(l.Title, l.Ticket, l.Branch)
		p.textW(graph.Point{X: textX, Y: line1}, semi(th.UIFont), theme.Body, theme.Mix(bg, th.Fg, alpha), title, textW)
		x := float32(textX)
		// With no ticket, the branch takes its slot.
		if tk := cmp.Or(l.Ticket, l.Branch); tk != "" && tk != title {
			x += p.textW(graph.Point{X: x, Y: line2}, mono(th), theme.Small, th.TextQuiet, tk, textW/2) + 8
		}
		sub, subF, subC := RoleText(l), th.UIFont, th.Muted
		switch {
		case l.Queued:
			sub = UntilText(l)
		case needsYou(l) && r.Detail != "":
			sub, subF, subC = r.Detail, mono(th), th.Readable(th.StateNeedsYou, bg)
		}
		room := textX + textW - x
		host := f.host(l.Workspace)
		var chipW float32
		if host != "" {
			// Measured first, so the role gives way to it.
			m := op.Record(gtx.Ops)
			chipW = hostChip(p, 0, 0, host, bg, min(96, room/2))
			m.Stop()
			room -= chipW + 8
		}
		x += p.textW(graph.Point{X: x, Y: line2}, subF, theme.Small, subC, sub, max(0, room))
		if host != "" {
			hostChip(p, x+8, line2+float32(th.Sp(theme.Small))*0.65, host, bg, min(96, (textX+textW-x-8)))
		}
	}
	drawTrack(p, x0, mid, l, col, bg)
	s1, s2 := StateLine(l, r, v.full, delta)
	c1 := th.Readable(col, bg)
	if l.Queued {
		c1 = th.Muted
	}
	top := mid - float32(th.Sp(theme.Body))*1.3
	if l.Silent {
		top = 8
	}
	if s2 == "" || landed {
		rtext(p, W-16, line1, th.UIFont, theme.Body, c1, s1, sw)
	} else {
		rtext(p, W-16, top, th.UIFont, theme.Body, c1, s1, sw)
		rtext(p, W-16, top+float32(th.Sp(theme.Body))*1.3+2, th.UIFont, theme.Small, th.Muted, s2, sw)
	}
	d := btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: sz}
	})
	if l.Silent {
		// Drawn over the row's own clickable so it takes the press.
		g := gtx
		g.Constraints.Min = image.Point{}
		m := op.Record(gtx.Ops)
		bd := kit.Button(g, th, ask, kit.Secondary, kit.Small, "Ask for status")
		call := m.Stop()
		o := op.Offset(image.Pt(w-gtx.Dp(16)-bd.Size.X, h-gtx.Dp(8)-bd.Size.Y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
	}
	return d
}

// hostChip is a host's name in a small outlined chip with its left edge at
// x, centered on y, at most maxW dp wide with the name cut to fit; it
// returns its width in dp, zero when even a cut name has no room.
func hostChip(p pen, x, y float32, host string, bg color.NRGBA, maxW float32) float32 {
	th := p.th
	if maxW < 28 {
		return 0
	}
	m := op.Record(p.gtx.Ops)
	tw := p.textW(graph.Point{}, th.UIFont, theme.Caption, th.Readable(th.Purple, bg), host, maxW-12)
	call := m.Stop()
	box := image.Rectangle{Min: p.pt(graph.Point{X: x, Y: y - 8}).Round(), Max: p.pt(graph.Point{X: x + tw + 12, Y: y + 8}).Round()}
	rr := int(p.dp(4))
	paint.FillShape(p.gtx.Ops, theme.Mix(bg, th.Purple, 0.5), clip.UniformRRect(box, rr).Op(p.gtx.Ops))
	paint.FillShape(p.gtx.Ops, theme.Mix(bg, th.Purple, 0.12), clip.UniformRRect(box.Inset(1), max(0, rr-1)).Op(p.gtx.Ops))
	o := op.Offset(p.pt(graph.Point{X: x + 6, Y: y - float32(th.Sp(theme.Caption))*0.65}).Round()).Push(p.gtx.Ops)
	call.Add(p.gtx.Ops)
	o.Pop()
	return tw + 12
}

// stopOf is the track stop a lane's head sits on: 0 Claim to 4 CI, 5 the base.
func stopOf(l *graph.Lane) int {
	switch l.Stage {
	case graph.StageQueued, graph.StageClaimed:
		return 0
	case graph.StageWorking:
		return 1
	case graph.StagePushed:
		return 2
	case graph.StagePR:
		return 3
	case graph.StageCI:
		return 4
	}
	return 5
}

// drawTrack draws a lane's compact track at x0, centered on y: solid to
// its head in its color, dashed to the base bar after.
func drawTrack(p pen, x0, y float32, l *graph.Lane, col, bg color.NRGBA) {
	th := p.th
	pal := colors(th)
	bx := baseX(x0)
	xs := [6]float32{}
	for i := range 5 {
		xs[i] = stopX(x0, i)
	}
	xs[5] = bx
	head := stopOf(l)
	baseCol := th.StateMerged
	p.line([]graph.Point{{X: bx, Y: y - 9}, {X: bx, Y: y + 9}}, 3, baseCol, nil)
	if l.Queued {
		p.line([]graph.Point{{X: xs[0], Y: y}, {X: bx - 4, Y: y}}, 1.5, pal.future, []float32{3, 3})
		for i := 1; i < 5; i++ {
			p.disc(graph.Point{X: xs[i], Y: y}, 2, pal.future)
		}
		p.dashedRing(graph.Point{X: xs[0], Y: y}, 4.5, 1.3, th.Muted, bg)
		return
	}
	if head > 0 {
		p.line([]graph.Point{{X: xs[0], Y: y}, {X: min(xs[head], bx-4), Y: y}}, 2.5, col, nil)
	}
	if head < 5 {
		p.line([]graph.Point{{X: xs[head], Y: y}, {X: bx - 4, Y: y}}, 1.5, pal.future, []float32{3, 3})
		for i := head + 1; i < 5; i++ {
			p.disc(graph.Point{X: xs[i], Y: y}, 2, pal.future)
		}
	}
	if head == 5 {
		return
	}
	at := graph.Point{X: xs[head], Y: y}
	switch {
	case needsYou(l):
		p.disc(at, 6.5, col)
		p.icon(at, 12, glyphAsk, bg)
	case l.Attention == graph.AttentionFailed:
		p.disc(at, 6.5, col)
		p.icon(at, 11, glyphFailed, bg)
	case stopped(l):
		// A dashed ring round a stop square.
		p.dashedRing(at, 5.2, 1.6, col, bg)
		sq := image.Rectangle{Min: p.pt(graph.Point{X: at.X - 1.8, Y: at.Y - 1.8}).Round(), Max: p.pt(graph.Point{X: at.X + 1.8, Y: at.Y + 1.8}).Round()}
		paint.FillShape(p.gtx.Ops, col, clip.UniformRRect(sq, int(p.dp(0.8))).Op(p.gtx.Ops))
	case l.Idle == graph.IdleReported:
		p.ring(at, 5.2, 1.8, col, bg)
		// glyphIdle's bars blur together this small.
		for _, dx := range []float32{-1.5, 1.5} {
			p.line([]graph.Point{{X: at.X + dx, Y: at.Y - 2.2}, {X: at.X + dx, Y: at.Y + 2.2}}, 1.4, col, nil)
		}
	case l.Idle == graph.IdleShell:
		p.ring(at, 5.2, 1.8, col, bg)
		for _, dx := range []float32{-2.6, 0, 2.6} {
			p.line([]graph.Point{{X: at.X + dx - 0.6, Y: at.Y}, {X: at.X + dx + 0.6, Y: at.Y}}, 1.4, col, nil)
		}
	case l.Idle == graph.IdleUnpushed:
		p.ring(at, 5.2, 1.8, col, theme.Mix(bg, col, 0.2))
		p.icon(at, 9, glyphDone, col)
	case finished(l), l.Stage == graph.StageCI && l.Ring != nil && l.Ring.CI == model.CheckPass:
		p.disc(at, 6.5, col)
		p.icon(at, 11, glyphDone, bg)
	default:
		if l.State == model.LaneWorking {
			p.breathRing(at, 8.5, col, p.gtx.Now)
			Breathe(p.gtx, true)
		}
		p.ring(at, 5, 2, col, bg)
		p.disc(at, 2, col)
	}
}

// drawFinished is the finished fleet's banner over its Landed group.
func drawFinished(gtx layout.Context, th *theme.Theme, n int) layout.Dimensions {
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	w := gtx.Constraints.Max.X
	h := gtx.Dp(120)
	x0 := float32(48)
	y := float32(36)
	for i := range 5 {
		x := x0 + float32(i)*40
		if i > 0 {
			p.line([]graph.Point{{X: x - 40, Y: y}, {X: x, Y: y}}, 2.5, th.StateMerged, nil)
		}
	}
	p.line([]graph.Point{{X: x0 + 160, Y: y}, {X: x0 + 196, Y: y}}, 2.5, th.StateMerged, nil)
	p.line([]graph.Point{{X: x0 + 200, Y: y - 12}, {X: x0 + 200, Y: y + 12}}, 3, th.StateMerged, nil)
	p.text(graph.Point{X: x0, Y: y + 22}, semi(th.UIFont), theme.Large, th.Fg, "Every worker landed")
	p.textW(graph.Point{X: x0, Y: y + 50}, th.UIFont, theme.Body, th.Muted,
		strconv.Itoa(n)+" merged, nothing waits on you and nothing is queued. Ask the orchestrator for the next plan, or press Esc.", float32(w)/p.px-x0-24)
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// drawEmpty is the empty fleet: a dashed track, what fills the view, and
// the two commands that start it.
func (v *View) drawEmpty(gtx layout.Context, th *theme.Theme, f Frame) {
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	pal := colors(th)
	x0, y := float32(48), float32(60)
	p.line([]graph.Point{{X: x0, Y: y}, {X: x0 + 270, Y: y}}, 1.5, pal.future, []float32{4, 4})
	for i := range 5 {
		p.ring(graph.Point{X: x0 + float32(i)*54, Y: y}, 4, 1.3, th.Muted, th.Bg)
	}
	p.line([]graph.Point{{X: x0 + 284, Y: y - 14}, {X: x0 + 284, Y: y + 14}}, 3, th.StateMerged, nil)
	maxW := min(float32(gtx.Constraints.Max.X)/p.px-x0-24, 480)
	y += 46
	title, body := "No workers in this fleet yet", "This view fills in as the orchestrator starts workers. Ask it to plan first if you want to see the plan before anything runs:"
	if strings.TrimSpace(v.Filter) != "" {
		title, body = "No worker matches "+strconv.Quote(strings.TrimSpace(v.Filter)), "The filter looks at tickets, titles, branches and roles. Esc in the filter clears it."
	}
	p.text(graph.Point{X: x0, Y: y}, semi(th.UIFont), theme.Large, th.Fg, title)
	y += 32
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(int(p.dp(maxW)), 1<<14)}
	o := op.Offset(p.pt(graph.Point{X: x0, Y: y}).Round()).Push(gtx.Ops)
	d := txt(th, th.UIFont, theme.Body, th.Muted, body, 4)(g)
	o.Pop()
	if strings.TrimSpace(v.Filter) != "" {
		return
	}
	y += float32(d.Size.Y)/p.px + 14
	code := []string{
		"# the plan: tasks, lanes and what waits on what",
		"pitwall fleet set < plan.json",
		"# one worker per task",
		"pitwall worktree new feat-12 --lane small -- \"Fix the login.\"",
	}
	lh := float32(th.Sp(theme.Small)) * 1.55
	box := image.Rectangle{Min: p.pt(graph.Point{X: x0, Y: y}).Round(), Max: p.pt(graph.Point{X: x0 + maxW, Y: y + 24 + lh*float32(len(code))}).Round()}
	rr := gtx.Dp(theme.RadiusCard)
	paint.FillShape(gtx.Ops, th.Border, clip.UniformRRect(box, rr).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(box.Inset(1), rr-1).Op(gtx.Ops))
	for i, c := range code {
		cc := th.Fg
		if strings.HasPrefix(c, "#") {
			cc = th.Muted
		}
		p.textW(graph.Point{X: x0 + 12, Y: y + 12 + lh*float32(i)}, mono(th), theme.Small, cc, c, maxW-24)
	}
	y += 24 + lh*float32(len(code)) + 14
	p.textW(graph.Point{X: x0, Y: y}, th.UIFont, theme.Body, th.Muted, "The view stays open in this tab while you wait. Esc closes it.", maxW)
}

// drawStatus is the status line: the last event on the left, the keys on
// the right, or the filter field while it is open or set.
func (v *View) drawStatus(gtx layout.Context, th *theme.Theme, f Frame, r image.Rectangle) {
	t := &v.tri
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect(r).Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+max(1, gtx.Dp(1)))).Op())
	defer op.Offset(r.Min).Push(gtx.Ops).Pop()
	defer clip.Rect{Max: r.Size()}.Push(gtx.Ops).Pop()
	p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
	W := float32(r.Dx()) / p.px
	mid := float32(r.Dy()) / p.px / 2
	ty := mid - float32(th.Sp(theme.Small))*0.68
	right := W - 14
	hints := [][2]string{{"/", "filter"}, {"y d", "answer"}, {"n", "next asking"}, {"v", "view"}, {"j k", "move"}}
	for _, h := range hints {
		if right < W*0.45 {
			break
		}
		right -= rtext(p, right, ty, th.UIFont, theme.Small, th.Muted, h[1], 120) + 5
		for i, k := range slices.Backward(strings.Fields(h[0])) {
			if i < len(strings.Fields(h[0]))-1 {
				right -= 3
			}
			right -= keycap(p, right, mid, k, true)
		}
		right -= 14
	}
	x := float32(14)
	if t.filtering || strings.TrimSpace(v.Filter) != "" {
		x += keycap(p, x, mid, "/", false) + 8
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(int(p.dp(max(40, right-x-8))), int(p.dp(20)))}
		o := op.Offset(p.pt(graph.Point{X: x, Y: ty}).Round()).Push(gtx.Ops)
		mc := op.Record(gtx.Ops)
		paint.ColorOp{Color: th.Fg}.Add(gtx.Ops)
		fg := mc.Stop()
		ms := op.Record(gtx.Ops)
		paint.ColorOp{Color: theme.Mix(th.Bg, th.Primary, 0.35)}.Add(gtx.Ops)
		selc := ms.Stop()
		if t.filter.Len() == 0 && !t.filtering {
			t.filter.SetText(v.Filter)
		}
		if t.filter.Len() == 0 {
			p.text(graph.Point{}, th.UIFont, theme.Small, th.TextQuiet, "Filter by ticket, title or role")
		}
		t.filter.Layout(g, th.Shaper, th.UIFont, th.Sp(theme.Small), fg, selc)
		o.Pop()
		return
	}
	if f.Last == nil {
		p.textW(graph.Point{X: x, Y: ty}, th.UIFont, theme.Small, th.TextQuiet, "No messages yet", right-x-8)
		return
	}
	m := f.Last
	x += p.text(graph.Point{X: x, Y: ty}, mono(th), theme.Small, th.Muted, m.At.Local().Format("15:04")) + 8
	x += p.textW(graph.Point{X: x, Y: ty}, semi(th.UIFont), theme.Small, th.Fg, m.From, right-x-8) + 5
	text := m.Text
	if m.To != "" {
		text = "to " + m.To + ": " + text
	}
	p.textW(graph.Point{X: x, Y: ty}, th.UIFont, theme.Small, colors(th).text, text, right-x-8)
}

// filterKeys takes the filter field's events: typing filters, Enter keeps
// the filter and gives the keyboard back to the list.
func (v *View) filterKeys(gtx layout.Context) {
	t := &v.tri
	for {
		ev, ok := t.filter.Update(gtx)
		if !ok {
			break
		}
		switch ev.(type) {
		case widget.ChangeEvent:
			v.Filter = t.filter.Text()
			t.list.Position = layout.Position{}
		case widget.SubmitEvent:
			t.filtering = false
			gtx.Execute(key.FocusCmd{Tag: v})
		}
	}
}

// openFilter gives the filter field the keyboard.
func (v *View) openFilter(gtx layout.Context) {
	t := &v.tri
	t.filter.SingleLine, t.filter.Submit = true, true
	t.filter.SetText(v.Filter)
	t.filter.SetCaret(t.filter.Len(), t.filter.Len())
	t.filtering = true
	gtx.Execute(key.FocusCmd{Tag: &t.filter})
}

// closeFilter clears the filter and gives the keyboard back to the list.
func (v *View) closeFilter(gtx layout.Context) {
	t := &v.tri
	t.filtering = false
	v.Filter = ""
	t.filter.SetText("")
	gtx.Execute(key.FocusCmd{Tag: v})
}

// nextAsking is the lane after the selected one, in order, that needs
// you, wrapping around; "" when none does.
func nextAsking(g graph.Graph, order []string, selected string) string {
	needs := map[string]bool{}
	for _, l := range g.Lanes() {
		if !l.Queued && inNeedsYou(l) {
			needs[l.ID] = true
		}
	}
	i := slices.Index(order, selected)
	for k := 1; k <= len(order); k++ {
		id := order[(i+k+len(order))%len(order)]
		if needs[id] {
			return id
		}
	}
	return ""
}

// AnyNeedsYou reports whether a worker in g waits on the user, or went
// silent.
func AnyNeedsYou(g graph.Graph) bool {
	return slices.ContainsFunc(g.Lanes(), func(l *graph.Lane) bool { return !l.Queued && inNeedsYou(l) })
}

// layoutTriageView is Layout in Triage: the header, the list, the status
// line, and the inspector beside the list while a row is selected.
func (v *View) layoutTriageView(gtx layout.Context, th *theme.Theme, f Frame) Result {
	var res Result
	size := gtx.Constraints.Max
	v.px = gtx.Metric.PxPerDp
	v.clock = clockDelta(gtx.Now, f.Now)
	v.picked = ""
	res.Picked, res.Act, res.Close = v.input(gtx, f)
	for v.close.Clicked(gtx) {
		res.Close = true
	}
	bar, status := gtx.Dp(barH), th.Dp(gtx.Metric, statusH)
	l, base := findLane(f.Graph, v.Selected)
	listW := size.X
	if l != nil {
		listW = max(0, size.X-InspectorWidth(gtx, size.X))
	}
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: size}.Op())
	a := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, v)
	a.Pop()
	v.layoutTriage(gtx, th, f, image.Rect(0, bar, listW, max(bar, size.Y-status)))
	if a := v.tri.act; a.Kind != ActNone {
		res.Act, v.tri.act = a, Act{}
	}
	v.drawStatus(gtx, th, f, image.Rect(0, max(bar, size.Y-status), listW, size.Y))
	if l != nil {
		ia, visible := v.drawInspector(gtx, th, f, l, base, image.Rect(listW, bar, size.X, size.Y))
		res.AnswersVisible = (visible || needsYou(l) && !l.Queued && len(f.Inspect.Options) > 0 && !f.Covered) && v.armed
		if ia.Kind != ActNone {
			res.Act = ia
		}
	}
	v.drawHeader(gtx, th, f, image.Rect(0, 0, size.X, bar))
	v.drawZoom(gtx, th, f, size)
	if d := nextClockTick(f.Graph, v.clock); d > 0 {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(d)})
	}
	if v.picked != "" {
		res.Picked = v.picked
	}
	return res
}

// canAnswer reports whether y and d may answer the selected worker's
// approval: its row says what it asks in Triage, the inspector shows the
// question in Timeline.
func (v *View) canAnswer(g graph.Graph) bool {
	if v.Mode == ModeTriage {
		l, _ := findLane(g, v.Selected)
		return l != nil && !l.Queued && needsYou(l)
	}
	return v.answers
}
