package web

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// ChatStopControls is implemented by a Chats that supports forceStop,
// empty-prompt resume, and stopping a running background task (PG-6).
type ChatStopControls interface {
	ForceStop(ctx context.Context, id string) error
	Resume(ctx context.Context, id string) (turnID, message string, err error)
	StopBackgroundTask(ctx context.Context, id, taskID string) error
}

var stopControlCommands = []string{"forceStop", "resume", "stopBackgroundTask"}

func (s *Server) extraChatCapabilities() []string {
	var out []string
	if _, ok := s.Chats.(ChatStopControls); ok {
		out = append(out, stopControlCommands...)
	}
	return out
}

func (s *Server) extraChatCommand(c *conn, typ, id string, msg []byte) bool {
	sc, isSC := s.Chats.(ChatStopControls)
	if !isSC || !slices.Contains(stopControlCommands, typ) {
		return false
	}
	var m struct {
		SessionID string `json:"sessionId"`
		TaskID    string `json:"taskId"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
		return true
	}
	if m.SessionID == "" {
		c.reply(result(id, "invalid", typ+" needs a sessionId"))
		return true
	}
	ctx := context.Background()
	switch typ {
	case "forceStop":
		if err := sc.ForceStop(ctx, m.SessionID); err != nil {
			c.reply(result(id, code(err), err.Error()))
			return true
		}
		c.reply(ok(id, "", nil))
	case "resume":
		turn, note, err := sc.Resume(ctx, m.SessionID)
		if err != nil {
			c.reply(result(id, code(err), err.Error()))
			return true
		}
		var data map[string]any
		if turn != "" {
			data = map[string]any{"turnId": turn}
		}
		c.reply(ok(id, note, data))
	case "stopBackgroundTask":
		if err := sc.StopBackgroundTask(ctx, m.SessionID, m.TaskID); err != nil {
			c.reply(result(id, code(err), err.Error()))
			return true
		}
		c.reply(ok(id, "", nil))
	}
	return true
}
