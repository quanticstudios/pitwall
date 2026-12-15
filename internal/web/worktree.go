package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// WorktreeControls is implemented by a Chats that manages chats' worktrees,
// a repo's worktree settings, and chats that move between folders and
// machines (threads PG-01, PG-02, PG-03, PG-09, PG-13, importTranscript). The
// daemon validates every request: these commands can come from a paired
// phone or a remote Arke server.
type WorktreeControls interface {
	// WorktreeCommand runs command typ. progress sends a frame to the
	// requesting connection alone; ctx ends when that connection does.
	WorktreeCommand(ctx context.Context, typ string, req WorktreeRequest, progress func(map[string]any)) (map[string]any, error)
}

// WorktreeRequest is the keys the worktree commands read.
type WorktreeRequest struct {
	SessionID    string          `json:"sessionId"`
	Root         string          `json:"root"`
	Path         string          `json:"path"`
	Dir          string          `json:"dir"`
	Provider     string          `json:"provider"`
	Limit        int             `json:"limit"`
	RemoveBranch bool            `json:"removeBranch"`
	Force        bool            `json:"force"`
	SkipTeardown bool            `json:"skipTeardown"`
	Settings     json.RawMessage `json:"settings"`
	Git          json.RawMessage `json:"git"`
	// Confirm is the token a destructive command's preview gave; without
	// it the command only previews.
	Confirm string `json:"confirm"`
}

// worktreeCommands are the ones worktreeCommand runs.
var worktreeCommands = []string{
	"queryWorktree", "listOrphanWorktrees", "removeWorktree", "deleteChat",
	"worktreeSetup", "cancelWorktreeSetup",
	"worktreeConfig", "setWorktreeConfig",
	"listTranscripts", "importTranscript",
	"exportHandoff", "moveWorkspace",
}

// handoffApply is why applyHandoff is not served: git worktree add writes
// by path, so an agent in the repo that swaps .worktrees for a symlink
// meanwhile could put the checkout anywhere, and no check here closes
// that window.
const handoffApply = "pitwall does not apply handoffs: git writes the checkout by path, which an agent in the repo could redirect while it runs"

func (s *Server) worktreeCapabilities() []string {
	if _, ok := s.Chats.(WorktreeControls); ok {
		return worktreeCommands
	}
	return nil
}

// worktreeCommand runs each command on its own goroutine: git, setup and
// teardown can take minutes and must not hold up the connection's reader.
func (s *Server) worktreeCommand(c *conn, typ, id string, msg []byte) bool {
	h, available := s.Chats.(WorktreeControls)
	if available && typ == "applyHandoff" {
		c.reply(result(id, "unsupported", handoffApply))
		return true
	}
	if !available || !slices.Contains(worktreeCommands, typ) {
		return false
	}
	var req WorktreeRequest
	if err := json.Unmarshal(msg, &req); err != nil {
		c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-c.dead:
		case <-ctx.Done():
		}
		cancel()
	}()
	go func() {
		defer cancel()
		progress := func(p map[string]any) {
			p["type"], p["id"] = typ+"Progress", id
			c.reply(p)
		}
		data, err := h.WorktreeCommand(ctx, typ, req, progress)
		switch {
		case errors.Is(err, context.Canceled):
			c.reply(result(id, "canceled", typ+" was canceled"))
		case err != nil:
			c.reply(result(id, code(err), err.Error()))
		default:
			c.reply(ok(id, "", data))
		}
	}()
	return true
}
