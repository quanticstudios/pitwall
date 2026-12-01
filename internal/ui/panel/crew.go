package panel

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

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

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

// crewOption is one clickable answer button in an opened needs-you lane.
type crewOption struct {
	Label        string
	SendText     string
	Menu         bool
	Approval     bool
	Allow        bool
	Disabled     bool
	FormID       string
	FormButtonID string
	FormCancel   bool
}

// laneSeg is one normalized horizontal bar segment [Start, End] in 0..1.
type laneSeg struct {
	Start, End float32
	State      model.LaneState
}

// laneUI holds per-lane interactive widgets across frames, keyed by lane key.
type laneUI struct {
	btn         widget.Clickable
	open        bool
	autoOpened  bool  // opened automatically for needs-you
	askAt       int64 // Activity.UpdatedAt.UnixNano() of the needs-you state
	optBtn      []widget.Clickable
	ed          widget.Editor
	sendBtn     widget.Clickable
	openBtn     widget.Clickable
	killBtn     widget.Clickable
	killYesBtn  widget.Clickable
	killNoBtn   widget.Clickable
	confirmKill bool
	feedback    string
	feedbackErr bool
	feedbackAt  time.Time
}

// crewItem unifies a child worker tab or an agent subagent on the lane axis.
type crewItem struct {
	key      string
	name     string
	group    model.WorkGroup
	state    model.LaneState
	worker   *Worker
	subagent *flow.Subagent
	history  []model.WorkerEvent
	start    time.Time
	updated  time.Time
	expires  time.Time // non-zero when a finished subagent ages out on the clock
}

func inferWorkGroup(w *Worker, st model.LaneState) model.WorkGroup {
	if st == model.LaneNeedsYou {
		return model.WorkNeedsYou
	}
	if st == model.LaneIdle {
		return model.WorkDone
	}
	if w.Chip != "" || w.Group != 0 {
		return w.Group
	}
	switch st {
	case model.LaneFailed:
		return model.WorkBlocked
	case model.LaneMerged, model.LaneDone:
		return model.WorkDone
	default:
		return model.WorkMoving
	}
}

// maxFinishedSubagents caps how many completed subagents appear as lanes so
// long sessions do not pile up stale lanes or stretch the axis.
const maxFinishedSubagents = 3

// finishedSubagentWindow is how long a finished subagent from a previous turn
// stays visible in Crew before dropping out.
const finishedSubagentWindow = 2 * time.Hour

// finishedSubagentGrace is how long a finished subagent from an ended turn
// stays as a lane: long enough to see it finish, short enough that old
// reviews and recons do not pile up.
const finishedSubagentGrace = 5 * time.Minute

// subagentLastActivity returns the latest timestamp recorded on s (its start,
// end, or tool calls), or zero when none are set.
func subagentLastActivity(s *flow.Subagent) time.Time {
	t := s.Start
	if !s.End.IsZero() && s.End.After(t) {
		t = s.End
	}
	for _, c := range s.Calls {
		if !c.Time.IsZero() && c.Time.After(t) {
			t = c.Time
		}
	}
	return t
}

// turnLastActivity returns the latest timestamp recorded on turn t (its start,
// end, tool calls, or subagents), or zero when none are set.
func turnLastActivity(feed *flow.Feed, t *flow.Turn) time.Time {
	last := t.Start
	if !t.End.IsZero() && t.End.After(last) {
		last = t.End
	}
	for _, c := range t.Calls {
		if !c.Time.IsZero() && c.Time.After(last) {
			last = c.Time
		}
	}
	if feed != nil {
		for _, idx := range t.Subagents {
			if idx >= 0 && idx < len(feed.Subagents) {
				if st := subagentLastActivity(&feed.Subagents[idx]); st.After(last) {
					last = st
				}
			}
		}
	}
	return last
}

// currentTurnWindow reports whether finished subagent idx belongs to an active
// unclosed current turn (one with activity inside finishedSubagentWindow) and
// when that turn would age out if no further activity lands.
func currentTurnWindow(feed *flow.Feed, idx int, s *flow.Subagent, now time.Time) (active bool, expires time.Time) {
	if feed == nil || len(feed.Turns) == 0 {
		return false, time.Time{}
	}
	cur := &feed.Turns[len(feed.Turns)-1]
	if !cur.End.IsZero() {
		return false, time.Time{}
	}
	member := slices.Contains(cur.Subagents, idx) || (!cur.Start.IsZero() && !s.End.IsZero() && !s.End.Before(cur.Start))
	if !member {
		return false, time.Time{}
	}
	last := turnLastActivity(feed, cur)
	if last.IsZero() {
		return true, time.Time{}
	}
	if now.Sub(last) > finishedSubagentWindow {
		return false, time.Time{}
	}
	return true, last.Add(finishedSubagentWindow)
}

// subagentWindow reports whether subagent idx in feed is recent enough to draw
// and when it will expire if no new activity arrives. Both running and finished
// subagents (as well as unclosed current turns) age out after
// finishedSubagentWindow of inactivity so a killed session cannot leave stale
// lanes behind.
func subagentWindow(feed *flow.Feed, idx int, s *flow.Subagent, now time.Time) (keep bool, expires time.Time) {
	if s.Running() {
		last := subagentLastActivity(s)
		// Keep a running subagent alive while the chat's current turn still has
		// activity (for example when blocked on one long call or when the
		// provider records no subagent calls); expire once both have been quiet
		// for finishedSubagentWindow.
		if feed != nil && len(feed.Turns) > 0 {
			if cur := &feed.Turns[len(feed.Turns)-1]; cur.End.IsZero() {
				if ct := turnLastActivity(feed, cur); ct.After(last) {
					last = ct
				}
			}
		}
		if last.IsZero() {
			return true, time.Time{}
		}
		if now.Sub(last) > finishedSubagentWindow {
			return false, time.Time{}
		}
		return true, last.Add(finishedSubagentWindow)
	}
	var best time.Time
	if !s.End.IsZero() && now.Sub(s.End) <= finishedSubagentGrace {
		best = s.End.Add(finishedSubagentGrace)
	}
	if active, turnExp := currentTurnWindow(feed, idx, s, now); active {
		if turnExp.IsZero() {
			return true, time.Time{}
		}
		if turnExp.After(best) {
			best = turnExp
		}
	}
	if best.IsZero() {
		return false, time.Time{}
	}
	return true, best
}

// crewNextExpiry returns the earliest time any drawn subagent will age out of
// finishedSubagentWindow, or zero when none expires on the clock.
func crewNextExpiry(items []crewItem, now time.Time) time.Time {
	var soonest time.Time
	for _, it := range items {
		if it.expires.IsZero() {
			continue
		}
		exp := it.expires
		if !exp.After(now) {
			exp = now.Add(time.Millisecond)
		}
		if soonest.IsZero() || exp.Before(soonest) {
			soonest = exp
		}
	}
	return soonest
}

// buildCrewItems orders workers and subagents using model.WorkGroup: workers
// needing a direct answer pinned first, then Needs you, Blocked, Moving, Done,
// newest change first within each group. Running subagents with recent
// activity appear; finished subagents appear only if they finished in an
// active current turn or within finishedSubagentWindow, capped at
// maxFinishedSubagents.
func buildCrewItems(in *Input) []crewItem {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	var out []crewItem
	for i := range in.Workers {
		w := &in.Workers[i]
		st := w.State
		if st == "" {
			st = model.LaneIdle
		}
		start := w.StartedAt
		if len(w.History) > 0 && !w.History[0].At.IsZero() {
			start = w.History[0].At
		}
		upd := w.Since
		if w.Activity != nil && !w.Activity.UpdatedAt.IsZero() {
			upd = w.Activity.UpdatedAt
		}
		if len(w.History) > 0 && w.History[len(w.History)-1].At.After(upd) {
			upd = w.History[len(w.History)-1].At
		}
		out = append(out, crewItem{
			key:     "w:" + w.ID,
			name:    w.Name,
			group:   inferWorkGroup(w, st),
			state:   st,
			worker:  w,
			history: w.History,
			start:   start,
			updated: upd,
		})
	}
	if in.Feed != nil {
		var doneSubs []crewItem
		for i := range in.Feed.Subagents {
			s := &in.Feed.Subagents[i]
			keep, expires := subagentWindow(in.Feed, i, s, now)
			if !keep {
				continue
			}
			key := "s:" + s.ID
			if s.ID == "" {
				key = fmt.Sprintf("s:%d", i)
			}
			it := crewItem{
				key:      key,
				name:     s.Name,
				subagent: s,
				start:    s.Start,
				updated:  s.End,
				expires:  expires,
			}
			switch {
			case s.Running():
				it.group = model.WorkMoving
				it.state = model.LaneWorking
				it.updated = s.Start
				it.history = []model.WorkerEvent{{State: model.LaneWorking, At: s.Start}}
				out = append(out, it)
			case s.Failed:
				it.group = model.WorkBlocked
				it.state = model.LaneFailed
				it.history = []model.WorkerEvent{{State: model.LaneFailed, At: s.Start}, {State: model.LaneDone, At: s.End}}
				doneSubs = append(doneSubs, it)
			default:
				it.group = model.WorkDone
				it.state = model.LaneDone
				it.history = []model.WorkerEvent{{State: model.LaneWorking, At: s.Start}, {State: model.LaneDone, At: s.End}}
				doneSubs = append(doneSubs, it)
			}
		}
		slices.SortStableFunc(doneSubs, func(a, b crewItem) int {
			return b.updated.Compare(a.updated)
		})
		if len(doneSubs) > maxFinishedSubagents {
			doneSubs = doneSubs[:maxFinishedSubagents]
		}
		out = append(out, doneSubs...)
	}
	rank := func(it crewItem) int {
		if it.worker != nil && it.state == model.LaneNeedsYou {
			return -1
		}
		return int(it.group)
	}
	slices.SortStableFunc(out, func(a, b crewItem) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), b.updated.Compare(a.updated))
	})
	return out
}

// buildLaneSegments converts a worker's state history into normalized 0..1 bar
// segments across [axisStart, now], plus the merged tick position if merged.
func buildLaneSegments(history []model.WorkerEvent, fallback model.LaneState, fallbackStart, axisStart, now time.Time) (segs []laneSeg, mergedPos float32, hasMerged bool) {
	if len(history) == 0 {
		if fallback == "" {
			return nil, 0, false
		}
		at := fallbackStart
		if at.IsZero() || at.After(now) {
			at = axisStart
		}
		history = []model.WorkerEvent{{State: fallback, At: at}}
	}
	span := now.Sub(axisStart)
	if span <= 0 {
		span = time.Minute
	}
	norm := func(t time.Time) float32 {
		f := float64(t.Sub(axisStart)) / float64(span)
		return float32(max(0.0, min(1.0, f)))
	}
	for i, ev := range history {
		switch ev.State {
		case model.LaneMerged:
			hasMerged = true
			mergedPos = norm(ev.At)
			continue
		case model.LaneDone:
			continue
		}
		end := now
		if i+1 < len(history) {
			end = history[i+1].At
		}
		if end.Before(ev.At) {
			end = ev.At
		}
		a, b := norm(ev.At), norm(end)
		if b <= 0 && ev.At.Before(axisStart) && end.Before(axisStart) {
			continue
		}
		if a >= 1 && ev.At.After(now) {
			continue
		}
		segs = append(segs, laneSeg{Start: a, End: b, State: ev.State})
	}
	return segs, mergedPos, hasMerged
}

// axisSpan picks a clean time window covering [earliest, now] and its tick
// labels ending with "now".
func axisSpan(earliest, now time.Time) (time.Duration, []string) {
	raw := time.Duration(0)
	if !earliest.IsZero() && now.After(earliest) {
		raw = now.Sub(earliest)
	}
	type preset struct {
		span  time.Duration
		steps int
	}
	presets := []preset{
		{time.Minute, 4},
		{2 * time.Minute, 4},
		{5 * time.Minute, 2},
		{10 * time.Minute, 2},
		{20 * time.Minute, 4},
		{30 * time.Minute, 3},
		{time.Hour, 4},
		{2 * time.Hour, 4},
		{4 * time.Hour, 4},
		{8 * time.Hour, 4},
		{12 * time.Hour, 4},
		{24 * time.Hour, 4},
	}
	span, steps := 24*time.Hour, 4
	matched := false
	for _, p := range presets {
		if raw <= p.span {
			span, steps, matched = p.span, p.steps, true
			break
		}
	}
	if !matched {
		days := int((raw + 24*time.Hour - 1) / (24 * time.Hour))
		span = time.Duration(days) * 24 * time.Hour
		steps = 4
		if days%4 != 0 && days%3 == 0 {
			steps = 3
		} else if days%4 != 0 {
			steps = 2
		}
	}
	ticks := make([]string, steps+1)
	for i := 0; i < steps; i++ {
		rem := span * time.Duration(steps-i) / time.Duration(steps)
		lbl := formatAxisDuration(rem)
		if i == 0 {
			lbl += " ago"
		}
		ticks[i] = lbl
	}
	ticks[steps] = "now"
	return span, ticks
}

func formatAxisDuration(d time.Duration) string {
	s := max(0, int(math.Round(d.Seconds())))
	switch {
	case s >= 86400:
		days, hrs := s/86400, (s%86400)/3600
		if hrs == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd %dh", days, hrs)
	case s >= 3600:
		hrs, mins := s/3600, (s%3600)/60
		if mins == 0 {
			return fmt.Sprintf("%dh", hrs)
		}
		return fmt.Sprintf("%dh %dm", hrs, mins)
	case s >= 60:
		mins, secs := s/60, s%60
		if secs == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm %ds", mins, secs)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

// questionOptions returns clickable answer buttons for a needs-you worker.
// Buttons are only built from structured daemon sources: a button-only waiting
// pitwall form, remote.Answerable pending approvals, Activity.Buttons (TUI
// menus via proto.Press), or Activity.Options (proto.Press when Menu is set,
// otherwise the 1-based digit). Screen lines are never parsed into buttons.
func questionOptions(w *Worker, canAnswer, canPress bool) []crewOption {
	if w == nil {
		return nil
	}
	if w.FormID != "" {
		if len(w.FormButtons) == 0 {
			return nil
		}
		out := make([]crewOption, 0, len(w.FormButtons))
		for _, b := range w.FormButtons {
			out = append(out, crewOption{
				Label:        b.Label,
				FormID:       w.FormID,
				FormButtonID: b.ID,
				FormCancel:   b.Cancel,
			})
		}
		return out
	}
	act := w.Activity
	if act == nil {
		return nil
	}
	if act.State == model.StatePendingApproval {
		if !remote.Answerable(*act) || w.ChatID != "" {
			return nil
		}
		out := []crewOption{
			{Label: "Allow", SendText: "Allow", Approval: true, Allow: true, Disabled: !canAnswer},
			{Label: "Deny", SendText: "Deny", Approval: true, Allow: false, Disabled: !canAnswer},
		}
		for _, b := range act.Buttons {
			lb := strings.ToLower(strings.TrimSpace(b))
			if lb == "" || lb == "allow" || lb == "deny" || lb == "yes" || lb == "no" {
				continue
			}
			out = append(out, crewOption{Label: b, SendText: b, Menu: true, Disabled: !canPress})
		}
		return out
	}
	if len(act.Buttons) > 0 {
		out := make([]crewOption, 0, len(act.Buttons))
		for _, b := range act.Buttons {
			if s := strings.TrimSpace(b); s != "" {
				out = append(out, crewOption{Label: s, SendText: s, Menu: true, Disabled: !canPress})
			}
		}
		return out
	}
	if len(act.Options) > 0 {
		out := make([]crewOption, 0, len(act.Options))
		for i, o := range act.Options {
			s := strings.TrimSpace(o)
			if s == "" {
				continue
			}
			if act.Menu {
				out = append(out, crewOption{Label: s, SendText: s, Menu: true, Disabled: !canPress})
			} else {
				// Send the 1-based digit, never the option's display label.
				out = append(out, crewOption{Label: s, SendText: strconv.Itoa(i + 1)})
			}
		}
		return out
	}
	return nil
}

// questionText returns the question or prompt displayed in a needs-you drawer.
func questionText(w *Worker) string {
	if w.FormID != "" && w.FormTitle != "" {
		return w.FormTitle
	}
	if w.Activity != nil {
		if w.Activity.State == model.StatePendingApproval && w.Activity.Command != "" {
			return "Approve command: " + firstLine(w.Activity.Command)
		}
		if d := strings.TrimSpace(w.Activity.Detail); d != "" {
			return d
		}
		switch w.Activity.State {
		case model.StatePendingApproval:
			return "Waiting for approval."
		case model.StatePlanReady:
			return "Plan is ready for review."
		}
	}
	if w.FormTitle != "" {
		return w.FormTitle
	}
	return "Waiting for your answer."
}

func needsPhrase(w *Worker) string {
	if w.FormID != "" {
		return w.Name + " is waiting on a form"
	}
	if w.Activity != nil {
		switch w.Activity.State {
		case model.StatePendingApproval:
			return w.Name + " is waiting on approval"
		case model.StatePlanReady:
			return w.Name + " has a plan ready"
		}
	}
	return w.Name + " is waiting on a question"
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
		live[it.key] = true
		lu := p.laneState(it.key)

		if it.worker != nil && it.state == model.LaneNeedsYou {
			var askAt int64
			if it.worker.Activity != nil {
				askAt = it.worker.Activity.UpdatedAt.UnixNano()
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
			if it.worker == nil || it.state != model.LaneNeedsYou {
				lu.autoOpened = false
			}
		}

		if it.worker == nil {
			continue
		}
		w := it.worker
		if lu.open || it.state == model.LaneNeedsYou {
			if w.PaneID != "" {
				p.openPanes = append(p.openPanes, w.PaneID)
			}
		}
		if lu.open && it.state != model.LaneNeedsYou {
			p.openWorkers = append(p.openWorkers, w.ID)
		}
		if !lu.open {
			continue
		}

		if it.state == model.LaneNeedsYou {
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
		if it.state != model.LaneNeedsYou || (w.FormID == "" && !isApproval) {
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

// crewAxisEarliest picks the start timestamp for the shared time axis: live
// lanes always fit, and finished or idle lanes contribute only inside a bounded
// window so stale finished subagents, idle workers, or older merged workers do
// not stretch a short live run to days.
func crewAxisEarliest(items []crewItem, now time.Time) time.Time {
	itemStart := func(it crewItem) time.Time {
		t := it.start
		for _, ev := range it.history {
			if !ev.At.IsZero() && (t.IsZero() || ev.At.Before(t)) {
				t = ev.At
			}
		}
		return t
	}
	quiet := func(st model.LaneState) bool {
		return st == model.LaneDone || st == model.LaneMerged || st == model.LaneIdle
	}
	var liveEarliest time.Time
	hasLive := false
	for _, it := range items {
		if quiet(it.state) {
			continue
		}
		hasLive = true
		if t := itemStart(it); !t.IsZero() && (liveEarliest.IsZero() || t.Before(liveEarliest)) {
			liveEarliest = t
		}
	}
	bound := 4 * time.Hour
	if hasLive {
		bound = max(2*time.Hour, 4*now.Sub(liveEarliest))
	}
	cutoff := now.Add(-bound)
	earliest := liveEarliest
	for _, it := range items {
		if !quiet(it.state) {
			continue
		}
		t := itemStart(it)
		if t.IsZero() || t.Before(cutoff) {
			continue
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	if earliest.IsZero() {
		// All items are older than the bound: anchor to the newest non-idle
		// item's start so finished lanes still show segments, or bound idle-only
		// lanes at cutoff since their bar extends to now.
		var newest time.Time
		hasIdle := false
		for _, it := range items {
			if it.state == model.LaneIdle {
				hasIdle = true
				continue
			}
			if t := itemStart(it); !t.IsZero() && (newest.IsZero() || t.After(newest)) {
				newest = t
			}
		}
		if !newest.IsZero() {
			earliest = newest
		} else if hasIdle {
			earliest = cutoff
		}
	}
	return earliest
}

func (d *drawer) crew() []layout.Widget {
	if len(d.crewItems) == 0 {
		b := crewEmptyBlank
		return []layout.Widget{d.blank(&b)}
	}
	items := d.crewItems
	now := d.in.Now

	var needs []*Worker
	for _, it := range items {
		if it.worker != nil && it.state == model.LaneNeedsYou {
			needs = append(needs, it.worker)
		}
	}
	span, ticks := axisSpan(crewAxisEarliest(items, now), now)
	axisStart := now.Add(-span)

	var out []layout.Widget
	if len(needs) > 0 {
		out = append(out, d.needsBanner(needs))
	}
	out = append(out, d.crewAxis(ticks))
	segsByItem := make([][]laneSeg, len(items))
	mergedByItem := make([]bool, len(items))
	for i, it := range items {
		segs, mergedPos, hasMerged := buildLaneSegments(it.history, it.state, it.start, axisStart, now)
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
	lu := d.p.laneState(it.key)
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
		spinning := isWorkingLane(it)
		if spinning {
			d.p.tick = true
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
			if it.state == model.LaneNeedsYou {
				nameCol = d.th.Readable(d.th.Yellow, rowBg)
			}
			// Left column: blue spinner while working (from WorkRail) or group dot,
			// followed by the full label width for the worker or subagent name.
			leftBox := func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints = layout.Constraints{Max: image.Pt(lw, h)}
				ps := []part{
					{w: d.laneMark(it, rowBg, spinning)},
					{gap: gtx.Dp(6), flex: true, w: d.text(medium(d.th.UIFont), unit.Sp(11.5), nameCol, it.name, 1)},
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
				tw := max(0, gtx.Constraints.Max.X-gtx.Dp(2))
				th := gtx.Dp(12)
				ty := (h - th) / 2
				trad := gtx.Dp(3)
				trackR := image.Rect(0, ty, tw, ty+th)
				if tw > 0 {
					paint.FillShape(gtx.Ops, trackBg, clip.UniformRRect(trackR, trad).Op(gtx.Ops))
					minW := gtx.Dp(3)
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
						tickW := gtx.Dp(2)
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
		d.crewNameTip(gtx, it, lu, lw, w, h, listIdx)
		return dims
	}
}

// crewNameTip arms and records the floating full-name tooltip when hovering a
// row whose name does not fit inside the label column. Panel.Layout draws it
// after the list settles so kit.Place keeps even wrapped names inside bounds.
func (d *drawer) crewNameTip(gtx layout.Context, it crewItem, lu *laneUI, lw, w, h, listIdx int) {
	if !lu.btn.Hovered() || d.p.menuOpen || it.name == "" {
		if d.p.tipKey == it.key {
			d.p.tipKey = ""
		}
		return
	}
	nameAvail := max(0, lw-gtx.Dp(6)-gtx.Dp(8)-gtx.Dp(11)-gtx.Dp(6))
	mg := gtx
	mg.Constraints = layout.Constraints{Max: image.Pt(1<<20, h)}
	mm := op.Record(gtx.Ops)
	full := label(mg, d.th, medium(d.th.UIFont), unit.Sp(11.5), d.c.fg, it.name, 1)
	mm.Stop()
	if full.Size.X <= nameAvail {
		if d.p.tipKey == it.key {
			d.p.tipKey = ""
		}
		return
	}
	if d.p.tipKey != it.key {
		d.p.tipKey, d.p.tipSince = it.key, gtx.Now
	}
	if gtx.Now.Sub(d.p.tipSince) < tipDelay && (d.p.tipShown.IsZero() || gtx.Now.Sub(d.p.tipShown) > tipChain) {
		gtx.Execute(op.InvalidateCmd{At: d.p.tipSince.Add(tipDelay)})
		return
	}
	d.p.tipShown = gtx.Now
	d.tipText = it.name
	d.tipIdx = listIdx
	d.tipRowH = h
	d.tipRowW = w
}

func (d *drawer) drawCrewNameTip(gtx layout.Context, anchor image.Rectangle, bounds image.Point) {
	pad := image.Pt(gtx.Dp(theme.SpaceS), gtx.Dp(theme.SpaceXS))
	margin := gtx.Dp(theme.SpaceS)
	maxTipW := max(0, bounds.X-2*margin-2*pad.X)
	tm := op.Record(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(maxTipW, max(0, bounds.Y-2*margin-2*pad.Y))}
	td := label(tg, d.th, d.th.UIFont, d.th.Sp(theme.Small), d.th.Fg, d.tipText, 0)
	tcall := tm.Stop()
	box := td.Size.Add(pad.Mul(2))
	at := kit.Place(anchor, box, image.Rectangle{Max: bounds}, kit.AboveStart, gtx.Dp(theme.SpaceXS), margin)
	o := op.Offset(at).Push(gtx.Ops)
	kit.Surface(gtx, image.Rectangle{Max: box}, gtx.Dp(theme.RadiusControl), kit.Floating, d.th.BorderStrong, d.th.SurfaceElevated)
	o2 := op.Offset(pad).Push(gtx.Ops)
	tcall.Add(gtx.Ops)
	o2.Pop()
	o.Pop()
}

func isWorkingLane(it crewItem) bool {
	if it.state == model.LaneWorking || it.state == model.LaneCI {
		return true
	}
	return it.worker != nil && it.worker.Group == model.WorkMoving && (it.worker.Chip == "working" || it.worker.Chip == "background")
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
		if it.state == model.LaneNeedsYou {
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
	switch it.state {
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
	return groupColor(d.th, it.group)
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

func laneStatusLabel(st model.LaneState) string {
	switch st {
	case model.LaneNeedsYou:
		return "needs you"
	case model.LaneWorking:
		return "working"
	case model.LaneCI:
		return "CI running"
	case model.LanePROpen:
		return "PR open"
	case model.LaneFailed:
		return "failed"
	case model.LaneMerged:
		return "merged"
	case model.LaneDone:
		return "done"
	default:
		return "idle"
	}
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
	return pad(0, 0, 4, 0, func(gtx layout.Context) layout.Dimensions {
		w := gtx.Constraints.Max.X
		gtx.Constraints.Min.X = w
		return boxed(gtx, layout.Inset{Top: 4, Bottom: 10, Left: 10, Right: 10}, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			var rows []layout.FlexChild
			switch {
			case it.subagent != nil:
				rows = d.subagentDrawer(it.subagent, now)
			case it.state == model.LaneNeedsYou:
				rows = d.needsYouDrawer(it.worker, lu, now)
			default:
				rows = d.workerDrawer(it.worker, lu, now)
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
		}, func(sz image.Point) {
			rad := gtx.Dp(6)
			rr := clip.RRect{Rect: image.Rectangle{Max: sz}, SE: rad, SW: rad}
			paint.FillShape(gtx.Ops, d.th.Surface, rr.Op(gtx.Ops))
		})
	})
}

func (d *drawer) needsYouDrawer(w *Worker, lu *laneUI, now time.Time) []layout.FlexChild {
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
	rows := []layout.FlexChild{
		layout.Rigid(pad(2, 0, 8, 0, func(gtx layout.Context) layout.Dimensions {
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
		layout.Rigid(pad(0, 0, 8, 0, d.text(d.th.UIFont, unit.Sp(12.5), d.c.fg, questionText(w), 0))),
	}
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

func (d *drawer) workerDrawer(w *Worker, lu *laneUI, now time.Time) []layout.FlexChild {
	since := workerSince(w, now)
	rows := []layout.FlexChild{
		layout.Rigid(pad(2, 0, 8, 0, func(gtx layout.Context) layout.Dimensions {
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
		layout.Rigid(d.screenPeek(w.Screen)),
		layout.Rigid(pad(6, 0, 0, 0, d.sendRow(&lu.ed, &lu.sendBtn, "Message "+w.Name))),
	}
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
	text, fg, bg := "no PR", d.c.quiet, theme.Mix(d.th.Surface, d.c.bg, 0.5)
	if pr != nil {
		prefix := ""
		if pr.Number > 0 {
			prefix = fmt.Sprintf("#%d ", pr.Number)
		}
		pass, fail, total := 0, 0, 0
		for _, c := range pr.Checks {
			if c.State == model.CheckSkip {
				continue
			}
			total++
			switch c.State {
			case model.CheckPass:
				pass++
			case model.CheckFail:
				fail++
			}
		}
		switch pr.CI() {
		case model.CheckPass:
			text = fmt.Sprintf("%s%d/%d", prefix, pass, total)
			fg, bg = d.c.green, theme.Mix(d.th.Surface, d.c.green, 0.12)
		case model.CheckPending:
			text = fmt.Sprintf("%sCI %d/%d", prefix, pass, total)
			fg, bg = d.c.blue, theme.Mix(d.th.Surface, d.c.blue, 0.12)
		case model.CheckFail:
			text = fmt.Sprintf("%sCI %d failed", prefix, fail)
			fg, bg = d.c.red, theme.Mix(d.th.Surface, d.c.red, 0.12)
		default:
			if pr.State == model.PRMerged {
				text = prefix + "merged"
				fg, bg = d.c.green, theme.Mix(d.th.Surface, d.c.green, 0.12)
			} else {
				text = prefix + "open"
				fg, bg = d.c.purple, theme.Mix(d.th.Surface, d.c.purple, 0.12)
			}
		}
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

type crewLegendEntry struct {
	label string
	state model.LaneState
}

// crewLegendEntries returns the ordered legend entries for the states actually
// drawn in items, returning nil when the legend would say nothing new (no
// states, or only working / needs-you alone which the spinner or banner already
// labels).
func crewLegendEntries(items []crewItem, segsByItem [][]laneSeg, mergedByItem []bool) []crewLegendEntry {
	present := map[model.LaneState]bool{}
	for i, it := range items {
		if i < len(segsByItem) {
			for _, seg := range segsByItem[i] {
				present[seg.State] = true
			}
		}
		if i < len(mergedByItem) && mergedByItem[i] {
			present[model.LaneMerged] = true
		}
		if it.state == model.LaneDone || it.state == model.LaneIdle {
			present[it.state] = true
		}
	}
	all := []crewLegendEntry{
		{"working", model.LaneWorking},
		{"CI", model.LaneCI},
		{"PR open", model.LanePROpen},
		{"needs you", model.LaneNeedsYou},
		{"failed", model.LaneFailed},
		{"merged", model.LaneMerged},
		{"done", model.LaneDone},
		{"idle", model.LaneIdle},
	}
	var out []crewLegendEntry
	for _, e := range all {
		if present[e.state] {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil
	}
	if len(out) == 1 && (out[0].state == model.LaneWorking || out[0].state == model.LaneNeedsYou) {
		return nil
	}
	return out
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
			lcall, ld := measure(g, d.ui(fontSize, d.c.muted, e.label))
			w := sw
			if e.state == model.LaneDone {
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
			if e.state == model.LaneDone {
				dy := max(0, (2*mid-dot)/2)
				circle(gtx, image.Pt(0, dy), dot, d.th.Muted)
			} else {
				sy := max(0, (2*mid-sh)/2)
				r := image.Rect(0, sy, sw, sy+sh)
				if e.state == model.LaneMerged {
					paint.FillShape(gtx.Ops, d.c.green, clip.UniformRRect(r, rad).Op(gtx.Ops))
				} else {
					d.drawSegment(gtx, r, rad, d.c.bg, e.state)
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
