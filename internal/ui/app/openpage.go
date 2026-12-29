package app

import (
	"cmp"
	"image"
	"log"
	neturl "net/url"
	"strconv"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Pager is optionally implemented by a Backend whose panes run on another
// machine, where a command can ask for a page to open here.
type Pager interface {
	// TakePages returns the pages that came in since the last call.
	TakePages() []HostPage
}

// HostPage is a proto.OpenPage from Host, or a proto.PageOpened that takes
// one back. A nil Msg withdraws any page from a disconnected host.
// Host is "" for the machine of a pitwall --host window.
type HostPage struct {
	Host string
	Msg  any
}

// pageEvery is how often a host may open a page or bring up its dialog.
const pageEvery = 3 * time.Second

// pageAsk is the page that waits for an answer, one at a time. Once shown
// the dialog is about it.
type pageAsk struct {
	host  string
	msg   proto.OpenPage
	shown bool
}

// hostPages takes the pages other hosts ask for: by the host's remembered
// answer, else through the dialog once no other one shows. A dialog closed
// without an answer denies. It reports whether it opened or closed the
// dialog, which needs a new frame.
//
// invariant: a page's URL comes from another machine and can hold a login
// code. It is not opened before Allow, and not logged.
func (u *ui) hostPages(st *model.State, now time.Time) bool {
	if u.page.shown && u.modal.kind != modalOpenPage {
		u.settlePage(false, "denied", now)
	}
	changed := false
	if b, ok := u.b.(Pager); ok {
		for _, p := range b.TakePages() {
			host := cmp.Or(p.Host, Host)
			if m, ok := p.Msg.(proto.OpenPage); ok {
				u.takePage(st, host, m, now)
				continue
			}
			if host != u.page.host {
				continue
			}
			if m, ok := p.Msg.(proto.PageOpened); p.Msg == nil || ok && u.page.msg.ID == m.ID {
				if u.page.shown {
					u.modal.close()
					u.recordPage(now)
					changed = true
				}
				u.page = pageAsk{}
			}
		}
	}
	if u.page.host != "" && !u.page.shown && u.modal.kind == modalNone {
		u.modal.open(modalOpenPage, "")
		u.page.shown = true
		changed = true
	}
	return changed
}

// takePage opens m from host, refuses it, or keeps it for the dialog.
func (u *ui) takePage(st *model.State, host string, m proto.OpenPage, now time.Time) {
	refuse := func(why string) { u.send(proto.PageOpened{Pane: m.Pane, ID: m.ID, Why: why}) }
	if err := proto.CheckPageURL(m.URL); err != nil {
		refuse(err.Error())
		return
	}
	answer := u.cfg.HostPages[host]
	switch {
	case host == "" || u.hostOf(m.Pane) != host: // a localhost page would open here, not there
		refuse("the pane is not on that host")
	case answer == "deny":
		refuse("denied")
	case u.page.host != "":
		refuse("another page waits for an answer")
	case now.Sub(u.pageAt[host]) < pageEvery:
		refuse("too many pages in a short time")
	default:
		u.page = pageAsk{host: host, msg: m}
		if answer == "allow" {
			u.openPage(st, now)
		}
	}
}

// openPage opens the waiting page as a click on its link does.
func (u *ui) openPage(st *model.State, now time.Time) {
	wsID, m := "", u.page.msg
	if p := findPane(st, m.Pane); p != nil {
		wsID = p.WorkspaceID
	}
	if linkOpener(u.prepareRemoteURL(st, wsID, m.Pane, m.URL)) != nil {
		log.Printf("a page from %s did not open", u.page.host) // why: the error can quote the URL
		u.settlePage(false, "no browser opened it there", now)
		return
	}
	u.settlePage(true, "", now)
}

func (u *ui) recordPage(now time.Time) {
	if u.pageAt == nil {
		u.pageAt = map[string]time.Time{}
	}
	u.pageAt[u.page.host] = now
}

// settlePage answers the waiting page's command.
func (u *ui) settlePage(opened bool, why string, now time.Time) {
	u.recordPage(now)
	m := u.page.msg
	u.page = pageAsk{}
	u.send(proto.PageOpened{Pane: m.Pane, ID: m.ID, Opened: opened, Why: why})
}

// pageEvents answers the page dialog, as clipboardEvents does its own.
func (u *ui) pageEvents(gtx gl.Context, st *model.State) {
	m := &u.modal
	for m.check.Clicked(gtx) {
		m.remember = !m.remember
	}
	if allow, deny := m.ok.Clicked(gtx), m.cancel.Clicked(gtx); allow || deny {
		// A withdrawal queued before this click takes precedence over Allow.
		if u.hostPages(st, gtx.Now) {
			gtx.Execute(op.InvalidateCmd{})
			return
		}
		u.answerPage(st, allow, gtx.Now)
	}
}

// answerPage closes the page dialog with Allow or Deny.
func (u *ui) answerPage(st *model.State, allow bool, now time.Time) {
	if u.modal.remember {
		u.rememberPages(u.page.host, allow)
	}
	u.modal.close()
	if allow {
		u.openPage(st, now)
	} else {
		u.settlePage(false, "denied", now)
	}
}

// rememberPages keeps host's answer in config.toml's [host_pages].
func (u *ui) rememberPages(host string, allow bool) {
	u.rememberHost("host_pages", &u.cfg.HostPages, host, allow)
}

// shownURL is raw with its control, direction and non-ASCII characters
// spelled out, so it cannot look like another URL.
func shownURL(raw string) string {
	q := strconv.QuoteToASCII(raw)
	return q[1 : len(q)-1]
}

// pageBody is the dialog that asks before a program on another host opens
// a page in this machine's browser.
func (u *ui) pageBody(gtx gl.Context) gl.Dimensions {
	th, p := u.th, u.page
	site := ""
	if parsed, err := neturl.Parse(p.msg.URL); err == nil {
		site = shownURL(parsed.Hostname())
	}
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, p.host+" wants to open a page")
		}),
		gl.Rigid(gl.Spacer{Height: 12}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Muted, "A program in a pane on "+p.host+" asks for this page on "+site+". Allow opens it in this machine's browser.")
		}),
		gl.Rigid(gl.Spacer{Height: 8}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			gtx.Constraints.Min = image.Point{}
			return widget.Label{}.Layout(gtx, th.Shaper, th.MonoFont, th.Sp(theme.Small), shownURL(p.msg.URL), colorCall(gtx, th.Fg))
		}),
		gl.Rigid(gl.Spacer{Height: 12}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return u.checkbox(gtx, &u.modal.check, u.modal.remember, "Remember for "+p.host, "Change it in Settings, Terminal, Machines.")
		}),
		gl.Rigid(gl.Spacer{Height: 24}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return u.buttons(gtx, "Deny", "Allow", kit.Primary)
		}),
	)
}
