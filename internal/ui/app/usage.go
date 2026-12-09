package app

import (
	"context"
	"sync"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

// usageWatch reads the token use and feeds of agent panes for the tabs'
// hover cards. A pane's session file is followed from the first time its tab's
// card asks until the pane goes or names another file, so tabs nobody
// hovers cost nothing.
type usageWatch struct {
	mu    sync.Mutex
	panes map[string]*paneUsage // by pane id
}

type paneUsage struct {
	key  string // provider and session file
	stop context.CancelFunc
	feed *flow.Feed // nil until the first read
}

// of is the usage of tab ws's agent panes added up, nil while none has
// been read. It starts following the panes it does not follow yet;
// invalidate is called when one's usage lands.
func (w *usageWatch) of(st *model.State, ws string, invalidate func()) *flow.Usage {
	var sum *flow.Usage
	w.each(st, ws, invalidate, func(_ string, f *flow.Feed) {
		if sum == nil {
			sum = &flow.Usage{}
		}
		sum.Add(f.Usage)
	})
	return sum
}

// feed is the feed of tab ws's agent pane prefer, else of its first one
// read so far, nil while none has been, following the panes as of does.
// When that feed has no subagents, it takes another pane's that has.
func (w *usageWatch) feed(st *model.State, ws, prefer string, invalidate func()) *flow.Feed {
	var out, subs *flow.Feed
	w.each(st, ws, invalidate, func(id string, f *flow.Feed) {
		if out == nil || id == prefer {
			out = f
		}
		if subs == nil && len(f.Subagents) > 0 {
			subs = f
		}
	})
	if out != nil && len(out.Subagents) == 0 && subs != nil {
		f := *out
		f.Subagents = subs.Subagents
		out = &f
	}
	return out
}

// each calls read with the id and feed of each of tab ws's agent panes
// that has one, in pane order, and starts following those it does not follow yet.
func (w *usageWatch) each(st *model.State, ws string, invalidate func(), read func(id string, f *flow.Feed)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.panes == nil {
		w.panes = map[string]*paneUsage{}
	}
	var council *model.Council
	if w := st.Workspace(ws); w != nil {
		council = w.Council
	}
	for _, p := range st.Panes {
		if p.WorkspaceID != ws || !flow.Reads(p.Provider) || p.Transcript == "" || council.Seat(p.ID) != nil {
			continue
		}
		if f := w.watchPaneLocked(p, invalidate); f != nil {
			read(p.ID, f)
		}
	}
}

// paneFeed is pane p's feed, nil until its session file has been read. It
// starts following p when it is not followed yet; prune stops it when p goes.
func (w *usageWatch) paneFeed(p *model.Pane, invalidate func()) *flow.Feed {
	if p == nil || !flow.Reads(p.Provider) || p.Transcript == "" {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.panes == nil {
		w.panes = map[string]*paneUsage{}
	}
	return w.watchPaneLocked(*p, invalidate)
}

func (w *usageWatch) watchPaneLocked(p model.Pane, invalidate func()) *flow.Feed {
	key := string(p.Provider) + "\x00" + p.Transcript
	pu := w.panes[p.ID]
	if pu == nil || pu.key != key {
		if pu != nil {
			pu.stop()
		}
		ctx, cancel := context.WithCancel(context.Background())
		pu = &paneUsage{key: key, stop: cancel}
		w.panes[p.ID] = pu
		go watchFeed(ctx, p.Provider, p.Transcript, func(f flow.Feed) {
			w.mu.Lock()
			if w.panes[p.ID] == pu {
				pu.feed = &f
			}
			w.mu.Unlock()
			invalidate()
		})
	}
	return pu.feed
}

// prune stops following the panes st no longer has; a nil st stops all.
func (w *usageWatch) prune(st *model.State) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, pu := range w.panes {
		if st == nil || findPane(st, id) == nil {
			pu.stop()
			delete(w.panes, id)
		}
	}
}
