package daemon

import (
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/progstatus"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// noticeInterval is the least time between two OSC notifications a pane
// shows; one that comes sooner waits, and only the latest waiting one is
// shown. Tests shorten it.
var noticeInterval = time.Second

// attention is what the daemon keeps per pane for Activity.Unseen and OSC
// notifications. Guarded by d.mu.
type attention struct {
	seen    time.Time        // when a GUI last showed the pane focused
	notice  *model.Activity  // the pane's OSC notification, until seen or replaced
	last    time.Time        // when the last notification was shown
	pending *vt.Notification // the latest one noticeInterval holds back
}

// attnOf returns the pane's record, making it. Callers hold d.mu.
func (d *Daemon) attnOf(id string) *attention {
	if d.attn == nil {
		d.attn = map[string]*attention{}
	}
	a := d.attn[id]
	if a == nil {
		a = &attention{}
		d.attn[id] = a
	}
	return a
}

// bellInterval is the least time between two bells of a pane that reach
// the daemon; the ones between are dropped. Tests shorten it.
var bellInterval = time.Second

// clipKeep is how long states carry an OSC 52 write's text, for GUIs to
// pick it up; later states carry only its Seq.
const clipKeep = 5 * time.Second

// notifyingVT wraps newVT so the emulator of pane id reports OSC
// notifications, bells and OSC 52 clipboard writes to the daemon.
func (d *Daemon) notifyingVT(id string, newVT vt.NewFunc) vt.NewFunc {
	if newVT == nil {
		return nil
	}
	return func(cols, rows int, reply io.Writer) vt.Emulator {
		e := newVT(cols, rows, reply)
		// why: the emulator calls these under the pane's lock, and d.mu
		// is taken before pane locks elsewhere.
		if s, ok := e.(interface{ SetNotifyFunc(func(vt.Notification)) }); ok {
			s.SetNotifyFunc(func(n vt.Notification) { go d.notice(id, n) })
		}
		if s, ok := e.(interface{ SetBellFunc(func()) }); ok {
			var last time.Time // guarded by the pane's lock
			s.SetBellFunc(func() {
				if now := time.Now(); now.Sub(last) >= bellInterval {
					last = now
					go d.bell(id)
				}
			})
		}
		if s, ok := e.(interface{ SetScrollback(int) }); ok && d.o.Scrollback != nil {
			s.SetScrollback(d.o.Scrollback())
		}
		if s, ok := e.(interface{ SetGraphics(bool) }); ok && d.o.Graphics != nil {
			s.SetGraphics(d.o.Graphics())
		}
		if s, ok := e.(interface {
			SetProgramStatusFunc(func(progstatus.Report))
		}); ok {
			s.SetProgramStatusFunc(func(r progstatus.Report) {
				seq := d.progSeq.Add(1) // the order they arrived in, whichever goroutine runs first
				go d.programFromVT(id, r, seq)
			})
		}
		if s, ok := e.(interface{ SetClipboardFunc(func(string)) }); ok {
			s.SetClipboardFunc(func(text string) {
				seq := d.clipSeq.Add(1) // the order they arrived in, whichever goroutine runs first
				go d.setClipboard(seq, text)
			})
		}
		return e
	}
}

// bell raises pane id's attention for a BEL, as an OSC notification
// does, unless the config turns bells off or a GUI shows the pane focused.
// A pane whose agent already needs you keeps its activity: the hooks say
// more than a bell.
func (d *Daemon) bell(id string) {
	if d.o.Bell != nil && !d.o.Bell() {
		return
	}
	d.mu.Lock()
	quiet := d.shownFocused(id)
	if i := d.activityIndex(id); i >= 0 && model.NeedsYou(d.st.Activities[i].State) {
		quiet = true
	}
	d.mu.Unlock()
	if !quiet {
		d.notice(id, vt.Notification{Body: "Bell"})
	}
}

// shownFocused reports whether a GUI shows pane id focused in a focused
// window. Callers hold d.mu.
func (d *Daemon) shownFocused(id string) bool {
	for c := range d.clients {
		if c.focus == id {
			return true
		}
	}
	return false
}

// setClipboard makes text, the OSC 52 write numbered seq, the clipboard
// GUIs write, unless a later write got there first.
func (d *Daemon) setClipboard(seq uint64, text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || seq <= d.clip.Seq {
		return
	}
	d.clip, d.clipAt = model.Clipboard{Seq: seq, Text: text}, time.Now()
	d.changed()
}

// fileStamp changes when the file at path does, "" when it cannot be read.
func fileStamp(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprint(fi.ModTime().UnixNano(), fi.Size(), fi.Mode())
}

// stampCache keeps one value per key until the key's stamp changes.
type stampCache[T any] struct {
	mu sync.Mutex
	m  map[string]stamped[T]
}

type stamped[T any] struct {
	stamp string
	v     T
}

// get is the value kept for key, or read's when stamp is new. Calls for
// one cache run one at a time.
func (c *stampCache[T]) get(key, stamp string, read func() T) T {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.m[key]; ok && s.stamp == stamp {
		return s.v
	}
	v := read()
	if c.m == nil {
		c.m = map[string]stamped[T]{}
	}
	c.m[key] = stamped[T]{stamp, v}
	return v
}

// setting reads one value of the config at path with get, again only
// when the file changed.
func setting[T any](path string, get func(config.Settings) T) func() T {
	var mu sync.Mutex
	stamp := "-" // no file stamps this way, so the first call reads
	var v T
	return func() T {
		mu.Lock()
		defer mu.Unlock()
		if st := fileStamp(path); st != stamp {
			stamp = st
			s, _ := config.LoadFile(path)
			v = get(s)
		}
		return v
	}
}

// remoteSetting is the config's [remote] table, parsed again only when the
// file changed: the phone and tailscale loops read it every remoteCheck.
// Each caller gets its own allow lists, as config.LoadRemote gave it.
func remoteSetting() func() config.RemoteSettings {
	get := setting(config.Path(), func(s config.Settings) config.RemoteSettings { return s.Remote })
	return func() config.RemoteSettings {
		r := get()
		r.Tailscale.AllowUsers, r.Tailscale.AllowTags = slices.Clone(r.Tailscale.AllowUsers), slices.Clone(r.Tailscale.AllowTags)
		return r
	}
}

// notice shows an OSC notification from pane id as an awaiting-input
// activity with the text as its Detail.
// ponytail: one goroutine per notification, so two in one PTY read may land
// in either order; a per-pane queue if that ever matters.
func (d *Daemon) notice(id string, n vt.Notification) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.panes[id] == nil {
		return
	}
	a := d.attnOf(id)
	if wait := time.Until(a.last.Add(noticeInterval)); wait > 0 {
		if a.pending == nil {
			time.AfterFunc(wait, func() { d.flushNotice(id) })
		}
		a.pending = &n
		return
	}
	d.showNotice(id, a, n)
}

func (d *Daemon) flushNotice(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.attn[id]
	if d.closing || a == nil || a.pending == nil {
		return
	}
	n := *a.pending
	a.pending = nil
	d.showNotice(id, a, n)
}

// showNotice records n as the pane's notification. Callers hold d.mu.
func (d *Daemon) showNotice(id string, a *attention, n vt.Notification) {
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id })
	if i < 0 {
		return
	}
	p := d.st.Panes[i]
	prov := p.Provider
	if prov == "" {
		prov = model.ProviderTerminal
	}
	detail := n.Body
	switch {
	case n.Body == "":
		detail = n.Title
	case n.Title != "":
		detail = n.Title + ": " + n.Body
	}
	detail = logs.Redact(detail) // it shows in the sidebar and desktop notifications
	now := time.Now()
	a.last = now
	a.notice = &model.Activity{PaneID: id, WorkspaceID: p.WorkspaceID, Provider: prov,
		State: model.StateAwaitingInput, Detail: detail, UpdatedAt: now, Notice: true}
	if w := d.workspace(p.WorkspaceID); w != nil {
		w.UpdatedAt = now
	}
	d.changed()
}

// seePane marks pane id seen: a GUI shows it focused in a focused window.
func (d *Daemon) seePane(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seePaneLocked(id)
	return nil
}

func (d *Daemon) seePaneLocked(id string) {
	if d.panes[id] == nil && !d.isChat(id) {
		return // closed while the GUI looked at it
	}
	d.touchWorker(id)
	if ws, _, _, _ := d.agentOf(id); d.workspace(ws) != nil {
		// Strictly after every other stamp: Windows' clock ticks coarsely, and
		// a tie would put two quick focus changes in the agent switcher's
		// order by chance.
		at := time.Now()
		for _, w := range d.st.Workspaces {
			if !at.After(w.FocusedAt) {
				at = w.FocusedAt.Add(time.Nanosecond)
			}
		}
		d.workspace(ws).FocusedAt = at
	}
	a := d.attnOf(id)
	a.seen, a.notice = time.Now(), nil
	d.changed()
}

// pruneNotices drops each notification that a newer activity of its pane
// replaced. Callers hold d.mu.
func (d *Daemon) pruneNotices() {
	for id, a := range d.attn {
		if i := d.activityIndex(id); a.notice != nil && i >= 0 && d.st.Activities[i].UpdatedAt.After(a.notice.UpdatedAt) {
			a.notice = nil
		}
	}
}

// attended is st.Activities as clients see them: a pane's program status
// where no agent owns the pane (programActivity), its OSC notification in
// place of its activity, Unseen set on each needs-you activity that
// changed since its pane was last seen, Resumes on each a usage limit
// stopped, QuietSince on each working one whose screen stays still, and
// Repeats on each working one that keeps failing the same way.
// Callers hold d.mu.
func (d *Daemon) attended() []model.Activity {
	out := slices.Clone(d.st.Activities)
	for _, p := range d.st.Panes {
		i := slices.IndexFunc(out, func(x model.Activity) bool { return x.PaneID == p.ID })
		var cur *model.Activity
		if i >= 0 {
			cur = &out[i]
		}
		switch a, ok := programActivity(p, cur); {
		case !ok:
		case i >= 0:
			out[i] = a
		default:
			out = append(out, a)
		}
	}
	for _, p := range d.st.Panes {
		a := d.attn[p.ID]
		if a == nil || a.notice == nil {
			continue
		}
		if i := slices.IndexFunc(out, func(x model.Activity) bool { return x.PaneID == p.ID }); i >= 0 {
			out[i] = *a.notice
		} else {
			out = append(out, *a.notice)
		}
	}
	out = d.formActivities(out)
	for i := range out {
		var seen time.Time
		if a := d.attn[out[i].PaneID]; a != nil {
			seen = a.seen
		}
		out[i].Unseen = model.NeedsYou(out[i].State) && out[i].UpdatedAt.After(seen)
		out[i].Resumes = time.Time{}
		if stoppedState(out[i].State) {
			if _, _, ok := agent.UsageLimit(out[i].Detail, time.Now()); ok {
				if pi := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == out[i].PaneID }); pi >= 0 {
					out[i].AutoContinues = d.claudeContinues(d.st.Panes[pi])
				}
			}
		}
		if r := d.pendingResume(out[i].PaneID); r != nil {
			out[i].Resumes = r.at
		}
		if q := d.quiet[out[i].PaneID]; q != nil && q.shown && out[i].State == model.StateWorking {
			out[i].QuietSince = q.since
		}
		// A handoff snapshot can contain the previous daemon's projection.
		out[i].Repeats, out[i].Repeating = 0, ""
		if r := d.repeats[out[i].PaneID]; r.n >= repeatAfter && out[i].State == model.StateWorking {
			out[i].Repeats, out[i].Repeating = r.n, r.sig
		}
	}
	return out
}
