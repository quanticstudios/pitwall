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
	w.each(st, ws, invalidate, func(f *flow.Feed) {
		if sum == nil {
			sum = &flow.Usage{}
		}
		sum.Add(f.Usage)
	})
	return sum
}

// feed is the feed of tab ws's first agent pane read so far, nil while
// none has been, following the panes as of does.
func (w *usageWatch) feed(st *model.State, ws string, invalidate func()) *flow.Feed {
	var out *flow.Feed
	w.each(st, ws, invalidate, func(f *flow.Feed) {
		if out == nil {
			out = f
		}
	})
	return out
}

// each calls read with the feed of each of tab ws's agent panes that has
// one, in pane order, and starts following those it does not follow yet.
func (w *usageWatch) each(st *model.State, ws string, invalidate func(), read func(*flow.Feed)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.panes == nil {
		w.panes = map[string]*paneUsage{}
	}
	for _, p := range st.Panes {
		if p.WorkspaceID != ws || !flow.Reads(p.Provider) || p.Transcript == "" {
			continue
		}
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
		if pu.feed != nil {
			read(pu.feed)
		}
	}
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
