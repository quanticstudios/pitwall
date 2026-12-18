// Package fleet draws the fleet map: every worker of the session's
// orchestrators as a transit line from Claimed to its repo's base rail,
// with group and stacked pull request rings, queued lanes and, when asked
// for, the messages between agents as arrows.
package fleet

import (
	"image"
	"math"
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

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/board"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// CompanyMember is one named agent role in the Fleet Company row above the map.
type CompanyMember struct {
	Face  model.AgentFace
	On    int // live active workers (or orchestrators) in this role now
	Today int // total runs today (including completed stages and closed tabs)
}

// Frame is what the map draws.
type Frame struct {
	Graph         graph.Graph
	Orchestrators []graph.Orchestrator // all scope choices, even when the graph shows one
	Company       []CompanyMember      // named-agent summary above the map; empty hides the row
	Faces         *sidebar.FaceCache   // shared decoded portrait and glyph cache
	HostOf        func(id string) string
	Messages      []graph.Message
	Last          *Post // the latest message, for the ticker; nil for none
	Now           time.Time
	Paths         map[string]string           // lane id to its worktree, for the hover card
	Crew          map[string][]crew.Item      // lane id to its own crew, for the hover card
	Agents        map[string]model.Provider   // a crew tab's agent, by tab id
	CrewFaces     map[string]*model.AgentFace // a crew tab's named-agent face, by tab id
	// Inspect is the selected worker's question, messages and presets
	// for the inspector.
	Inspect Inspect
	// Rows is what the Triage list says of each worker beyond the graph,
	// by lane id.
	Rows map[string]Row
	// Covered is set while something over the view, a peek, holds the
	// keys: the view takes none, Esc included.
	Covered bool
}

func (f Frame) host(id string) string {
	if f.HostOf != nil {
		return f.HostOf(id)
	}
	return ""
}

// Post is a message as the ticker shows it, From and To by name.
type Post struct {
	At             time.Time
	From, To, Text string
}

// Result is what happened in a frame.
type Result struct {
	Hover          graph.Hit // what is under the pointer
	Picked         string    // the lane a click or Up/Down selected this frame, "" for none
	Act            Act       // what the inspector, Enter or Space asked of the selected worker
	Close          bool      // Esc, F or the Close button
	AnswersVisible bool      // the inspector's question and options are in view
}

// Sizes in dp.
const (
	barH     unit.Dp = 52   // the top bar
	companyH unit.Dp = 42   // the Company row below the top bar when named agents exist
	mapMaxW          = 1200 // past this the map centers instead of stretching
	mapPadX          = 32   // breathing room on each side when the map fits
	cardW    unit.Dp = 300
	ddW      unit.Dp = 150
	scrollPx         = 40 // dp a wheel notch moves without precise deltas
)

// MessageLabels name the Messages dropdown's choices in graph.Messages order.
var MessageLabels = [...]string{"Off", "Live, last 15 min", "Today"}

// View is the fleet view's state between frames.
type View struct {
	Mode        Mode // Triage or Timeline
	Messages    graph.Messages
	Selected    string // the selected lane's id
	Filter      string // the / filter: only lanes whose ticket, title, branch or role hold it
	Scope       string // the orchestrator's id, or "" for all
	FallbackAll bool   // true when Scope fell back to all because the focused tab had no workers

	scroll  float32 // dp
	panX    float32 // dp scrolled right when the map is wider than the view
	reveal  bool    // scroll the selected lane into view on the next frame
	focused bool    // the view has asked for the keyboard once
	down    string  // the lane a primary press started on, for its click
	px      float32 // the last frame's px per dp
	d       graph.Diagram
	drawnH  float32            // eased diagram height in dp, for stage guide lines
	trainX  map[string]float32 // eased train X in dp while a worker changes stage
	clock   time.Duration      // elapsed advance past f.Now for live minute ticks
	motion  mapMotion          // smooth row, stage-head and centering transitions
	origin  image.Point        // the diagram's origin in the view, px, scroll included
	mapRect image.Rectangle
	pointer image.Point
	inside  bool
	hover   sidebar.HoverTimer

	ddOpen    bool
	close     widget.Clickable
	insp      inspector
	tri       triageUI
	picked    string      // a row a click selected this frame
	full      graph.Graph // the frame's graph before the filter, for a queued task's blocker
	answers   bool        // the last frame showed the selected worker's question
	ddBtn     widget.Clickable
	ddRect    image.Rectangle // the trigger, for tests
	ddRows    [len(MessageLabels)]widget.Clickable
	dd        kit.Dropdown
	scopeOpen bool
	scopeBtn  widget.Clickable
	scopeRows []*widget.Clickable
	scopeMenu kit.Dropdown

	// widths holds this frame's label measurements and oldWidths the last
	// frame's, so the cache keeps only the labels on the map.
	widths, oldWidths map[string]float32
	widthKey          [2]float32

	// armKey is the selected worker's ask as last drawn, and armAt when it
	// first showed: its answers take no input for board.Arming after.
	armKey string
	armAt  time.Time
	armed  bool // this frame's answers take input
}

// arm notes when the selected worker's ask, its question and options,
// first showed, and sets v.armed once it has shown for board.Arming, as
// the board's cards: an ask that lands under the pointer or right before
// a y takes neither.
func (v *View) arm(gtx layout.Context, f Frame) {
	v.armed = true
	if len(f.Inspect.Options) == 0 {
		v.armKey = ""
		return
	}
	k := v.Selected + "\x00" + strconv.FormatInt(f.Inspect.AskedAt.UnixNano(), 10) + "\x00" + f.Inspect.Question
	for _, o := range f.Inspect.Options {
		k += "\x00" + o.Label
	}
	if k != v.armKey {
		v.armKey, v.armAt = k, gtx.Now
	}
	if at := v.armAt.Add(board.Arming); !gtx.Now.IsZero() && gtx.Now.Before(at) {
		v.armed = false
		gtx.Execute(op.InvalidateCmd{At: at})
	}
}

// Focus has the view take the keyboard again on its next frame, as when
// it opens: after a peek over it closes, say.
func (v *View) Focus() { v.focused = false }

// ClearFilter drops the / filter and takes the keyboard from its field.
func (v *View) ClearFilter() {
	v.Filter, v.tri.filtering = "", false
	v.tri.filter.SetText("")
}

// ResetMotion clears remembered row, head and centering positions so opening
// the view places the map immediately instead of gliding from last positions.
func (v *View) ResetMotion() { v.motion.reset() }

// Toggle flips Messages between Off and Live, as the M key does.
func (v *View) Toggle() {
	if v.Messages == graph.MessagesOff {
		v.Messages = graph.MessagesLive
	} else {
		v.Messages = graph.MessagesOff
	}
}

// Layout draws f in gtx's constraints.
func (v *View) Layout(gtx layout.Context, th *theme.Theme, f Frame) Result {
	v.full = f.Graph
	f.Graph = filterGraph(f.Graph, v.Filter)
	v.arm(gtx, f)
	// why: input changes the filter after this frame filtered the graph.
	defer func(filter string) {
		if v.Filter != filter {
			gtx.Execute(op.InvalidateCmd{})
		}
	}(v.Filter)
	if v.Mode == ModeTriage {
		res := v.layoutTriageView(gtx, th, f)
		v.answers = res.AnswersVisible
		return res
	}
	var res Result
	size := gtx.Constraints.Max
	px := gtx.Metric.PxPerDp
	v.px = px
	bar, tick := gtx.Dp(barH), th.Dp(gtx.Metric, statusH)
	compH := 0
	if len(f.Company) > 0 {
		compH = gtx.Dp(companyH)
	}
	top := bar + compH
	sel, base, inspecting := v.selected(f.Graph)
	mapW := size.X
	if inspecting {
		mapW = max(0, size.X-InspectorWidth(gtx, size.X))
	}
	legendH := v.legendHeight(gtx, th, f, mapW)
	mapBot := max(top, size.Y-tick-legendH)
	v.mapRect = image.Rect(0, top, mapW, mapBot)

	res.Picked, res.Act, res.Close = v.input(gtx, f)
	for v.close.Clicked(gtx) {
		res.Close = true
	}

	viewW, viewH := float32(mapW)/px, float32(v.mapRect.Dy())/px
	minMap := float32(graph.MinWidth)
	if v.Messages != graph.MessagesOff {
		minMap += graph.NodeColumn
	}
	layW := min(viewW, mapMaxW)
	if viewW > minMap {
		layW = min(max(minMap, viewW-2*mapPadX), mapMaxW)
	}
	o := graph.Options{
		Width:    layW,
		Messages: v.Messages != graph.MessagesOff,
		Measure:  v.measure(gtx, th),
	}
	full := graph.Layout(f.Graph, o)
	if v.reveal {
		v.reveal = false
		for _, lb := range full.Lanes {
			if lb.Lane.ID == v.Selected {
				// The label sits above the line, the train's text below it.
				v.scroll = max(min(v.scroll, lb.Y-graph.Pitch), lb.Y+graph.Pitch-viewH)
				// Pan back to the label when neither it nor the train shows.
				// The map only pans when it is wider than the view, so it
				// starts at x 0.
				x0, x1 := v.panX, v.panX+viewW
				train := solidX(&full, lb)
				if (lb.Label.Box.Max.X <= x0 || lb.Label.Box.Min.X >= x1) && (train < x0 || train > x1) {
					if lb.Label.Box.Max.X <= viewW {
						v.panX = 0
					} else {
						v.panX = lb.Label.Box.Min.X - 20
					}
				}
			}
		}
	}
	v.scroll = max(0, min(v.scroll, full.Height-viewH))
	v.panX = max(0, min(v.panX, full.Width-viewW))
	targetCenterY := max(0, (viewH-full.Height)/2)
	frameMotion := v.motion.step(gtx, f.Graph, &full, viewW, viewH, v.Messages, targetCenterY)
	if full.Height <= viewH && v.scroll == 0 && !frameMotion.moving {
		v.d = full
	} else {
		visTop := max(0, v.scroll-frameMotion.centerY)
		visBot := max(1, v.scroll-frameMotion.centerY+viewH)
		if frameMotion.moving {
			visTop = max(0, visTop-2*graph.Pitch)
			visBot += 2 * graph.Pitch
		}
		v.d = full.Clip(visTop, visBot)
	}
	frameMotion.apply(&v.d)
	v.drawnH = frameMotion.height
	v.trainX = frameMotion.trainX
	v.clock = clockDelta(gtx.Now, f.Now)
	var ox float32
	if v.d.Width <= viewW {
		visLeft := float32(12)
		if v.Messages == graph.MessagesOff {
			visLeft = max(0, v.d.StageX(graph.StageClaimed)-26)
		} else if len(v.d.Nodes) > 0 {
			visLeft = v.d.Nodes[0].Box.Min.X
		}
		visRight := min(v.d.Width, v.d.StageX(graph.StageMerged)+24)
		ox = viewW/2 - (visLeft+visRight)/2
		ox = max(0, min(ox, viewW-visRight-12))
	} else {
		ox = -v.panX
	}
	oy := frameMotion.centerY - v.scroll
	v.origin = image.Pt(int(math.Round(float64(ox*px))), v.mapRect.Min.Y+int(math.Round(float64(oy*px))))
	if d := nextClockTick(f.Graph, v.clock); d > 0 {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(d)})
	}
	if v.Messages != graph.MessagesOff {
		msgNow := f.Now
		if gtx.Now.After(msgNow) {
			msgNow = gtx.Now
		}
		if d := nextChange(f.Messages, v.Messages, msgNow); d > 0 {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(d)})
		}
	}

	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: size}.Op())
	// The view takes the keyboard on a press anywhere in it.
	a := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, v)
	a.Pop()

	if v.inside {
		res.Hover = v.d.Hit(v.at(v.pointer))
	}
	over := ""
	if res.Hover.Kind == graph.HitLane {
		over = res.Hover.Lane.ID
	}
	if wake := v.hover.Step(gtx.Now, over); !wake.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: wake})
	}

	cl := clip.Rect(v.mapRect).Push(gtx.Ops)
	a = clip.Rect(v.mapRect).Push(gtx.Ops)
	event.Op(gtx.Ops, &v.mapRect)
	if res.Hover.Kind == graph.HitLane && !res.Hover.Lane.Queued {
		pointer.CursorPointer.Add(gtx.Ops)
	}
	a.Pop()
	off := op.Offset(v.origin).Push(gtx.Ops)
	v.drawMap(gtx, th, f)
	off.Pop()
	cl.Pop()

	v.drawLegend(gtx, th, f, image.Rect(0, mapBot, mapW, max(mapBot, size.Y-tick)))
	v.drawStatus(gtx, th, f, image.Rect(0, max(mapBot, size.Y-tick), mapW, size.Y))
	if inspecting {
		a, visible := v.drawInspector(gtx, th, f, sel, base, image.Rect(mapW, top, size.X, size.Y))
		res.AnswersVisible = visible && v.armed
		if a.Kind != ActNone {
			res.Act = a
		}
	}
	if compH > 0 {
		v.drawCompanyRow(gtx, th, f, image.Rect(0, bar, size.X, top))
	}
	v.drawHeader(gtx, th, f, image.Rect(0, 0, size.X, bar))
	if id := v.hover.Shown(); id != "" {
		v.drawCard(gtx, th, f, id)
	}
	v.drawZoom(gtx, th, f, size)
	v.answers = res.AnswersVisible
	return res
}

// at is the diagram point under view pixel p.
func (v *View) at(p image.Point) graph.Point {
	return graph.Point{X: float32(p.X-v.origin.X) / v.px, Y: float32(p.Y-v.origin.Y) / v.px}
}

// clockDelta is how far now moved past frameNow, clamped at zero.
func clockDelta(now, frameNow time.Time) time.Duration {
	if now.IsZero() || frameNow.IsZero() || !now.After(frameNow) {
		return 0
	}
	return now.Sub(frameNow)
}

// runningClock reports whether l's total elapsed minutes are still ticking.
func runningClock(l *graph.Lane) bool {
	return !l.Queued && !l.Start.IsZero() && l.Stage != graph.StageMerged &&
		l.State != model.LaneDone && l.State != model.LaneMerged
}

// stateClockRunning reports whether l's time in its current state is ticking.
func stateClockRunning(l *graph.Lane) bool {
	return !l.Queued && l.Stage != graph.StageMerged &&
		l.State != model.LaneDone && l.State != model.LaneMerged &&
		(!l.StateSince.IsZero() || !l.Start.IsZero() || l.StateFor > 0)
}

// laneElapsed is l's total elapsed time with any clock advance past f.Now applied.
func laneElapsed(l *graph.Lane, delta time.Duration) time.Duration {
	if delta > 0 && runningClock(l) {
		return l.Elapsed + delta
	}
	return l.Elapsed
}

// laneStateFor is how long l has been in its current state with delta applied.
func laneStateFor(l *graph.Lane, delta time.Duration) time.Duration {
	if l.Queued || l.Stage == graph.StageMerged {
		return 0
	}
	base := l.StateFor
	if base == 0 && l.StateSince.IsZero() && !l.Start.IsZero() {
		base = l.Elapsed
	}
	if delta > 0 && stateClockRunning(l) {
		return base + delta
	}
	return base
}

// nextClockTick is how long until any running lane's minute display advances
// (either total elapsed or time in current state), always in (0, time.Minute],
// or 0 when no lane's clock is running.
func nextClockTick(g graph.Graph, delta time.Duration) time.Duration {
	var next time.Duration
	consider := func(d time.Duration) {
		rem := time.Minute - d%time.Minute
		if rem <= 0 {
			rem = time.Minute
		}
		if next == 0 || rem < next {
			next = rem
		}
	}
	for _, l := range g.Lanes() {
		if runningClock(l) {
			consider(laneElapsed(l, delta))
		}
		if stateClockRunning(l) {
			consider(laneStateFor(l, delta))
		}
	}
	return next
}

// nextChange is how long until an arrow of msgs changes at now: it turns
// grey 10 minutes after its last message, and Live drops it after
// LiveWindow. Zero means none will.
func nextChange(msgs []graph.Message, mode graph.Messages, now time.Time) time.Duration {
	var next time.Duration
	for _, m := range msgs {
		if !m.Delivered {
			continue
		}
		for _, d := range []time.Duration{10 * time.Minute, graph.LiveWindow} {
			if d == graph.LiveWindow && mode != graph.MessagesLive {
				continue
			}
			if left := m.At.Add(d).Sub(now); left > 0 && (next == 0 || left < next) {
				next = left
			}
		}
	}
	return next
}

// Step moves the selection to the next worker (dir 1) or the one before
// (dir -1), scrolls it into view on the next frame and returns it; ""
// when there is none. Timeline goes in map order and skips queued lanes;
// Triage goes in list order, queued tasks included.
func (v *View) Step(g graph.Graph, dir int) string {
	ids := v.order(g)
	if len(ids) == 0 {
		return ""
	}
	i := slices.Index(ids, v.Selected)
	switch {
	case i < 0 && dir < 0:
		i = len(ids) - 1
	case i < 0:
		i = 0
	default:
		i = max(0, min(len(ids)-1, i+dir))
	}
	v.Selected, v.reveal, v.tri.reveal = ids[i], true, true
	return ids[i]
}

// order is the lane ids j and k step through in the shown view.
func (v *View) order(g graph.Graph) []string {
	if v.Mode == ModeTriage {
		return triageOrder(g, v.clock)
	}
	var ids []string
	for _, l := range g.Lanes() {
		if !l.Queued {
			ids = append(ids, l.ID)
		}
	}
	return ids
}

// input reads the frame's pointer and key events and returns the lane a
// click or a key selected, what a key asked of the selected worker, and
// whether Esc or F closes the view.
func (v *View) input(gtx layout.Context, f Frame) (picked string, act Act, closing bool) {
	g := f.Graph
	sel0 := v.Selected
	v.filterKeys(gtx)
	if f.Covered {
		v.focused = false // take the keyboard back once the cover goes
	} else if !v.focused {
		// Fleet takes the keyboard when it opens, so its first M is its own.
		v.focused = true
		gtx.Execute(key.FocusCmd{Tag: v})
	}
	px := gtx.Metric.PxPerDp
	maxScroll := int(max(0, v.d.Height*px-float32(v.mapRect.Dy())))
	cur := int(v.scroll * px)
	maxPan := int(max(0, v.d.Width*px-float32(v.mapRect.Dx())))
	curX := int(v.panX * px)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &v.mapRect,
			Kinds:   pointer.Move | pointer.Press | pointer.Release | pointer.Cancel | pointer.Leave | pointer.Enter | pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -curX, Max: maxPan - curX},
			ScrollY: pointer.ScrollRange{Min: -cur, Max: maxScroll - cur}})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		p := e.Position.Round()
		switch e.Kind {
		case pointer.Leave:
			v.inside = false
		case pointer.Move, pointer.Enter:
			v.inside, v.pointer = true, p
		case pointer.Scroll:
			// The platform turns Shift+wheel into X.
			v.scroll += e.Scroll.Y / px
			v.panX += e.Scroll.X / px
			v.hover.Dismiss()
		case pointer.Press:
			v.inside, v.pointer, v.down = true, p, ""
			gtx.Execute(key.FocusCmd{Tag: v})
			if e.Buttons == pointer.ButtonPrimary || e.Source == pointer.Touch {
				v.down = v.workerAt(p)
			}
		case pointer.Release:
			// The map keeps a press's release outside it, over the bar or ticker.
			if id := v.workerAt(p); id != "" && id == v.down && p.In(v.mapRect) {
				v.Selected, picked = id, id
			}
			v.down = ""
		case pointer.Cancel:
			v.down = ""
		}
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: v, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok && !gtx.Focused(v) {
			gtx.Execute(key.FocusCmd{Tag: v})
		}
	}
	filters := []event.Filter{key.FocusFilter{Target: v}, key.Filter{Focus: v, Name: "M"}, key.Filter{Focus: v, Name: "F"},
		key.Filter{Focus: v, Name: key.NameUpArrow}, key.Filter{Focus: v, Name: key.NameDownArrow},
		key.Filter{Focus: v, Name: key.NameReturn}, key.Filter{Focus: v, Name: key.NameEnter}, key.Filter{Focus: v, Name: key.NameSpace}}
	for _, k := range []key.Name{"J", "K", "V", "N", "Y", "D", "B", "S", "/"} {
		filters = append(filters, key.Filter{Focus: v, Name: k})
	}
	if f.Covered {
		filters = filters[:1]
	} else {
		// Esc reaches the view wherever the keyboard is, as the board's.
		filters = append(filters, key.Filter{Name: key.NameEscape})
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			break
		}
		if fe, ok := ev.(key.FocusEvent); ok && fe.Focus {
			// A click on a row, the map or the background took the
			// keyboard from the filter field.
			v.tri.filtering = false
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press || e.Modifiers != 0 {
			continue
		}
		switch e.Name {
		case "M":
			v.Toggle()
		case "F":
			closing = true
		case "V":
			v.SetMode(ModeTriage + ModeTimeline - v.Mode)
		case "N":
			if id := nextAsking(g, v.order(g), v.Selected); id != "" {
				v.Selected, picked = id, id
				v.reveal, v.tri.reveal = true, true
			}
		case "/":
			v.openFilter(gtx)
		case "Y", "D":
			if v.Selected == sel0 && v.armed && v.canAnswer(g) {
				for i, o := range f.Inspect.Options {
					if o.Approval && !o.Disabled && o.Allow == (e.Name == "Y") {
						act = Act{Kind: ActAnswer, Option: i, Keyed: true}
						break
					}
				}
			}
		case "B", "S":
			if so := f.Inspect.SignOff; v.Selected == sel0 && so != nil && so.Open {
				act.Kind = ActBuild
				if e.Name == "S" {
					act.Kind = ActSendBack
				}
			}
		case key.NameEscape:
			// The zoomed screenshot first, then the open menu, then the
			// confirm row, then the filter, then the inspector, then the view.
			_, _, inspecting := v.selected(g)
			switch {
			case v.tri.zoom > 0:
				v.tri.zoom = 0
			case v.scopeOpen:
				v.scopeOpen = false
				v.scopeMenu.Close(gtx)
			case v.ddOpen:
				v.ddOpen = false
				v.dd.Close(gtx)
			case v.insp.open:
				v.insp.open = false
				v.insp.dd.Close(gtx)
			case v.insp.pick != "":
				v.insp.pick = ""
			case v.tri.filtering || strings.TrimSpace(v.Filter) != "":
				v.closeFilter(gtx)
			case inspecting:
				v.closeInspector()
			default:
				closing = true
			}
		case key.NameUpArrow, "K":
			picked = v.Step(g, -1)
		case key.NameDownArrow, "J":
			picked = v.Step(g, 1)
		case key.NameReturn, key.NameEnter:
			if l, _, ok := v.selected(g); ok && l.Workspace != "" {
				act.Kind = ActShow
			}
		case key.NameSpace:
			if l, _, ok := v.selected(g); ok && l.Workspace != "" {
				act.Kind = ActPeek
			}
		}
	}
	if act.Kind != ActNone {
		act.Lane = v.Selected
	}
	for v.ddBtn.Clicked(gtx) {
		v.ddOpen = !v.ddOpen
		if v.ddOpen {
			v.scopeOpen = false
			v.scopeMenu.Close(gtx)
			v.dd.Open(gtx.Now)
		} else {
			v.dd.Close(gtx)
		}
	}
	return picked, act, closing
}

// selected is the selected lane, a worker on the map or, in Triage, a
// queued task too, with its repo's base; false when none is.
func (v *View) selected(g graph.Graph) (*graph.Lane, string, bool) {
	if v.Selected == "" {
		return nil, "", false
	}
	if v.Mode == ModeTriage {
		l, base := findLane(g, v.Selected)
		return l, base, l != nil
	}
	for _, r := range g.Repos {
		for _, gr := range r.Groups {
			for _, l := range gr.Lanes {
				if l.ID == v.Selected && !l.Queued {
					return l, r.Base, true
				}
			}
		}
	}
	return nil, "", false
}

// workerAt is the worker lane under view pixel p, "" for none or a queued
// lane.
func (v *View) workerAt(p image.Point) string {
	if h := v.d.Hit(v.at(p)); h.Kind == graph.HitLane && !h.Lane.Queued {
		return h.Lane.ID
	}
	return ""
}

// measure returns the width in dp of a label's part as drawn: a part with
// no space (a ticket, a branch) in the mono face at Small, the rest in the
// UI face at Body, medium, as titles are drawn. Widths are kept until the scale or the
// text size changes, and dropped a frame after the map stops showing them.
func (v *View) measure(gtx layout.Context, th *theme.Theme) func(string) float32 {
	key := [2]float32{gtx.Metric.PxPerDp, float32(th.TextSize)}
	if v.widths == nil || v.widthKey != key {
		v.widths, v.oldWidths, v.widthKey = map[string]float32{}, map[string]float32{}, key
	}
	v.widths, v.oldWidths = v.oldWidths, v.widths
	clear(v.widths)
	return func(s string) float32 {
		if w, ok := v.widths[s]; ok {
			return w
		}
		if w, ok := v.oldWidths[s]; ok {
			v.widths[s] = w
			return w
		}
		f, size := th.UIFont, theme.Body
		f.Weight = font.Medium
		if !strings.ContainsRune(s, ' ') {
			f, size = th.MonoFont, theme.Small
		}
		var ops op.Ops
		g := gtx
		g.Ops = &ops
		g.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
		d := widget.Label{MaxLines: 1}.Layout(g, th.Shaper, f, th.Sp(size), s, op.CallOp{})
		w := float32(d.Size.X) / gtx.Metric.PxPerDp
		v.widths[s] = w
		return w
	}
}

// mapMotion eases the map's vertical centering, each row's Y position, and
// each worker head's X position on stage changes with anim.Slide, snapping on
// the first frame, on a resize, or after a scope/messages switch.
type mapMotion struct {
	placed  bool
	viewW   float32
	viewH   float32
	msgs    graph.Messages
	centerY anim.Value
	height  anim.Value
	laneY   map[string]anim.Value
	trainX  map[string]anim.Value
	ringY   map[string]anim.Value
	hdrY    map[string]anim.Value
	railY0  map[string]anim.Value
	railY1  map[string]anim.Value
	nodeY   map[string]anim.Value
}

func (m *mapMotion) reset() {
	*m = mapMotion{}
}

type motionFrame struct {
	centerY float32
	height  float32
	moving  bool
	laneDY  map[string]float32
	trainX  map[string]float32
	ringDY  map[*graph.Ring]float32
	hdrDY   map[float32]float32
	railDY0 []float32
	railDY1 []float32
	nodeDY  map[string]float32
}

func (m *mapMotion) step(gtx layout.Context, g graph.Graph, full *graph.Diagram, viewW, viewH float32, msgs graph.Messages, targetCenterY float32) motionFrame {
	now := gtx.Now
	snapCenter := !m.placed || m.viewH != viewH
	snapRows := !m.placed
	snapX := !m.placed || m.viewW != viewW || m.msgs != msgs
	if snapCenter {
		m.centerY = anim.Value{From: targetCenterY, To: targetCenterY, Start: now}
		m.height = anim.Value{From: full.Height, To: full.Height, Start: now}
	} else {
		m.centerY.Set(now, targetCenterY, anim.Slide)
		m.height.Set(now, full.Height, anim.Slide)
	}
	curCenterY, runCenter := m.centerY.Eval(now)
	curHeight, runHeight := m.height.Eval(now)
	moving := runCenter || runHeight

	ease := func(prev map[string]anim.Value, k string, target float32) (anim.Value, float32) {
		var av anim.Value
		if old, ok := prev[k]; ok && !snapRows {
			av = old
			av.Set(now, target, anim.Slide)
		} else {
			av = anim.Value{From: target, To: target, Start: now}
		}
		v, r := av.Eval(now)
		if r {
			moving = true
		}
		return av, v - target
	}

	nextLane := make(map[string]anim.Value, len(full.Lanes))
	laneDY := make(map[string]float32, len(full.Lanes))
	nextTrain := make(map[string]anim.Value, len(full.Lanes))
	var trainX map[string]float32
	for _, lb := range full.Lanes {
		av, dy := ease(m.laneY, lb.Lane.ID, lb.Y)
		nextLane[lb.Lane.ID] = av
		if dy != 0 {
			laneDY[lb.Lane.ID] = dy
		}
		if tx, ok := TrainX(full, lb); ok {
			var tv anim.Value
			if old, ok := m.trainX[lb.Lane.ID]; ok && !snapX {
				tv = old
				tv.Set(now, tx, anim.Slide)
			} else {
				tv = anim.Value{From: tx, To: tx, Start: now}
			}
			curX, runX := tv.Eval(now)
			if runX {
				moving = true
			}
			if curX != tx {
				if trainX == nil {
					trainX = map[string]float32{}
				}
				trainX[lb.Lane.ID] = curX
			}
			nextTrain[lb.Lane.ID] = tv
		}
	}
	m.laneY = nextLane
	m.trainX = nextTrain

	ringKeys := map[*graph.Ring]string{}
	hdrKeys := make([]string, 0, len(full.Headers))
	seenRepo := map[string]int{}
	for _, r := range g.Repos {
		rc := seenRepo[r.Root]
		seenRepo[r.Root] = rc + 1
		rp := r.Root
		if rc > 0 {
			rp += "\x00" + strconv.Itoa(rc)
		}
		seenGroup := map[string]int{}
		for _, gr := range r.Groups {
			gc := seenGroup[gr.Name]
			seenGroup[gr.Name] = gc + 1
			gk := rp + "\x00" + gr.Name
			if gc > 0 {
				gk += "\x00" + strconv.Itoa(gc)
			}
			hdrKeys = append(hdrKeys, gk)
			if gr.Ring != nil && gr.Ring.Group {
				ringKeys[gr.Ring] = gk + "\x00g"
			}
			for _, l := range gr.Lanes {
				if l.Land == graph.LandOwn && l.Ring != nil {
					ringKeys[l.Ring] = rp + "\x00l:" + l.ID
				}
			}
		}
	}
	nextRing := make(map[string]anim.Value, len(full.Rings))
	ringDY := make(map[*graph.Ring]float32, len(full.Rings))
	for i, rb := range full.Rings {
		k := ringKeys[rb.Ring]
		if k == "" {
			k = "r:" + rb.Ring.Branch + "\x00" + strconv.Itoa(i)
		}
		av, dy := ease(m.ringY, k, rb.At.Y)
		nextRing[k] = av
		if dy != 0 {
			ringDY[rb.Ring] = dy
		}
	}
	m.ringY = nextRing

	nextHdr := make(map[string]anim.Value, len(full.Headers))
	hdrDY := make(map[float32]float32, len(full.Headers))
	for i, h := range full.Headers {
		k := h.Text + "\x00" + strconv.Itoa(i)
		if i < len(hdrKeys) {
			k = hdrKeys[i]
		}
		av, dy := ease(m.hdrY, k, h.At.Y)
		nextHdr[k] = av
		if dy != 0 {
			hdrDY[h.At.Y] = dy
		}
	}
	m.hdrY = nextHdr

	nextRailY0 := make(map[string]anim.Value, len(full.Rails))
	nextRailY1 := make(map[string]anim.Value, len(full.Rails))
	railDY0 := make([]float32, len(full.Rails))
	railDY1 := make([]float32, len(full.Rails))
	for i, r := range full.Rails {
		k := r.Root
		if k == "" {
			k = strconv.Itoa(i)
		}
		av0, dy0 := ease(m.railY0, k, r.Y0)
		av1, dy1 := ease(m.railY1, k, r.Y1)
		nextRailY0[k], nextRailY1[k] = av0, av1
		railDY0[i], railDY1[i] = dy0, dy1
	}
	m.railY0, m.railY1 = nextRailY0, nextRailY1

	nextNode := make(map[string]anim.Value, len(full.Nodes))
	nodeDY := make(map[string]float32, len(full.Nodes))
	for _, n := range full.Nodes {
		av, dy := ease(m.nodeY, n.ID, n.At.Y)
		nextNode[n.ID] = av
		if dy != 0 {
			nodeDY[n.ID] = dy
		}
	}
	m.nodeY = nextNode

	m.placed, m.viewW, m.viewH, m.msgs = true, viewW, viewH, msgs
	if moving {
		gtx.Execute(op.InvalidateCmd{})
	}
	return motionFrame{
		centerY: curCenterY, height: curHeight, moving: moving,
		laneDY: laneDY, trainX: trainX, ringDY: ringDY, hdrDY: hdrDY,
		railDY0: railDY0, railDY1: railDY1, nodeDY: nodeDY,
	}
}

func (mf motionFrame) apply(d *graph.Diagram) {
	if !mf.moving {
		return
	}
	shiftRect := func(r *graph.Rect, dy float32) {
		r.Min.Y += dy
		r.Max.Y += dy
	}
	for i := range d.Lanes {
		lb := &d.Lanes[i]
		dy := mf.laneDY[lb.Lane.ID]
		rdy := float32(0)
		if lb.Lane.Land == graph.LandGroup && lb.Lane.Ring != nil {
			rdy = mf.ringDY[lb.Lane.Ring]
		}
		if dy == 0 && rdy == 0 {
			continue
		}
		lb.Y += dy
		shiftRect(&lb.Label.Box, dy)
		if lb.Lane.Queued {
			shiftRect(&lb.Wait, dy)
		}
		shiftRect(&lb.Hit, dy)
		for j := range lb.Path {
			if lb.Lane.Land == graph.LandGroup && lb.Lane.Ring != nil && j == len(lb.Path)-1 {
				lb.Path[j].Y += rdy
			} else {
				lb.Path[j].Y += dy
			}
		}
	}
	for i := range d.Rings {
		rb := &d.Rings[i]
		dy := mf.ringDY[rb.Ring]
		udy := float32(0)
		if rb.HasBar && rb.Ring.Under != nil {
			udy = mf.ringDY[rb.Ring.Under]
		}
		if dy == 0 && udy == 0 {
			continue
		}
		rb.At.Y += dy
		shiftRect(&rb.Label, dy)
		shiftRect(&rb.Hit, dy)
		for j := range rb.Tail {
			rb.Tail[j].Y += dy
		}
		if rb.HasBar {
			rb.Bar[0].Y += udy
			rb.Bar[1].Y += dy
		}
	}
	for i := range d.Headers {
		h := &d.Headers[i]
		if dy := mf.hdrDY[h.At.Y]; dy != 0 {
			h.At.Y += dy
			shiftRect(&h.Box, dy)
			h.Floor += dy
		}
	}
	for i := range d.Rails {
		if i < len(mf.railDY0) && mf.railDY0[i] != 0 {
			d.Rails[i].Y0 += mf.railDY0[i]
			d.Rails[i].Label.Y += mf.railDY0[i]
		}
		if i < len(mf.railDY1) && mf.railDY1[i] != 0 {
			d.Rails[i].Y1 += mf.railDY1[i]
		}
	}
	for i := range d.Nodes {
		n := &d.Nodes[i]
		if dy := mf.nodeDY[n.ID]; dy != 0 {
			n.At.Y += dy
			shiftRect(&n.Box, dy)
		}
	}
}
