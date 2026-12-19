package daemon

import (
	"context"
	"sync"
	"time"
)

// checkoutLease is who works in each checkout: one git write, or the turns
// being admitted, never both. A turn holds it from its check until the
// chat's snapshot says it runs, and a write from before its idle check
// until git is done, so no turn starts between the two (web_git.go).
type checkoutLease struct {
	mu      sync.Mutex
	git     map[string]bool
	turns   map[string]int
	waiting map[string][]func() // turns that found a write, to retry after it
}

var leases checkoutLease

// paneAdmit is the longest a prompt typed into an agent's pane keeps its
// checkout from git writes when the agent's hook never says it works:
// sendStart, past which send takes the prompt as dropped too.
var paneAdmit = sendStart

// holdCheckout keeps the checkout lease a prompt typed into pane took
// until the agent's hook says it works (admitted) or paneAdmit passes.
// Callers hold d.mu.
func (d *Daemon) holdCheckout(pane string, release func()) {
	d.admitted(pane) // an earlier prompt's hold the agent never reported
	once := sync.OnceFunc(release)
	if d.mail.admit == nil {
		d.mail.admit = map[string]func(){}
	}
	d.mail.admit[pane] = once
	time.AfterFunc(paneAdmit, once)
}

// admitted ends pane's holdCheckout: its agent works, or it is gone.
// Callers hold d.mu.
func (d *Daemon) admitted(pane string) {
	if release := d.mail.admit[pane]; release != nil {
		delete(d.mail.admit, pane)
		release()
	}
}

// write takes checkout for a git write; false while another write or a
// turn's admission holds it.
func (l *checkoutLease) write(checkout string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.git[checkout] || l.turns[checkout] > 0 {
		return nil, false
	}
	if l.git == nil {
		l.git = map[string]bool{}
	}
	l.git[checkout] = true
	return func() {
		l.mu.Lock()
		delete(l.git, checkout)
		retry := l.waiting[checkout]
		delete(l.waiting, checkout)
		l.mu.Unlock()
		for _, f := range retry {
			go f() // why: f runs on a chat's loop, which may be waiting on this write's caller
		}
	}, true
}

// turn admits a turn in checkout; false while a git write holds it, and
// then retry runs once the write is done.
func (l *checkoutLease) turn(checkout string, retry func()) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.git[checkout] {
		if retry != nil {
			if l.waiting == nil {
				l.waiting = map[string][]func(){}
			}
			l.waiting[checkout] = append(l.waiting[checkout], retry)
		}
		return nil, false
	}
	if l.turns == nil {
		l.turns = map[string]int{}
	}
	l.turns[checkout]++
	return func() {
		l.mu.Lock()
		if l.turns[checkout]--; l.turns[checkout] <= 0 {
			delete(l.turns, checkout)
		}
		l.mu.Unlock()
	}, true
}

// chatCheckout is the checkout of c's tab, as checkoutOf has it.
func (d *Daemon) chatCheckout(ctx context.Context, c *chat) string {
	d.mu.Lock()
	dir := c.cfg.Cwd
	if w := d.workspace(c.cfg.Workspace); w != nil {
		dir = d.st.LivePath(*w)
	}
	d.mu.Unlock()
	return checkoutOf(ctx, dir)
}
