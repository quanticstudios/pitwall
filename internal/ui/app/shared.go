package app

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"regexp"
	"strings"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Shared sessions (docs/remote.md): a session whose tabs are on this
// machine and on [[hosts]] with window = true. Each tab and its panes are
// on one host. A remote pane gets a tag with its host's name hanging from
// its top border and, focused, a ring in the host's color.

// hostColor is host's color, Primary for this machine.
func (u *ui) hostColor(host string) color.NRGBA {
	return sidebar.HostColor(u.th, u.hosts, host)
}

// machineRank is the place of tab id's machine in the window's hosts,
// this machine 0, as the sidebar orders a shared session.
func (u *ui) machineRank(id string) int {
	h := u.hostOf(id)
	for i, hi := range u.hosts {
		if hi.Name == h {
			return i
		}
	}
	return len(u.hosts)
}

// hostDown reports whether host is another machine that is not connected.
func (u *ui) hostDown(host string) bool { return sidebar.HostDown(u.hosts, host) }

// onHost is how the window shows host: the color of its tag text on solid,
// its solid fill, and its tint.
func (u *ui) onHost(host string, down bool) (on, solid, tint color.NRGBA) {
	c := u.hostColor(host)
	if down {
		c = u.th.Red
	}
	solid = u.th.Readable(c, u.th.TermBg)
	on = u.th.TermBg
	if theme.Contrast(on, solid) < theme.Contrast(color.NRGBA{R: 255, G: 255, B: 255, A: 255}, solid) {
		on = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	}
	return on, solid, theme.Mix(u.th.TermBg, c, 0.14)
}

// tagPad is the room a remote pane's tag takes above its terminal: a
// row and a half.
func tagPad(cell image.Point) int { return cell.Y * 3 / 2 }

// remoteTag draws pane id's host tag at the top right of frame, and its
// details while the pointer is on it.
func (u *ui) remoteTag(gtx gl.Context, st *model.State, p *paneUI, id, host string, frame image.Rectangle, lit, down bool) {
	th := u.th
	on, solid, tint := u.onHost(host, down)
	label := host
	if down {
		label += " offline"
	}
	fg, bg := solid, tint
	if lit {
		fg, bg = on, solid
	}
	txt, ts := textCall(gtx, th, th.MonoFont, th.Sp(theme.Small), fg, label)
	is, gap, padX, h := gtx.Dp(11), gtx.Dp(4), gtx.Dp(7), gtx.Dp(19)
	w := padX + is + gap + ts.X + padX
	at := image.Pt(frame.Max.X-gtx.Dp(14)-w, frame.Min.Y)
	r := image.Rectangle{Min: at, Max: at.Add(image.Pt(w, h))}
	rad := gtx.Dp(5)
	paint.FillShape(gtx.Ops, bg, clip.RRect{Rect: r, SE: rad, SW: rad}.Op(gtx.Ops))
	o := op.Offset(image.Pt(at.X+padX, at.Y+(h-is)/2)).Push(gtx.Ops)
	sidebar.Icon(gtx, "server", is, fg)
	o.Pop()
	o = op.Offset(image.Pt(at.X+padX+is+gap, at.Y+(h-ts.Y)/2)).Push(gtx.Ops)
	txt.Add(gtx.Ops)
	o.Pop()
	hovered := p.tag.Update(gtx.Source)
	cl := clip.Rect(r).Push(gtx.Ops)
	p.tag.Add(gtx.Ops)
	cl.Pop()
	if hovered {
		u.tagTip(gtx, st, id, host, image.Pt(r.Max.X, r.Max.Y+gtx.Dp(6)), down)
	}
}

// tagRows are the details a host tag shows: the ssh destination, then
// the pane's folder and the latency, or while the host is down the error,
// the next try and when the screen is from.
func tagRows(h sidebar.HostInfo, folder string, down bool, now time.Time) [][2]string {
	rows := [][2]string{{"ssh", cmp.Or(h.SSH, h.Name)}}
	if !down {
		lat := "measuring"
		if h.Latency > 0 {
			lat = sidebar.Latency(h.Latency)
		}
		return append(rows, [2]string{"folder", folder}, [2]string{"latency", lat})
	}
	rows = append(rows, [2]string{"error", cmp.Or(errLine(h.Note), "disconnected")})
	if !h.Retry.IsZero() {
		rows = append(rows, [2]string{"retry", "in " + retryIn(h.Retry, now)})
	} else {
		rows = append(rows, [2]string{"retry", "now"})
	}
	if !h.Since.IsZero() {
		rows = append(rows, [2]string{"screen", "from " + h.Since.Format("15:04")})
	}
	return rows
}

// errLine is a link note's error, without the "Trying again in" tail.
func errLine(note string) string {
	note, _, _ = strings.Cut(note, "\n")
	if i := strings.Index(note, ". Trying again in"); i >= 0 {
		note = note[:i]
	}
	if strings.HasSuffix(note, "…") {
		return ""
	}
	return note
}

// retryIn is how long until at, in whole seconds, at least 1s.
func retryIn(at, now time.Time) string {
	return fmt.Sprintf("%ds", max(1, int(at.Sub(now).Round(time.Second).Seconds())))
}

// tagTip draws a tag's details under its right edge at.
func (u *ui) tagTip(gtx gl.Context, st *model.State, pane, host string, at image.Point, down bool) {
	th := u.th
	h, _ := sidebar.FindHost(u.hosts, host)
	folder := ""
	if pn := findPane(st, pane); pn != nil {
		folder = pn.Cwd
	}
	rows := tagRows(h, folder, down, gtx.Now)
	if down {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second)})
	}
	type cell struct {
		c  op.CallOp
		sz image.Point
	}
	var ks, vs []cell
	kw, vw, rh := 0, 0, 0
	for _, r := range rows {
		vc := th.Fg
		if r[0] == "error" {
			vc = th.Readable(th.Red, th.SurfaceElevated)
		}
		k, ksz := textCall(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, r[0])
		v, vsz := textCall(gtx, th, th.MonoFont, th.Sp(theme.Small), vc, r[1])
		ks, vs = append(ks, cell{k, ksz}), append(vs, cell{v, vsz})
		kw, vw, rh = max(kw, ksz.X), max(vw, vsz.X), max(rh, ksz.Y, vsz.Y)
	}
	pad, colGap, rowGap := gtx.Dp(10), gtx.Dp(14), gtx.Dp(3)
	box := image.Pt(2*pad+kw+colGap+vw, 2*gtx.Dp(8)+len(rows)*rh+(len(rows)-1)*rowGap)
	defer op.Offset(image.Pt(at.X-box.X, at.Y)).Push(gtx.Ops).Pop()
	kit.Surface(gtx, image.Rectangle{Max: box}, gtx.Dp(theme.RadiusPopover), kit.Floating, th.BorderSubtle, th.SurfaceElevated)
	y := gtx.Dp(8)
	for i := range rows {
		o := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
		ks[i].c.Add(gtx.Ops)
		o.Pop()
		o = op.Offset(image.Pt(pad+kw+colGap, y)).Push(gtx.Ops)
		vs[i].c.Add(gtx.Ops)
		o.Pop()
		y += rh + rowGap
	}
}

// drawOffline is the line over a down host's focused pane: typing is off,
// the screen is the last one the window had, and Retry now tries at once.
func (u *ui) drawOffline(gtx gl.Context, p *paneUI, host string, frame image.Rectangle) {
	th := u.th
	if p.retry.Clicked(gtx) {
		if l, ok := u.b.(Linker); ok {
			l.Reconnect()
		}
	}
	h, _ := sidebar.FindHost(u.hosts, host)
	m := op.Record(gtx.Ops)
	bd := kit.Button(gtx, th, &p.retry, kit.Secondary, kit.Small, "Retry now")
	btn := m.Stop()
	is, gap := gtx.Dp(14), gtx.Dp(8)
	side := gtx.Dp(12)
	box := image.Rect(frame.Min.X+side, 0, frame.Max.X-side, 0)
	if box.Dx() < bd.Size.X+2*gap {
		return // not even the button fits
	}
	// A narrow split says it in fewer words, then drops the icon, so the
	// pane never ignores typing without saying why.
	line, icon := fitOffline(host, func(text string, icon bool) bool {
		w := bd.Size.X + 2*gap + gtx.Dp(6)
		if text != "" {
			_, s := textCall(gtx, th, semibold(th.UIFont), th.Sp(theme.Body), th.Fg, text)
			w += s.X + gap
		}
		if icon {
			w += is + gap
		}
		return w <= box.Dx()
	})
	if !icon {
		is = 0
	}
	bold, bs := textCall(gtx, th, semibold(th.UIFont), th.Sp(theme.Body), th.Fg, line)
	dim := ""
	if !h.Since.IsZero() {
		dim = "Screen from " + h.Since.Format("15:04") + "."
	}
	if h.Login != nil {
		dim = h.Login.Reason + "."
	}
	dimc, ds := textCall(gtx, th, th.UIFont, th.Sp(theme.Body), th.Muted, dim)
	hgt := max(bs.Y, bd.Size.Y) + 2*gtx.Dp(6)
	box.Max.Y = frame.Max.Y - side
	box.Min.Y = box.Max.Y - hgt
	defer op.Offset(box.Min).Push(gtx.Ops).Pop()
	sz := box.Size()
	kit.Surface(gtx, image.Rectangle{Max: sz}, gtx.Dp(theme.RadiusPopover), kit.Floating, th.BorderSubtle, th.SurfaceElevated)
	// why: presses on the line must not reach the terminal under it.
	area := clip.Rect{Max: sz}.Push(gtx.Ops)
	event.Op(gtx.Ops, &p.offBox)
	area.Pop()
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &p.offBox, Kinds: pointer.Press}); !ok {
			break
		}
	}
	x := gtx.Dp(12)
	if icon {
		o := op.Offset(image.Pt(x, (sz.Y-is)/2)).Push(gtx.Ops)
		sidebar.Icon(gtx, "server", is, th.Readable(th.Red, th.SurfaceElevated))
		o.Pop()
		x += is + gap
	}
	o := op.Offset(image.Pt(x, (sz.Y-bs.Y)/2)).Push(gtx.Ops)
	bold.Add(gtx.Ops)
	o.Pop()
	x += bs.X + gap
	if x+ds.X+gap+bd.Size.X+gtx.Dp(6) <= sz.X {
		o = op.Offset(image.Pt(x, (sz.Y-ds.Y)/2)).Push(gtx.Ops)
		dimc.Add(gtx.Ops)
		o.Pop()
	}
	o = op.Offset(image.Pt(sz.X-bd.Size.X-gtx.Dp(6), (sz.Y-bd.Size.Y)/2)).Push(gtx.Ops)
	btn.Add(gtx.Ops)
	o.Pop()
}

// fitOffline is the offline line's words and whether its icon shows: the
// longest of them that fits says fits, then the shortest without the
// icon, then none, leaving only the Retry button.
func fitOffline(host string, fits func(text string, icon bool) bool) (string, bool) {
	for _, t := range []string{"Typing is off until " + host + " reconnects.", host + " is offline.", "Offline"} {
		if fits(t, true) {
			return t, true
		}
	}
	if fits("Offline", false) {
		return "Offline", false
	}
	return "", false
}

// pasteAskWindow is how long after focus moves to a pane of another host
// a paste of several lines into it asks first.
const pasteAskWindow = 15 * time.Second

// pasteAsks reports whether a paste of text into pane, on host, asks
// first: it has more than one line, pane is on another machine, and focus
// came to pane from a pane of another host within pasteAskWindow.
func pasteAsks(text, host, pane string, moved hostMove, now time.Time) bool {
	lines := strings.Contains(strings.TrimRight(text, "\r\n"), "\n")
	return lines && host != "" && moved.pane == pane && now.Sub(moved.at) < pasteAskWindow
}

// hostMove is the last time focus moved to a pane on another host than
// the pane it left.
type hostMove struct {
	pane string
	at   time.Time
}

// noteFocus records a focus move between hosts, for pasteAsks.
func (u *ui) noteFocus(now time.Time) {
	f := cmp.Or(u.nav.peek, u.nav.focused()) // a peek's pane takes the keys
	if f == "" || f == u.lastFocus {
		return
	}
	if u.lastFocus != "" && u.hostOf(f) != u.hostOf(u.lastFocus) {
		u.moved = hostMove{pane: f, at: now}
	}
	u.lastFocus = f
}

// pasteBody is the dialog that asks before a paste goes to another host.
func (u *ui) pasteBody(gtx gl.Context) gl.Dimensions {
	th := u.th
	host := u.hostOf(u.modal.ws)
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, "Paste into a pane on "+host+"?")
		}),
		gl.Rigid(gl.Spacer{Height: 12}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Muted, "Focus just moved here from another machine. The text has several lines, and each line may run as a command on "+host+".")
		}),
		gl.Rigid(gl.Spacer{Height: 24}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return u.buttons(gtx, "Cancel", "Paste on "+host, kit.Primary)
		}),
	)
}

// setHostColor keeps host's color in config.toml's [host_colors] and applies
// it immediately.
func (u *ui) setHostColor(host, color string) {
	if u.cfg.Path == "" || !bareKey.MatchString(host) {
		return // ponytail: a host name that is not a bare TOML key keeps its palette color
	}
	if color == "" {
		delete(u.cfg.HostColors, host)
	} else {
		if u.cfg.HostColors == nil {
			u.cfg.HostColors = map[string]string{}
		}
		u.cfg.HostColors[host] = color
	}
	path := u.cfg.Path
	u.writeConfig("host color", func() error {
		if color == "" {
			return config.RemoveKey(path, "host_colors", host)
		}
		return config.SetKey(path, "host_colors", host, config.Quote(color))
	})
}

// bareKey matches the names TOML takes as keys without quotes.
var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
