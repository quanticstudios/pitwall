package app

import (
	"errors"
	"image"
	"image/color"
	"log"
	"strings"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// LinkState is the state of the window's daemon connection.
type LinkState int

const (
	LinkUp   LinkState = iota
	LinkDown           // lost; the backend tries again with backoff
	// LinkRestart: the daemon speaks another proto.Version. The window asks
	// before restarting it, since that stops every program in a pane.
	LinkRestart
	// LinkStale: a newer pitwall restarted the daemon; the window reopens
	// itself on the binary installed now.
	LinkStale
)

// Link is a Linker's connection state.
type Link struct {
	State LinkState
	Note  string // the dialog's second line: progress, or why a try failed
	Epoch int    // counts connections made; a new one gets sizes and the session again
	Level int    // the daemon's proto.Level
	Build string // the daemon's version, empty below Level 25
	// RTT is the last measured round trip to the daemon, 0 before one.
	RTT time.Duration
	// Retry is, while down, when the next try starts; zero while one runs.
	Retry time.Time
	// Since is when the last connection was lost, zero before any was.
	Since time.Time
	// Login is set while down because ssh waits on a person.
	Login *sidebar.Login
}

// Linker is optionally implemented by a Backend whose daemon connection can
// be lost or refused.
type Linker interface {
	Link() Link
	Reconnect() // try again now
	Restart()   // LinkRestart: replace the daemon with this version's
}

// link is the backend's connection state, LinkUp at this proto.Level
// without a Linker.
func (u *ui) link() Link {
	if l, ok := u.b.(Linker); ok {
		return l.Link()
	}
	return Link{Level: proto.Level}
}

// syncLink starts over on a new connection, which may be to a new daemon:
// every pane's size and the shown session are sent again.
func (u *ui) syncLink(l Link) {
	if l.Epoch == u.epoch {
		return
	}
	u.epoch = l.Epoch
	if u.pal.search {
		u.all.sent = "" // resend an open search to the replacement connection
	}
	for _, p := range u.panes {
		p.sentCols, p.sentRows, p.sentCell = 0, 0, image.Point{}
	}
	u.showSent = ""
}

// layoutLink draws the dialog for a connection that is not up, over the
// whole window, and runs its buttons.
func (u *ui) layoutLink(gtx gl.Context, st *model.State, l Link) {
	lk, _ := u.b.(Linker)
	if l.State == LinkUp || lk == nil {
		return
	}
	if l.State == LinkStale && !u.relaunchTried {
		u.relaunchTried = true
		name := ""
		if s := st.Session(u.nav.session); s != nil {
			name = s.Name
		}
		err := errors.New("no session to reopen on")
		if Relaunch != nil && name != "" {
			err = Relaunch(name, u.nav.workspace)
		}
		if err == nil {
			log.Printf("the daemon is newer than this window; reopened it")
			u.relaunched = true
			return
		}
		log.Printf("reopen on a newer daemon: %q; asking to restart it instead", err)
	}
	for u.linkOK.Clicked(gtx) {
		if l.State == LinkDown {
			lk.Reconnect()
		} else {
			lk.Restart()
		}
	}
	for u.linkLogin.Clicked(gtx) {
		if l.Login != nil {
			openLink(l.Login.URL)
		}
	}
	for u.linkLater.Clicked(gtx) {
		u.quit = true
	}
	// The dialog holds the keys: Enter tries again while down; a restart,
	// which can stop programs, takes a click.
	for {
		ev, ok := gtx.Event(key.FocusFilter{Target: &u.linkBackdrop}, key.Filter{Focus: &u.linkBackdrop, Name: key.NameReturn}, key.Filter{Focus: &u.linkBackdrop, Name: key.NameEnter},
			key.Filter{Focus: &u.linkBackdrop, Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press && e.Name != key.NameEscape && l.State == LinkDown {
			lk.Reconnect()
		}
	}
	for u.linkCopy.Clicked(gtx) {
		if l.Login != nil {
			u.copyText(gtx, l.Login.Command, image.Rectangle{Max: gtx.Constraints.Max})
		}
	}
	if !gtx.Focused(&u.linkBackdrop) && focusedOf(gtx, &u.linkOK, &u.linkLater, &u.linkLogin, &u.linkCopy) == nil {
		gtx.Execute(key.FocusCmd{Tag: &u.linkBackdrop})
	}

	th := u.th
	title, body, ok, later := "Disconnected from pitwall's background service.", "", "Reconnect", ""
	okKind := kit.Primary
	if l.State != LinkDown {
		v := "pitwall"
		if Version != "" {
			v += " " + Version
		}
		title = v + " needs to restart its background service."
		body = "Restarting hands every pane to it with its program still running; if that fails, programs in panes stop and agents resume. Later closes this window and leaves everything running."
		ok, later = "Restart now", "Later"
		okKind = kit.Danger
	}

	// Like the modal: a dimmed window that takes every press, and a card.
	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, scrim(th, 1), clip.Rect{Max: size}.Op())
	bg := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, &u.linkBackdrop)
	bg.Pop()
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &u.linkBackdrop, Kinds: pointer.Press}); !ok {
			break
		}
	}
	kids := []gl.FlexChild{
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, title)
		}),
	}
	note, login := l.Note, l.Login
	if l.State != LinkDown {
		login = nil
	}
	if login != nil && strings.HasPrefix(note, login.Reason) {
		note = login.Reason + ". Run in a shell:" // the command goes on its own line
	}
	add := func(w gl.Widget) {
		kids = append(kids, gl.Rigid(gl.Spacer{Height: 8}.Layout), gl.Rigid(w))
	}
	for _, line := range []struct {
		text string
		c    color.NRGBA
	}{{body, th.Muted}, {note, th.Muted}} {
		if line.text != "" {
			add(func(gtx gl.Context) gl.Dimensions {
				return para(gtx, th, th.UIFont, th.Sp(theme.Large), line.c, line.text)
			})
		}
	}
	if login != nil {
		add(func(gtx gl.Context) gl.Dimensions {
			return gl.Flex{Alignment: gl.Middle}.Layout(gtx,
				gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
					return para(gtx, th, th.MonoFont, th.Sp(theme.Body), th.Fg, login.Command)
				}),
				gl.Rigid(gl.Spacer{Width: 8}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return kit.Button(gtx, th, &u.linkCopy, kit.Secondary, kit.Small, "Copy")
				}))
		})
		if login.URL != "" {
			add(func(gtx gl.Context) gl.Dimensions {
				return kit.Clickable(gtx, &u.linkLogin, func(gtx gl.Context) gl.Dimensions {
					return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Readable(th.Blue, th.SurfaceElevated), login.URL)
				})
			})
		}
	}
	kids = append(kids, gl.Rigid(gl.Spacer{Height: 20}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		return u.buttonPair(gtx, &u.linkLater, &u.linkOK, later, ok, okKind)
	}))
	u.card(gtx, &u.linkBackdrop, time.Time{}, func(gtx gl.Context) gl.Dimensions {
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	})
}

// ConnLost is a Send error meaning the connection to the daemon is gone.
// The window leaves it to the disconnected dialog: a notice would repeat
// it, and outlive the reconnect.
type ConnLost struct{ Err error }

func (c ConnLost) Error() string { return c.Err.Error() }
func (c ConnLost) Unwrap() error { return c.Err }
