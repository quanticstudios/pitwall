package web

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	chat "github.com/quanticstudios/pitwall/internal/session"
)

type checkpointRequest struct {
	SessionID        string `json:"sessionId"`
	TurnID           string `json:"turnId"`
	FromTurnID       string `json:"fromTurnId"`
	ToTurnID         string `json:"toTurnId"`
	IgnoreWhitespace bool   `json:"ignoreWhitespace"`
	IncludeNumstat   bool   `json:"includeNumstat"`
	ContextLines     *int   `json:"contextLines"`
}

func (s *Server) checkpoint(id, typ string, f frame) map[string]any {
	return s.readCheckpoint(id, typ, checkpointRequest{SessionID: f.SessionID, TurnID: f.TurnID})
}

func (s *Server) readCheckpoint(id, typ string, req checkpointRequest) map[string]any {
	if req.SessionID == "" {
		return result(id, "invalid", typ+" needs a sessionId")
	}
	d, err := s.Chats.Read(req.SessionID, 0)
	if err != nil {
		return result(id, code(err), err.Error())
	}
	var snap chat.Snapshot
	if err := json.Unmarshal(d.Snapshot, &snap); err != nil {
		return result(id, "provider", err.Error())
	}
	dir, ws, err := s.Chats.Tab(req.SessionID)
	if err != nil {
		return result(id, code(err), err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if typ == "checkpoints" {
		list := []map[string]any{}
		if !slices.ContainsFunc(snap.Turns, func(t chat.TurnSummary) bool { return t.CheckpointID != "" }) {
			return ok(id, "", map[string]any{"checkpoints": list})
		}
		bounds, err := gitstat.CheckpointBounds(ctx, dir, ws)
		if err != nil {
			return gitReadError(id, err)
		}
		for _, t := range snap.Turns {
			if _, found := bounds[t.CheckpointID]; found {
				list = append(list, map[string]any{"turnId": t.ID, "checkpointId": t.CheckpointID, "capturedAt": t.StartedAt})
			}
		}
		return ok(id, "", map[string]any{"checkpoints": list})
	}
	return checkpointPatch(ctx, id, typ, req, snap, dir, ws)
}

func checkpointPatch(ctx context.Context, id, typ string, req checkpointRequest, snap chat.Snapshot, dir, ws string) map[string]any {
	fromID, toID := req.TurnID, req.TurnID
	if req.FromTurnID != "" || req.ToTurnID != "" {
		if typ != "checkpointDiff" || req.TurnID != "" || req.FromTurnID == "" || req.ToTurnID == "" {
			return result(id, "invalid", "checkpoint ranges need fromTurnId and toTurnId instead of turnId")
		}
		fromID, toID = req.FromTurnID, req.ToTurnID
	}
	if fromID == "" {
		return result(id, "invalid", typ+" needs a turnId")
	}
	from := slices.IndexFunc(snap.Turns, func(t chat.TurnSummary) bool { return t.ID == fromID })
	to := slices.IndexFunc(snap.Turns, func(t chat.TurnSummary) bool { return t.ID == toID })
	if from < 0 || to < 0 {
		return result(id, "not-found", "no such turn in the session")
	}
	if from > to {
		return result(id, "invalid", "fromTurnId must be at or before toTurnId")
	}
	a, endStart := snap.Turns[from].CheckpointID, snap.Turns[to].CheckpointID
	if a == "" || endStart == "" {
		return result(id, "unsupported", "the turn has no file checkpoint")
	}
	if typ == "rewindPreview" && snap.Busy() {
		return result(id, "busy", chat.ErrBusy.Error())
	}
	opts := gitstat.DiffOptions{ContextLines: 3, IgnoreWhitespace: req.IgnoreWhitespace}
	if req.ContextLines != nil {
		opts.ContextLines = *req.ContextLines
	}
	if opts.ContextLines < 0 || opts.ContextLines > 10000 || typ == "rewindPreview" && req.IncludeNumstat {
		return result(id, "invalid", "invalid checkpoint diff options")
	}

	bounds, err := gitstat.CheckpointBounds(ctx, dir, ws)
	if err != nil {
		return gitReadError(id, err)
	}
	if _, found := bounds[a]; !found {
		return result(id, "not-found", "the starting checkpoint is no longer retained")
	}
	b, found := bounds[endStart]
	if !found {
		return result(id, "not-found", "the ending checkpoint is no longer retained")
	}
	if b == "" {
		// Old or unfinished turns may have only a start. Use the next
		// retained start, or the worktree for the latest turn.
		for _, turn := range snap.Turns[to+1:] {
			if _, found := bounds[turn.CheckpointID]; found {
				b = turn.CheckpointID
				break
			}
		}
	}
	patch, files, err := gitstat.ReadCheckpointDiff(ctx, dir, a, b, opts)
	if err != nil {
		return gitReadError(id, err)
	}
	if typ == "checkpointDiff" {
		data := map[string]any{"patch": patch, "files": changes(files)}
		if req.IncludeNumstat {
			data["numstat"] = diffMetadata(files)
		}
		return ok(id, "", data)
	}
	// The restore preview must show everything rewind would put back.
	opts.IgnoreWhitespace = false
	back, backFiles, err := gitstat.ReadCheckpointDiff(ctx, dir, "", a, opts)
	if err != nil {
		return gitReadError(id, err)
	}
	return ok(id, "", map[string]any{"patch": back, "files": changes(backFiles), "turnPatch": patch, "turnFiles": changes(files)})
}

// changes preserves the legacy file objects as-is. Numstats appear only when requested.
func changes(cs []gitstat.DiffFile) []map[string]string {
	out := make([]map[string]string, len(cs))
	for i, c := range cs {
		out[i] = map[string]string{"path": c.Path, "status": c.Status}
		if c.From != "" {
			out[i]["from"] = c.From
		}
	}
	return out
}
