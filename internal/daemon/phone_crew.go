package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/form"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
)

// workerCheck holds the handles collected under d.mu to finish filling a
// remote.Worker off d.mu (screen confirmation and managed chat snapshot).
type workerCheck struct {
	tabIdx    int
	workerIdx int
	pane      Pane
	prov      model.Provider
	asked     string
	chat      *chat
}

// phoneWorkersLocked builds parentID's child workers and queued plan tasks for
// Tab.Workers under d.mu, returning any screen/chat checks that must run after
// d.mu unlocks.
func (d *Daemon) phoneWorkersLocked(st *model.State, settings config.Settings, tabIdx int, parentID string) ([]remote.Worker, []workerCheck) {
	rows := st.WorkRail(parentID, nil)
	g := fleet.Build(fleet.Input{State: *st, Settings: settings, Now: time.Now(), Orchestrator: parentID})
	lanesByWS := make(map[string]*fleet.Lane, len(rows))
	var queuedLanes []*fleet.Lane
	for _, l := range g.Lanes() {
		if l.Queued {
			queuedLanes = append(queuedLanes, l)
			continue
		}
		if l.Workspace != "" {
			lanesByWS[l.Workspace] = l
		}
	}
	// The phone lists only what is left to do of the closed tabs' work.
	closed := slices.DeleteFunc(crew.ClosedWorkers(st, parentID, time.Now()), func(w crew.Worker) bool { return !w.QueuedTask })
	if len(rows) == 0 && len(queuedLanes) == 0 && len(closed) == 0 {
		return nil, nil
	}
	out := make([]remote.Worker, 0, len(rows)+len(queuedLanes))
	var checks []workerCheck
	for _, row := range rows {
		rw := remote.Worker{Worker: row}
		wi := slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.ID == row.ID })
		if wi < 0 {
			out = append(out, rw)
			continue
		}
		w := st.Workspaces[wi]
		cw := crew.Worker{
			Worker:  row,
			Title:   cmp.Or(w.FleetMeta.Title, row.Name),
			Ticket:  st.Ticket(w),
			Agent:   w.Lane.Agent,
			Face:    w.Lane.Face,
			Model:   w.Lane.Model,
			Effort:  w.Lane.Effort,
			Driver:  w.Lane.Driver,
			Timebox: w.Lane.Timebox,
		}
		if stats, ok := st.Stats[w.ID]; ok {
			cw.Additions, cw.Deletions = stats.Additions, stats.Deletions
		}
		crew.ApplyFleetLane(&cw, lanesByWS[w.ID])
		var wf *model.Form
		for i := range d.st.Forms {
			if d.st.Forms[i].Waits && d.st.Forms[i].WorkspaceID == w.ID {
				f := d.st.Forms[i]
				wf = &f
				break
			}
		}
		var acts []model.Activity
		for _, a := range d.st.TabShared(d.st.Activities) {
			if a.WorkspaceID == w.ID {
				acts = append(acts, a)
			}
		}
		act := model.Aggregate(acts)

		var paneID, chatID string
		prov := cw.Provider
		if w.Chat != "" {
			chatID = w.Chat
			if ci := slices.IndexFunc(d.st.Chats, func(c model.Chat) bool { return c.ID == w.Chat }); ci >= 0 {
				c := d.st.Chats[ci]
				prov = cmp.Or(c.Provider, prov)
				if c.Model != "" {
					if c.Model != cw.Model {
						cw.Effort = c.Effort
					}
					cw.Model = c.Model
				}
				cw.Effort = cmp.Or(c.Effort, cw.Effort)
			}
		} else {
			switch {
			case act != nil && act.PaneID != "":
				paneID = act.PaneID
			case wf != nil && wf.PaneID != "":
				paneID = wf.PaneID
			default:
				if aps := d.st.AgentPanes(w); len(aps) > 0 {
					paneID = aps[0].Pane.ID
				} else {
					for _, p := range d.st.Panes {
						if p.WorkspaceID == w.ID {
							paneID = p.ID
							break
						}
					}
				}
			}
			if paneID != "" {
				prov = cmp.Or(prov, d.paneProvider(paneID))
			}
		}
		if prov == "" && act != nil {
			prov = act.Provider
		}
		if paneID != "" {
			for _, p := range d.st.Panes {
				if p.ID == paneID {
					cw.Model = cmp.Or(cw.Model, p.Model)
					cw.Effort = cmp.Or(cw.Effort, p.Effort)
					break
				}
			}
		}
		cw.Provider = prov
		applyRedactedCrewMeta(&rw, cw)
		rw.Pane, rw.Chat = paneID, chatID
		rw.State = d.st.WorkerLaneState(w)
		rw.StartedAt = w.Lane.Start
		if rw.StartedAt.IsZero() {
			rw.StartedAt = w.UpdatedAt
		}
		if hist := d.st.WorkerHistory[w.ID]; len(hist) > 0 {
			rw.History = make([]remote.WorkerEvent, len(hist))
			for i, ev := range hist {
				rw.History[i] = remote.WorkerEvent{State: ev.State, At: ev.At}
			}
		}
		if pr, ok := d.st.PRs[w.ID]; ok {
			rw.PR = remote.WorkerPRFromModel(&pr)
		}
		if chatID == "" && paneID != "" {
			if rows, _, _ := d.chatQueued(paneID); len(rows) > 0 {
				rw.Queue = phoneRows(rows)
				rw.Queued = len(rows)
			} else if q := d.mail.queue[paneID]; len(q) > 0 {
				rw.Queued = len(q)
				rw.Queue = make([]remote.QueueRow, len(q))
				for i, l := range q {
					id := fmt.Sprintf("m-%d", i)
					if l.row != nil && l.row.ID != "" {
						id = l.row.ID
					}
					rw.Queue[i] = remote.QueueRow{ID: id, Text: logs.Redact(l.text)}
				}
			}
		}
		var asked string
		if act != nil {
			rw.At = act.UpdatedAt.UnixNano()
			rw.ActivityState = string(act.State)
			rw.Detail = logs.Redact(act.Detail)
			rw.Command = logs.Redact(act.Command)
			rw.Menu = act.Menu
			rw.Buttons = redactStrings(act.Buttons)
			rw.Options = redactStrings(act.Options)
			if chatID == "" {
				rw.Answer = remote.Answerable(*act)
				asked = d.askedOf(*act)
			}
		}
		if wf != nil {
			rw.FormID = wf.ID
			rw.FormTitle = logs.Redact(wf.Title)
			if pf, err := form.Parse([]byte(wf.Spec)); err == nil && !formHasFields(pf) {
				btns := pf.Buttons()
				rw.FormButtons = make([]remote.WorkerFormButton, len(btns))
				for i, b := range btns {
					rw.FormButtons[i] = remote.WorkerFormButton{
						ID:     b.ID,
						Label:  logs.Redact(b.Text),
						Cancel: b.Cancel,
					}
				}
			}
		}
		idx := len(out)
		out = append(out, rw)
		if chatID != "" {
			if c := d.chats[chatID]; c != nil {
				checks = append(checks, workerCheck{tabIdx: tabIdx, workerIdx: idx, chat: c})
			}
		} else if paneID != "" && (rw.Answer || rw.State == model.LaneNeedsYou) {
			if p := d.panes[paneID]; p != nil && (prov == model.ProviderClaude || prov == model.ProviderCodex || prov == model.ProviderAntigravity) {
				checks = append(checks, workerCheck{tabIdx: tabIdx, workerIdx: idx, pane: p, prov: prov, asked: asked})
			}
		}
	}
	for _, ql := range queuedLanes {
		closed = append(closed, crew.QueuedWorker(ql))
	}
	for _, cw := range closed {
		rw := remote.Worker{Worker: cw.Worker}
		rw.Name = logs.Redact(rw.Name)
		applyRedactedCrewMeta(&rw, cw)
		out = append(out, rw)
	}
	return out, checks
}

func applyRedactedCrewMeta(rw *remote.Worker, cw crew.Worker) {
	rw.Title = logs.Redact(cw.Title)
	rw.Ticket = cw.Ticket
	rw.Role = cw.Agent
	rw.Face = cw.Face
	rw.Agent = string(cw.Provider)
	rw.Model = logs.Redact(cw.Model)
	rw.Effort = logs.Redact(cw.Effort)
	rw.Driver = logs.Redact(cw.Driver)
	rw.Stage = cw.Stage
	rw.Timebox = cw.Timebox
	rw.Elapsed = cw.Elapsed
	rw.StateSince = cw.StateSince
	rw.Idle = cw.Idle
	rw.ReportLine = logs.Redact(cw.ReportLine)
	rw.Silent = cw.Silent
	rw.FailedChecks = redactStrings(cw.FailedChecks)
	rw.Additions, rw.Deletions = cw.Additions, cw.Deletions
	rw.QueuedTask = cw.QueuedTask
	rw.WaitsFor = cw.WaitsFor
	rw.Ended = cw.Ended
}

// finishPhoneWorkers completes screen confirmation and managed chat snapshots
// for Tab.Workers off d.mu.
func finishPhoneWorkers(tabs []remote.Tab, checks []workerCheck) {
	for _, chk := range checks {
		w := &tabs[chk.tabIdx].Workers[chk.workerIdx]
		if chk.chat != nil {
			chk.chat.run(func() {
				w.Requests = remote.Requests(chk.chat.snap, logs.Redact)
				w.Queue = phoneRows(chk.chat.snap.QueuedInputs)
				w.Queued = len(chk.chat.snap.QueuedInputs)
			})
			continue
		}
		if chk.pane == nil {
			continue
		}
		g := chk.pane.Snapshot()
		if w.Answer && !agent.AnswersYes(chk.prov, g) {
			w.Answer = false
		}
		if w.Answer {
			a := model.Activity{Provider: chk.prov, State: model.AgentState(w.ActivityState)}
			if err := confirmApproval(a, chk.asked, g); err != nil {
				w.AllowBlocked = "Allow is unavailable because pitwall cannot confirm this permission prompt. Deny or open it on the desktop."
			}
		}
		if q := agent.ReadQuestion(chk.prov, g); q != nil {
			q.Prompt = logs.Redact(q.Prompt)
			for j := range q.Options {
				q.Options[j].Label = logs.Redact(q.Options[j].Label)
			}
			w.Question = q
			w.ActivityState = string(model.StateAwaitingInput)
			w.Detail = q.Prompt
			w.Answer = false
		}
	}
}

func redactStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = logs.Redact(s)
	}
	return out
}

func formHasFields(f *form.Form) bool {
	return slices.ContainsFunc(f.Items, func(it form.Item) bool {
		return it.Kind == form.Input || it.Kind == form.Choice
	})
}

// phoneFormAnswer answers a button-only waiting pitwall form through proto.FormAnswer.
func (d *Daemon) phoneFormAnswer(id, button string, cancel bool) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.st.Forms, func(f model.Form) bool { return f.ID == id })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("no form %s is open", id)
	}
	spec := d.st.Forms[i].Spec
	d.mu.Unlock()

	pf, err := form.Parse([]byte(spec))
	if err != nil {
		return fmt.Errorf("form %s is invalid", id)
	}
	if formHasFields(pf) {
		return errors.New("that form has fields; answer it on the desktop")
	}
	msg := proto.FormAnswer{ID: id, Cancel: cancel}
	if !cancel {
		if !slices.ContainsFunc(pf.Buttons(), func(b form.Item) bool { return b.ID == button }) {
			return fmt.Errorf("form %s offers no button %s", id, button)
		}
		b, _ := json.Marshal(map[string]string{"button": button})
		msg.Answers = string(b)
	}
	return d.answerForm(context.Background(), msg)
}

// phoneWorkerPeek returns a worker's redacted latest output lines on demand,
// using the same chat-first extraction as desktop Crew (never an agent's input
// box or footer chrome).
func (d *Daemon) phoneWorkerPeek(tabID, paneID string) ([]remote.PeekLine, error) {
	d.mu.Lock()
	var chatID string
	var prov model.Provider
	if tabID != "" {
		wi := slices.IndexFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.ID == tabID })
		if wi < 0 || d.st.Workspaces[wi].Detached || d.st.Workspaces[wi].Monitor {
			d.mu.Unlock()
			return nil, errors.New("that tab is no longer open")
		}
		w := d.st.Workspaces[wi]
		if w.Chat != "" {
			chatID = w.Chat
		} else if paneID == "" {
			if aps := d.st.AgentPanes(w); len(aps) > 0 {
				paneID = aps[0].Pane.ID
			} else {
				for _, p := range d.st.Panes {
					if p.WorkspaceID == w.ID {
						paneID = p.ID
						break
					}
				}
			}
		}
	} else if paneID != "" {
		if d.chats[paneID] != nil {
			chatID = paneID
		} else {
			pi := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == paneID })
			if pi < 0 {
				d.mu.Unlock()
				return nil, fmt.Errorf("no running pane %s", paneID)
			}
			wsID := d.st.Panes[pi].WorkspaceID
			if wi := slices.IndexFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.ID == wsID }); wi < 0 || d.st.Workspaces[wi].Detached || d.st.Workspaces[wi].Monitor {
				d.mu.Unlock()
				return nil, errors.New("that tab is no longer open")
			}
		}
	}
	c := d.chats[chatID]
	p := d.panes[paneID]
	if paneID != "" {
		prov = d.paneProvider(paneID)
	}
	d.mu.Unlock()

	const maxLines = 6
	if c != nil {
		var lines []crew.ScreenLine
		c.run(func() {
			c.open()
			lines = crew.ChatPeekLines(c.snap, maxLines)
		})
		return remote.PeekLinesFromCrew(lines), nil
	}
	if paneID == "" {
		return nil, nil
	}
	if pc, l, ok := d.paneChatOf(paneID); ok {
		d.mu.Lock()
		streamed := d.paneStreaming(paneID)
		d.mu.Unlock()
		pc.mu.Lock()
		if !streamed || pc.off == 0 {
			_ = pc.catchUp(l)
		}
		textLines, toolLine, thoughtLine, statusLine := crew.ExtractChatPeek(pc.snap)
		pc.mu.Unlock()
		if len(textLines) > 0 {
			if toolLine == "" {
				toolLine = statusLine
			}
			return remote.PeekLinesFromCrew(crew.FinishPeek(textLines, toolLine, maxLines)), nil
		}
		if p != nil {
			return remote.PeekLinesFromCrew(crew.LiveScreenPeek(prov, p.Snapshot(), toolLine, thoughtLine, statusLine, maxLines)), nil
		}
		if thoughtLine != "" {
			for _, ln := range crew.SplitNonBlankLines(thoughtLine) {
				textLines = append(textLines, crew.ScreenLine{Text: ln, Tone: crew.ToneMuted})
			}
		}
		if toolLine == "" {
			toolLine = statusLine
		}
		return remote.PeekLinesFromCrew(crew.FinishPeek(textLines, toolLine, maxLines)), nil
	}
	if p == nil {
		return nil, nil
	}
	if model.IsAgent(prov) && prov != model.ProviderTerminal {
		return remote.PeekLinesFromCrew(crew.LiveScreenPeek(prov, p.Snapshot(), "", "", "", maxLines)), nil
	}
	return remote.PeekLinesFromCrew(crew.LastScreenLines(p.Snapshot(), maxLines)), nil
}

// phoneChatFeed returns the open chat's subagent feed for Crew, redacted.
func (d *Daemon) phoneChatFeed(id string) (*remote.Feed, bool) {
	d.mu.Lock()
	c := d.chats[id]
	d.mu.Unlock()
	if c != nil {
		var f flow.Feed
		ok := c.run(func() {
			c.open()
			f = flow.Chat(c.snap)
		})
		if !ok {
			return nil, false
		}
		return remote.FeedFromFlow(f), true
	}
	pc, l, ok := d.paneChatOf(id)
	if !ok {
		return nil, false
	}
	d.mu.Lock()
	streamed := d.paneStreaming(id)
	d.mu.Unlock()
	pc.mu.Lock()
	if !streamed || pc.off == 0 {
		if err := pc.catchUp(l); err != nil && pc.off == 0 {
			pc.mu.Unlock()
			return nil, false
		}
	}
	f := flow.Chat(pc.snap)
	pc.mu.Unlock()
	return remote.FeedFromFlow(f), true
}

// phoneSendReport sends text to pane like phoneSend, and waits briefly for the
// delivery worker to report whether the message was typed now or queued.
func (d *Daemon) phoneSendReport(pane, text string) (remote.SendResult, error) {
	d.mu.Lock()
	d.awaySeen(pane)
	c := d.chats[pane]
	prov := d.paneProvider(pane)
	d.mu.Unlock()
	if c != nil {
		if remote.Clean(text) == "" {
			return remote.SendResult{}, errors.New("the message is empty")
		}
		var wasRunning bool
		c.run(func() { wasRunning = c.snap.Running })
		if err := chatRefusal(d.chatRequest(context.Background(), proto.ChatSend{Chat: pane, Text: text})); err != nil {
			return remote.SendResult{}, err
		}
		return remote.SendResult{Delivered: !wasRunning, Queued: wasRunning}, nil
	}
	if !model.IsAgent(prov) || prov == model.ProviderTerminal {
		return remote.SendResult{}, errors.New("that tab runs no agent; type into a shell in its tab")
	}
	if d.paneExited(pane) {
		return remote.SendResult{}, errors.New("the agent in that tab has exited")
	}
	// why: as in the window's chat (paneSend), a usage command shows a card, not the agent's dialog
	if dialogCommand(proto.ChatSend{Text: text}) {
		if pc, l, ok := d.paneChatOf(pane); ok && pc.dialog(l, strings.TrimSpace(text)) {
			return remote.SendResult{Delivered: true}, nil
		}
	}
	notify := make(chan sendOutcome, 1)
	d.mu.Lock()
	d.phoneSeq++
	l := letter{text: text, plain: true, window: true, phone: d.phoneSeq, owner: prov, notify: notify}
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 && model.PaneChat(d.st.Panes[i]) {
		l.row = &session.QueuedInput{ID: newUUID(), Text: text, CreatedAt: session.Stamp(time.Now()), Recipients: []string{}}
	}
	d.mu.Unlock()
	if err := d.userDeliver(pane, l); err != nil {
		return remote.SendResult{}, err
	}
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
	select {
	case out := <-notify:
		if out.err != nil {
			return remote.SendResult{}, out.err
		}
		return remote.SendResult{ID: l.phone, Delivered: out.delivered, Queued: out.queued, Reason: out.reason}, nil
	case <-timer.C:
		beingTyped := false
		d.mu.Lock()
		q := d.mail.queue[pane]
		for i := range q {
			if q[i].notify == notify {
				q[i].notify = nil
			}
		}
		if d.mail.typing[pane] == notify {
			beingTyped = true
		}
		d.mu.Unlock()
		select {
		case out := <-notify:
			if out.err != nil {
				return remote.SendResult{}, out.err
			}
			return remote.SendResult{ID: l.phone, Delivered: out.delivered, Queued: out.queued, Reason: out.reason}, nil
		default:
		}
		if beingTyped {
			return remote.SendResult{ID: l.phone, Delivered: true}, nil
		}
		return remote.SendResult{ID: l.phone, Queued: true, Reason: d.holdReason(pane)}, nil
	}
}
