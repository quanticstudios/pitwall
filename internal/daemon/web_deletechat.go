package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
	"github.com/quanticstudios/pitwall/internal/web"
)

// webDeleteChat answers deleteChat (threads PG-01, worktrees.md#deletechat).
// Without confirm it previews the chat and gives a token. An archived
// chat's token binds its generation (README B6), a live chat's its seq and
// whether a turn runs. With the token a live chat is archived as archive
// does, then the archive goes through eventlog.Trash at the generation
// that archive set, or the preview's for an archived chat.
func (d *Daemon) webDeleteChat(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	var claimed string // the confirm's token is used here, whatever the outcome (README B6)
	if req.Confirm != "" {
		claimed = d.wt.confirms.claim(req.Confirm)
	}
	if d.o.Chats == "" {
		return nil, chatError{"unsupported", "this daemon keeps no chats on disk"}
	}
	id := req.SessionID
	if !validChatID(id) {
		return nil, invalid("%q is not a chat id", id)
	}
	if c, err := d.chat(id); err == nil {
		return d.deleteLiveChat(ctx, c, req, claimed)
	}
	if err := d.archived(ctx, id); err != nil { // closed a moment ago: its folder is still moving
		return nil, err
	}
	// The generation first: a writer between it and the config moves it, so the token fails.
	gen := eventlog.Generation(d.o.Chats, id)
	key := fmt.Sprintf("deleteChat\x00%s\x00archived %d", id, gen)
	if req.Confirm == "" {
		cfg, err := eventlog.ReadArchivedConfig(d.o.Chats, id)
		if err != nil {
			return nil, chatError{"not-found", "no chat " + id}
		}
		return d.deletePreview(key, id, cfg.Cwd, cfg.Title, true, false), nil
	}
	if claimed != key {
		return nil, chatError{"conflict", staleConfirm}
	}
	return d.trashChat(id, gen, nil)
}

// errDeleting answers a send to a chat a confirmed deleteChat is closing,
// and a second confirm for it.
var errDeleting = chatError{"conflict", "the chat is being deleted"}

// afterDeleteCheck, when set, runs between a live delete's check on the
// chat's loop and the tab's close, so tests can send there.
var afterDeleteCheck func()

// afterPreviewRead, when set, runs once a live preview has read the chat;
// beforeTrashChat between a live delete's archive and its Trash.
var afterPreviewRead, beforeTrashChat func()

func (d *Daemon) deletePreview(key, id, path, title string, archived, running bool) map[string]any {
	token, expires := d.wt.confirms.issue(key, nil)
	return map[string]any{"confirm": map[string]any{"token": token, "expiresAt": session.Stamp(expires), "command": "deleteChat",
		"sessionId": id, "path": path, "title": title, "archived": archived, "running": running}}
}

// tabOf is a copy of tab wsID, or nil.
func (d *Daemon) tabOf(wsID string) *model.Workspace {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w := d.workspace(wsID); w != nil {
		ws := *w
		return &ws
	}
	return nil
}

// deleteLiveChat is webDeleteChat for a live chat, whose confirm's token
// bound claimed. The token is checked and a running turn refused or
// interrupted on the chat's loop; then the tab closes, which archives the
// chat, and the archive goes at the generation Archive set. An import
// that lands between the two moves it, so Trash answers conflict and the
// import's copy stays. A cancel or a failure before Trash's rename leaves
// the chat live, reopened if its tab had closed (README B9).
func (d *Daemon) deleteLiveChat(ctx context.Context, c *chat, req web.WorktreeRequest, claimed string) (map[string]any, error) {
	// All on one loop read: the generation names the chat's incarnation,
	// which a chat deleted, imported again and unarchived under the same
	// id changes though it can come back at the same seq.
	var wsID, title, key string
	var running bool
	read := func() {
		running, wsID, title = c.snap.Busy(), c.cfg.Workspace, c.cfg.Title
		key = fmt.Sprintf("deleteChat\x00%s\x00live %d %d %t", c.id, eventlog.Generation(d.o.Chats, c.id), c.seq, running)
	}
	closed := chatError{"not-found", "chat " + c.id + " is closed"}
	if req.Confirm == "" {
		if !c.do(read) {
			return nil, closed
		}
		if afterPreviewRead != nil {
			afterPreviewRead()
		}
		ws := d.tabOf(wsID)
		if ws == nil {
			return nil, chatError{"not-found", "chat " + c.id + " has no tab"}
		}
		return d.deletePreview(key, c.id, ws.Path, title, false, running), nil
	}
	if !c.run(func() { wsID = c.cfg.Workspace }) {
		return nil, closed
	}
	ws := d.tabOf(wsID)
	if ws == nil {
		return nil, chatError{"conflict", "chat " + c.id + " closed since the preview: send deleteChat without confirm for a new preview"}
	}
	if ws.Pinned {
		return nil, chatError{"conflict", "the chat's tab is pinned; unpin it first"}
	}
	var stop error
	if !c.do(func() {
		read()
		switch {
		case claimed != key || wsID != ws.ID:
			stop = chatError{"conflict", staleConfirm}
		case c.deleting: // another confirm's: only the one that set it clears it
			stop = errDeleting
		case running && !req.Force:
			stop = chatError{"busy", "a turn runs in the chat; interrupt it first, or send force"}
		default:
			if running && c.drv != nil {
				stop = c.drv.Interrupt(ctx)
			}
			c.deleting = stop == nil
		}
	}) {
		return nil, closed
	}
	if stop != nil {
		return nil, stop
	}
	if afterDeleteCheck != nil {
		afterDeleteCheck()
	}
	if ctx.Err() != nil {
		c.do(func() { c.deleting = false })
		return nil, chatError{"canceled", "deleteChat was cancelled; the chat is kept"}
	}
	if err := d.killSession(proto.KillSession{WorkspaceID: ws.ID}); err != nil {
		c.do(func() { c.deleting = false })
		return nil, chatError{"conflict", err.Error()}
	}
	d.mu.Lock()
	done := c.archivedDone
	d.mu.Unlock()
	if done == nil {
		return nil, chatError{"conflict", "chat " + c.id + " closed another way since the preview"}
	}
	<-done // bounded by chatClose
	if c.archiveErr != nil {
		return nil, invalid("archive %s: %v", c.id, c.archiveErr)
	}
	reopen := func() {
		if r := d.chatUnarchive(context.WithoutCancel(ctx), proto.ChatUnarchive{Chat: c.id}); r.Code != "" {
			log.Printf("chat %s: reopen after a failed delete: %s", c.id, r.Message)
		}
	}
	if beforeTrashChat != nil {
		beforeTrashChat()
	}
	if ctx.Err() != nil {
		reopen()
		return nil, chatError{"canceled", "deleteChat was cancelled; the chat is kept"}
	}
	return d.trashChat(c.id, c.archiveGen, reopen)
}

// trashChat deletes archived chat id at generation gen and tells the
// listings. After the rename the answer is ok, with a warning when files
// are left for the next start's sweep (README B9). Before it, a failure
// runs undo, if any, unless another writer changed the chat: then the
// archive is that writer's and stays as it is.
func (d *Daemon) trashChat(id string, gen uint64, undo func()) (map[string]any, error) {
	err := eventlog.Trash(d.o.Chats, id, gen)
	if undo != nil && err != nil && !errors.Is(err, eventlog.ErrLeft) && !errors.Is(err, eventlog.ErrChanged) {
		undo()
	}
	var pe *pinned.Error
	switch {
	case errors.Is(err, eventlog.ErrChanged):
		return nil, chatError{"conflict", "chat " + id + " changed since the preview, and is kept: send deleteChat without confirm for a new preview"}
	case errors.Is(err, fs.ErrNotExist):
		return nil, chatError{"not-found", "no archived chat " + id}
	case errors.As(err, &pe):
		return nil, chatError{pe.Code(), pe.Error()}
	case err != nil && !errors.Is(err, eventlog.ErrLeft):
		return nil, invalid("delete %s: %v", id, err)
	}
	d.mu.Lock()
	d.changed()
	d.mu.Unlock()
	if err != nil {
		log.Printf("chat %s: delete: %q", id, err)
		return map[string]any{"warning": eventlog.ErrLeft.Error()}, nil
	}
	return map[string]any{}, nil
}
