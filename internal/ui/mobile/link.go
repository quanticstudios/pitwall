package mobile

import (
	"errors"
	"image"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/font"
	"gioui.org/io/clipboard"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// errNoOpener is openURL's error when no app on the phone takes a link.
var errNoOpener = errors.New("no app opens this link")

// toastFor is how long a toast shows, and toastLong a note of over
// toastShort characters, which takes longer to read.
const (
	toastFor   = 2200 * time.Millisecond
	toastLong  = 4 * time.Second
	toastShort = 60
)

// toastMotion is how a toast comes: up from under its place, and in.
type toastMotion struct{ rise, fade anim.Spring }

// webLink reports whether link is one another app may open: a web page
// with a host, or a mail address. Any other scheme, an intent: link
// among them, is only ever copied.
func webLink(link string) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	}
	return false
}

// openLink opens a web or mail link in the app that views it, a browser
// for a web page. With none, or for any other link, it copies the link
// and says so.
func (a *App) openLink(gtx C, link string) {
	if webLink(link) && openURL(link) == nil {
		return
	}
	gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(link))})
	msg := "Copied the link."
	if webLink(link) {
		msg = "Copied the link: no app on this phone opens it."
	}
	a.showToast(gtx.Now, msg)
}

func (a *App) showToast(now time.Time, msg string) {
	if now.IsZero() {
		now = time.Now()
	}
	m := &a.toastMove
	if out, _ := anim.Progress(a.toastUntil, now, fadeFor); a.toast == "" || !now.Before(a.toastUntil) && out == 1 {
		*m = toastMotion{}
	} else if now.After(a.toastUntil) {
		m.fade.Rest(1 - out) // caught on its way out: back in from there
	}
	m.rise.Go(now, 1, anim.Quick)
	m.fade.Go(now, 1, anim.Quick)
	show := toastFor
	if utf8.RuneCountInString(msg) > toastShort {
		show = toastLong
	}
	a.toast, a.toastUntil = msg, now.Add(show)
	if a.w != nil {
		a.w.Invalidate()
	}
}

// drawToast draws the toast, if one shows, over everything, just above what
// the screen docks at the window's bottom.
func (a *App) drawToast(gtx C) {
	if a.toast == "" {
		return
	}
	alpha := a.toastMove.fade.Get(gtx)
	if gtx.Now.Before(a.toastUntil) {
		gtx.Execute(op.InvalidateCmd{At: a.toastUntil})
	} else {
		out := anim.At(gtx, a.toastUntil, fadeFor)
		if out == 1 {
			a.toast = ""
			return
		}
		alpha *= 1 - out
	}
	th := a.th
	pad := layout.Inset{Top: 10, Bottom: 10, Left: 16, Right: 16}
	// A copy worked; the other notes are errors, which get no check.
	done := strings.HasPrefix(a.toast, "Copied")
	if done {
		pad.Left = 12
	}
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(max(0, gtx.Constraints.Max.X-2*gtx.Dp(24)), gtx.Constraints.Max.Y)}
	d := pad.Layout(g, func(gtx C) D {
		var kids []layout.FlexChild
		if done {
			kids = append(kids, layout.Rigid(func(gtx C) D { return sidebar.Icon(gtx, "check", gtx.Dp(17), th.Green) }),
				layout.Rigid(layout.Spacer{Width: 8}.Layout))
		}
		kids = append(kids, layout.Rigid(func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, font.Medium), 14, th.Fg, 3, a.toast)
		}))
		return midFlex(gtx, kids...)
	})
	call := m.Stop()
	dock := a.dockH
	if a.chat != nil {
		dock = a.chat.dockH
	}
	bottom := gtx.Dp(84)
	if dock > 0 {
		bottom = dock + gtx.Dp(12)
	}
	at := image.Pt((gtx.Constraints.Max.X-d.Size.X)/2, gtx.Constraints.Max.Y-bottom-d.Size.Y)
	at.Y += int(float32(gtx.Dp(14)) * (1 - a.toastMove.rise.Get(gtx)))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer paint.PushOpacity(gtx.Ops, alpha).Pop()
	rect := image.Rectangle{Max: d.Size}
	r := min(gtx.Dp(20), d.Size.Y/2)
	kit.Shadow(gtx, rect, r, kit.Floating)
	paint.FillShape(gtx.Ops, th.HoverElevated, clip.UniformRRect(rect, r).Op(gtx.Ops))
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	semantic.LabelOp(a.toast).Add(gtx.Ops)
	call.Add(gtx.Ops)
}
