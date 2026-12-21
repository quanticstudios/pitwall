package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/devshot"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
)

// captureTimeout bounds one Capture to chat: the browser's start, the
// page's load and the shot.
const captureTimeout = 15 * time.Second

// capturePage shoots a page; a var for tests.
var capturePage = devshot.CaptureProject

// captures are the Servers view's captures: the running ones, which
// closing the window cancels, and those that finished, for the chats that
// asked, taken on the UI goroutine.
type captures struct {
	mu     sync.Mutex
	done   []captureDone
	ctx    context.Context
	cancel context.CancelFunc
	run    sync.WaitGroup
}

// start counts a capture in and returns its context.
func (c *captures) start() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx == nil {
		c.ctx, c.cancel = context.WithCancel(context.Background())
	}
	c.run.Add(1)
	return c.ctx
}

// close cancels the running captures and waits up to d for them to kill
// their browsers and remove temporary profiles.
func (c *captures) close(d time.Duration) {
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	done := make(chan struct{})
	go func() {
		c.run.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// captureDone is one capture's outcome for chat.
type captureDone struct {
	chat string
	act  panel.ServerAction
	shot devshot.Shot
	err  error
}

// startCapture shoots act's page at url, the address this machine
// reaches it by, off the UI goroutine, for chat's draft.
func (u *ui) startCapture(chat string, act panel.ServerAction, url, project string) {
	invalidate := u.invalidateFn()
	base := u.captures.start()
	go func() {
		defer u.captures.run.Done()
		ctx, cancel := context.WithTimeout(base, captureTimeout)
		defer cancel()
		res := captureDone{chat: chat, act: act}
		res.shot, res.err = capturePage(ctx, url, project)
		if errors.Is(res.err, context.DeadlineExceeded) {
			res.err = fmt.Errorf("it took over %s", captureTimeout)
		}
		u.captures.mu.Lock()
		u.captures.done = append(u.captures.done, res)
		u.captures.mu.Unlock()
		invalidate()
	}()
}

// takeCaptures puts chat's finished captures in its draft: the
// screenshot as an image, the page's errors as one terminal excerpt; and
// tells t's Servers view how each went. Captures for chats st no longer
// has are dropped.
func (u *ui) takeCaptures(st *model.State, chat string, cmp *chatin.Composer, t *panel.Transcript) {
	u.captures.mu.Lock()
	var mine []captureDone
	rest := u.captures.done[:0]
	for _, c := range u.captures.done {
		switch {
		case c.chat == chat:
			mine = append(mine, c)
		case findChat(st, c.chat) != nil:
			rest = append(rest, c)
		}
	}
	u.captures.done = rest
	u.captures.mu.Unlock()
	for _, c := range mine {
		if c.err != nil {
			t.ServerCaptured(c.act.PID, c.act.Port, "Can't capture the page: "+c.err.Error())
			continue
		}
		cmp.AddImage(c.shot.PNG)
		if len(c.shot.Errors) > 0 {
			cmp.AddTerminal("Errors while "+c.act.Capture+" loaded:\n"+strings.Join(c.shot.Errors, "\n"), "")
		}
		t.ServerCaptured(c.act.PID, c.act.Port, "")
	}
}
