package daemon

import (
	"errors"
	"os"

	"github.com/quanticstudios/pitwall/internal/agent"
)

// notUser is why process pid, on the other end of a connection of kind, may
// not do what only the user may, "" when it may. Every agent runs in a
// pane or behind a chat, so a window whose process descends from either, or
// from the daemon that started them, is an agent's. A caller it cannot place
// is refused.
//
// why: like the guard, a seatbelt and not a sandbox. An agent runs as the
// user, so one set on it can still leave its process tree, write a paired
// device's file, or call gh itself.
func (d *Daemon) notUser(kind string, pid int) string {
	if kind != "gui" {
		return "only a pitwall window or your phone can do that"
	}
	const inside = "only you can do that, from a pitwall window that was not started inside a pitwall tab, or from your phone"
	const unknown = "pitwall cannot tell who is asking; use your phone"
	if pid <= 0 {
		return unknown
	}
	d.mu.Lock()
	var ids []string
	var fgs []foregrounder
	for _, p := range d.st.Panes {
		ids = append(ids, p.ID)
		if f, ok := d.panes[p.ID].(foregrounder); ok {
			fgs = append(fgs, f)
		}
	}
	for _, c := range d.st.Closed {
		ids = append(ids, c.Pane.ID)
	}
	var chats []*chat
	for id, c := range d.chats {
		ids, chats = append(ids, id), append(chats, c)
	}
	d.mu.Unlock()
	if startedIn(pid, ids) {
		return inside
	}
	// After an upgrade hands the panes over they are no longer the daemon's
	// children, so each pane's session leader counts as well.
	agents := map[int]bool{}
	if len(fgs) > 0 {
		procs, err := procTable()
		// Windows has no table of sessions, and hands no panes over.
		if err != nil && !errors.Is(err, errors.ErrUnsupported) {
			return unknown
		}
		for _, f := range fgs {
			if fg := f.Foreground(); fg > 0 {
				agents[fg], agents[procs[fg].SID] = true, true
			}
		}
	}
	for _, c := range chats {
		agents[c.pid()] = true
	}
	delete(agents, 0)
	delete(agents, 1)
	self := os.Getpid()
	seen := map[int]bool{}
	for p := pid; ; {
		// Codex's shared app-server outlives the pane that started it.
		if agents[p] || agent.Identify(commOf(p), procExe(p)) != "" {
			return inside
		}
		up, group := treeParent(p)
		switch {
		case up == self:
			return inside
		case up <= 0 && group <= 0:
			return unknown
		case up <= 1:
			return ""
		case seen[up]: // a pid reused into a loop
			return unknown
		}
		seen[up] = true
		p = up
	}
}
