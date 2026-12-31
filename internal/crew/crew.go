// Package crew holds the shared Crew timeline rules and worker peek helpers
// used by both the desktop side panel and the phone app.
package crew

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

// ScreenTone tints one line of a worker's output peek.
type ScreenTone uint8

const (
	TonePlain ScreenTone = iota
	ToneMuted
	ToneBlue
	ToneGreen
	ToneYellow
	ToneRed
)

// String returns the wire name of t.
func (t ScreenTone) String() string {
	switch t {
	case ToneMuted:
		return "muted"
	case ToneBlue:
		return "blue"
	case ToneGreen:
		return "green"
	case ToneYellow:
		return "yellow"
	case ToneRed:
		return "red"
	default:
		return "plain"
	}
}

// ParseTone converts a wire tone name back to ScreenTone.
func ParseTone(s string) ScreenTone {
	switch s {
	case "muted":
		return ToneMuted
	case "blue":
		return ToneBlue
	case "green":
		return ToneGreen
	case "yellow":
		return ToneYellow
	case "red":
		return ToneRed
	default:
		return TonePlain
	}
}

// ScreenLine is one line of a worker's peek output.
type ScreenLine struct {
	Text string
	Tone ScreenTone
}

// FormButton is one button on a button-only waiting pitwall form.
type FormButton struct {
	ID     string
	Label  string
	Cancel bool
}

// Worker is one child worker tab shown as a lane in Crew. It embeds
// model.Worker (ID, Name, Group, Chip, Since, Host) from State.WorkRail and
// adds the lane history, PR, queue and peek needed by Crew.
type Worker struct {
	model.Worker
	Title        string // human title (from fleet.Lane.Title when known, else Name)
	Ticket       string // e.g. "ENG-3741"
	Repo         string // short repo name, e.g. "pitwall"
	Agent        string // named agent role
	Face         *model.AgentFace
	Provider     model.Provider // provider for the face's model badge
	Model        string         // model id or short name
	Effort       string         // effort level, e.g. "high", "medium"
	Driver       string         // preset fallback when Model is empty
	Stage        fleet.Stage    // Claimed..Merged, or StageQueued for a planned task
	QueuedTask   bool           // planned fleet task with no tab yet
	WaitsFor     string         // ticket or task a queued task waits on
	TabClosed    bool           // its tab closed, so there is nothing to open or message
	Ended        string         // how a queued task's tab ended before it closed: "blocked"
	Timebox      time.Duration  // lane timebox, 0 when unset
	Elapsed      time.Duration  // elapsed work time (frozen once done/merged)
	StateSince   time.Time      // when the worker entered its current state
	Idle         fleet.IdleKind // why a non-working worker stopped (from fleet)
	ReportLine   string         // newest line of the worker's last report
	Silent       bool           // idle without report past fleet.SilentAfter
	FailedChecks []string       // failed CI check names
	Additions    int            // branch additions
	Deletions    int            // branch deletions
	PaneID       string
	ChatID       string // non-empty when the worker runs a managed chat (no PTY pane)
	State        model.LaneState
	Activity     *model.Activity
	PR           *model.PR
	Queued       int
	History      []model.WorkerEvent
	Screen       []ScreenLine // last 6 lines, filled for opened lanes and needs-you lanes
	StartedAt    time.Time
	FormID       string       // waiting pitwall form ID, "" when none
	FormTitle    string       // waiting pitwall form title
	FormButtons  []FormButton // direct buttons when the form has no input/choice fields
	AllowBlocked string       // non-empty when Allow must stay disabled for an unconfirmed approval
}

// Option is one clickable answer button in an opened needs-you lane.
type Option struct {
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

// Seg is one horizontal bar segment on a lane track, normalized to [Start, End]
// in 0..1 across the axis window and carrying its real wall-clock span.
type Seg struct {
	Start, End float32
	State      model.LaneState
	From, To   time.Time
	Ongoing    bool
}

// StateDuration is the accumulated wall-clock time a lane spent in one state.
type StateDuration struct {
	State    model.LaneState
	Duration time.Duration
}

// Item unifies a child worker tab or an agent subagent on the shared time axis.
type Item struct {
	Key      string
	Name     string
	Group    model.WorkGroup
	State    model.LaneState
	Worker   *Worker
	Subagent *flow.Subagent
	History  []model.WorkerEvent
	Start    time.Time
	Updated  time.Time
	Expires  time.Time // non-zero when a subagent ages out on the clock
}

// LegendEntry is one state swatch shown in the Crew legend.
type LegendEntry struct {
	Label string
	State model.LaneState
}

// MaxFinishedSubagents caps how many completed subagents appear as lanes so
// long sessions do not pile up stale lanes or stretch the axis.
const MaxFinishedSubagents = 3

// FinishedSubagentWindow is how long an inactive running subagent or unclosed
// turn stays visible in Crew before dropping out.
const FinishedSubagentWindow = 2 * time.Hour

// FinishedSubagentGrace is how long a finished subagent from an ended turn
// stays as a lane: long enough to see it finish, short enough that old reviews
// and recons do not pile up.
const FinishedSubagentGrace = 5 * time.Minute

// InferWorkGroup resolves the sorting group for w in lane state st.
func InferWorkGroup(w *Worker, st model.LaneState) model.WorkGroup {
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

// SubagentLastActivity returns the latest timestamp recorded on s (its start,
// end, or tool calls), or zero when none are set.
func SubagentLastActivity(s *flow.Subagent) time.Time {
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

// TurnLastActivity returns the latest timestamp recorded on turn t (its start,
// end, tool calls, or subagents), or zero when none are set.
func TurnLastActivity(feed *flow.Feed, t *flow.Turn) time.Time {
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
				if st := SubagentLastActivity(&feed.Subagents[idx]); st.After(last) {
					last = st
				}
			}
		}
	}
	return last
}

// currentTurnWindow reports whether finished subagent idx belongs to an active
// unclosed current turn (one with activity inside FinishedSubagentWindow) and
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
	last := TurnLastActivity(feed, cur)
	if last.IsZero() {
		return true, time.Time{}
	}
	if now.Sub(last) > FinishedSubagentWindow {
		return false, time.Time{}
	}
	return true, last.Add(FinishedSubagentWindow)
}

// SubagentWindow reports whether subagent idx in feed is recent enough to draw
// and when it will expire if no new activity arrives. Both running and finished
// subagents (as well as unclosed current turns) age out after
// FinishedSubagentWindow of inactivity so a killed session cannot leave stale
// lanes behind.
func SubagentWindow(feed *flow.Feed, idx int, s *flow.Subagent, now time.Time) (keep bool, expires time.Time) {
	if s.Running() {
		last := SubagentLastActivity(s)
		// Keep a running subagent alive while the chat's current turn still has
		// activity (for example when blocked on one long call or when the
		// provider records no subagent calls); expire once both have been quiet
		// for FinishedSubagentWindow.
		if feed != nil && len(feed.Turns) > 0 {
			if cur := &feed.Turns[len(feed.Turns)-1]; cur.End.IsZero() {
				if ct := TurnLastActivity(feed, cur); ct.After(last) {
					last = ct
				}
			}
		}
		if last.IsZero() {
			return true, time.Time{}
		}
		if now.Sub(last) > FinishedSubagentWindow {
			return false, time.Time{}
		}
		return true, last.Add(FinishedSubagentWindow)
	}
	var best time.Time
	if !s.End.IsZero() && now.Sub(s.End) <= FinishedSubagentGrace {
		best = s.End.Add(FinishedSubagentGrace)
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

// HasCrew reports whether workers or feed have any Crew lanes to draw without
// building or sorting the full lane list.
func HasCrew(workers []Worker, feed *flow.Feed, now time.Time) bool {
	if len(workers) > 0 {
		return true
	}
	if feed == nil || len(feed.Subagents) == 0 {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	for i := range feed.Subagents {
		if keep, _ := SubagentWindow(feed, i, &feed.Subagents[i], now); keep {
			return true
		}
	}
	return false
}

// NextExpiry returns the earliest time any drawn subagent will age out of
// FinishedSubagentWindow or an idle-silent worker will cross
// fleet.SilentAfter, or zero when nothing expires on the clock.
func NextExpiry(items []Item, now time.Time) time.Time {
	if now.IsZero() {
		now = time.Now()
	}
	var soonest time.Time
	pick := func(exp time.Time) {
		if exp.IsZero() {
			return
		}
		if !exp.After(now) {
			exp = now.Add(time.Millisecond)
		}
		if soonest.IsZero() || exp.Before(soonest) {
			soonest = exp
		}
	}
	for _, it := range items {
		pick(it.Expires)
		pick(workerSilentAt(it.Worker, now))
	}
	return soonest
}

// BuildItems orders workers first, then subagents, so Crew draws a Workers
// section above a Subagents section on the shared time axis. Within Workers,
// workers needing a direct answer are pinned first, then Needs you, Blocked,
// Moving, Done, newest change first within each group. Within Subagents,
// running subagents with recent activity and recent finished subagents (in an
// active current turn or within FinishedSubagentGrace, capped at
// MaxFinishedSubagents) follow the same group and recency ordering.
func BuildItems(workers []Worker, feed *flow.Feed, now time.Time) []Item {
	if now.IsZero() {
		now = time.Now()
	}
	var workerItems []Item
	for i := range workers {
		w := &workers[i]
		st := w.State
		if st == "" && !w.QueuedTask {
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
		if !w.StateSince.IsZero() && w.StateSince.After(upd) {
			upd = w.StateSince
		}
		key := "w:" + w.ID
		if w.QueuedTask {
			key = "q:" + cmp.Or(w.ID, w.Ticket, w.Title, w.Name)
		}
		workerItems = append(workerItems, Item{
			Key:     key,
			Name:    cmp.Or(w.Title, w.Name),
			Group:   InferWorkGroup(w, st),
			State:   st,
			Worker:  w,
			History: w.History,
			Start:   start,
			Updated: upd,
		})
	}
	var subItems []Item
	if feed != nil {
		var doneSubs []Item
		for i := range feed.Subagents {
			s := &feed.Subagents[i]
			keep, expires := SubagentWindow(feed, i, s, now)
			if !keep {
				continue
			}
			key := "s:" + s.ID
			if s.ID == "" {
				key = fmt.Sprintf("s:%d", i)
			}
			it := Item{
				Key:      key,
				Name:     s.Name,
				Subagent: s,
				Start:    s.Start,
				Updated:  s.End,
				Expires:  expires,
			}
			switch {
			case s.Running():
				it.Group = model.WorkMoving
				it.State = model.LaneWorking
				it.Updated = s.Start
				it.History = []model.WorkerEvent{{State: model.LaneWorking, At: s.Start}}
				subItems = append(subItems, it)
			case s.Failed:
				it.Group = model.WorkBlocked
				it.State = model.LaneFailed
				it.History = []model.WorkerEvent{{State: model.LaneFailed, At: s.Start}, {State: model.LaneDone, At: s.End}}
				doneSubs = append(doneSubs, it)
			default:
				it.Group = model.WorkDone
				it.State = model.LaneDone
				it.History = []model.WorkerEvent{{State: model.LaneWorking, At: s.Start}, {State: model.LaneDone, At: s.End}}
				doneSubs = append(doneSubs, it)
			}
		}
		slices.SortStableFunc(doneSubs, func(a, b Item) int {
			return b.Updated.Compare(a.Updated)
		})
		if len(doneSubs) > MaxFinishedSubagents {
			doneSubs = doneSubs[:MaxFinishedSubagents]
		}
		subItems = append(subItems, doneSubs...)
	}
	rank := func(it Item) int {
		if it.Worker != nil && it.State == model.LaneNeedsYou {
			return -1
		}
		return int(it.Group)
	}
	sortItems := func(xs []Item) {
		slices.SortStableFunc(xs, func(a, b Item) int {
			return cmp.Or(cmp.Compare(rank(a), rank(b)), b.Updated.Compare(a.Updated))
		})
	}
	sortItems(workerItems)
	sortItems(subItems)
	return append(workerItems, subItems...)
}

// SplitSections splits BuildItems output into its contiguous worker and
// subagent slices. Section headers are drawn only when both are non-empty.
func SplitSections(items []Item) (workers, subagents []Item) {
	n := 0
	for n < len(items) && items[n].Worker != nil {
		n++
	}
	return items[:n], items[n:]
}

// BuildSegments converts a worker's state history into normalized 0..1 bar
// segments across [axisStart, now], plus the merged tick position if merged.
// Each segment keeps its real wall-clock [From, To] span (even when From sits
// before axisStart) so hover tooltips report truthful times and durations.
func BuildSegments(history []model.WorkerEvent, fallback model.LaneState, fallbackStart, axisStart, now time.Time) (segs []Seg, mergedPos float32, hasMerged bool) {
	knownStart := len(history) > 0
	if len(history) == 0 {
		if fallback == "" {
			return nil, 0, false
		}
		at := fallbackStart
		if at.IsZero() || at.After(now) {
			at = axisStart
		} else {
			knownStart = true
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
		ongoing := i+1 >= len(history)
		end := now
		if !ongoing {
			end = history[i+1].At
		}
		if end.After(now) {
			end = now
			ongoing = true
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
		seg := Seg{Start: a, End: b, State: ev.State, Ongoing: ongoing}
		if knownStart && !ev.At.IsZero() {
			seg.From = ev.At
			seg.To = end
		}
		segs = append(segs, seg)
	}
	return segs, mergedPos, hasMerged
}

// StateDurations sums time spent in each lane state from history clipped to
// [start, now], returning non-zero states in canonical legend order (working,
// CI, PR open, needs you, failed, idle). Terminal merged/done markers end the
// preceding state without adding duration after them; a mid-run done/merged
// gap followed by a later active state counts as idle.
func StateDurations(history []model.WorkerEvent, fallback model.LaneState, start, now time.Time) []StateDuration {
	if now.IsZero() {
		return nil
	}
	isTerminal := func(st model.LaneState) bool {
		return st == model.LaneMerged || st == model.LaneDone
	}
	if len(history) == 0 {
		if fallback == "" || isTerminal(fallback) || start.IsZero() || !now.After(start) {
			return nil
		}
		history = []model.WorkerEvent{{State: fallback, At: start}}
	}
	lastActive := -1
	for i := len(history) - 1; i >= 0; i-- {
		if !isTerminal(history[i].State) {
			lastActive = i
			break
		}
	}
	if lastActive < 0 {
		return nil
	}
	totals := map[model.LaneState]time.Duration{}
	for i, ev := range history {
		st := ev.State
		if isTerminal(st) {
			if i >= lastActive {
				continue
			}
			st = model.LaneIdle
		}
		from := ev.At
		if from.IsZero() {
			continue
		}
		to := now
		if i+1 < len(history) {
			to = history[i+1].At
		}
		if !start.IsZero() && from.Before(start) {
			from = start
		}
		if to.After(now) {
			to = now
		}
		if to.After(from) {
			totals[st] += to.Sub(from)
		}
	}
	order := []model.LaneState{
		model.LaneWorking,
		model.LaneCI,
		model.LanePROpen,
		model.LaneNeedsYou,
		model.LaneFailed,
		model.LaneIdle,
	}
	var out []StateDuration
	for _, st := range order {
		if d := totals[st]; d > 0 {
			out = append(out, StateDuration{State: st, Duration: d})
		}
	}
	return out
}

// FormatDuration formats a lane or segment duration concisely ("45s", "3m",
// "1h 12m", "2d 4h").
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d < time.Second {
		return "<1s"
	}
	if d < time.Minute {
		s := int(math.Round(d.Seconds()))
		if s >= 60 {
			return "1m"
		}
		return fmt.Sprintf("%ds", s)
	}
	mins := int(math.Round(d.Minutes()))
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	hrs := mins / 60
	remM := mins % 60
	if hrs < 24 {
		if remM == 0 {
			return fmt.Sprintf("%dh", hrs)
		}
		return fmt.Sprintf("%dh %dm", hrs, remM)
	}
	days := hrs / 24
	remH := hrs % 24
	if remH == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd %dh", days, remH)
}

// StateTitle returns the title-cased name for a lane state, used in track
// tooltips and at the start of an open lane's duration summary line.
func StateTitle(st model.LaneState) string {
	switch st {
	case model.LaneWorking:
		return "Working"
	case model.LaneCI:
		return "CI"
	case model.LanePROpen:
		return "PR open"
	case model.LaneNeedsYou:
		return "Needs you"
	case model.LaneFailed:
		return "Failed"
	case model.LaneMerged:
		return "Merged"
	case model.LaneDone:
		return "Done"
	default:
		return "Idle"
	}
}

func summaryStateName(st model.LaneState, first bool) string {
	if first {
		return StateTitle(st)
	}
	switch st {
	case model.LaneWorking:
		return "working"
	case model.LaneCI:
		return "CI"
	case model.LanePROpen:
		return "PR open"
	case model.LaneNeedsYou:
		return "needs you"
	case model.LaneFailed:
		return "failed"
	default:
		return "idle"
	}
}

// FormatDurationSummary formats per-state durations into one quiet summary
// line, such as "Working 1h 12m · CI 8m · PR open 22m · idle 15m".
func FormatDurationSummary(durs []StateDuration) string {
	var parts []string
	for _, sd := range durs {
		if sd.Duration < time.Second {
			continue
		}
		parts = append(parts, summaryStateName(sd.State, len(parts) == 0)+" "+FormatDuration(sd.Duration))
	}
	return strings.Join(parts, " · ")
}

// FormatSegmentTooltip formats a track segment hover tooltip such as
// "Working · 14:02 to 14:38 · 36m" or "CI · 14:38 to now · 4m". When start and
// end fall on different calendar days, short dates are included ("Nov 30 14:00
// to Dec 1 14:05 · 1d"). Clock times use loc (or seg.From.Location() when nil).
func FormatSegmentTooltip(seg Seg, loc *time.Location) string {
	name := StateTitle(seg.State)
	if seg.From.IsZero() {
		return name
	}
	from, to := seg.From, seg.To
	if loc != nil {
		from, to = from.In(loc), to.In(loc)
	}
	crossDay := !to.IsZero() && (from.Year() != to.Year() || from.YearDay() != to.YearDay())
	timeFmt := "15:04"
	if crossDay {
		timeFmt = "Jan 2 15:04"
	}
	endStr := "now"
	if !seg.Ongoing && !to.IsZero() {
		endStr = to.Format(timeFmt)
	}
	dur := to.Sub(from)
	if dur < 0 {
		dur = 0
	}
	return fmt.Sprintf("%s · %s to %s · %s", name, from.Format(timeFmt), endStr, FormatDuration(dur))
}

// FormatMergedTooltip formats a hover tooltip for a lane's green merged tick,
// adding the short date when mergedAt falls on a different day from now.
func FormatMergedTooltip(mergedAt, now time.Time, loc *time.Location) string {
	if mergedAt.IsZero() {
		return "Merged"
	}
	at := mergedAt
	if loc != nil {
		at = at.In(loc)
		if !now.IsZero() {
			now = now.In(loc)
		}
	}
	timeFmt := "15:04"
	if !now.IsZero() && (at.Year() != now.Year() || at.YearDay() != now.YearDay()) {
		timeFmt = "Jan 2 15:04"
	}
	return "Merged · " + at.Format(timeFmt)
}

// FormatGapTooltip formats a hover tooltip for an idle gap between segments,
// such as "Idle · 3m".
func FormatGapTooltip(dur time.Duration) string {
	return "Idle · " + FormatDuration(dur)
}

// SummaryCache caches an open lane's formatted duration summary keyed on its
// history, state, start, and the current second so animated frames avoid
// recomputing StateDurations every frame.
type SummaryCache struct {
	valid   bool
	histLen int
	lastSt  model.LaneState
	lastAt  int64
	state   model.LaneState
	start   int64
	sec     int64
	text    string
}

// Get returns the cached duration summary for it at now, recomputing only when
// the lane's history, state, start, or current second changed.
func (c *SummaryCache) Get(it Item, now time.Time) string {
	var lastSt model.LaneState
	var lastAt int64
	if n := len(it.History); n > 0 {
		last := it.History[n-1]
		lastSt, lastAt = last.State, last.At.UnixNano()
	}
	sec := now.Unix()
	start := it.Start.UnixNano()
	if c.valid && c.histLen == len(it.History) && c.lastSt == lastSt && c.lastAt == lastAt && c.state == it.State && c.start == start && c.sec == sec {
		return c.text
	}
	c.valid = true
	c.histLen, c.lastSt, c.lastAt = len(it.History), lastSt, lastAt
	c.state, c.start, c.sec = it.State, start, sec
	c.text = FormatDurationSummary(StateDurations(it.History, it.State, it.Start, now))
	return c.text
}

// AxisEarliest picks the start timestamp for the shared time axis: live lanes
// always fit, and finished or idle lanes contribute only inside a bounded
// window so stale finished subagents, idle workers, or older merged workers do
// not stretch a short live run to days.
func AxisEarliest(items []Item, now time.Time) time.Time {
	itemStart := func(it Item) time.Time {
		t := it.Start
		for _, ev := range it.History {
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
		if quiet(it.State) {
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
		if !quiet(it.State) {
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
			if it.State == model.LaneIdle {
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

// AxisSpan picks a clean time window covering [earliest, now] and its tick
// labels ending with "now".
func AxisSpan(earliest, now time.Time) (time.Duration, []string) {
	return AxisSpanMax(earliest, now, 0)
}

// AxisSpanMax is AxisSpan capped to at most maxTicks labels (when maxTicks >= 2).
// Passing maxTicks == 3 yields cleanly spaced start, midpoint, and "now" ticks
// for phone screens.
func AxisSpanMax(earliest, now time.Time, maxTicks int) (time.Duration, []string) {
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
	if maxTicks >= 2 && steps+1 > maxTicks {
		steps = maxTicks - 1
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

// LegendEntries returns the ordered legend entries for the states actually
// drawn in items, returning nil when the legend would say nothing new (no
// states, or only working / needs-you alone which the spinner or banner already
// labels).
func LegendEntries(items []Item, segsByItem [][]Seg, mergedByItem []bool) []LegendEntry {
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
		if it.State == model.LaneDone || it.State == model.LaneIdle {
			present[it.State] = true
		}
	}
	all := []LegendEntry{
		{"working", model.LaneWorking},
		{"CI", model.LaneCI},
		{"PR open", model.LanePROpen},
		{"needs you", model.LaneNeedsYou},
		{"failed", model.LaneFailed},
		{"merged", model.LaneMerged},
		{"done", model.LaneDone},
		{"idle", model.LaneIdle},
	}
	var out []LegendEntry
	for _, e := range all {
		if present[e.State] {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil
	}
	if len(out) == 1 && (out[0].State == model.LaneWorking || out[0].State == model.LaneNeedsYou) {
		return nil
	}
	return out
}

// QuestionOptions returns clickable answer buttons for a needs-you worker.
// Buttons are only built from structured daemon sources: a button-only waiting
// pitwall form, answerable pending approvals, Activity.Buttons (TUI menus via
// proto.Press), or Activity.Options (proto.Press when Menu is set, otherwise
// the 1-based digit). Screen lines are never parsed into buttons.
func QuestionOptions(w *Worker, canAnswer, canPress bool, answerable func(model.Activity) bool) []Option {
	if w == nil {
		return nil
	}
	if w.FormID != "" {
		if len(w.FormButtons) == 0 {
			return nil
		}
		out := make([]Option, 0, len(w.FormButtons))
		for _, b := range w.FormButtons {
			out = append(out, Option{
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
		if answerable == nil || !answerable(*act) || w.ChatID != "" {
			return nil
		}
		out := []Option{
			{Label: "Allow", SendText: "Allow", Approval: true, Allow: true, Disabled: !canAnswer || w.AllowBlocked != ""},
			{Label: "Deny", SendText: "Deny", Approval: true, Allow: false, Disabled: !canAnswer},
		}
		if always := alwaysButton(act.Buttons); always != "" {
			out = append(out, Option{
				Label:    "Always allow",
				SendText: always,
				Menu:     true,
				Disabled: !canAnswer || !canPress || w.AllowBlocked != "",
			})
		}
		for _, b := range act.Buttons {
			if isAlwaysButton(b) {
				continue
			}
			lb := strings.ToLower(strings.TrimSpace(b))
			if lb == "" || lb == "allow" || lb == "deny" || lb == "yes" || lb == "no" {
				continue
			}
			out = append(out, Option{Label: b, SendText: b, Menu: true, Disabled: !canPress})
		}
		return out
	}
	if len(act.Buttons) > 0 {
		out := make([]Option, 0, len(act.Buttons))
		for _, b := range act.Buttons {
			if s := strings.TrimSpace(b); s != "" {
				out = append(out, Option{Label: s, SendText: s, Menu: true, Disabled: !canPress})
			}
		}
		return out
	}
	if len(act.Options) > 0 {
		out := make([]Option, 0, len(act.Options))
		for i, o := range act.Options {
			s := strings.TrimSpace(o)
			if s == "" {
				continue
			}
			if act.Menu {
				out = append(out, Option{Label: s, SendText: s, Menu: true, Disabled: !canPress})
			} else {
				// Send the 1-based digit, never the option's display label.
				out = append(out, Option{Label: s, SendText: strconv.Itoa(i + 1)})
			}
		}
		return out
	}
	return nil
}

// alwaysButton returns the first button in buttons that represents an
// always-allow option on a pending approval, or "" when none does.
func alwaysButton(buttons []string) string {
	for _, b := range buttons {
		if isAlwaysButton(b) {
			return b
		}
	}
	return ""
}

// isAlwaysButton reports whether b is a prompt's always-allow offer, either
// pitwall's normalized "Allow always" or the wording from Claude, Codex or
// Antigravity.
func isAlwaysButton(b string) bool {
	low := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(b)), "’", "'")
	switch low {
	case "":
		return false
	case "allow always", "always allow", "always":
		return true
	}
	if !strings.HasPrefix(low, "yes") && !strings.HasPrefix(low, "allow") {
		return false
	}
	return strings.Contains(low, "don't ask again") ||
		strings.Contains(low, "always") ||
		strings.Contains(low, "allow all") ||
		strings.Contains(low, "accept edits") ||
		strings.Contains(low, "for this session") ||
		strings.Contains(low, "during this session") ||
		strings.Contains(low, "in this conversation")
}

// QuestionText returns the question or prompt displayed in a needs-you drawer.
func QuestionText(w *Worker) string {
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

// NeedsPhrase returns the short needs-you banner phrase for w.
func NeedsPhrase(w *Worker) string {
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

// IsWorkingLane reports whether it should show the animated working spinner.
func IsWorkingLane(it Item) bool {
	if it.State == model.LaneWorking || it.State == model.LaneCI {
		return true
	}
	return it.Worker != nil && it.Worker.Group == model.WorkMoving && (it.Worker.Chip == "working" || it.Worker.Chip == "background")
}

// StatusLabel returns the human label for a lane state.
func StatusLabel(st model.LaneState) string {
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

// PRBadge formats pr's compact badge text and the lane state that tints it.
func PRBadge(pr *model.PR) (text string, state model.LaneState) {
	if pr == nil {
		return "no PR", model.LaneIdle
	}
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
		return fmt.Sprintf("%s%d/%d", prefix, pass, total), model.LaneMerged
	case model.CheckPending:
		return fmt.Sprintf("%sCI %d/%d", prefix, pass, total), model.LaneCI
	case model.CheckFail:
		return fmt.Sprintf("%sCI %d failed", prefix, fail), model.LaneFailed
	default:
		if pr.State == model.PRMerged {
			return prefix + "merged", model.LaneMerged
		}
		return prefix + "open", model.LanePROpen
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
