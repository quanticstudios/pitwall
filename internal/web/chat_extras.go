package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// MaxUploadBytes bounds one HTTP upload on POST /_pitwall/upload (PG-9).
const MaxUploadBytes int64 = 20 << 20

// Both web listeners share the budget for buffering request bodies.
var uploadsInFlight = make(chan struct{}, 4)

// AttachmentUploader is implemented by a Chats that accepts binary uploads
// over POST /_pitwall/upload so large images and PDFs bypass WS frame limits.
type AttachmentUploader interface {
	UploadAttachment(ctx context.Context, sessionID, name, mime string, data []byte) (uploadID, kind, detectedMime string, err error)
}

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
	Description   string            `json:"description,omitempty"`
	CurrentEffort string            `json:"currentEffort,omitempty"`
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

// ChatSlashControls is implemented by a Chats that supports aside (/btw),
// compact (/compact), and structured goal state (PG-10).
type ChatSlashControls interface {
	Aside(ctx context.Context, sessionID, reqID, question string) (answer, code, errMsg string)
	Compact(ctx context.Context, sessionID, instructions string) (turnID, message string, err error)
	SetGoal(ctx context.Context, sessionID, goal string) error
}

// LimitResumeControls is implemented by a Chats that supports per-chat
// usage-limit auto-resume schedule, cancel, and snooze controls (PG-13).
type LimitResumeControls interface {
	LimitResume(ctx context.Context, sessionID, action string, at time.Time, snoozeSeconds int) (continuesAt *string, err error)
}

var (
	stopControlCommands  = []string{"forceStop", "resume", "stopBackgroundTask"}
	slashControlCommands = []string{"aside", "compact", "setGoal"}
)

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
	if _, ok := s.Chats.(ChatSlashControls); ok {
		out = append(out, slashControlCommands...)
	}
	if _, ok := s.Chats.(LimitResumeControls); ok {
		out = append(out, "limitResume")
	}
	return out
}

func (s *Server) extraChatCommand(c *conn, typ, id string, msg []byte) bool {
	if !c.allProviders && (typ == "limitResume" || typ == "suggest" || typ == "listModels" || slices.Contains(slashControlCommands, typ) || slices.Contains(stopControlCommands, typ)) {
		var m struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(msg, &m) == nil && m.SessionID != "" && s.chatUsesNewProvider(m.SessionID) {
			c.reply(result(id, "unsupported", fmt.Sprintf("session %s uses a provider outside claude and codex: announce \"allProviders\" in hello.capabilities", m.SessionID)))
			return true
		}
	}
	if typ == "limitResume" {
		lr, isLR := s.Chats.(LimitResumeControls)
		if !isLR {
			return false
		}
		var m struct {
			SessionID     string `json:"sessionId"`
			Action        string `json:"action"`
			At            string `json:"at"`
			SnoozeSeconds int    `json:"snoozeSeconds"`
		}
		if err := json.Unmarshal(msg, &m); err != nil {
			c.reply(result(id, "invalid", fmt.Sprintf("limitResume: %v", err)))
			return true
		}
		if m.SessionID == "" || m.Action == "" {
			c.reply(result(id, "invalid", "limitResume needs a sessionId and an action"))
			return true
		}
		var at time.Time
		if m.At != "" {
			var err error
			at, err = time.Parse(time.RFC3339, m.At)
			if err != nil {
				c.reply(result(id, "invalid", "limitResume at must be an RFC3339 timestamp"))
				return true
			}
		}
		if m.Action == "schedule" && m.At != "" && at.IsZero() {
			c.reply(result(id, "invalid", "at must be in the future"))
			return true
		}
		continuesAt, err := lr.LimitResume(context.Background(), m.SessionID, m.Action, at, m.SnoozeSeconds)
		if err != nil {
			c.reply(result(id, code(err), err.Error()))
			return true
		}
		data := map[string]any{}
		if continuesAt != nil {
			data["continuesAt"] = *continuesAt
		}
		c.reply(ok(id, "", data))
		return true
	}
	if slices.Contains(slashControlCommands, typ) {
		sl, isSL := s.Chats.(ChatSlashControls)
		if !isSL {
			return false
		}
		var m struct {
			SessionID    string `json:"sessionId"`
			Question     string `json:"question"`
			Instructions string `json:"instructions"`
			Goal         string `json:"goal"`
		}
		if err := json.Unmarshal(msg, &m); err != nil {
			c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
			return true
		}
		if m.SessionID == "" {
			c.reply(result(id, "invalid", typ+" needs a sessionId"))
			return true
		}
		switch typ {
		case "aside":
			if m.Question == "" {
				c.reply(result(id, "invalid", "aside needs a question"))
				return true
			}
			go func() {
				ans, errCode, errMsg := sl.Aside(context.Background(), m.SessionID, id, m.Question)
				if errCode != "" || errMsg != "" {
					if errCode == "" {
						errCode = "provider"
					}
					c.reply(result(id, errCode, errMsg))
					return
				}
				c.reply(ok(id, "", map[string]any{"answer": ans}))
			}()
		case "compact":
			go func() {
				turn, note, err := sl.Compact(context.Background(), m.SessionID, m.Instructions)
				if err != nil {
					c.reply(result(id, code(err), err.Error()))
					return
				}
				var data map[string]any
				if turn != "" {
					data = map[string]any{"turnId": turn}
				}
				c.reply(ok(id, note, data))
			}()
		case "setGoal":
			if err := sl.SetGoal(context.Background(), m.SessionID, m.Goal); err != nil {
				c.reply(result(id, code(err), err.Error()))
				return true
			}
			c.reply(ok(id, "", nil))
		}
		return true
	}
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

// upload authenticates uploads to the loopback web listener.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	tok, hasPrefix := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !hasPrefix || !s.check(tok) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.Upload(w, r)
}

// Upload handles POST /_pitwall/upload once the caller has checked the
// request's credentials and origin.
func (s *Server) Upload(w http.ResponseWriter, r *http.Request) {
	up, ok := s.Chats.(AttachmentUploader)
	if !ok {
		http.Error(w, "uploads unsupported", http.StatusNotImplemented)
		return
	}
	sessionID := r.URL.Query().Get("sessionId")
	name := r.URL.Query().Get("name")
	if sessionID == "" {
		http.Error(w, "missing sessionId", http.StatusBadRequest)
		return
	}
	select {
	case uploadsInFlight <- struct{}{}:
		defer func() { <-uploadsInFlight }()
	default:
		http.Error(w, "too many concurrent uploads", http.StatusTooManyRequests)
		return
	}
	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Now().Add(30 * time.Second)); err == nil {
		defer rc.SetReadDeadline(time.Time{})
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxUploadBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, fmt.Sprintf("upload exceeds %d bytes", MaxUploadBytes), http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(data) == 0 {
		http.Error(w, "empty upload", http.StatusBadRequest)
		return
	}
	if name == "" {
		name = "upload"
	}
	uploadID, kind, mime, err := up.UploadAttachment(r.Context(), sessionID, name, r.Header.Get("Content-Type"), data)
	if err != nil {
		status := http.StatusBadRequest
		switch code(err) {
		case "not-found":
			status = http.StatusNotFound
		case "upload-quota":
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"uploadId":  uploadID,
		"kind":      kind,
		"name":      name,
		"mimeType":  mime,
		"sizeBytes": len(data),
	})
}
