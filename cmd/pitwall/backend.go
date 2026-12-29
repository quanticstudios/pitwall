//go:build !nogui

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/app"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// backend is app.Backend over a daemon connection. When the connection is
// lost it keeps the last state on screen and connects again through redial.
type backend struct {
	changed chan struct{}
	// stale is set by notify: the state or link may have changed since a
	// multi last merged them. A frame's wake leaves it unset.
	stale atomic.Bool
	focus chan proto.FocusSession
	retry chan struct{} // Reconnect cuts the wait before the next try short

	// redial connects as dialOrStart does; nil leaves a lost connection
	// lost. name is the session the window was opened on, -s's.
	redial func(session string, restart bool) (*proto.Conn, proto.StateMsg, error)
	name   string
	// guest is a host of a window that shows several: connecting does not
	// pick the window's session, which this machine's backend does.
	guest bool

	mu        sync.Mutex
	session   string // the session the window shows, from SessionShow
	state     model.State
	frames    map[string]proto.Frame
	cmds      []proto.CommandResult
	fleetMsgs []proto.FleetMessagesResult
	found     map[string]proto.SearchResult // per pane, the reply to its last Search
	allID     uint64
	all       []proto.SearchAllResult              // unconsumed batches of the current session search
	tree      proto.WorktreeInfo                   // the reply to the last WorktreeQuery, cleared when one is sent
	texts     map[string]proto.TextResult          // per pane, a Text reply not yet taken
	icons     map[string]*proto.FaviconResult      // per folder, the daemon's FaviconResult, nil while it is out
	avatars   map[string]*proto.AgentAvatarResult  // per avatar hash, the daemon's AgentAvatarResult, nil while it is out
	wsImgs    map[wsImageKey]*wsImgState           // per workspace image key, in-flight state and buffered reply
	pastes    map[string]proto.PasteImageResult    // per pane, a PasteImage reply not yet taken
	sends     map[string]proto.SendResult          // per pane, a SendResult not yet taken
	pages     []app.HostPage                       // pages the host asks for or takes back, not yet taken by the window
	imgs      images                               // the images frames place
	moves     []proto.FocusDir                     // not yet taken by the window
	ssID      uint64                               // the last Skillshare's ID
	fileID    uint64                               // the last ReadFile's ID
	files     map[uint64]chan proto.ReadFileResult // ReadFile calls waiting for their replies
	ssWaits   map[uint64]*ssWait                   // Skillshare calls waiting for their replies
	chats     map[string]*chatCache                // the transcripts of the chats on screen, by id
	chatReq   map[string][]any                     // per chat, the Chat* requests waiting for their replies, oldest first
	chatOut   map[string][]chatin.Result           // per chat, the answers to the window's requests, not yet taken
	handOut   []chatin.Result                      // the answers to MoveToWorktree and ChatHandoff the window shows itself, not yet taken
	// asides are, per chat, the side questions answered and not yet taken.
	asides map[string][]proto.ChatAsideResult
	// secrets are, per chat, the SecretSave answers not yet taken.
	secrets map[string][]proto.SecretSaved
	// rewinds is the daemon's answers to ChatRewindCheck, per chat, not
	// taken yet.
	rewinds map[string][]proto.ChatRewindFiles
	// finds are, per chat, the newest find result not yet taken.
	finds map[string]proto.ChatFindResult
	// suggests is each chat's latest suggested next prompt; stops, per
	// tab, the ServerStop answers not yet taken.
	suggests map[string]proto.ChatSuggestResult
	stops    map[string][]proto.ServerStopResult
	// mon is the daemon's latest MonitorSample and monAt when it came. It
	// stays across a reconnect, for the view's stale state.
	mon      proto.MonitorSample
	monAt    time.Time
	link     app.Link
	hasState bool      // true once a daemon StateMsg snapshot has been stored in state
	dialing  bool      // a dial loop runs
	pingAt   time.Time // when ping sent a Sync whose StateMsg has not come, zero for none
	// view is the panes the last proto.View named, and waits a channel
	// per pane added to it, closed when its first frame comes.
	view      map[string]bool
	live      map[string]bool // the panes of view asked for at the live screen (View.Live)
	waits     map[string]chan struct{}
	syncWaits []chan struct{} // closed on the next StateMsg after sendSync's proto.Sync

	// Send queues for sendLoop, so a daemon busy in a slow request never
	// blocks the window: a few hundred small frames fill a unix socket.
	// conn, done and outWake belong to one connection; attach replaces them.
	outMu   sync.Mutex
	conn    *proto.Conn
	done    chan struct{} // closed by fail
	outWake chan struct{}
	out     []any
	outErr  error     // the error that ended the connection
	backed  time.Time // when the queue went past backedUp, zero when it is not
	peak    int       // the longest queue since then
}

// wsImageKey keys an in-flight or ready WorkspaceImageResult on backend.
type wsImageKey struct {
	ws, path string
	maxWidth int
}

// wsImgState tracks in-flight and buffered WorkspaceImage replies for one key.
type wsImgState struct {
	inFlight int                         // requests sent on the current connection without a reply yet
	waiting  bool                        // a caller is polling for a reply
	wantMod  int64                       // caller's cached ModTime; 0 means caller needs full image bytes
	res      *proto.WorkspaceImageResult // ready reply for caller
}

func (s *wsImgState) accepts(m proto.WorkspaceImageResult) bool {
	return !m.Unchanged || (s.wantMod != 0 && m.ModTime == s.wantMod)
}

// errNotConnected is Send's error before the first connection.
var errNotConnected = errors.New("not connected to the daemon")

// errOlderDaemon is Send's error for a message type the daemon's
// proto.Level predates; nothing is sent.
var errOlderDaemon = errors.New("the daemon is older than this window")

// newBackend queues a FocusSession for the window's first session, and the
// tab $PITWALL_ATTACH names. With c nil it starts disconnected.
func newBackend(c *proto.Conn, session string) *backend {
	b := &backend{conn: c, changed: make(chan struct{}, 1), focus: make(chan proto.FocusSession, 1), retry: make(chan struct{}, 1),
		frames: map[string]proto.Frame{}, view: map[string]bool{}, waits: map[string]chan struct{}{}, found: map[string]proto.SearchResult{}, texts: map[string]proto.TextResult{}, icons: map[string]*proto.FaviconResult{}, avatars: map[string]*proto.AgentAvatarResult{}, wsImgs: map[wsImageKey]*wsImgState{}, pastes: map[string]proto.PasteImageResult{}, sends: map[string]proto.SendResult{}, chatReq: map[string][]any{}, chatOut: map[string][]chatin.Result{}, outWake: make(chan struct{}, 1), done: make(chan struct{})}
	if c == nil {
		b.outErr = errNotConnected
		close(b.done)
	} else {
		b.link.Epoch = 1
	}
	if f := (proto.FocusSession{WorkspaceID: os.Getenv("PITWALL_ATTACH"), SessionID: session}); f != (proto.FocusSession{}) {
		b.focus <- f
	}
	return b
}

var (
	_ app.Focuser         = (*backend)(nil)
	_ app.Linker          = (*backend)(nil)
	_ app.Finder          = (*backend)(nil)
	_ app.Worktreer       = (*backend)(nil)
	_ app.Texter          = (*backend)(nil)
	_ app.Viewer          = (*backend)(nil)
	_ app.Chatter         = (*backend)(nil)
	_ app.Monitorer       = (*backend)(nil)
	_ app.Imager          = (*backend)(nil)
	_ app.Iconer          = (*backend)(nil)
	_ app.Avatarer        = (*backend)(nil)
	_ app.WorkspaceImager = (*backend)(nil)
	_ app.FileReader      = (*backend)(nil)
	_ app.SendReporter    = (*backend)(nil)
	_ app.Pager           = (*backend)(nil)
	_ app.Snapshotter     = (*backend)(nil)
	_ app.ChatRedrawer    = (*backend)(nil)
)

// ChatRedraw implements app.ChatRedrawer. A subscribed chat's pushes wake
// the window; it is drawn within chatShown only so chatIdle keeps it.
func (b *backend) ChatRedraw(id string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if c := b.chats[id]; c != nil && c.sub && !c.stale && b.link.Level >= proto.SubscribeLevel {
		return chatShown / 2
	}
	return app.ChatPoll
}

func (b *backend) State() model.State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

func (b *backend) snapshot() (model.State, app.Link, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ready := b.link.State == app.LinkUp && b.link.Epoch > 0 &&
		(b.hasState || b.state.Version > 0 || b.state.Daemon != "" ||
			len(b.state.Sessions) > 0 || len(b.state.Workspaces) > 0 || len(b.state.Projects) > 0)
	return b.state, b.link, ready
}

// Snapshot implements app.Snapshotter.
func (b *backend) Snapshot() (model.State, []string) {
	st, _, ready := b.snapshot()
	if !ready {
		return st, nil
	}
	return st, []string{app.Host}
}

// Frame implements app.Backend. A daemon of proto.View's Level sends
// frames of the panes the window draws alone, so a pane missing from the
// last View is added to it, and Frame waits up to frameWait for its
// current frame rather than draw a stale or empty one.
func (b *backend) Frame(pane string) (vt.Grid, vt.Modes, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.link.Level >= proto.Since(proto.View{}) && !b.view[pane] && slices.ContainsFunc(b.state.Panes, func(p model.Pane) bool { return p.ID == pane }) {
		b.view[pane] = true
		wait := make(chan struct{})
		b.waits[pane] = wait
		v := b.viewMsg()
		b.mu.Unlock()
		b.Send(v)
		select {
		case <-wait:
		case <-time.After(frameWait):
		}
		b.mu.Lock()
	}
	f, ok := b.frames[pane]
	return f.Grid, f.Modes, ok
}

// frameWait bounds how long Frame holds the window for a pane's first
// frame: a local daemon answers in well under a millisecond.
const frameWait = 50 * time.Millisecond

// Show implements app.Viewer: the daemon stops sending frames of the panes
// in the view but not in panes, and sends those of live at the live screen.
// It adds none; Frame does.
func (b *backend) Show(panes, live []string) {
	b.mu.Lock()
	view, lv := map[string]bool{}, map[string]bool{}
	for _, id := range panes {
		if b.view[id] {
			view[id] = true
		}
	}
	for _, id := range live {
		if view[id] {
			lv[id] = true
		}
	}
	send := !maps.Equal(view, b.view) || !maps.Equal(lv, b.live)
	if send {
		b.view, b.live = view, lv
	}
	v := b.viewMsg()
	b.mu.Unlock()
	if send {
		b.Send(v)
	}
}

// viewMsg is the View of b.view and b.live. Callers hold b.mu.
func (b *backend) viewMsg() proto.View {
	v := proto.View{Panes: slices.Sorted(maps.Keys(b.view))}
	for _, id := range v.Panes {
		if b.live[id] {
			v.Live = append(v.Live, id)
		}
	}
	return v
}

// Send queues msg for sendLoop and returns at once; the error is the one
// that broke the connection, or errOlderDaemon. A SessionShow also tells the
// backend which session's frames redraw the window.
func (b *backend) Send(msg any) error {
	b.mu.Lock()
	if s, ok := msg.(proto.SearchAll); ok {
		b.allID, b.all = s.ID, nil
	}
	if s, ok := msg.(proto.SessionShow); ok {
		b.session = s.SessionID
	}
	if _, ok := msg.(proto.WorktreeQuery); ok {
		b.tree = proto.WorktreeInfo{}
	}
	level := b.link.Level
	// Older peers require both inbox values. Use the owning daemon's
	// latest state, which may be on another host in a shared window.
	if inbox, ok := msg.(proto.SetTabInbox); ok && inbox.Only != 0 && level < proto.InboxPatchLevel {
		if w := b.state.Workspace(inbox.WorkspaceID); w != nil {
			switch inbox.Only {
			case proto.InboxSettled:
				inbox.SnoozedUntil, inbox.Only = w.SnoozedUntil, 0
			case proto.InboxSnoozedUntil:
				inbox.Settled, inbox.Only = !w.Settled.IsZero(), 0
			}
			msg = inbox
		}
	}
	// why: a daemon below proto.Level 1 drops the connection on a message
	// type it does not know.
	if need := proto.Since(msg); need > level {
		b.mu.Unlock()
		return fmt.Errorf("%w: %T needs level %d, the daemon is at %d", errOlderDaemon, msg, need, level)
	}
	if id, ok := chatOf(msg); ok && (level >= proto.MovePreviewLevel || !sourced(msg)) {
		b.chatReq[id] = append(b.chatReq[id], msg)
	}
	b.mu.Unlock()
	b.outMu.Lock()
	if err := b.outErr; err != nil {
		b.outMu.Unlock()
		return app.ConnLost{Err: err}
	}
	b.out = enqueue(b.out, msg)
	if n := len(b.out); n > backedUp {
		if b.backed.IsZero() {
			b.backed = time.Now()
			log.Printf("send queue backed up: %d messages", n)
		}
		b.peak = max(b.peak, n)
	}
	wake := b.outWake
	b.outMu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
	return nil
}

// syncBarrier is queued in b.out by sendSync; sendLoop registers its channel
// and sends proto.Sync{} so recvLoop closes it once the daemon acknowledges
// all preceding messages.
type syncBarrier struct{ ch chan struct{} }

// sendSync queues msg followed by a proto.Sync{} barrier and waits up to wait
// for the daemon's StateMsg acknowledgement.
func (b *backend) sendSync(msg any, wait time.Duration) error {
	b.mu.Lock()
	level := b.link.Level
	if need := proto.Since(msg); need > level {
		b.mu.Unlock()
		return fmt.Errorf("%w: %T needs level %d, the daemon is at %d", errOlderDaemon, msg, need, level)
	}
	b.mu.Unlock()
	ch := make(chan struct{})
	b.outMu.Lock()
	if err := b.outErr; err != nil {
		b.outMu.Unlock()
		return app.ConnLost{Err: err}
	}
	b.out = append(enqueue(b.out, msg), syncBarrier{ch: ch})
	done, wake := b.done, b.outWake
	b.outMu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ch:
		return nil
	case <-done:
		return errors.New("daemon connection lost")
	case <-timer.C:
		return errors.New("timed out waiting for daemon acknowledgement")
	}
}

// sendLoop writes queued messages in order until the connection ends.
func (b *backend) sendLoop() {
	b.outMu.Lock()
	conn, done, wake := b.conn, b.done, b.outWake
	b.outMu.Unlock()
	if b.guest || app.Host != "" {
		b.Send(proto.PageWindow{}) // an older daemon gets none, and opens pages there
	}
	for {
		select {
		case <-done:
			return
		case <-wake:
		}
		for {
			b.outMu.Lock()
			if len(b.out) == 0 || b.conn != conn {
				b.outMu.Unlock()
				break
			}
			msg := b.out[0]
			b.out[0] = nil
			b.out = b.out[1:]
			if !b.backed.IsZero() && len(b.out) < backedUp/10 {
				log.Printf("send queue drained after %v, peak %d messages", time.Since(b.backed).Round(time.Millisecond), b.peak)
				b.backed, b.peak = time.Time{}, 0
			}
			b.outMu.Unlock()
			if sb, ok := msg.(syncBarrier); ok {
				b.mu.Lock()
				b.syncWaits = append(b.syncWaits, sb.ch)
				b.mu.Unlock()
				msg = proto.Sync{}
			}
			if err := conn.Send(msg); err != nil {
				b.fail(conn, err, 1)
				return
			}
		}
	}
}

// backedUp is the queue length the log notes, once until it is back under a
// tenth of that.
const backedUp = 1000

// fail ends conn on its first error: it closes it, so recvLoop ends, logs
// how many accepted messages were not sent, counting unsent ones the
// caller holds, makes later Sends return err, and starts reconnecting.
func (b *backend) fail(conn *proto.Conn, err error, unsent int) {
	b.outMu.Lock()
	if b.conn != conn || b.outErr != nil {
		b.outMu.Unlock()
		return
	}
	b.mu.Lock()
	b.outErr = err
	unsent += len(b.out)
	b.out = nil
	close(b.done)
	b.outMu.Unlock()
	b.link.Since, b.pingAt = time.Now(), time.Time{}
	// Discard unread requests, but keep the withdrawal across reconnects.
	b.pages = []app.HostPage{{}}
	for _, ch := range b.syncWaits {
		close(ch)
	}
	b.syncWaits = nil
	b.mu.Unlock()
	conn.Close()
	log.Printf("daemon connection lost: %q; %d queued messages not sent", err, unsent)
	b.setLink(app.LinkDown, "Reconnecting…")
	if b.redial != nil {
		b.startDialing(false)
	}
}

// startDialing runs dial unless it runs already.
func (b *backend) startDialing(restart bool) {
	b.mu.Lock()
	running := b.dialing
	b.dialing = true
	b.mu.Unlock()
	if !running {
		go b.dial(restart)
	}
}

// dial connects until it succeeds or finds a daemon of another
// proto.Version, waiting longer after each failure. With restart it first
// replaces a daemon of another Version.
func (b *backend) dial(restart bool) {
	wait := retryMin
	limit := retryMax
	if b.guest || app.Host != "" {
		limit = remoteRetryMax
	}
	wasOpen := false // the shared connection, when waitRetry last looked
	for {
		conn, initial, err := b.redial(b.sessionName(), restart)
		restart = false
		var refused incompatible
		switch {
		case err == nil:
			b.attach(conn, initial)
			return
		case errors.As(err, &refused):
			log.Printf("reconnect: %q", err)
			b.mu.Lock()
			b.dialing = false
			// A newer daemon means a newer pitwall restarted it: this window
			// reopens on the binary installed now.
			b.link.State, b.link.Note, b.link.Login = app.LinkRestart, "", nil
			if refused.version > proto.Version && b.link.Epoch > 0 {
				b.link.State = app.LinkStale
			}
			b.mu.Unlock()
			b.notify()
			return
		}
		delay, note := wait, fmt.Sprintf("%s. Trying again in %v.", err, wait.Round(time.Second/10))
		var ask *sidebar.Login
		var open func() bool
		var login *loginError
		if errors.As(err, &login) {
			// why: another try now would only print the same question; the
			// next comes when pitwall host login opens the shared
			// connection, on Retry now, or after loginWait.
			delay, open = loginWait, login.open
			note = fmt.Sprintf("%s. Run %s", login.reason, login.fix)
			ask = &sidebar.Login{Reason: login.reason, Command: login.fix, URL: login.url}
		} else {
			wait = min(2*wait, limit)
		}
		log.Printf("reconnect: %q; next try in %v", err, delay)
		b.mu.Lock()
		b.link.Retry, b.link.Login = time.Now().Add(delay), ask
		b.mu.Unlock()
		b.setLink(app.LinkDown, note)
		b.waitRetry(delay, open, &wasOpen)
		b.mu.Lock()
		b.link.Retry = time.Time{}
		b.mu.Unlock()
		b.setLink(app.LinkDown, "Reconnecting…")
	}
}

// loginWait is the wait between tries while ssh waits on a person, and
// loginPoll how often the shared connection is looked for meanwhile. Vars
// so tests do not wait them out.
var loginWait, loginPoll = 5 * time.Minute, 2 * time.Second

// waitRetry returns after delay, on Reconnect, or when open, if set, goes
// from false to true. why the change alone: a connection that stays up
// while tries still fail must not retry every poll.
func (b *backend) waitRetry(delay time.Duration, open func() bool, wasOpen *bool) {
	end := time.After(delay)
	var poll <-chan time.Time
	if open != nil {
		t := time.NewTicker(loginPoll)
		defer t.Stop()
		poll = t.C
	}
	for {
		select {
		case <-end:
			return
		case <-b.retry:
			return
		case <-poll:
			was := *wasOpen
			if *wasOpen = open(); *wasOpen && !was {
				return
			}
		}
	}
}

// attach makes conn the backend's connection, with initial's state.
func (b *backend) attach(conn *proto.Conn, initial proto.StateMsg) {
	b.outMu.Lock()
	b.conn, b.done, b.outWake, b.out, b.outErr = conn, make(chan struct{}), make(chan struct{}, 1), nil, nil
	b.outMu.Unlock()
	b.mu.Lock()
	b.state, b.hasState, b.frames, b.found = initial.State, true, map[string]proto.Frame{}, map[string]proto.SearchResult{}
	b.all, b.chats = nil, nil
	clear(b.chatReq) // the new connection answers none of them
	b.cmds = nil
	b.view, b.waits = map[string]bool{}, map[string]chan struct{}{} // the new daemon sends no frames before a View
	b.dialing = false
	maps.DeleteFunc(b.icons, func(_ string, r *proto.FaviconResult) bool { return r == nil }) // asked of the old connection: ask again
	maps.DeleteFunc(b.avatars, func(_ string, r *proto.AgentAvatarResult) bool { return r == nil })
	clear(b.wsImgs)
	b.imgs.forget()
	b.link = app.Link{Epoch: b.link.Epoch + 1, Level: initial.Level, Build: initial.Build, RTT: b.link.RTT}
	first := b.session == "" && !b.guest
	b.mu.Unlock()
	log.Printf("connected to the daemon")
	if first { // the window had nothing to show until now
		if s, _ := guiTarget(initial.State, b.name); s.ID != "" {
			b.pushFocus(proto.FocusSession{SessionID: s.ID})
		}
	}
	go b.recvLoop()
	go b.sendLoop()
	b.notify()
}

// sessionName is the name of the session the window shows, for a Hello.
func (b *backend) sessionName() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.state.Session(b.session); s != nil {
		return s.Name
	}
	return b.name
}

func (b *backend) setLink(state app.LinkState, note string) {
	b.mu.Lock()
	b.link.State, b.link.Note = state, note
	b.mu.Unlock()
	b.notify()
}

// Link implements app.Linker.
func (b *backend) Link() app.Link {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.link
}

// Reconnect implements app.Linker: the next try starts now.
func (b *backend) Reconnect() {
	select {
	case b.retry <- struct{}{}:
	default:
	}
}

// Restart implements app.Linker: replace the daemon of another Version.
func (b *backend) Restart() {
	if b.redial == nil {
		return
	}
	b.setLink(app.LinkDown, "Restarting pitwall's background service…")
	b.startDialing(true)
}

// ping measures the link's round trip: a Sync, answered with a StateMsg.
// ponytail: a state the daemon pushed meanwhile ends the measure early, so
// RTT can read low; good enough for a latency label.
func (b *backend) ping() {
	b.mu.Lock()
	if !b.pingAt.IsZero() && time.Since(b.pingAt) < time.Minute {
		b.mu.Unlock()
		return
	}
	b.pingAt = time.Now()
	b.mu.Unlock()
	if b.Send(proto.Sync{}) != nil {
		b.mu.Lock()
		b.pingAt = time.Time{}
		b.mu.Unlock()
	}
}

// notify wakes the window after a change a multi merges.
func (b *backend) notify() {
	b.stale.Store(true)
	b.wake()
}

// wake wakes the window to redraw, with nothing for a multi to merge.
func (b *backend) wake() {
	select {
	case b.changed <- struct{}{}:
	default:
	}
}

// pushFocus replaces any focus request the window has not taken yet.
func (b *backend) pushFocus(f proto.FocusSession) {
	// why: the window takes requests on another goroutine that can be busy
	// raising it; blocking here would stop every later state.
	select {
	case <-b.focus: // the newest request wins
	default:
	}
	select {
	case b.focus <- f:
	default:
	}
	b.notify()
}

// enqueue appends msg to q, except that a Resize for a pane with one
// queued replaces it in place: only the latest size matters. Nothing is
// dropped while the connection is up, and everything else keeps the order
// it was sent in.
func enqueue(q []any, msg any) []any {
	if r, ok := msg.(proto.Resize); ok {
		for i, m := range q {
			if o, ok := m.(proto.Resize); ok && o.Pane == r.Pane {
				q[i] = r
				return q
			}
		}
	}
	return append(q, msg)
}

func (b *backend) Changed() <-chan struct{}         { return b.changed }
func (b *backend) Focus() <-chan proto.FocusSession { return b.focus }

// recvLoop applies the connection's messages until it fails.
func (b *backend) recvLoop() {
	b.outMu.Lock()
	conn, done := b.conn, b.done
	b.outMu.Unlock()
	for {
		msg, err := conn.Recv()
		if err != nil {
			b.fail(conn, err, 0)
			return
		}
		if focus, ok := msg.(proto.FocusSession); ok {
			b.pushFocus(focus)
			continue
		}
		if r, ok := msg.(proto.SkillshareResult); ok {
			b.mu.Lock()
			step := b.takeSkillshare(r)
			b.mu.Unlock()
			if step != nil {
				step()
			}
			continue
		}
		b.mu.Lock()
		pane := "" // of a frame
		switch m := msg.(type) {
		case proto.StateMsg:
			b.state, b.hasState, b.link.Level, b.link.Build = m.State, true, m.Level, m.Build
			if len(b.syncWaits) > 0 {
				for _, ch := range b.syncWaits {
					close(ch)
				}
				b.syncWaits = nil
			}
			if !b.pingAt.IsZero() {
				b.link.RTT, b.pingAt = time.Since(b.pingAt), time.Time{}
			}
			live := map[string]bool{}
			for _, p := range m.State.Panes {
				live[p.ID] = true
			}
			for id := range b.frames {
				if !live[id] {
					delete(b.frames, id)
					delete(b.found, id)
					delete(b.texts, id)
					delete(b.sends, id)
				}
			}
		case proto.FocusDir:
			b.moves = append(b.moves, m)
		case proto.CommandResult:
			b.cmds = append(b.cmds, m)
		case proto.FleetMessagesResult:
			b.fleetMsgs = append(b.fleetMsgs, m)
		case proto.SearchResult:
			b.found[m.Pane] = m
		case proto.SearchAllResult:
			if m.ID == b.allID {
				b.all = append(b.all, m)
			}
		case proto.WorktreeInfo:
			b.tree = m
		case proto.TextResult:
			b.texts[m.Pane] = m
		case proto.PasteImageResult:
			b.pastes[m.Pane] = m
		case proto.SendResult:
			b.sends[m.Pane] = m
		case proto.OpenPage, proto.PageOpened:
			select {
			case <-done: // fail already withdrew this connection's pages
			default:
				if len(b.pages) < maxPages {
					b.pages = append(b.pages, app.HostPage{Msg: m})
				}
			}
		case proto.ImageResult:
			b.imgs.put(m.Image, b.keepImages)
			pane = m.Pane
		case proto.ChatDeltas:
			if !m.Push {
				b.chatReply(m.Chat) // a ChatRead's or ChatSubscribe's
			}
			if !b.chatTook(m) {
				b.mu.Unlock()
				continue
			}
		case proto.MonitorSample:
			b.mon, b.monAt = m, time.Now()
		case proto.LoadMsg:
			b.state.Load = m.Load // a load-only tick, in place of a StateMsg
		case proto.ChatResult:
			b.chatAnswered(m)
		case proto.ChatRewindFiles:
			if b.rewinds == nil {
				b.rewinds = map[string][]proto.ChatRewindFiles{}
			}
			b.rewinds[m.Chat] = append(b.rewinds[m.Chat], m)
		case proto.ChatAsideResult:
			if b.asides == nil {
				b.asides = map[string][]proto.ChatAsideResult{}
			}
			b.asides[m.Chat] = append(b.asides[m.Chat], m)
		case proto.SecretSaved:
			if b.secrets == nil {
				b.secrets = map[string][]proto.SecretSaved{}
			}
			b.secrets[m.Chat] = append(b.secrets[m.Chat], m)
		case proto.ChatFindResult:
			if b.finds == nil {
				b.finds = map[string]proto.ChatFindResult{}
			}
			b.finds[m.Chat] = m // an older one the window did not take is stale
		case proto.ChatSuggestResult:
			if b.suggests == nil {
				b.suggests = map[string]proto.ChatSuggestResult{}
			}
			b.suggests[m.Chat] = m
		case proto.ServerStopResult:
			if b.stops == nil {
				b.stops = map[string][]proto.ServerStopResult{}
			}
			b.stops[m.Workspace] = append(b.stops[m.Workspace], m)
		case proto.FaviconResult:
			b.icons[m.Dir] = &m
			if m.Root != "" {
				b.icons[m.Root] = &m // the root's own answer, too
			}
		case proto.AgentAvatarResult:
			b.avatars[m.Hash] = &m
		case proto.ReadFileResult:
			if ch := b.files[m.ID]; ch != nil {
				ch <- m // room for the one reply
				delete(b.files, m.ID)
			}
		case proto.WorkspaceImageResult:
			key := wsImageKey{m.Workspace, m.Path, m.MaxWidth}
			s := b.wsImgs[key]
			if s == nil {
				b.mu.Unlock()
				continue
			}
			if s.inFlight > 0 {
				s.inFlight--
			}
			if !s.waiting || !s.accepts(m) {
				if s.inFlight == 0 && s.res == nil {
					delete(b.wsImgs, key)
				}
				b.mu.Unlock()
				continue
			}
			s.res = &m
		case proto.Frame:
			b.frames[m.Pane] = m
			if w := b.waits[m.Pane]; w != nil {
				close(w)
				delete(b.waits, m.Pane)
			}
			pane = m.Pane
		case proto.FrameRows:
			// The daemon sends rows only after a whole frame of the pane.
			if f, ok := m.Apply(b.frames[m.Pane]); ok {
				b.frames[m.Pane] = f
			}
			pane = m.Pane
		}
		if pane != "" && !b.view[pane] && !shown(&b.state, b.session, pane) {
			// Kept for when its tab is shown; no redraw for it now. A pane
			// in the view, such as picture in picture's, redraws.
			b.mu.Unlock()
			continue
		}
		b.mu.Unlock()
		if _, ok := msg.(proto.StateMsg); ok {
			b.notify()
		} else {
			b.wake() // why: only a StateMsg changes what multi.merge reads
		}
	}
}

// Scroll implements app.Scroller from the pane's last frame.
func (b *backend) Scroll(pane string) (offset, max int, pushed uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := b.frames[pane]
	return f.ScrollOffset, f.ScrollMax, f.ScrollPushed
}

// TakeText implements app.Texter: the pane's TextResult, once.
func (b *backend) TakeText(pane string) (proto.TextResult, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.texts[pane]
	delete(b.texts, pane)
	return r, ok
}

// TakePasted implements app.Paster: the pane's PasteImageResult, once.
func (b *backend) TakePasted(pane string) (proto.PasteImageResult, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.pastes[pane]
	delete(b.pastes, pane)
	return r, ok
}

// TakeSendResult implements app.SendReporter: the pane's SendResult, once.
func (b *backend) TakeSendResult(pane string) (proto.SendResult, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.sends[pane]
	delete(b.sends, pane)
	return r, ok
}

// maxPages bounds what a host can pile up while the window draws no frame.
const maxPages = 64

// TakePages implements app.Pager.
func (b *backend) TakePages() []app.HostPage {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.pages
	b.pages = nil
	return p
}

// Favicon implements app.Iconer: dir's FaviconResult, asked for once a
// connection until it comes. A daemon below its Level never answers.
func (b *backend) Favicon(dir string) (proto.FaviconResult, bool) {
	b.mu.Lock()
	r, asked := b.icons[dir]
	if !asked {
		b.icons[dir] = nil
	}
	b.mu.Unlock()
	if r != nil {
		return *r, true
	}
	if !asked {
		b.Send(proto.Favicon{Dir: dir})
	}
	return proto.FaviconResult{}, false
}

// AgentAvatar implements app.Avatarer: hash's AgentAvatarResult, asked for
// once per connection until it arrives. A daemon below proto.FacesLevel
// answers immediately as empty so callers and multi-host fallback do not stall.
func (b *backend) AgentAvatar(hash string) (proto.AgentAvatarResult, bool) {
	if hash == "" {
		return proto.AgentAvatarResult{}, false
	}
	b.mu.Lock()
	if b.link.Level < proto.FacesLevel {
		b.mu.Unlock()
		return proto.AgentAvatarResult{}, true
	}
	if b.avatars == nil {
		b.avatars = map[string]*proto.AgentAvatarResult{}
	}
	r, asked := b.avatars[hash]
	if !asked {
		b.avatars[hash] = nil
	}
	b.mu.Unlock()
	if r != nil {
		return *r, true
	}
	if !asked {
		if err := b.Send(proto.AgentAvatar{Hash: hash}); err != nil {
			b.mu.Lock()
			if b.avatars[hash] == nil {
				delete(b.avatars, hash)
			}
			b.mu.Unlock()
			if errors.Is(err, errOlderDaemon) {
				return proto.AgentAvatarResult{}, true
			}
		}
	}
	return proto.AgentAvatarResult{}, false
}

// fileWait is how long ReadFile waits for the daemon's reply.
const fileWait = 30 * time.Second

// ReadFile implements app.FileReader.
func (b *backend) ReadFile(ctx context.Context, _, path string) ([]byte, error) {
	ch := make(chan proto.ReadFileResult, 1)
	b.mu.Lock()
	b.fileID++
	id := b.fileID
	if b.files == nil {
		b.files = map[uint64]chan proto.ReadFileResult{}
	}
	b.files[id] = ch
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.files, id)
		b.mu.Unlock()
	}()
	b.outMu.Lock()
	gone := b.done
	b.outMu.Unlock()
	if err := b.Send(proto.ReadFile{ID: id, Path: path}); errors.Is(err, errOlderDaemon) {
		return nil, errors.New("pitwall there is too old to send files, update it")
	} else if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, fileWait)
	defer cancel()
	select {
	case r := <-ch:
		if r.Err != "" {
			return nil, errors.New(r.Err)
		}
		return r.Data, nil
	case <-gone:
		return nil, errors.New("the connection was lost, try again")
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("no answer from pitwall there")
		}
		return nil, ctx.Err()
	}
}

// WorkspaceImage implements app.WorkspaceImager: asks the daemon once per
// connection until a reply arrives, then hands it over once so a reopened form
// or refreshed view reads updated files.
func (b *backend) WorkspaceImage(ws, path string, maxWidth int, modTime int64) (proto.WorkspaceImageResult, bool) {
	if ws == "" || path == "" {
		return proto.WorkspaceImageResult{Workspace: ws, Path: path, MaxWidth: maxWidth, Err: "invalid image path"}, true
	}
	key := wsImageKey{ws, path, maxWidth}
	b.mu.Lock()
	if b.link.Epoch > 0 && b.link.Level < proto.WorkspaceImageLevel {
		b.mu.Unlock()
		return proto.WorkspaceImageResult{Workspace: ws, Path: path, MaxWidth: maxWidth, Err: "daemon does not support remote images"}, true
	}
	if b.wsImgs == nil {
		b.wsImgs = map[wsImageKey]*wsImgState{}
	}
	s := b.wsImgs[key]
	if s != nil && s.res != nil {
		r := *s.res
		s.res = nil
		if !r.Unchanged || (modTime != 0 && r.ModTime == modTime) {
			s.waiting, s.wantMod = false, 0
			if s.inFlight == 0 {
				delete(b.wsImgs, key)
			}
			b.mu.Unlock()
			return r, true
		}
		// A buffered Unchanged reply cannot satisfy a caller without that image.
		s.waiting = false
	}
	needSend := false
	if s == nil {
		s = &wsImgState{inFlight: 1, waiting: true, wantMod: modTime}
		b.wsImgs[key] = s
		needSend = true
	} else if !s.waiting || s.wantMod != modTime {
		s.inFlight++
		s.waiting = true
		s.wantMod = modTime
		needSend = true
	}
	b.mu.Unlock()
	if needSend {
		if err := b.Send(proto.WorkspaceImage{Workspace: ws, Path: path, MaxWidth: maxWidth, ModTime: modTime}); err != nil {
			b.mu.Lock()
			if cur := b.wsImgs[key]; cur == s {
				if s.inFlight > 0 {
					s.inFlight--
				}
				if s.inFlight == 0 && s.res == nil {
					delete(b.wsImgs, key)
				} else if s.wantMod == modTime {
					s.waiting = false
				}
			}
			b.mu.Unlock()
			if errors.Is(err, errOlderDaemon) {
				return proto.WorkspaceImageResult{Workspace: ws, Path: path, MaxWidth: maxWidth, Err: "daemon does not support remote images"}, true
			}
		}
	}
	return proto.WorkspaceImageResult{}, false
}

// Monitor implements app.Monitorer: the daemon samples one machine, its
// own, so every Monitor tab of it shows the same sample.
func (b *backend) Monitor(string) (proto.MonitorSample, time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.mon, b.monAt, !b.monAt.IsZero()
}

// TakeMoves implements app.Mover.
func (b *backend) TakeMoves() []proto.FocusDir {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.moves
	b.moves = nil
	return m
}

// Worktree implements app.Worktreer.
func (b *backend) Worktree() proto.WorktreeInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tree
}

// Found implements app.Finder from the pane's last SearchResult and frame.
func (b *backend) Found(pane string) (proto.SearchResult, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := b.frames[pane]
	return b.found[pane], f.ScrollPushed - uint64(f.ScrollOffset)
}

// shown reports whether pane is in the active tab of a tab of session the
// window can show, so output in a background tab or another session does
// not redraw the window.
func shown(st *model.State, session, pane string) bool {
	for _, w := range st.Workspaces {
		if w.Detached || w.SessionID != session {
			continue
		}
		for _, t := range w.Tabs {
			if t.ID == w.ActiveTab && slices.Contains(layout.Panes(t.Layout), pane) {
				return true
			}
		}
	}
	return false
}

// chatOf is the chat a request is about, when the daemon's one reply to it,
// a ChatResult or ChatRead's ChatDeltas, names that chat.
func chatOf(msg any) (string, bool) {
	switch m := msg.(type) {
	case proto.ChatSend:
		return m.Chat, true
	case proto.ChatRead:
		return m.Chat, true
	case proto.ChatSubscribe:
		return m.Chat, !m.Off
	case proto.ChatInterrupt:
		return m.Chat, true
	case proto.ChatApprove:
		return m.Chat, true
	case proto.ChatAnswer:
		return m.Chat, true
	case proto.ChatSet:
		return m.Chat, true
	case proto.ChatRewind:
		return m.Chat, true
	case proto.ChatQueue:
		return m.Chat, true
	case proto.ChatPin:
		return m.Chat, true
	case proto.ChatArchive:
		return m.Chat, true
	case proto.ChatUnarchive:
		return m.Chat, true
	case proto.ChatRename:
		return m.Chat, true
	case proto.MoveToWorktree:
		return m.Chat, true
	case proto.ChatHandoff:
		return m.Chat, true
	}
	return "", false
}

// sourced reports whether msg's answer names it by ChatResult.Source, as
// MoveToWorktree's and ChatHandoff's do from proto.MovePreviewLevel:
// below it a success names only the new chat, so nothing could take the
// request off its source's queue.
func sourced(msg any) bool {
	switch msg.(type) {
	case proto.MoveToWorktree, proto.ChatHandoff:
		return true
	}
	return false
}

// chatAnswered marks an item read whole that the daemon no longer has as
// gone (chatCache.gone), and keeps a ChatResult for the window when it answers a
// ChatSend or a ChatRewind, or refuses any request. b.mu is held.
func (b *backend) chatAnswered(m proto.ChatResult) {
	if m.Source != "" {
		b.sourceAnswered(m)
		return
	}
	req := b.chatReply(m.Chat)
	if r, ok := req.(proto.ChatRead); ok && r.Item != "" && m.Code == "not-found" {
		if c := b.chats[m.Chat]; c != nil {
			c.gone(r.Item)
		}
		return
	}
	if c := b.chats[m.Chat]; c != nil && m.Code == "not-found" {
		c.out, c.sub = false, false
	}
	if s, ok := req.(proto.ChatSubscribe); ok {
		req = proto.ChatRead{Chat: s.Chat, After: s.After}
		if c := b.chats[m.Chat]; c != nil {
			c.sub = false
		}
	}
	if r, ok := req.(proto.ChatRead); ok && m.Code != "" && m.Code != "not-found" {
		if c := b.chats[m.Chat]; c != nil {
			c.refused(r, m.Message)
		}
		return
	}
	_, send := req.(proto.ChatSend)
	_, rewind := req.(proto.ChatRewind) // the composer fills only once it went through
	refused := m.Code != "" && m.Code != "not-found"
	if !refused && !send && !rewind {
		return
	}
	r := chatin.Result{Req: req}
	if refused {
		r.Message = m.Message
	} else if rewind || send {
		r.Note = m.Message // rewind notes or "queued" / "queued: ..." from ChatSend
	}
	b.chatOut[m.Chat] = append(b.chatOut[m.Chat], r)
}

// sourceAnswered takes the MoveToWorktree or ChatHandoff that m answers
// off its source's queue. A move's refusal and what an agent pane's answer
// says go to the window, which shows them itself; a chat's handoff refusal
// goes to its composer, and a chat's moves say what they did in the chat.
// b.mu is held.
func (b *backend) sourceAnswered(m proto.ChatResult) {
	req := b.chatReply(m.Source)
	r := chatin.Result{Req: req, Note: m.Message}
	if m.Code != "" {
		r.Message, r.Note = m.Message, ""
	}
	_, move := req.(proto.MoveToWorktree)
	pane := slices.ContainsFunc(b.state.Panes, func(p model.Pane) bool { return p.ID == m.Source })
	switch {
	case m.Message == "":
	case pane || move && m.Code != "":
		b.handOut = append(b.handOut, r)
	case m.Code != "":
		b.chatOut[m.Source] = append(b.chatOut[m.Source], r)
	}
}

// HandoffResults implements app.HandoffResulter.
func (b *backend) HandoffResults() []chatin.Result {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.handOut
	b.handOut = nil
	return r
}

// chatReply takes the oldest request on chat id waiting for its reply,
// nil when none is: the daemon answers a connection's requests in order.
// b.mu is held.
func (b *backend) chatReply(id string) any {
	q := b.chatReq[id]
	if len(q) == 0 {
		return nil
	}
	if len(q) == 1 {
		delete(b.chatReq, id)
	} else {
		b.chatReq[id] = q[1:]
	}
	return q[0]
}
