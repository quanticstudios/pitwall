package mobile

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// triageView is the Agents feed: grouped by Needs you, Blocked, Working and
// Done across every paired machine.
type triageView struct {
	list                                         layout.List
	cards                                        map[string]*triageCard // by NS(machine, pane)
	search                                       widget.Editor
	searchBox, searchClear, filter, toggleSearch widget.Clickable
	clearFilter                                  widget.Clickable
	searching                                    bool
	searchFold                                   fold
	shown                                        bool // the feed has drawn once
	onlyWaiting                                  bool
	order                                        string    // the requests shown, to see them move
	steady                                       time.Time // the cards' buttons take taps from then on
}

// guard holds the cards' buttons for tapGuard once their order changes: the
// second tap of two on Allow must not allow the card that moves up.
func (v *triageView) guard(now time.Time, items []triageItem) {
	order := "|"
	for _, it := range items {
		if c := v.cards[it.key()]; it.Group == needsYou && (c == nil || !c.leaving) {
			order += it.key() + "=" + requestKey(it.Tab) + "|"
		}
	}
	if v.order != "" && order != v.order {
		v.steady = now.Add(tapGuard)
	}
	v.order = order
}

// triageCard is one card's widgets, its drag and how it leaves the feed.
type triageCard struct {
	open, openBtn, later, deny, allow, undo widget.Clickable
	options                                 [maxDockOptions]widget.Clickable // a seat's answers
	request                                 string
	drag                                    swipe
	sent                                    bool

	// An answered or deferred card folds away. It keeps drawing item, what it
	// showed, though the machine may move the tab to another group meanwhile.
	item      triageItem
	leaving   bool
	answered  bool        // it leaves for an answer, so a failure brings it back
	calling   bool        // the answer's call runs
	failed    bool        // back after a failure, with the reason
	foldAt    time.Time   // when the fold starts
	waitUntil time.Time   // after the call, how long the agent may take to move on
	okay      anim.Spring // Allow's green, 0 to 1
	asks      bool        // it was a Needs you card last frame
	gone      anim.Spring // how much of the card has folded away, 0 to 1
}

const (
	allowedFor = 130 * time.Millisecond // Allow's green arrives, at anim.Quick, before the fold
	flyFor     = 60 * time.Millisecond  // a thrown card clears its place before the fold
	settleFor  = 5 * time.Second        // an answered request still shown after this comes back
)

// leave takes the card out of the feed, starting its fold after wait.
func (c *triageCard) leave(gtx C, it triageItem, answered bool, wait time.Duration) {
	c.item, c.leaving, c.answered, c.failed = it, true, answered, false
	c.foldAt, c.waitUntil = gtx.Now.Add(wait), time.Time{}
	gtx.Execute(op.InvalidateCmd{})
}

// comeBack puts a card whose answer failed back in its place.
func (c *triageCard) comeBack(now time.Time) {
	c.leaving, c.answered, c.sent, c.failed = false, false, false, true
	c.gone.Go(now, 0, anim.Move)
	c.okay.Go(now, 0, anim.Quick)
	c.drag.x.Go(now, 0, anim.Move)
}

func (v *triageView) card(key string) *triageCard {
	if v.cards == nil {
		v.cards = map[string]*triageCard{}
	}
	c := v.cards[key]
	if c == nil {
		c = new(triageCard)
		v.cards[key] = c
	}
	return c
}

// Feed groups, in the feed's order.
const (
	needsYou = iota
	blocked
	deferred
	cached
	working
	done
)

// triageItem is one agent tab on a machine, as a feed item shows it.
type triageItem struct {
	Machine phone.Machine
	Tab     remote.Tab
	Group   int
	Crew    string // what its workers do, when they alone put it in Group
}

func (it triageItem) key() string { return phone.NS(it.Machine.ID, it.Tab.Pane) }

// A new prompt on the same pane must not inherit a swipe or a pending tap.
func requestKey(t remote.Tab) string {
	key := cardKey(t)
	for _, item := range t.Inbox {
		if item.Kind.ForYou() {
			key += fmt.Sprintf("|%s:%s:%d:%s", item.Kind, item.PaneID, item.At, item.Form)
		}
	}
	return key
}

func (a *App) setLater(it triageItem, later bool) {
	s := &a.updates.settings
	if later {
		if s.Later == nil {
			s.Later = make(map[string]string)
		}
		s.Later[it.key()] = requestKey(it.Tab)
	} else {
		delete(s.Later, it.key())
	}
	a.saveLater()
}

// Only a snapshot from the owning machine can retire a deferred request.
func (a *App) pruneLater(machine string) {
	later := a.updates.settings.Later
	before := len(later)
	for key, stamp := range later {
		if !strings.HasPrefix(key, phone.NS(machine, "")) {
			continue
		}
		if a.fleet != nil {
			if _, t, ok := a.fleet.Tab(key); ok && groupOf(t) == needsYou && requestKey(t) == stamp {
				continue
			}
		}
		delete(later, key)
	}
	if len(later) != before {
		a.saveLater()
	}
}

func (a *App) saveLater() {
	if a.dir != "" {
		if err := savePhoneSettings(a.dir, a.updates.settings); err != nil {
			a.list.note = "Could not save Later on this phone."
			a.list.notePane, a.list.noteUntil = "", time.Now().Add(6*time.Second)
		}
	}
}

func (a *App) group(machine string, t remote.Tab) int {
	if l := a.links[machine]; l == nil || !l.online {
		return cached
	}
	group := groupOf(t)
	if group == needsYou {
		if stamp, ok := a.updates.settings.Later[phone.NS(machine, t.Pane)]; ok && stamp == requestKey(t) {
			return deferred
		}
	}
	return group
}

// inFeed reports whether the feed lists t: an agent, or a tab that asks.
func inFeed(t *remote.Tab) bool {
	return model.IsAgent(model.Provider(t.Agent)) && t.Agent != string(model.ProviderTerminal) || len(phone.TabItems(*t)) > 0
}

// triageItems is the feed: the agents the user opened, as the desktop's
// inbox lists them. A worker rides under its top tab's row, unless it
// waits on the user, whose answer needs its own card, or a search may be
// for it.
func (a *App) triageItems() []triageItem {
	if a.fleet == nil {
		return nil
	}
	n := 0
	for _, m := range a.fleet.Machines {
		n += len(a.fleet.TabsOf(m.ID))
	}
	out := make([]triageItem, 0, n)
	every := a.triage.searching && strings.TrimSpace(a.triage.search.Text()) != ""
	for _, m := range a.fleet.Machines {
		tabs, from := a.fleet.TabsOf(m.ID), len(out)
		tops, crews := map[string]bool{}, map[string]*crewLine{}
		for i := range tabs {
			if tabs[i].Parent == "" && inFeed(&tabs[i]) {
				tops[tabs[i].ID] = true
			}
		}
		for _, t := range tabs {
			if !inFeed(&t) {
				continue
			}
			g := a.group(m.ID, t)
			if tops[t.Parent] && g != needsYou && g != deferred {
				c := crews[t.Parent]
				if c == nil {
					c = new(crewLine)
					crews[t.Parent] = c
				}
				c.add(t, g)
				if !every {
					continue
				}
			}
			out = append(out, triageItem{Machine: m, Tab: t, Group: g})
		}
		for i := range out[from:] {
			it := &out[from+i]
			if c := crews[it.Tab.ID]; c != nil && it.Group == done {
				it.Group, it.Crew = c.says()
			}
		}
	}
	sortTriage(out)
	return out
}

// crewLine sums up a tab's folded workers.
type crewLine struct {
	working int
	stopped string // the first stopped one's name and why
}

func (c *crewLine) add(t remote.Tab, group int) {
	switch {
	case group == working:
		c.working++
	case group == blocked && c.stopped == "":
		c.stopped = triageItemName(t) + ": " + strings.TrimPrefix(cardLine(t), "Stopped: ")
	}
}

// says is the group the workers put their finished top tab in and the
// line for it: work goes before a failure, as in the desktop's inbox.
func (c *crewLine) says() (group int, line string) {
	switch {
	case c.working == 1:
		return working, "1 worker working"
	case c.working > 1:
		return working, fmt.Sprintf("%d workers working", c.working)
	case c.stopped != "":
		return blocked, c.stopped
	}
	return done, ""
}

func sortTriage(items []triageItem) {
	slices.SortStableFunc(items, func(a, b triageItem) int {
		if a.Group != b.Group {
			return a.Group - b.Group
		}
		if a.Group != needsYou {
			return 0
		}
		return compare(phone.TabItems(a.Tab)[0].At, phone.TabItems(b.Tab)[0].At)
	})
}

// feedItems is triageItems as the feed draws them: a card on its way out
// keeps its place until it has folded, and hidden counts the answered ones
// whose agent has not moved on yet.
func (a *App) feedItems(gtx C) (out []triageItem, hidden int) {
	v, now := &a.triage, gtx.Now
	items := a.triageItems()
	out = items[:0]
	for _, it := range items {
		key := it.key()
		c := v.card(key)
		if c.leaving && c.answered && !c.sent {
			c.comeBack(now)
		}
		if c.leaving {
			if c.gone.To() == 0 && !now.Before(c.foldAt) {
				c.gone.Go(now, 1, anim.Move)
			} else if c.gone.To() == 0 {
				gtx.Execute(op.InvalidateCmd{At: c.foldAt})
			}
			_, moving := c.gone.Eval(now)
			switch {
			case c.gone.To() == 0 || moving:
				it = c.item
			case !c.answered || it.Group != needsYou || requestKey(it.Tab) != c.request:
				c = new(triageCard) // why: the tab's row must not inherit the card's fold
				v.cards[key] = c
			case c.calling || a.dock.busy[requestRow(it).key()]:
				hidden++
				continue
			default:
				if c.waitUntil.IsZero() {
					c.waitUntil = now.Add(settleFor)
				}
				if now.Before(c.waitUntil) {
					gtx.Execute(op.InvalidateCmd{At: c.waitUntil})
					hidden++
					continue
				}
				c.comeBack(now)
				a.list.note = "Still waiting for an answer. Try again."
				a.list.notePane, a.list.noteAt, a.list.noteUntil = key, it.Tab.At, now.Add(6*time.Second)
			}
		}
		if c.failed {
			// A failure drops the connection. The card stays a card while it says why.
			c.failed = a.list.note != "" && a.list.notePane == key && requestKey(it.Tab) == c.request
			if c.failed && it.Group == cached {
				it.Group = needsYou
			}
		}
		if asks := it.Group == needsYou; asks != c.asks {
			c.asks = asks
			if asks && v.shown && !c.leaving {
				c.gone.Rest(1) // a new card opens its place
				c.gone.Go(now, 0, anim.Move)
			}
		}
		out = append(out, it)
	}
	v.shown = true
	sortTriage(out)
	return out, hidden
}

// requestRow is the request a card or a row of the feed stands for.
func requestRow(it triageItem) dockRow {
	r := dockRow{m: it.Machine, t: it.Tab}
	if items := phone.TabItems(it.Tab); len(items) > 0 {
		r.it = items[0]
	}
	return r
}

func compare(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Failures stay visible without asking for a reply.
func groupOf(t remote.Tab) int {
	items := phone.TabItems(t)
	for _, item := range items {
		if item.Kind.ForYou() {
			return needsYou
		}
	}
	if len(items) > 0 {
		return blocked
	}
	if !t.Exited && phone.Busy(t) {
		return working
	}
	return done
}

// approval is the chat request a card's Allow answers, nil for none.
func approval(t remote.Tab) *remote.Request {
	for i, r := range t.Requests {
		if r.Kind == "approval" {
			return &t.Requests[i]
		}
	}
	return nil
}

// allowable reports whether the feed answers t's prompt with Allow and
// Deny: a terminal agent's prompt the phone may allow, or a chat's approval.
func allowable(t remote.Tab) bool {
	if t.State != string(model.StatePendingApproval) {
		return false
	}
	items := phone.TabItems(t)
	if len(items) == 0 || items[0].Kind != model.InboxApproval || items[0].PaneID != t.Pane || items[0].At != t.At {
		return false
	}
	return t.Answer && t.AllowBlocked == "" || len(t.Requests) == 1 && approval(t) != nil
}

// cardLine is the card's one line: what the agent wants, its current step
// or its last result.
func cardLine(t remote.Tab) string {
	or := func(s, alt string) string {
		if s = firstLine(s); s != "" {
			return s
		}
		return alt
	}
	if items := phone.TabItems(t); len(items) > 0 {
		item := items[0]
		switch {
		case item.Kind == model.InboxForm:
			return or(item.Text, "Form waiting")
		case item.PaneID != "" && item.PaneID != t.Pane:
			return or(item.Text, "Open on desktop")
		case item.Kind.ForYou() && !model.AwaitingAnswer(model.AgentState(t.State)):
			return or(item.Text, string(item.Kind))
		case item.Kind == model.InboxCI:
			return or(item.Text, "CI failed")
		case item.Kind == model.InboxBlocked && len(t.Inbox) > 0:
			return or(item.Text, "Stopped")
		}
	}
	if t.Exited {
		return t.Label
	}
	switch model.AgentState(t.State) {
	case model.StatePendingApproval:
		if r := approval(t); r != nil {
			return "Wants to run " + or(strings.Trim(r.Tool+": "+r.Command, ": "), "a tool")
		}
		return or("Wants to run "+firstLine(t.Detail), "Wants your approval")
	case model.StateAwaitingInput:
		if t.Question != nil {
			return or(t.Question.Prompt, "Asks you something")
		}
		for _, r := range t.Requests {
			if len(r.Questions) > 0 {
				return or(r.Questions[0].Prompt, "Asks you something")
			}
		}
		return or(t.Detail, "Asks you something")
	case model.StatePlanReady:
		return "Plan ready" + prefixed(": ", firstLine(t.Detail))
	case model.StateError:
		return "Stopped" + prefixed(": ", firstLine(t.Detail))
	}
	if phone.Busy(t) {
		return or(t.Spinner, or(t.Detail, or(t.Label, "Working")))
	}
	if t.State == "" {
		return "Idle"
	}
	return or(t.Label, "Done") + prefixed(": ", firstLine(t.Detail))
}

func prefixed(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

// age is how long ago at (Unix nanoseconds) was, as "now", "4m", "3h" or "2d".
func age(at int64, now time.Time) string {
	if at <= 1 {
		return ""
	}
	d := now.Sub(time.Unix(0, at))
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

// swipe slides a card or a row under one finger: it takes the pointer once
// the finger moves sideways past the slop, and leaves a vertical move to the
// list's scroll. Let go, x springs home at the finger's speed, or the caller
// sends it off with fly. A finger can catch it again on the way.
type swipe struct {
	x                anim.Spring // how far the card is from its place, in pixels
	id               pointer.ID
	start            f32.Point
	base             float32 // x as the finger landed
	v                float32 // the finger's speed as it let go, in pixels a second
	trail            []fingerAt
	down, took, vert bool
	over             int // the side whose commit point the card is past, as swipeVerdict
}

// slop is how far a finger moves before the drag is a swipe or a scroll.
const slop unit.Dp = 10

// update reads the pointer on tag, a card width px wide, and returns +1 for
// a swipe right let go past the commit point or thrown there, -1 for left,
// else 0.
func (s *swipe) update(gtx C, tag event.Tag, width int) int {
	verdict := 0
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel})
		if !ok {
			return verdict
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Press:
			if !s.down {
				x, _ := s.x.Eval(gtx.Now)
				*s = swipe{id: e.PointerID, start: e.Position, down: true, base: x, trail: s.trail[:0]}
				s.x.Rest(x)
			}
		case pointer.Drag:
			if !s.down || e.PointerID != s.id || s.vert {
				continue
			}
			d := e.Position.Sub(s.start)
			sl := float32(gtx.Dp(slop))
			if !s.took {
				switch {
				case abs(d.Y) > sl && abs(d.Y) >= abs(d.X):
					s.vert = true
					s.home(gtx.Now, 0)
					continue
				case abs(d.X) > sl:
					s.took = true
					if d.X < 0 {
						sl = -sl
					}
					s.base -= sl // why: the card starts from where it is, not a slop away
					gtx.Execute(pointer.GrabCmd{Tag: tag, ID: e.PointerID})
				default:
					continue
				}
			}
			x := s.base + d.X
			s.x.Rest(x)
			s.trail = append(s.trail, fingerAt{e.Time, d.X})
			if over := swipeVerdict(x, width); over != s.over {
				if s.over = over; over != 0 {
					tick()
				}
			}
		case pointer.Release:
			if !s.down || e.PointerID != s.id {
				continue
			}
			if s.took {
				s.v = fingerSpeed(s.trail, e.Time)
				x := s.x.To()
				if end := swipeVerdict(x+anim.Project(s.v), width); float32(end)*x > 0 {
					verdict = end
				}
			}
			s.home(gtx.Now, s.v)
		case pointer.Cancel:
			s.home(gtx.Now, 0)
		}
	}
}

// home lets go of the card, which springs back to its place from v.
func (s *swipe) home(now time.Time, v float32) {
	s.down, s.took = false, false
	if x, _ := s.x.Eval(now); x != 0 || v != 0 {
		s.x.Throw(now, 0, v, anim.Move, anim.Thrown)
	}
}

// fly sends the card off the screen to dir's side at the finger's speed.
func (s *swipe) fly(now time.Time, dir, width int) {
	s.x.Throw(now, 1.2*float32(dir*width), s.v, anim.Move, anim.Thrown)
}

// swipeVerdict is what a swipe dx px long does on a card width px wide:
// +1 past 30% of the width to the right, -1 to the left, else 0.
func swipeVerdict(dx float32, width int) int {
	t := 0.3 * float32(width)
	switch {
	case width <= 0:
	case dx >= t:
		return 1
	case dx <= -t:
		return -1
	}
	return 0
}

func abs(f float32) float32 {
	if f < 0 {
		return -f
	}
	return f
}

func (v *triageView) matches(it triageItem) bool {
	if v.onlyWaiting && it.Group != needsYou {
		return false
	}
	if !v.searching {
		return true
	}
	query := strings.ToLower(strings.TrimSpace(v.search.Text()))
	for _, field := range []string{it.Tab.Tab, it.Tab.Branch, it.Tab.Repo, it.Machine.Name} {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

// countNeedsYou is the Agents feed's live request count, shared by the
// list header and the feed so both never disagree.
func countNeedsYou(items []triageItem) int {
	n := 0
	for _, it := range items {
		if it.Group == needsYou {
			n++
		}
	}
	return n
}

func triageCountLabel(n int) string {
	if n == 0 {
		return "No live requests"
	}
	return fmt.Sprintf("%d need%s you", n, map[bool]string{true: "s", false: ""}[n == 1])
}

// triageLayout draws the feed standalone in zoomed coordinates (used by tests);
// listLayout calls triageBody directly inside the rounded Surface sheet.
func (a *App) triageLayout(gtx C) D {
	gtx = realDp(gtx)
	fillMax(gtx, a.th.Surface)
	n := countNeedsYou(a.triageItems())
	semantic.LabelOp(triageCountLabel(n)).Add(gtx.Ops)
	d, _ := a.triageBody(gtx, false, 0)
	return d
}

// triageBody draws the grouped Agents list inside the Surface sheet in real
// dp, returning the scroll offset through headPad.
func (a *App) triageBody(gtx C, showPrompt bool, headPad int) (D, int) {
	th, v := a.th, &a.triage
	if v.filter.Clicked(gtx) {
		v.onlyWaiting = !v.onlyWaiting
		v.list.Position = layout.Position{}
	}
	if v.clearFilter.Clicked(gtx) {
		v.onlyWaiting = false
		v.list.Position = layout.Position{}
	}
	if v.toggleSearch.Clicked(gtx) {
		v.searching = !v.searching
		v.search.SingleLine = true
		v.search.SetText("")
		v.list.Position = layout.Position{}
	}
	items, hidden := a.feedItems(gtx)
	v.guard(gtx.Now, items)
	items = slices.DeleteFunc(items, func(it triageItem) bool { return !v.matches(it) })

	var rows []layout.Widget
	if _, moving := v.searchFold.at(gtx, v.searching); v.searching || moving {
		rows = append(rows, func(gtx C) D {
			return v.searchFold.show(gtx, v.searching, func(gtx C) D {
				return shellSearchBar(gtx, th, &v.search, &v.searchBox, &v.searchClear, "Tab, branch, repo or machine")
			})
		})
	}
	if v.onlyWaiting {
		// why: the filter hides in the More menu, so the list has to say it is on
		rows = append(rows, func(gtx C) D {
			return layout.Inset{Left: 20, Right: 12, Top: 4}.Layout(gtx, func(gtx C) D {
				return midFlex(gtx,
					layout.Flexed(1, func(gtx C) D {
						return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, "Showing only agents that wait on you")
					}),
					layout.Rigid(func(gtx C) D { return realTextButton(gtx, th, &v.clearFilter, "Clear filter") }),
				)
			})
		})
	}
	// A card that came back says why itself.
	onCard := slices.ContainsFunc(items, func(it triageItem) bool { return it.Group == needsYou && it.key() == a.list.notePane })
	if a.list.note != "" && !onCard {
		note := a.list.note
		rows = append(rows, func(gtx C) D {
			return layout.Inset{Left: 20, Right: 20, Top: 12, Bottom: 4}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 13.5, th.Readable(th.Red, th.Surface), 2, note)
			})
		})
	}

	if len(items) == 0 && hidden == 0 {
		v.list.Position = layout.Position{}
		if headPad > 0 {
			defer op.Offset(image.Pt(0, headPad)).Push(gtx.Ops).Pop()
			gtx.Constraints.Max.Y = max(gtx.Constraints.Max.Y-headPad, 0)
			gtx.Constraints.Min.Y = min(gtx.Constraints.Min.Y, gtx.Constraints.Max.Y)
		}
		shown := a.shown()
		d := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				if len(rows) == 0 {
					return D{}
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rigids(rows)...)
			}),
			layout.Flexed(1, func(gtx C) D {
				if shown != nil && !shown.online && shown.offline == "" && len(a.newLinks()) == 0 {
					return connecting(gtx, th, shown.m.Name)
				}
				if v.searching || v.onlyWaiting {
					return emptyState(gtx, th, "search", "No matching agents", "Try another search or filter.", nil, "")
				}
				msg, action := a.startHint("run claude or codex in any pitwall tab", "Start an agent")
				return emptyState(gtx, th, "bot", "No agents running", msg, &a.list.newTab, action)
			}),
		)
		return d, 0
	}

	groupOrder := []struct {
		id    int
		title string
		col   color.NRGBA
		count bool
	}{
		{needsYou, "Needs you", th.Yellow, true},
		{blocked, "Stopped", th.Red, false},
		{deferred, "Later", th.Muted, false},
		{cached, "Offline", th.Muted, false},
		{working, "Working", th.Blue, false},
		{done, "Done", th.Green, false},
	}
	for _, g := range groupOrder {
		at := slices.IndexFunc(items, func(it triageItem) bool { return it.Group == g.id })
		if at < 0 {
			continue
		}
		groupItems := items[at:] // feedItems sorted them by group
		if n := slices.IndexFunc(groupItems, func(it triageItem) bool { return it.Group != g.id }); n >= 0 {
			groupItems = groupItems[:n]
		}
		waiting, shown := 0, float32(0)
		for i := range groupItems {
			k := float32(1)
			if c := v.cards[groupItems[i].key()]; c != nil {
				k -= c.gone.Get(gtx)
				if c.leaving {
					waiting--
				}
			}
			waiting++
			shown = max(shown, k)
		}
		right := ""
		if g.count {
			right = strconv.Itoa(waiting)
		}
		// The last card out takes the section's title with it.
		rows = append(rows, func(gtx C) D {
			return foldRow(gtx, shown, func(gtx C) D { return feedSection(gtx, th, g.title, right, g.col) })
		})
		for i := range groupItems {
			item := &groupItems[i] // why: a copy each for every frame is garbage enough to stutter
			if item.Group != needsYou {
				rows = append(rows, func(gtx C) D { return a.triageRow(gtx, *item) })
				continue
			}
			c := v.card(item.key())
			rows = append(rows, func(gtx C) D {
				return foldRow(gtx, 1-c.gone.Get(gtx), func(gtx C) D {
					return layout.Inset{Left: 12, Right: 12, Bottom: 8}.Layout(gtx, func(gtx C) D {
						return a.triageCard(gtx, *item)
					})
				})
			})
		}
	}
	if showPrompt {
		rows = append(rows, layout.Spacer{Height: floatClear}.Layout)
	} else {
		rows = append(rows, layout.Spacer{Height: 16}.Layout)
	}

	return layoutListWithHeadPad(gtx, &v.list, headPad, len(rows), func(gtx C, i int) D {
		return rows[i](gtx)
	})
}

// feedSection is a group's title in the group's color, with its count.
func feedSection(gtx C, th *theme.Theme, title, right string, col color.NRGBA) D {
	return layout.Inset{Top: 14, Bottom: 8, Left: 20, Right: 20}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return label(gtx, th, weight(th.UIFont, font.Medium), 13, th.Readable(col, th.Surface), 1, title)
			}),
			layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 13, th.Muted, 1, right) }),
		)
	})
}

// foldRow draws k of w's height, so the rows below close the gap.
func foldRow(gtx C, k float32, w layout.Widget) D {
	if k >= 1 {
		return w(gtx)
	}
	m := op.Record(gtx.Ops)
	d := w(gtx)
	call := m.Stop()
	d.Size.Y, d.Baseline = max(int(float32(d.Size.Y)*max(k, 0)), 1), 0 // why: as in fold.part
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	defer paint.PushOpacity(gtx.Ops, min(max(1.4*k-0.4, 0), 1)).Pop()
	call.Add(gtx.Ops)
	return d
}

// feedBig reports whether the text is so large that a line's parts stack.
func feedBig(gtx C) bool { return gtx.Metric.PxPerSp >= 1.5*gtx.Metric.PxPerDp }

// cardAsk is what a Needs you card says: the kind of request, and either the
// text of it or, with mono, the command to allow.
func cardAsk(r dockRow) (state, text string, mono bool) {
	line := cardLine(r.t)
	switch r.it.Kind {
	case model.InboxApproval:
		tool, cmd := "", r.t.Detail
		if r.it.PaneID != "" && r.it.PaneID != r.t.Pane {
			cmd = r.it.Text
		} else if q := approval(r.t); q != nil {
			tool, cmd = q.Tool, q.Command
		}
		if cmd = strings.TrimSpace(cmd); cmd == "" && tool == "" {
			return "Wants your approval", "", false
		}
		if tool != "" && tool != "Bash" {
			return "Wants to use " + tool, cmd, true
		}
		return "Wants to run", cmd, true
	case model.InboxPlan:
		return "Plan ready", strings.TrimPrefix(strings.TrimPrefix(line, "Plan ready"), ": "), false
	case model.InboxForm:
		return "Form waiting", strings.TrimPrefix(line, "Form waiting"), false
	}
	return "Asks", strings.TrimPrefix(line, "Asks you something"), false
}

// agentIcon is the repo's icon, in a ring if the agent waits on you, with the agent's
// mark on a disc of base, the color behind it. No repo leaves the mark alone.
func (a *App) agentIcon(gtx C, it triageItem, base color.NRGBA) D {
	th, prov := a.th, model.Provider(it.Tab.Agent)
	l := a.links[it.Machine.ID]
	mark := func(gtx C, x, y, size, disc int, fill color.NRGBA) {
		paint.FillShape(gtx.Ops, fill, clip.Ellipse(image.Rect(x, y, x+disc, y+disc)).Op(gtx.Ops))
		defer op.Offset(image.Pt(x+(disc-size)/2, y+(disc-size)/2)).Push(gtx.Ops).Pop()
		sidebar.AgentMark(gtx, prov, size, th.Fg)
	}
	return stateRing(gtx, th, it.Tab, l != nil && l.online, func(gtx C) D {
		s := gtx.Dp(28)
		if d := a.drawAgentRepoIcon(gtx, it.Machine.ID, it.Tab, s); d.Size.X == 0 {
			mark(gtx, 0, 0, gtx.Dp(16), s, th.SurfaceElevated)
		} else if model.IsAgent(prov) && prov != model.ProviderTerminal {
			mark(gtx, gtx.Dp(19), gtx.Dp(19), gtx.Dp(11), gtx.Dp(17), base)
		}
		return D{Size: image.Pt(s, s)}
	})
}

// feedHead is a card's or a row's top: the icon in its ring, the name over
// lines, and right at the end.
func (a *App) feedHead(gtx C, it triageItem, base color.NRGBA, right layout.Widget, lines ...layout.Widget) D {
	th, align, n := a.th, layout.Middle, 1
	if feedBig(gtx) {
		align, n = layout.Start, 3
	}
	text := []layout.Widget{func(gtx C) D {
		return label(gtx, th, weight(th.UIFont, font.SemiBold), 16, th.Fg, n, triageItemName(it.Tab))
	}, layout.Spacer{Height: 2}.Layout}
	return layout.Flex{Alignment: align}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return a.agentIcon(gtx, it, base) }),
		layout.Rigid(layout.Spacer{Width: 12}.Layout),
		layout.Flexed(1, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rigids(append(text, lines...))...)
		}),
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Min.Y = 0
			return layout.Inset{Left: 8}.Layout(gtx, right)
		}),
	)
}

// atTop draws w at the top of a row h dp high, whose other parts are centered.
func atTop(gtx C, h unit.Dp, w layout.Widget) D {
	d := w(gtx)
	return D{Size: image.Pt(d.Size.X, max(d.Size.Y, gtx.Dp(h)))}
}

// requestButton is a card's button. done, from 0 to 1, turns it into a green
// Allowed with a check.
func requestButton(gtx C, th *theme.Theme, c *widget.Clickable, bg, fg color.NRGBA, text string, live bool, done float32) D {
	face := func(gtx C, bg, fg color.NRGBA, text string, check bool) D {
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 16, Right: 16, Top: 8, Bottom: 8}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Point{}
			var kids []layout.FlexChild
			if check {
				kids = append(kids, layout.Rigid(func(gtx C) D { return glyph(gtx, icCheck, 18, fg) }), layout.Rigid(layout.Spacer{Width: 6}.Layout))
			}
			return midFlex(gtx, append(kids, layout.Rigid(func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.SemiBold), 15, fg, 2, text)
			}))...)
		})
		call := m.Stop()
		size := image.Pt(min(max(d.Size.X, gtx.Constraints.Min.X), gtx.Constraints.Max.X), max(d.Size.Y, gtx.Dp(48)))
		paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: size}, min(size.Y/2, gtx.Dp(24))).Op(gtx.Ops))
		defer op.Offset(size.Sub(d.Size).Div(2)).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
		return D{Size: size}
	}
	draw := func(gtx C) D {
		fill := bg
		if live && c.Pressed() {
			fill = theme.Mix(fill, th.Fg, 0.1)
		}
		under := fg
		under.A = uint8(float32(fg.A) * (1 - min(max(done, 0), 1)))
		d := face(gtx, fill, under, text, false)
		if done > 0 {
			gtx.Constraints = layout.Exact(d.Size)
			defer paint.PushOpacity(gtx.Ops, min(done, 1)).Pop()
			face(gtx, th.Green, th.OnPrimary, "Allowed", true)
		}
		return d
	}
	if !live {
		if done == 0 {
			defer paint.PushOpacity(gtx.Ops, 0.45).Pop()
		}
		return draw(gtx)
	}
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(text).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		return press(gtx, c, draw)
	})
}

// triageCard draws one Needs you card: who asks and on which machine, the
// question or the command, and its answers. Swipe right allows an approval
// or opens a question; swipe left defers it as Later.
func (a *App) triageCard(gtx C, it triageItem) D {
	th, v, t := a.th, &a.triage, it.Tab
	c := v.card(it.key())
	key := requestKey(t)
	if c.request != "" && c.request != key {
		c = &triageCard{asks: true} // it changes in place
		v.cards[it.key()] = c
	}
	c.request = key
	request := requestRow(it)
	width := gtx.Constraints.Max.X
	act := func(allow bool, wait time.Duration) {
		c.sent, c.failed, a.list.note = true, false, ""
		if r := approval(t); r != nil && !seatApproval(request) {
			id, decision := r.ID, map[bool]string{true: "allow", false: "deny"}[allow]
			c.calling = true
			a.do(it.Machine.ID, func(ctx context.Context, cl *phone.Client) error {
				return cl.Approve(ctx, t.Pane, id, decision, "")
			}, func(err error) {
				c.calling = false
				if err != nil {
					a.requestFailed(it.Machine.ID, t, err)
				}
			})
		} else {
			if seatApproval(request) {
				a.dockAnswer(request, map[bool]int{true: -1, false: -2}[allow])
			} else {
				a.answerRow(sidebar.Answer{PaneID: phone.NS(it.Machine.ID, t.Pane), At: t.At, Allow: allow})
			}
			c.sent = a.dock.busy[request.key()] // why: a request that changed since is not sent
		}
		if !c.sent {
			return
		}
		if allow {
			c.okay.Go(gtx.Now, 1, anim.Quick)
			tick()
		}
		c.leave(gtx, it, true, wait)
	}
	later := func(wait time.Duration) {
		a.setLater(it, true)
		c.leave(gtx, it, false, wait)
	}
	open := func() { a.openRequest(request) }
	answerable := it.Group == needsYou && (allowable(t) || seatApproval(request))
	var seatOpts []agent.QuestionOption
	if it.Group == needsYou && request.seat() {
		seatOpts = dockOptions(request)
	}
	live := !c.sent && !c.leaving && !a.dock.busy[request.key()]
	if lk := a.links[it.Machine.ID]; lk == nil || !lk.online {
		live = false
	}
	// why: a tap on a button inside the card reaches the card's own Clickable too.
	denied, allowed := c.deny.Clicked(gtx), c.allow.Clicked(gtx)
	early := gtx.Now.Before(a.triage.steady)
	picked := false
	for i := range seatOpts {
		if c.options[i].Clicked(gtx) {
			picked = true
			if live && !early {
				a.dockAnswer(request, i)
			}
		}
	}
	laterTap, openBtnTap, cardTap := c.later.Clicked(gtx), c.openBtn.Clicked(gtx), c.open.Clicked(gtx)
	tapped := denied || allowed || picked || laterTap || openBtnTap
	if !c.leaving {
		switch {
		case early && tapped:
		case laterTap && it.Group == needsYou:
			later(0)
		case openBtnTap, cardTap && !tapped:
			defer open()
		case live && answerable && denied != allowed:
			act(allowed, map[bool]time.Duration{true: allowedFor}[allowed])
		}
	}
	canAllow := answerable && live
	if it.Group == needsYou && !c.leaving && !tapped {
		switch dir := c.drag.update(gtx, c, width); {
		case dir > 0 && canAllow && c.drag.over != dir:
			// why: a quick flick may throw a card to Later, but it must not run a command.
		case dir > 0 && canAllow:
			if act(true, flyFor); c.leaving {
				c.drag.fly(gtx.Now, dir, width)
			}
		case dir > 0:
			defer open()
		case dir < 0:
			later(flyFor)
			c.drag.fly(gtx.Now, dir, width)
		}
	}

	state, text, mono := cardAsk(request)
	where := it.Machine.Name
	if request.desktop() {
		where += " · on desktop"
	}
	big := feedBig(gtx)
	okay := c.okay.Get(gtx)
	fresh := live || c.leaving // a card on its way out does not dim
	yellow := th.Readable(th.Yellow, th.SurfaceSecondary)
	stateLine := []layout.Widget{func(gtx C) D {
		if big {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.Medium), 13.5, yellow, 2, state) }),
				layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 13.5, th.Muted, 2, where) }),
			)
		}
		return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.Medium), 13.5, yellow, 1, state) }),
			layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, " · "+where) }),
		)
	}}

	// The card, recorded to learn its size before the swipe reveal under it.
	m := op.Record(gtx.Ops)
	d := c.open.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		fill := th.SurfaceSecondary
		if c.open.Pressed() && !c.drag.took && !c.deny.Pressed() && !c.allow.Pressed() && !c.later.Pressed() && !c.openBtn.Pressed() {
			fill = theme.Mix(fill, th.Fg, 0.06)
		}
		return box(gtx, fill, color.NRGBA{}, requestRadius, layout.UniformInset(14), func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			rows := []layout.Widget{func(gtx C) D {
				return a.feedHead(gtx, it, fill, func(gtx C) D {
					return atTop(gtx, ringSize, func(gtx C) D {
						return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, age(request.it.At, gtx.Now))
					})
				}, stateLine...)
			}}
			add := func(top unit.Dp, w layout.Widget) {
				rows = append(rows, func(gtx C) D { return layout.Inset{Top: top}.Layout(gtx, w) })
			}
			wide := func(w layout.Widget) layout.Widget {
				return func(gtx C) D { gtx.Constraints.Min.X = gtx.Constraints.Max.X; return w(gtx) }
			}
			if mono && text != "" {
				add(12, func(gtx C) D {
					return box(gtx, th.Bg, color.NRGBA{}, 12, layout.Inset{Left: 12, Right: 12, Top: 11, Bottom: 11}, wide(func(gtx C) D {
						// why: a command breaks anywhere, or a long path runs out of the box
						return widget.Label{MaxLines: 3, Truncator: "…"}.Layout(gtx, th.Shaper, th.MonoFont, 13.5, text, colorOp(gtx, th.Fg))
					}))
				})
			} else if text != "" {
				add(12, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 3, text) })
			}
			if a.list.note != "" && a.list.notePane == it.key() {
				note := a.list.note
				add(12, func(gtx C) D {
					return label(gtx, th, th.UIFont, 13.5, th.Readable(th.Red, th.SurfaceSecondary), 3, note)
				})
			}
			switch {
			case answerable:
				add(12, func(gtx C) D {
					return layout.Flex{}.Layout(gtx,
						layout.Flexed(1, wide(func(gtx C) D {
							return requestButton(gtx, th, &c.deny, th.SurfaceElevated, th.Fg, "Deny", fresh, 0)
						})),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Flexed(1, wide(func(gtx C) D {
							return requestButton(gtx, th, &c.allow, th.Primary, th.OnPrimary, "Allow", fresh, okay)
						})),
					)
				})
			case len(seatOpts) > 0:
				for i, o := range seatOpts {
					top := unit.Dp(8)
					if i == 0 {
						top = 12
					}
					add(top, wide(func(gtx C) D {
						name, _ := model.Recommended(o.Label)
						return requestButton(gtx, th, &c.options[i], th.SurfaceElevated, th.Fg, name, fresh, 0)
					}))
				}
			case it.Group == needsYou:
				name := "Open"
				if request.it.Kind == model.InboxQuestion && !request.desktop() {
					name = "Answer"
				}
				add(12, func(gtx C) D {
					return layout.Flex{}.Layout(gtx,
						layout.Flexed(1, wide(func(gtx C) D {
							return requestButton(gtx, th, &c.openBtn, th.SurfaceElevated, th.Fg, name, true, 0)
						})),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Rigid(func(gtx C) D {
							return requestButton(gtx, th, &c.later, color.NRGBA{}, th.Muted, "Later", true, 0)
						}),
					)
				})
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rigids(rows)...)
		})
	})
	call := m.Stop()

	// Past its sides, so a card on the move is cut by the screen's edge.
	defer clip.Rect{Min: image.Pt(-d.Size.X, 0), Max: image.Pt(2*d.Size.X, d.Size.Y)}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, c)
	dx := c.drag.x.Get(gtx)
	if dx != 0 {
		right := map[bool]string{true: "Allow", false: "Open"}[canAllow || c.leaving && c.answered]
		reveal(gtx, th, d.Size, dx, right)
	}
	defer op.Offset(image.Pt(int(dx), 0)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return d
}

// triageRow draws an agent that does not wait on you as a flat row: its icon
// ringed if it stopped, the name over a line, and its age. A stopped agent's
// row ends in Reply, which opens its chat.
func (a *App) triageRow(gtx C, it triageItem) D {
	th, t := a.th, it.Tab
	c := a.triage.card(it.key())
	request := requestRow(it)
	undo := it.Group == deferred && c.undo.Clicked(gtx)
	if undo {
		a.setLater(it, false)
	}
	// why: a tap on Reply reaches the row's own Clickable too.
	reply, tap := c.openBtn.Clicked(gtx), c.open.Clicked(gtx)
	if (reply || tap) && !undo {
		a.openRequest(request)
	}

	right := age(t.At, gtx.Now)
	if it.Group == cached {
		right = it.Machine.Name
		if l := a.links[it.Machine.ID]; l != nil && !l.synced.IsZero() {
			right += " · " + l.synced.Format("15:04")
		}
	}
	line, lines := cardLine(t), 1
	if it.Group == blocked {
		line = strings.TrimPrefix(line, "Stopped: ") // the section says it
	}
	if it.Crew != "" {
		line = it.Crew
	}
	if request.desktop() {
		line = "On desktop · " + line
	}
	in := layout.Inset{Left: 20, Right: 20, Top: 10, Bottom: 10}
	if feedBig(gtx) {
		in, lines = layout.Inset{Left: 16, Right: 16, Top: 12, Bottom: 12}, 3
	}
	action := func(b *widget.Clickable, s string) layout.Widget {
		return func(gtx C) D {
			return padTap(gtx, b, 8, func(gtx C, _ bool) D {
				semantic.LabelOp(s).Add(gtx.Ops)
				return label(gtx, th, weight(th.UIFont, font.SemiBold), 13, th.Readable(th.Primary, th.Surface), 1, s)
			})
		}
	}

	return c.open.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(triageItemName(t)).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		m := op.Record(gtx.Ops)
		d := in.Layout(gtx, func(gtx C) D {
			return a.feedHead(gtx, it, th.Surface, func(gtx C) D {
				switch {
				case it.Group == deferred:
					return atTop(gtx, ringSize, action(&c.undo, "Undo"))
				case it.Group == blocked && !t.Exited && !request.desktop():
					return atTop(gtx, ringSize, action(&c.openBtn, "Reply"))
				}
				return atTop(gtx, ringSize, func(gtx C) D {
					gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(150))
					return label(gtx, th, th.UIFont, 12.5, th.Muted, 1, right)
				})
			}, func(gtx C) D {
				return label(gtx, th, th.UIFont, 13.5, th.Muted, lines, line)
			})
		})
		call := m.Stop()
		if c.open.Pressed() && !c.undo.Pressed() && !c.openBtn.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.05), clip.Rect{Max: d.Size}.Op())
		}
		call.Add(gtx.Ops)
		return d
	})
}

func triageItemName(t remote.Tab) string {
	if t.Tab != "" {
		return t.Tab
	}
	if t.Branch != "" {
		return t.Branch
	}
	return t.Repo
}

// requestRadius rounds a Needs you card.
const requestRadius unit.Dp = 20

// reveal is what shows under a card dragged dx px: the right action in
// green at the left for a drag right, Later at the right for a drag left,
// at its fullest once the drag passes the commit point.
func reveal(gtx C, th *theme.Theme, size image.Point, dx float32, right string) {
	base, tint, s, ic := th.Green, float32(0.24), right, icCheck
	if right != "Allow" {
		base, tint, ic = th.Fg, 0.1, "chevron-right"
	}
	if dx < 0 {
		base, tint, s, ic = th.Fg, 0.1, "Later", icClock
	}
	k := min(abs(dx)/(0.3*float32(size.X)), 1)
	bg := theme.Mix(th.Surface, base, tint*k)
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(requestRadius)).Op(gtx.Ops))
	g := gtx
	g.Constraints = layout.Constraints{Max: size}
	col := th.Readable(base, bg)
	m := op.Record(gtx.Ops)
	kids := []layout.FlexChild{
		layout.Rigid(func(gtx C) D { return glyph(gtx, ic, 20, col) }),
		layout.Rigid(layout.Spacer{Width: 8}.Layout),
		layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.SemiBold), 14, col, 1, s) }),
	}
	x := gtx.Dp(24)
	if dx < 0 {
		slices.Reverse(kids)
	}
	d := midFlex(g, kids...)
	call := m.Stop()
	if dx < 0 {
		x = size.X - d.Size.X - x
	}
	defer op.Offset(image.Pt(x, (size.Y-d.Size.Y)/2)).Push(gtx.Ops).Pop()
	// Past the commit point it stands a little larger.
	z := 0.86 + 0.1*k
	if k >= 1 {
		z = 1.08
	}
	defer op.Affine(f32.Affine2D{}.Scale(layout.FPt(d.Size).Mul(0.5), f32.Pt(z, z))).Push(gtx.Ops).Pop()
	defer paint.PushOpacity(gtx.Ops, min(1.6*k, 1)).Pop()
	call.Add(gtx.Ops)
}
