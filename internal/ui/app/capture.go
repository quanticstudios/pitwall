package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/devshot"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
)

// captureTimeout bounds one Capture to chat: the browser's start, the
// page's load and the shot.
const captureTimeout = 15 * time.Second

// capturePage shoots a page; a var for tests.
var capturePage = devshot.Capture

// captures are the Servers view's captures that finished, for the chats
// that asked, taken on the UI goroutine.
type captures struct {
	mu   sync.Mutex
	done []captureDone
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
func (u *ui) startCapture(chat string, act panel.ServerAction, url string) {
	invalidate := u.invalidateFn()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), captureTimeout)
		defer cancel()
		res := captureDone{chat: chat, act: act}
		res.shot, res.err = capturePage(ctx, url)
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
// tells t's Servers view how each went.
func (u *ui) takeCaptures(chat string, cmp *chatin.Composer, t *panel.Transcript) {
	u.captures.mu.Lock()
	var mine []captureDone
	rest := u.captures.done[:0]
	for _, c := range u.captures.done {
		if c.chat == chat {
			mine = append(mine, c)
		} else {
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
