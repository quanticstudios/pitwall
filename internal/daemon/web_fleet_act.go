package daemon

// The daemon's side of the fleet commands of the web protocol
// (internal/web/fleet_act.go). A worker's question is the one the phone
// and the window show, and its answer goes through the calls they use, each
// of which checks the pane again before it types.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/web"
)

var _ web.FleetActor = ctlHub{}

// workerAsk is a worker's question and what answers it.
type workerAsk struct {
	web.WorkerQuestion
	at     int64           // its activity's time, as the window's answers carry
	screen *agent.Question // read off the pane, nil for another kind
	opts   []crew.Option   // the window's buttons, nil with screen
}

func (h ctlHub) WorkerQuestion(tab string) (*web.WorkerQuestion, error) {
	ask, err := h.d.workerAsk(tab)
	if ask == nil || err != nil {
		return nil, actFail(err)
	}
	q := &ask.WorkerQuestion
	if h.d.answeredAsk(tab) == q.ID {
		for i := range q.Options {
			q.Options[i].Disabled = true
		}
		q.Text, q.Submit, q.Back, q.Next = false, false, false, false
		q.Note = "An answer was sent, and the worker still shows the question: look in its tab."
	}
	return q, nil
}

func (h ctlHub) AnswerWorker(a web.WorkerAnswer) error { return actFail(h.d.answerWorker(a)) }

// actFail is ctlFail, keeping a chatError's code.
func actFail(err error) error {
	if ce, ok := errors.AsType[chatError](err); ok {
		return web.ControlError(ce.code, err.Error())
	}
	return ctlFail(err)
}

func (h ctlHub) MoveTask(id, before string) error { return ctlFail(h.d.moveTask(id, before)) }

// Act runs req among the jobs a shutdown waits for, as a window's Respawn
// as does.
func (h ctlHub) Act(ctx context.Context, req any) error {
	if m, ok := req.(proto.RespawnAs); ok {
		h.d.mu.Lock()
		_, err := h.d.workerTab(m.Workspace)
		h.d.mu.Unlock()
		if err != nil {
			return actFail(err)
		}
	}
	done := make(chan error, 1)
	h.d.worktreeJobs.Go(func() { done <- h.d.handle(ctx, req) })
	return ctlFail(<-done)
}

// workerTab is tab id, which must be a worker's. Callers hold d.mu.
func (d *Daemon) workerTab(id string) (*model.Workspace, error) {
	w := d.workspace(id)
	if w == nil {
		return nil, chatError{"not-found", "no tab " + id + " on this machine"}
	}
	if w.Parent == "" || w.Detached {
		return nil, chatError{"conflict", "tab " + id + " is not a worker"}
	}
	return w, nil
}

// workerAsk is what the worker in tab id asks now, nil for nothing. A turn
// that ended is no question, though the agent would take a prompt.
func (d *Daemon) workerAsk(id string) (*workerAsk, error) {
	settings := ctlHub{d}.Settings()
	d.mu.Lock()
	w, err := d.workerTab(id)
	if err != nil || w.Chat != "" {
		if err == nil {
			err = chatError{"unsupported", "that worker is a chat: answer it with resolveApproval or resolveInput on " + w.Chat}
		}
		d.mu.Unlock()
		return nil, err
	}
	rows, checks := d.phoneWorkersLocked(&d.st, settings, 0, w.Parent)
	d.mu.Unlock()
	i := slices.IndexFunc(rows, func(r remote.Worker) bool { return r.ID == id })
	if i < 0 {
		return nil, nil
	}
	checks = slices.DeleteFunc(checks, func(c workerCheck) bool { return c.workerIdx != i })
	finishPhoneWorkers([]remote.Tab{{Workers: rows}}, checks)
	rw := rows[i]
	cw := rw.ToCrew()

	ask := &workerAsk{at: rw.At, WorkerQuestion: web.WorkerQuestion{Tab: id, Pane: rw.Pane, Kind: "question", Prompt: crew.QuestionText(&cw), Options: []web.WorkerOption{}}}
	switch state := model.AgentState(rw.ActivityState); {
	case rw.FormID != "":
		ask.Kind = "form"
		if len(rw.FormButtons) == 0 {
			ask.Note = "The form has fields: answer it in its tab."
		}
	case rw.Question != nil:
		q := rw.Question
		ask.screen, ask.Prompt = q, q.Prompt
		ask.Multi, ask.Text, ask.Submit, ask.Back, ask.Next, ask.Index, ask.Total = q.Multi, q.Other, q.Submit, q.CanBack, q.CanNext, q.Index, q.Total
		for _, o := range q.Options {
			ask.Options = append(ask.Options, web.WorkerOption{Label: o.Label, Description: logs.Redact(o.Description), Selected: o.Selected})
		}
	case state == model.StatePendingApproval:
		ask.Kind, ask.Command, ask.Note = "approval", rw.Command, rw.AllowBlocked
		if len(checks) > 0 && ask.Command == "" {
			ask.Command = logs.Redact(checks[0].asked) // whole, where Detail is cut
		}
	case state == model.StateAwaitingInput:
		ask.Text = !rw.Menu
	case state != model.StatePlanReady:
		return nil, nil
	}
	if ask.screen == nil {
		ask.opts = crew.QuestionOptions(&cw, true, true, func(model.Activity) bool { return rw.Answer })
		for _, o := range ask.opts {
			ask.Options = append(ask.Options, web.WorkerOption{Label: o.Label, Disabled: o.Disabled})
		}
		if len(ask.opts) == 0 && !ask.Text && ask.Note == "" {
			ask.Note = "pitwall cannot answer this from here: answer it in its tab."
		}
	}
	// why: the time tells apart two questions that read the same.
	key, err := json.Marshal([]any{ask.WorkerQuestion, ask.at, rw.FormID, rw.Question})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(key)
	ask.ID = hex.EncodeToString(sum[:16])
	return ask, nil
}

// answeredAsk is the id of the question last answered in tab.
func (d *Daemon) answeredAsk(tab string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.workerAnswers.last[tab]
}

// answerWorker answers the question a names, once.
func (d *Daemon) answerWorker(a web.WorkerAnswer) error {
	d.workerAnswers.Lock()
	defer d.workerAnswers.Unlock()
	ask, err := d.workerAsk(a.Tab)
	if err != nil {
		return err
	}
	if ask == nil || ask.ID != a.Question || d.answeredAsk(a.Tab) == a.Question {
		return chatError{"stale", "the worker no longer asks that: the question changed, was answered or is gone; read it again"}
	}
	keys, _ := d.inputMark(ask.Pane)
	err = d.sendWorkerAnswer(ask, a)
	// why: once keys went out, the same ones again could answer the next
	// question of an agent that is slow to draw it, whatever came of these.
	if now, _ := d.inputMark(ask.Pane); err == nil || now != keys {
		d.mu.Lock()
		if d.workerAnswers.last == nil {
			d.workerAnswers.last = map[string]string{}
		}
		d.workerAnswers.last[a.Tab] = a.Question
		d.mu.Unlock()
	}
	// A typed reply shows once the agent's hook reports its turn, which has
	// no time limit; every other answer changes the screen or the form.
	wait := answerWait.get()
	if err != nil || wait == 0 || a.Text != "" {
		return err
	}
	for end := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		if now, err := d.workerAsk(a.Tab); err != nil || now == nil || now.ID != a.Question {
			return nil
		}
		if time.Now().After(end) {
			return chatError{"conflict", "the answer was sent, but the question did not change: look in its tab"}
		}
	}
}

// sendWorkerAnswer sends a to ask as the window or the phone sends that
// answer.
func (d *Daemon) sendWorkerAnswer(ask *workerAsk, a web.WorkerAnswer) error {
	lacks := func(what string) error {
		return chatError{"invalid", "that question takes no " + what}
	}
	switch {
	case a.Action != "":
		takes, option := ask.Submit, -1
		switch a.Action {
		case "back":
			takes, option = ask.Back, -3
		case "next":
			takes, option = ask.Next, -4
		}
		if !takes || ask.screen == nil {
			return lacks(a.Action)
		}
		return d.phoneQuestion(ask.Pane, ask.screen.ID, option, "")
	case a.Option == nil:
		if !ask.Text {
			return lacks("typed answer")
		}
		if ask.screen != nil {
			return d.phoneQuestion(ask.Pane, ask.screen.ID, -2, a.Text)
		}
		return d.remoteReply(ask.Pane, ask.at, a.Text)
	}
	i := *a.Option
	if i < 0 || i >= len(ask.Options) {
		return lacks(fmt.Sprintf("option %d", i))
	}
	if ask.screen != nil {
		return d.phoneQuestion(ask.Pane, ask.screen.ID, i, "")
	}
	switch o := ask.opts[i]; {
	case o.Disabled:
		return errors.New(ask.Note)
	case o.FormID != "":
		return d.phoneFormAnswer(o.FormID, o.FormButtonID, o.FormCancel)
	case o.Approval:
		return d.remoteAnswer(ask.Pane, ask.at, o.Allow)
	case o.Menu:
		return d.pressOffer(ask.Pane, ask.at, o.SendText)
	default:
		return d.remoteReply(ask.Pane, ask.at, o.SendText)
	}
}

// moveTask puts queued task id before task before, of the same session, or
// last for "". Tasks start in the queue's order (queueStarts).
func (d *Daemon) moveTask(id, before string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	at := func(ts []model.Task, id string) int {
		return slices.IndexFunc(ts, func(t model.Task) bool { return t.ID == id })
	}
	i := at(d.st.Tasks, id)
	if i < 0 {
		return fmt.Errorf("no queued task %s", id)
	}
	if id == before {
		return nil
	}
	t := d.st.Tasks[i]
	rest := slices.Delete(slices.Clone(d.st.Tasks), i, i+1)
	j := len(rest)
	if before != "" {
		if j = at(rest, before); j < 0 {
			return fmt.Errorf("no queued task %s", before)
		}
		if rest[j].SessionID != t.SessionID {
			return errors.New("the two tasks wait in different sessions")
		}
	}
	d.st.Tasks = slices.Insert(rest, j, t)
	d.changed()
	return nil
}
