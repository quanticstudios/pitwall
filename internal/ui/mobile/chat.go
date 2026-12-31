package mobile

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/clipboard"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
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
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The chat screen draws in real dp, 412 across on a common phone, so its
// sizes are the design's: the caller undoes the sidebar's zoom.

// chatAPI is what the chat screen calls on the computer; *phone.Client is
// one.
type chatAPI interface {
	Send(ctx context.Context, pane, text string) (uint64, error)
	SendReport(ctx context.Context, pane, text string) (remote.SendResult, error)
	Command(ctx context.Context, pane, what, value string) error
	Answer(ctx context.Context, pane string, at int64, allow bool) error
	Press(ctx context.Context, pane string, at int64, label string) error
	FormAnswer(ctx context.Context, id, button string, cancel bool) error
	Question(ctx context.Context, pane, id string, option int, text string) error
	Approve(ctx context.Context, chat, request, decision, reason string) error
	Input(ctx context.Context, chat, request string, answers map[string][]string) error
	Peek(ctx context.Context, tab, pane string) ([]remote.PeekLine, error)
	Older(ctx context.Context, pane string, before int64) ([]flow.Entry, bool, error)
	Screen(ctx context.Context, pane string) (string, error)
	Key(ctx context.Context, pane, key string) error
	Stop(ctx context.Context, pane string) error
	Queue(ctx context.Context, pane, id, action string, index int) error
	CloseTab(ctx context.Context, tab string) error
	MergeWhenGreen(ctx context.Context, tab string, on bool) error
	Restart(ctx context.Context, pane string) error
	AwayDismiss(ctx context.Context, pane string) error
	View(ctx context.Context, pane string, on bool) error
}

// chatEnv is what the chat screen reads from the app each frame.
type chatEnv struct {
	// OpenLink opens or copies a link that is not a markdown file; nil copies it.
	OpenLink func(gtx C, link string)
	Tab      remote.Tab // the open tab as the latest list shows it
	Open     bool       // the tab is in that list
	Online   bool
	Quiet    bool
	Offline  string // the offline line's text
	Retry    func() // reconnects now; nil hides Retry
	// Foreground says the app has the screen: only then does the open
	// chat tell the computer it shows it (View), for Since you left.
	Foreground bool
	Models     []string
	Efforts    []string
	// CanClose and CanRestart are the machine closing a tab and restarting
	// an exited one, for the header's menu.
	CanClose, CanRestart bool
	// CanMergeGreen is the machine serving Merge when green.
	CanMergeGreen bool
	// CanScreen, CanKey and CanStop are the machine serving the Screen
	// view, its keys and Stop; an older daemon serves none.
	CanScreen, CanKey, CanStop bool
	// CanPress, CanForm and CanPeek are the machine serving Crew's menu
	// press, button-only form answer and worker peek routes.
	CanPress, CanForm, CanPeek bool
	// Host is the machine the tab runs on, "" for the paired computer
	// itself; Hosts are the machines, for the tag's color and up state.
	Host  string
	Hosts []sidebar.HostInfo
	// Do runs call off the window's goroutine and done on it after.
	Do func(call func(ctx context.Context, api chatAPI) error, done func(error))
	// Now is the clock, for tests and the demo; zero means time.Now.
	OpenDesktop func(done func(error))
	Attach      bool
	PickImage   func(clipboard bool, done func([]byte, error))
	Now         time.Time
	// OpenFile opens a markdown file the tab names in the reader, by its
	// path and #fragment; nil when the computer serves no files, and then
	// a path in a reply is plain text.
	OpenFile func(path, frag string)
	// OpenTab opens a worker's tab (a report card's or a Crew lane's) by
	// its id on the tab's machine, false when that tab is gone.
	OpenTab func(tab string) bool
	// FleetLane is a worker tab's fleet lane by its id on the tab's
	// machine, nil for none; nil while the machine has no fleet.
	FleetLane func(tab string) *graph.Lane
}

func (e *chatEnv) now() time.Time {
	if e.Now.IsZero() {
		return time.Now()
	}
	return e.Now
}

// chatView is an open tab's chat.
type chatView struct {
	swap   dockSwap
	steady time.Time // the bottom's buttons take taps from then on
	dockH  int       // the pixels the composer, or the approval in its place, covers at the bottom
	*chatDraft
	pane       string
	data       phone.Chat
	kept       bool // data is from the last time the chat was open; its "reset" is still to come
	tab        remote.Tab
	tabUpdates uint64
	list       layout.List
	entryRows  map[int64]*entryRow
	loading    bool   // a page of older entries is on its way
	fresh      bool   // new entries came while scrolled up
	files      bool   // replies link markdown paths: OpenFile is set
	tapped     string // a link tapped in a reply this frame

	backBtn, newBtn, retry widget.Clickable
	restartBtn             widget.Clickable
	restarting             bool   // a Restart went; the band says so until the tab runs
	lost                   string // the Screen view's tab went: the sidebar's note
	scr                    screenView
	card                   cardState
	menu                   tabMenu
	away                   awayState
	reps                   reportState
	sheet                  crewSheet
	feed                   *flow.Feed
	crewWorkers            []crew.Worker
	crewItems              []crew.Item
	crewRaw                map[string]*remote.Worker
	beatAt                 time.Time // the last View beat sent for this chat

	// rows are the list's rows, entries with each turn's work folded,
	// and turns that work; built again when gen, the entries' count or
	// busy changes. gen counts changes to the entries and the folds.
	rows      []logRow
	turns     []turnWork
	gen       uint64
	rowsSig   [3]uint64
	streamSeq int64              // seq of an assistant entry actively arriving, for Heal
	works     map[int64]*workRow // a turn's Worked line, by its key

	head headState
	logMoves
}

// entryRow is an entry's widgets, kept across frames by seq.
type entryRow struct {
	click       widget.Clickable
	open        bool // a tool call shows its output
	fold        fold
	file        widget.Clickable // a file tool's Open
	copyBtn     widget.Clickable
	quoteBtn    widget.Clickable
	copiedUntil time.Time
	text        string // the reply or prompt doc shows, parsed once
	files       bool   // its paths are links
	live        bool   // parsed with Heal while streaming
	parsed      bool
	flat        bool // a prompt with no markdown, drawn as typed
	doc         mdview.Doc
	toolArg     string
	toolOut     string
	toolDone    bool
	toolCached  bool
	toolDetab   string
	toolLines   int              // lines in toolDetab
	toolW       int              // the width toolMore was measured at, 0 for none
	toolMore    bool             // toolDetab wraps past the first 40 rows
	allOut      bool             // the output shows past its first 40 lines
	moreOut     widget.Clickable // Show all
}

// Share the draft with pending send callbacks, without keeping the transcript.
type chatDraft struct {
	cmp     composer
	slashes slashMenu
}

func newChat(pane string) chatView {
	c := chatView{pane: pane, chatDraft: new(chatDraft)}
	c.list.Axis = layout.Vertical
	c.list.ScrollToEnd = true
	return c
}

// reset starts the chat over with a "reset" event.
func (c *chatView) reset(e phone.Entries) {
	old := c.data.Entries
	c.data.Reset(e)
	c.feed = nil
	c.gen++
	c.rows = c.rows[:0]
	// why: a chat opened again gets the text it already shows, and only
	// what is new needs laying out. An entry that changed starts over.
	same := make(map[int64]*entryRow, len(c.entryRows))
	for _, x := range c.data.Entries {
		if r := c.entryRows[x.Seq]; r != nil && slices.Contains(old, x) {
			same[x.Seq] = r
		}
	}
	c.entryRows, c.kept = same, false
	c.streamSeq = 0
	c.toEnd()
}

// toEnd scrolls the chat to its newest entry, where it stays.
func (c *chatView) toEnd() {
	c.list.Position = layout.Position{BeforeEnd: false}
	c.fresh = false
}

// add puts in an "entries" event. New entries that come while the reader
// is scrolled up wait behind the New messages pill.
func (c *chatView) add(e phone.Entries) {
	if e.Model != "" {
		c.data.Model = e.Model
	}
	c.gen++
	sent := slices.Clone(c.data.Pending)
	fresh := c.data.Add(e.Entries)
	c.riseSettled(sent)
	if fresh && c.list.Position.BeforeEnd {
		c.fresh = true
	}
	c.streamSeq = 0
	if n := len(c.data.Entries); n > 0 {
		last := c.data.Entries[n-1]
		if last.Kind == flow.EntryAssistant && slices.ContainsFunc(e.Entries, func(x flow.Entry) bool { return x.Seq == last.Seq }) {
			c.streamSeq = last.Seq
		}
	}
}

// update moves the sent messages along with t, from a new tab list.
func (c *chatView) update(t remote.Tab, now time.Time) {
	c.tab, c.tabUpdates = t, c.tabUpdates+1
	if !phone.Busy(t) {
		c.streamSeq = 0
	}
	c.data.Update(t, now)
}

// handleBack is Back on the chat: it closes a menu, and false means
// there was none, so Back goes to the sidebar. A focused field is not a
// reason to stay: Android's keyboard takes the first Back itself to hide.
func (c *chatView) handleBack(gtx C) bool {
	switch {
	case c.sheet.open:
		c.sheet.open = false
	case c.scr.open:
		c.scr.open = false
	case c.menu.open:
		c.menu.open, c.menu.armed = false, false
	case c.cmp.menu != "":
		c.cmp.menu = ""
	case len(c.slashes.Rows()) > 0:
		c.slashes.Close(c.cmp.ed.Text())
	case c.swap.card && c.card.closeReason():
	default:
		return false
	}
	return true
}

func (c *chatView) row(seq int64) *entryRow {
	if c.entryRows == nil {
		c.entryRows = map[int64]*entryRow{}
	}
	r := c.entryRows[seq]
	if r == nil {
		r = &entryRow{}
		c.entryRows[seq] = r
	}
	return r
}

// layout draws the chat and reports whether its Back button was pressed.
func (c *chatView) layout(gtx C, th *theme.Theme, env chatEnv) (closed bool) {
	if c.backBtn.Clicked(gtx) || c.menu.gone {
		return true
	}
	if c.scr.lost(env) {
		c.lost = c.scr.lostNote()
		return true
	}
	if c.scr.open {
		c.screenLayout(gtx, th, env)
		return false
	}
	c.menu.toggle(gtx)
	if c.retry.Clicked(gtx) && env.Retry != nil {
		env.Retry()
	}
	if c.newBtn.Clicked(gtx) {
		c.toEnd()
	}
	if !c.list.Position.BeforeEnd {
		c.fresh = false
	}
	c.older(env)
	c.viewBeat(gtx, env)
	c.refreshCrew(gtx, env)
	_, busy := c.data.Working(env.Tab)
	c.buildRows(busy && env.Open)
	c.awayMark(env)
	c.reportsMark(env)
	c.files = env.OpenFile != nil
	t := env.Tab
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: gtx.Constraints.Max}.Op())
	var top int // the composer's top, which the menus open above
	total := gtx.Constraints.Max.Y
	layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			if env.Online || env.Quiet {
				return D{}
			}
			return offlineLine(gtx, th, env.Offline, &c.retry, env.Retry != nil)
		}),
		layout.Rigid(func(gtx C) D { return c.titleBar(gtx, th, env) }),
		layout.Flexed(1, func(gtx C) D {
			return chatSheet(gtx, th, func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						if !env.Online {
							defer paint.PushOpacity(gtx.Ops, 0.62).Pop()
						}
						return layout.Stack{Alignment: layout.S}.Layout(gtx,
							layout.Expanded(func(gtx C) D { return c.log(gtx, th, env) }),
							layout.Stacked(func(gtx C) D {
								if !c.fresh {
									return D{}
								}
								return c.newPill(gtx, th)
							}),
						)
					}),
					layout.Rigid(func(gtx C) D {
						if !env.Open || !asks(t) || docks(env) {
							return D{}
						}
						return c.askCard(gtx, th, env)
					}),
					layout.Rigid(func(gtx C) D { return c.awayCard(gtx, th, env) }),
					layout.Rigid(func(gtx C) D {
						d := c.dock(gtx, th, env)
						top = total - d.Size.Y
						return d
					}),
				)
			})
		}),
	)
	c.awayTrack(env)
	c.menus(gtx, th, env, top)
	if !docks(env) {
		c.slash(gtx, th, env, top)
	}
	c.tabMenuLayout(gtx, th, env)
	c.crewSheetLayout(gtx, th, env)
	if l := c.tapped; l != "" {
		c.tapped = ""
		c.follow(gtx, env, l)
	}
	return false
}

// tap takes a link tapped in a reply, followed once the frame's layout is
// done.
func (c *chatView) tap(link string) { c.tapped = link }

// follow opens a markdown file in the reader when the computer serves
// files, and hands any other link to OpenLink.
func (c *chatView) follow(gtx C, ce chatEnv, link string) {
	if strings.HasPrefix(link, "#") {
		return
	}
	if p, frag, ok := mdview.MarkdownLink(link); ok && ce.OpenFile != nil {
		ce.OpenFile(p, frag)
		return
	}
	if ce.OpenLink != nil {
		ce.OpenLink(gtx, link)
		return
	}
	gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(link))})
}

// agentName is the agent's name as the chat says it: Claude Code, not the
// sidebar's Claude.
func agentName(agent string) string {
	p := model.Provider(agent)
	if p == model.ProviderClaude {
		return "Claude Code"
	}
	if agent == "" {
		return ""
	}
	return sidebar.AgentName(p)
}

// offlineText is the offline line's words, with the seconds until the
// stream tries again at retry.
func offlineText(retry, now time.Time) string {
	if left := retry.Sub(now); left > 0 {
		return fmt.Sprintf("Offline, reconnecting in %d s", int(math.Ceil(left.Seconds())))
	}
	return "Offline, reconnecting"
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

// offlineStatus is offlineText paired with the stream's error reason when set.
func offlineStatus(why string, retry, now time.Time) string {
	base := offlineText(retry, now)
	if w := firstLine(why); w != "" {
		return base + " · " + w
	}
	return base
}

// offlineLine is the red line under the header while the stream is down,
// with Retry.
func offlineLine(gtx C, th *theme.Theme, text string, retry *widget.Clickable, canRetry bool) D {
	if text == "" {
		text = "Offline, reconnecting"
	}
	red := th.Readable(th.Red, th.Sidebar)
	bg := theme.Mix(th.Sidebar, th.Red, 0.09)
	m := op.Record(gtx.Ops)
	d := layout.Inset{Left: 16, Right: 6}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(52))
		return midFlex(gtx,
			layout.Rigid(func(gtx C) D { return glyph(gtx, icWifiOff, 18, red) }),
			layout.Rigid(layout.Spacer{Width: 10}.Layout),
			layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 2, text) }),
			layout.Rigid(func(gtx C) D {
				if !canRetry {
					return D{}
				}
				if text == tailscaleOff {
					return linkButton(gtx, th, retry, "Open Tailscale")
				}
				return linkButton(gtx, th, retry, "Retry")
			}),
		)
	})
	call := m.Stop()
	paint.FillShape(gtx.Ops, bg, clip.Rect{Max: d.Size}.Op())
	call.Add(gtx.Ops)
	paint.FillShape(gtx.Ops, theme.Mix(th.Sidebar, th.Red, 0.22), clip.Rect{Min: image.Pt(0, d.Size.Y-1), Max: d.Size}.Op())
	return d
}

// linkButton is a blue text button 48dp tall.
func linkButton(gtx C, th *theme.Theme, c *widget.Clickable, s string) D {
	return linkButtonWhen(gtx, th, c, s, true)
}

func linkButtonWhen(gtx C, th *theme.Theme, c *widget.Clickable, s string, live bool) D {
	draw := func(gtx C) D {
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.Y = gtx.Dp(48)
			return layout.Center.Layout(gtx, func(gtx C) D {
				col := th.Readable(th.Blue, th.Sidebar)
				if !live {
					col = th.Muted
				}
				return label(gtx, th, weight(th.UIFont, font.SemiBold), 15, col, 1, s)
			})
		})
		call := m.Stop()
		if live && c.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.UniformRRect(image.Rectangle{Max: d.Size}, gtx.Dp(theme.RadiusPopover)).Op(gtx.Ops))
		}
		call.Add(gtx.Ops)
		return d
	}
	if !live {
		return draw(gtx)
	}
	return c.Layout(gtx, draw)
}

// older loads the page before the first entry once the top is near.
func (c *chatView) older(env chatEnv) {
	if c.loading || c.kept || !c.data.More || len(c.data.Entries) == 0 || c.list.Position.First > 1 || env.Do == nil {
		return
	}
	c.loading = true
	pane, first := c.pane, c.data.First()
	var es []flow.Entry
	var more bool
	env.Do(func(ctx context.Context, api chatAPI) (err error) {
		es, more, err = api.Older(ctx, pane, first)
		return err
	}, func(err error) {
		if c.pane != pane {
			return
		}
		c.loading = false
		if c.data.First() != first {
			return // a reset came in between, and this page goes above what it dropped
		}
		if err != nil {
			c.data.More = false
			return
		}
		c.pageIn(es, more)
	})
}

// pageIn puts a page of older entries above the first, keeping what was
// on screen where it was.
func (c *chatView) pageIn(es []flow.Entry, more bool) {
	c.buildRows(c.rowsSig[2] == 1)
	before := len(c.rows)
	c.data.Older(es, more)
	c.gen++
	c.buildRows(c.rowsSig[2] == 1)
	c.list.Position.First += len(c.rows) - before
}

// buildRows makes the list's rows again when the entries, a fold or busy
// changed: busy says the tab works, so its last turn's line says Working.
func (c *chatView) buildRows(busy bool) {
	b := uint64(0)
	if busy {
		b = 1
	}
	sig := [3]uint64{c.gen, uint64(len(c.data.Entries)), b}
	if sig == c.rowsSig && (len(c.rows) > 0 || len(c.data.Entries) == 0) {
		return
	}
	c.rowsSig = sig
	c.rows, c.turns = buildRows(c.rows, c.turns, c.data.Entries, func(k int64) bool {
		w := c.works[k]
		return w != nil && (w.open || w.shutting)
	}, busy)
}

// work is the Worked line of the turn keyed k.
func (c *chatView) work(k int64) *workRow {
	if c.works == nil {
		c.works = map[int64]*workRow{}
	}
	w := c.works[k]
	if w == nil {
		w = &workRow{}
		c.works[k] = w
	}
	return w
}

// log is the scrolling chat: the loading line, the entries, the messages
// on their way and the Working line.
func (c *chatView) log(gtx C, th *theme.Theme, env chatEnv) D {
	c.startMoves(gtx)
	c.buildRows(c.rowsSig[2] == 1)
	n := 1 + len(c.rows)
	if c.data.None {
		n++
	}
	if c.data.Gone {
		n++
	}
	for _, p := range c.data.Pending {
		if onItsWay(p) {
			n++
		}
	}
	working := "" // why: the composer's status row shows what the agent does
	if len(c.rows) == 0 && (c.data.None || c.data.Gone) && n == 2 {
		msg := "This tab closed."
		if c.data.None {
			msg = emptyTranscriptText(screenAction(env))
		}
		gtx.Constraints.Min = gtx.Constraints.Max
		return layout.Inset{Top: 24, Left: 24, Right: 24}.Layout(gtx, func(gtx C) D {
			return layout.Center.Layout(gtx, func(gtx C) D {
				return widget.Label{Alignment: text.Middle, WrapPolicy: text.WrapWords, LineHeight: 15, LineHeightScale: 1.4}.Layout(gtx, th.Shaper, th.UIFont, 15, msg, colorOp(gtx, th.Muted))
			})
		})
	}
	c.holdRows()
	lo, hi := c.unfoldRows()
	up := c.riseAt(gtx.Now)
	d := c.list.Layout(gtx, n, func(gtx C, i int) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		in := layout.Inset{Left: 20, Right: 20, Bottom: 10}
		if i == 0 {
			in.Top = 4
		}
		if r := i - 1; i == 0 || !c.data.None && !c.data.Gone && r < len(c.rows) && c.rows[r].kind == rowFolded && c.data.Entries[c.rows[r].i].Kind == flow.EntryTool && (r+1 == len(c.rows) || c.rows[r+1].kind == rowFolded) {
			in.Bottom = 0 // why: a call's line is 44dp tall already
		}
		row := func(gtx C) D {
			return in.Layout(gtx, func(gtx C) D {
				return c.withReports(gtx, th, env, i, func(gtx C) D { return c.logItem(gtx, th, env, i, working) })
			})
		}
		switch {
		case i > lo && i <= hi && c.rows[i-1].kind == rowFolded:
			return c.unfold.reveal(gtx, row)
		case i > 0 && i == up:
			return c.riseRow(gtx, row)
		}
		return row(gtx)
	})
	c.foldEnd()
	return d
}

func emptyTranscriptText(hasScreen bool) string {
	if hasScreen {
		return "No transcript for this tab. Open Screen from the title menu to see its terminal."
	}
	return "No transcript for this tab."
}

// onItsWay reports whether the log shows p, a message the agent has that
// its transcript does not show yet.
func onItsWay(p *phone.Pending) bool { return p.Sent && !p.Queued && p.Err == "" }

func (c *chatView) logItem(gtx C, th *theme.Theme, env chatEnv, i int, working string) D {
	if i == 0 {
		if c.loading {
			return loadingLine(gtx, th)
		}
		return D{Size: image.Pt(0, gtx.Dp(10)+c.lead)}
	}
	i--
	if c.data.None {
		if i == 0 {
			return label(gtx, th, th.UIFont, 15, th.Muted, 0, emptyTranscriptText(screenAction(env)))
		}
		i--
	}
	if c.data.Gone {
		if i == 0 {
			return label(gtx, th, th.UIFont, 15, th.Muted, 0, "This tab closed.")
		}
		i--
	}
	busy := phone.Busy(env.Tab)
	if !busy {
		c.streamSeq = 0
	}
	if i < len(c.rows) {
		cont := i+1 < len(c.rows) && c.rows[i+1].kind == rowFolded
		row := c.rows[i]
		live := busy && c.streamSeq != 0 && i == len(c.rows)-1 && row.kind == rowEntry && c.data.Entries[row.i].Seq == c.streamSeq
		if i+1 == c.away.mark {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return awayMarker(gtx, th, c.away.label) }),
				layout.Rigid(func(gtx C) D { return c.logRow(gtx, th, row, cont, live) }))
		}
		return c.logRow(gtx, th, row, cont, live)
	}
	i -= len(c.rows)
	for n, p := range c.data.Pending {
		if !onItsWay(p) {
			continue
		}
		if i == 0 {
			return c.userEntry(gtx, th, c.row(pendingSeq-int64(n)), p.Message(), 0.6)
		}
		i--
	}
	return workingLine(gtx, th, working)
}

func loadingLine(gtx C, th *theme.Theme) D {
	gtx.Constraints.Min.Y = gtx.Dp(40)
	return layout.Center.Layout(gtx, func(gtx C) D {
		return midFlex(gtx,
			layout.Rigid(func(gtx C) D { return spinner(gtx, 14, th.Readable(th.Blue, th.Surface)) }),
			layout.Rigid(layout.Spacer{Width: 8}.Layout),
			layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Muted, 1, "Loading earlier messages") }),
		)
	})
}

func workingLine(gtx C, th *theme.Theme, w string) D {
	gtx.Constraints.Min.Y = gtx.Dp(24)
	return midFlex(gtx,
		layout.Rigid(func(gtx C) D { return circle(gtx, th.Blue, 9) }),
		layout.Rigid(layout.Spacer{Width: 9}.Layout),
		layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Muted, 1, w) }),
	)
}

// newPill is the New messages button over the bottom of the log.
func (c *chatView) newPill(gtx C, th *theme.Theme) D {
	return layout.Inset{Bottom: 14}.Layout(gtx, func(gtx C) D {
		return c.newBtn.Layout(gtx, func(gtx C) D {
			return press(gtx, &c.newBtn, func(gtx C) D {
				m := op.Record(gtx.Ops)
				d := layout.Inset{Left: 16, Right: 16}.Layout(gtx, func(gtx C) D {
					gtx.Constraints.Min.Y = gtx.Dp(44)
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D { return glyph(gtx, icDown, 16, th.Fg) }),
						layout.Rigid(layout.Spacer{Width: 6}.Layout),
						layout.Rigid(func(gtx C) D {
							return label(gtx, th, weight(th.UIFont, font.SemiBold), 14.5, th.Fg, 1, "New messages")
						}),
					)
				})
				call := m.Stop()
				fill := th.SurfaceElevated
				if c.newBtn.Pressed() {
					fill = theme.Mix(fill, th.Fg, 0.08)
				}
				kit.Surface(gtx, image.Rectangle{Max: d.Size}, d.Size.Y/2, kit.Floating, th.BorderStrong, fill)
				call.Add(gtx.Ops)
				return d
			})
		})
	})
}

func (c *chatView) entry(gtx C, th *theme.Theme, e flow.Entry) D {
	return c.entryAt(gtx, th, e, false)
}

func (c *chatView) entryAt(gtx C, th *theme.Theme, e flow.Entry, live bool) D {
	switch e.Kind {
	case flow.EntryUser:
		return c.userEntry(gtx, th, c.row(e.Seq), e.Text, 1)
	case flow.EntryAssistant:
		r := c.row(e.Seq)
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return c.replyAt(gtx, th, r, e.Text, replySize, live) }),
			layout.Rigid(func(gtx C) D {
				if live || strings.TrimSpace(e.Text) == "" {
					return D{}
				}
				return c.replyActions(gtx, th, r, e.Seq, e.Text)
			}),
		)
	case flow.EntryError:
		bg, fg := th.Chip(th.Red, th.Surface)
		return box(gtx, bg, theme.Mix(th.Surface, th.Red, 0.3), theme.RadiusCard, layout.Inset{Left: 14, Right: 14, Top: 10, Bottom: 10}, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return label(gtx, th, th.UIFont, 15, fg, 0, e.Text)
		})
	case flow.EntryTool:
		return c.tool(gtx, th, c.row(e.Seq), e)
	}
	return D{}
}

// pendingSeq, and those below, are the rows of messages on their way,
// far from an entry's seq.
const pendingSeq = -1 << 40

// userEntry is a message of the user's, on the right: as markdown, as a
// reply draws it, with its /skills as chips, unless it has neither, then
// as typed.
func (c *chatView) userEntry(gtx C, th *theme.Theme, r *entryRow, src string, opacity float32) D {
	if !r.parsed || r.text != src {
		blocks := mdview.ParseChat([]byte(src))
		plain := mdview.Plain(src, blocks)
		r.flat, r.doc.Hug = !mdview.MarkSkills(blocks) && plain, plain
		r.doc.Set(blocks)
		r.text, r.parsed = src, true
		r.doc.Size, r.doc.NoteSize, r.doc.Leading = promptSize, promptSize*0.875, readLeading
	}
	r.doc.Follow = c.tap // the row can be from this chat as it was open before
	if r.flat {
		return prompt(gtx, th, src, opacity)
	}
	r.doc.Surface = bubbleFill(th)
	return bubble(gtx, th, opacity, func(gtx C) D { return r.doc.Layout(gtx, th) })
}

// The chat's type, in real sp: replies and prompts at reading size, 1.45
// apart; work quieter and smaller; code and call output in the desktop's
// mono size (Small beside its 13 body), scaled as the replies are.
const (
	promptSize  unit.Sp = replySize
	readLeading         = 1.45
	workSize    unit.Sp = 14
	monoSize    unit.Sp = 12 * replySize / 13
)

// prompt is a message of the user's as typed, on the right.
func prompt(gtx C, th *theme.Theme, s string, opacity float32) D {
	return bubble(gtx, th, opacity, func(gtx C) D {
		return widget.Label{WrapPolicy: text.WrapWords, LineHeight: promptSize, LineHeightScale: readLeading}.Layout(gtx, th.Shaper, th.UIFont, promptSize, s, colorOp(gtx, th.Fg))
	})
}

func bubbleFill(th *theme.Theme) color.NRGBA { return theme.Mix(th.Surface, th.Primary, 0.16) }

// bubble is a message of the user's drawn by w, on the right.
func bubble(gtx C, th *theme.Theme, opacity float32, w layout.Widget) D {
	maxW := gtx.Constraints.Max.X * 84 / 100
	return layout.E.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Max.X = maxW
		gtx.Constraints.Min.X = 0
		if opacity < 1 {
			defer paint.PushOpacity(gtx.Ops, opacity).Pop()
		}
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 14, Right: 14, Top: 10, Bottom: 10}.Layout(gtx, w)
		call := m.Stop()
		r := min(gtx.Dp(20), d.Size.Y/2)
		paint.FillShape(gtx.Ops, bubbleFill(th), clip.RRect{Rect: image.Rectangle{Max: d.Size}, NW: r, NE: r, SW: r, SE: gtx.Dp(6)}.Op(gtx.Ops))
		call.Add(gtx.Ops)
		return d
	})
}

// reply draws an agent's markdown as the desktop's reader draws a file:
// parsed once for its text, laid out at the width each frame. Tapping a
// link opens a markdown file, or copies anything else.
func (c *chatView) reply(gtx C, th *theme.Theme, r *entryRow, src string) D {
	return c.replyAt(gtx, th, r, src, replySize, false)
}

// replyAt is reply at size: the turn's last at reading size, one between
// calls smaller. A live reply still streaming is healed so half-written
// bold, code or fences do not jump as tokens arrive.
func (c *chatView) replyAt(gtx C, th *theme.Theme, r *entryRow, src string, size unit.Sp, live bool) D {
	if !r.parsed || r.text != src || r.files != c.files || r.live != live || r.doc.Size != size {
		parsedSrc := src
		if live {
			parsedSrc = mdview.Heal(src)
		}
		blocks := mdview.ParseChat([]byte(parsedSrc))
		if c.files {
			linkPaths(blocks)
		}
		r.doc.Update(blocks) // a streaming reply keeps the folds the user opened
		r.text, r.files, r.live, r.parsed = src, c.files, live, true
		r.doc.Size, r.doc.NoteSize, r.doc.Leading = size, size*0.875, readLeading
	}
	r.doc.Follow = c.tap
	return r.doc.Layout(gtx, th)
}

// replySize is a reply's text size, in the chat's real sp.
const replySize unit.Sp = 15.5

// chatSheet draws the rounded Surface sheet under the chat header, with
// 26dp top corners and a 1px SurfaceElevated top border.
func chatSheet(gtx C, th *theme.Theme, w layout.Widget) D {
	var d D
	roundedSheet(gtx, th, image.Rectangle{Max: gtx.Constraints.Max}, gtx.Dp(26), 1, func() { d = w(gtx) })
	return d
}

// Lucide copy and reply paths for the reply action row.
const (
	icCopyPath  = "M10 8h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-8a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2zM16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"
	icQuotePath = "M9 17 4 12l5-5M20 18v-2a4 4 0 0 0-4-4H4"
)

// replyActions draws the quiet Copy and Quote icon row under an agent reply.
func (c *chatView) replyActions(gtx C, th *theme.Theme, r *entryRow, seq int64, src string) D {
	if r.copyBtn.Clicked(gtx) {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(src))})
		r.copiedUntil = gtx.Now.Add(1500 * time.Millisecond)
	}
	if r.quoteBtn.Clicked(gtx) {
		c.addQuote(gtx, seq, src)
	}
	copied := !r.copiedUntil.IsZero() && gtx.Now.Before(r.copiedUntil)
	if copied {
		gtx.Execute(op.InvalidateCmd{At: r.copiedUntil})
	}
	actBtn := func(gtx C, b *widget.Clickable, a11y string, drawIcon func(gtx C) D) D {
		return b.Layout(gtx, func(gtx C) D {
			semantic.LabelOp(a11y).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			return press(gtx, b, func(gtx C) D {
				w, h := gtx.Dp(minTap), gtx.Dp(minTap)
				if b.Pressed() {
					paint.FillShape(gtx.Ops, th.Pressed, clip.UniformRRect(image.Rect(0, 0, w, h), gtx.Dp(8)).Op(gtx.Ops))
				}
				m := op.Record(gtx.Ops)
				g := gtx
				g.Constraints = layout.Constraints{Max: image.Pt(w, h)}
				d := drawIcon(g)
				call := m.Stop()
				o := op.Offset(image.Pt((w-d.Size.X)/2, (h-d.Size.Y)/2)).Push(gtx.Ops)
				call.Add(gtx.Ops)
				o.Pop()
				return D{Size: image.Pt(w, h)}
			})
		})
	}
	return layout.Inset{Top: 2}.Layout(gtx, func(gtx C) D {
		o := op.Offset(image.Pt(-gtx.Dp(13), 0)).Push(gtx.Ops) // the icon lines up with the reply's text
		d := layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return actBtn(gtx, &r.copyBtn, "Copy reply", func(gtx C) D {
					if copied {
						return glyph(gtx, icCheck, 18, th.Green)
					}
					return sidebar.IconPath(gtx, icCopyPath, gtx.Dp(18), th.Muted)
				})
			}),
			layout.Rigid(layout.Spacer{Width: 4}.Layout),
			layout.Rigid(func(gtx C) D {
				return actBtn(gtx, &r.quoteBtn, "Quote reply", func(gtx C) D {
					return sidebar.IconPath(gtx, icQuotePath, gtx.Dp(18), th.Muted)
				})
			}),
		)
		o.Pop()
		return d
	})
}

// toolIconName maps a tool name to its sidebar.Icon glyph.
func toolIconName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell", "command", "run", "terminal", "exec":
		return "terminal"
	case "edit", "multiedit", "write", "write_file", "notebookedit", "replace", "apply_patch", "patch":
		return "pencil"
	case "grep", "glob", "search", "find", "websearch", "webfetch":
		return "search"
	case "agent", "task", "subagent":
		return "people"
	default:
		return "file"
	}
}

// tool is a call's one-line row (icon, tool name, argument in mono,
// chevron, with no box) that taps open to its output.
func (c *chatView) tool(gtx C, th *theme.Theme, r *entryRow, e flow.Entry) D {
	if r.click.Clicked(gtx) {
		r.open = !r.open
	}
	_, _, md := mdview.MarkdownLink(e.Path)
	md = md && c.files
	if r.file.Clicked(gtx) && md {
		c.tap(e.Path)
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	x := c.foldAt(gtx, &r.fold, r.open)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return r.click.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(44))
				if r.click.Pressed() {
					paint.FillShape(gtx.Ops, th.Pressed, clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Min}, gtx.Dp(8)).Op(gtx.Ops))
				}
				pointer.CursorPointer.Add(gtx.Ops)
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D { return glyph(gtx, toolIconName(e.Tool), 16, th.Muted) }),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Rigid(func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.Medium), 14.5, th.Fg, 1, e.Tool)
					}),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Flexed(1, func(gtx C) D {
						w := gtx.Constraints.Max.X
						gtx.Constraints.Min.X = 0
						d := label(gtx, th, th.MonoFont, 13, th.Fg, 1, e.Arg)
						return D{Size: image.Pt(w, d.Size.Y)}
					}),
					layout.Rigid(func(gtx C) D {
						if e.Add == 0 && e.Del == 0 || e.Failed {
							return D{}
						}
						return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
							return label(gtx, th, th.MonoFont, 12.5, th.Muted, 1, fmt.Sprintf("+%d −%d", e.Add, e.Del))
						})
					}),
					layout.Rigid(func(gtx C) D {
						if md {
							return layout.Inset{Left: 4}.Layout(gtx, func(gtx C) D { return linkButton(gtx, th, &r.file, "Open") })
						}
						return D{}
					}),
					layout.Rigid(func(gtx C) D {
						if !e.Done {
							return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return circle(gtx, th.Blue, 8) })
						}
						if !e.Failed {
							return D{}
						}
						return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
							return label(gtx, th, th.UIFont, 13, th.Readable(th.Red, th.Surface), 1, "failed")
						})
					}),
					layout.Rigid(func(gtx C) D {
						if !e.Done {
							return D{}
						}
						return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return chevron(gtx, x, 16, th.Muted) })
					}),
				)
			})
		}),
		layout.Rigid(func(gtx C) D {
			if !r.open && x == 0 {
				return D{}
			}
			f := th.MonoFont
			if e.Out == "" {
				f = th.UIFont
			}
			if !r.toolCached || r.toolArg != e.Arg || r.toolOut != e.Out || r.toolDone != e.Done {
				out := e.Out
				if out == "" {
					out = map[bool]string{true: "No output.", false: "Running."}[e.Done]
				}
				if e.Arg != "" {
					out = e.Arg + "\n\n" + out
				}
				r.toolArg, r.toolOut, r.toolDone = e.Arg, e.Out, e.Done
				r.toolDetab, r.toolCached = mdview.Detab(out), true
				r.toolLines = strings.Count(r.toolDetab, "\n") + 1
				r.toolW = 0
			}
			if r.moreOut.Clicked(gtx) {
				r.allOut = true
				x = c.foldMore(gtx, &r.fold)
			}
			if r.copyBtn.Clicked(gtx) {
				gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(e.Out))})
				r.copiedUntil = gtx.Now.Add(1500 * time.Millisecond)
			}
			copied := gtx.Now.Before(r.copiedUntil)
			if copied {
				gtx.Execute(op.InvalidateCmd{At: r.copiedUntil})
			}
			const shown = 40
			maxLines := shown
			if r.allOut {
				maxLines = 0
			}
			return r.fold.part(gtx, x, func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						return box(gtx, th.SurfaceSecondary, th.BorderSubtle, 14, layout.Inset{Left: 14, Right: 14, Top: 12, Bottom: 12}, func(gtx C) D {
							gtx.Constraints.Min.X = gtx.Constraints.Max.X
							lbl := widget.Label{MaxLines: maxLines, Truncator: "…", LineHeight: monoSize, LineHeightScale: 1.4}
							d := lbl.Layout(gtx, th.Shaper, f, monoSize, r.toolDetab, colorOp(gtx, th.Fg))
							if !r.allOut && r.toolW != gtx.Constraints.Max.X {
								// Wrapped rows count toward MaxLines too: one row more is taller only when the text was cut.
								rec := op.Record(gtx.Ops)
								lbl.MaxLines = shown + 1
								r.toolMore = lbl.Layout(gtx, th.Shaper, f, monoSize, r.toolDetab, colorOp(gtx, th.Fg)).Size.Y > d.Size.Y
								rec.Stop()
								r.toolW = gtx.Constraints.Max.X
							}
							return d
						})
					}),
					layout.Rigid(func(gtx C) D {
						if e.Out == "" {
							return layout.Spacer{Height: 8}.Layout(gtx)
						}
						return layout.Flex{}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								if r.allOut || !r.toolMore {
									return D{}
								}
								if r.toolLines <= shown {
									return linkButton(gtx, th, &r.moreOut, "Show all")
								}
								return linkButton(gtx, th, &r.moreOut, fmt.Sprintf("Show all %d lines", r.toolLines))
							}),
							layout.Rigid(func(gtx C) D {
								if copied {
									return linkButton(gtx, th, &r.copyBtn, "Copied")
								}
								return linkButton(gtx, th, &r.copyBtn, "Copy output")
							}),
						)
					}),
				)
			})
		}),
	)
}

var toolOut = color.NRGBA{R: 0xcf, G: 0xd2, B: 0xd8, A: 0xff}

// asks reports whether t waits on the user, for the card above the box.
func asks(t remote.Tab) bool {
	return t.Question != nil || t.Answer || len(t.Requests) > 0 || slices.Contains([]string{"pending-approval", "plan-ready", "awaiting-input"}, t.State)
}

// The sidebar.Icon glyphs the chat draws.
const (
	icBack    = "chevron-left"
	icDown    = "chevron-down"
	icRight   = "chevron-right"
	icAlert   = "circle-alert"
	icClock   = "clock"
	icLoader  = "loader"
	icCheck   = "check"
	icUp      = "arrow-up"
	icWifiOff = "wifi-off"
	icPeople  = "people"
)

// glyph draws sidebar.Icon's name in a size dp box.
func glyph(gtx C, name string, size unit.Dp, col color.NRGBA) D {
	return sidebar.Icon(gtx, name, gtx.Dp(size), col)
}

// spinner is the loader icon, turning once a second, or static when
// reduced motion is on.
func spinner(gtx C, size unit.Dp, col color.NRGBA) D {
	s := gtx.Dp(size)
	if !anim.Reduced() {
		a := float32(gtx.Now.UnixMilli()%1000) / 1000 * 2 * math.Pi
		defer op.Affine(f32.AffineId().Rotate(f32.Pt(float32(s)/2, float32(s)/2), a)).Push(gtx.Ops).Pop()
		smooth(gtx)
	}
	return sidebar.Icon(gtx, icLoader, s, col)
}

// circle is a filled dot of size dp.
func circle(gtx C, col color.NRGBA, size unit.Dp) D {
	s := gtx.Dp(size)
	paint.FillShape(gtx.Ops, col, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
	return D{Size: image.Pt(s, s)}
}

// roundButton is a 48dp round button around a lucide icon.
func roundButton(gtx C, th *theme.Theme, c *widget.Clickable, d string, size unit.Dp, col color.NRGBA) D {
	return roundButtonWhen(gtx, th, c, d, size, col, true)
}

func roundButtonWhen(gtx C, th *theme.Theme, c *widget.Clickable, d string, size unit.Dp, col color.NRGBA, live bool) D {
	draw := func(gtx C) D {
		s := gtx.Dp(48)
		if live && c.Pressed() {
			paint.FillShape(gtx.Ops, th.Pressed, clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
		}
		is := gtx.Dp(size)
		o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
		glyph(gtx, d, size, col)
		o.Pop()
		return D{Size: image.Pt(s, s)}
	}
	if !live {
		defer paint.PushOpacity(gtx.Ops, 0.4).Pop()
		return draw(gtx)
	}
	return c.Layout(gtx, func(gtx C) D { return press(gtx, c, draw) })
}

// midFlex is a row of children centred on its height, at least gtx's
// Min.Y: a Flex alone would stretch each child to that height and draw
// its text at the top.
func midFlex(gtx C, children ...layout.FlexChild) D {
	h := gtx.Constraints.Min.Y
	gtx.Constraints.Min.Y = 0
	m := op.Record(gtx.Ops)
	d := layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
	call := m.Stop()
	off := op.Offset(image.Pt(0, max(0, (h-d.Size.Y)/2))).Push(gtx.Ops)
	call.Add(gtx.Ops)
	off.Pop()
	return D{Size: image.Pt(d.Size.X, max(h, d.Size.Y))}
}
