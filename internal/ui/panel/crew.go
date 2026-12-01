package panel

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	gioevent "gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// CrewActionKind identifies a user interaction triggered inside the Crew tab.
type CrewActionKind uint8

const (
	CrewSend       CrewActionKind = iota // send free text through proto.Send or ChatSend
	CrewAnswer                           // click an approval, menu, or single-choice answer button
	CrewFormAnswer                       // click a button on a waiting pitwall form
	CrewOpen                             // jump to the worker tab (or open a multi-field form)
	CrewKill                             // kill the worker tab after confirmation
)

// CrewAction is one action emitted by the Crew tab for the window to execute.
type CrewAction struct {
	Kind         CrewActionKind
	WorkspaceID  string
	PaneID       string
	ChatID       string
	Text         string // message, menu button label, or 1-based option digit
	At           int64  // Activity.UpdatedAt.UnixNano() for menu or approval answers
	Menu         bool   // option came from an interactive TUI menu (proto.Press)
	Approval     bool   // Allow or Deny on a pending approval (proto.Answer)
	Allow        bool   // true for Allow, false for Deny
	FormID       string // waiting pitwall form ID for CrewFormAnswer
	FormButtonID string // clicked form button ID
	FormCancel   bool   // true when the clicked form button cancels
}

type (
	crewOption      = crew.Option
	laneSeg         = crew.Seg
	crewItem        = crew.Item
	crewLegendEntry = crew.LegendEntry
)

const (
	finishedSubagentWindow = crew.FinishedSubagentWindow
	finishedSubagentGrace  = crew.FinishedSubagentGrace
	crewTrackTipDelay      = 250 * time.Millisecond
)

// laneUI holds per-lane interactive widgets across frames, keyed by lane key.
type laneUI struct {
	btn          widget.Clickable
	trackTag     int
	trackHover   bool
	trackX       float32
	hoverCache   trackHoverCache
	summaryCache crew.SummaryCache
	open         bool
	autoOpened   bool  // opened automatically for needs-you
	askAt        int64 // Activity.UpdatedAt.UnixNano() of the needs-you state
	optBtn       []widget.Clickable
	ed           widget.Editor
	sendBtn      widget.Clickable
	openBtn      widget.Clickable
	killBtn      widget.Clickable
	killYesBtn   widget.Clickable
	killNoBtn    widget.Clickable
	confirmKill  bool
	feedback     string
	feedbackErr  bool
	feedbackAt   time.Time
}

func crewNextExpiry(items []crewItem, now time.Time) time.Time { return crew.NextExpiry(items, now) }
func buildCrewItems(in *Input) []crewItem                      { return crew.BuildItems(in.Workers, in.Feed, in.Now) }
func buildLaneSegments(history []model.WorkerEvent, fallback model.LaneState, fallbackStart, axisStart, now time.Time) ([]laneSeg, float32, bool) {
	return crew.BuildSegments(history, fallback, fallbackStart, axisStart, now)
}
func axisSpan(earliest, now time.Time) (time.Duration, []string) { return crew.AxisSpan(earliest, now) }
func questionOptions(w *Worker, canAnswer, canPress bool) []crewOption {
	return crew.QuestionOptions(w, canAnswer, canPress, remote.Answerable)
}
func questionText(w *Worker) string { return crew.QuestionText(w) }
func needsPhrase(w *Worker) string  { return crew.NeedsPhrase(w) }
func crewAxisEarliest(items []crewItem, now time.Time) time.Time {
	return crew.AxisEarliest(items, now)
}
func isWorkingLane(it crewItem) bool            { return crew.IsWorkingLane(it) }
func laneStatusLabel(st model.LaneState) string { return crew.StatusLabel(st) }
func crewLegendEntries(items []crewItem, segsByItem [][]laneSeg, mergedByItem []bool) []crewLegendEntry {
	return crew.LegendEntries(items, segsByItem, mergedByItem)
}

func (p *Panel) laneState(key string) *laneUI {
	if p.crew == nil {
		p.crew = map[string]*laneUI{}
	}
	l := p.crew[key]
	if l == nil {
		l = &laneUI{}
		l.ed.SingleLine = true
		l.ed.Submit = true
		p.crew[key] = l
	}
	return l
}

// crewUpdate processes clicks, editor submissions, auto-open of needs-you
// lanes, and records which worker panes need live screen frames.
func (p *Panel) crewUpdate(gtx layout.Context, in *Input, items []crewItem) {
	p.editing = false
	p.openPanes = p.openPanes[:0]
	p.openWorkers = p.openWorkers[:0]
	live := make(map[string]bool, len(items))
	for _, it := range items {
		live[it.Key] = true
		lu := p.laneState(it.Key)

		if it.Worker != nil && it.State == model.LaneNeedsYou {
			var askAt int64
			if it.Worker.Activity != nil {
				askAt = it.Worker.Activity.UpdatedAt.UnixNano()
			}
			if !lu.autoOpened || lu.askAt != askAt {
				lu.open = true
				lu.autoOpened = true
				lu.askAt = askAt
			}
		} else if lu.autoOpened {
			lu.open = false
			lu.autoOpened = false
			lu.askAt = 0
		}

		for lu.btn.Clicked(gtx) {
			lu.open = !lu.open
			lu.confirmKill = false
			if it.Worker == nil || it.State != model.LaneNeedsYou {
				lu.autoOpened = false
			}
		}

		if it.Worker == nil {
			continue
		}
		w := it.Worker
		if lu.open || it.State == model.LaneNeedsYou {
			if w.PaneID != "" {
				p.openPanes = append(p.openPanes, w.PaneID)
			}
		}
		if lu.open && it.State != model.LaneNeedsYou {
			p.openWorkers = append(p.openWorkers, w.ID)
		}
		if !lu.open {
			continue
		}

		if it.State == model.LaneNeedsYou {
			opts := questionOptions(w, in.CanAnswer, in.CanPress)
			for len(lu.optBtn) < len(opts) {
				lu.optBtn = append(lu.optBtn, widget.Clickable{})
			}
			var actAt int64
			if w.Activity != nil {
				actAt = w.Activity.UpdatedAt.UnixNano()
			}
			for i, o := range opts {
				for lu.optBtn[i].Clicked(gtx) {
					if o.Disabled {
						continue
					}
					lu.feedback, lu.feedbackErr, lu.feedbackAt = "", false, time.Time{}
					if o.FormID != "" {
						p.actions = append(p.actions, CrewAction{
							Kind:         CrewFormAnswer,
							WorkspaceID:  w.ID,
							PaneID:       w.PaneID,
							ChatID:       w.ChatID,
							FormID:       o.FormID,
							FormButtonID: o.FormButtonID,
							FormCancel:   o.FormCancel,
						})
						continue
					}
					p.actions = append(p.actions, CrewAction{
						Kind:        CrewAnswer,
						WorkspaceID: w.ID,
						PaneID:      w.PaneID,
						ChatID:      w.ChatID,
						Text:        o.SendText,
						At:          actAt,
						Menu:        o.Menu,
						Approval:    o.Approval,
						Allow:       o.Allow,
					})
				}
			}
		}

		isApproval := w.Activity != nil && w.Activity.State == model.StatePendingApproval
		if it.State != model.LaneNeedsYou || (w.FormID == "" && !isApproval) {
			submit := false
			for {
				ev, ok := lu.ed.Update(gtx)
				if !ok {
					break
				}
				if _, ok := ev.(widget.SubmitEvent); ok {
					submit = true
				}
			}
			for lu.sendBtn.Clicked(gtx) {
				submit = true
			}
			if submit {
				if txt := strings.TrimSpace(lu.ed.Text()); txt != "" {
					lu.ed.SetText("")
					lu.feedback, lu.feedbackErr, lu.feedbackAt = "", false, time.Time{}
					p.actions = append(p.actions, CrewAction{
						Kind:        CrewSend,
						WorkspaceID: w.ID,
						PaneID:      w.PaneID,
						ChatID:      w.ChatID,
						Text:        txt,
					})
				}
			}
		}

		if gtx.Focused(&lu.ed) {
			p.editing = true
			for {
				ev, ok := gtx.Event(key.Filter{Focus: &lu.ed, Name: key.NameEscape})
				if !ok {
					break
				}
				if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
					p.editing = false
					gtx.Execute(key.FocusCmd{Tag: nil})
				}
			}
		}

		for lu.openBtn.Clicked(gtx) {
			p.actions = append(p.actions, CrewAction{
				Kind:        CrewOpen,
				WorkspaceID: w.ID,
				PaneID:      w.PaneID,
				ChatID:      w.ChatID,
			})
		}
		for lu.killBtn.Clicked(gtx) {
			lu.confirmKill = true
		}
		for lu.killNoBtn.Clicked(gtx) {
			lu.confirmKill = false
		}
		for lu.killYesBtn.Clicked(gtx) {
			lu.confirmKill = false
			p.actions = append(p.actions, CrewAction{
				Kind:        CrewKill,
				WorkspaceID: w.ID,
				PaneID:      w.PaneID,
				ChatID:      w.ChatID,
			})
		}
	}
	for k := range p.crew {
		if !live[k] {
			delete(p.crew, k)
		}
	}
}

// --- Crew drawing ---

func (d *drawer) crew() []layout.Widget {
	if len(d.crewItems) == 0 {
		b := crewEmptyBlank
		return []layout.Widget{d.blank(&b)}
	}
	items := d.crewItems
	now := d.in.Now

	var needs []*Worker
	for _, it := range items {
		if it.Worker != nil && it.State == model.LaneNeedsYou {
			needs = append(needs, it.Worker)
		}
	}
	span, ticks := axisSpan(crewAxisEarliest(items, now), now)
	axisStart := now.Add(-span)

	var out []layout.Widget
	if len(needs) > 0 {
		out = append(out, d.needsBanner(needs))
	}
	out = append(out, d.crewAxis(ticks))
	workers, subagents := crew.SplitSections(items)
	showHeaders := len(workers) > 0 && len(subagents) > 0
	segsByItem := make([][]laneSeg, len(items))
	mergedByItem := make([]bool, len(items))
	for i, it := range items {
		if showHeaders {
			switch i {
			case 0:
				out = append(out, d.crewSectionHeader("Workers", len(workers), false))
			case len(workers):
				out = append(out, d.crewSectionHeader("Subagents", len(subagents), true))
			}
		}
		segs, mergedPos, hasMerged := buildLaneSegments(it.History, it.State, it.Start, axisStart, now)
		segsByItem[i] = segs
		mergedByItem[i] = hasMerged
		// listIdx is this lane's index in d.items(), which prepends space(12).
		listIdx := 1 + len(out)
		out = append(out, d.crewLaneItem(it, segs, mergedPos, hasMerged, listIdx, now))
	}
	if entries := crewLegendEntries(items, segsByItem, mergedByItem); len(entries) > 0 {
		out = append(out, d.crewLegend(entries))
	}
	return out
}

// crewSectionHeader draws a quiet section divider matching the sidebar's
// machine header: muted label on the left, a hairline filling the room, and
// the section count on the right.
func (d *drawer) crewSectionHeader(title string, count int, topGap bool) layout.Widget {
	top := unit.Dp(4)
	if topGap {
		top = unit.Dp(10)
	}
	return pad(top, 2, 4, 6, func(gtx layout.Context) layout.Dimensions {
		return rowMid(gtx,
			part{w: d.text(semibold(d.th.UIFont), d.th.Sp(theme.Small), d.th.Readable(d.th.Muted, d.c.bg), title, 1)},
			part{gap: gtx.Dp(7), flex: true, w: func(gtx layout.Context) layout.Dimensions {
				w, m, lw := gtx.Constraints.Max.X, gtx.Dp(2), max(gtx.Dp(1), 1)
				paint.FillShape(gtx.Ops, theme.Mix(d.c.bg, d.c.fg, 0.09), clip.Rect{Min: image.Pt(m, 0), Max: image.Pt(max(w-m, m), lw)}.Op())
				return layout.Dimensions{Size: image.Pt(w, lw)}
			}},
			part{gap: gtx.Dp(7), w: d.text(d.th.UIFont, d.th.Sp(theme.Caption), d.th.Muted, strconv.Itoa(count), 1)},
		)
	})
}

func (d *drawer) needsBanner(needs []*Worker) layout.Widget {
	lead := fmt.Sprintf("%d needs you", len(needs))
	rest := " · " + needsPhrase(needs[0])
	bg := theme.Mix(d.c.bg, d.c.yellow, 0.08)
	dot := func(gtx layout.Context) layout.Dimensions {
		sz, halo := gtx.Dp(7), gtx.Dp(3)
		circle(gtx, image.Pt(-halo, -halo), sz+2*halo, theme.Mix(bg, d.c.yellow, 0.22))
		circle(gtx, image.Point{}, sz, d.c.yellow)
		return layout.Dimensions{Size: image.Pt(sz, sz)}
	}
	return pad(0, 0, 10, 0, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return boxed(gtx, layout.Inset{Top: 7, Bottom: 7, Left: 10, Right: 10}, func(gtx layout.Context) layout.Dimensions {
			return rowMid(gtx,
				part{w: dot},
				part{gap: gtx.Dp(8), w: d.text(medium(d.th.UIFont), d.th.Sp(theme.Small), d.c.fg, lead, 1)},
				part{flex: true, w: d.text(d.th.UIFont, d.th.Sp(theme.Small), d.c.yellow, rest, 1)},
			)
		}, func(sz image.Point) {
			rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), bg, theme.Mix(d.c.bg, d.c.yellow, 0.25))
		})
	})
}

func crewLabelWidth(gtx layout.Context) int {
	return min(gtx.Dp(156), gtx.Constraints.Max.X*44/100)
}

func (d *drawer) crewAxis(ticks []string) layout.Widget {
	return pad(0, 2, 4, 0, func(gtx layout.Context) layout.Dimensions {
		lw := crewLabelWidth(gtx)
		return row(gtx,
			part{w: fixed(lw, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: image.Pt(lw, 1)} })},
			part{flex: true, w: func(gtx layout.Context) layout.Dimensions {
				w := gtx.Constraints.Max.X
				n := len(ticks)
				if n == 0 {
					return layout.Dimensions{Size: image.Pt(w, 0)}
				}
				calls := make([]op.CallOp, n)
				dims := make([]layout.Dimensions, n)
				h := 0
				for i, lbl := range ticks {
					m := op.Record(gtx.Ops)
					dims[i] = label(gtx, d.th, d.th.MonoFont, unit.Sp(10), d.c.quiet, lbl, 1)
					calls[i] = m.Stop()
					h = max(h, dims[i].Size.Y)
				}
				// Place each tick at its true proportional x on [0, w] so labels
				// line up with the lane segments below, dropping intermediate
				// ticks only when their labels would crowd a neighbor.
				minGap := gtx.Dp(14)
				place := func(idxs []int) ([]int, bool) {
					xs := make([]int, len(idxs))
					last := len(idxs) - 1
					for k, idx := range idxs {
						dw := dims[idx].Size.X
						var px int
						switch {
						case k == 0:
							px = 0
						case k == last:
							px = max(0, w-dw)
						default:
							px = int(math.Round(float64(idx)/float64(n-1)*float64(w))) - dw/2
						}
						if k > 0 && px < xs[k-1]+dims[idxs[k-1]].Size.X+minGap {
							return nil, false
						}
						xs[k] = px
					}
					return xs, true
				}
				all := make([]int, n)
				for i := range n {
					all[i] = i
				}
				cands := [][]int{all}
				if n > 3 && (n-1)%2 == 0 {
					cands = append(cands, []int{0, (n - 1) / 2, n - 1})
				}
				if n > 2 {
					cands = append(cands, []int{0, n - 1})
				}
				var chosen, xs []int
				for _, cand := range cands {
					if pos, ok := place(cand); ok {
						chosen, xs = cand, pos
						break
					}
				}
				if len(chosen) == 0 {
					if n == 1 {
						chosen, xs = []int{0}, []int{0}
					} else {
						chosen = []int{0, n - 1}
						xs = []int{0, max(0, w-dims[n-1].Size.X)}
					}
				}
				for k, idx := range chosen {
					o := op.Offset(image.Pt(xs[k], 0)).Push(gtx.Ops)
					calls[idx].Add(gtx.Ops)
					o.Pop()
				}
				return layout.Dimensions{Size: image.Pt(w, h)}
			}},
		)
	})
}

func (d *drawer) crewLaneItem(it crewItem, segs []laneSeg, mergedPos float32, hasMerged bool, listIdx int, now time.Time) layout.Widget {
	lu := d.p.laneState(it.Key)
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(d.crewLaneBar(it, lu, segs, mergedPos, hasMerged, listIdx)),
		}
		if lu.open {
			children = append(children, layout.Rigid(d.crewDrawer(it, lu, now)))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	}
}

func (d *drawer) crewLaneBar(it crewItem, lu *laneUI, segs []laneSeg, mergedPos float32, hasMerged bool, listIdx int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		w := gtx.Constraints.Max.X
		h := gtx.Dp(34)
		lw := crewLabelWidth(gtx)
		tw := max(0, w-lw-gtx.Dp(2))
		th := gtx.Dp(12)
		ty := (h - th) / 2
		minW := max(1, gtx.Dp(3))
		tickW := max(1, gtx.Dp(2))
		spinning := isWorkingLane(it)
		if spinning {
			d.p.tick = true
		}
		for {
			ev, ok := gtx.Event(pointer.Filter{
				Target: &lu.trackTag,
				Kinds:  pointer.Enter | pointer.Move | pointer.Leave | pointer.Cancel,
			})
			if !ok {
				break
			}
			e, ok := ev.(pointer.Event)
			if !ok {
				continue
			}
			switch e.Kind {
			case pointer.Leave, pointer.Cancel:
				lu.trackHover = false
			case pointer.Enter, pointer.Move:
				lu.trackHover = true
				lu.trackX = e.Position.X
			}
		}
		gtx.Constraints = layout.Exact(image.Pt(w, h))
		dims := clickable(gtx, &lu.btn, func(gtx layout.Context) layout.Dimensions {
			rad := gtx.Dp(6)
			rowBg := d.c.bg
			filled := false
			switch {
			case lu.btn.Pressed():
				rowBg, filled = d.th.Pressed, true
			case lu.btn.Hovered():
				rowBg, filled = d.th.Hover, true
			case lu.open:
				rowBg, filled = d.th.Surface, true
			}
			if filled {
				rr := clip.RRect{Rect: image.Rect(0, 0, w, h), NW: rad, NE: rad, SE: rad, SW: rad}
				if lu.open {
					rr.SE, rr.SW = 0, 0
				}
				paint.FillShape(gtx.Ops, rowBg, rr.Op(gtx.Ops))
			}

			nameCol := d.c.fg
			if it.State == model.LaneNeedsYou {
				nameCol = d.th.Readable(d.th.Yellow, rowBg)
			}
			// Left column: blue spinner while working (from WorkRail) or group dot,
			// followed by the full label width for the worker or subagent name.
			leftBox := func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints = layout.Constraints{Max: image.Pt(lw, h)}
				ps := []part{
					{w: d.laneMark(it, rowBg, spinning)},
					{gap: gtx.Dp(6), flex: true, w: d.text(medium(d.th.UIFont), unit.Sp(11.5), nameCol, it.Name, 1)},
				}
				return layout.Inset{Left: 6, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					m := op.Record(gtx.Ops)
					dm := rowMid(gtx, ps...)
					call := m.Stop()
					o := op.Offset(image.Pt(0, max(0, (h-dm.Size.Y)/2))).Push(gtx.Ops)
					call.Add(gtx.Ops)
					o.Pop()
					return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h)}
				})
			}

			// Right column: shared time track with colored segments, merged tick and now line.
			trackBg := d.th.Surface
			if filled {
				trackBg = theme.Mix(rowBg, d.c.bg, 0.45)
			}
			rightBox := func(gtx layout.Context) layout.Dimensions {
				trad := gtx.Dp(3)
				trackR := image.Rect(0, ty, tw, ty+th)
				if tw > 0 {
					paint.FillShape(gtx.Ops, trackBg, clip.UniformRRect(trackR, trad).Op(gtx.Ops))
					for _, seg := range segs {
						x0 := int(math.Round(float64(seg.Start) * float64(tw)))
						x1 := int(math.Round(float64(seg.End) * float64(tw)))
						if x1-x0 < minW {
							x1 = min(tw, x0+minW)
							x0 = max(0, x1-minW)
						}
						sr := image.Rect(x0, ty, x1, ty+th)
						d.drawSegment(gtx, sr, trad, trackBg, seg.State)
					}
					if hasMerged {
						tx := max(0, min(tw-tickW, int(math.Round(float64(mergedPos)*float64(tw)))-tickW))
						tr := image.Rect(tx, ty-gtx.Dp(3), tx+tickW, ty+th+gtx.Dp(3))
						paint.FillShape(gtx.Ops, d.c.green, clip.UniformRRect(tr, gtx.Dp(1)).Op(gtx.Ops))
					}
					nowW := max(1, gtx.Dp(1))
					nr := image.Rect(max(0, tw-nowW), ty-gtx.Dp(6), tw, ty+th+gtx.Dp(6))
					paint.FillShape(gtx.Ops, theme.Mix(d.c.bg, d.c.fg, 0.35), clip.Rect(nr).Op())
				}
				return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h)}
			}

			return row(gtx,
				part{w: fixed(lw, leftBox)},
				part{flex: true, w: rightBox},
			)
		})
		// Register track hover above clickable with PassOp so clicks and row
		// hover still reach lu.btn while segments report exact track-local X.
		if tw > 0 {
			trackOff := op.Offset(image.Pt(lw, 0)).Push(gtx.Ops)
			pass := pointer.PassOp{}.Push(gtx.Ops)
			area := clip.Rect(image.Rect(0, max(0, ty-gtx.Dp(6)), tw, min(h, ty+th+gtx.Dp(6)))).Push(gtx.Ops)
			gioevent.Op(gtx.Ops, &lu.trackTag)
			area.Pop()
			pass.Pop()
			trackOff.Pop()
		}
		if lu.trackHover && !d.p.menuOpen && tw > 0 {
			minHit := max(6, gtx.Dp(6))
			px := int(math.Round(float64(lu.trackX)))
			if hit, tipKey, ok := lu.hoverCache.lookup(it, segs, mergedPos, hasMerged, tw, minW, minHit, tickW, px, d.in.Now); ok {
				d.armCrewTip(gtx, tipKey, hit.text, crewTrackTipDelay, listIdx, image.Rect(lw+hit.x0, ty, lw+hit.x1, ty+th), kit.Above)
				return dims
			}
		}
		d.crewNameTip(gtx, it, lu, lw, w, h, listIdx)
		return dims
	}
}

type trackHit struct {
	key  string
	text string
	x0   int
	x1   int
}

// trackHoverCache caches the resolved track hover hit per lane keyed on
// pointer pixel, track geometry, history/segments, and current second so 30fps
// spinner frames avoid reallocating or reformatting tooltip strings.
type trackHoverCache struct {
	valid      bool
	px, tw     int
	minW       int
	minHit     int
	tickW      int
	histLen    int
	lastSt     model.LaneState
	lastAt     int64
	segsLen    int
	firstStart float32
	lastEnd    float32
	mergedPos  float32
	hasMerged  bool
	sec        int64
	hit        trackHit
	tipKey     string
	ok         bool
}

func (c *trackHoverCache) lookup(it crewItem, segs []laneSeg, mergedPos float32, hasMerged bool, tw, minW, minHit, tickW, px int, now time.Time) (trackHit, string, bool) {
	var lastSt model.LaneState
	var lastAt int64
	if n := len(it.History); n > 0 {
		last := it.History[n-1]
		lastSt, lastAt = last.State, last.At.UnixNano()
	}
	var firstStart, lastEnd float32
	if len(segs) > 0 {
		firstStart, lastEnd = segs[0].Start, segs[len(segs)-1].End
	}
	sec := now.Unix()
	if c.valid &&
		c.px == px && c.tw == tw && c.minW == minW && c.minHit == minHit && c.tickW == tickW &&
		c.histLen == len(it.History) && c.lastSt == lastSt && c.lastAt == lastAt &&
		c.segsLen == len(segs) && c.firstStart == firstStart && c.lastEnd == lastEnd &&
		c.mergedPos == mergedPos && c.hasMerged == hasMerged && c.sec == sec {
		return c.hit, c.tipKey, c.ok
	}
	c.valid = true
	c.px, c.tw, c.minW, c.minHit, c.tickW = px, tw, minW, minHit, tickW
	c.histLen, c.lastSt, c.lastAt = len(it.History), lastSt, lastAt
	c.segsLen, c.firstStart, c.lastEnd = len(segs), firstStart, lastEnd
	c.mergedPos, c.hasMerged, c.sec = mergedPos, hasMerged, sec
	c.hit, c.ok = hitCrewTrack(segs, mergedPos, mergedEventAt(it.History), hasMerged, tw, minW, minHit, tickW, px, now)
	if c.ok {
		c.tipKey = it.Key + ":" + c.hit.key
	} else {
		c.tipKey = ""
	}
	return c.hit, c.tipKey, c.ok
}

func mergedEventAt(history []model.WorkerEvent) time.Time {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].State == model.LaneMerged && !history[i].At.IsZero() {
			return history[i].At
		}
	}
	return time.Time{}
}

// hitCrewTrack resolves a track-local pointer X against the merged tick (drawn
// on top of the preceding bar's edge), narrow segments' widened >= minHit hover
// boxes (so sandwiched narrow bars stay hoverable across minHit pixels), wide
// segments, and idle gaps between consecutive segments.
func hitCrewTrack(segs []laneSeg, mergedPos float32, mergedAt time.Time, hasMerged bool, tw, minW, minHit, tickW, px int, now time.Time) (trackHit, bool) {
	if tw <= 0 || px < 0 || px >= tw {
		return trackHit{}, false
	}
	loc := now.Location()
	// Check the visible merged tick first because it draws on top of the
	// preceding segment's last tickW pixels.
	if hasMerged && !mergedAt.IsZero() {
		tx := max(0, min(tw-tickW, int(math.Round(float64(mergedPos)*float64(tw)))-tickW))
		mid := tx + tickW/2
		mh0 := mid - minHit/2
		mh1 := mh0 + minHit
		if mh0 < 0 {
			mh0, mh1 = 0, min(tw, minHit)
		}
		if mh1 > tw {
			mh1 = tw
			mh0 = max(0, tw-minHit)
		}
		if px >= mh0 && px < mh1 {
			return trackHit{
				key:  "merged",
				text: crew.FormatMergedTooltip(mergedAt, now, loc),
				x0:   tx,
				x1:   tx + tickW,
			}, true
		}
	}
	type segBox struct {
		x0, x1 int
		h0, h1 int
		narrow bool
	}
	var stackBoxes [16]segBox
	var boxes []segBox
	if len(segs) <= len(stackBoxes) {
		boxes = stackBoxes[:len(segs)]
	} else {
		boxes = make([]segBox, len(segs))
	}
	for i, seg := range segs {
		x0 := int(math.Round(float64(seg.Start) * float64(tw)))
		x1 := int(math.Round(float64(seg.End) * float64(tw)))
		if x1-x0 < minW {
			x1 = min(tw, x0+minW)
			x0 = max(0, x1-minW)
		}
		h0, h1 := x0, x1
		narrow := h1-h0 < minHit
		if narrow {
			mid := (x0 + x1) / 2
			h0 = mid - minHit/2
			h1 = h0 + minHit
			if h0 < 0 {
				h0, h1 = 0, min(tw, minHit)
			}
			if h1 > tw {
				h1 = tw
				h0 = max(0, tw-minHit)
			}
		}
		boxes[i] = segBox{x0: x0, x1: x1, h0: h0, h1: h1, narrow: narrow}
	}
	dist := func(b segBox) int {
		d := 2*px - (b.x0 + b.x1)
		if d < 0 {
			return -d
		}
		return d
	}
	// Check narrow segments' widened >= minHit boxes before wide neighbors so a
	// narrow bar sandwiched between two wide bars still gets a full 6px target.
	best := -1
	for i, b := range boxes {
		if b.narrow && px >= b.h0 && px < b.h1 && (best < 0 || dist(b) < dist(boxes[best])) {
			best = i
		}
	}
	if best >= 0 {
		return trackHit{
			key:  fmt.Sprintf("seg:%d", best),
			text: crew.FormatSegmentTooltip(segs[best], loc),
			x0:   boxes[best].x0,
			x1:   boxes[best].x1,
		}, true
	}
	// Then check wide segments' drawn bars.
	for i, b := range boxes {
		if !b.narrow && px >= b.x0 && px < b.x1 && (best < 0 || dist(b) < dist(boxes[best])) {
			best = i
		}
	}
	if best >= 0 {
		return trackHit{
			key:  fmt.Sprintf("seg:%d", best),
			text: crew.FormatSegmentTooltip(segs[best], loc),
			x0:   boxes[best].x0,
			x1:   boxes[best].x1,
		}, true
	}
	// Gaps between consecutive segments report idle time.
	for i := 0; i+1 < len(segs); i++ {
		if boxes[i+1].x0 > boxes[i].x1 && px >= boxes[i].x1 && px < boxes[i+1].x0 {
			dur := segs[i+1].From.Sub(segs[i].To)
			if dur > 0 {
				return trackHit{
					key:  fmt.Sprintf("gap:%d", i),
					text: crew.FormatGapTooltip(dur),
					x0:   boxes[i].x1,
					x1:   boxes[i+1].x0,
				}, true
			}
		}
	}
	return trackHit{}, false
}

// armCrewTip manages the shared hover delay and chaining for Crew lane
// tooltips (track segment durations and truncated worker names).
func (d *drawer) armCrewTip(gtx layout.Context, key, tip string, delay time.Duration, listIdx int, rect image.Rectangle, side kit.Side) {
	d.tipArmed = true
	if d.p.tipKey != key {
		d.p.tipKey, d.p.tipSince = key, gtx.Now
	}
	if gtx.Now.Sub(d.p.tipSince) < delay && (d.p.tipShown.IsZero() || gtx.Now.Sub(d.p.tipShown) > tipChain) {
		gtx.Execute(op.InvalidateCmd{At: d.p.tipSince.Add(delay)})
		return
	}
	d.p.tipShown = gtx.Now
	d.tipText = tip
	d.tipIdx = listIdx
	d.tipRect = rect
	d.tipSide = side
}

// crewNameTip arms and records the floating full-name tooltip when hovering a
// row whose name does not fit inside the label column. Panel.Layout draws it
// after the list settles so kit.Place keeps even wrapped names inside bounds.
func (d *drawer) crewNameTip(gtx layout.Context, it crewItem, lu *laneUI, lw, w, h, listIdx int) {
	if !lu.btn.Hovered() || d.p.menuOpen || it.Name == "" {
		return
	}
	nameAvail := max(0, lw-gtx.Dp(6)-gtx.Dp(8)-gtx.Dp(11)-gtx.Dp(6))
	mg := gtx
	mg.Constraints = layout.Constraints{Max: image.Pt(1<<20, h)}
	mm := op.Record(gtx.Ops)
	full := label(mg, d.th, medium(d.th.UIFont), unit.Sp(11.5), d.c.fg, it.Name, 1)
	mm.Stop()
	if full.Size.X <= nameAvail {
		return
	}
	d.armCrewTip(gtx, it.Key, it.Name, tipDelay, listIdx, image.Rect(gtx.Dp(6), 0, w, h), kit.AboveStart)
}

func (d *drawer) drawCrewTip(gtx layout.Context, anchor image.Rectangle, side kit.Side, bounds image.Point) {
	pad := image.Pt(gtx.Dp(theme.SpaceS), gtx.Dp(theme.SpaceXS))
	margin := gtx.Dp(theme.SpaceS)
	maxTipW := max(0, bounds.X-2*margin-2*pad.X)
	tm := op.Record(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(maxTipW, max(0, bounds.Y-2*margin-2*pad.Y))}
	td := label(tg, d.th, d.th.UIFont, d.th.Sp(theme.Small), d.th.Fg, d.tipText, 0)
	tcall := tm.Stop()
	box := td.Size.Add(pad.Mul(2))
	at := kit.Place(anchor, box, image.Rectangle{Max: bounds}, side, gtx.Dp(theme.SpaceXS), margin)
	o := op.Offset(at).Push(gtx.Ops)
	cl := clip.Rect{Max: box}.Push(gtx.Ops)
	semantic.LabelOp(d.tipText).Add(gtx.Ops)
	cl.Pop()
	kit.Surface(gtx, image.Rectangle{Max: box}, gtx.Dp(theme.RadiusControl), kit.Floating, d.th.BorderStrong, d.th.SurfaceElevated)
	o2 := op.Offset(pad).Push(gtx.Ops)
	tcall.Add(gtx.Ops)
	o2.Pop()
	o.Pop()
}

// laneMark draws the blue spinner beside a working worker's name (preserving
// WorkRail's exact animation) or a group-colored status dot for other states,
// always in an 11dp slot so lane names align vertically across states.
func (d *drawer) laneMark(it crewItem, base color.NRGBA, spinning bool) layout.Widget {
	if spinning {
		return func(gtx layout.Context) layout.Dimensions {
			d.p.live = true
			sz := gtx.Dp(11)
			lh := gtx.Sp(unit.Sp(11.5) * 1.35)
			y := max(0, (lh-sz)/2)
			sec := float64(gtx.Now.UnixMilli()%3_600_000) / 1000
			if anim.Reduced() {
				sec = 0
			}
			o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
			spinner(gtx, sz, base, d.th.Blue, sec)
			o.Pop()
			return layout.Dimensions{Size: image.Pt(sz, lh)}
		}
	}
	return func(gtx layout.Context) layout.Dimensions {
		slot := gtx.Dp(11)
		sz := gtx.Dp(7)
		halo := gtx.Dp(3)
		col := d.itemColor(it)
		lh := gtx.Sp(unit.Sp(11.5) * 1.35)
		x := (slot - sz) / 2
		y := max(0, (lh-sz)/2)
		if it.State == model.LaneNeedsYou {
			circle(gtx, image.Pt(x-halo, y-halo), sz+2*halo, theme.Mix(base, col, 0.16))
		}
		circle(gtx, image.Pt(x, y), sz, col)
		return layout.Dimensions{Size: image.Pt(slot, lh)}
	}
}

// groupColor is WorkRail's group dot color: amber waits on you, red is stuck,
// blue moves, muted is done.
func groupColor(th *theme.Theme, g model.WorkGroup) color.NRGBA {
	switch g {
	case model.WorkNeedsYou:
		return th.Yellow
	case model.WorkBlocked:
		return th.Red
	case model.WorkMoving:
		return th.Blue
	}
	return th.Muted
}

func (d *drawer) itemColor(it crewItem) color.NRGBA {
	switch it.State {
	case model.LanePROpen:
		return d.c.purple
	case model.LaneMerged:
		return d.c.green
	case model.LaneIdle, model.LaneDone:
		return d.th.Muted
	case model.LaneFailed:
		return d.c.red
	case model.LaneNeedsYou:
		return d.c.yellow
	}
	return groupColor(d.th, it.Group)
}

func (d *drawer) drawSegment(gtx layout.Context, r image.Rectangle, rad int, bg color.NRGBA, st model.LaneState) {
	if r.Empty() {
		return
	}
	if st == model.LaneCI {
		cl := clip.UniformRRect(r, rad).Push(gtx.Ops)
		paint.FillShape(gtx.Ops, theme.Mix(bg, d.c.blue, 0.30), clip.Rect(r).Op())
		pitch := gtx.Dp(6)
		if pitch < 4 {
			pitch = 4
		}
		var p clip.Path
		p.Begin(gtx.Ops)
		h := r.Dy()
		for x := r.Min.X - h; x < r.Max.X+h; x += pitch {
			p.MoveTo(f32.Pt(float32(x), float32(r.Max.Y)))
			p.LineTo(f32.Pt(float32(x+h), float32(r.Min.Y)))
		}
		paint.FillShape(gtx.Ops, theme.Mix(bg, d.c.blue, 0.75), clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(2.5))}.Op())
		cl.Pop()
		return
	}
	var col color.NRGBA
	switch st {
	case model.LaneWorking:
		col = theme.Mix(bg, d.c.blue, 0.55)
	case model.LanePROpen:
		col = theme.Mix(bg, d.c.purple, 0.60)
	case model.LaneNeedsYou:
		col = theme.Mix(bg, d.c.yellow, 0.80)
	case model.LaneFailed:
		col = theme.Mix(bg, d.c.red, 0.70)
	default:
		col = theme.Mix(bg, d.c.muted, 0.45)
	}
	paint.FillShape(gtx.Ops, col, clip.UniformRRect(r, rad).Op(gtx.Ops))
}

func (d *drawer) subagentTag() layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return boxed(gtx, layout.Inset{Top: 1, Bottom: 1, Left: 3, Right: 3},
			d.text(medium(d.th.UIFont), unit.Sp(9), d.c.quiet, "subagent", 1),
			func(sz image.Point) {
				rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(3), color.NRGBA{}, d.c.border2)
			})
	}
}

func (d *drawer) crewDrawer(it crewItem, lu *laneUI, now time.Time) layout.Widget {
	summary := lu.summaryCache.Get(it, now)
	return pad(0, 0, 4, 0, func(gtx layout.Context) layout.Dimensions {
		w := gtx.Constraints.Max.X
		gtx.Constraints.Min.X = w
		return boxed(gtx, layout.Inset{Top: 4, Bottom: 10, Left: 10, Right: 10}, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			var rows []layout.FlexChild
			switch {
			case it.Subagent != nil:
				rows = d.subagentDrawer(it.Subagent, now)
			case it.State == model.LaneNeedsYou:
				rows = d.needsYouDrawer(it.Worker, lu, summary, now)
			default:
				rows = d.workerDrawer(it.Worker, lu, summary, now)
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
		}, func(sz image.Point) {
			rad := gtx.Dp(6)
			rr := clip.RRect{Rect: image.Rectangle{Max: sz}, SE: rad, SW: rad}
			paint.FillShape(gtx.Ops, d.th.Surface, rr.Op(gtx.Ops))
		})
	})
}

func (d *drawer) needsYouDrawer(w *Worker, lu *laneUI, summary string, now time.Time) []layout.FlexChild {
	since := ""
	at := w.Since
	if w.Activity != nil && !w.Activity.UpdatedAt.IsZero() {
		at = w.Activity.UpdatedAt
	}
	if !at.IsZero() {
		verb := "asked "
		if w.Activity != nil && w.Activity.State == model.StatePendingApproval {
			verb = "waiting "
		}
		since = verb + sidebar.RelTime(now, at)
	}
	if w.Host != "" && since != "" {
		since = w.Host + " · " + since
	} else if w.Host != "" {
		since = w.Host
	}
	opts := questionOptions(w, d.in.CanAnswer, d.in.CanPress)
	for len(lu.optBtn) < len(opts) {
		lu.optBtn = append(lu.optBtn, widget.Clickable{})
	}
	metaBot := unit.Dp(8)
	if summary != "" {
		metaBot = unit.Dp(3)
	}
	rows := []layout.FlexChild{
		layout.Rigid(pad(2, 0, metaBot, 0, func(gtx layout.Context) layout.Dimensions {
			ps := []part{
				{w: d.ui(11.5, d.th.Readable(d.th.Yellow, d.th.Surface), "needs you")},
			}
			if w.PR != nil {
				ps = append(ps, part{gap: gtx.Dp(8), w: d.prBadge(w.PR)})
			}
			ps = append(ps, part{flex: true, w: spacer1})
			if since != "" {
				ps = append(ps, part{gap: gtx.Dp(8), w: d.ui(11.5, d.c.muted, since)})
			}
			return rowMid(gtx, ps...)
		})),
	}
	if summary != "" {
		rows = append(rows, layout.Rigid(pad(0, 0, 8, 0, d.text(d.th.UIFont, d.th.Sp(theme.Caption), d.c.quiet, summary, 0))))
	}
	rows = append(rows, layout.Rigid(pad(0, 0, 8, 0, d.text(d.th.UIFont, unit.Sp(12.5), d.c.fg, questionText(w), 0))))
	if len(opts) > 0 {
		rows = append(rows, layout.Rigid(pad(0, 0, 6, 0, d.answerButtons(opts, lu.optBtn))))
	}
	isApproval := w.Activity != nil && w.Activity.State == model.StatePendingApproval
	switch {
	case w.FormID != "":
		if len(opts) == 0 {
			rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, d.th, &lu.openBtn, kit.Secondary, kit.Small, "Open form")
			}))
		}
	case isApproval:
		if len(opts) == 0 || !d.in.CanAnswer {
			rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, d.th, &lu.openBtn, kit.Secondary, kit.Small, "Open tab")
			}))
		}
	default:
		rows = append(rows, layout.Rigid(d.sendRow(&lu.ed, &lu.sendBtn, "Or type an answer")))
	}
	if lu.feedback != "" {
		rows = append(rows, layout.Rigid(d.sendFeedbackLine(lu)))
	}
	return rows
}

func spacer1(gtx layout.Context) layout.Dimensions {
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 1)}
}

func (d *drawer) answerButtons(opts []crewOption, btns []widget.Clickable) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		ws := make([]layout.Widget, len(opts))
		for i, o := range opts {
			btn := &btns[i]
			idx := i + 1
			ws[i] = func(gtx layout.Context) layout.Dimensions {
				body := func(gtx layout.Context) layout.Dimensions {
					idxCol, txtCol := d.c.yellow, d.c.fg
					fill, border := theme.Mix(d.th.Surface, d.c.yellow, 0.10), theme.Mix(d.th.Surface, d.c.yellow, 0.40)
					if o.Disabled {
						idxCol, txtCol = d.c.quiet, d.c.muted
						fill, border = d.th.SurfaceSecondary, d.c.border2
					} else if btn.Hovered() {
						fill = theme.Mix(d.th.Surface, d.c.yellow, 0.20)
					}
					return boxed(gtx, layout.Inset{Top: 6, Bottom: 6, Left: 10, Right: 10}, func(gtx layout.Context) layout.Dimensions {
						return rowFit(gtx,
							part{w: d.text(medium(d.th.MonoFont), unit.Sp(11.5), idxCol, strconv.Itoa(idx), 1)},
							part{gap: gtx.Dp(6), w: d.text(d.th.UIFont, unit.Sp(12), txtCol, o.Label, 1)},
						)
					}, func(sz image.Point) {
						rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), fill, border)
					})
				}
				if o.Disabled {
					return body(gtx)
				}
				return clickable(gtx, btn, body)
			}
		}
		return wrapRow(gtx, gtx.Dp(6), ws...)
	}
}

func (d *drawer) workerDrawer(w *Worker, lu *laneUI, summary string, now time.Time) []layout.FlexChild {
	since := workerSince(w, now)
	metaBot := unit.Dp(8)
	if summary != "" {
		metaBot = unit.Dp(3)
	}
	rows := []layout.FlexChild{
		layout.Rigid(pad(2, 0, metaBot, 0, func(gtx layout.Context) layout.Dimensions {
			ps := []part{
				{w: d.workerStatusChip(w, d.th.Surface)},
				{gap: gtx.Dp(8), w: d.prBadge(w.PR)},
			}
			if w.Queued > 0 {
				ps = append(ps, part{gap: gtx.Dp(8), w: d.ui(11, d.c.yellow, fmt.Sprintf("%d queued", w.Queued))})
			}
			ps = append(ps, part{flex: true, w: spacer1})
			if since != "" {
				ps = append(ps, part{gap: gtx.Dp(8), w: d.ui(11.5, d.c.muted, since)})
			}
			return rowMid(gtx, ps...)
		})),
	}
	if summary != "" {
		rows = append(rows, layout.Rigid(pad(0, 0, 7, 0, d.text(d.th.UIFont, d.th.Sp(theme.Caption), d.c.quiet, summary, 0))))
	}
	rows = append(rows,
		layout.Rigid(d.screenPeek(w.Screen)),
		layout.Rigid(pad(6, 0, 0, 0, d.sendRow(&lu.ed, &lu.sendBtn, "Message "+w.Name))),
	)
	if lu.feedback != "" {
		rows = append(rows, layout.Rigid(d.sendFeedbackLine(lu)))
	}
	rows = append(rows, layout.Rigid(pad(8, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
		if lu.confirmKill {
			return rowMid(gtx,
				part{w: d.ui(11.5, d.c.red, "Kill worker?")},
				part{gap: gtx.Dp(8), w: func(gtx layout.Context) layout.Dimensions {
					return kit.Button(gtx, d.th, &lu.killYesBtn, kit.Danger, kit.Small, "Confirm kill")
				}},
				part{gap: gtx.Dp(6), w: func(gtx layout.Context) layout.Dimensions {
					return kit.Button(gtx, d.th, &lu.killNoBtn, kit.Secondary, kit.Small, "Cancel")
				}},
			)
		}
		return rowFit(gtx,
			part{w: func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, d.th, &lu.openBtn, kit.Secondary, kit.Small, "Open tab")
			}},
			part{gap: gtx.Dp(6), w: d.killButton(&lu.killBtn)},
		)
	})))
	return rows
}

// workerStatusChip draws WorkRail's animated blue spinner + blue "Working"
// (workingMark) for working workers, or a group-tinted chip pill for other
// states.
func (d *drawer) workerStatusChip(w *Worker, base color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		chip := w.Chip
		if chip == "" || (w.State == model.LaneIdle && chip == "unknown") {
			chip = laneStatusLabel(w.State)
		}
		if w.State == model.LaneWorking || w.State == model.LaneCI || (w.Group == model.WorkMoving && (chip == "working" || chip == "background")) {
			d.p.live = true
			return workingMark(gtx, d.th, chip, base)
		}
		fg, ring := d.th.TextQuiet, d.th.BorderSubtle
		switch {
		case w.State == model.LaneMerged:
			fg = d.th.Readable(d.th.Green, base)
			ring = theme.Mix(d.th.BorderSubtle, d.th.Green, 0.45)
		case w.State == model.LanePROpen:
			fg = d.th.Readable(d.th.Purple, base)
			ring = theme.Mix(d.th.BorderSubtle, d.th.Purple, 0.45)
		case w.State == model.LaneFailed || w.Group == model.WorkBlocked:
			fg = d.th.Readable(d.th.Red, base)
			ring = theme.Mix(d.th.BorderSubtle, d.th.Red, 0.45)
		case w.Group == model.WorkNeedsYou:
			fg = d.th.Readable(d.th.Yellow, base)
			ring = theme.Mix(d.th.BorderSubtle, d.th.Yellow, 0.45)
		}
		m := op.Record(gtx.Ops)
		dm := layout.Inset{Left: theme.SpaceS - 1, Right: theme.SpaceS - 1, Top: 1, Bottom: 1}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return label(gtx, d.th, d.th.UIFont, d.th.Sp(theme.Small), fg, chip, 1)
		})
		call := m.Stop()
		rrect(gtx, image.Rectangle{Max: dm.Size}, dm.Size.Y/2, base, ring)
		call.Add(gtx.Ops)
		return dm
	}
}

// workingMark is a working worker's state as the composer's status line and
// WorkRail draw it: the blue spinner and the word in blue, "Working".
func workingMark(gtx layout.Context, th *theme.Theme, chip string, base color.NRGBA) layout.Dimensions {
	if !anim.Reduced() {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
	}
	sec := float64(gtx.Now.UnixMilli()%3_600_000) / 1000
	if anim.Reduced() {
		sec = 0
	}
	fg := th.Readable(th.Blue, base)
	name := chip
	if name != "" {
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return spinner(gtx, gtx.Dp(11), base, th.Blue, sec) }),
		layout.Rigid(layout.Spacer{Width: theme.SpaceXS + theme.Space2XS}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, th.UIFont, th.Sp(theme.Small), fg, name, 1)
		}),
	)
}

func (d *drawer) killButton(c *widget.Clickable) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return clickable(gtx, c, func(gtx layout.Context) layout.Dimensions {
			return boxed(gtx, layout.Inset{Top: 4, Bottom: 4, Left: 10, Right: 10},
				d.text(medium(d.th.UIFont), d.th.Sp(theme.Small), d.c.red, "Kill", 1),
				func(sz image.Point) {
					fill := d.th.SurfaceSecondary
					if c.Hovered() {
						fill = d.th.Hover
					}
					rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(theme.RadiusControl), fill, theme.Mix(fill, d.c.fg, 0.08))
				})
		})
	}
}

func workerSince(w *Worker, now time.Time) string {
	var when string
	switch w.State {
	case model.LaneMerged:
		t := w.Since
		if len(w.History) > 0 {
			t = w.History[len(w.History)-1].At
		}
		if !t.IsZero() {
			when = "merged " + sidebar.RelTime(now, t)
		}
	case model.LaneDone:
		if !w.Since.IsZero() {
			when = "done " + sidebar.RelTime(now, w.Since)
		}
	}
	if when == "" {
		t := w.StartedAt
		if len(w.History) > 0 && !w.History[0].At.IsZero() {
			t = w.History[0].At
		}
		if !t.IsZero() {
			when = "started " + sidebar.RelTime(now, t)
		} else if age := w.Age(now); age != "" {
			when = age
		}
	}
	if w.Host != "" && when != "" {
		return w.Host + " · " + when
	}
	if w.Host != "" {
		return w.Host
	}
	return when
}

func (d *drawer) prBadge(pr *model.PR) layout.Widget {
	text, st := crew.PRBadge(pr)
	fg, bg := d.c.quiet, theme.Mix(d.th.Surface, d.c.bg, 0.5)
	switch st {
	case model.LaneMerged:
		fg, bg = d.c.green, theme.Mix(d.th.Surface, d.c.green, 0.12)
	case model.LaneCI:
		fg, bg = d.c.blue, theme.Mix(d.th.Surface, d.c.blue, 0.12)
	case model.LaneFailed:
		fg, bg = d.c.red, theme.Mix(d.th.Surface, d.c.red, 0.12)
	case model.LanePROpen:
		fg, bg = d.c.purple, theme.Mix(d.th.Surface, d.c.purple, 0.12)
	}
	return func(gtx layout.Context) layout.Dimensions {
		return boxed(gtx, layout.Inset{Top: 2, Bottom: 2, Left: 6, Right: 6},
			d.text(medium(d.th.MonoFont), unit.Sp(11), fg, text, 1),
			func(sz image.Point) {
				rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(4), bg, color.NRGBA{})
			})
	}
}

func (d *drawer) screenPeek(lines []ScreenLine) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return boxed(gtx, layout.Inset{Top: 8, Bottom: 8, Left: 10, Right: 10}, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			if len(lines) == 0 {
				return d.text(d.th.MonoFont, unit.Sp(11), d.c.quiet, "(no output yet)", 1)(gtx)
			}
			shown := lines
			if len(shown) > 6 {
				shown = shown[len(shown)-6:]
			}
			var children []layout.FlexChild
			for i, ln := range shown {
				txt := ln.Text
				if txt == "" {
					txt = " "
				}
				col := d.screenToneColor(ln.Tone)
				if i > 0 {
					children = append(children, layout.Rigid(layout.Spacer{Height: unit.Dp(2)}.Layout))
				}
				children = append(children, layout.Rigid(d.text(d.th.MonoFont, unit.Sp(11), col, txt, 2)))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
		}, func(sz image.Point) {
			rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(6), d.th.TermBg, d.c.border)
		})
	}
}

func (d *drawer) screenToneColor(t ScreenTone) color.NRGBA {
	switch t {
	case ToneMuted:
		return d.c.quiet
	case ToneBlue:
		return d.c.blue
	case ToneGreen:
		return d.c.green
	case ToneYellow:
		return d.c.yellow
	case ToneRed:
		return d.c.red
	default:
		return theme.Mix(d.c.fg, d.c.muted, 0.15)
	}
}

func (d *drawer) sendRow(ed *widget.Editor, btn *widget.Clickable, hint string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gap := gtx.Dp(6)
		m := op.Record(gtx.Ops)
		bd := kit.Button(gtx, d.th, btn, kit.Secondary, kit.Small, "Send")
		bcall := m.Stop()
		fw := max(0, gtx.Constraints.Max.X-bd.Size.X-gap)
		fh := max(bd.Size.Y, gtx.Dp(26))

		border := d.c.border2
		if gtx.Focused(ed) {
			border = theme.Mix(d.th.Surface, d.c.primary, 0.65)
		}
		rrect(gtx, image.Rect(0, 0, fw, fh), gtx.Dp(6), d.th.SurfaceSecondary, border)
		px := gtx.Dp(9)
		fg := gtx
		fg.Constraints = layout.Constraints{Min: image.Pt(max(0, fw-2*px), 0), Max: image.Pt(max(0, fw-2*px), fh)}
		em := op.Record(gtx.Ops)
		edims := ed.Layout(fg, d.th.Shaper, d.th.UIFont, unit.Sp(12), material(fg, d.c.fg), material(fg, theme.Mix(d.c.bg, d.c.primary, 0.35)))
		if ed.Len() == 0 {
			label(fg, d.th, d.th.UIFont, unit.Sp(12), d.c.quiet, hint, 1)
		}
		ecall := em.Stop()
		o := op.Offset(image.Pt(px, max(0, (fh-edims.Size.Y)/2))).Push(gtx.Ops)
		ecall.Add(gtx.Ops)
		o.Pop()

		bo := op.Offset(image.Pt(fw+gap, max(0, (fh-bd.Size.Y)/2))).Push(gtx.Ops)
		bcall.Add(gtx.Ops)
		bo.Pop()
		return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, max(fh, bd.Size.Y))}
	}
}

func (d *drawer) sendFeedbackLine(lu *laneUI) layout.Widget {
	col := d.c.green
	switch {
	case lu.feedbackErr:
		col = d.c.red
	case strings.HasPrefix(lu.feedback, "queued"):
		col = d.c.yellow
	}
	return pad(5, 0, 0, 2, d.text(d.th.UIFont, unit.Sp(11.5), col, lu.feedback, 2))
}

func (d *drawer) subagentDrawer(s *flow.Subagent, now time.Time) []layout.FlexChild {
	status, stCol := "done in "+duration(s.End.Sub(s.Start)), d.c.green
	when := sidebar.RelTime(now, s.End)
	switch {
	case s.Running():
		status, stCol = "working · "+duration(now.Sub(s.Start)), d.c.blue
		when = ""
		d.p.tick = true
	case s.Failed:
		status, stCol = "failed after "+duration(s.End.Sub(s.Start)), d.c.red
	}
	rows := []layout.FlexChild{
		layout.Rigid(pad(2, 0, 6, 0, func(gtx layout.Context) layout.Dimensions {
			var lead layout.Widget
			if s.Running() {
				d.p.live = true
				lead = func(gtx layout.Context) layout.Dimensions {
					return workingMark(gtx, d.th, "working · "+duration(now.Sub(s.Start)), d.th.Surface)
				}
			} else {
				lead = d.ui(11.5, stCol, status)
			}
			ps := []part{
				{w: lead},
				{gap: gtx.Dp(6), w: d.subagentTag()},
			}
			if s.Type != "" {
				ps = append(ps, part{gap: gtx.Dp(6), flex: true, w: d.text(d.th.MonoFont, unit.Sp(11), d.c.purple, s.Type, 1)})
			} else {
				ps = append(ps, part{flex: true, w: spacer1})
			}
			if when != "" {
				ps = append(ps, part{gap: gtx.Dp(8), w: d.ui(11.5, d.c.muted, when)})
			}
			return rowMid(gtx, ps...)
		})),
	}
	if s.Prompt != "" {
		rows = append(rows, layout.Rigid(pad(0, 0, 6, 0, d.text(d.th.UIFont, unit.Sp(11.5), d.c.muted, firstLine(s.Prompt), 2))))
	}
	if s.Latest != "" {
		rows = append(rows, layout.Rigid(pad(0, 0, 6, 0, d.text(d.th.UIFont, unit.Sp(12), d.c.fg, s.Latest, 3))))
	}
	if len(s.Calls) > 0 {
		calls := s.Calls
		if len(calls) > 6 {
			calls = calls[len(calls)-6:]
		}
		lines := make([]ScreenLine, 0, len(calls))
		for _, c := range calls {
			tone := TonePlain
			if c.Failed {
				tone = ToneRed
			} else if c.Running {
				tone = ToneBlue
			}
			lines = append(lines, ScreenLine{
				Text: fmt.Sprintf("%s  %s %s", clock(c.Time.Sub(s.Start)), c.Tool, c.Arg),
				Tone: tone,
			})
		}
		rows = append(rows, layout.Rigid(d.screenPeek(lines)))
	}
	return rows
}

func (d *drawer) crewLegend(entries []crewLegendEntry) layout.Widget {
	return pad(10, 4, 4, 6, func(gtx layout.Context) layout.Dimensions {
		const fontSize = unit.Sp(11)
		sw, sh := gtx.Dp(12), gtx.Dp(7)
		dot := gtx.Dp(7)
		rad := gtx.Dp(2)
		swatchGap := gtx.Dp(5)
		entryGap := gtx.Dp(12)
		rowGap := gtx.Dp(6)
		em := gtx.Sp(fontSize)

		x, y, rowH, maxW := 0, 0, 0, 0
		for _, e := range entries {
			g := gtx
			g.Constraints.Min = image.Point{}
			lcall, ld := measure(g, d.ui(fontSize, d.c.muted, e.Label))
			w := sw
			if e.State == model.LaneDone {
				w = dot
			}
			itemW := w + swatchGap + ld.Size.X
			if x > 0 && x+entryGap+itemW > gtx.Constraints.Max.X {
				x, y, rowH = 0, y+rowH+rowGap, 0
			} else if x > 0 {
				x += entryGap
			}
			// Center each swatch on the label's x-height middle.
			base := ld.Size.Y - ld.Baseline
			mid := base - int(math.Round(float64(em)*0.27))
			o := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
			if e.State == model.LaneDone {
				dy := max(0, (2*mid-dot)/2)
				circle(gtx, image.Pt(0, dy), dot, d.th.Muted)
			} else {
				sy := max(0, (2*mid-sh)/2)
				r := image.Rect(0, sy, sw, sy+sh)
				if e.State == model.LaneMerged {
					paint.FillShape(gtx.Ops, d.c.green, clip.UniformRRect(r, rad).Op(gtx.Ops))
				} else {
					d.drawSegment(gtx, r, rad, d.c.bg, e.State)
				}
			}
			lo := op.Offset(image.Pt(w+swatchGap, 0)).Push(gtx.Ops)
			lcall.Add(gtx.Ops)
			lo.Pop()
			o.Pop()

			x += itemW
			rowH = max(rowH, ld.Size.Y)
			maxW = max(maxW, x)
		}
		return layout.Dimensions{Size: image.Pt(maxW, y+rowH)}
	})
}
