package web

// Acting on the fleet (docs/web-protocol.md, Acting on the fleet): a
// plain-tab worker's question and its answer, the session's queue, and
// Respawn as. Each needs the fleet.act scope (FleetScope in git.go), and
// only the WebSocket serves them. The queue and Respawn as send the daemon
// the messages the window sends.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// FleetActor is a FleetReader that also acts on the fleet. Its errors are
// ControlErrors.
type FleetActor interface {
	FleetReader
	// State is a copy of the daemon's state.
	State() model.State
	// WorkerQuestion is what the worker in tab asks now, nil for nothing.
	WorkerQuestion(tab string) (*WorkerQuestion, error)
	// AnswerWorker answers the question a names, and refuses with stale
	// when the worker no longer asks it.
	AnswerWorker(a WorkerAnswer) error
	// MoveTask puts queued task id before task before, or last for "".
	MoveTask(id, before string) error
	// Act runs req, a message as the window sends it, and returns once
	// it is done.
	Act(ctx context.Context, req any) error
}

// WorkerQuestion is what a worker in a plain tab asks, redacted.
type WorkerQuestion struct {
	// ID names this question as it is now. It changes when anything the
	// user would answer does, and never comes back.
	ID   string `json:"id"`
	Tab  string `json:"tab"`
	Pane string `json:"pane"`
	Kind string `json:"kind"` // "approval", "question" or "form"
	// Prompt is what it asks, and Command what an approval would run.
	Prompt  string         `json:"prompt"`
	Command string         `json:"command,omitempty"`
	Options []WorkerOption `json:"options"`
	Multi   bool           `json:"multi"`  // an option is a checkbox: submit sends them
	Text    bool           `json:"text"`   // takes a typed answer
	Submit  bool           `json:"submit"` // takes these actions
	Back    bool           `json:"back"`
	Next    bool           `json:"next"`
	Index   int            `json:"index,omitempty"` // of Total questions, from 1; 0 when the screen does not say
	Total   int            `json:"total,omitempty"`
	// Note says why some or all of it can only be answered in its tab.
	Note string `json:"note,omitempty"`
}

// WorkerOption is one answer. A disabled one is refused.
type WorkerOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Selected    bool   `json:"selected,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
}

// WorkerAnswer answers question Question of tab Tab with one of Option,
// an index into its options, Text, or Action: submit, back or next.
type WorkerAnswer struct {
	Tab      string
	Question string
	Option   *int
	Text     string
	Action   string
}

var fleetActs = []string{"readWorkerQuestion", "answerWorker", "queueList", "queueStart", "queueMove", "queueDrop", "respawnAs"}

// fleetActTimeout bounds a start, which may make a worktree first.
const fleetActTimeout = 2 * time.Minute

// withFleet is caps with the fleet commands when c may send them.
func (s *Server) withFleet(c *conn, caps []string) []string {
	if _, ok := s.Fleet.(FleetActor); ok && c.fleetAct {
		caps = append(slices.Concat(caps, fleetActs), FleetScope)
	}
	return caps
}

// fleetActCommand runs one of fleetActs; false for any other command.
func (s *Server) fleetActCommand(c *conn, typ, id string, msg []byte) bool {
	f, ok := s.Fleet.(FleetActor)
	if !ok || !slices.Contains(fleetActs, typ) {
		return false
	}
	if !c.fleetAct {
		c.reply(result(id, "refused", typ+" needs the fleet.act scope: connect with the token pitwall web token --grant fleet.act adds to web.json"))
		return true
	}
	var r struct {
		envelope
		Session  string `json:"session"`
		Tab      string `json:"tab"`
		Pane     string `json:"pane"`
		Question string `json:"question"`
		Option   *int   `json:"option"`
		Text     string `json:"text"`
		Action   string `json:"action"`
		Task     string `json:"task"`
		Before   string `json:"before"`
		Preset   string `json:"preset"`
	}
	err := decode(msg, &r)
	if err == nil {
		err = onlyFields(typ, msg)
	}
	if err != nil {
		c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
		return true
	}
	// An id may be written as the tab addresses elsewhere are, with @.
	r.Tab, r.Pane = strings.TrimPrefix(r.Tab, "@"), strings.TrimPrefix(r.Pane, "@")
	need := func(name, v string) {
		if err == nil && v == "" {
			err = ctlErr{"invalid", typ + " needs " + name}
		}
	}
	// why: what reads a screen, types or starts something answers from a
	// goroutine; the rest answers in the order it was sent.
	slow := func(run func(ctx context.Context) (map[string]any, error)) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), fleetActTimeout)
			defer cancel()
			data, err := run(ctx)
			c.reply(answer(id, data, err))
		}()
	}
	var data map[string]any
	switch typ {
	case "readWorkerQuestion":
		if need("tab", r.Tab); err != nil {
			break
		}
		slow(func(context.Context) (map[string]any, error) {
			q, err := f.WorkerQuestion(r.Tab)
			return map[string]any{"workerQuestion": q}, err
		})
		return true
	case "answerWorker":
		need("tab", r.Tab)
		need("question", r.Question)
		given := 0
		for _, has := range []bool{r.Option != nil, r.Text != "", r.Action != ""} {
			if has {
				given++
			}
		}
		if err == nil && given != 1 {
			err = ctlErr{"invalid", "answerWorker takes one of option, text and action"}
		}
		if err == nil && !slices.Contains([]string{"", "submit", "back", "next"}, r.Action) {
			err = ctlErr{"invalid", "action is submit, back or next"}
		}
		if err != nil {
			break
		}
		slow(func(context.Context) (map[string]any, error) {
			return nil, f.AnswerWorker(WorkerAnswer{Tab: r.Tab, Question: r.Question, Option: r.Option, Text: r.Text, Action: r.Action})
		})
		return true
	case "respawnAs":
		need("tab", r.Tab)
		need("pane", r.Pane)
		if need("preset", r.Preset); err != nil {
			break
		}
		slow(func(ctx context.Context) (map[string]any, error) {
			return nil, f.Act(ctx, proto.RespawnAs{Workspace: r.Tab, Pane: r.Pane, Preset: r.Preset})
		})
		return true
	case "queueList":
		st := f.State()
		var sess model.Session
		if sess, err = pickSession(st, r.Session, control.Caller{}); err == nil {
			rows := queueRows(st, sess.ID)
			for _, row := range rows {
				row["title"] = logs.Redact(row["title"].(string))
			}
			data = map[string]any{"session": sessionData(sess), "tasks": rows}
		}
	default: // queueStart, queueMove and queueDrop
		if need("task", r.Task); err != nil {
			break
		}
		st := f.State()
		var t, before model.Task
		if t, err = queuedTask(st, r.Session, r.Task); err != nil {
			break
		}
		switch typ {
		case "queueStart":
			slow(func(ctx context.Context) (map[string]any, error) {
				return nil, f.Act(ctx, proto.DropTask{ID: t.ID, Start: true})
			})
			return true
		case "queueDrop":
			err = f.Act(context.Background(), proto.DropTask{ID: t.ID})
		case "queueMove":
			if r.Before != "" {
				before, err = queuedTask(st, r.Session, r.Before)
			}
			if err == nil {
				err = f.MoveTask(t.ID, before.ID)
			}
		}
	}
	c.reply(answer(id, data, err))
	return true
}
