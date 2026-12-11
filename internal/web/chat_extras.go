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

// ModelInfo describes one model available for a provider (PG-7).
type ModelInfo struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Efforts       []string          `json:"efforts,omitempty"`
	DefaultEffort string            `json:"defaultEffort,omitempty"`
	Capabilities  ModelCapabilities `json:"capabilities,omitempty"`
}

// ModelCapabilities reports optional features supported by a model.
type ModelCapabilities struct {
	FastMode      bool `json:"fastMode,omitempty"`
	Thinking      bool `json:"thinking,omitempty"`
	ContextWindow int  `json:"contextWindow,omitempty"`
	Custom        bool `json:"custom,omitempty"`
}

// ModelCatalog is implemented by a Chats that serves live provider model
// catalogs over listModels (PG-7).
type ModelCatalog interface {
	ListModels(ctx context.Context, provider, sessionID string) (map[string][]ModelInfo, error)
}

// ChatSuggester is implemented by a Chats that predicts the next user
// prompt via ChatSuggest (PG-12).
type ChatSuggester interface {
	Suggest(ctx context.Context, sessionID, turnID string) (text, code, errMsg string)
}

var stopControlCommands = []string{"forceStop", "resume", "stopBackgroundTask"}

func (s *Server) extraChatCapabilities() []string {
	var out []string
	if _, ok := s.Chats.(ChatStopControls); ok {
		out = append(out, stopControlCommands...)
	}
	if _, ok := s.Chats.(ModelCatalog); ok {
		out = append(out, "listModels")
	}
	if _, ok := s.Chats.(ChatSuggester); ok {
		out = append(out, "suggest")
	}
	return out
}

func (s *Server) extraChatCommand(c *conn, typ, id string, msg []byte) bool {
	if typ == "suggest" {
		sg, isSG := s.Chats.(ChatSuggester)
		if !isSG {
			return false
		}
		var m struct {
			SessionID string `json:"sessionId"`
			TurnID    string `json:"turnId"`
		}
		if err := json.Unmarshal(msg, &m); err != nil {
			c.reply(result(id, "invalid", fmt.Sprintf("suggest: %v", err)))
			return true
		}
		if m.SessionID == "" || m.TurnID == "" {
			c.reply(result(id, "invalid", "suggest needs a sessionId and a turnId"))
			return true
		}
		go func() {
			text, errCode, errMsg := sg.Suggest(context.Background(), m.SessionID, m.TurnID)
			if errCode != "" || errMsg != "" {
				if errCode == "" {
					errCode = "provider"
				}
				c.reply(result(id, errCode, errMsg))
				return
			}
			c.reply(ok(id, "", map[string]any{"text": text, "turnId": m.TurnID}))
		}()
		return true
	}
	if typ == "listModels" {
		mc, isMC := s.Chats.(ModelCatalog)
		if !isMC {
			return false
		}
		var m struct {
			Provider  string `json:"provider"`
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(msg, &m); err != nil {
			c.reply(result(id, "invalid", fmt.Sprintf("listModels: %v", err)))
			return true
		}
		provs, err := mc.ListModels(context.Background(), m.Provider, m.SessionID)
		if err != nil {
			c.reply(result(id, code(err), err.Error()))
			return true
		}
		c.reply(ok(id, "", map[string]any{"providers": provs}))
		return true
	}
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
