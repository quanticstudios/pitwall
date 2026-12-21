package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/web"
)

// handoffLimit bounds exportHandoff's bundle and patch together.
const handoffLimit = 8 << 20

// webExportHandoff answers exportHandoff (threads PG-13,
// docs/designs/eng-3894/handoff.md): a live chat as import takes it, and
// the git state of its tab's trusted repo. The web layer checks the
// git.write scope: the export carries uncommitted files off the machine.
func (d *Daemon) webExportHandoff(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	p, err := d.chatPlace(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	if p.c == nil {
		return nil, chatError{"refused", "chat " + req.SessionID + " is archived: pitwall exports only a live chat, from its trusted folder; unarchive it first"}
	}
	var cfg session.Config
	var snap []byte
	var busy bool
	p.c.do(func() { busy, cfg = p.c.snap.Busy(), p.c.cfg; snap, err = json.Marshal(p.c.snap) })
	if busy {
		return nil, chatError{"busy", "a turn is running; export the chat once it ends"}
	}
	if err != nil {
		return nil, invalid("%v", err)
	}
	root, repo, err := d.webTrust(p.ws.ID)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	h, err := gitstat.ExportHandoff(ctx, root, repo, handoffLimit)
	var coded interface{ Code() string }
	switch {
	case errors.Is(err, context.Canceled):
		return nil, err
	case errors.Is(err, gitstat.ErrHandoffSize):
		return nil, chatError{"tooLarge", fmt.Sprintf("%v (%d MiB)", err, handoffLimit>>20)}
	case errors.As(err, &coded):
		return nil, chatError{coded.Code(), err.Error()}
	case err != nil:
		return nil, invalid("%v", err)
	}
	d.mu.Lock()
	if i := slices.IndexFunc(d.st.Chats, func(c model.Chat) bool { return c.ID == req.SessionID }); i >= 0 {
		cfg.Title = cmp.Or(d.st.Chats[i].Title, cfg.Title)
	}
	d.mu.Unlock()
	chat := map[string]any{"sessionId": req.SessionID, "dir": p.path, "provider": cfg.Provider, "model": cfg.Model,
		"effort": cfg.Effort, "permissionMode": cfg.Mode, "title": cfg.Title, "pinned": cfg.Pinned, "snapshot": json.RawMessage(snap)}
	if !cfg.Created.IsZero() {
		chat["createdAt"], chat["updatedAt"] = session.Stamp(cfg.Created), session.Stamp(cmp.Or(cfg.Updated, cfg.Created))
	}
	return map[string]any{"handoff": map[string]any{"chat": chat, "git": h}}, nil
}
