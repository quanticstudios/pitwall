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
}

// worktreeCommands are the ones worktreeCommand runs.
var worktreeCommands = []string{
	"queryWorktree", "listOrphanWorktrees",
	"worktreeConfig", "setWorktreeConfig",
	"listTranscripts", "importTranscript",
	"moveWorkspace",
}

// unservedWorktree are the worktree commands the schema has that pitwall
// refuses, with why. They are not in the capabilities.
var unservedWorktree = map[string]string{
	// git worktree add writes by path, so an agent in the repo that swaps
	// .worktrees for a symlink meanwhile could put the checkout anywhere.
	"applyHandoff": "pitwall does not apply handoffs: git writes the checkout by path, which an agent in the repo could redirect while it runs",
	// The export reads a chat's folder, which an archived import named,
	// and git's output for it is not yet bounded as it is read.
	"exportHandoff": "pitwall does not export handoffs: a chat's folder is not yet confined to repos a web client may read",
	// Setup runs a shell in files an agent wrote, and the client that asks
	// would also be the one that approves it.
	"worktreeSetup":       setupReason,
	"cancelWorktreeSetup": setupReason,
	// Between pitwall's last check and git's removal, a pane can enter
	// the worktree or a file or the branch can change, and nothing closes
	// that moment.
	"removeWorktree": "pitwall removes worktrees only from this machine: what the preview showed can change between its last check and git's removal",
	// An import can replace the archive between the preview's check and
	// the delete, and nothing here holds the archive still across both.
	"deleteChat": "pitwall deletes chats only from this machine: the archive can change between the preview and the delete; archive the chat instead",
}

const setupReason = "pitwall runs worktree setup only from this machine: a web client cannot approve a command that runs in files an agent wrote"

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
	if why := unservedWorktree[typ]; available && why != "" {
		c.reply(result(id, "unsupported", why))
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
