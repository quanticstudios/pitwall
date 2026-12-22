package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/vt"
	"github.com/quanticstudios/pitwall/internal/web"
)

// One agent talks to another through pitwall prompt, send and read: the
// daemon types a prompt into an agent waiting at its prompt, queues a
// message until the agent waits there, and keeps each pane's last reply
// for read.

// maxReply is how many runes of a turn's last message the daemon keeps. It
// is far past what agents write, so a report is read whole.
const maxReply = 200_000

// keepReply keeps msg, the full last message of a turn pane's agent
// finished, for Read: redacted, then cut to maxReply runes. Callers hold
// d.mu.
func (d *Daemon) keepReply(pane, msg string) {
	msg = logs.Redact(msg)
	if r := []rune(msg); len(r) > maxReply {
		msg = fmt.Sprintf("%s\n[pitwall cut the last %d of %d characters]", string(r[:maxReply]), len(r)-maxReply, len(r))
	}
	if d.replies == nil {
		d.replies = map[string]string{}
	}
	d.replies[pane] = msg
	if d.turnCount == nil {
		d.turnCount = map[string]uint64{}
	}
	d.turnCount[pane]++
}

// prompt types m.Text into an agent at its prompt and presses Enter. It
// refuses a pane whose agent cannot tell pitwall when the turn ends, one
// running a turn or waiting on the user, one whose screen shows a form,
// which the Enter would answer, and one with the user's draft in its box.
func (d *Daemon) prompt(m proto.Prompt) error {
	if remote.Clean(m.Text) == "" {
		return errors.New("the prompt is empty")
	}
	d.mu.Lock()
	fm := d.newFleetMessage(d.fleetActor(m.From), m.Pane, model.FleetPrompt, m.Text)
	queued, err := d.queueParked(m.Pane, letter{text: m.Text, plain: true, fleet: fm})
	if queued && err == nil {
		d.fleetJournal.add(fm, model.FleetQueued)
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	if queued {
		return nil
	}
	p, _, err := d.ready(m.Pane)
	if err != nil {
		return err
	}
	// why: the reply kept is the last turn's, and this turn's may come
	// before typeLine returns.
	d.mu.Lock()
	delete(d.replies, m.Pane)
	d.mail.typed[m.Pane] = time.Now() // a queued message waits for this turn
	d.fleetJournal.add(fm, model.FleetQueued)
	resumeSpec, hasResumeSkills := d.takeResumeSkillsLocked(m.Pane)
	d.mu.Unlock()
	promptText := m.Text
	if hasResumeSkills {
		promptText = prependResumeSkills(d.buildResumeSkillsPrompt(resumeSpec), promptText)
	}
	err = d.typeLine(m.Pane, p, promptText, "the prompt is empty")
	d.mu.Lock()
	state := model.FleetDelivered
	if err != nil {
		state = model.FleetDropped
		if hasResumeSkills {
			d.restoreResumeSkillsLocked(m.Pane)
		}
	}
	d.fleetJournal.add(fm, state)
	d.mu.Unlock()
	return err
}

// ready returns pane's handle when its agent sits at its prompt, waiting
// for a new one. Otherwise err says why, and busy reports a reason that
// the end of a turn or the user clears: a turn running, a question
// waiting, a form on screen, the user's draft in the input box.
func (d *Daemon) ready(pane string) (p Pane, busy bool, err error) {
	return d.readyCheck(pane, true)
}

func (d *Daemon) readyCheck(pane string, settleStill bool) (p Pane, busy bool, err error) {
	d.mu.Lock()
	p = d.panes[pane]
	i := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == pane })
	if p == nil || i < 0 || d.inputs[pane] == nil {
		d.mu.Unlock()
		return nil, false, fmt.Errorf("no running pane %s", pane)
	}
	sp := d.st.Panes[i]
	// why: Codex sends its first hook with its first prompt, so an agent
	// pitwall has hooks for, seen running and not missing them, counts.
	hooked := !d.live.hookAt[pane].IsZero() || agent.HooksFor(sp.Provider) && !sp.HooksMissing
	var a model.Activity
	if ai := d.activityIndex(pane); ai >= 0 {
		a = d.st.Activities[ai]
	}
	drafting := d.mail.drafting[pane]
	d.mu.Unlock()
	switch {
	case sp.Provider == "" || sp.Provider == model.ProviderTerminal:
		return nil, false, errors.New("the pane runs no agent pitwall knows")
	case !hooked:
		return nil, false, fmt.Errorf("%s reports nothing through hooks, so pitwall cannot tell when its turn ends (pitwall hooks install)", sp.Provider)
	case a.State == model.StatePendingApproval || a.State == model.StateAwaitingInput || a.State == model.StatePlanReady:
		return nil, true, fmt.Errorf("%s waits on the user: %s", sp.Provider, a.Detail)
	// why: a turn that ended with a background shell or subagent running reads Working, Background, with the agent at its prompt; an orchestrator waiting on its workers sits there for hours.
	case a.State != "" && a.State != model.StateCompleted && a.State != model.StateError && !(a.State == model.StateWorking && a.Background):
		return nil, true, fmt.Errorf("%s is working on a turn", sp.Provider)
	}
	bgClaude := sp.Provider == model.ProviderClaude && a.State == model.StateWorking && a.Background
	g := p.Snapshot()
	switch {
	case agent.ReadScreenOf(sp.Provider, g) == agent.ScreenForm || agent.FormUp(sp.Provider, g, ""):
		return nil, true, fmt.Errorf("%s shows a prompt to answer", sp.Provider)
	// why: no capture proves Claude's background-task footer never matches generic ScreenBusy; check above-box spinner and stillness instead so an idle orchestrator is not blocked while a self-started turn still is.
	case bgClaude:
		if agent.ClaudeSpinner(g) {
			return nil, true, fmt.Errorf("%s is working on a turn", sp.Provider)
		}
	case agent.ReadScreenOf(sp.Provider, g) == agent.ScreenBusy:
		return nil, true, fmt.Errorf("%s is working on a turn", sp.Provider)
	}
	if drafting && agent.Draft(sp.Provider, g) {
		return nil, true, errDraft
	}
	// why: a Claude self-started text-only turn (when a background task finishes) fires no hook before Stop and may hide its spinner while streaming; require the rows above the input box to stay still for bgStill.
	if bgClaude && settleStill {
		if w := bgStill.get(); w > 0 {
			before := agent.ClaudeAboveBox(g)
			time.Sleep(w)
			g2 := p.Snapshot()
			switch {
			case agent.ReadScreenOf(sp.Provider, g2) == agent.ScreenForm || agent.FormUp(sp.Provider, g2, ""):
				return nil, true, fmt.Errorf("%s shows a prompt to answer", sp.Provider)
			case agent.ClaudeSpinner(g2) || !slices.Equal(before, agent.ClaudeAboveBox(g2)):
				return nil, true, fmt.Errorf("%s is working on a turn", sp.Provider)
			case drafting && agent.Draft(sp.Provider, g2):
				return nil, true, errDraft
			}
			d.mu.Lock()
			if d.panes[pane] != p || d.inputs[pane] == nil {
				d.mu.Unlock()
				return nil, false, fmt.Errorf("no running pane %s", pane)
			}
			if ai := d.activityIndex(pane); ai >= 0 {
				a2 := d.st.Activities[ai]
				if a2.State == model.StatePendingApproval || a2.State == model.StateAwaitingInput || a2.State == model.StatePlanReady {
					d.mu.Unlock()
					return nil, true, fmt.Errorf("%s waits on the user: %s", sp.Provider, a2.Detail)
				}
				if a2.State != "" && a2.State != model.StateCompleted && a2.State != model.StateError && !(a2.State == model.StateWorking && a2.Background) {
					d.mu.Unlock()
					return nil, true, fmt.Errorf("%s is working on a turn", sp.Provider)
				}
			}
			d.mu.Unlock()
		}
	}
	return p, false, nil
}

// errDraft is ready's reason while the user's draft sits in the input box.
var errDraft = errors.New("the user has a draft in the agent's input box")

// Message timings and the loop guard; tests shorten them.
var (
	// sendSettle is how long after a hook a message waits, so that after a
	// Stop the agent's TUI has redrawn its input box.
	sendSettle = newTiming(500 * time.Millisecond)
	// sendQuiet is how long a key of the user's holds messages to its pane.
	sendQuiet = newTiming(3 * time.Second)
	// sendLook is how often a draft that holds messages is read again.
	// why: nothing reports a box going empty, and only such a pane is looked at.
	sendLook = newTiming(time.Second)
	// bgStill is how long rows above Claude's input box must stay still while
	// Working+Background so a send never lands in a self-started streaming turn.
	bgStill = newTiming(500 * time.Millisecond)
	// sendStart is how long the next message waits for the turn the last
	// one started to report; past it, the agent dropped that one.
	sendStart = 30 * time.Second
	// sendLimit is how many messages agents may send one pane between two
	// keys of the user's in it.
	// why: two agents answering each other would talk forever on the user's quota.
	sendLimit = 20
)

// mail is what pitwall send and pane chats queue per pane: persisted in
// Options.Queues across daemon restarts and handoffs; closing a pane drops
// its queue and notifies waiting senders. Guarded by d.mu.
type mail struct {
	queue map[string][]letter    // pane: messages to type, first first
	typed map[string]time.Time   // pane: when a message or prompt was last typed
	keyAt map[string]time.Time   // pane: the user's last key
	sent  map[string]int         // pane: agents' messages since the user's last key
	wake  map[string]*time.Timer // pane: the next deliver
	// drafting marks a pane the user typed in since a prompt of theirs went
	// in, and returnAt when their last key there was Return, which is how a
	// prompt hook is told from another turn's. Box text counts as a draft only
	// while drafting, so a box pitwall misreads never holds messages in a pane
	// nobody typed in.
	// ponytail: in a typed-in pane a misread holds them until the user's next
	// prompt; shipping the box patterns in screen_patterns.json would fix a
	// misread without a release, once old binaries accept the new field.
	drafting map[string]bool
	returnAt map[string]time.Time
	held     map[string]bool // pane: a draft holds its messages
	chat     map[string]*chatQueue
	// delivered is the highest proto.Deliver.Seq typed into a pane.
	delivered map[string]uint64
	// daemonPrompt keeps hooks for daemon-typed text from counting as user submissions.
	daemonPrompt map[string]bool
	// resumedReady marks a pane resumed after restart or unpark whose agent
	// has reached its input box once, so send no longer holds for restartWait.
	resumedReady map[string]bool
	// resumeSkills marks a resumed pane whose CLI drops loaded skills across
	// resume, so the skills are pasted once with the restart nudge or next send.
	resumeSkills map[string]bool
	// typing is the notify channel of the letter deliver is currently pasting.
	typing map[string]chan sendOutcome
	// admit is, per pane, the release of the checkout lease the last
	// prompt typed there holds until its agent works (holdCheckout).
	admit map[string]func()
}

func newMail() mail {
	return mail{queue: map[string][]letter{}, typed: map[string]time.Time{}, keyAt: map[string]time.Time{}, sent: map[string]int{}, wake: map[string]*time.Timer{}, drafting: map[string]bool{}, returnAt: map[string]time.Time{}, held: map[string]bool{}, chat: map[string]*chatQueue{}, delivered: map[string]uint64{}, daemonPrompt: map[string]bool{}, resumedReady: map[string]bool{}, resumeSkills: map[string]bool{}, typing: map[string]chan sendOutcome{}}
}

type sendOutcome struct {
	delivered bool
	queued    bool
	reason    string
	err       error
}

func notifyLetter(ch chan sendOutcome, out sendOutcome) {
	if ch == nil {
		return
	}
	select {
	case ch <- out:
	default:
	}
}

// letter is a queued message; from is the sending pane, "" for a script.
// A plain letter is pitwall's own and is typed without a header.
type letter struct {
	from, text string
	fleet      model.FleetMessage
	plain      bool
	notice     string   // success notice prefix, completed with the agent name
	images     []string // paths typed before the text
	quoted     []string // attachments' texts, pasted after it
	window     bool     // from the window, which judged the agent ready itself
	seq        uint64   // the window's proto.Deliver.Seq
	// phone is a phone message's id, 0 for any other; owner is the agent
	// it was for.
	phone uint64
	owner model.Provider
	chat  string               // a pane chat's queued message's id (chatQueue)
	steer bool                 // steers a running turn once no form holds it
	row   *session.QueuedInput // pane chat row to restore if an immediate send cannot land
	// notify receives the delivery outcome for sendReport / send --wait.
	notify       chan sendOutcome
	waitDelivery bool
	restored     bool   // loaded from disk after restart: needs a hook or InputReady
	was          string // who it was sent to, "the previous engineer", once moveMail gave it to that agent's successor
	miss         int    // consecutive non-busy ready() failures in deliver
	retries      int    // retries on transient errInputFull before pasting
}

// send queues m for its pane's agent, which gets it when it next sits at
// its prompt. It refuses a pane whose agent cannot take a prompt even
// after its turn, and agents past sendLimit.
func (d *Daemon) send(m proto.Send) error {
	return d.sendMessage(m, "", false)
}

// sendMessage optionally limits a pane to one queued message and gives it
// a notice only after delivery.
func (d *Daemon) sendMessage(m proto.Send, notice string, one bool) error {
	return d.sendMessageLimit(m, notice, one, 0)
}

// sendMessageLimit also bounds queued JSON sends, including scripts that
// are exempt from the agent loop guard. Zero keeps the CLI's behavior.
func (d *Daemon) sendMessageLimit(m proto.Send, notice string, one bool, queueLimit int) error {
	_, err := d.enqueueSend(m, notice, one, queueLimit, nil, false)
	return err
}

func (d *Daemon) enqueueSend(m proto.Send, notice string, one bool, queueLimit int, notify chan sendOutcome, waitDelivery bool) (immediateReason string, err error) {
	return d.enqueueFleetSend(m, notice, one, queueLimit, notify, waitDelivery, "", model.FleetSend, "")
}

func (d *Daemon) enqueueFleetSend(m proto.Send, notice string, one bool, queueLimit int, notify chan sendOutcome, waitDelivery bool, sender model.FleetActorKind, kind model.FleetMessageKind, broadcast string) (immediateReason string, err error) {
	switch {
	case m.From == m.Pane:
		return "", errors.New("that is the sending pane: send to another agent's pane")
	case remote.Clean(m.Text) == "":
		return "", errors.New("the message is empty")
	}
	if err := d.canQueue(m.Pane); err != nil {
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.panes[m.Pane] == nil && !d.isRestoring(m.Pane) {
		return "", fmt.Errorf("no running pane %s", m.Pane)
	}
	if queueLimit > 0 && len(d.mail.queue[m.Pane]) >= queueLimit {
		return "", fmt.Errorf("%w: %d messages already wait for that pane", errSendFull, queueLimit)
	}
	if one && len(d.mail.queue[m.Pane]) > 0 {
		return "", errors.New("a message already waits for the agent")
	}
	if m.From != "" && d.mail.sent[m.Pane] >= sendLimit {
		return "", fmt.Errorf("agents sent that pane %d messages since the user last typed in it: stop, and ask the user before sending more", sendLimit)
	}
	wasParked, uerr := d.unparkErr(m.Pane)
	if uerr != nil && notify != nil {
		return "", uerr
	}
	if m.From != "" {
		d.mail.sent[m.Pane]++
	}
	prov := d.paneProvider(m.Pane)
	waking := d.waitsToWake(m.Pane)
	restoring := d.isRestoring(m.Pane)
	ahead := len(d.mail.queue[m.Pane])
	l := letter{from: m.From, text: m.Text, notice: notice, notify: notify, waitDelivery: waitDelivery}
	from := model.FleetActor{Kind: sender}
	if sender == "" {
		from = d.fleetActor(m.From)
	}
	l.fleet = d.newFleetMessage(from, m.Pane, kind, m.Text)
	l.fleet.Broadcast = broadcast
	if !waitDelivery {
		switch {
		case wasParked:
			immediateReason = fmt.Sprintf("%s was parked and is resuming", prov)
		case waking:
			immediateReason = fmt.Sprintf("%s is resuming", prov)
		case restoring:
			immediateReason = fmt.Sprintf("%s is starting after a restart", prov)
		case ahead > 0:
			immediateReason = d.queuedAheadReasonLocked(m.Pane, ahead)
		}
		if immediateReason != "" {
			l.notify = nil
		}
	}
	d.mail.queue[m.Pane] = append(d.mail.queue[m.Pane], l)
	d.fleetJournal.add(l.fleet, model.FleetQueued)
	d.queuesChanged()
	d.changed()
	if !waking && !restoring {
		d.wake(m.Pane, 0)
	}
	return immediateReason, nil
}

// sendReport queues m and reports whether it was typed right away or queued
// (with why). With m.Wait it blocks until typed, failed, or m.Timeout passes.
func (d *Daemon) sendReport(ctx context.Context, m proto.Send) (proto.SendResult, error) {
	return d.sendReportAck(ctx, m, nil)
}

// startSend enqueues m synchronously so consecutive sends on one connection
// preserve arrival order. When m is already known to stay queued (non-Wait),
// imm holds the immediate SendResult and the caller needs no wait.
func (d *Daemon) startSend(m proto.Send) (notify chan sendOutcome, imm *proto.SendResult, err error) {
	notify = make(chan sendOutcome, 1)
	reason, err := d.enqueueSend(m, "", false, 0, notify, m.Wait)
	if err != nil {
		return nil, nil, err
	}
	if m.From == "" {
		d.recordPrompt(m.Pane)
	}
	if !m.Wait && reason != "" {
		return nil, &proto.SendResult{Pane: m.Pane, Queued: true, Reason: reason}, nil
	}
	return notify, nil, nil
}

// finishSend waits for a letter started by startSend to be typed, queued,
// timed out, or canceled.
func (d *Daemon) finishSend(ctx context.Context, m proto.Send, notify chan sendOutcome) (proto.SendResult, error) {
	var timeoutC <-chan time.Time
	switch {
	case m.Wait && m.Timeout > 0:
		t := time.NewTimer(m.Timeout)
		defer t.Stop()
		timeoutC = t.C
	case !m.Wait:
		// Never let a busy sendMu on another pane stall a non-wait client past its deadline.
		t := time.NewTimer(3500 * time.Millisecond)
		defer t.Stop()
		timeoutC = t.C
	}
	at := m.Pane // where the message waits now: moveMail can give it to another pane
	detach := func() (beingTyped bool) {
		d.mu.Lock()
		defer d.mu.Unlock()
		for pane, q := range d.mail.queue {
			for i := range q {
				if q[i].notify == notify {
					q[i].notify, at = nil, pane
				}
			}
		}
		for _, ch := range d.mail.typing {
			beingTyped = beingTyped || ch == notify
		}
		return beingTyped
	}
	select {
	case out := <-notify:
		if out.err != nil {
			return proto.SendResult{}, out.err
		}
		return proto.SendResult{Pane: m.Pane, Delivered: out.delivered, Queued: out.queued, Reason: out.reason}, nil
	case <-timeoutC:
		beingTyped := detach()
		select {
		case out := <-notify:
			if out.err != nil {
				return proto.SendResult{}, out.err
			}
			return proto.SendResult{Pane: m.Pane, Delivered: out.delivered, Queued: out.queued, Reason: out.reason}, nil
		default:
		}
		if beingTyped {
			return proto.SendResult{Pane: m.Pane, TimedOut: m.Wait, Reason: "being typed"}, nil
		}
		return proto.SendResult{Pane: m.Pane, Queued: true, TimedOut: m.Wait, Reason: d.holdReason(at)}, nil
	case <-ctx.Done():
		detach()
		select {
		case out := <-notify:
			if out.err != nil {
				return proto.SendResult{}, out.err
			}
			return proto.SendResult{Pane: m.Pane, Delivered: out.delivered, Queued: out.queued, Reason: out.reason}, nil
		default:
		}
		if d.stopping() {
			return proto.SendResult{Pane: m.Pane, Queued: true, Reason: "daemon restarting; message stays queued"}, nil
		}
		return proto.SendResult{}, ctx.Err()
	}
}

// sendReportAck is sendReport that, for a Wait send, calls accepted once the
// message is queued, before it waits: a client that loses the connection after
// that knows the message stays queued.
func (d *Daemon) sendReportAck(ctx context.Context, m proto.Send, accepted func()) (proto.SendResult, error) {
	notify, imm, err := d.startSend(m)
	if err != nil {
		return proto.SendResult{}, err
	}
	if m.Wait && accepted != nil {
		accepted()
	}
	if imm != nil {
		return *imm, nil
	}
	return d.finishSend(ctx, m, notify)
}

func (d *Daemon) stopping() bool {
	d.mu.Lock()
	closing := d.closing || d.handedOff
	served := d.served
	d.mu.Unlock()
	return closing || served != nil && served.Err() != nil
}

func (d *Daemon) queuedAheadReasonLocked(pane string, ahead int) string {
	word := "messages"
	if ahead == 1 {
		word = "message"
	}
	prov := d.paneProvider(pane)
	if prov == "" {
		return fmt.Sprintf("%d earlier %s waiting", ahead, word)
	}
	return fmt.Sprintf("%d earlier %s waiting for %s", ahead, word, prov)
}

// holdReason explains why a queued letter for pane is waiting right now.
func (d *Daemon) holdReason(pane string) string {
	d.mu.Lock()
	prov := d.paneProvider(pane)
	parked := d.isParked(pane)
	_, waking := d.park.waking[pane]
	stalled := d.park.stalled[pane]
	restoring := d.isRestoring(pane)
	_, resumed := d.resumed[pane]
	resumedReady := d.mail.resumedReady[pane]
	now := time.Now()
	quiet := d.mail.keyAt[pane].Add(sendQuiet.get()).After(now)
	lastSignal := d.live.hookAt[pane]
	if end := d.live.endedAt[pane]; end.After(lastSignal) {
		lastSignal = end
	}
	waitingStart := !d.mail.typed[pane].IsZero() && lastSignal.Before(d.mail.typed[pane])
	qlen := len(d.mail.queue[pane])
	handing := d.handingOff(pane)
	d.mu.Unlock()
	switch {
	case handing != "":
		return handing
	case parked:
		return fmt.Sprintf("%s is parked", prov)
	case waking && stalled:
		return fmt.Sprintf("%s is resuming (not yet at its input box)", prov)
	case waking:
		return fmt.Sprintf("%s is resuming", prov)
	case restoring:
		return fmt.Sprintf("%s is starting after a restart", prov)
	case resumed && !resumedReady:
		return fmt.Sprintf("%s is resuming", prov)
	}
	if _, _, err := d.readyCheck(pane, false); err != nil {
		return err.Error()
	}
	switch {
	case quiet:
		return "the user just typed in the pane"
	case waitingStart:
		return "waiting for the previous message's turn to start"
	case qlen > 1:
		return fmt.Sprintf("%d messages waiting for %s", qlen, prov)
	}
	return "waiting for the agent to settle"
}

// isRestoring reports whether pane is waiting in startupRestores. Callers hold d.mu.
func (d *Daemon) isRestoring(pane string) bool {
	return slices.Contains(d.restoring.pending, pane)
}

// isResuming reports whether a pane resumed after a daemon restart is still
// loading before send letters may be typed into it. Restored letters from disk
// also require a hook or agent.InputReady so they never land in a plain shell.
// Callers hold d.mu.
func (d *Daemon) isResuming(pane string, prov model.Provider, g vt.Grid, restored bool) (bool, time.Duration) {
	at, ok := d.resumed[pane]
	if ok && !d.mail.resumedReady[pane] {
		if left := restartWait - time.Since(at); left > 0 {
			return true, left
		}
	}
	if restored {
		if d.live.hookAt[pane].IsZero() && !agent.InputReady(prov, g) {
			return true, sendLook.get()
		}
		if ok {
			if d.mail.resumedReady == nil {
				d.mail.resumedReady = map[string]bool{}
			}
			d.mail.resumedReady[pane] = true
		}
		return false, 0
	}
	if !ok || d.mail.resumedReady[pane] {
		return false, 0
	}
	if !d.live.hookAt[pane].IsZero() || g.Rows == 0 || (prov != model.ProviderClaude && prov != model.ProviderCodex && prov != model.ProviderAntigravity) || agent.InputReady(prov, g) {
		if d.mail.resumedReady == nil {
			d.mail.resumedReady = map[string]bool{}
		}
		d.mail.resumedReady[pane] = true
		return false, 0
	}
	return true, sendLook.get()
}

var errSendFull = errors.New("the send queue is full")

// canQueue is why a message for pane cannot wait for its agent, nil when
// it can: the agent is parked, resuming, starting after a restart, or takes a
// prompt once its turn or the user's draft ends.
func (d *Daemon) canQueue(pane string) error {
	d.mu.Lock()
	parked := d.waitsToWake(pane)
	restoring := d.isRestoring(pane)
	var sp model.Pane
	if restoring {
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 {
			sp = d.st.Panes[i]
		}
	}
	d.mu.Unlock()
	if parked {
		return nil
	}
	if restoring {
		switch {
		case sp.Provider == "" || sp.Provider == model.ProviderTerminal:
			return errors.New("the pane runs no agent pitwall knows")
		case !agent.HooksFor(sp.Provider) || sp.HooksMissing:
			return fmt.Errorf("%s reports nothing through hooks, so pitwall cannot tell when its turn ends (pitwall hooks install)", sp.Provider)
		}
		return nil
	}
	if _, busy, err := d.readyCheck(pane, false); err != nil && !busy {
		return err
	}
	return nil
}

// windowDeliver queues what the window sends pane's agent. It counts as the
// user's act for the loop guard and a resume, but as no key: nothing typed in
// the pane holds it back.
func (d *Daemon) windowDeliver(m proto.Deliver) error {
	return d.userDeliver(m.Pane, letter{text: m.Text, plain: true, images: m.Images, window: true, seq: m.Seq})
}

// userDeliver queues l, the user's own message, as windowDeliver does.
func (d *Daemon) userDeliver(pane string, l letter) error {
	m := proto.Deliver{Pane: pane, Text: l.text, Images: l.images}
	d.mu.Lock()
	dropped := false
	defer func() {
		d.mu.Unlock()
		if dropped {
			d.save()
		}
	}()
	if d.panes[m.Pane] == nil {
		return fmt.Errorf("no running pane %s", m.Pane)
	}
	if remote.Clean(m.Text) == "" && len(m.Images) == 0 {
		return errors.New("the message is empty")
	}
	d.recordPromptLocked(m.Pane)
	delete(d.mail.sent, m.Pane)
	dropped = d.dropResume(m.Pane)
	d.unpark(m.Pane)
	d.mail.queue[m.Pane] = append(d.mail.queue[m.Pane], l)
	d.changed()
	d.wake(m.Pane, 0)
	return nil
}

// readyWindow checks a user letter. Phone messages can steer Claude Code and
// Codex during a turn, but cannot answer a form or approval.
func (d *Daemon) readyWindow(pane string, phone bool) (Pane, error) {
	d.mu.Lock()
	p := d.panes[pane]
	var prov model.Provider
	if i := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == pane }); i >= 0 {
		prov = d.st.Panes[i].Provider
	}
	var a model.Activity
	if ai := d.activityIndex(pane); ai >= 0 {
		a = d.st.Activities[ai]
	}
	drafting := d.mail.drafting[pane]
	d.mu.Unlock()
	steer := phone && paneSteers(prov)
	switch {
	case p == nil:
		return nil, fmt.Errorf("no running pane %s", pane)
	case phone && (a.State == model.StatePendingApproval || a.State == model.StatePlanReady):
		return nil, fmt.Errorf("%s waits on the user", prov)
	// why: a turn that ended with a background shell running reads Working, Background, with the agent at its prompt.
	case a.State != "" && !remote.Replies(a.State) && !(steer && a.State == model.StateWorking) && !a.Background:
		return nil, fmt.Errorf("%s is busy", prov)
	case drafting && agent.Draft(prov, p.Snapshot()):
		return nil, errDraft
	case formHolds(prov, a, p.Snapshot()):
		return nil, fmt.Errorf("%s: %w", prov, errFormUp)
	}
	return p, nil
}

// wake runs deliver for pane after wait, in place of an earlier wake:
// deliver judges every hold anew. Callers hold d.mu.
func (d *Daemon) wake(pane string, wait time.Duration) {
	if t := d.mail.wake[pane]; t != nil {
		t.Stop()
	}
	d.mail.wake[pane] = time.AfterFunc(wait, func() { d.deliver(pane) })
}

// deliver types pane's next message without entering the user's draft or a
// form. Phone messages can steer supported agents during a turn. Other
// messages wait for idle, sendSettle after a hook, sendQuiet after a key,
// and the hook for the last message. Known delays wake deliver then;
// drafts and window or phone letters poll at sendLook.
func (d *Daemon) deliver(pane string) {
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	waiting, again := d.chatReason(pane)
	d.mu.Lock()
	if d.closing || d.frozen {
		d.mu.Unlock()
		return
	}
	if why := d.handingOff(pane); why != "" {
		// why: typed now, a message would go to the agent about to be replaced, or before its successor's own prompt.
		q := d.mail.queue[pane]
		for i := range q {
			if !q[i].waitDelivery && q[i].notify != nil {
				notifyLetter(q[i].notify, sendOutcome{queued: true, reason: why})
				q[i].notify = nil
			}
		}
		if len(q) > 0 {
			d.wake(pane, sendLook.get())
		}
		d.mu.Unlock()
		return
	}
	d.dropOrphanPhone(pane)
	if len(d.mail.queue[pane]) == 0 {
		d.mu.Unlock()
		return
	}
	if d.waitsToWake(pane) || d.isRestoring(pane) {
		if q := d.mail.queue[pane]; !q[0].waitDelivery && q[0].notify != nil {
			why := fmt.Sprintf("%s is resuming", d.paneProvider(pane))
			if d.isRestoring(pane) {
				why = fmt.Sprintf("%s is starting after a restart", d.paneProvider(pane))
			}
			notifyLetter(q[0].notify, sendOutcome{queued: true, reason: why})
			q[0].notify = nil
		}
		d.mu.Unlock()
		return // checkWaking or restorePane wakes the queue once the pane is back
	}
	first := slices.IndexFunc(d.mail.queue[pane], func(l letter) bool { return l.window })
	phone := slices.IndexFunc(d.mail.queue[pane], func(l letter) bool { return l.phone != 0 || l.steer })
	firstPhone := first >= 0 && (d.mail.queue[pane][first].phone != 0 || d.mail.queue[pane][first].steer)
	d.mu.Unlock()
	// i is the letter to type: the first, or a letter from the window, which
	// passes one that cannot go, as that one may wait on the question it answers.
	i, p, err, busy, readyErr := 0, Pane(nil), error(nil), false, error(nil)
	if first == 0 {
		p, err = d.readyWindow(pane, firstPhone)
	} else {
		p, busy, err = d.ready(pane)
		readyErr = err
		if err != nil && first > 0 {
			i = first
			p, err = d.readyWindow(pane, firstPhone)
		}
	}
	if err != nil && phone > first {
		i = phone
		p, err = d.readyWindow(pane, true)
	}
	unecho := false
	d.mu.Lock()
	held := errors.Is(err, errDraft)
	if held != d.mail.held[pane] {
		if held {
			d.mail.held[pane] = true
		} else {
			delete(d.mail.held, pane)
		}
		d.changed()
	}
	if q := d.mail.queue[pane]; len(q) > 1 {
		for k := 1; k < len(q); k++ {
			if k == i && err == nil {
				continue
			}
			if !q[k].waitDelivery && q[k].notify != nil {
				notifyLetter(q[k].notify, sendOutcome{queued: true, reason: d.queuedAheadReasonLocked(pane, k)})
				q[k].notify = nil
			}
		}
	}
	if readyErr != nil && first != 0 && len(d.mail.queue[pane]) > 0 && !d.mail.queue[pane][0].window {
		if busy {
			d.mail.queue[pane][0].miss = 0
			if !d.mail.queue[pane][0].waitDelivery && d.mail.queue[pane][0].notify != nil {
				notifyLetter(d.mail.queue[pane][0].notify, sendOutcome{queued: true, reason: readyErr.Error()})
				d.mail.queue[pane][0].notify = nil
			}
		} else if err != nil && !d.waitsToWake(pane) && !d.isRestoring(pane) {
			gone := d.panes[pane] == nil || d.inputs[pane] == nil
			if pi := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == pane }); pi < 0 || d.st.Panes[pi].Exited {
				gone = true
			}
			if gone || d.mail.queue[pane][0].miss >= 1 {
				d.dropLetterErrLocked(pane, 0, readyErr, "queued.dropped")
				if len(d.mail.queue[pane]) > 0 && !d.closing {
					d.wake(pane, 0)
				}
			} else {
				// One poll of grace lets a foreground process switch settle before failing.
				d.mail.queue[pane][0].miss++
				busy = true
			}
		}
	}
	if errors.Is(err, errFormUp) && i < len(d.mail.queue[pane]) {
		if l := d.mail.queue[pane][i]; l.chat == "" && l.phone == 0 && l.row != nil {
			// A desktop-chat immediate/steer send hit a form before typing:
			// surface it as a held queued row with the menu reason.
			d.dropLetter(pane, i)
			d.chatReturn(pane, *l.row, l, errFormUp)
			unecho = true
		}
	}
	if err != nil && i < len(d.mail.queue[pane]) && !d.mail.queue[pane][i].waitDelivery && d.mail.queue[pane][i].notify != nil {
		notifyLetter(d.mail.queue[pane][i].notify, sendOutcome{queued: true, reason: err.Error()})
		d.mail.queue[pane][i].notify = nil
	}
	// why: a hook wakes a queued message when the turn ends, but a state the screen or a timer changes sends none, and a missed wake must never strand a message.
	if (held || first >= 0 && err != nil || busy) && !d.closing && len(d.mail.queue[pane]) > 0 {
		d.wake(pane, sendLook.get())
	}
	d.mu.Unlock()
	if unecho {
		d.unechoPane(pane)
	}
	if err != nil {
		return
	}
	d.mu.Lock()
	cwd := ""
	if pi := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == pane }); pi >= 0 {
		cwd = d.st.Panes[pi].Cwd
	}
	d.mu.Unlock()
	checkout := ""
	if cwd != "" {
		checkout = checkoutOf(context.Background(), cwd)
	}
	var snap vt.Grid
	d.mu.Lock()
	_, needSnap := d.resumed[pane]
	needSnap = needSnap && !d.mail.resumedReady[pane]
	if !needSnap && i < len(d.mail.queue[pane]) && d.mail.queue[pane][i].restored && d.live.hookAt[pane].IsZero() {
		needSnap = true
	}
	d.mu.Unlock()
	if needSnap {
		snap = p.Snapshot()
	}
	d.mu.Lock()
	q := d.mail.queue[pane]
	if i >= len(q) { // the pane closed
		d.mu.Unlock()
		return
	}
	q[i].miss = 0
	l := q[i]
	// why: Claude 2.1.330 drops a Return typed while --resume still loads, though its hooks already came, and the line stays in its box.
	if l.chat == "" && !l.window {
		prov := d.paneProvider(pane)
		if resuming, wait := d.isResuming(pane, prov, snap, l.restored); resuming {
			if !l.waitDelivery && l.notify != nil {
				notifyLetter(l.notify, sendOutcome{queued: true, reason: fmt.Sprintf("%s is resuming", prov)})
				q[i].notify = nil
			}
			d.wake(pane, wait)
			d.mu.Unlock()
			return
		}
	}
	if l.chat != "" && waiting {
		// why: a queued message never answers a question, an approval, a form, or a failed or limited turn.
		if again > 0 && !d.closing {
			d.wake(pane, again)
		}
		d.mu.Unlock()
		return
	}
	now, hook := time.Now(), d.live.hookAt[pane]
	lastSignal := hook
	if end := d.live.endedAt[pane]; end.After(lastSignal) {
		lastSignal = end
	}
	quietWait := d.mail.keyAt[pane].Add(sendQuiet.get()).Sub(now)
	var startWait time.Duration
	wait := quietWait
	if (l.phone != 0 || l.steer) && paneSteers(l.owner) {
		if !d.mail.drafting[pane] {
			wait, quietWait = 0, 0
		}
	} else {
		wait = max(wait, hook.Add(sendSettle.get()).Sub(now))
		// why: Windows can stamp a fast hook with the time of the typing itself.
		if t := d.mail.typed[pane]; !t.IsZero() && lastSignal.Before(t) {
			startWait = t.Add(sendStart).Sub(now)
			wait = max(wait, startWait)
		}
	}
	if wait > 0 {
		if !l.waitDelivery && l.notify != nil && (quietWait > 0 || startWait > 0) {
			why := "the user just typed in the pane"
			if startWait > 0 && startWait >= quietWait {
				why = "waiting for the previous message's turn to start"
			}
			notifyLetter(l.notify, sendOutcome{queued: true, reason: why})
			q[i].notify = nil
		}
		d.wake(pane, wait)
		d.mu.Unlock()
		return
	}
	// why: the agent a phone or steer message was for may have left since the readiness check, or run a tool in the foreground.
	if (l.phone != 0 || l.steer && l.chat == "") && (d.agentGone(pane, l) || d.agentAway(pane)) {
		if !l.waitDelivery && l.notify != nil && !d.agentGone(pane, l) {
			notifyLetter(l.notify, sendOutcome{queued: true, reason: "the agent has another command in the foreground"})
			q[i].notify = nil
		}
		if l.phone != 0 {
			d.dropOrphanPhone(pane)
		} else if l.row != nil && d.agentGone(pane, l) {
			d.dropLetter(pane, i)
			d.chatReturn(pane, *l.row, l, errors.New(waitGone))
			d.mu.Unlock()
			d.unechoPane(pane)
			return
		}
		if len(d.mail.queue[pane]) > 0 {
			d.wake(pane, sendLook.get())
		}
		d.mu.Unlock()
		return
	}
	// A letter starts a turn: a git write in the checkout keeps it queued until the write ends (lease.go).
	if checkout != "" {
		release, ok := leases.turn(checkout, func() { d.mu.Lock(); d.wake(pane, 0); d.mu.Unlock() })
		if !ok {
			if !l.waitDelivery && l.notify != nil {
				notifyLetter(l.notify, sendOutcome{queued: true, reason: "a git command runs in this checkout"})
				q[i].notify = nil
			}
			d.mu.Unlock()
			return
		}
		d.holdCheckout(pane, release)
	}
	n := 1
	if l.chat != "" {
		l, n = d.chatTake(pane, q, i)
	}
	isChat := l.chat != ""
	if len(q) == n {
		delete(d.mail.queue, pane)
	} else {
		d.mail.queue[pane] = slices.Delete(q, i, i+n)
		d.wake(pane, 0) // why: it waits for this turn, or sendStart if the turn never reports
	}
	prevTyped, prevDelivered := d.mail.typed[pane], d.mail.delivered[pane]
	d.mail.typed[pane] = time.Now()
	if l.notify != nil {
		if d.mail.typing == nil {
			d.mail.typing = map[string]chan sendOutcome{}
		}
		d.mail.typing[pane] = l.notify
	}
	delete(d.replies, pane)
	text := l.text
	if !l.plain {
		text = d.header(l.from) + "\n" + text
	}
	if l.was != "" && !l.window { // the user's own words go in as they are
		text = "[pitwall: sent to " + l.was + ", which you replaced before it arrived]\n" + text
	}
	// why: here, with the letter leaving the queue, so no state shows it in neither.
	if l.seq > d.mail.delivered[pane] {
		d.mail.delivered[pane] = l.seq
	}
	resumeSpec, hasResumeSkills := d.takeResumeSkillsLocked(pane)
	d.changed()
	d.mu.Unlock()
	if isChat {
		d.saveQueues() // why: the rows are marked as being typed before they are
	}
	if hasResumeSkills {
		text = prependResumeSkills(d.buildResumeSkillsPrompt(resumeSpec), text)
	}
	err = d.typeLetter(pane, p, l.images, text, l.quoted)
	if err != nil {
		d.unechoPane(pane)
		var qData []byte
		var qGen uint64
		var closingNotify chan sendOutcome
		d.mu.Lock()
		if hasResumeSkills {
			d.restoreResumeSkillsLocked(pane)
		}
		if l.notify != nil && d.mail.typing[pane] == l.notify {
			delete(d.mail.typing, pane)
		}
		d.mail.typed[pane], d.mail.delivered[pane] = prevTyped, prevDelivered
		switch {
		case isChat && errors.Is(err, errFormUp):
			d.chatHoldForm(pane)
			log.Printf("pane %s: a queued message waits for the open menu: %q", pane, err)
		case isChat:
			d.chatSent(pane, err)
			log.Printf("pane %s: a queued message was not sent: %q", pane, err)
		case l.row != nil:
			if l.notify != nil {
				if errors.Is(err, errFormUp) {
					notifyLetter(l.notify, sendOutcome{queued: true, reason: err.Error()})
				} else {
					notifyLetter(l.notify, sendOutcome{err: err})
				}
				l.notify = nil
			}
			d.chatReturn(pane, *l.row, l, err)
			if l.phone != 0 && !errors.Is(err, errFormUp) {
				d.notePhoneDropped(pane, l.phone)
			}
			log.Printf("pane %s: a message returned to the chat queue: %q", pane, err)
		case errors.Is(err, errFormUp):
			if !l.waitDelivery && l.notify != nil {
				notifyLetter(l.notify, sendOutcome{queued: true, reason: errFormUp.Error()})
				l.notify = nil
			}
			if d.closing {
				closingNotify, l.notify = l.notify, nil
				d.mail.queue[pane] = slices.Insert(d.mail.queue[pane], 0, l)
				d.changed()
				if !d.handedOff && d.o.Queues != "" && persistableMail(l) {
					qData, qGen = d.queuesJSON()
				}
			} else if d.panes[pane] != nil {
				d.mail.queue[pane] = slices.Insert(d.mail.queue[pane], 0, l)
				d.wake(pane, sendLook.get())
				d.changed()
			} else {
				d.fleetJournal.add(l.fleet, model.FleetDropped)
				d.tellSender(l, pane, "its agent was closed or replaced")
				notifyLetter(l.notify, sendOutcome{err: err})
				l.notify = nil
			}
			log.Printf("pane %s: a message waits for the open menu: %q", pane, err)
		case errors.Is(err, errNotPasted) && !l.window && len(l.images) == 0 && (d.closing || l.retries < 3 && d.panes[pane] != nil):
			if d.closing {
				closingNotify, l.notify = l.notify, nil
				d.mail.queue[pane] = slices.Insert(d.mail.queue[pane], 0, l)
				d.changed()
				if !d.handedOff && d.o.Queues != "" && persistableMail(l) {
					qData, qGen = d.queuesJSON()
				}
				log.Printf("pane %s: input buffer full before paste while closing; keeping queued: %q", pane, err)
			} else {
				l.retries++
				d.mail.queue[pane] = slices.Insert(d.mail.queue[pane], 0, l)
				d.wake(pane, sendLook.get())
				d.changed()
				log.Printf("pane %s: input buffer full before paste; retrying (%d/3): %q", pane, l.retries, err)
			}
		default:
			d.fleetJournal.add(l.fleet, model.FleetDropped)
			d.tellSender(l, pane, err.Error())
			if l.phone != 0 {
				d.notePhoneDropped(pane, l.phone)
			}
			if l.from != "" && d.mail.sent[pane] > 0 {
				d.mail.sent[pane]--
			}
			notifyLetter(l.notify, sendOutcome{err: err})
			l.notify = nil
			rem := len(d.mail.queue[pane])
			d.emitEventLocked(web.ControlEvent{
				Event:  "queued.failed",
				At:     time.Now().UTC(),
				Pane:   pane,
				From:   l.from,
				Detail: err.Error(),
				Queued: &rem,
			})
			if l.text != restartLine {
				d.st.Notice = "Message not sent: " + err.Error()
				d.changed()
			}
			if persistableMail(l) {
				d.queuesChanged()
			}
			log.Printf("pane %s: message not sent: %q", pane, err)
		}
		d.mu.Unlock()
		if qData != nil {
			d.writeQueues(qData, qGen)
		}
		if closingNotify != nil {
			notifyLetter(closingNotify, sendOutcome{queued: true, reason: "daemon restarting; message stays queued"})
		}
		return
	}
	d.mu.Lock()
	d.fleetJournal.add(l.fleet, model.FleetDelivered)
	if l.notify != nil && d.mail.typing[pane] == l.notify {
		delete(d.mail.typing, pane)
	}
	rem := len(d.mail.queue[pane])
	d.emitEventLocked(web.ControlEvent{
		Event:  "queued.sent",
		At:     time.Now().UTC(),
		Pane:   pane,
		From:   l.from,
		Queued: &rem,
	})
	notifyLetter(l.notify, sendOutcome{delivered: true})
	l.notify = nil
	if isChat {
		d.chatSent(pane, nil)
	} else if persistableMail(l) {
		d.queuesChanged()
	}
	if l.notice != "" {
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 {
			d.st.Notice = l.notice + string(d.st.Panes[i].Provider)
			d.changed()
		}
	}
	d.mu.Unlock()
}

// dropLetterErrLocked removes letter i from pane's queue after a permanent
// failure, notifies its waiter, emits event, updates Notice, and persists.
// Callers hold d.mu.
func (d *Daemon) dropLetterErrLocked(pane string, i int, err error, event string) {
	q := d.mail.queue[pane]
	if i < 0 || i >= len(q) {
		return
	}
	l := q[i]
	d.fleetJournal.add(l.fleet, model.FleetDropped)
	if len(q) == 1 {
		delete(d.mail.queue, pane)
	} else {
		d.mail.queue[pane] = slices.Delete(q, i, i+1)
	}
	if l.phone != 0 {
		d.notePhoneDropped(pane, l.phone)
	}
	if l.from != "" && d.mail.sent[pane] > 0 {
		d.mail.sent[pane]--
	}
	d.tellSender(l, pane, err.Error())
	notifyLetter(l.notify, sendOutcome{err: err})
	rem := len(d.mail.queue[pane])
	d.emitEventLocked(web.ControlEvent{
		Event:  event,
		At:     time.Now().UTC(),
		Pane:   pane,
		From:   l.from,
		Detail: err.Error(),
		Queued: &rem,
	})
	if l.text != restartLine && !d.closing {
		d.st.Notice = "Message not sent: " + err.Error()
	}
	d.changed()
	if persistableMail(l) {
		d.queuesChanged()
	}
	log.Printf("pane %s: dropped queued message: %q", pane, err)
}

// dropQueuedMail notifies waiters, logs, emits queued.dropped and cleans up
// queued letters when pane closes or exits. With keepChat, pane-chat rows stay
// so the chat UI can show them as orphaned. Callers hold d.mu.
func (d *Daemon) dropQueuedMail(pane, why string, keepChat bool) {
	q := d.mail.queue[pane]
	if len(q) == 0 {
		return
	}
	var kept []letter
	var dropped []letter
	for _, l := range q {
		if keepChat && l.chat != "" {
			kept = append(kept, l)
		} else {
			dropped = append(dropped, l)
		}
	}
	if len(dropped) == 0 {
		return
	}
	if keepChat {
		if len(kept) == 0 {
			delete(d.mail.queue, pane)
			if t := d.mail.wake[pane]; t != nil {
				t.Stop()
				delete(d.mail.wake, pane)
			}
		} else {
			d.mail.queue[pane] = kept
		}
	}
	now := time.Now().UTC()
	rem := len(kept)
	userDropped, persistedDropped := 0, 0
	deliverErr := fmt.Errorf("%s before the message was delivered", why)
	for _, l := range dropped {
		if !d.closing {
			d.fleetJournal.add(l.fleet, model.FleetDropped)
		}
		if l.was != "" { // the sender only knows the pane it was moved from
			d.tellSender(l, pane, deliverErr.Error())
		}
		if l.notify != nil {
			notifyLetter(l.notify, sendOutcome{err: deliverErr})
		}
		if l.phone != 0 {
			d.notePhoneDropped(pane, l.phone)
		}
		if persistableMail(l) {
			persistedDropped++
			d.emitEventLocked(web.ControlEvent{
				Event:  "queued.dropped",
				At:     now,
				Pane:   pane,
				From:   l.from,
				Detail: why,
				Queued: &rem,
			})
		}
		if l.text != restartLine && l.chat == "" {
			userDropped++
		}
	}
	if userDropped > 0 {
		log.Printf("pane %s: dropped %d queued message(s): %s", pane, userDropped, why)
		if !d.closing {
			word := "messages"
			if userDropped == 1 {
				word = "message"
			}
			d.st.Notice = fmt.Sprintf("Dropped %d queued %s: %s", userDropped, word, why)
		}
	}
	if persistedDropped > 0 {
		d.queuesChanged()
	}
}

// noteUserKey records the user's input into pane: it holds messages for
// sendQuiet, resets the loop guard and drops a resume after a usage
// limit. Only editing input starts a draft; reports are no keys.
func (d *Daemon) noteUserKey(pane string, b []byte) {
	pressed, draftKey, submitted := userKeys(b)
	if len(b) > 0 && !pressed {
		return
	}
	d.mu.Lock()
	dropped := false
	defer func() {
		d.mu.Unlock()
		if dropped {
			d.save()
		}
	}()
	now := time.Now()
	d.mail.keyAt[pane] = now
	d.awaySeen(pane)
	if len(b) > 0 && pressed {
		if d.live.tuiKeyAt == nil {
			d.live.tuiKeyAt = map[string]time.Time{}
		}
		d.live.tuiKeyAt[pane] = now
	}
	d.dropRepeat(pane)
	if draftKey { // a reply or an answer from the phone leaves no draft
		if !d.mail.drafting[pane] {
			d.mail.drafting[pane] = true
			d.changed()
		}
		delete(d.mail.returnAt, pane)
		if submitted {
			d.mail.returnAt[pane] = time.Now()
			delete(d.mail.daemonPrompt, pane)
		}
	}
	delete(d.mail.sent, pane)
	dropped = d.dropResume(pane)
	if dropped {
		d.changed()
	}
	if len(d.mail.queue[pane]) > 0 {
		d.wake(pane, 0)
	}
}

// notePrompt ends typing after Return with no later edit, even when a hook
// takes longer than sendQuiet. Callers hold d.mu.
func (d *Daemon) notePrompt(pane string, _ time.Time) {
	if _, ok := d.mail.returnAt[pane]; ok {
		delete(d.mail.returnAt, pane)
		delete(d.mail.drafting, pane)
		d.changed()
	}
}

// drafted reports whether screen g of agent prov in pane holds the user's
// draft. Callers hold d.mu.
func (d *Daemon) drafted(pane string, prov model.Provider, g vt.Grid) bool {
	return d.mail.drafting[pane] && agent.Draft(prov, g)
}

// header is the line typed above a message from pane from: who sent it
// and the address to answer, which stays valid while tabs move. Callers
// hold d.mu.
func (d *Daemon) header(from string) string {
	if from == "" {
		return "[pitwall: message from a script]"
	}
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == from })
	if i < 0 {
		// why: pitwall send @<id> from here would not reach a pane of
		// another machine's daemon.
		return "[pitwall: message from an agent on another machine; answer in your reply, which it reads with pitwall read]"
	}
	who := "a pane"
	if pr := d.st.Panes[i].Provider; pr != "" && pr != model.ProviderTerminal {
		who = string(pr)
	}
	if a := d.paneAddr(d.st.Panes[i]); a != "" {
		who += " in " + a
	}
	return fmt.Sprintf(`[pitwall: message from %s; reply with: pitwall send @%s "..."]`, who, from)
}

// paneAddr is p's address as pitwall ls numbers it, as #3.2, or "".
// Callers hold d.mu.
func (d *Daemon) paneAddr(p model.Pane) string {
	for i, w := range d.st.Numbered(d.st.SessionOf(p.WorkspaceID)) {
		if w.ID != p.WorkspaceID {
			continue
		}
		n := 0
		for _, t := range w.Tabs {
			for _, id := range layout.Panes(t.Layout) {
				if slices.ContainsFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == id }) {
					n++
				}
				if id == p.ID {
					return fmt.Sprintf("#%d.%d", i+1, n)
				}
			}
		}
	}
	return ""
}

// read answers m with the reply kept for its pane, or its screen's text.
func (d *Daemon) read(m proto.Read) proto.ReadResult {
	r := proto.ReadResult{Pane: m.Pane}
	d.mu.Lock()
	p := d.panes[m.Pane]
	reply, ok := d.replies[m.Pane]
	if p == nil && !m.Screen {
		for _, replies := range d.workerReplies {
			if r, found := replies[m.Pane]; found {
				reply, ok = r, true
				break
			}
		}
	}
	gone := p == nil && !ok && !m.Screen && d.replyGone(m.Pane)
	d.mu.Unlock()
	switch {
	case gone:
		r.Err = "the reply is gone: pitwall restarted after the agent's last turn, or the tab closed before the agent finished one"
	case p == nil && (!ok || m.Screen):
		r.Err = fmt.Sprintf("no pane %s", m.Pane)
	case m.Screen:
		r.Text = screenText(p.Snapshot())
	case !ok:
		r.Err = "no reply kept: the agent has not finished a turn since the daemon started or since its last prompt"
	default:
		r.Text = reply
	}
	return r
}

// screenText is g's rows as lines, trailing spaces and empty rows at the
// bottom trimmed.
func screenText(g vt.Grid) string {
	var b strings.Builder
	for y := range g.Rows {
		var line strings.Builder
		for x := range g.Cols {
			switch c := g.At(x, y); {
			case c.Width == 0: // the right half of a wide character
			case c.Content == "":
				line.WriteByte(' ')
			default:
				line.WriteString(c.Content)
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// recordPrompt remembers a user submission without saving it across restarts.
func (d *Daemon) recordPrompt(pane string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.recordPromptLocked(pane)
}

func (d *Daemon) recordPromptLocked(pane string) {
	for i := range d.st.Panes {
		if p := &d.st.Panes[i]; p.ID == pane {
			p.LastPromptAt = time.Now()
			d.changed()
			return
		}
	}
}
