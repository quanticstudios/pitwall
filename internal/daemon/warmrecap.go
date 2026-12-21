package daemon

import (
	"cmp"
	"context"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
)

type recapKey struct {
	revision    int64
	dir, branch string
	stats       model.BranchStats
}

type warmRecap struct {
	recapKey
	cancel       context.CancelFunc
	status, body string
}

func (d *Daemon) recapKey(ws, dir string, revision int64) recapKey {
	d.mu.Lock()
	defer d.mu.Unlock()
	k := recapKey{revision: revision, dir: dir, stats: d.st.Stats[ws]}
	if w := d.workspace(ws); w != nil {
		k.dir, k.branch = cmp.Or(dir, w.Path), w.Branch
	}
	return k
}

func (w *warmRecap) fresh(k recapKey) bool {
	return w != nil && w.recapKey == k
}

// warmHandoff runs on the chat loop. Apply leaves older snapshots intact.
func (d *Daemon) warmHandoff(c *chat) string {
	s := c.snap
	u := s.Usage
	warning := u != nil && u.ContextTokens != nil && u.MaxTokens != nil && session.ContextWarning(*u.ContextTokens, *u.MaxTokens)
	idle := warning && !c.compacting && c.ctx != nil && s.SessionState == session.StateReady && c.term == "" && !s.Busy()
	var key recapKey
	if idle {
		key = d.recapKey(c.cfg.Workspace, c.cfg.Cwd, s.Revision)
	}
	if w := c.warm; w != nil {
		if idle && w.fresh(key) {
			return w.status
		}
		w.cancel()
		c.warm = nil
	}
	if !idle {
		return ""
	}
	ctx, cancel := context.WithCancel(c.ctx)
	w := &warmRecap{recapKey: key, cancel: cancel, status: model.RecapPreparing}
	c.warm = w
	go func() {
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
		c.warmMu.Lock()
		if ctx.Err() != nil {
			c.warmMu.Unlock()
			return
		}
		body := recapBody(s)
		if git := d.o.HandoffGit; git != nil && ctx.Err() == nil {
			gitCtx, stop := context.WithTimeout(ctx, 5*time.Second)
			body = git(gitCtx, w.dir) + body
			stop()
		}
		c.warmMu.Unlock()
		c.run(func() {
			if ctx.Err() == nil && c.warm == w && c.snap.Revision == w.revision {
				w.body, w.status = body, model.RecapReady
				d.chatChanged(c)
			}
		})
	}()
	return w.status
}
