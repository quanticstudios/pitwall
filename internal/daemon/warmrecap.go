package daemon

import (
	"context"
	"time"

	"github.com/quanticstudios/pitwall/internal/session"
)

type warmRecap struct {
	revision          int64
	cancel            context.CancelFunc
	status, body, dir string
}

// warmHandoff runs on the chat loop. Apply leaves older snapshots intact.
func (d *Daemon) warmHandoff(c *chat) string {
	s := c.snap
	u := s.Usage
	warning := u != nil && u.ContextTokens != nil && u.MaxTokens != nil && session.ContextWarning(*u.ContextTokens, *u.MaxTokens)
	idle := warning && s.SessionState == session.StateReady && c.term == "" && !s.Busy()
	if w := c.warm; w != nil {
		if idle && w.revision == s.Revision && w.dir == c.cfg.Cwd {
			return w.status
		}
		w.cancel()
		c.warm = nil
	}
	if !idle {
		return ""
	}
	ctx, cancel := context.WithCancel(c.ctx)
	w := &warmRecap{revision: s.Revision, dir: c.cfg.Cwd, cancel: cancel, status: "preparing"}
	c.warm = w
	go func() {
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
		c.warmMu.Lock()
		defer c.warmMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		body := recapBody(s)
		if git := d.o.HandoffGit; git != nil && ctx.Err() == nil {
			body = git(ctx, w.dir) + body
		}
		c.run(func() {
			if ctx.Err() == nil && c.warm == w && c.snap.Revision == w.revision {
				w.body, w.status = body, "ready"
				d.chatChanged(c)
			}
		})
	}()
	return w.status
}
