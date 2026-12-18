// Package mobile is pitwall's phone app: the sidebar's tree of the paired
// machines' tabs, each agent tab's chat, and pairing, over the phone
// page's API (internal/phone). It runs on Android and as a desktop
// window.
package mobile

import (
	"context"
	"errors"
	"log"
	"runtime"
	"slices"
	"time"

	"gioui.org/app"
	"gioui.org/io/key"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Version is the app's build, as git describe names it; scripts/apk.sh
// sets it, and a build without it says dev.
var Version = "dev"

// zoom scales the desktop's sizes for a finger: its 32dp controls come out
// at 44dp. ponytail: one scale for every phone; tune it here.
const zoom = 1.375

// Options sets the window's title and colors, for app.NewWindow.
func Options(th *theme.Theme) []app.Option {
	return []app.Option{app.Title("pitwall"), app.StatusColor(th.Sidebar), app.NavigationColor(th.Bg)}
}

// Theme is aide's dark theme at the app's text size.
func Theme() *theme.Theme {
	t, _ := config.Builtin("aide-dark")
	f := config.Font{UISize: 12} // 16.5sp once zoomed
	if runtime.GOOS == "android" {
		// why: the theme's JetBrains Mono comes from a Linux font folder; Android ships this one.
		f.MonoFamily = "Droid Sans Mono"
	}
	th, _ := theme.New(t, f)
	return th
}

// App is the app's state; Run owns it, on the window's goroutine. Other
// goroutines hand it work through post.
type App struct {
	w       *app.Window
	th      *theme.Theme
	dir     string
	ui      chan func()
	closed  chan struct{}
	updates phoneUpdates

	fleet        *phone.Fleet // nil while no machine is paired
	links        map[string]*link
	drafts       map[string]*chatDraft
	focused      bool
	keyboardOpen bool      // soft keyboard is up (from FrameEvent.Insets.Bottom)
	toast        string    // a short note over every screen, such as a link copied
	toastUntil   time.Time // when the toast goes

	st      model.State
	session string // the State session the list shows
	picked  bool   // the user picked it; else the first session shows
	sb      sidebar.Sidebar

	// adding shows pairing over the sidebar, for another machine;
	// machines shows the list of paired machines.
	adding, machines bool

	pair  pairView
	cam   camFeed
	list  listView
	dock  phoneDock // the list's Needs you section
	mach  machinesView
	form  newForm // the New tab screen, while form.on
	chat  *chatView
	chatM string // the machine the open chat's tab is on
	// inserts keeps the composer that requested each keyboard picture.
	inserts map[int]*chatView
	reader  readerView

	icons map[string]*iconFetch // by machine and hash, for the rows' repo icons and agent avatars
	faces sidebar.FaceCache     // decoded named-agent portraits and glyphs

	// triage is the Agents feed, which the list shows while list.feed.
	triage triageView
	// usage is the Usage tab, which the list shows while list.usage.
	usage usageView

	// fleetSnaps are each machine's fleets as its stream sent them last;
	// fleetUI is the Fleet screen.
	fleetSnaps map[string][]graph.Snapshot
	fleetUI    fleetView
}

// link is one paired machine's stream and how it is going.
type link struct {
	m        phone.Machine
	conn     *phone.Conn
	watching string
	online   bool
	offline  string    // why the stream dropped; "" while online
	retryAt  time.Time // when the stream tries again while offline
	synced   time.Time
	since    time.Time // when it went offline
	resumed  time.Time // when the app came back to the foreground and reconnected
	hello    phone.Hello
}

// resumeGrace is how long after the app comes back to the foreground a
// reconnecting machine still looks online, so a stream that comes straight
// back never flashes Connecting.
const resumeGrace = 2 * time.Second

// resuming reports whether l reconnects quietly after a resume at now.
// Answers still wait for the stream: only the look holds.
func (l *link) resuming(now time.Time) bool {
	return !l.online && l.offline == "" && now.Before(l.resumed.Add(resumeGrace))
}

// Run runs the app in w, with its machines kept in dir, until w closes.
func Run(w *app.Window, th *theme.Theme, dir string) error {
	a := &App{w: w, th: th, dir: dir, ui: make(chan func(), 256), closed: make(chan struct{})}
	var err error
	a.updates.settings, err = loadPhoneSettings(dir)
	if err != nil {
		log.Printf("mobile: update settings: %v", err)
	}
	a.sb.TreeOnly, a.sb.Fill, a.sb.Touch, a.sb.ExpandAll, a.sb.Answers = true, true, true, true, true
	// why: no machine is the phone's own; a worker's state shows on its parent's strip, a tap opens its row.
	a.sb.AllHosts, a.sb.SeparateWorkers, a.sb.Rev = true, true, 1
	a.sb.RepoIcons = a.repoIcon
	a.faces.Fetch = a.agentAvatar
	a.faces.Invalidate = a.w.Invalidate
	a.sb.Faces = &a.faces
	a.sb.Restartable = a.restartable
	a.pair.init()
	if ms, err := phone.LoadMachines(dir); err != nil {
		a.pair.note = sentence(err.Error())
	} else if len(ms) > 0 {
		a.setMachines(ms)
	}
	var ops op.Ops
	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			close(a.closed)
			if a.updates.cancel != nil {
				a.updates.cancel()
			}
			if a.updates.downloadCancel != nil {
				a.updates.downloadCancel()
			}
			stopCamera()
			a.stop()
			return e.Err
		case app.ViewEvent:
			setCameraView(e)
			setImageView(e, func(id int) { a.post(func() { a.insertStart(id) }) },
				func(id int, b []byte, err error) { a.post(func() { a.insertImage(id, b, err) }) })
			setInstallListener(a.w.Invalidate)
		case app.ConfigEvent:
			// why: back in the foreground, a stream from before the phone slept may be dead without an error.
			if e.Config.Focused && !a.focused {
				for _, l := range a.links {
					l.online, l.resumed = false, time.Now()
					l.conn.Retry()
				}
			}
			if !e.Config.Focused && a.focused {
				a.leaveChat() // the screen went off or another app came up: no longer watching
			}
			a.focused = e.Config.Focused
		case app.FrameEvent:
			a.drain()
			if state, ok := takeInstallState(); ok {
				a.applyInstallState(state)
			}
			a.keyboardOpen = e.Insets.Bottom >= keyboardInsetMin
			var gtx C
			// why: a tap that changes the screen lands mid-layout; the frame must show the new
			// screen, or it shows the old one, with its hit areas, until the next input.
			for range 3 {
				gtx = app.NewContext(&ops, e)
				a.pollUpdates(gtx)
				before := a.screen()
				a.layoutFrame(gtx)
				if a.screen() == before {
					break
				}
			}
			e.Frame(gtx.Ops)
		}
	}
}

// post runs f on the window's goroutine before its next frame.
func (a *App) post(f func()) {
	a.ui <- f
	a.w.Invalidate()
}

func (a *App) drain() {
	for {
		select {
		case f := <-a.ui:
			f()
		default:
			return
		}
	}
}

// do runs call with machine's client off the window's goroutine and then
// done on it, with call's error; ErrUnpaired removes the machine.
func (a *App) do(machine string, call func(ctx context.Context, c *phone.Client) error, done func(error)) {
	if a.fleet == nil || a.fleet.Client(machine) == nil {
		if done != nil {
			done(errors.New("that machine is no longer paired"))
		}
		return
	}
	f, c, name := a.fleet, a.fleet.Client(machine), a.machineName(machine)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := call(ctx, c)
		if errors.Is(err, phone.ErrNotServed) {
			err = errors.New("update pitwall on " + name + " to use this")
		} else if err != nil && phone.Why(err) != err.Error() {
			err = errors.New(phone.Why(err))
		}
		a.post(func() {
			if errors.Is(err, phone.ErrUnpaired) && a.fleet == f {
				a.removeMachine(machine, err.Error())
				return
			}
			if done != nil {
				done(err)
			}
		})
	}()
}

func (a *App) stop() {
	for _, l := range a.links {
		l.conn.Stop()
	}
}

// setMachines makes ms the paired machines and opens a stream to each.
// The lists the machines sent stay until their streams send new ones.
func (a *App) setMachines(ms []phone.Machine) {
	a.stop()
	// Drops the answers on their way: a removed machine's must not count,
	// and an unpaired one's never comes back.
	defer a.resetUsage()
	old := a.fleet
	a.fleet, a.links = nil, map[string]*link{}
	if len(ms) == 0 {
		a.drafts = nil
		a.st, a.session = model.State{}, ""
		a.sb.Rev++
		a.chat, a.chatM, a.machines = nil, "", false
		a.fleetSnaps, a.fleetUI = nil, fleetView{}
		a.closeReader()
		return
	}
	f := phone.NewFleet(ms)
	snaps := map[string][]graph.Snapshot{}
	for _, m := range ms {
		if old != nil {
			f.Set(m.ID, old.TabsOf(m.ID))
		}
		if ss, ok := a.fleetSnaps[m.ID]; ok {
			snaps[m.ID] = ss
		}
	}
	a.fleetSnaps = snaps
	a.fleetUI.projection.valid = false
	a.fleet = f
	a.refresh()
	for _, m := range ms {
		l := &link{m: m}
		a.links[m.ID] = l
		l.conn = &phone.Conn{Client: f.Client(m.ID),
			On: func(e phone.Event) { a.post(func() { a.event(f, l, e) }) },
			Status: func(on bool, err error, retry time.Time) {
				// Only a fresh tab list can re-enable cached actions.
				if on {
					return
				}
				a.post(func() {
					if a.fleet != f {
						return
					}
					if l.online || l.since.IsZero() {
						l.since = time.Now()
					}
					l.online, l.offline, l.retryAt = false, "", retry
					if errors.Is(err, phone.ErrUnpaired) {
						a.removeMachine(m.ID, m.Name+": "+err.Error())
					} else if err != nil {
						l.offline = phone.Why(err)
					}
				})
			}}
		l.watching = a.watchedPane(m.ID)
		l.conn.Start(l.watching)
	}
}

// addMachine saves c's machine with the others and connects to it.
func (a *App) addMachine(c phone.Creds) error {
	var ms []phone.Machine
	if a.fleet != nil {
		ms = a.fleet.Machines
	}
	ms, _ = phone.AddMachine(ms, c)
	if err := phone.SaveMachines(a.dir, ms); err != nil {
		return err
	}
	a.adding = false
	a.setMachines(ms)
	return nil
}

// removeMachine forgets machine id, saying why on the pairing screen
// when it was the last one.
func (a *App) removeMachine(id, why string) {
	if a.fleet == nil {
		return
	}
	ms := slices.DeleteFunc(slices.Clone(a.fleet.Machines), func(m phone.Machine) bool { return m.ID == id })
	if err := phone.SaveMachines(a.dir, ms); err != nil {
		why = err.Error()
	}
	if a.chatM == id {
		a.chat, a.chatM = nil, ""
	}
	if a.fleetUI.retM == id {
		a.fleetUI.ret, a.fleetUI.retM = nil, ""
	}
	if a.reader.machine == id {
		a.closeReader()
	}
	if a.form.machine == id {
		a.form = newForm{}
	}
	a.setMachines(ms)
	a.pruneLater(id)
	if len(ms) == 0 {
		a.pair.note = sentence(why)
	} else if why != "" {
		a.list.note = sentence(why)
	}
}

// renameMachine names machine id name, made unique.
func (a *App) renameMachine(id, name string) {
	ms := slices.Clone(a.fleet.Machines)
	i := slices.IndexFunc(ms, func(m phone.Machine) bool { return m.ID == id })
	if i < 0 || name == "" {
		return
	}
	ms[i].Name = phone.UniqueName(ms, name, id)
	if err := phone.SaveMachines(a.dir, ms); err != nil {
		a.mach.note = sentence(err.Error())
		return
	}
	a.fleet.Machines = ms
	a.links[id].m = ms[i]
	a.fleetUI.projection.valid = false
}

// refresh takes the fleet's merged list and keeps the session shown.
func (a *App) refresh() {
	a.st = a.fleet.State()
	if len(a.dock.btns) != 0 {
		active := make(map[string]*dockButtons)
		for _, row := range a.dockRows() {
			key := row.key()
			if b := a.dock.btns[key]; b != nil {
				active[key] = b
			}
		}
		a.dock.btns = active
	}
	for key := range a.triage.cards {
		if _, _, ok := a.fleet.Tab(key); !ok {
			delete(a.triage.cards, key)
		}
	}
	for key := range a.drafts {
		if _, t, ok := a.fleet.Tab(key); !ok || t.Exited {
			delete(a.drafts, key)
		}
	}
	a.sb.Rev++ // why: the sidebar keeps its indexes until the state changes
	if !a.picked || a.st.Session(a.session) == nil {
		a.session, a.picked = "", false
		if len(a.st.Sessions) > 0 {
			a.session = a.st.Sessions[0].ID
		}
	}
	if t, ok := a.tab(); ok {
		a.chat.update(t, time.Now())
	}
}

func (a *App) event(f *phone.Fleet, l *link, e phone.Event) {
	if a.fleet != f {
		return
	}
	switch e.Name {
	case "hello":
		if c := a.fleetUI.ret; c != nil && a.fleetUI.retM == l.m.ID && c.pane == e.Pane {
			c.resuming = true
		}
		l.hello = e.Hello
		if !e.Hello.Fleet {
			delete(a.fleetSnaps, l.m.ID) // a daemon older than fleets: Crew only
			a.fleetUI.projection.valid = false
		} else {
			a.refreshFleetMessages(l.m.ID)
		}
	case "fleet-plan", "fleet-lanes":
		if a.fleetSnaps == nil {
			a.fleetSnaps = map[string][]graph.Snapshot{}
		}
		a.fleetSnaps[l.m.ID] = e.Fleet
		a.fleetUI.projection.valid = false
		a.syncWatches()
	case "fleet-message":
		a.fleetMessage(l.m.ID, e.Message)
	case "tabs":
		reconnected := !l.online
		l.online, l.offline, l.retryAt, l.synced = true, "", time.Time{}, time.Now()
		f.Set(l.m.ID, e.Tabs)
		a.pruneLater(l.m.ID)
		if reconnected && a.list.usage {
			a.readUsage()
		}
		if a.list.notePane != "" {
			_, t, exists := f.Tab(a.list.notePane)
			a.list.expireNote(time.Now(), t.At, exists)
		}
		a.refresh()
		a.syncWatches()
	case "reset", "entries", "commands", "feed":
		a.chatEvent(l.m.ID, e)
	}
}

func (a *App) chatEvent(machine string, e phone.Event) {
	if e.Pane == "" {
		return
	}
	v := &a.fleetUI
	c := a.chat
	if c == nil || a.chatM != machine || c.pane != e.Pane {
		c = v.ret
		if c == nil || v.retM != machine || c.pane != e.Pane {
			c = nil
		}
	}
	if e.Name == "feed" {
		m, pane := a.fleetFeedPane()
		if m == machine && pane == e.Pane {
			v.sheet.feed, v.sheet.feedPane = e.Feed.ToFlow(), pane
		}
	}
	if c == nil {
		return
	}
	switch e.Name {
	case "reset":
		c.reset(e.Entries)
	case "entries":
		c.add(e.Entries)
	case "commands":
		c.slashes.cmds = append([]session.Command{}, e.Commands...) // never nil: the daemon sends them
	case "feed":
		c.feed = e.Feed.ToFlow()
	}
}

func (a *App) watchedPane(machine string) string {
	if a.chatM == machine && a.chat != nil {
		return a.chat.pane
	}
	if m, pane := a.fleetFeedPane(); m == machine && pane != "" {
		return pane
	}
	if a.fleetUI.retM == machine {
		return a.fleetUI.ret.pane
	}
	return ""
}

func (a *App) syncWatches() {
	for m, l := range a.links {
		pane := a.watchedPane(m)
		if l.watching == pane {
			continue
		}
		if c := a.fleetUI.ret; c != nil && a.fleetUI.retM == m && l.watching == c.pane {
			c.resuming = true
		}
		l.watching = pane
		if l.conn != nil {
			l.conn.Watch(pane)
		}
	}
}

// tab is the open chat's tab in the latest list.
func (a *App) tab() (remote.Tab, bool) {
	if a.chat == nil || a.fleet == nil {
		return remote.Tab{}, false
	}
	tabs := a.fleet.TabsOf(a.chatM)
	i := slices.IndexFunc(tabs, func(t remote.Tab) bool { return t.Pane == a.chat.pane })
	if i < 0 {
		return remote.Tab{}, false
	}
	return tabs[i], true
}

// insertStart takes keyboard picture id for the open chat's composer,
// whose Send waits for it.
func (a *App) insertStart(id int) {
	t, open := a.tab()
	l := a.links[a.chatM]
	switch {
	case !open || l == nil:
	case !l.hello.Upload || !t.Attach:
		a.chat.cmp.notSent = "this tab takes no pictures from the phone"
	default:
		if a.inserts == nil {
			a.inserts = map[int]*chatView{}
		}
		a.inserts[id] = a.chat
		a.chat.cmp.inserts++
	}
}

// insertImage puts keyboard picture id on the composer it started on,
// unless that chat has closed since.
func (a *App) insertImage(id int, b []byte, err error) {
	c := a.inserts[id]
	delete(a.inserts, id)
	if c == nil || c != a.chat && c != a.fleetUI.ret {
		return
	}
	c.cmp.inserts--
	c.setPicture(b, err)
}

// openChat opens the chat of the State tab or pane id.
func (a *App) openChat(id string) {
	m, t, ok := a.fleet.Tab(id)
	if !ok {
		return
	}
	a.showChat(m.ID, t.Pane)
}

func (a *App) showChat(machine, pane string) {
	a.keepDraft()
	c := newChat(pane)
	key := phone.NS(machine, pane)
	if draft := a.drafts[key]; draft != nil {
		c.chatDraft = draft
		delete(a.drafts, key)
	}
	a.chat, a.chatM = &c, machine
	a.syncWatches()
}

// leaveChat tells the open chat's computer the app no longer shows it,
// for Since you left; the chat beats again once it is back on screen.
func (a *App) leaveChat() {
	if a.chatM == "" || a.chat == nil {
		return
	}
	pane := a.chat.pane
	a.chat.beatAt = time.Time{}
	a.do(a.chatM, func(ctx context.Context, c *phone.Client) error { return c.View(ctx, pane, false) }, func(error) {})
}

func (a *App) keepDraft() {
	t, ok := a.tab()
	if !ok || t.Exited {
		return
	}
	draft := a.chat.chatDraft
	k := &draft.cmp
	if k.ed.Len() == 0 && k.attachment == nil && !k.loadingImage && k.inserts == 0 && !k.sending {
		return
	}
	k.menu = ""
	if a.drafts == nil {
		a.drafts = make(map[string]*chatDraft)
	}
	a.drafts[phone.NS(a.chatM, t.Pane)] = draft
}

func (a *App) closeChat() {
	a.keepDraft()
	a.leaveChat()
	a.chat, a.chatM = nil, ""
	a.syncWatches()
}

// many reports whether more than one machine is paired, when rows and
// lines name their machine.
func (a *App) many() bool { return a.fleet != nil && len(a.fleet.Machines) > 1 }

// hosts are the paired machines as the sidebar's host chips take them.
func (a *App) hosts() []sidebar.HostInfo {
	if a.fleet == nil {
		return nil
	}
	var out []sidebar.HostInfo
	for _, m := range a.fleet.Machines {
		l := a.links[m.ID]
		h := sidebar.HostInfo{Name: m.Name, Up: l.online, Note: l.offline, Retry: l.retryAt, Latency: l.hello.Latency}
		if !l.online {
			h.Since = l.since
		}
		for _, s := range a.st.Sessions {
			if a.on(s.ID, m.ID) {
				h.Sessions = append(h.Sessions, s.ID)
			}
		}
		out = append(out, h)
	}
	return out
}

// on reports whether machine has tabs in State session id.
func (a *App) on(session, machine string) bool {
	return slices.ContainsFunc(a.fleet.MachinesOf(session), func(m phone.Machine) bool { return m.ID == machine })
}

// sessionLinks is the links of the machines with tabs in the session the
// list shows, in Machines order.
func (a *App) sessionLinks() []*link {
	if a.fleet == nil {
		return nil
	}
	var out []*link
	for _, m := range a.fleet.MachinesOf(a.session) {
		if l := a.links[m.ID]; l != nil {
			out = append(out, l)
		}
	}
	return out
}

// linkOf is the link of the machine that owns id, nil for none.
func (a *App) linkOf(id string) *link {
	if a.fleet == nil {
		return nil
	}
	m, ok := a.fleet.Owner(id)
	if !ok {
		return nil
	}
	return a.links[m.ID]
}

// chatLayout draws the open chat. It draws in real dp, so it undoes the
// zoom.
func (a *App) chatLayout(gtx C) {
	gtx.Metric.PxPerDp /= zoom
	gtx.Metric.PxPerSp /= zoom
	t, open := a.tab()
	l := a.links[a.chatM]
	env := a.envFor(l, t, open)
	if a.machineHasFleet(l.m.ID) {
		env.OpenFleet = func(id string) {
			origin := a.chat
			a.post(func() {
				if a.chat != origin {
					return
				}
				a.leaveChat()
				a.fleetUI.ret, a.fleetUI.retM = a.chat, a.chatM
				a.chat, a.chatM = nil, ""
				a.openFleet(id)
			})
		}
		env.FleetLane = func(tab string) *graph.Lane {
			_, fl, _ := findLane(a.fleetSnaps, phone.NS(l.m.ID, tab))
			return fl
		}
	}
	if l.offline != "" {
		env.Offline = offlineStatus(l.offline, l.retryAt, gtx.Now)
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second)})
	}
	if a.chat.layout(gtx, a.th, env) {
		lost := a.chat.lost
		a.closeChat()
		if lost != "" {
			a.list.note, a.list.notePane, a.list.noteUntil = lost, "", gtx.Now.Add(6*time.Second)
		}
	}
}

// envFor is the chat env of tab t on l's machine, for the chat and for
// the Fleet sheet's Crew drawer.
func (a *App) envFor(l *link, t remote.Tab, open bool) chatEnv {
	env := chatEnv{Tab: t, Open: open, Online: l.online, Models: l.hello.Models, Efforts: l.hello.Efforts,
		CanClose: l.hello.Close, CanRestart: l.hello.Restart, CanScreen: l.hello.Screen, CanKey: l.hello.Key, CanStop: l.hello.Stop,
		CanPress: l.hello.Press, CanForm: l.hello.Form, CanPeek: l.hello.Peek, CanAskStatus: l.hello.AskStatus,
		Attach: l.hello.Upload && t.Attach && canPickImage,
		PickImage: func(clip bool, done func([]byte, error)) {
			pickImage(clip, func(b []byte, err error) { a.post(func() { done(b, err) }) })
		},
		Retry: l.conn.Retry, OpenFile: a.fileOpener(l, t.ID), OpenLink: a.openLink, Foreground: a.focused,
		OpenTab: func(tab string) bool { return a.openWorker(l.m.ID, tab) },
		OpenDesktop: func(done func(error)) {
			a.do(l.m.ID, func(ctx context.Context, c *phone.Client) error { return c.OpenDesktop(ctx, t.Pane) }, done)
		},
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			a.do(l.m.ID, func(ctx context.Context, c *phone.Client) error { return call(ctx, c) }, done)
		}}
	if a.many() {
		env.Host, env.Hosts = l.m.Name, a.hosts()
	}
	return env
}

// screen names what the window shows, so a frame can tell it changed.
type screen struct {
	pairing, machines, manual, scanning, terminal, form, crew, fleet bool
	untrusted, chat, menu, reader, lane                              string
}

func (a *App) screen() screen {
	reader := ""
	if a.reader.v != nil {
		reader = a.reader.v.Path()
	}
	var pane string
	var terminal, crew bool
	if a.chat != nil {
		pane, terminal, crew = a.chat.pane, a.chat.scr.open, a.chat.sheet.open
	}
	return screen{a.fleet == nil || a.adding, a.machines, a.pair.manual, a.pair.scanning, terminal, a.form.on, crew, a.fleetUI.open, a.pair.untrusted, pane, a.list.menu, reader, a.fleetUI.sel}
}

// keyboardInsetMin distinguishes an open soft keyboard from Android's gesture
// or 3-button navigation bar (at most ~48dp) when reading FrameEvent.Insets.
const keyboardInsetMin unit.Dp = 120

// layoutFrame paints the background and lays the app out zoomed. It
// ignores the frame's Insets: Android already sizes Gio's window inside the
// system bars and the keyboard, so applying them counts both twice.
func (a *App) layoutFrame(gtx C) {
	paint.Fill(gtx.Ops, a.th.Bg)
	gtx.Metric.PxPerDp *= zoom
	gtx.Metric.PxPerSp *= zoom
	a.layout(gtx)
	a.drawToast(realDp(gtx))
}

func (a *App) layout(gtx C) {
	switch {
	case a.fleet == nil || a.adding:
		a.pairLayout(gtx)
		return
	case a.machines:
		a.machinesLayout(gtx)
		return
	case a.form.on:
		a.newLayout(gtx)
		return
	case a.reader.v != nil:
		a.readerLayout(gtx)
		// Back, or Esc on a desktop, goes back a file, then to the chat.
		for {
			ev, ok := gtx.Event(key.Filter{Name: key.NameBack}, key.Filter{Name: key.NameEscape})
			if !ok {
				break
			}
			if ke, ok := ev.(key.Event); ok && ke.State == key.Press && a.reader.v != nil {
				a.readerBack()
				a.w.Invalidate()
			}
		}
		return
	case (a.chat == nil || a.links[a.chatM] == nil) && a.fleetUI.open:
		a.fleetLayout(gtx)
		// Back, or Esc on a desktop, closes the messages dropdown, then
		// the sheet, then the Fleet screen.
		for {
			ev, ok := gtx.Event(key.Filter{Name: key.NameBack}, key.Filter{Name: key.NameEscape})
			if !ok {
				break
			}
			if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
				a.fleetBack()
				a.w.Invalidate()
			}
		}
		return
	case a.chat == nil || a.links[a.chatM] == nil:
		a.listLayout(gtx)
		return
	}
	a.chatLayout(gtx)
	// Back, or Esc on a desktop, closes the chat's menu, then its
	// keyboard, then the chat.
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameBack}, key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
			if !a.chat.handleBack(gtx) {
				a.closeChat()
			}
			a.w.Invalidate()
		}
	}
}
