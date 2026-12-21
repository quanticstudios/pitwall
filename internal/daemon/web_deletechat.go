package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"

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
	if d.o.Chats == "" {
		return nil, chatError{"unsupported", "this daemon keeps no chats on disk"}
	}
	id := req.SessionID
	if !validChatID(id) {
		return nil, invalid("%q is not a chat id", id)
	}
	if c, err := d.chat(id); err == nil {
		return d.deleteLiveChat(ctx, c, req)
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
	if err := d.wt.confirms.take(req.Confirm, key, nil); err != nil {
		return nil, err
	}
	return d.trashChat(id, gen)
}

// errDeleting answers a send to a chat a confirmed deleteChat is closing.
var errDeleting = chatError{"conflict", "the chat is being deleted"}

// afterDeleteCheck, when set, runs between a live delete's check on the
// chat's loop and the tab's close, so tests can send there.
var afterDeleteCheck func()

func (d *Daemon) deletePreview(key, id, path, title string, archived, running bool) map[string]any {
	token, expires := d.wt.confirms.issue(key, nil)
	return map[string]any{"confirm": map[string]any{"token": token, "expiresAt": session.Stamp(expires), "command": "deleteChat",
		"sessionId": id, "path": path, "title": title, "archived": archived, "running": running}}
}

// deleteLiveChat is webDeleteChat for a live chat. The token is checked
// and a running turn refused or interrupted on the chat's loop; then the
// tab closes, which archives the chat, and the archive goes at the
// generation Archive set. An import that lands between the two moves it,
// so Trash answers conflict and the import's copy stays.
func (d *Daemon) deleteLiveChat(ctx context.Context, c *chat, req web.WorktreeRequest) (map[string]any, error) {
	p, err := d.chatPlace(ctx, c.id)
	if err != nil {
		return nil, err
	}
	// The generation too: a chat deleted, imported again and unarchived
	// under the same id can come back at the same seq.
	key := func(seq int64, running bool) string {
		return fmt.Sprintf("deleteChat\x00%s\x00live %d %d %t", c.id, eventlog.Generation(d.o.Chats, c.id), seq, running)
	}
	if req.Confirm == "" {
		var running bool
		var seq int64
		var title string
		if !c.do(func() { running, seq, title = c.snap.Busy(), c.seq, c.cfg.Title }) {
			return nil, chatError{"not-found", "chat " + c.id + " is closed"}
		}
		return d.deletePreview(key(seq, running), c.id, p.path, title, false, running), nil
	}
	if p.c != c || p.ws == nil { // archived, or another chat by now, since d.chat found it
		d.wt.confirms.take(req.Confirm, "", nil)
		return nil, chatError{"conflict", "chat " + c.id + " closed since the preview: send deleteChat without confirm for a new preview"}
	}
	if p.ws.Pinned {
		d.wt.confirms.take(req.Confirm, "", nil) // used, whatever the outcome
		return nil, chatError{"conflict", "the chat's tab is pinned; unpin it first"}
	}
	var stop error
	if !c.do(func() {
		running := c.snap.Busy()
		if stop = d.wt.confirms.take(req.Confirm, key(c.seq, running), nil); stop != nil {
			return
		}
		if c.deleting = !running || req.Force; !c.deleting {
			stop = chatError{"busy", "a turn runs in the chat; interrupt it first, or send force"}
		} else if running && c.drv != nil {
			if stop = c.drv.Interrupt(ctx); stop != nil {
				c.deleting = false
			}
		}
	}) {
		return nil, chatError{"not-found", "chat " + c.id + " is closed"}
	}
	if stop != nil {
		return nil, stop
	}
	if afterDeleteCheck != nil {
		afterDeleteCheck()
	}
	if err := d.killSession(proto.KillSession{WorkspaceID: p.ws.ID}); err != nil {
		c.do(func() { c.deleting = false })
		return nil, chatError{"conflict", err.Error()}
	}
	d.mu.Lock()
	done := c.archivedDone
	d.mu.Unlock()
	if done == nil {
		return nil, chatError{"conflict", "chat " + c.id + " closed another way since the preview"}
	}
	<-done // bounded by chatClose; the archive is the command's own step, so a cancel does not stop it
	if c.archiveErr != nil {
		return nil, invalid("archive %s: %v", c.id, c.archiveErr)
	}
	return d.trashChat(c.id, c.archiveGen)
}

// trashChat deletes archived chat id at generation gen and tells the
// listings. After the rename the answer is ok, with a warning when files
// are left for the next start's sweep (README B9).
func (d *Daemon) trashChat(id string, gen uint64) (map[string]any, error) {
	err := eventlog.Trash(d.o.Chats, id, gen)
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
