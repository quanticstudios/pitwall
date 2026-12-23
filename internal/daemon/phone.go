package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/input"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// The phone page's chat: every tab in the sidebar's order, each agent's
// transcript, and messages and slash commands typed as the window types them.

// phoneSpinner is the spinner row pane's phone tab shows for status, held
// back as a pane chat's is. Callers hold d.mu.
func (d *Daemon) phoneSpinner(pane, status string, now time.Time) string {
	g := d.phoneSpin[pane]
	if status == "" {
		delete(d.phoneSpin, pane)
		return ""
	}
	if g == nil {
		g = &statusGate{}
		if d.phoneSpin == nil {
			d.phoneSpin = map[string]*statusGate{}
		}
		d.phoneSpin[pane] = g
	}
	return g.pass(status, now)
}

// trustRequests is the folder-trust card of pane's chat, which the phone
// answers as a chat's request.
func (d *Daemon) trustRequests(pane string) []remote.Request {
	pc, l, ok := d.paneChatOf(pane)
	if !ok {
		return nil
	}
	pc.mu.Lock()
	defer pc.mu.Unlock()
	_ = pc.catchUp(l) // a chat no client has read yet opens the card here
	var s session.Snapshot
	for _, in := range pc.snap.PendingUserInputs {
		if strings.HasPrefix(in.ID, trustAsk) {
			s.PendingUserInputs = append(s.PendingUserInputs, in)
		}
	}
	return remote.Requests(s, logs.Redact)
}

// seatCheck is an approval in a tab's inbox on a pane other than the
// tab's own, such as a council seat's, whose screen says whether the phone
// may answer it with Allow and Deny.
type seatCheck struct {
	tab, item int
	p         Pane
	a         model.Activity
	asked     string
}

// seatChecksLocked are the checks for tab i's inbox, whose own pane is
// pane. Callers hold d.mu.
func (d *Daemon) seatChecksLocked(i int, pane string, inbox []model.InboxItem) []seatCheck {
	var out []seatCheck
	for j, it := range inbox {
		if it.Kind != model.InboxApproval || it.PaneID == "" || it.PaneID == pane {
			continue
		}
		p, ai := d.panes[it.PaneID], d.activityIndex(it.PaneID)
		if p == nil || ai < 0 || d.inputs[it.PaneID] == nil {
			continue
		}
		if a := d.st.Activities[ai]; a.UpdatedAt.UnixNano() == it.At && remote.Answerable(a) {
			out = append(out, seatCheck{i, j, p, a, d.askedOf(a)})
		}
	}
	return out
}

// phoneTabs is every tab the phone lists, with each chat's pending requests
// read from its loop once d.mu is free.
func (d *Daemon) phoneTabs() []remote.Tab {
	settings := ctlHub{d}.Settings()
	d.mu.Lock()
	queued := make(map[string]int, len(d.mail.queue))
	for pane, q := range d.mail.queue {
		queued[pane] = len(q)
	}
	st := d.st
	st.Workspaces = slices.Clone(d.st.Workspaces)
	st.Closed = slices.Clone(d.st.Closed)
	d.fillFaces(&st)
	tabs := remote.Tabs(st, queued)
	chats := make([]*chat, len(tabs))
	panes := make([]Pane, len(tabs))
	pcs := make([]*paneChat, len(tabs))
	asked := make([]string, len(tabs))
	var seats []seatCheck
	var wchecks []workerCheck
	acts := d.attended()
	for i, t := range tabs {
		tabs[i].Seen = !t.Exited && slices.ContainsFunc(acts, func(a model.Activity) bool { return a.PaneID == t.Pane && a.SeenDone() })
		if t.Chat {
			chats[i] = d.chats[t.Pane]
		} else if t.Provider == model.ProviderClaude || t.Provider == model.ProviderCodex || t.Provider == model.ProviderAntigravity {
			panes[i] = d.panes[t.Pane]
		}
		if t.Provider == model.ProviderAntigravity && t.Send {
			tabs[i].Models = d.phoneAgyModels()
		}
		if t.Provider == model.ProviderCodex && t.Send {
			tabs[i].Models, tabs[i].Mode = phoneCodexModels(), d.phoneSettings[t.Pane].mode
		}
		if _, screen := d.phoneSettings[t.Pane]; !t.Chat {
			if _, live := d.liveStatusline(t.Pane); screen || live {
				set := d.settingsOf(t.Pane)
				tabs[i].Model, tabs[i].Effort = set.model, set.effort
			}
		}
		if ai := d.activityIndex(t.Pane); ai >= 0 {
			asked[i] = d.askedOf(d.st.Activities[ai])
		}
		tabs[i].Dropped = slices.Clone(d.phoneDropped[t.Pane])
		tabs[i].Inbox = phoneInbox(d.st.Inbox, t.ID)
		seats = append(seats, d.seatChecksLocked(i, t.Pane, tabs[i].Inbox)...)
		ws, chks := d.phoneWorkersLocked(&st, settings, i, t.ID)
		tabs[i].Workers = ws
		wchecks = append(wchecks, chks...)
		if rows, held, reason := d.chatQueued(t.Pane); !t.Chat && len(rows) > 0 {
			tabs[i].Queue, tabs[i].QueueHold = phoneRows(rows), queueHeld(held, reason)
			pcs[i] = d.paneChats[t.Pane]
		}
	}
	d.mu.Unlock()
	for i, pc := range pcs {
		if pc != nil { // why: pc.mu is never taken under d.mu
			pc.mu.Lock()
			tabs[i].QueueTurn = pc.snap.QueueTurn
			pc.mu.Unlock()
		}
	}
	finishPhoneWorkers(tabs, wchecks)
	for _, c := range seats {
		g := c.p.Snapshot()
		tabs[c.tab].Inbox[c.item].Answer = agent.AnswersYes(c.a.Provider, g) && confirmApproval(c.a, c.asked, g) == nil
	}
	for i, p := range panes {
		if p != nil {
			g := p.Snapshot()
			if tabs[i].Answer && !agent.AnswersYes(tabs[i].Provider, g) {
				tabs[i].Answer = false
				tabs[i].Buttons = nil
			}
			if tabs[i].Answer {
				a := model.Activity{Provider: tabs[i].Provider, State: model.AgentState(tabs[i].State)}
				if err := confirmApproval(a, asked[i], g); err != nil {
					tabs[i].AllowBlocked = "Allow is unavailable because pitwall cannot confirm this permission prompt. Deny or open it on the desktop."
				}
			}
			if _, ok := agent.TrustPopup(tabs[i].Provider, g); ok {
				tabs[i].Requests = d.trustRequests(tabs[i].Pane)
			}
			tabs[i].Question = agent.ReadQuestion(tabs[i].Provider, g)
			if q := tabs[i].Question; q != nil {
				q.Prompt = logs.Redact(q.Prompt)
				for j := range q.Options {
					q.Options[j].Label = logs.Redact(q.Options[j].Label)
				}
			}
			if q := tabs[i].Question; q != nil {
				tabs[i].State = "awaiting-input"
				tabs[i].Label = "Input"
				tabs[i].Detail = q.Prompt
				tabs[i].Answer = false
				tabs[i].Reply = false
				tabs[i].Buttons = nil
			}
			tabs[i].Attach = tabs[i].Send
			if mode := agent.ClaudeMode(g); mode != "" && tabs[i].Provider == model.ProviderClaude && tabs[i].Modes != nil { // the footer moves with Shift+Tab, which fires no hook
				if mode == "bypassPermissions" {
					tabs[i].Modes = remote.ModesOf(tabs[i].Provider, mode)
				}
				tabs[i].Mode = mode
			}
			m, e := agent.ClaudeSettings(g)
			status := ""
			if tabs[i].State == string(model.StateWorking) {
				status = agent.LiveScreen(tabs[i].Provider, g).Status
			}
			d.mu.Lock()
			tabs[i].Spinner = logs.Redact(d.phoneSpinner(tabs[i].Pane, status, time.Now()))
			d.keepPaneSettings(tabs[i].Pane, p, model.ProviderClaude, m, e)
			_, hasSL := d.liveStatusline(tabs[i].Pane)
			set := d.settingsOf(tabs[i].Pane)
			d.mu.Unlock()
			if m != "" {
				tabs[i].Model = m
			}
			if e != "" {
				tabs[i].Effort = e
			}
			if hasSL { // the statusline's own words beat the screen's
				tabs[i].Model, tabs[i].Effort = cmp.Or(set.model, tabs[i].Model), cmp.Or(set.effort, tabs[i].Effort)
			}
			if mdl, eff, ok := agent.CodexFooter(g); ok && tabs[i].Provider == model.ProviderCodex && tabs[i].Send {
				tabs[i].Model, tabs[i].Effort = mdl, eff
			}
			if mode, mdl, eff, ok := agent.AgyFooter(g); ok && tabs[i].Provider == model.ProviderAntigravity && tabs[i].Send {
				tabs[i].Mode, tabs[i].Model, tabs[i].Effort = mode, mdl, eff
			}
		}
	}
	for i, c := range chats {
		if c != nil {
			c.run(func() {
				tabs[i].Requests = remote.Requests(c.snap, logs.Redact)
				tabs[i].Queue, tabs[i].QueueHold = phoneRows(c.snap.QueuedInputs), queueHeld(c.snap.QueuePaused, c.snap.QueueReason)
				tabs[i].QueueTurn = c.snap.QueueTurn
			})
		}
	}
	for i := range tabs {
		if tabs[i].Queued > 0 && !tabs[i].Chat {
			if _, err := d.readyWindow(tabs[i].Pane, true); err != nil {
				tabs[i].Hold, tabs[i].HoldMenu = err.Error(), errors.Is(err, errFormUp)
				if errors.Is(err, errDraft) {
					tabs[i].Hold = "you are typing in this tab on the desktop"
				}
			} else {
				d.mu.Lock()
				if d.agentAway(tabs[i].Pane) {
					tabs[i].Hold = "the agent has another command in the foreground"
				} else if d.mail.drafting[tabs[i].Pane] && time.Since(d.mail.keyAt[tabs[i].Pane]) < sendQuiet.get() {
					tabs[i].Hold = "you are typing in this tab on the desktop"
				}
				d.mu.Unlock()
			}
		}
		tabs[i].Icon = d.phoneIcons.Of(tabs[i].Dir) // why: off d.mu, since it reads the disk
	}
	return tabs
}

// phoneChanged is closed at the next change.
func (d *Daemon) phoneChanged() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.phoneTick == nil {
		d.phoneTick = make(chan struct{})
	}
	return d.phoneTick
}

// phoneChatEntries is chat's transcript as the phone shows it: a chat
// tab's, or a live agent pane's pane chat's, which the window reads too.
func (d *Daemon) phoneChatEntries(id string) ([]flow.Entry, string, bool) {
	d.mu.Lock()
	c := d.chats[id]
	d.mu.Unlock()
	if c == nil {
		return d.paneChatEntries(id)
	}
	var es []flow.Entry
	var mdl string
	ok := c.run(func() {
		c.open() // why: a chat restored after a restart has no snapshot until its log is read
		es, mdl = phoneEntries(c.snap.Content, c.cfg.Model)
	})
	return es, mdl, ok
}

// phoneChatMenu is chat's / menu as the window's composer lists it:
// a chat tab's, or a live agent pane's pane chat's, which ChatEntries
// read just before.
func (d *Daemon) phoneChatMenu(id string) []session.Command {
	d.mu.Lock()
	c := d.chats[id]
	d.mu.Unlock()
	if c == nil {
		pc, l, ok := d.paneChatOf(id)
		if !ok {
			return nil
		}
		pc.mu.Lock()
		defer pc.mu.Unlock()
		pc.commands(l, time.Now())
		return slices.Clone(pc.snap.Commands)
	}
	var cmds []session.Command
	c.run(func() { cmds = slices.Clone(c.snap.Commands) })
	return cmds
}

// paneChatEntries is a live Claude Code, Codex or agy pane's chat as the
// phone shows it, the same chat the window reads; false for any other
// pane. A chat with subscribers is kept current by its stream, so this
// reads it again only when it never read its transcript.
func (d *Daemon) paneChatEntries(id string) ([]flow.Entry, string, bool) {
	pc, l, ok := d.paneChatOf(id)
	if !ok {
		return nil, "", false
	}
	d.mu.Lock()
	streamed := d.paneStreaming(id)
	d.mu.Unlock()
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if !streamed || pc.off == 0 {
		if err := pc.catchUp(l); err != nil && pc.off == 0 {
			return nil, "", false
		}
	}
	from, _ := paneWindow(pc.snap.Content, pc.at, pc.start)
	es, mdl := phoneEntries(pc.snap.Content[from:], "")
	return es, mdl, true
}

// phoneEntries is a chat's items as the phone's entries, and the model the
// latest names, mdl when none does.
func phoneEntries(items []session.Item, mdl string) ([]flow.Entry, string) {
	var es []flow.Entry
	for i, it := range items {
		e := flow.Entry{Seq: int64(i + 1), Text: it.Text}
		switch it.Kind {
		case session.KindUserPrompt:
			e.Kind = flow.EntryUser
			if strings.TrimSpace(e.Text) == "" {
				e.Text = imageMarkers(it.Attachments)
			}
		case session.KindAssistantText:
			e.Kind = flow.EntryAssistant
		case session.KindSystem: // a command the chat answered itself, as /usage
			switch {
			case !strings.HasPrefix(it.ID, session.DialogID):
				continue
			case it.Phase == session.PhaseCommand:
				e.Kind = flow.EntryUser
			case it.Phase == session.PhaseOutput:
				// why: the phone reads a reply as markdown, which joins lines
				e.Kind, e.Text = flow.EntryAssistant, strings.ReplaceAll(it.Text, "\n", "\n\n")
			default:
				continue
			}
		case session.KindToolCall:
			if it.Tool == nil {
				continue
			}
			t := it.Tool
			e.Kind, e.Text, e.Tool, e.Arg, e.Path = flow.EntryTool, "", t.ToolName, flow.ToolArg(*t), flow.ToolPath(*t)
			e.Out, e.Done, e.Failed = cutOut(t.Output), t.Status != "running", t.Status == "failed"
			e.Add, e.Del = flow.ToolStat(*t)
		default:
			continue
		}
		if it.Model != nil && *it.Model != "" {
			mdl = *it.Model
		}
		e.At = phoneAt(it)
		es = append(es, e)
	}
	return es, mdl
}

// imageMarkers formats "[Image #1] [Image #2]" for image attachments when a
// prompt carries no text of its own.
func imageMarkers(atts []session.Attachment) string {
	var parts []string
	for _, a := range atts {
		if a.Kind == "image" {
			parts = append(parts, fmt.Sprintf("[Image #%d]", len(parts)+1))
		}
	}
	return strings.Join(parts, " ")
}

// phoneAt is when item it began, in Unix ms, 0 when unknown.
func phoneAt(it session.Item) int64 {
	s := it.CreatedAt
	if s == "" {
		s = it.UpdatedAt
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// phoneSink wakes a phone's stream at each push to the chat it shows; the
// stream reads the entries itself.
type phoneSink chan struct{}

func (p phoneSink) Deltas(proto.ChatDeltas) { p.Removed("") }
func (p phoneSink) Removed(string) {
	select {
	case p <- struct{}{}:
	default:
	}
}
func (phoneSink) ListChanged() {}

// phoneWatch subscribes a phone's stream to pane's chat, a chat tab's or a
// pane chat's: the channel gets a value at each change, and stop ends it.
// A nil channel for a pane with no chat, whose transcript the phone reads
// itself.
func (d *Daemon) phoneWatch(pane string) (<-chan struct{}, func()) {
	s := make(phoneSink, 1)
	var err error
	if _, cerr := d.chat(pane); cerr == nil {
		err = chatHub{d}.Subscribe(pane, s)
	} else {
		err = d.paneSubscribe(pane, s, false) // nothing of the chat goes through it
	}
	if err != nil {
		return nil, nil
	}
	d.awayPhone(pane, 1)
	return s, func() { d.chatUnsubscribe(pane, s); d.awayPhone(pane, -1) }
}

func cutOut(s string) string {
	if r := []rune(s); len(r) > 4000 {
		return string(r[:4000]) + "…"
	}
	return s
}

// phoneSend types text into Claude Code or Codex even during a turn, holding
// for the user's draft, forms and approvals. Other agents wait for idle.
// It returns the message's id, which a tab lists in
// Dropped if the agent leaves the pane before the message goes in. A chat
// tab gets it as a turn, or queued behind one, with id 0. A shell never
// gets it.
func (d *Daemon) phoneSend(pane, text string) (uint64, error) {
	return d.phoneSendPaths(pane, text, nil, nil)
}

// phoneSendPaths is phoneSend with image paths typed before text and quoted
// texts pasted after it.
func (d *Daemon) phoneSendPaths(pane, text string, images, quoted []string) (uint64, error) {
	d.mu.Lock()
	d.awaySeen(pane)
	c := d.chats[pane]
	prov := d.paneProvider(pane)
	d.mu.Unlock()
	if c != nil {
		if remote.Clean(text) == "" {
			return 0, errors.New("the message is empty")
		}
		return 0, chatRefusal(d.chatRequest(context.Background(), proto.ChatSend{Chat: pane, Text: text}))
	}
	if !model.IsAgent(prov) || prov == model.ProviderTerminal {
		return 0, errors.New("that tab runs no agent; type into a shell in its tab")
	}
	if d.paneExited(pane) {
		return 0, errors.New("the agent in that tab has exited")
	}
	d.mu.Lock()
	d.phoneSeq++
	l := letter{text: text, images: images, quoted: quoted, plain: true, window: true, phone: d.phoneSeq, owner: prov}
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 && model.PaneChat(d.st.Panes[i]) {
		l.row = &session.QueuedInput{ID: newUUID(), Text: text, CreatedAt: session.Stamp(time.Now()), Recipients: []string{}}
	}
	d.mu.Unlock()
	return l.phone, d.userDeliver(pane, l)
}

// agentGone reports whether the agent phone letter l was for has left
// pane: the pane exited or names another agent, or none, as checkForeground
// and detect decide. A tool in the foreground is not that.
// Callers hold d.mu.
func (d *Daemon) agentGone(pane string, l letter) bool {
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane })
	return i < 0 || d.st.Panes[i].Exited || d.paneProvider(pane) != l.owner
}

// agentAway reports whether another process group than the one pane's
// agent hooks named holds the foreground: a tool of the agent's, or what
// was left after it exited, until checkForeground decides. Nothing goes in
// then. Callers hold d.mu.
func (d *Daemon) agentAway(pane string) bool {
	f, ok := d.panes[pane].(foregrounder)
	if !ok || d.live.fg[pane] <= 0 {
		return false
	}
	pg := f.Foreground()
	return pg > 0 && pg != d.live.fg[pane]
}

// dropOrphanPhone drops pane's phone letters whose agent left the pane.
// Callers hold d.mu.
func (d *Daemon) dropOrphanPhone(pane string) {
	for i := len(d.mail.queue[pane]) - 1; i >= 0; i-- {
		if l := d.mail.queue[pane][i]; l.phone != 0 && d.agentGone(pane, l) {
			if l.notify != nil {
				notifyLetter(l.notify, sendOutcome{err: errors.New("the agent left that pane")})
			}
			d.dropLetter(pane, i)
			d.notePhoneDropped(pane, l.phone)
			log.Printf("pane %s: phone message %d dropped: its agent left the pane", pane, l.phone)
		}
	}
}

// dropLetter takes letter i out of pane's queue. Callers hold d.mu.
func (d *Daemon) dropLetter(pane string, i int) {
	if q := d.mail.queue[pane]; len(q) == 1 {
		delete(d.mail.queue, pane)
	} else {
		d.mail.queue[pane] = slices.Delete(q, i, i+1)
		d.wake(pane, 0)
	}
	d.changed()
}

// maxDropped is how many dropped phone messages a pane keeps for its tab.
const maxDropped = 20

// notePhoneDropped lists phone message id among pane's dropped ones.
// Callers hold d.mu.
func (d *Daemon) notePhoneDropped(pane string, id uint64) {
	if d.phoneDropped == nil {
		d.phoneDropped = map[string][]uint64{}
	}
	ids := append(d.phoneDropped[pane], id)
	d.phoneDropped[pane] = ids[max(0, len(ids)-maxDropped):]
	d.changed()
}

// paneProvider is pane's agent, from its pane or its activity. Callers
// hold d.mu.
func (d *Daemon) paneProvider(pane string) model.Provider {
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 && d.st.Panes[i].Provider != "" {
		return d.st.Panes[i].Provider
	}
	if i := d.activityIndex(pane); i >= 0 {
		return d.st.Activities[i].Provider
	}
	return ""
}

// paneExited reports whether pane's command has ended.
func (d *Daemon) paneExited(pane string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane })
	return i >= 0 && d.st.Panes[i].Exited
}

// phoneAgyModels is agy's models for the phone's model chip, nil until
// `agy models` answered. The first call lists them off d.mu, since that
// can take seconds, and wakes the phone's streams once they are in.
// Callers hold d.mu.
func (d *Daemon) phoneAgyModels() []string {
	d.agyListing.Do(func() {
		go func() {
			l := agyFamilies(d.agyModels())
			d.mu.Lock()
			defer d.mu.Unlock()
			d.agyList = l
			if d.phoneTick != nil {
				close(d.phoneTick)
				d.phoneTick = nil
			}
		}()
	})
	return d.agyList
}

// agyFamilies are the model ids `agy models` prints in list, without the
// effort suffix it adds to each, in its order: what agy's /model takes.
func agyFamilies(list string) []string {
	var out []string
	for line := range strings.SplitSeq(list, "\n") {
		id, _, _ := strings.Cut(strings.TrimSpace(line), "\t")
		for _, e := range remote.Efforts {
			if f, ok := strings.CutSuffix(id, "-"+e); ok {
				id = f
				break
			}
		}
		if agyValue.MatchString(id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// phoneSet sets pane's model, effort or permission mode from the phone's
// "/model <id>", "/effort <level>" or "/mode <mode>" as the desktop's pane
// chat does (paneSet): Claude Code's pickers or agy's own commands, and
// Shift+Tab until the footer reads the mode.
func (d *Daemon) phoneSet(pane, command string) error {
	what, value, _ := strings.Cut(strings.TrimPrefix(command, "/"), " ")
	var m proto.ChatSet
	switch what {
	case "model":
		m.Model = value
	case "effort":
		m.Effort = value
	case "mode":
		m.Mode = value
	default:
		return fmt.Errorf("pitwall sets only the model, the effort and the mode, not %q", command)
	}
	d.mu.Lock()
	l := paneLive{p: d.panes[pane]}
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 {
		l.prov = d.st.Panes[i].Provider
	}
	if ai := d.activityIndex(pane); l.prov == "" && ai >= 0 {
		l.prov = d.st.Activities[ai].Provider
	}
	d.mu.Unlock()
	if l.p == nil {
		return fmt.Errorf("no running pane %s", pane)
	}
	return d.paneSet(pane, l, m)
}

// phoneCommand sets a Claude Code pane's model or effort for its running
// session only, from command, "/model <name>" or "/effort <level>". Claude
// Code saves a typed "/model <name>" as the default for every new session,
// so this opens the bare /model picker or /effort slider instead, moves to
// the pick, checks the screen shows it, and presses s, the key for this
// session only. Anything unexpected closes the menu with Esc and changes
// nothing. Only while the agent waits at its input box: not during a turn,
// a question or a form, and not into the user's draft. Commands to one
// pane take turns; sendMu, which every pane's delivery takes, is held only
// while keys go in. Before each key, under sendMu, the menu it is for must
// still show and nobody may have typed in the pane: desktop keys bypass
// sendMu, so the user can close the menu and start a draft while a key
// waits for it.
func (d *Daemon) phoneCommand(pane, command string) error {
	what, value, _ := strings.Cut(strings.TrimPrefix(command, "/"), " ")
	if what != "model" && what != "effort" {
		return fmt.Errorf("pitwall sets only the model and the effort, not %q", command)
	}
	defer d.paneCommandLock(pane)()
	p, since, err := d.typeCommand(pane, "/"+what)
	if err != nil {
		return err
	}
	m := menuKeys{d, pane, p, since}
	if err := m.pickForSession(what, value); err != nil || what != "model" {
		return err
	}
	// why: in a conversation Claude Code asks to confirm the switch, which the phone's pick already did.
	for deadline := time.Now().Add(switchWait.get()); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if agent.SwitchModelAsked(p.Snapshot()) {
			return m.press(agent.SwitchModelAsked, "1")
		}
	}
	return nil
}

// menuKeys presses keys into the menu a phone command opened in pane p at
// since, the time of the user's last key then.
type menuKeys struct {
	d     *Daemon
	pane  string
	p     Pane
	since time.Time
}

// pickForSession moves the open /model picker or /effort slider in p to
// value one step at a time, reading the screen after each, and presses s.
// A picker taller than its pane shows only some rows. While the pick is out
// of view it walks up to the first row, as Up there wraps to the picker's
// "More models" row, then down until the rows end.
func (m menuKeys) pickForSession(what, value string) error {
	back, forth, top := key.NameUpArrow, key.NameDownArrow, 1
	up := func(g vt.Grid) bool { _, _, ok := agent.ModelMenu(g); return ok }
	read := func() (target, at int, ok bool) {
		g := m.p.Snapshot()
		if what == "model" {
			rows, cursor, ok := agent.ModelMenu(g)
			return agent.ModelRow(rows, value), cursor, ok
		}
		levels, at, ok := agent.EffortMenu(g)
		return slices.Index(levels, value), at, ok
	}
	if what == "effort" {
		back, forth, top = key.NameLeftArrow, key.NameRightArrow, 0
		up = func(g vt.Grid) bool { _, _, ok := agent.EffortMenu(g); return ok }
	}
	target, at, ok := waitMenu(read, func(_, _ int, ok bool) bool { return ok })
	if !ok {
		err := fmt.Errorf("Claude Code's /%s menu did not open, so nothing changed; try again in a moment", what)
		if agent.SessionMenuUp(m.p.Snapshot()) {
			return m.cancel(err)
		}
		return err
	}
	offersNo := fmt.Errorf("Claude Code here offers no %s %s, so nothing changed", value, what)
	walk := back
	for range maxMenuSteps {
		if target == at {
			if err := m.press(up, "s"); err != nil {
				return err
			}
			// Wait for s to reach the pane and close the menu before releasing
			// paneCommandLock, so a queued command does not see the old menu.
			waitMenu(read, func(_, _ int, ok bool) bool { return !ok })
			return nil
		}
		looking := target < 0
		if looking && walk == back && at == top {
			walk = forth
		}
		step := walk
		switch {
		case target > at:
			step = forth
		case target >= 0:
			step = back
		}
		if err := m.press(up, step); err != nil {
			return err
		}
		from := at
		target, at, ok = waitMenu(read, func(_, at int, ok bool) bool { return ok && at != from })
		switch {
		case !ok && looking && step == forth:
			return m.cancel(offersNo) // past the last row
		case !ok:
			return m.cancel(fmt.Errorf("Claude Code's /%s menu changed, so nothing changed", what))
		case at != from:
		case looking && walk == back:
			walk = forth // a slider stops at its lowest level
		case looking:
			return m.cancel(offersNo)
		default:
			return m.cancel(fmt.Errorf("Claude Code's /%s menu did not move to %s, so nothing changed", what, value))
		}
	}
	return m.cancel(fmt.Errorf("Claude Code's /%s menu did not move to %s, so nothing changed", what, value))
}

// maxMenuSteps caps the keys pickForSession presses in one menu.
const maxMenuSteps = 40

// waitMenu reads the menu until done says so or menuWait passes, and
// returns the last read.
func waitMenu(read func() (int, int, bool), done func(int, int, bool) bool) (target, at int, ok bool) {
	for deadline := time.Now().Add(menuWait.get()); ; time.Sleep(20 * time.Millisecond) {
		target, at, ok = read()
		if done(target, at, ok) || time.Now().After(deadline) {
			return target, at, ok
		}
	}
}

// cancel closes the open menu with Esc, which saves nothing, and returns
// err.
func (m menuKeys) cancel(err error) error {
	if e := m.press(agent.SessionMenuUp, key.NameEscape); e != nil {
		return e
	}
	return err
}

// press presses k under sendMu, if the pane is still p, nobody typed in it
// since m.since, and up reads its screen as the menu k is for.
func (m menuKeys) press(up func(vt.Grid) bool, k key.Name) error {
	d := m.d
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	same, typed := d.panes[m.pane] == m.p, d.mail.keyAt[m.pane].After(m.since)
	d.mu.Unlock()
	switch {
	case !same:
		return errors.New("that pane closed, so pitwall stopped")
	case typed:
		return errors.New("someone typed in that pane, so pitwall left the agent's menu to them")
	case !up(m.p.Snapshot()):
		return errors.New("the agent's menu closed, so pitwall stopped")
	}
	return d.handle(context.Background(), proto.Input{Pane: m.pane, Data: press(k, m.p.Modes())})
}

// typeCommand checks pane is ready for command and types it with Enter,
// under sendMu, as deliver types a message. since is the time it records as
// the user's last key in pane.
func (d *Daemon) typeCommand(pane, command string) (_ Pane, since time.Time, err error) {
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	prov := d.paneProvider(pane)
	d.mu.Unlock()
	if prov != model.ProviderClaude && prov != model.ProviderCodex {
		return nil, since, errors.New("only Claude Code and Codex take the model and effort from here")
	}
	p, busy, err := d.ready(pane)
	if err != nil {
		if busy {
			return nil, since, fmt.Errorf("%w; try again when it waits at its input box", err)
		}
		return nil, since, err
	}
	if agent.FormUp(prov, p.Snapshot(), "") {
		return nil, since, errors.New("that pane shows a form; answer it in its tab")
	}
	d.noteUserKey(pane, nil)
	d.mu.Lock()
	since = d.mail.keyAt[pane]
	d.mu.Unlock()
	if err := d.handle(context.Background(), proto.Input{Pane: pane, Data: input.Text(remote.Clean(command))}); err != nil {
		return nil, since, err
	}
	return p, since, d.pressEnter(pane, p, command)
}

// paneCommandLock locks pane's slash commands and returns the unlock.
func (d *Daemon) paneCommandLock(pane string) func() {
	d.mu.Lock()
	if d.paneCmd == nil {
		d.paneCmd = map[string]*sync.Mutex{}
	}
	m := d.paneCmd[pane]
	if m == nil {
		m = &sync.Mutex{} // ponytail: one per pane that took a command, never freed; a few bytes each
		d.paneCmd[pane] = m
	}
	d.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// switchWait is how long after /model the confirm dialog may take to show.
var switchWait = newTiming(1500 * time.Millisecond)

// menuWait is how long Claude Code may take to open or move its /model
// picker or /effort slider.
var menuWait = newTiming(3 * time.Second)

// phoneSettings are a pane's model and effort as its screen last showed
// them, and the Codex permission pitwall last set (codexMode).
type phoneSettings struct{ model, effort, mode string }

// keepPaneSettings records model and effort from the pane's screen. Callers hold d.mu.
func (d *Daemon) keepPaneSettings(id string, p Pane, prov model.Provider, m, e string) {
	if d.panes[id] != p || d.paneProvider(id) != prov {
		return
	}
	settings := d.phoneSettings[id]
	before := settings
	if m != "" {
		settings.model = m
	}
	if e != "" {
		settings.effort = e
	}
	if settings == before {
		return
	}
	if d.phoneSettings == nil {
		d.phoneSettings = map[string]phoneSettings{}
	}
	d.phoneSettings[id] = settings
	d.changed()
}

// phoneRows is a chat's queue as the phone page lists it, redacted.
func phoneRows(qs []session.QueuedInput) []remote.QueueRow {
	out := make([]remote.QueueRow, len(qs))
	for i, q := range qs {
		out[i] = remote.QueueRow{ID: q.ID, Text: logs.Redact(q.Text), Error: q.Error}
	}
	return out
}

// phoneQueue runs the phone's Send now, Remove or move to index on a
// queued message of pane's chat, a pane chat's or a chat tab's, as the
// window's would.
func (d *Daemon) phoneQueue(pane, id, action string, index int) error {
	return chatRefusal(d.chatRequest(context.Background(), proto.ChatQueue{Chat: pane, Action: action, ID: id, Index: index}))
}
