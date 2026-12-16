package mobile

import (
	"context"
	"fmt"
	"image"
	"slices"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// triageView is the Agents feed: one card per agent on every paired
// machine, what needs you first.
type triageView struct {
	list                            layout.List
	cards                           map[string]*triageCard // by NS(machine, pane)
	search                          widget.Editor
	searchBox, filter, toggleSearch widget.Clickable
	searching                       bool
	onlyWaiting                     bool
}

// triageCard is one card's widgets and drag.
type triageCard struct {
	open, deny, allow, undo, why, refresh widget.Clickable
	explained                             bool
	request                               string
	drag                                  swipe
	sent                                  bool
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

// triageItem is one agent tab on a machine, as a feed card shows it.
type triageItem struct {
	Machine phone.Machine
	Tab     remote.Tab
	Group   int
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

func (a *App) triageItems() []triageItem {
	var out []triageItem
	if a.fleet == nil {
		return nil
	}
	for _, m := range a.fleet.Machines {
		for _, t := range a.fleet.TabsOf(m.ID) {
			if (!model.IsAgent(model.Provider(t.Agent)) || t.Agent == string(model.ProviderTerminal)) && len(phone.TabItems(t)) == 0 {
				continue
			}
			out = append(out, triageItem{Machine: m, Tab: t, Group: a.group(m.ID, t)})
		}
	}
	slices.SortStableFunc(out, func(a, b triageItem) int {
		if a.Group != b.Group {
			return a.Group - b.Group
		}
		if a.Group != needsYou {
			return 0
		}
		return compare(phone.TabItems(a.Tab)[0].At, phone.TabItems(b.Tab)[0].At)
	})
	return out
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

// swipe follows one finger across a card: it takes the pointer once the
// finger moves sideways past the slop, and leaves a vertical move to the
// list's scroll.
type swipe struct {
	id               pointer.ID
	start            f32.Point
	dx               float32
	down, took, vert bool
}

// slop is how far a finger moves before the drag is a swipe or a scroll.
const slop unit.Dp = 10

// update reads the pointer on tag, a card width px wide, and returns
// +1 for a swipe right that crossed the threshold, -1 for left, else 0.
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
				*s = swipe{id: e.PointerID, start: e.Position, down: true}
			}
		case pointer.Drag:
			if !s.down || e.PointerID != s.id || s.vert {
				continue
			}
			d := e.Position.Sub(s.start)
			if !s.took {
				sl := float32(gtx.Dp(slop))
				switch {
				case abs(d.Y) > sl && abs(d.Y) >= abs(d.X):
					s.vert = true
					continue
				case abs(d.X) > sl:
					s.took = true
					gtx.Execute(pointer.GrabCmd{Tag: tag, ID: e.PointerID})
				default:
					continue
				}
			}
			s.dx = d.X
		case pointer.Release:
			if e.PointerID == s.id && s.took {
				verdict = swipeVerdict(s.dx, width)
			}
			*s = swipe{}
		case pointer.Cancel:
			*s = swipe{}
		}
	}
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

// triageCounts are the Agents feed's live request and failure counts, shared
// by the feed header and the Fleet bar above it so both never disagree.
type triageCounts struct {
	needs  int
	failed int
}

func countTriage(items []triageItem) triageCounts {
	var c triageCounts
	for _, it := range items {
		switch it.Group {
		case needsYou:
			c.needs++
		case blocked:
			c.failed++
		}
	}
	return c
}

// triageLayout draws the feed. It draws in real dp, as the chat does.
func (a *App) triageLayout(gtx C) D {
	gtx.Metric.PxPerDp /= zoom
	gtx.Metric.PxPerSp /= zoom
	th, v := a.th, &a.triage
	fillMax(gtx, th.Bg)
	if v.filter.Clicked(gtx) {
		v.onlyWaiting = !v.onlyWaiting
		v.list.Position = layout.Position{}
	}
	if v.toggleSearch.Clicked(gtx) {
		v.searching = !v.searching
		v.search.SingleLine = true
		v.search.SetText("")
		v.list.Position = layout.Position{}
	}
	items := a.triageItems()
	n := countTriage(items).needs
	items = slices.DeleteFunc(items, func(it triageItem) bool { return !v.matches(it) })
	head := func(gtx C) D {
		return layout.Inset{Left: 16, Right: 16, Top: 12, Bottom: 4}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			title := "No live requests"
			if n > 0 {
				title = fmt.Sprintf("%d need%s you", n, map[bool]string{true: "s", false: ""}[n == 1])
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx C) D {
							return label(gtx, th, weight(th.UIFont, font.SemiBold), 17, th.Fg, 1, title)
						}),
						layout.Rigid(func(gtx C) D {
							name := "Waiting"
							if v.onlyWaiting {
								name = "Show all"
							}
							return textButton(gtx, th, &v.filter, name)
						}),
						layout.Rigid(func(gtx C) D {
							name := "Search"
							if v.searching {
								name = "Clear"
							}
							return textButton(gtx, th, &v.toggleSearch, name)
						}),
					)
				}),
				layout.Rigid(func(gtx C) D {
					if !v.searching {
						return D{}
					}
					return crewTextField(gtx, th, &v.search, &v.searchBox, "Tab, branch, repo or machine")
				}),
				layout.Rigid(func(gtx C) D {
					if a.list.note == "" {
						return D{}
					}
					return layout.Inset{Top: 4}.Layout(gtx, func(gtx C) D {
						return label(gtx, th, th.UIFont, 13.5, th.Readable(th.Red, th.Bg), 2, a.list.note)
					})
				}),
			)
		})
	}
	if len(items) == 0 {
		shown := a.shown()
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(head),
			layout.Flexed(1, func(gtx C) D {
				if shown != nil && !shown.online && shown.offline == "" {
					return layout.Center.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min = image.Point{}
						return midFlex(gtx,
							layout.Rigid(func(gtx C) D { return spinner(gtx, 16, th.Readable(th.Blue, th.Bg)) }),
							layout.Rigid(layout.Spacer{Width: 10}.Layout),
							layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Muted, 0, "Connecting to "+shown.m.Name+"…") }),
						)
					})
				}
				msg := "No agents are running."
				if len(a.newLinks()) > 0 {
					msg = "No agents are running. Tap + to start one."
				}
				if v.searching || v.onlyWaiting {
					msg = "No matching agents."
				}
				return layout.Center.Layout(gtx, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Muted, 0, msg) })
			}),
		)
	}
	v.list.Axis = layout.Vertical
	return v.list.Layout(gtx, len(items)+1, func(gtx C, i int) D {
		if i == 0 {
			return head(gtx)
		}
		it := items[i-1]
		bottom := unit.Dp(0)
		if i == len(items) {
			bottom = 16
		}
		return layout.Inset{Left: 12, Right: 12, Top: 8, Bottom: bottom}.Layout(gtx, func(gtx C) D {
			return a.triageCard(gtx, it)
		})
	})
}

// triageCard draws one agent's card: a dot in its state's color, its
// name, machine and age, its line, and for a prompt the phone can answer
// Deny and Allow. A needs-you card swipes: right allows an approval or
// opens a question, left defers it as later. A tap opens its chat.
func (a *App) triageCard(gtx C, it triageItem) D {
	th, v, t := a.th, &a.triage, it.Tab
	c := v.card(it.key())
	key := requestKey(t)
	if c.request != "" && c.request != key {
		c = new(triageCard)
		v.cards[it.key()] = c
	}
	c.request = key
	act := func(allow bool) {
		c.sent = true
		if r := approval(t); r != nil {
			id, decision := r.ID, map[bool]string{true: "allow", false: "deny"}[allow]
			a.do(it.Machine.ID, func(ctx context.Context, cl *phone.Client) error {
				return cl.Approve(ctx, t.Pane, id, decision, "")
			}, func(err error) {
				if err != nil {
					a.requestFailed(it.Machine.ID, t, err)
				}
			})
			return
		}
		a.answerRow(sidebar.Answer{PaneID: phone.NS(it.Machine.ID, t.Pane), At: t.At, Allow: allow})
	}
	request := dockRow{m: it.Machine, t: t}
	if items := phone.TabItems(t); len(items) > 0 {
		request.it = items[0]
	}
	open := func() { a.openRequest(request) }
	answerable := it.Group == needsYou && allowable(t)
	live := !c.sent && !a.dock.busy[request.key()]
	if lk := a.links[it.Machine.ID]; lk == nil || !lk.online {
		live = false
	}
	// why: a tap on Deny or Allow reaches the card's own Clickable around them too.
	denied, allowed := c.deny.Clicked(gtx), c.allow.Clicked(gtx)
	undo, why, refresh := c.undo.Clicked(gtx), c.why.Clicked(gtx), c.refresh.Clicked(gtx)
	if why {
		c.explained = !c.explained
	}
	if refresh {
		if l := a.links[it.Machine.ID]; l != nil && l.conn != nil {
			l.online = false
			l.conn.Retry()
			live = false
		}
	}
	if c.open.Clicked(gtx) && !denied && !allowed && !undo && !why && !refresh {
		defer open()
	}
	if undo && it.Group == deferred {
		a.setLater(it, false)
	}
	if live && answerable && denied != allowed {
		act(allowed)
		live = false
	}
	swipes := it.Group == needsYou
	canAllow := answerable && live
	if swipes && !denied && !allowed && !why && !refresh {
		switch c.drag.update(gtx, c, gtx.Constraints.Max.X) {
		case 1:
			if canAllow {
				act(true)
			} else {
				defer open()
			}
		case -1:
			a.setLater(it, true)
		}
	}

	col := sidebar.StateColor(th, model.AgentState(t.State))
	if t.Exited {
		col = th.Muted
	}
	meta := it.Machine.Name
	switch it.Group {
	case needsYou:
		meta += prefixed(" · ", age(request.it.At, gtx.Now))
	case blocked:
		meta = "Blocked · " + meta
		col = th.Red
	case deferred:
		meta = "Later · " + meta
		col = th.Muted
	case cached:
		meta = "Offline · " + meta
		if l := a.links[it.Machine.ID]; l != nil && !l.synced.IsZero() {
			meta += " · " + l.synced.Format("15:04")
		}
		col = th.Muted
	}
	name := t.Tab
	if name == "" {
		name = t.Branch
	}
	if name == "" {
		name = t.Repo
	}
	line := cardLine(t)
	if request.desktop() {
		line = "On desktop · " + line
	}
	lineCol := th.Muted
	if it.Group == needsYou {
		col, lineCol = th.Yellow, th.Fg
	}
	if t.State == string(model.StateError) {
		lineCol = th.Readable(th.Red, th.Surface)
	}

	// The card, recorded to learn its size before the reveal under it.
	m := op.Record(gtx.Ops)
	d := c.open.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		ring := th.BorderSubtle
		if it.Group == needsYou {
			ring = theme.Mix(th.BorderSubtle, col, 0.5)
		}
		fill := th.Surface
		if c.open.Pressed() && !c.drag.took && !c.deny.Pressed() && !c.allow.Pressed() {
			fill = theme.Mix(fill, th.Fg, 0.06)
		}
		return box(gtx, fill, ring, theme.RadiusCard, layout.Inset{Left: 14, Right: 14, Top: 12, Bottom: 12}, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			rows := []layout.FlexChild{
				layout.Rigid(func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							r := gtx.Dp(4)
							paint.FillShape(gtx.Ops, col, clip.Ellipse(image.Rect(0, 0, 2*r, 2*r)).Op(gtx.Ops))
							return D{Size: image.Pt(2*r+gtx.Dp(8), 2*r)}
						}),
						layout.Flexed(1, func(gtx C) D {
							return label(gtx, th, weight(th.UIFont, font.SemiBold), 15.5, th.Fg, 1, name)
						}),
						layout.Rigid(func(gtx C) D {
							return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
								gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(150))
								return label(gtx, th, th.UIFont, 13, th.Muted, 1, meta)
							})
						}),
					)
				}),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: 6, Left: 16}.Layout(gtx, func(gtx C) D {
						return label(gtx, th, th.UIFont, 14.5, lineCol, 2, line)
					})
				}),
			}
			if it.Group == deferred {
				rows = append(rows, layout.Rigid(func(gtx C) D { return textButton(gtx, th, &c.undo, "Undo Later") }))
			}
			if answerable {
				rows = append(rows, layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: 12}.Layout(gtx, func(gtx C) D {
						return twoButtons(gtx, th, &c.deny, "Deny", &c.allow, "Allow", live)
					})
				}))
			}
			if swipes {
				rows = append(rows, layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: 10}.Layout(gtx, func(gtx C) D {
						return swipeHint(gtx, th, &c.why, map[bool]string{true: "allow", false: "open"}[canAllow])
					})
				}))
			}
			if c.explained && swipes {
				rows = append(rows, layout.Rigid(func(gtx C) D {
					reason := string(request.it.Kind)
					if request.it.PaneID != "" {
						reason += " · pane " + request.it.PaneID
					}
					if l := a.links[it.Machine.ID]; l != nil && !l.synced.IsZero() {
						reason += " · synced " + l.synced.Format("15:04:05")
					}
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 13, th.Muted, 3, reason) }),
						layout.Rigid(func(gtx C) D { return textButton(gtx, th, &c.refresh, "Refresh") }))
				}))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
		})
	})
	call := m.Stop()

	defer clip.UniformRRect(image.Rectangle{Max: d.Size}, gtx.Dp(theme.RadiusCard)).Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, c)
	dx := 0
	if c.drag.took {
		dx = int(c.drag.dx)
		gtx.Execute(op.InvalidateCmd{})
		right := map[bool]string{true: "Allow", false: "Open"}[canAllow]
		reveal(gtx, th, d.Size, dx, right, swipeVerdict(c.drag.dx, d.Size.X) != 0)
	}
	o := op.Offset(image.Pt(dx, 0)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return d
}

// swipeHint is the needs-you card's last line: "← later" and right →.
func swipeHint(gtx C, th *theme.Theme, why *widget.Clickable, right string) D {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return hintArrow(gtx, th, "← later") }),
		layout.Flexed(1, func(gtx C) D {
			return layout.Center.Layout(gtx, func(gtx C) D { return textButton(gtx, th, why, "Why?") })
		}),
		layout.Rigid(func(gtx C) D { return hintArrow(gtx, th, right+" →") }),
	)
}

func hintArrow(gtx C, th *theme.Theme, s string) D {
	return label(gtx, th, th.UIFont, 13, th.Muted, 1, s)
}

// reveal is what shows under a card dragged dx px: the right action in
// green at the left for a drag right, Later at the right for a drag left,
// fuller once the drag passes the threshold.
func reveal(gtx C, th *theme.Theme, size image.Point, dx int, right string, past bool) {
	if dx == 0 {
		return
	}
	base, s := th.Green, right
	if dx < 0 {
		base, s = th.Muted, "Later"
	}
	k := float32(0.18)
	if past {
		k = 0.4
	}
	bg := theme.Mix(th.Bg, base, k)
	rr := clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(theme.RadiusCard))
	paint.FillShape(gtx.Ops, bg, rr.Op(gtx.Ops))
	g := gtx
	g.Constraints = layout.Constraints{Max: size}
	m := op.Record(gtx.Ops)
	ld := label(g, th, weight(th.UIFont, font.SemiBold), 15, th.Readable(base, bg), 1, s)
	call := m.Stop()
	x := gtx.Dp(20)
	if dx < 0 {
		x = size.X - ld.Size.X - gtx.Dp(20)
	}
	defer op.Offset(image.Pt(x, (size.Y-ld.Size.Y)/2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}
