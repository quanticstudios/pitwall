package app

import (
	"image"
	"math"
	"slices"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// markSeen clears Unseen on the focused pane's activity in st while the
// window has focus and shows the panes, and tells the daemon once per
// activity. Clearing it here too keeps the ring and the sidebar from
// flashing during the round trip. It also tells the daemon whenever the
// pane shown that way changes, "" for none, so a bell there stays quiet.
// The settings page, the board, the fleet view and the monitor (covered
// or not), the review view and the reader hide the panes; a peek's pane shows over
// all of them.
func (u *ui) markSeen(st *model.State) {
	f := u.nav.focused()
	if w := findWorkspace(st, u.nav.workspace); f == "" && w != nil && w.Chat != "" {
		f = w.Chat // a chat tab shows its chat, whose activity has the chat's id
	}
	if !u.winFocused || u.settings.Shown() || u.boardOn || u.fleetShown() || u.mon.on || u.review.on || u.reader.On() {
		f = ""
	}
	if u.nav.peek != "" && u.winFocused {
		f = u.nav.peek // what the window shows on top
	}
	see := f != u.focusSent
	u.seenLocal = seenKey{}
	if i := slices.IndexFunc(st.Activities, func(a model.Activity) bool { return f != "" && a.PaneID == f && a.Unseen }); i >= 0 {
		st.Activities = slices.Clone(st.Activities) // the backend's slice is shared
		st.Activities[i].Unseen = false
		u.seenLocal = seenKey{f, st.Activities[i].UpdatedAt}
		if u.seeSent == nil {
			u.seeSent = map[string]time.Time{}
		}
		if at := st.Activities[i].UpdatedAt; !u.seeSent[f].Equal(at) {
			u.seeSent[f] = at
			see = true
		}
	}
	if see && u.send(proto.SeePane{Pane: f}) {
		u.focusSent = f
	}
}

// seenKey is an activity by its pane and UpdatedAt.
type seenKey struct {
	pane string
	at   time.Time
}

// writeClipboard puts the text of an OSC 52 write on the clipboard, once
// per write, unless [terminal] osc52 is off. A write from a pane on another
// machine follows the host's [host_clipboard] answer, and waits for one in
// a dialog when there is none, so a program there cannot silently change
// what you paste here.
func (u *ui) writeClipboard(gtx gl.Context, c model.Clipboard) {
	if c.Seq != u.clipSeq {
		u.clipSeq = c.Seq
		if host, cur := u.clipHost(c); c.Text != "" && u.cfg.OSC52 && cur {
			if host == "" {
				putClipboard(gtx, c.Text)
			} else {
				u.clipAsk = clipAsk{host, c.Text} // a newer write replaces one waiting
			}
		}
	}
	u.askClipboard(gtx)
}

// ring is when a pane's attention ring appeared, for its arrival pulse.
type ring struct {
	updated time.Time // the activity's UpdatedAt
	at      time.Time // the frame it was first drawn in
}

// ringPulse is one beat of the arrival pulse; it beats twice.
const ringPulse = 600 * time.Millisecond

// ringWidth is the ring's width in dp, since after it appeared: 2dp
// steady, swelling to 4dp and back twice first unless motion is reduced.
func ringWidth(since time.Duration) float32 {
	if since < 0 || since >= 2*ringPulse || anim.Reduced() {
		return 2
	}
	return 2 + 2*float32(math.Sin(math.Pi*float64(since%ringPulse)/float64(ringPulse)))
}

// attentionRing outlines frame in the state color of a, an unseen
// activity: stronger than the focus border, with a short pulse when it
// arrives. A focused pane keeps a 1dp primary line inside the ring.
func (u *ui) attentionRing(gtx gl.Context, id string, a model.Activity, frame image.Rectangle, sole, focused bool) {
	if u.rings == nil {
		u.rings = map[string]ring{}
	}
	r := u.rings[id]
	if !r.updated.Equal(a.UpdatedAt) {
		r = ring{a.UpdatedAt, gtx.Now}
		u.rings[id] = r
	}
	since := gtx.Now.Sub(r.at)
	if since < 2*ringPulse && !anim.Reduced() {
		gtx.Execute(op.InvalidateCmd{})
	}
	w := float32(gtx.Dp(1)) * ringWidth(since)
	rr := 0
	if !sole {
		rr = gtx.Dp(10)
	}
	// The stroke is centred on the frame's edge and clipped to the frame,
	// so its inner half, w wide, shows.
	defer clip.UniformRRect(frame, rr).Push(gtx.Ops).Pop()
	path := clip.UniformRRect(frame, rr).Path(gtx.Ops)
	paint.FillShape(gtx.Ops, sidebar.StateColor(u.th, a.State), clip.Stroke{Path: path, Width: 2 * w}.Op())
	if focused {
		in, line := int(w+0.5), gtx.Dp(1)
		inner := clip.UniformRRect(frame.Inset(in), max(rr-in, 0)).Path(gtx.Ops)
		paint.FillShape(gtx.Ops, u.th.Primary, clip.Stroke{Path: inner, Width: float32(2 * line)}.Op())
	}
}
