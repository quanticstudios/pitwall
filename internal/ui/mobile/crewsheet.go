package mobile

import (
	"cmp"
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	uifleet "github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// crewMaxTicks caps the phone Crew time axis to 3 readable ticks at ~390dp.
const crewMaxTicks = 3

// crewHit is the minimum touch target height on the phone Crew sheet.
const crewHit unit.Dp = 44

// crewSheet is an orchestrator chat's Crew bottom sheet: one lane per child
// worker and running or recent subagent on a shared time axis, with needs-you
// lanes auto-opened at the top for safe inline answering.
type crewSheet struct {
	open     bool
	chip     widget.Clickable
	scrim    widget.Clickable
	body     widget.Clickable // absorbs taps between controls on the sheet
	closeBtn widget.Clickable
	fleetBtn widget.Clickable // opens the Fleet screen, while the machine has a fleet
	list     layout.List
	lanes    map[string]*crewLaneUI
}

// crewAskSig identifies one distinct needs-you prompt so a new question or
// approval on the same worker re-opens its lane and clears stale feedback.
type crewAskSig struct {
	at     int64
	formID string
	qID    string
	reqID  string
	pane   string
	chat   string
}

// crewPeekSig keys on-demand worker peek refreshes to changes on that worker
// rather than unrelated tabs events from other tabs or machines.
type crewPeekSig struct {
	at     int64
	state  model.LaneState
	queued int
}

// crewLaneUI holds one Crew lane's expandable drawer state across frames.
type crewLaneUI struct {
	btn         widget.Clickable
	open        bool
	autoOpened  bool
	askSig      crewAskSig
	optBtn      []widget.Clickable
	answerBtn   widget.Clickable
	answersOpen bool
	qSubmitBtn  widget.Clickable
	qBackBtn    widget.Clickable
	qNextBtn    widget.Clickable
	ed          widget.Editor
	edBox       widget.Clickable
	sendBtn     widget.Clickable
	openBtn     widget.Clickable
	killBtn     widget.Clickable
	killYesBtn  widget.Clickable
	killNoBtn   widget.Clickable
	confirmKill bool
	busy        bool
	feedback    string
	feedbackErr bool

	peek        []crew.ScreenLine
	peekLoaded  bool
	peekLoading bool
	peekSig     crewPeekSig
	peekAt      time.Time

	summaryCache crew.SummaryCache
}

func (s *crewSheet) lane(key string) *crewLaneUI {
	if s.lanes == nil {
		s.lanes = map[string]*crewLaneUI{}
	}
	lu := s.lanes[key]
	if lu == nil {
		lu = &crewLaneUI{}
		lu.ed.SingleLine = true
		lu.ed.Submit = true
		s.lanes[key] = lu
	}
	return lu
}

// syncAsk replaces the input targets so Gio cannot apply an old tap to a new request.
func (s *crewSheet) syncAsk(it crew.Item, raw *remote.Worker) *crewLaneUI {
	lu := s.lane(it.Key)
	needs := it.Worker != nil && it.State == model.LaneNeedsYou
	var sig crewAskSig
	if needs {
		sig = crewAskSignature(it.Worker, raw)
	}
	if lu.autoOpened != needs || lu.askSig != sig {
		delete(s.lanes, it.Key)
		lu = s.lane(it.Key)
		lu.open, lu.autoOpened, lu.askSig = needs, needs, sig
	}
	return lu
}

// refreshCrew computes the chat's current Crew lanes once per frame using the
// shared desktop rules and schedules an invalidation before the next subagent
// ages out of FinishedSubagentWindow.
func (c *chatView) refreshCrew(gtx C, env chatEnv) {
	if !env.Open {
		c.crewWorkers = nil
		c.crewItems = nil
		c.crewRaw = nil
		return
	}
	now := env.now()
	c.crewWorkers = remote.CrewWorkers(env.Tab.Workers)
	if len(env.Tab.Workers) > 0 {
		if c.crewRaw == nil {
			c.crewRaw = make(map[string]*remote.Worker, len(env.Tab.Workers))
		} else {
			clear(c.crewRaw)
		}
		for i := range env.Tab.Workers {
			w := &env.Tab.Workers[i]
			c.crewRaw[w.ID] = w
		}
	} else {
		c.crewRaw = nil
	}
	c.crewItems = crew.BuildItems(c.crewWorkers, c.feed, now)
	if exp := crew.NextExpiry(c.crewItems, now); !exp.IsZero() && env.Now.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: exp})
	}
}

// hasCrew reports whether the open chat has any drawn Crew lanes.
func (c *chatView) hasCrew(env chatEnv) bool {
	return env.Open && len(c.crewItems) > 0
}

// crewBadge is the Crew button's status indicator: needs-you wins over working.
type crewBadge uint8

const (
	crewBadgeNone crewBadge = iota
	crewBadgeWorking
	crewBadgeNeedsYou
)

// crewStatus summarizes the open chat's drawn Crew lanes: total count,
// needs-you count, and the highest-priority indicator (amber dot for needs-you,
// else blue spinner while one works, else nothing).
func crewStatus(items []crew.Item) (count, needs int, badge crewBadge) {
	count = len(items)
	var working bool
	for _, it := range items {
		if it.State == model.LaneNeedsYou {
			needs++
		} else if crew.IsWorkingLane(it) {
			working = true
		}
	}
	switch {
	case needs > 0:
		badge = crewBadgeNeedsYou
	case working:
		badge = crewBadgeWorking
	}
	return count, needs, badge
}

// crewNeedsBannerText formats the top banner when one or more workers wait on you.
func crewNeedsBannerText(needs []*crew.Worker) string {
	if len(needs) == 0 {
		return ""
	}
	return fmt.Sprintf("%d needs you · %s", len(needs), crew.NeedsPhrase(needs[0]))
}

// crewSheetLayout draws the open Crew sheet over the chat, at most 91% of its
// height, and handles lane toggles, answers, sends, Open chat, and Kill confirm.
func (c *chatView) crewSheetLayout(gtx C, th *theme.Theme, env chatEnv) {
	s := &c.sheet
	if !s.open {
		return
	}
	items := c.crewItems
	if len(items) == 0 || s.scrim.Clicked(gtx) || s.closeBtn.Clicked(gtx) {
		s.open = false
		return
	}
	if s.fleetBtn.Clicked(gtx) && env.OpenFleet != nil {
		s.open = false
		env.OpenFleet("")
		return
	}
	now := env.now()
	if env.FleetLane != nil {
		fleetMinuteTick(gtx, now)
	}

	// Sync auto-open state for needs-you lanes and collect banner items.
	var needs []*crew.Worker
	for _, it := range items {
		var raw *remote.Worker
		if it.Worker != nil {
			raw = c.rawWorker(it.Worker.ID)
		}
		lu := s.syncAsk(it, raw)
		if lu.autoOpened {
			needs = append(needs, it.Worker)
		}

		if lu.btn.Clicked(gtx) {
			if it.Worker != nil && it.Worker.QueuedTask {
				continue
			}
			lu.open = !lu.open
			if !lu.open {
				lu.confirmKill = false
			}
		}
		if lu.open && it.Worker != nil && !it.Worker.QueuedTask {
			c.handleCrewLaneClicks(gtx, env, it, lu)
			if it.State != model.LaneNeedsYou {
				c.maybeFetchPeek(env, it, lu, now)
			}
		}
	}

	earliest := crew.AxisEarliest(items, now)
	span, ticks := crew.AxisSpanMax(earliest, now, crewMaxTicks)
	axisStart := now.Add(-span)
	segsByItem := make([][]crew.Seg, len(items))
	mergedPosByItem := make([]float32, len(items))
	hasMergedByItem := make([]bool, len(items))
	for i, it := range items {
		segsByItem[i], mergedPosByItem[i], hasMergedByItem[i] = crew.BuildSegments(it.History, it.State, it.Start, axisStart, now)
	}
	legend := crew.LegendEntries(items, segsByItem, hasMergedByItem)

	var rows []layout.Widget
	if len(needs) > 0 {
		bannerText := crewNeedsBannerText(needs)
		rows = append(rows, func(gtx C) D { return crewNeedsBanner(gtx, th, bannerText) })
	}
	rows = append(rows, func(gtx C) D { return crewAxisRow(gtx, th, ticks) })
	workers, subagents := crew.SplitSections(items)
	showHeaders := len(workers) > 0 && len(subagents) > 0
	for i, it := range items {
		if showHeaders {
			switch i {
			case 0:
				wc := len(workers)
				rows = append(rows, func(gtx C) D { return crewSectionHeader(gtx, th, "Workers", wc, false) })
			case len(workers):
				sc := len(subagents)
				rows = append(rows, func(gtx C) D { return crewSectionHeader(gtx, th, "Subagents", sc, true) })
			}
		}
		it := it
		segs := segsByItem[i]
		mpos := mergedPosByItem[i]
		hasM := hasMergedByItem[i]
		lu := s.lane(it.Key)
		rows = append(rows, func(gtx C) D {
			return c.crewLaneCard(gtx, th, env, it, lu, segs, mpos, hasM, now)
		})
	}
	if len(legend) > 0 {
		rows = append(rows, func(gtx C) D { return crewLegendRow(gtx, th, legend) })
	}

	size := gtx.Constraints.Max
	s.scrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: size}.Op())
		return D{Size: size}
	})

	s.list.Axis = layout.Vertical
	gtx.Constraints = layout.Constraints{Min: image.Pt(size.X, 0), Max: image.Pt(size.X, size.Y*91/100)}
	m := op.Record(gtx.Ops)
	d := s.body.Layout(gtx, func(gtx C) D {
		return layout.Inset{Left: 14, Right: 14, Bottom: 12}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: 6, Bottom: 2}.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return layout.Center.Layout(gtx, func(gtx C) D {
							g := image.Pt(gtx.Dp(38), gtx.Dp(4))
							paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceElevated, th.Fg, 0.25), clip.UniformRRect(image.Rectangle{Max: g}, g.Y/2).Op(gtx.Ops))
							return D{Size: g}
						})
					})
				}),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Bottom: 4}.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(crewHit))
						return midFlex(gtx,
							layout.Flexed(1, func(gtx C) D {
								return label(gtx, th, weight(th.UIFont, font.SemiBold), 16.5, th.Fg, 1, "Crew · "+strconv.Itoa(len(items)))
							}),
							layout.Rigid(func(gtx C) D {
								if env.OpenFleet == nil {
									return D{}
								}
								return crewIconButton(gtx, th, &s.fleetBtn, "maximize-2", 17, th.Muted)
							}),
							layout.Rigid(func(gtx C) D {
								return crewIconButton(gtx, th, &s.closeBtn, "x", 18, th.Muted)
							}),
						)
					})
				}),
				layout.Rigid(func(gtx C) D {
					return s.list.Layout(gtx, len(rows), func(gtx C, i int) D { return rows[i](gtx) })
				}),
			)
		})
	})
	call := m.Stop()
	defer op.Offset(image.Pt(0, size.Y-d.Size.Y)).Push(gtx.Ops).Pop()
	r := gtx.Dp(18)
	rect := image.Rectangle{Max: image.Pt(d.Size.X, d.Size.Y+r)}
	paint.FillShape(gtx.Ops, th.BorderStrong, clip.UniformRRect(rect, r).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(image.Rect(0, 1, rect.Max.X, rect.Max.Y), r).Op(gtx.Ops))
	call.Add(gtx.Ops)
}

func (c *chatView) rawWorker(id string) *remote.Worker {
	if c.crewRaw == nil {
		return nil
	}
	return c.crewRaw[id]
}

func workerTargetPane(w *crew.Worker, rw *remote.Worker) string {
	if w.ChatID != "" {
		return w.ChatID
	}
	if w.PaneID != "" {
		return w.PaneID
	}
	if rw != nil {
		if rw.Chat != "" {
			return rw.Chat
		}
		return rw.Pane
	}
	return ""
}

// workerOptions builds the structured Crew answer options for w with phone
// capability checks applied (Answerable + screen-confirmed rw.Answer, CanPress,
// CanForm, Online).
func workerOptions(w *crew.Worker, rw *remote.Worker, env chatEnv) []crew.Option {
	answerable := func(a model.Activity) bool {
		if !remote.Answerable(a) {
			return false
		}
		return rw == nil || rw.Answer
	}
	opts := crew.QuestionOptions(w, env.Online, env.Online && env.CanPress, answerable)
	for i := range opts {
		if !env.Online {
			opts[i].Disabled = true
		}
		if opts[i].FormID != "" && !env.CanForm {
			opts[i].Disabled = true
		}
	}
	return opts
}

func (c *chatView) handleCrewLaneClicks(gtx C, env chatEnv, it crew.Item, lu *crewLaneUI) {
	w := it.Worker
	rw := c.rawWorker(w.ID)
	target := workerTargetPane(w, rw)

	if lu.openBtn.Clicked(gtx) && env.OpenTab != nil {
		c.sheet.open = false
		env.OpenTab(w.ID)
		return
	}
	if lu.killBtn.Clicked(gtx) && env.CanClose && env.Online && !lu.busy {
		lu.confirmKill = true
	}
	if lu.killNoBtn.Clicked(gtx) {
		lu.confirmKill = false
	}
	if lu.killYesBtn.Clicked(gtx) && env.CanClose && env.Online && !lu.busy && env.Do != nil {
		lu.confirmKill = false
		lu.busy = true
		id := w.ID
		env.Do(func(ctx context.Context, api chatAPI) error {
			return api.CloseTab(ctx, id)
		}, func(err error) {
			lu.busy = false
			if err != nil {
				lu.feedback, lu.feedbackErr = sentence(err.Error()), true
				return
			}
			lu.open = false
		})
		return
	}

	if it.State == model.LaneNeedsYou {
		c.handleNeedsYouClicks(gtx, env, w, rw, target, lu)
	}

	// Free-text reply or worker message send (never shown for approvals/forms).
	submitText := false
	for {
		ev, ok := lu.ed.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			submitText = true
		}
	}
	if lu.sendBtn.Clicked(gtx) {
		submitText = true
	}
	if submitText && !lu.busy && env.Online && env.Do != nil {
		txt := strings.TrimSpace(lu.ed.Text())
		if txt == "" {
			return
		}
		// Never allow typed text to answer a pending approval or form.
		if it.State == model.LaneNeedsYou && !crewAllowsFreeText(w, rw) {
			return
		}
		lu.ed.SetText("")
		// Managed chat input request with one question routes through api.Input.
		if it.State == model.LaneNeedsYou && rw != nil && len(rw.Requests) > 0 && rw.Requests[0].Kind == "input" && len(rw.Requests[0].Questions) == 1 && rw.Chat != "" {
			req := rw.Requests[0]
			qID := req.Questions[0].ID
			chatID, reqID := rw.Chat, req.ID
			lu.busy = true
			lu.feedback, lu.feedbackErr = "Sending…", false
			env.Do(func(ctx context.Context, api chatAPI) error {
				return api.Input(ctx, chatID, reqID, map[string][]string{qID: {txt}})
			}, func(err error) {
				lu.busy = false
				if err != nil {
					lu.feedback, lu.feedbackErr = sentence(err.Error()), true
					return
				}
				lu.feedback, lu.feedbackErr = "Delivered", false
			})
			return
		}
		if target == "" {
			lu.feedback, lu.feedbackErr = "No pane available to message", true
			return
		}
		c.sendCrewMessage(env, lu, target, txt)
	}
}

func crewAllowsFreeText(w *crew.Worker, rw *remote.Worker) bool {
	if w.FormID != "" {
		return false
	}
	if w.Activity != nil && w.Activity.State == model.StatePendingApproval {
		return false
	}
	if rw != nil {
		if rw.Question != nil {
			return false
		}
		if len(rw.Requests) > 0 && rw.Requests[0].Kind != "input" {
			return false
		}
	}
	return true
}

func (lu *crewLaneUI) answerClicked(gtx C, i, count int) bool {
	if count > 2 && !lu.answersOpen || i >= len(lu.optBtn) || !lu.optBtn[i].Clicked(gtx) {
		return false
	}
	lu.answersOpen = false
	return true
}

func (c *chatView) handleNeedsYouClicks(gtx C, env chatEnv, w *crew.Worker, rw *remote.Worker, target string, lu *crewLaneUI) {
	if lu.busy || !env.Online || env.Do == nil {
		return
	}
	if lu.answerBtn.Clicked(gtx) {
		lu.answersOpen = !lu.answersOpen
		return
	}
	// 1. Terminal interactive question page (POST /api/question).
	if rw != nil && rw.Question != nil {
		q := rw.Question
		answerQ := func(opt int) {
			lu.busy = true
			lu.feedback, lu.feedbackErr = "Sending…", false
			pane, qid := rw.Pane, q.ID
			env.Do(func(ctx context.Context, api chatAPI) error {
				return api.Question(ctx, pane, qid, opt, "")
			}, func(err error) {
				lu.busy = false
				if err != nil {
					lu.feedback, lu.feedbackErr = sentence(err.Error()), true
					return
				}
				lu.feedback, lu.feedbackErr = "Delivered", false
			})
		}
		for i := range q.Options {
			if lu.answerClicked(gtx, i, len(q.Options)) {
				answerQ(i)
				return
			}
		}
		if q.Submit && lu.qSubmitBtn.Clicked(gtx) {
			answerQ(-1)
			return
		}
		if q.CanBack && lu.qBackBtn.Clicked(gtx) {
			answerQ(-3)
			return
		}
		if q.CanNext && lu.qNextBtn.Clicked(gtx) {
			answerQ(-4)
			return
		}
		return
	}
	// 2. Managed chat pending approval/plan/input request.
	if rw != nil && len(rw.Requests) > 0 && rw.Chat != "" {
		req := rw.Requests[0]
		if req.Kind == "approval" || req.Kind == "plan" {
			decide := func(decision string) {
				lu.busy = true
				lu.feedback, lu.feedbackErr = "Sending…", false
				chatID, reqID := rw.Chat, req.ID
				env.Do(func(ctx context.Context, api chatAPI) error {
					return api.Approve(ctx, chatID, reqID, decision, "")
				}, func(err error) {
					lu.busy = false
					if err != nil {
						lu.feedback, lu.feedbackErr = sentence(err.Error()), true
						return
					}
					lu.feedback, lu.feedbackErr = "Delivered", false
				})
			}
			if len(lu.optBtn) >= 1 && lu.optBtn[0].Clicked(gtx) {
				decide("allow")
				return
			}
			if len(lu.optBtn) >= 2 && lu.optBtn[1].Clicked(gtx) {
				decide("deny")
				return
			}
			return
		}
		if req.Kind == "input" && len(req.Questions) > 0 {
			q := req.Questions[0]
			for i, o := range q.Options {
				if lu.answerClicked(gtx, i, len(q.Options)) {
					lu.busy = true
					lu.feedback, lu.feedbackErr = "Sending…", false
					chatID, reqID, qid, lbl := rw.Chat, req.ID, q.ID, o.Label
					env.Do(func(ctx context.Context, api chatAPI) error {
						return api.Input(ctx, chatID, reqID, map[string][]string{qid: {lbl}})
					}, func(err error) {
						lu.busy = false
						if err != nil {
							lu.feedback, lu.feedbackErr = sentence(err.Error()), true
							return
						}
						lu.feedback, lu.feedbackErr = "Delivered", false
					})
					return
				}
			}
		}
		return
	}
	// 3. Structured daemon Crew options (FormAnswer, Answer, Press, or 1-based digit).
	opts := workerOptions(w, rw, env)
	for i, opt := range opts {
		if !lu.answerClicked(gtx, i, len(opts)) {
			continue
		}
		if opt.Disabled {
			return
		}
		switch {
		case opt.FormID != "":
			lu.busy = true
			lu.feedback, lu.feedbackErr = "Sending…", false
			fid, fbtn, fcancel := opt.FormID, opt.FormButtonID, opt.FormCancel
			env.Do(func(ctx context.Context, api chatAPI) error {
				return api.FormAnswer(ctx, fid, fbtn, fcancel)
			}, func(err error) {
				lu.busy = false
				if err != nil {
					lu.feedback, lu.feedbackErr = sentence(err.Error()), true
					return
				}
				lu.feedback, lu.feedbackErr = "Delivered", false
			})
		case opt.Approval:
			// Never send typed text for a permission approval: always use proto.Answer.
			if w.PaneID == "" || w.ChatID != "" {
				return
			}
			var at int64
			if rw != nil && rw.At != 0 {
				at = rw.At
			} else if w.Activity != nil {
				at = w.Activity.UpdatedAt.UnixNano()
			}
			lu.busy = true
			lu.feedback, lu.feedbackErr = "Sending…", false
			pane, allow := w.PaneID, opt.Allow
			env.Do(func(ctx context.Context, api chatAPI) error {
				return api.Answer(ctx, pane, at, allow)
			}, func(err error) {
				lu.busy = false
				if err != nil {
					lu.feedback, lu.feedbackErr = sentence(err.Error()), true
					return
				}
				lu.feedback, lu.feedbackErr = "Delivered", false
			})
		case opt.Menu:
			// Never send typed text for a TUI menu: always use proto.Press.
			if w.PaneID == "" || !env.CanPress {
				return
			}
			var at int64
			if rw != nil && rw.At != 0 {
				at = rw.At
			} else if w.Activity != nil {
				at = w.Activity.UpdatedAt.UnixNano()
			}
			lu.busy = true
			lu.feedback, lu.feedbackErr = "Sending…", false
			pane, lbl := w.PaneID, opt.SendText
			env.Do(func(ctx context.Context, api chatAPI) error {
				return api.Press(ctx, pane, at, lbl)
			}, func(err error) {
				lu.busy = false
				if err != nil {
					lu.feedback, lu.feedbackErr = sentence(err.Error()), true
					return
				}
				lu.feedback, lu.feedbackErr = "Delivered", false
			})
		default:
			if target == "" {
				return
			}
			c.sendCrewMessage(env, lu, target, opt.SendText)
		}
		return
	}
}

func crewAskSignature(w *crew.Worker, rw *remote.Worker) crewAskSig {
	var sig crewAskSig
	if w != nil {
		sig.formID = w.FormID
		if w.Activity != nil {
			sig.at = w.Activity.UpdatedAt.UnixNano()
		}
	}
	if rw != nil {
		sig.pane, sig.chat = rw.Pane, rw.Chat
		if rw.At != 0 {
			sig.at = rw.At
		}
		if rw.Question != nil {
			sig.qID = rw.Question.ID
		}
		if len(rw.Requests) > 0 {
			sig.reqID = rw.Requests[0].ID
		}
	}
	return sig
}

func crewPeekSignature(it crew.Item, rw *remote.Worker) crewPeekSig {
	sig := crewPeekSig{state: it.State}
	if it.Worker != nil {
		sig.queued = it.Worker.Queued
		if it.Worker.Activity != nil {
			sig.at = it.Worker.Activity.UpdatedAt.UnixNano()
		}
	}
	if rw != nil {
		if rw.At != 0 {
			sig.at = rw.At
		}
		if n := len(rw.Queue); n > sig.queued {
			sig.queued = n
		}
	}
	return sig
}

func (c *chatView) sendCrewMessage(env chatEnv, lu *crewLaneUI, target, text string) {
	lu.busy = true
	lu.feedback, lu.feedbackErr = "Sending…", false
	var res remote.SendResult
	env.Do(func(ctx context.Context, api chatAPI) error {
		var err error
		res, err = api.SendReport(ctx, target, text)
		return err
	}, func(err error) {
		lu.busy = false
		if err != nil {
			lu.feedback, lu.feedbackErr = sentence(err.Error()), true
			return
		}
		switch {
		case res.Queued:
			if res.Reason != "" {
				lu.feedback = "Queued · " + res.Reason
			} else {
				lu.feedback = "Queued"
			}
		case res.Delivered:
			lu.feedback = "Delivered"
		default:
			// Older daemons answer /api/send with only {"id": N}.
			lu.feedback = "Sent"
		}
		lu.feedbackErr = false
	})
}

// maybeFetchPeek loads a worker's redacted peek on demand while its drawer is open.
func (c *chatView) maybeFetchPeek(env chatEnv, it crew.Item, lu *crewLaneUI, now time.Time) {
	if !env.CanPeek || !env.Online || env.Do == nil || lu.peekLoading || it.Worker == nil {
		return
	}
	rw := c.rawWorker(it.Worker.ID)
	sig := crewPeekSignature(it, rw)
	staleWorking := env.Now.IsZero() && crew.IsWorkingLane(it) && now.Sub(lu.peekAt) >= 3*time.Second
	if lu.peekLoaded && lu.peekSig == sig && !staleWorking {
		return
	}
	lu.peekLoading = true
	tabID := it.Worker.ID
	paneID := workerTargetPane(it.Worker, rw)
	var lines []remote.PeekLine
	env.Do(func(ctx context.Context, api chatAPI) error {
		var err error
		lines, err = api.Peek(ctx, tabID, paneID)
		return err
	}, func(err error) {
		lu.peekLoading = false
		lu.peekSig = sig
		lu.peekAt = now
		if err == nil {
			lu.peekLoaded = true
			lu.peek = remote.ToCrewLines(lines)
		}
	})
}

func crewNeedsBanner(gtx C, th *theme.Theme, text string) D {
	fill := theme.Mix(th.SurfaceElevated, th.Yellow, 0.14)
	ring := theme.Mix(th.Border, th.Yellow, 0.45)
	return layout.Inset{Bottom: 8}.Layout(gtx, func(gtx C) D {
		return box(gtx, fill, ring, 10, layout.Inset{Left: 12, Right: 12, Top: 7, Bottom: 7}, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return circle(gtx, th.Yellow, 8) }),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 13, th.Readable(th.Yellow, fill), 2, text)
				}),
			)
		})
	})
}

// crewSectionHeader draws a quiet divider matching the sidebar's machine
// header: muted label on the left, a hairline filling the room, and the
// section count on the right.
func crewSectionHeader(gtx C, th *theme.Theme, title string, count int, topGap bool) D {
	top := unit.Dp(2)
	if topGap {
		top = unit.Dp(8)
	}
	return layout.Inset{Top: top, Bottom: 6, Left: 4, Right: 4}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return midFlex(gtx,
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.SemiBold), 12.5, th.Readable(th.Muted, th.SurfaceElevated), 1, title)
			}),
			layout.Rigid(layout.Spacer{Width: 7}.Layout),
			layout.Flexed(1, func(gtx C) D {
				w, m, lw := gtx.Constraints.Max.X, gtx.Dp(2), max(gtx.Dp(1), 1)
				paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceElevated, th.Fg, 0.10), clip.Rect{Min: image.Pt(m, 0), Max: image.Pt(max(w-m, m), lw)}.Op())
				return D{Size: image.Pt(w, lw)}
			}),
			layout.Rigid(layout.Spacer{Width: 7}.Layout),
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, th.UIFont, 12, th.Muted, 1, strconv.Itoa(count))
			}),
		)
	})
}

// crewAxisRow draws at most 3 proportional ticks aligned to the 12dp inner
// horizontal padding of every lane card's track below it.
func crewAxisRow(gtx C, th *theme.Theme, ticks []string) D {
	return layout.Inset{Left: 12, Right: 12, Bottom: 5}.Layout(gtx, func(gtx C) D {
		w := gtx.Constraints.Max.X
		n := len(ticks)
		if n == 0 || w <= 0 {
			return D{Size: image.Pt(w, 0)}
		}
		calls := make([]op.CallOp, n)
		dims := make([]D, n)
		h := 0
		mg := gtx
		mg.Constraints.Min = image.Point{}
		for i, lbl := range ticks {
			m := op.Record(gtx.Ops)
			dims[i] = label(mg, th, th.MonoFont, 11, th.TextQuiet, 1, lbl)
			calls[i] = m.Stop()
			h = max(h, dims[i].Size.Y)
		}
		chosen, xs := placeAxisTicks(dims, w, gtx.Dp(16))
		for k, idx := range chosen {
			o := op.Offset(image.Pt(xs[k], 0)).Push(gtx.Ops)
			calls[idx].Add(gtx.Ops)
			o.Pop()
		}
		return D{Size: image.Pt(w, h)}
	})
}

func placeAxisTicks(dims []D, w, minGap int) (chosen, xs []int) {
	n := len(dims)
	place := func(idxs []int) ([]int, bool) {
		pos := make([]int, len(idxs))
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
			if k > 0 && px < pos[k-1]+dims[idxs[k-1]].Size.X+minGap {
				return nil, false
			}
			pos[k] = px
		}
		return pos, true
	}
	all := make([]int, n)
	for i := range n {
		all[i] = i
	}
	cands := [][]int{all}
	if n > 2 {
		cands = append(cands, []int{0, n - 1})
	}
	for _, cand := range cands {
		if pos, ok := place(cand); ok {
			return cand, pos
		}
	}
	if n == 1 {
		return []int{0}, []int{0}
	}
	return []int{0, n - 1}, []int{0, max(0, w-dims[n-1].Size.X)}
}

func (c *chatView) crewLaneCard(gtx C, th *theme.Theme, env chatEnv, it crew.Item, lu *crewLaneUI, segs []crew.Seg, mergedPos float32, hasMerged bool, now time.Time) D {
	ring := th.BorderSubtle
	if it.State == model.LaneNeedsYou {
		ring = theme.Mix(th.BorderSubtle, th.Yellow, 0.50)
	}
	cardFill := th.Surface
	return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
		return box(gtx, cardFill, ring, 12, layout.Inset{}, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			var fl *graph.Lane
			if env.FleetLane != nil && it.Worker != nil {
				fl = env.FleetLane(it.Worker.ID)
			}
			rowItem := mergeFleetCrewItem(it, fl)
			children := []layout.FlexChild{
				layout.Rigid(func(gtx C) D {
					return crewLaneBar(gtx, th, rowItem, lu, cardFill, segs, mergedPos, hasMerged, crewBadges(fl, now), now)
				}),
			}
			if lu.open && (it.Worker == nil || !it.Worker.QueuedTask) {
				children = append(children,
					layout.Rigid(func(gtx C) D { return divider(gtx, th.BorderSubtle) }),
					layout.Rigid(func(gtx C) D { return c.crewLaneDrawer(gtx, th, env, it, lu, now, true) }),
				)
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
		})
	})
}

func mergeFleetCrewItem(it crew.Item, fl *graph.Lane) crew.Item {
	if it.Worker == nil || fl == nil {
		return it
	}
	w := *it.Worker
	hadTitle := w.Title != ""
	crew.FillFromFleetLane(&w, fl)
	if !hadTitle && w.Title != "" {
		it.Name = w.Title
	}
	it.Worker = &w
	return it
}

// crewLaneBar draws the phone lane row with role, model, state, time and idle
// reason, plus the shared time track. Hit target is at least 50dp tall.
func crewLaneBar(gtx C, th *theme.Theme, it crew.Item, lu *crewLaneUI, cardFill color.NRGBA, segs []crew.Seg, mergedPos float32, hasMerged bool, badges laneBadges, now time.Time) D {
	spinning := crew.IsWorkingLane(it)
	return lu.btn.Layout(gtx, func(gtx C) D {
		pointer.CursorPointer.Add(gtx.Ops)
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 12, Right: 12, Top: 8, Bottom: 8}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(34))
			nameCol := th.Fg
			if it.State == model.LaneNeedsYou || (it.Worker != nil && crew.WorkerSilent(it.Worker, now)) {
				nameCol = th.Readable(th.Yellow, cardFill)
			}
			chev := "chevron-right"
			if lu.open {
				chev = icDown
			}
			rows := []layout.FlexChild{
				layout.Rigid(func(gtx C) D {
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D { return crewLaneMark(gtx, th, it, cardFill, spinning) }),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Flexed(1, func(gtx C) D {
							return label(gtx, th, weight(th.UIFont, font.Medium), 14.5, nameCol, 1, it.Name)
						}),
						layout.Rigid(func(gtx C) D {
							// Keep meter badge on line 1; role + model sit on line 2.
							return laneBadges{meter: badges.meter, over: badges.over}.layout(gtx, th, cardFill)
						}),
						layout.Rigid(func(gtx C) D {
							if it.Subagent == nil {
								return D{}
							}
							return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D {
								return box(gtx, color.NRGBA{}, th.BorderStrong, 4, layout.Inset{Left: 5, Right: 5, Top: 1, Bottom: 1}, func(gtx C) D {
									return label(gtx, th, weight(th.UIFont, font.Medium), 10.5, th.TextQuiet, 1, "subagent")
								})
							})
						}),
						layout.Rigid(func(gtx C) D {
							if it.Worker != nil && it.Worker.QueuedTask {
								return D{}
							}
							return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D {
								return glyph(gtx, chev, 15, th.Muted)
							})
						}),
					)
				}),
			}
			if it.Worker != nil {
				w := it.Worker
				face := sidebar.FaceFor(nil, w.Agent, w.Face)
				role := crew.RoleTitle(w.Agent, face)
				mdl := cmp.Or(chatin.DriverLabel(crew.RosterModelName(w.Model), w.Effort), w.Driver, badges.driver)
				roleModel := crew.RoleModelText(role, mdl, w.Provider)
				stateTxt := crew.StateSummary(w, now)
				stateCol := th.Readable(crewStateColor(th, w, now), cardFill)
				rows = append(rows,
					layout.Rigid(layout.Spacer{Height: 4}.Layout),
					layout.Rigid(func(gtx C) D {
						return layout.Inset{Left: 22}.Layout(gtx, func(gtx C) D {
							var ps []layout.FlexChild
							if face != nil {
								ps = append(ps, layout.Rigid(func(gtx C) D {
									return sidebar.DrawFace(gtx, th, nil, "", *face, w.Provider, gtx.Dp(16), cardFill, 1)
								}), layout.Rigid(layout.Spacer{Width: 6}.Layout))
							} else if w.Provider != "" {
								ps = append(ps, layout.Rigid(func(gtx C) D {
									return sidebar.AgentMark(gtx, w.Provider, gtx.Dp(14), sidebar.AgentColor(w.Provider, th.Fg))
								}), layout.Rigid(layout.Spacer{Width: 6}.Layout))
							}
							if roleModel != "" {
								ps = append(ps, layout.Flexed(1, func(gtx C) D {
									return label(gtx, th, th.UIFont, 12, th.Readable(th.Muted, cardFill), 1, roleModel)
								}))
							} else {
								ps = append(ps, layout.Flexed(1, func(gtx C) D { return D{} }))
							}
							if stateTxt != "" && len(stateTxt) <= 28 {
								ps = append(ps, layout.Rigid(layout.Spacer{Width: 8}.Layout), layout.Rigid(func(gtx C) D {
									return label(gtx, th, weight(th.UIFont, font.Medium), 12, stateCol, 1, stateTxt)
								}))
							}
							return midFlex(gtx, ps...)
						})
					}),
				)
				if len(stateTxt) > 28 {
					rows = append(rows,
						layout.Rigid(layout.Spacer{Height: 2}.Layout),
						layout.Rigid(func(gtx C) D {
							return layout.Inset{Left: 22}.Layout(gtx, func(gtx C) D {
								return label(gtx, th, weight(th.UIFont, font.Medium), 12, stateCol, 2, stateTxt)
							})
						}),
					)
				}
			} else if it.Subagent != nil {
				s := it.Subagent
				st, stLane, _ := crew.SubagentStatus(s, now)
				mdl := chatin.DriverLabel(crew.RosterModelName(s.Model), "")
				meta := crew.RoleModelText(s.Type, mdl, "")
				if meta != "" || st != "" {
					stCol := th.Readable(crewLaneColor(th, stLane), cardFill)
					rows = append(rows,
						layout.Rigid(layout.Spacer{Height: 4}.Layout),
						layout.Rigid(func(gtx C) D {
							return layout.Inset{Left: 22}.Layout(gtx, func(gtx C) D {
								var ps []layout.FlexChild
								if meta != "" {
									ps = append(ps, layout.Flexed(1, func(gtx C) D {
										return label(gtx, th, th.UIFont, 12, th.Readable(th.Muted, cardFill), 1, meta)
									}))
								} else {
									ps = append(ps, layout.Flexed(1, func(gtx C) D { return D{} }))
								}
								if st != "" {
									ps = append(ps, layout.Rigid(layout.Spacer{Width: 8}.Layout), layout.Rigid(func(gtx C) D {
										return label(gtx, th, weight(th.UIFont, font.Medium), 12, stCol, 1, st)
									}))
								}
								return midFlex(gtx, ps...)
							})
						}),
					)
				}
			}
			if it.Worker == nil || !it.Worker.QueuedTask {
				rows = append(rows,
					layout.Rigid(layout.Spacer{Height: 6}.Layout),
					layout.Rigid(func(gtx C) D {
						return crewTrack(gtx, th, cardFill, segs, mergedPos, hasMerged)
					}),
				)
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
		})
		call := m.Stop()
		if lu.btn.Pressed() {
			rad := gtx.Dp(11)
			rr := clip.RRect{Rect: image.Rectangle{Max: d.Size}, NW: rad, NE: rad, SE: rad, SW: rad}
			if lu.open {
				rr.SE, rr.SW = 0, 0
			}
			paint.FillShape(gtx.Ops, th.Pressed, rr.Op(gtx.Ops))
		}
		call.Add(gtx.Ops)
		return d
	})
}

func crewStateColor(th *theme.Theme, w *crew.Worker, now time.Time) color.NRGBA {
	if w == nil {
		return th.Muted
	}
	if w.State == model.LaneNeedsYou || crew.WorkerSilent(w, now) {
		return th.Yellow
	}
	if crew.TimeboxOver(w, now) {
		return th.Yellow
	}
	return crewLaneColor(th, w.State)
}

func crewLaneMark(gtx C, th *theme.Theme, it crew.Item, base color.NRGBA, spinning bool) D {
	slot := gtx.Dp(14)
	if spinning {
		sz := gtx.Dp(13)
		o := op.Offset(image.Pt((slot-sz)/2, (slot-sz)/2)).Push(gtx.Ops)
		spinner(gtx, 13, th.Blue)
		o.Pop()
		return D{Size: image.Pt(slot, slot)}
	}
	col := crewItemColor(th, it)
	sz := gtx.Dp(8)
	if it.State == model.LaneNeedsYou {
		halo := gtx.Dp(3)
		o := op.Offset(image.Pt((slot-sz)/2-halo, (slot-sz)/2-halo)).Push(gtx.Ops)
		paint.FillShape(gtx.Ops, theme.Mix(base, col, 0.22), clip.Ellipse{Max: image.Pt(sz+2*halo, sz+2*halo)}.Op(gtx.Ops))
		o.Pop()
	}
	o := op.Offset(image.Pt((slot-sz)/2, (slot-sz)/2)).Push(gtx.Ops)
	paint.FillShape(gtx.Ops, col, clip.Ellipse{Max: image.Pt(sz, sz)}.Op(gtx.Ops))
	o.Pop()
	return D{Size: image.Pt(slot, slot)}
}

func crewItemColor(th *theme.Theme, it crew.Item) color.NRGBA {
	switch it.State {
	case model.LanePROpen:
		return th.Purple
	case model.LaneMerged:
		return th.Green
	case model.LaneDone:
		return th.StateDone
	case model.LaneIdle:
		return th.Muted
	case model.LaneFailed:
		return th.Red
	case model.LaneNeedsYou:
		return th.Yellow
	case model.LaneWorking, model.LaneCI:
		return th.Blue
	}
	switch it.Group {
	case model.WorkNeedsYou:
		return th.Yellow
	case model.WorkBlocked:
		return th.Red
	case model.WorkMoving:
		return th.Blue
	default:
		return th.Muted
	}
}

func crewTrack(gtx C, th *theme.Theme, cardFill color.NRGBA, segs []crew.Seg, mergedPos float32, hasMerged bool) D {
	tw := gtx.Constraints.Max.X
	barH := gtx.Dp(12)
	padY := gtx.Dp(3)
	totalH := barH + 2*padY
	if tw <= 0 {
		return D{Size: image.Pt(0, totalH)}
	}
	trackBg := theme.Mix(cardFill, th.Bg, 0.55)
	trad := gtx.Dp(3)
	trackR := image.Rect(0, padY, tw, padY+barH)
	paint.FillShape(gtx.Ops, trackBg, clip.UniformRRect(trackR, trad).Op(gtx.Ops))
	minW := gtx.Dp(4)
	for _, seg := range segs {
		x0 := int(math.Round(float64(seg.Start) * float64(tw)))
		x1 := int(math.Round(float64(seg.End) * float64(tw)))
		if x1-x0 < minW {
			x1 = min(tw, x0+minW)
			x0 = max(0, x1-minW)
		}
		drawCrewSegment(gtx, th, image.Rect(x0, padY, x1, padY+barH), trad, trackBg, seg.State)
	}
	if hasMerged {
		tickW := gtx.Dp(2)
		tx := max(0, min(tw-tickW, int(math.Round(float64(mergedPos)*float64(tw)))-tickW))
		tr := image.Rect(tx, 0, tx+tickW, totalH)
		paint.FillShape(gtx.Ops, th.Green, clip.UniformRRect(tr, gtx.Dp(1)).Op(gtx.Ops))
	}
	nowW := max(1, gtx.Dp(1))
	nr := image.Rect(max(0, tw-nowW), 0, tw, totalH)
	paint.FillShape(gtx.Ops, theme.Mix(th.Bg, th.Fg, 0.35), clip.Rect(nr).Op())
	return D{Size: image.Pt(tw, totalH)}
}

// drawCrewSegment uses the exact desktop Crew segment palette and CI diagonal
// stripes from internal/ui/panel/crew.go.
func drawCrewSegment(gtx C, th *theme.Theme, r image.Rectangle, rad int, bg color.NRGBA, st model.LaneState) {
	if r.Empty() {
		return
	}
	if st == model.LaneCI {
		cl := clip.UniformRRect(r, rad).Push(gtx.Ops)
		paint.FillShape(gtx.Ops, theme.Mix(bg, th.Blue, 0.30), clip.Rect(r).Op())
		pitch := max(4, gtx.Dp(6))
		var p clip.Path
		p.Begin(gtx.Ops)
		h := r.Dy()
		for x := r.Min.X - h; x < r.Max.X+h; x += pitch {
			p.MoveTo(f32.Pt(float32(x), float32(r.Max.Y)))
			p.LineTo(f32.Pt(float32(x+h), float32(r.Min.Y)))
		}
		paint.FillShape(gtx.Ops, theme.Mix(bg, th.Blue, 0.75), clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(2.5))}.Op())
		cl.Pop()
		return
	}
	var col color.NRGBA
	switch st {
	case model.LaneWorking:
		col = theme.Mix(bg, th.Blue, 0.55)
	case model.LanePROpen:
		col = theme.Mix(bg, th.Purple, 0.60)
	case model.LaneNeedsYou:
		col = theme.Mix(bg, th.Yellow, 0.80)
	case model.LaneFailed:
		col = theme.Mix(bg, th.Red, 0.70)
	case model.LaneDone:
		col = theme.Mix(bg, th.Green, 0.55)
	case model.LaneMerged:
		col = th.Green
	default:
		col = theme.Mix(bg, th.Muted, 0.45)
	}
	paint.FillShape(gtx.Ops, col, clip.UniformRRect(r, rad).Op(gtx.Ops))
}

func (c *chatView) crewLaneDrawer(gtx C, th *theme.Theme, env chatEnv, it crew.Item, lu *crewLaneUI, now time.Time, showStatus bool) D {
	var summary string
	if showStatus || it.State != model.LaneNeedsYou {
		summary = lu.summaryCache.Get(it, now)
	}
	return layout.Inset{Left: 12, Right: 12, Top: 8, Bottom: 10}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		var children []layout.FlexChild
		switch {
		case it.Subagent != nil:
			children = crewSubagentDrawer(th, it.Subagent, now)
		case it.State == model.LaneNeedsYou:
			children = c.crewNeedsYouDrawer(th, env, it.Worker, lu, summary, now, showStatus)
		default:
			children = c.crewWorkerDrawer(th, env, it.Worker, lu, summary, now)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

func (c *chatView) crewNeedsYouDrawer(th *theme.Theme, env chatEnv, w *crew.Worker, lu *crewLaneUI, summary string, now time.Time, showStatus bool) []layout.FlexChild {
	rw := c.rawWorker(w.ID)
	since := crewWorkerSince(w, now, true)
	rows := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			var state model.LaneState
			if showStatus {
				state = model.LaneNeedsYou
			}
			return crewMetaRow(gtx, th, state, w.PR, since, false)
		}),
	}
	if summary != "" {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: 5}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 12, th.TextQuiet, 2, summary)
			})
		}))
	}
	rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout))

	// Question text.
	qText := crew.QuestionText(w)
	if rw != nil {
		if rw.Question != nil && rw.Question.Prompt != "" {
			qText = rw.Question.Prompt
		} else if len(rw.Requests) > 0 {
			req := rw.Requests[0]
			switch {
			case req.Command != "":
				qText = "Approve command: " + firstLine(req.Command)
			case req.Detail != "":
				qText = req.Detail
			case len(req.Questions) > 0 && req.Questions[0].Prompt != "":
				qText = req.Questions[0].Prompt
			}
		}
	}
	rows = append(rows, layout.Rigid(func(gtx C) D {
		return label(gtx, th, th.UIFont, 14.5, th.Fg, 0, qText)
	}))

	if w.AllowBlocked != "" {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 6}.Layout), layout.Rigid(func(gtx C) D {
			return label(gtx, th, th.UIFont, 12.5, th.Readable(th.Yellow, th.Surface), 0, w.AllowBlocked)
		}))
	}

	switch {
	case rw != nil && rw.Question != nil:
		q := rw.Question
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 10}.Layout))
		for i := range lu.answerChoices(th, env, len(q.Options), &rows) {
			o := q.Options[i]
			btn := &lu.optBtn[i]
			lbl := o.Label
			if q.Multi {
				if o.Selected {
					lbl = "[x] " + lbl
				} else {
					lbl = "[ ] " + lbl
				}
			}
			disabled := lu.busy || !env.Online
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
					return crewAnswerButton(gtx, th, btn, strconv.Itoa(i+1), lbl, o.Selected, false, disabled)
				})
			}))
		}
		if q.Submit {
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
					return crewActionButton(gtx, th, &lu.qSubmitBtn, "Submit", crewBtnAccent, lu.busy || !env.Online)
				})
			}))
		}
		if q.CanBack || q.CanNext {
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
					return layout.Flex{}.Layout(gtx,
						layout.Flexed(1, func(gtx C) D {
							if !q.CanBack {
								return D{}
							}
							return crewActionButton(gtx, th, &lu.qBackBtn, "Back", crewBtnPlain, lu.busy || !env.Online)
						}),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Flexed(1, func(gtx C) D {
							if !q.CanNext {
								return D{}
							}
							return crewActionButton(gtx, th, &lu.qNextBtn, "Next", crewBtnPlain, lu.busy || !env.Online)
						}),
					)
				})
			}))
		}
	case rw != nil && len(rw.Requests) > 0 && rw.Chat != "":
		req := rw.Requests[0]
		if req.Kind == "approval" || req.Kind == "plan" {
			for len(lu.optBtn) < 2 {
				lu.optBtn = append(lu.optBtn, widget.Clickable{})
			}
			disabled := lu.busy || !env.Online
			rows = append(rows, layout.Rigid(layout.Spacer{Height: 10}.Layout), layout.Rigid(func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						return crewActionButton(gtx, th, &lu.optBtn[0], "Allow", crewBtnAccent, disabled)
					}),
					layout.Rigid(layout.Spacer{Width: 8}.Layout),
					layout.Flexed(1, func(gtx C) D {
						return crewActionButton(gtx, th, &lu.optBtn[1], "Deny", crewBtnDanger, disabled)
					}),
				)
			}))
		} else if req.Kind == "input" && len(req.Questions) > 0 && len(req.Questions[0].Options) > 0 {
			opts := req.Questions[0].Options
			rows = append(rows, layout.Rigid(layout.Spacer{Height: 10}.Layout))
			for i := range lu.answerChoices(th, env, len(opts), &rows) {
				btn := &lu.optBtn[i]
				lbl := opts[i].Label
				disabled := lu.busy || !env.Online
				rows = append(rows, layout.Rigid(func(gtx C) D {
					return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
						return crewAnswerButton(gtx, th, btn, strconv.Itoa(i+1), lbl, false, false, disabled)
					})
				}))
			}
		}
	default:
		opts := workerOptions(w, rw, env)
		if len(opts) > 0 {
			rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout))
			n := lu.answerChoices(th, env, len(opts), &rows)
			if len(opts) == 2 && opts[0].Approval && opts[1].Approval {
				rows = append(rows, layout.Rigid(func(gtx C) D {
					return layout.Flex{}.Layout(gtx,
						layout.Flexed(1, func(gtx C) D {
							return crewActionButton(gtx, th, &lu.optBtn[0], opts[0].Label, crewBtnAccent, opts[0].Disabled || lu.busy)
						}),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Flexed(1, func(gtx C) D {
							return crewActionButton(gtx, th, &lu.optBtn[1], opts[1].Label, crewBtnDanger, opts[1].Disabled || lu.busy)
						}),
					)
				}))
			} else if len(opts) == 2 && len([]rune(opts[0].Label)) <= 16 && len([]rune(opts[1].Label)) <= 16 {
				rows = append(rows, layout.Rigid(func(gtx C) D {
					return layout.Flex{}.Layout(gtx,
						layout.Flexed(1, func(gtx C) D {
							return crewAnswerButton(gtx, th, &lu.optBtn[0], "1", opts[0].Label, opts[0].Approval && opts[0].Allow, opts[0].FormCancel || (opts[0].Approval && !opts[0].Allow), opts[0].Disabled || lu.busy)
						}),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Flexed(1, func(gtx C) D {
							return crewAnswerButton(gtx, th, &lu.optBtn[1], "2", opts[1].Label, opts[1].Approval && opts[1].Allow, opts[1].FormCancel || (opts[1].Approval && !opts[1].Allow), opts[1].Disabled || lu.busy)
						}),
					)
				}))
			} else {
				for i, opt := range opts[:n] {
					btn := &lu.optBtn[i]
					idx := strconv.Itoa(i + 1)
					rows = append(rows, layout.Rigid(func(gtx C) D {
						return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
							return crewAnswerButton(gtx, th, btn, idx, opt.Label, opt.Approval && opt.Allow, opt.FormCancel || (opt.Approval && !opt.Allow), opt.Disabled || lu.busy)
						})
					}))
				}
			}
		}
	}

	// Reply box for non-approval, non-form questions.
	if crewAllowsFreeText(w, rw) && workerTargetPane(w, rw) != "" {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout), layout.Rigid(func(gtx C) D {
			return crewSendRow(gtx, th, &lu.ed, &lu.edBox, &lu.sendBtn, "Or type a reply…", lu.busy || !env.Online)
		}))
	}

	if lu.feedback != "" {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 6}.Layout), layout.Rigid(func(gtx C) D {
			return crewFeedbackLine(gtx, th, lu)
		}))
	}
	if rw != nil && (rw.Queued > 0 || len(rw.Queue) > 0) {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout), layout.Rigid(func(gtx C) D {
			return crewQueuedBox(gtx, th, rw.Queued, rw.Queue)
		}))
	}
	rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout), layout.Rigid(func(gtx C) D {
		return crewWorkerFooter(gtx, th, env, lu)
	}))
	return rows
}

func (lu *crewLaneUI) answerChoices(th *theme.Theme, env chatEnv, n int, rows *[]layout.FlexChild) int {
	if n > 2 {
		*rows = append(*rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
				return crewActionButton(gtx, th, &lu.answerBtn, "Choose an answer ▾", crewBtnPlain, lu.busy || !env.Online)
			})
		}))
		if !lu.answersOpen {
			return 0
		}
	}
	if len(lu.optBtn) < n {
		lu.optBtn = make([]widget.Clickable, n)
	}
	return n
}

func (c *chatView) crewWorkerDrawer(th *theme.Theme, env chatEnv, w *crew.Worker, lu *crewLaneUI, summary string, now time.Time) []layout.FlexChild {
	rw := c.rawWorker(w.ID)
	since := crewWorkerSince(w, now, false)
	spinning := w.State == model.LaneWorking || w.State == model.LaneCI
	rows := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			return crewMetaRow(gtx, th, w.State, w.PR, since, spinning)
		}),
	}
	if summary != "" {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: 5}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 12, th.TextQuiet, 2, summary)
			})
		}))
	}
	rows = append(rows,
		layout.Rigid(layout.Spacer{Height: 8}.Layout),
		layout.Rigid(func(gtx C) D {
			return crewPeekBox(gtx, th, lu.peek, lu.peekLoading && !lu.peekLoaded)
		}),
	)
	if rw != nil && (rw.Queued > 0 || len(rw.Queue) > 0) {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout), layout.Rigid(func(gtx C) D {
			return crewQueuedBox(gtx, th, rw.Queued, rw.Queue)
		}))
	}
	if workerTargetPane(w, rw) != "" {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout), layout.Rigid(func(gtx C) D {
			return crewSendRow(gtx, th, &lu.ed, &lu.edBox, &lu.sendBtn, "Message "+w.Name+"…", lu.busy || !env.Online)
		}))
	}
	if lu.feedback != "" {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 6}.Layout), layout.Rigid(func(gtx C) D {
			return crewFeedbackLine(gtx, th, lu)
		}))
	}
	rows = append(rows, layout.Rigid(layout.Spacer{Height: 10}.Layout), layout.Rigid(func(gtx C) D {
		return crewWorkerFooter(gtx, th, env, lu)
	}))
	return rows
}

func crewSubagentDrawer(th *theme.Theme, s *flow.Subagent, now time.Time) []layout.FlexChild {
	st := model.LaneDone
	if s.Running() {
		st = model.LaneWorking
	} else if s.Failed {
		st = model.LaneFailed
	}
	since := ""
	if !s.Start.IsZero() {
		end := s.End
		if end.IsZero() {
			end = now
		}
		if dur := end.Sub(s.Start).Round(time.Second); dur > 0 {
			since = dur.String()
		}
	}
	if s.Type != "" && since != "" {
		since = s.Type + " · " + since
	} else if s.Type != "" {
		since = s.Type
	}
	rows := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			return crewMetaRow(gtx, th, st, nil, since, s.Running())
		}),
	}
	if p := strings.TrimSpace(s.Prompt); p != "" {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout), layout.Rigid(func(gtx C) D {
			return label(gtx, th, th.UIFont, 13.5, th.Fg, 3, p)
		}))
	}
	if lat := strings.TrimSpace(s.Latest); lat != "" {
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 6}.Layout), layout.Rigid(func(gtx C) D {
			return label(gtx, th, th.UIFont, 13, th.TextQuiet, 4, lat)
		}))
	}
	if len(s.Calls) > 0 {
		calls := s.Calls
		if len(calls) > 6 {
			calls = calls[len(calls)-6:]
		}
		lines := make([]crew.ScreenLine, len(calls))
		for i, cl := range calls {
			tone := crew.ToneMuted
			if cl.Running {
				tone = crew.ToneBlue
			} else if cl.Failed {
				tone = crew.ToneRed
			}
			txt := cl.Tool
			if cl.Arg != "" {
				txt += " " + cl.Arg
			}
			lines[i] = crew.ScreenLine{Text: txt, Tone: tone}
		}
		rows = append(rows, layout.Rigid(layout.Spacer{Height: 8}.Layout), layout.Rigid(func(gtx C) D {
			return crewPeekBox(gtx, th, lines, false)
		}))
	}
	return rows
}

func crewMetaRow(gtx C, th *theme.Theme, st model.LaneState, pr *model.PR, since string, spinning bool) D {
	return midFlex(gtx,
		layout.Rigid(func(gtx C) D {
			if st == "" {
				return D{}
			}
			return crewStatusPill(gtx, th, st, spinning)
		}),
		layout.Rigid(func(gtx C) D {
			if pr == nil {
				return D{}
			}
			txt, prSt := crew.PRBadge(pr)
			return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D { return crewBadgePill(gtx, th, txt, prSt) })
		}),
		layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 1)} }),
		layout.Rigid(func(gtx C) D {
			if since == "" {
				return D{}
			}
			return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 12.5, th.TextQuiet, 1, since)
			})
		}),
	)
}

func crewStatusPill(gtx C, th *theme.Theme, st model.LaneState, spinning bool) D {
	col := crewLaneColor(th, st)
	fill := theme.Mix(th.Surface, col, 0.14)
	ring := theme.Mix(th.BorderSubtle, col, 0.40)
	return box(gtx, fill, ring, 10, layout.Inset{Left: 8, Right: 8, Top: 3, Bottom: 3}, func(gtx C) D {
		return midFlex(gtx,
			layout.Rigid(func(gtx C) D {
				if !spinning {
					return D{}
				}
				return layout.Inset{Right: 5}.Layout(gtx, func(gtx C) D { return spinner(gtx, 11, th.Blue) })
			}),
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.Medium), 12, th.Readable(col, fill), 1, crew.StatusLabel(st))
			}),
		)
	})
}

func crewBadgePill(gtx C, th *theme.Theme, txt string, st model.LaneState) D {
	col := crewLaneColor(th, st)
	fill := theme.Mix(th.Surface, col, 0.12)
	ring := theme.Mix(th.BorderSubtle, col, 0.35)
	return box(gtx, fill, ring, 10, layout.Inset{Left: 8, Right: 8, Top: 3, Bottom: 3}, func(gtx C) D {
		return label(gtx, th, th.MonoFont, 11.5, th.Readable(col, fill), 1, txt)
	})
}

func crewLaneColor(th *theme.Theme, st model.LaneState) color.NRGBA {
	switch st {
	case model.LaneNeedsYou:
		return th.Yellow
	case model.LaneWorking, model.LaneCI:
		return th.Blue
	case model.LanePROpen:
		return th.Purple
	case model.LaneFailed:
		return th.Red
	case model.LaneMerged:
		return th.Green
	case model.LaneDone:
		return th.StateDone
	default:
		return th.Muted
	}
}

func crewPeekBox(gtx C, th *theme.Theme, lines []crew.ScreenLine, loading bool) D {
	return box(gtx, th.Bg, th.BorderSubtle, 8, layout.Inset{Left: 10, Right: 10, Top: 8, Bottom: 8}, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		if loading {
			return label(gtx, th, th.MonoFont, 12, th.TextQuiet, 1, "Loading output…")
		}
		if len(lines) == 0 {
			return label(gtx, th, th.MonoFont, 12, th.TextQuiet, 1, "No recent output")
		}
		children := make([]layout.FlexChild, 0, len(lines))
		for i, ln := range lines {
			ln := ln
			col := crewToneColor(th, ln.Tone)
			gapTop := unit.Dp(2)
			if i == 0 {
				gapTop = 0
			}
			children = append(children, layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: gapTop}.Layout(gtx, func(gtx C) D {
					l := widget.Label{MaxLines: 2, Truncator: "…", WrapPolicy: text.WrapWords}
					return l.Layout(gtx, th.Shaper, th.MonoFont, 12, ln.Text, colorOp(gtx, col))
				})
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

func crewToneColor(th *theme.Theme, tone crew.ScreenTone) color.NRGBA {
	switch tone {
	case crew.ToneMuted:
		return th.TextQuiet
	case crew.ToneBlue:
		return th.Readable(th.Blue, th.Bg)
	case crew.ToneGreen:
		return th.Readable(th.Green, th.Bg)
	case crew.ToneYellow:
		return th.Readable(th.Yellow, th.Bg)
	case crew.ToneRed:
		return th.Readable(th.Red, th.Bg)
	default:
		return th.Fg
	}
}

func crewQueuedBox(gtx C, th *theme.Theme, count int, rows []remote.QueueRow) D {
	n := max(count, len(rows))
	return box(gtx, theme.Mix(th.Surface, th.Yellow, 0.08), theme.Mix(th.BorderSubtle, th.Yellow, 0.35), 8, layout.Inset{Left: 10, Right: 10, Top: 7, Bottom: 7}, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		children := []layout.FlexChild{
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.Medium), 12.5, th.Readable(th.Yellow, th.Surface), 1, fmt.Sprintf("Queued (%d)", n))
			}),
		}
		shown := rows
		if len(shown) > 3 {
			shown = shown[:3]
		}
		for _, r := range shown {
			txt := strings.Join(strings.Fields(r.Text), " ")
			if txt == "" {
				continue
			}
			children = append(children, layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: 3}.Layout(gtx, func(gtx C) D {
					return label(gtx, th, th.UIFont, 13, th.TextQuiet, 1, "· "+txt)
				})
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
}

func crewSendRow(gtx C, th *theme.Theme, ed *widget.Editor, edBox, sendBtn *widget.Clickable, hint string, disabled bool) D {
	return midFlex(gtx,
		layout.Flexed(1, func(gtx C) D {
			return crewTextField(gtx, th, ed, edBox, hint)
		}),
		layout.Rigid(layout.Spacer{Width: 8}.Layout),
		layout.Rigid(func(gtx C) D {
			return crewActionButton(gtx, th, sendBtn, "Send", crewBtnAccent, disabled || strings.TrimSpace(ed.Text()) == "")
		}),
	)
}

func crewTextField(gtx C, th *theme.Theme, ed *widget.Editor, fs *widget.Clickable, hint string) D {
	ring := th.BorderStrong
	if gtx.Focused(ed) {
		ring = theme.Mix(th.Bg, th.Primary, 0.6)
	}
	if fs.Clicked(gtx) {
		gtx.Execute(key.FocusCmd{Tag: ed})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	return fs.Layout(gtx, func(gtx C) D {
		return box(gtx, th.Bg, ring, 10, layout.Inset{Left: 12, Right: 12, Top: 10, Bottom: 10}, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(24))
			return layout.Stack{Alignment: layout.W}.Layout(gtx,
				layout.Stacked(func(gtx C) D {
					if ed.Len() > 0 {
						return D{}
					}
					return label(gtx, th, th.UIFont, 14, th.Readable(th.TextQuiet, th.Bg), 1, hint)
				}),
				layout.Stacked(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return ed.Layout(gtx, th.Shaper, th.UIFont, 14, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.Bg, th.Primary, 0.35)))
				}),
			)
		})
	})
}

type crewBtnStyle uint8

const (
	crewBtnPlain crewBtnStyle = iota
	crewBtnAccent
	crewBtnDanger
)

func crewAnswerButton(gtx C, th *theme.Theme, btn *widget.Clickable, num, txt string, accent, danger, disabled bool) D {
	fill := theme.Mix(th.Surface, th.Yellow, 0.10)
	ring := theme.Mix(th.BorderStrong, th.Yellow, 0.40)
	numCol, txtCol := th.Readable(th.Yellow, fill), th.Fg
	switch {
	case disabled:
		fill, ring = th.Bg, th.BorderSubtle
		numCol, txtCol = th.TextQuiet, th.Muted
	case accent:
		fill = theme.Mix(th.Surface, th.Primary, 0.20)
		ring = theme.Mix(th.BorderStrong, th.Primary, 0.55)
		numCol = th.Readable(th.Primary, fill)
	case danger:
		fill = theme.Mix(th.Surface, th.Red, 0.14)
		ring = theme.Mix(th.BorderStrong, th.Red, 0.45)
		numCol = th.Readable(th.Red, fill)
	}
	draw := func(gtx C) D {
		f := fill
		if !disabled && btn.Pressed() {
			f = th.Pressed
		}
		return box(gtx, f, ring, 10, layout.Inset{Left: 12, Right: 12, Top: 10, Bottom: 10}, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(crewHit-20))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					return label(gtx, th, weight(th.MonoFont, font.Medium), 13, numCol, 1, num)
				}),
				layout.Rigid(layout.Spacer{Width: 10}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 14, txtCol, 2, txt)
				}),
			)
		})
	}
	if disabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, func(gtx C) D {
		pointer.CursorPointer.Add(gtx.Ops)
		return draw(gtx)
	})
}

func crewActionButton(gtx C, th *theme.Theme, btn *widget.Clickable, txt string, style crewBtnStyle, disabled bool) D {
	fill, ring, fg := th.SurfaceElevated, th.BorderStrong, th.Fg
	switch {
	case disabled:
		fill, ring, fg = th.Bg, th.BorderSubtle, th.Muted
	case style == crewBtnAccent:
		fill = theme.Mix(th.Surface, th.Primary, 0.22)
		ring = theme.Mix(th.BorderStrong, th.Primary, 0.55)
		fg = th.Readable(th.Primary, fill)
	case style == crewBtnDanger:
		fill = theme.Mix(th.Surface, th.Red, 0.16)
		ring = theme.Mix(th.BorderStrong, th.Red, 0.50)
		fg = th.Readable(th.Red, fill)
	}
	draw := func(gtx C) D {
		f := fill
		if !disabled && btn.Pressed() {
			f = th.Pressed
		}
		return box(gtx, f, ring, 10, layout.Inset{Left: 14, Right: 14, Top: 10, Bottom: 10}, func(gtx C) D {
			gtx.Constraints.Min.Y = gtx.Dp(crewHit - 20)
			return layout.Center.Layout(gtx, func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.Medium), 13.5, fg, 1, txt)
			})
		})
	}
	if disabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, func(gtx C) D {
		pointer.CursorPointer.Add(gtx.Ops)
		return draw(gtx)
	})
}

func crewIconButton(gtx C, th *theme.Theme, c *widget.Clickable, icon string, size unit.Dp, col color.NRGBA) D {
	return c.Layout(gtx, func(gtx C) D {
		pointer.CursorPointer.Add(gtx.Ops)
		s := gtx.Dp(crewHit)
		if c.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
		}
		is := gtx.Dp(size)
		o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
		glyph(gtx, icon, size, col)
		o.Pop()
		return D{Size: image.Pt(s, s)}
	})
}

func crewFeedbackLine(gtx C, th *theme.Theme, lu *crewLaneUI) D {
	col := th.Readable(th.Green, th.Surface)
	if lu.feedbackErr {
		col = th.Readable(th.Red, th.Surface)
	} else if strings.HasPrefix(lu.feedback, "Queued") || lu.feedback == "Sending…" {
		col = th.Readable(th.Yellow, th.Surface)
	}
	return label(gtx, th, weight(th.UIFont, font.Medium), 12.5, col, 2, lu.feedback)
}

func crewWorkerFooter(gtx C, th *theme.Theme, env chatEnv, lu *crewLaneUI) D {
	if lu.confirmKill {
		return layout.Flex{}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				return crewActionButton(gtx, th, &lu.killYesBtn, "Confirm kill", crewBtnDanger, lu.busy || !env.Online)
			}),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Flexed(1, func(gtx C) D {
				return crewActionButton(gtx, th, &lu.killNoBtn, "Cancel", crewBtnPlain, false)
			}),
		)
	}
	if !env.CanClose {
		return crewActionButton(gtx, th, &lu.openBtn, "Open chat", crewBtnPlain, env.OpenTab == nil)
	}
	return layout.Flex{}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D {
			return crewActionButton(gtx, th, &lu.openBtn, "Open chat", crewBtnPlain, env.OpenTab == nil)
		}),
		layout.Rigid(layout.Spacer{Width: 8}.Layout),
		layout.Rigid(func(gtx C) D {
			return crewActionButton(gtx, th, &lu.killBtn, "Kill", crewBtnDanger, lu.busy || !env.Online)
		}),
	)
}

func crewWorkerSince(w *crew.Worker, now time.Time, needs bool) string {
	at := w.Since
	if w.Activity != nil && !w.Activity.UpdatedAt.IsZero() {
		at = w.Activity.UpdatedAt
	}
	since := ""
	if !at.IsZero() {
		if needs {
			verb := "asked "
			if w.Activity != nil && w.Activity.State == model.StatePendingApproval {
				verb = "waiting "
			}
			since = verb + sidebar.RelTime(now, at)
		} else {
			since = sidebar.RelTime(now, at)
		}
	}
	if w.Host != "" && since != "" {
		return w.Host + " · " + since
	}
	if w.Host != "" {
		return w.Host
	}
	return since
}

func crewLegendRow(gtx C, th *theme.Theme, entries []crew.LegendEntry) D {
	return layout.Inset{Top: 4, Bottom: 6, Left: 4, Right: 4}.Layout(gtx, func(gtx C) D {
		ws := make([]layout.Widget, len(entries))
		for i, e := range entries {
			e := e
			ws[i] = func(gtx C) D {
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D { return crewLegendSwatch(gtx, th, e.State) }),
					layout.Rigid(layout.Spacer{Width: 5}.Layout),
					layout.Rigid(func(gtx C) D {
						return label(gtx, th, th.UIFont, 11.5, th.TextQuiet, 1, e.Label)
					}),
				)
			}
		}
		return wrap(gtx, 10, ws)
	})
}

func crewLegendSwatch(gtx C, th *theme.Theme, st model.LaneState) D {
	if st == model.LaneMerged {
		w, h := gtx.Dp(2.5), gtx.Dp(10)
		paint.FillShape(gtx.Ops, th.Green, clip.UniformRRect(image.Rect(0, 0, w, h), gtx.Dp(1)).Op(gtx.Ops))
		return D{Size: image.Pt(w, h)}
	}
	if st == model.LaneDone {
		return circleCheckIcon(gtx, 11, th.Readable(th.StateDone, th.SurfaceElevated))
	}
	w, h := gtx.Dp(14), gtx.Dp(7)
	drawCrewSegment(gtx, th, image.Rect(0, 0, w, h), gtx.Dp(2), th.SurfaceElevated, st)
	return D{Size: image.Pt(w, h)}
}

// laneBadges are a fleet worker's driver and timebox meter on its Crew
// lane; empty for a worker outside a fleet.
type laneBadges struct {
	driver, meter string
	over          bool // past its timebox
}

func crewBadges(l *graph.Lane, now time.Time) laneBadges {
	if l == nil {
		return laneBadges{}
	}
	m, over := fleetMeter(l, now)
	return laneBadges{driver: uifleet.DriverText(l), meter: m, over: over}
}

func (b laneBadges) layout(gtx C, th *theme.Theme, bg color.NRGBA) D {
	pill := func(s string, col color.NRGBA) layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			if s == "" {
				return D{}
			}
			return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D {
				return box(gtx, color.NRGBA{}, th.BorderStrong, 4, layout.Inset{Left: 5, Right: 5, Top: 1, Bottom: 1}, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 10.5, col, 1, s)
				})
			})
		})
	}
	meter := th.TextQuiet
	if b.over {
		meter = th.Readable(th.Yellow, bg)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, pill(b.driver, th.TextQuiet), pill(b.meter, meter))
}
