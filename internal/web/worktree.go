package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"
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
	// Confirm is the token a destructive command's preview gave.
	Confirm string `json:"confirm"`
}

// worktreeCommands are the ones worktreeCommand runs.
var worktreeCommands = []string{
	"queryWorktree", "listOrphanWorktrees",
	"worktreeConfig", "setWorktreeConfig",
	"listTranscripts", "importTranscript",
	"moveWorkspace",
}

// worktreeWrites are the worktree commands that need GitScope: they change
// what a web client cannot undo from its side, and they are in the
// capabilities of a connection with it only.
var worktreeWrites = []string{"deleteChat", "removeWorktree"}

// unservedWorktree are the worktree commands the schema has that pitwall
// refuses, with why. They are not in the capabilities.
var unservedWorktree = map[string]string{
	// git worktree add writes by path, so an agent in the repo that swaps
	// .worktrees for a symlink meanwhile could put the checkout anywhere.
	"applyHandoff": "pitwall does not apply handoffs: git writes the checkout by path, which an agent in the repo could redirect while it runs",
	// Setup runs a shell in files an agent wrote, and the client that asks
	// would also be the one that approves it.
	"worktreeSetup":       setupReason,
	"cancelWorktreeSetup": setupReason,
}

// removeServed is whether this OS serves removeWorktree: only where its
// tests run in a job that gates the merge (docs/designs/eng-3894/worktrees.md,
// Operating systems). Elsewhere it answers unsupported.
var removeServed = runtime.GOOS == "linux"

const removeElsewhere = "pitwall removes worktrees for a web client on Linux only so far: remove it from the sidebar or a terminal on this machine"

const setupReason = "pitwall runs worktree setup only from this machine: a web client cannot approve a command that runs in files an agent wrote"

// handoffCommands are worktree commands that need the git.write scope:
// an export carries a chat's uncommitted files off the machine.
var handoffCommands = []string{"exportHandoff"}

// handoffCleared: exportHandoff is served on the operating systems whose
// row of docs/designs/eng-3894/handoff.md passes in a gating job. Only
// Linux's does so far. Atomic so a test can turn it off.
var handoffCleared atomic.Bool

func init() { handoffCleared.Store(runtime.GOOS == "linux") }

const handoffOS = "pitwall exports handoffs only on Linux so far: its tests have not yet passed in a gating job on " + runtime.GOOS

// handoffCapabilities are the handoff commands c may send.
func (s *Server) handoffCapabilities(c *conn) []string {
	if _, ok := s.Chats.(WorktreeControls); ok && handoffCleared.Load() && c.gitWrite {
		return handoffCommands
	}
	return nil
}

func (s *Server) worktreeCapabilities() []string {
	if _, ok := s.Chats.(WorktreeControls); ok {
		return worktreeCommands
	}
	return nil
}

// worktreeWriteCapabilities are the worktreeWrites c may send.
func (s *Server) worktreeWriteCapabilities(c *conn) []string {
	if _, ok := s.Chats.(WorktreeControls); !ok || !c.gitWrite {
		return nil
	}
	if removeServed {
		return worktreeWrites
	}
	return slices.DeleteFunc(slices.Clone(worktreeWrites), func(t string) bool { return t == "removeWorktree" })
}

// worktreeCommand runs each command on its own goroutine: git, setup and
// teardown can take minutes and must not hold up the connection's reader.
func (s *Server) worktreeCommand(c *conn, typ, id string, msg []byte) bool {
	h, available := s.Chats.(WorktreeControls)
	if why := unservedWorktree[typ]; available && why != "" {
		c.reply(result(id, "unsupported", why))
		return true
	}
	write := slices.Contains(worktreeWrites, typ)
	if available && slices.Contains(handoffCommands, typ) {
		switch {
		case !handoffCleared.Load():
			c.reply(result(id, "unsupported", handoffOS))
			return true
		case !c.gitWrite:
			c.reply(result(id, "refused", typ+" needs the git.write scope: connect with the token pitwall web token --grant git.write adds to web.json"))
			return true
		}
	} else if !available || !slices.Contains(worktreeCommands, typ) && !write {
		return false
	}
	switch {
	case typ == "removeWorktree" && !removeServed:
		c.reply(result(id, "unsupported", removeElsewhere))
		return true
	case write && !c.gitWrite:
		c.reply(result(id, "refused", typ+" needs the git.write scope: connect with the token pitwall web token --grant git.write adds to web.json"))
		return true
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
			r := ok(id, "", data)
			if w, _ := data["warning"].(string); w != "" { // README B9: the change happened, a step after it did not
				delete(data, "warning")
				r["warning"] = w
			}
			c.reply(r)
		}
	}()
	return true
}
