package daemon

import "github.com/quanticstudios/pitwall/internal/proto"

// Pages a command in a pane opens (proto.OpenPage) live here from the
// command's request to the window's answer, in memory alone: a URL can hold
// a login code, so none goes in the state or a log.

// pageAsk is a page that waits for its window's answer.
type pageAsk struct {
	pane        string
	cli, window *client
}

// openPage is proto.OpenPage from client c, a command in m.Pane. Of the
// windows that draw the pane the one used last gets it. When that one is on
// this machine, or there is none, the command opens the page itself, as it
// would without pitwall.
func (d *Daemon) openPage(c *client, m proto.OpenPage) {
	if err := proto.CheckPageURL(m.URL); err != nil {
		c.queue(proto.Error{Message: "open page: " + err.Error()})
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var to *client
	for w := range d.clients {
		if w.view[m.Pane] && (to == nil || w.used > to.used) {
			to = w
		}
	}
	if to == nil || !to.pages {
		c.queue(proto.PageOpened{Pane: m.Pane, Here: true})
		return
	}
	for _, a := range d.pages {
		if a.window == to {
			c.queue(proto.PageOpened{Pane: m.Pane, Why: "another page waits for an answer"})
			return
		}
	}
	m.ID = newID()
	if d.pages == nil {
		d.pages = map[string]pageAsk{}
	}
	d.pages[m.ID] = pageAsk{pane: m.Pane, cli: c, window: to}
	to.queue(m)
}

// pageOpened is proto.PageOpened from window c, for a page it was asked
// for.
func (d *Daemon) pageOpened(c *client, m proto.PageOpened) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.pages[m.ID]; ok && a.window == c {
		delete(d.pages, m.ID)
		a.cli.queue(m)
	}
}

// dropPages ends the pages of client c as it disconnects: a command's page
// is taken back from its window, and a window's is left to its command.
func (d *Daemon) dropPages(c *client) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, a := range d.pages {
		switch c {
		case a.cli:
			a.window.queue(proto.PageOpened{Pane: a.pane, ID: id})
		case a.window:
			a.cli.queue(proto.PageOpened{Pane: a.pane, ID: id, Here: true})
		default:
			continue
		}
		delete(d.pages, id)
	}
}

// use marks window c the one used last. Callers hold d.mu.
func (d *Daemon) use(c *client) {
	d.useSeq++
	c.used = d.useSeq
}
