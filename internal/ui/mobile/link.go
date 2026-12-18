package mobile

import (
	"errors"
	"image"
	"io"
	"net/url"
	"strings"
	"time"

	"gioui.org/io/clipboard"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// errNoOpener is openURL's error when no app on the phone takes a link.
var errNoOpener = errors.New("no app opens this link")

// toastFor is how long a toast shows.
const toastFor = 3 * time.Second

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
	a.toast, a.toastUntil = msg, now.Add(toastFor)
	if a.w != nil {
		a.w.Invalidate()
	}
}

// drawToast draws the toast, if one shows, as a pill near the window's
// bottom, over everything.
func (a *App) drawToast(gtx C) {
	if a.toast == "" {
		return
	}
	if !gtx.Now.Before(a.toastUntil) {
		a.toast = ""
		return
	}
	gtx.Execute(op.InvalidateCmd{At: a.toastUntil})
	th := a.th
	maxW := gtx.Constraints.Max.X - 2*gtx.Dp(24)
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(max(0, maxW-2*gtx.Dp(16)), gtx.Constraints.Max.Y)}
	d := label(g, th, th.UIFont, th.Sp(theme.Small), th.Fg, 3, a.toast)
	call := m.Stop()
	pad := image.Pt(gtx.Dp(16), gtx.Dp(10))
	size := d.Size.Add(pad.Mul(2))
	at := image.Pt((gtx.Constraints.Max.X-size.X)/2, gtx.Constraints.Max.Y-size.Y-gtx.Dp(96))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	rect := image.Rectangle{Max: size}
	paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(rect, size.Y/2).Op(gtx.Ops))
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	semantic.LabelOp(a.toast).Add(gtx.Ops)
	defer op.Offset(pad).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}
