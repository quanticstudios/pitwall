// Package app is the window: sidebar on the left, the active workspace's
// split panes on the right, Alt navigation and the Alt-hold switcher.
package app

import (
	"cmp"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"log"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gioui.org/app"
	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/system"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/board"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/ui/settings"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/term"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// Backend is what the window needs from the daemon. The real one wraps a
// proto.Conn; tests and demos use a fake.
type Backend interface {
	State() model.State
	Frame(pane string) (vt.Grid, vt.Modes, bool)
	Send(msg any) error // a proto message
	Changed() <-chan struct{}
}

// Mover is optionally implemented by a Backend: the proto.FocusDir requests
// of pitwall focus, each returned once.
type Mover interface {
	TakeMoves() []proto.FocusDir
}

// Focuser is optionally implemented by a Backend: proto.FocusSession
// requests from `pitwall attach`, including one queued at startup.
type Focuser interface {
	Focus() <-chan proto.FocusSession
}

const (
	// slowFrame is how long one frame may take before the log notes it.
	slowFrame    = 250 * time.Millisecond
	sidebarWidth = unit.Dp(288)
	minRatio     = 0.1
	minPaneDp    = 80                     // a dragged split keeps each pane this wide or tall, about ten columns
	doubleClick  = 400 * time.Millisecond // two presses on a divider this close equalize its split
)

// WindowSize is the size in dp Run opens the window at; the demo changes it.
var WindowSize = image.Pt(1280, 800)

// Run opens the window and blocks until it closes.
//
// No client-side decorations: Hyprland tiles the window and draws its own
// border, and Gio asks Wayland compositors for server-side decorations.
func Run(b Backend) error {
	bench, err := newDrawBench()
	if err != nil {
		return err
	}
	if bench != nil {
		defer func() {
			if err := bench.save(); err != nil {
				log.Printf("drawing benchmark: %v", err)
			}
		}()
	}
	w := new(app.Window)
	if bench != nil {
		w.FrameSubmitted = bench.markSubmitted
	}
	w.Option(app.Title("pitwall"), app.Size(unit.Dp(WindowSize.X), unit.Dp(WindowSize.Y)), app.MinSize(640, 360))
	u := &ui{b: b, panes: map[string]*paneUI{}, invalidate: w.Invalidate}
	if bench != nil && bench.fleet != "" {
		OpenFleet = bench.fleet
		u.fleet.view.Messages = graph.MessagesToday
		w.Option(app.Size(1440, 860))
	}
	u.reader.Invalidate, u.reader.OpenURL, u.reader.OpenFile = w.Invalidate, openLink, u.readerFile
	u.faces.Invalidate = w.Invalidate
	defer u.panel.stop()
	defer u.usage.prune(nil)
	l := loadConfig()
	u.apply(l)
	var reported string
	reportProblems(l.probs, &reported)
	refreshSchemas()
	u.gui = loadGUIState()
	if u.gui.ReviewBase == nil {
		u.gui.ReviewBase = map[string]reviewPick{}
	}
	u.nav.reviewBase = u.gui.ReviewBase // one map: saving u.gui saves nav's picks
	u.nav.sidebarHidden = u.gui.SidebarHidden
	u.nav.sidebarTabs = u.gui.SidebarTabs
	u.nav.sidebarFolders = u.gui.SidebarFolders
	u.nav.panelTabs = u.gui.PanelTabs
	u.sidebarShown = u.nav.sidebarHidden
	u.welcome.on = u.gui.Welcome && Host == "" // a host's agents are not on this PATH
	stop := make(chan struct{})
	defer close(stop)
	go u.updates.watch(stop, w.Invalidate)
	go u.limits.watch(stop, w.Invalidate)
	reloadNow := func() {
		gen := u.cfgWrite.gen()
		l := loadConfig()
		l.gen = gen
		u.cfgMu.Lock()
		u.next = &l
		u.cfgMu.Unlock()
		w.Invalidate()
	}
	u.reloadNow = reloadNow
	u.wireSettings()
	reload := func() {
		u.cfgWrite.requestReload(reloadNow)
	}
	go watchConfig(stop, func() []string {
		u.cfgMu.Lock()
		defer u.cfgMu.Unlock()
		return []string{
			config.Path(),
			filepath.Join(config.Dir(), "themes"),
			filepath.Join(config.Dir(), "themes", u.watchTheme+".toml"),
		}
	}, reload)
	go config.WatchOmarchy(stop, reload)          // follows an Omarchy theme switch
	go config.WatchSystemAppearance(stop, reload) // follows system light/dark switches
	u.watchTheme = l.s.ThemeName
	u.report = func(probs []string) { reportProblems(probs, &reported) }
	u.notifications = newNotifier(b, u.cfg.Notifications, w.Invalidate, desktopSender(), func(a model.Activity) {
		u.queueJump(a)
		w.Invalidate()
		w.Perform(system.ActionRaise)
	}, func(a model.Activity, title string) {
		u.queueDone(a, title)
		w.Invalidate()
	})
	u.notifications.setFaceIcon(func(host string, face *model.AgentFace, p model.Provider) string {
		if u.faces.Fetch == nil {
			u.faces.Fetch = u.agentAvatars()
		}
		return notifyFaceIcon(&u.faces, host, face, p)
	})
	defer u.notifications.close()
	if f, ok := b.(Focuser); ok {
		select {
		case fs := <-f.Focus(): // the first session, before the first frame
			u.queueFocus(fs)
		default:
		}
		go func() {
			for fs := range f.Focus() {
				u.queueFocus(fs)
				w.Invalidate()
				w.Perform(system.ActionRaise)
			}
		}()
	}
	// A stall dumps stacks: an event that runs for seconds leaves the
	// compositor's pings unanswered and the window "not responding".
	wd := newWatchdog()
	go wd.watch(stop)
	var ops op.Ops
	var display string
	var closing bool
	var slow logs.Limiter
	slow.Every = 10 * time.Second
	for {
		ev := w.Event()
		wd.begin()
		switch e := ev.(type) {
		case app.DestroyEvent:
			if u.stashes != nil {
				u.stashes.flush() // a draft stashed just before the window closed
			}
			u.cfgWrite.flush() // a config edit queued just before the window closed
			// A running capture's browser and profile go before the process.
			u.captures.close(3 * time.Second)
			return e.Err
		case app.ViewEvent:
			// app.WaylandViewEvent, app.X11ViewEvent, app.Win32ViewEvent...
			if d := strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%T", e), "app."), "ViewEvent"); e.Valid() && d != display {
				display = d
				log.Printf("display: %s", d)
			}
		case app.ConfigEvent:
			if e.Config.Focused && !u.winFocused {
				u.showSent = "" // a focused window's session is the most recently used
				u.updates.focused()
			}
			if e.Config.Focused != u.winFocused {
				log.Printf("window focused: %v", e.Config.Focused)
			}
			u.winFocused = e.Config.Focused
			u.notifications.setView(&e.Config.Focused, "", "")
			if !e.Config.Focused {
				u.blur()
			}
		case app.FileDropEvent:
			u.dropFiles(e)
			w.Invalidate()
		case app.FrameEvent:
			start := time.Now()
			gtx := app.NewContext(&ops, e)
			u.layout(gtx)
			if bench != nil && bench.fleet != "" {
				if bench.start.IsZero() && (!u.fleet.on || u.fleet.shownWorker == nil || u.fleet.shownWorker.ID != bench.fleet) {
					return fmt.Errorf("drawing benchmark did not open the Fleet inspector for %s", bench.fleet)
				}
				if bench.start.IsZero() || gtx.Now.Sub(bench.start) < bench.duration {
					gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
				}
			}
			laid := time.Now()
			// Layout and e.Frame are timed apart.
			e.Frame(gtx.Ops)
			if bench != nil {
				if err := bench.record(start, bench.submitted.Sub(start), time.Since(bench.submitted), e.Metric.PxPerDp); err != nil {
					return err
				}
			}
			if took := time.Since(start); took > slowFrame {
				if ok, held := slow.Allow("", start); ok {
					log.Printf("slow frame: %v; layout took %v, e.Frame took %v; %d more since the last line",
						took.Round(time.Millisecond), laid.Sub(start).Round(time.Millisecond), time.Since(laid).Round(time.Millisecond), held)
				}
			}
			if t := u.windowTitle(); t != u.title {
				u.title = t
				w.Option(app.Title(t))
			}
			if u.nav.closed {
				// Like a tmux client when its last session ends: the window
				// goes, detached tabs keep running in the daemon.
				if !closing {
					closing = true
					log.Printf("session %s ended and no session has a tab to show; closing the window", u.nav.session)
				}
				w.Perform(system.ActionClose)
			}
			if u.relaunched || u.quit {
				w.Perform(system.ActionClose)
			}
		}
		wd.end()
	}
}

// blur forgets held keys when the window loses focus: their releases go
// to another window.
func (u *ui) blur() {
	u.nav.altHeld, u.nav.pinned, u.nav.swallow = false, false, ""
	u.nav.agents.close() // Ctrl's release went to another window
	u.hint = gotoHint{}
	u.sidebar.HideHover()
}

// Scroller is optionally implemented by a Backend: the scroll position from
// the pane's last proto.Frame (ScrollOffset, ScrollMax, ScrollPushed).
type Scroller interface {
	Scroll(pane string) (offset, max int, pushed uint64)
}

// Imager is optionally implemented by a Backend: the pixels of an image
// a pane's frame places (vt.Placement.Image), false until they come.
type Imager interface {
	Image(pane string, key uint64) (vt.Image, bool)
}

type paneUI struct {
	rect       image.Rectangle // last visible pane bounds, in window pixels
	dropFiles  []string
	sentCols   int
	sentRows   int
	sentCell   image.Point
	copyWant   *vt.Selection // the selection whose proto.Text reply is awaited
	chatWant   *vt.Selection // the selection Add to chat awaits the proto.Text reply of
	pasteWait  bool          // a proto.PasteImage was sent; its reply is awaited
	focusClick bool          // its address is the click-to-focus pointer tag
	// The hooks notice: its buttons, and its area's pointer tag.
	hooksInstall, hooksHide widget.Clickable
	hooksBox                bool
	border                  anim.Color       // the frame's color, easing between focused and not
	veil                    anim.Value       // 0..1 veil opacity over an unfocused split pane
	tag                     gesture.Hover    // a remote pane's host tag
	retry                   widget.Clickable // its offline line's Retry now
	offBox                  bool             // its address is the offline line's pointer tag
	// Last, so a zero-size View never shares an address with focusClick.
	view term.View
}

type ui struct {
	// hosts are the window's machines this frame, when it shows several.
	hosts []sidebar.HostInfo
	// lastFocus is the pane focused last frame, and moved the last focus
	// move between hosts; see pasteAsks.
	lastFocus string
	moved     hostMove
	picker    hostPicker
	b         Backend
	th        *theme.Theme
	cfg       config.Settings
	nav       nav
	// chatSizeAt is when a chat_text_ key last set the chat's text size,
	// which its header names for a moment.
	chatSizeAt time.Time
	sidebar    sidebar.Sidebar
	faces      sidebar.FaceCache
	// sidebarRev tracks state and host changes for sidebar view & badge caching.
	sidebarRev   uint64
	lastStateVer uint64
	lastHostSig  uint64
	// seenLocal is the activity markSeen cleared Unseen on this frame ahead
	// of the daemon, by pane and UpdatedAt; lastSeenLocal is the one the
	// sidebar's Rev was last raised for.
	seenLocal, lastSeenLocal seenKey
	needYou                  int
	needYouRev               uint64
	needYouAt                time.Time
	panes                    map[string]*paneUI
	open                     widget.Clickable // empty-state button
	modal                    modal
	modeTag                  int // holds key focus in tab mode, so typed text skips the pane
	closeTag                 int // a press anywhere closes a pinned switcher

	forms     map[string]*formUI // pitwall form's forms, by id, see form.go
	formFocus string             // the form that last took the keys

	// A reloaded config waits in next for the UI goroutine; watchTheme is
	// the theme name whose file the watcher polls.
	cfgMu      sync.Mutex
	next       *loaded
	watchTheme string
	report     func([]string)
	cfgWrite   configWriter
	reloadNow  func()

	// The sidebar and the agent panel slide over 200ms; sidebarShown and
	// panelShown are where each slide is heading, slideAt and panelAt when
	// it started.
	sidebarShown bool              // true when hidden, matching sidebarHidden(st)
	sidebarInit  bool              // true once the first active tab's sidebar state settled
	sidebarSeen  map[string]string // tabs and folders seen open, by id, to their host
	slideAt      time.Time
	panelShown   bool
	panelWS      string // the tab panelShown is about
	panelAt      time.Time

	// focusReq is the latest attach request, kept until its session is in
	// the state.
	focusMu   sync.Mutex
	focusReq  *proto.FocusSession
	jumpReq   *model.Activity // a clicked notification's, see queueJump
	doneNotes []doneNote      // finished tabs from the notifier, see queueDone
	doneTabs  doneList        // finished orchestrator tabs, see drawDone

	drags    []*gesture.Drag
	divHover []gesture.Hover
	divPress struct {
		k  int // the divider pressed last, by its place in layoutDividers' walk
		at time.Time
	}
	drag      *layout.Node // layout being dragged, drawn instead of the state's
	dragWS    string
	dragTab   string
	dragUntil uint64 // keep drawing drag until the state passes this version

	shownAt   time.Time // switcher fade-in start
	agentDraw agentDraw
	hint      gotoHint // the goto_tab modifiers, for the sidebar's digits

	// paths is the path picker, drawn in the palette's card.
	paths pathPick
	// mentionLists are the composer's @ mention listings, by folder.
	mentionLists map[string]*mentionList

	sw       sessionSwitcher
	pal      palette // the command palette
	all      sessionSearch
	showSent string    // the session the last SessionShow named
	switchAt time.Time // when the window last switched sessions
	title    string    // the window title last set

	notifications *notifier
	winFocused    bool                 // the window has keyboard focus
	seeSent       map[string]time.Time // pane: the UpdatedAt its last SeePane was for
	focusSent     string               // the pane the last SeePane named, "" for none
	contentOrigin image.Point
	clipSeq       uint64               // the last OSC 52 write put on the clipboard (State.Clipboard.Seq)
	clipAsk       clipAsk              // another host's write waiting for the clipboard dialog
	page          pageAsk              // another host's page waiting for an answer
	pageAt        map[string]time.Time // host: when it last opened a page or got an answer
	rings         map[string]ring      // pane: its attention ring, see attentionRing

	settings           settings.Page // shown in place of the panes
	settingsWS         string        // the tab it was opened over; leaving it closes the page
	settingsModelsRepo string        // repo root currently loaded in settings.Models
	probs              []string      // the loaded config's problems, for the settings page

	updates    updater    // the sidebar's update button
	limits     limitWatch // plan limits for Settings, the sidebar's meter and their notice
	relaunched bool       // a new window took over after an update; close this one
	// stale is the notice that the daemon runs a newer release than this
	// window: Restart reopens the window on it, Later hides the notice.
	stale struct {
		restart, later widget.Clickable
		box, hidden    bool
		shownAt        time.Time
	}

	// The connection dialog, see layoutLink. epoch is the Link.Epoch the
	// panes' sizes were sent for; quit is Later: close, leaving the daemon.
	epoch                                  int
	linkOK, linkLater, linkLogin, linkCopy widget.Clickable
	zoomChip                               widget.Clickable          // the fullscreen pane's chip: a click gives the panes back
	tabRows                                []widget.Clickable        // the tab switcher's rows, in its order
	tabScroll, tabScrollTag                int                       // the tab switcher list's scroll, and its wheel's tag
	tabCur                                 string                    // the tab the switcher's list last followed
	cardScroll                             map[event.Tag]*cardScroll // each dialog card's scroll, by its tag
	linkBackdrop                           int
	relaunchTried, quit, offline           bool

	panel       sidePanel                    // the agent panel on the right while nav.panelOpen()
	transcripts map[string]*panel.Transcript // the chat tabs', by chat id, see chatTranscript
	chatHead    chatHead                     // the chat tab's header, or its terminal view's bar
	paneHeads   map[string]*chatHead         // the pane chats' headers, by pane id
	tui         map[string]*tuiDialog        // TUI-only commands' dialogs, by chat id (tuidialog.go)
	paneFlip    map[string]bool              // pane chats flipped from [chat] claude's view, by pane id
	awayPanes   map[string]*awayPane         // terminal panes' Since you left cards, by pane id
	composers   map[string]*chatin.Composer  // per chat, its send box and draft
	dock        panel.Dock                   // the inbox dock every chat draws over its composer
	dockInit    bool                         // dock.Open came from config
	stashes     *stashFiles                  // the composers' stashed drafts on disk, see stash.go
	load        chatLoad                     // the buttons of a chat that did not load
	drawn       map[string]bool              // the chats whose composer layoutPanes drew this frame
	suggested   map[string]suggestAsk        // per chat, the turn whose next prompt it asked for
	srvStops    map[string]srvStops          // per tab, this frame's answers to ServerStop
	usage       usageWatch                   // token use for the tabs' hover cards
	invalidate  func()                       // the window's Invalidate; nil in tests

	browser  commandBrowser
	paneMenu paneMenu
	adds     chatAdds // terminal selections on their way to a chat (chatadd.go)

	find findBar  // the find bar, on the focused pane while open
	pip  pipView  // picture in picture, see pip.go
	peek peekView // the peek overlay, see peek.go

	hints hintMode // hints mode, while on

	hooks hooksDialog // the Install hooks dialog and the pane notices

	gui     guiState      // gui.json as loaded, and as last saved
	welcome welcome       // the first-run card
	task    taskDialog    // the New task dialog, shown as modalTask
	ss      skillshareUI  // the skillshare popup, shown as modalSkillshare
	profile profileChoice // New tab's account picker

	review reviewView // the review view, shown in place of the panes
	// reader is a markdown file a pane linked to, shown in place of the
	// panes of tab readerWS.
	reader   mdview.View
	readerWS string
	readerID string    // the pane or tab whose machine has the reader's file
	fileLink *fileLoad // the file link on its way into the reader, nil for none
	// boardOn shows the board in place of the panes, opened over tab
	// boardWS; showing another tab closes it.
	boardOn bool
	boardWS string
	sends   agentSends // Send failures and Send review comments, fetching
	pastes  hostPastes // a --host window's image pastes
	// captures are the Servers view's Capture to chat runs that finished.
	captures captures
	// fleet is the fleet view over the panes and the agent panel.
	fleet fleetUI

	replyImg *replyImage // the reply sheet's image on its way, see reply.go

	notice    string          // the copy notice on screen, "" for none
	noticeAt  time.Time       // when it was shown
	noticeIn  image.Rectangle // the pane that copied, in the pane area
	noticeErr bool            // the notice says something failed

	dismiss   widget.Clickable // State.Notice's close button
	sideKeys  sidebarKeys      // focus_sidebar's mode, see sidebarfocus.go
	dismissed string           // the State.Notice closed here, hidden before the daemon clears it
	noticeTag int              // State.Notice's box, which keeps presses off the pane under it

	popupBack int // the backdrop under a popup, which keeps presses off the splits

	mon monitors // Monitor tabs' views, see monitor.go
}

// stepMonoSize runs a chat_text_ action on the terminal text: shows the
// new size now and keeps it in config.toml's [font] mono_size, as the
// Settings stepper does; reset removes the key.
func (u *ui) stepMonoSize(action string) {
	size := float64(u.th.MonoSize)
	switch action {
	case "chat_text_bigger":
		size = min(48, math.Round(size)+1)
	case "chat_text_smaller":
		size = max(6, math.Round(size)-1)
	default:
		size = config.DefaultMonoSize
	}
	u.th.MonoSize, u.cfg.Font.MonoSize = unit.Sp(size), size
	path := cmp.Or(u.cfg.Path, config.Path())
	u.writeConfig("terminal size", func() error {
		if size == config.DefaultMonoSize {
			return config.RemoveKey(path, "font", "mono_size")
		}
		return config.SetKey(path, "font", "mono_size", config.Number(size))
	})
}

// resizes keeps a window drag to a log line a second per pane.
var resizes = logs.Limiter{Every: time.Second}

// sendErrs keeps a lost connection from logging every message after it.
var sendErrs = logs.Limiter{Every: 10 * time.Second}

// send reports whether the backend took msg.
func (u *ui) send(msg any) bool {
	if f, ok := msg.(fromTab); ok {
		msg = f.open(u.b)
	}
	if u.pickTabProfile(msg) {
		return true
	}
	if u.welcome.on && byUser(msg) {
		u.endWelcome()
	}
	if k, ok := msg.(proto.SessionKill); ok {
		log.Printf("killing session %s", k.SessionID)
	}
	err := u.b.Send(msg)
	if err != nil {
		if ok, held := sendErrs.Allow("", time.Now()); ok {
			log.Printf("send %T: %q; %d more since the last line", msg, err, held)
		}
		_, typed := msg.(proto.Input)
		if r := (Refusal{}); errors.As(err, &r) {
			u.sendFailed(r.Error())
		} else if !u.offline && u.link().State == LinkUp && !typed && byUser(msg) && !errors.As(err, new(ConnLost)) {
			// Something the user did failed. Keys and background traffic
			// stay out: the disconnected dialog explains a lost connection.
			u.sendFailed(err.Error())
		}
	}
	return err == nil
}

func (u *ui) queueFocus(fs proto.FocusSession) {
	u.focusMu.Lock()
	u.focusReq = &fs
	u.focusMu.Unlock()
}

// applyFocus shows the requested session once the state has it.
func (u *ui) applyFocus(st *model.State) {
	u.focusMu.Lock()
	fs := u.focusReq
	ws := fs != nil && findWorkspace(st, fs.WorkspaceID) != nil
	paneReady := fs == nil || fs.Pane == "" || findPane(st, fs.Pane) != nil
	if fs != nil && paneReady && (ws || fs.WorkspaceID == "" && st.Session(fs.SessionID) != nil) {
		u.focusReq = nil
	} else if fs != nil && st.Session(fs.SessionID) != nil {
		u.nav.switchSession(st, fs.SessionID) // its tab is still on the way
		fs = nil
	} else {
		fs = nil
	}
	u.focusMu.Unlock()
	if fs != nil {
		u.nav.tabMode, u.nav.paneMode = false, false
		if ws {
			u.nav.attachSession(st, fs.WorkspaceID)
			if fs.Pane != "" && slices.Contains(u.nav.panes(st), fs.Pane) {
				u.nav.setFocus(fs.Pane)
			}
		} else {
			u.nav.switchSession(st, fs.SessionID)
		}
	}
}

// windowTitle is "<session> · pitwall", or "<session> · <host> · pitwall"
// on a Host.
func (u *ui) windowTitle() string {
	t := "pitwall"
	host := curHost()
	if h := u.hostOf(cmp.Or(u.nav.focused(), u.nav.workspace)); h != "" {
		host = h // a shared session's tab on another host
	}
	if host != "" {
		t = host + " · " + t
	}
	st := u.b.State()
	if s := st.Session(u.nav.session); s != nil {
		return s.Name + " · " + t
	}
	return t
}

// switcherKey runs one key in the open session switcher; the switcher's
// own shortcut closes it.
func (u *ui) switcherKey(st *model.State, e key.Event) {
	if u.nav.bind().Action(e) == "session_switcher" {
		if e.State == key.Press {
			u.sw.close()
		}
		return
	}
	r := u.sw.key(st, u.nav.focused(), e, time.Now())
	if r.send != nil {
		u.send(r.send)
	}
	if r.newSession != "" {
		u.nav.newSession = r.newSession
	}
	if r.show != "" {
		u.nav.switchSession(st, r.show)
	}
	if !u.sw.open {
		u.nav.swallow = e.Name // its release must not reach the pane
	}
}

// openRequested opens what the last key asked for: the session switcher
// the command palette or the find bar.
func (u *ui) openRequested(st *model.State, now time.Time) {
	if m := u.nav.sessionUI; m != "" {
		u.nav.sessionUI = ""
		u.sw.openAt(st, u.nav.session, m, now)
	}
	if u.nav.palette {
		u.nav.palette = false
		u.stopSearchAll()
		u.pal.search, u.pal.tabs = false, false
		u.pal.openAt(now)
	}
	if u.nav.tabSearch || u.nav.peekSearch {
		u.pal.peek = u.nav.peekSearch
		u.nav.tabSearch, u.nav.peekSearch = false, false
		u.stopSearchAll()
		u.pal.search, u.pal.tabs = false, true
		u.pal.openAt(now)
	}
	if u.nav.pathPick {
		u.nav.pathPick = false
		u.stopSearchAll()
		u.openPathPick(st, now)
	}
	if u.nav.searchAll {
		u.nav.searchAll = false
		u.pal.openAt(now)
		u.pal.search, u.pal.tabs = true, false
		u.all.preview = nil
		u.all.sent = ""
	}
	if u.nav.browse {
		u.nav.browse = false
		u.openCommandBrowser()
	}
	if u.nav.find {
		u.nav.find = false
		u.openFind()
	}
	if a := u.nav.hints; a != "" {
		u.nav.hints = ""
		u.openHints(a == "hints_all")
	}
	if a := u.nav.prAct; a == "second_opinion" {
		u.nav.prAct = ""
		u.secondOpinion(st, u.nav.workspace, "")
	} else if a == "council" {
		u.nav.prAct = ""
		if ws := findWorkspace(st, u.nav.workspace); ws != nil && u.councilBlocked(st, ws) == "" {
			u.askCouncil(st, ws.ID, "")
		}
	} else if a != "" {
		u.nav.prAct = ""
		u.prAction(st, u.nav.workspace, a)
	}
	u.runHandoff(st)
	if u.nav.cleanup {
		u.nav.cleanup = false
		u.openCleanup()
	}
	if u.nav.task {
		u.nav.task = false
		u.openTask(st, "")
	}
	if u.nav.addFolder {
		u.nav.addFolder = false
		u.modal.open(modalAddProject, "")
	}
	if u.nav.diff {
		u.nav.diff = false
		u.toggleReview(st)
	}
	if u.nav.board {
		u.nav.board = false
		u.toggleBoard()
	}
	if u.nav.fleet {
		u.nav.fleet = false
		u.toggleFleet()
	}
	if u.nav.skillshare {
		u.nav.skillshare = false
		u.toggleSkillshare(st)
	}
	if m := u.nav.machineLoad; m != "" {
		u.nav.machineLoad = ""
		u.setMachineLoad(m)
	}
	if u.nav.monitor {
		u.nav.monitor = false
		u.openMonitor()
	}
	if u.nav.monitorView {
		u.nav.monitorView = false
		u.toggleMonitor()
	}
	if a := u.nav.chatText; a != "" {
		u.nav.chatText = ""
		if u.chatTextKeys(st) {
			u.stepChatSize(a, now)
		} else {
			u.stepMonoSize(a)
		}
	}
	if u.nav.chatTerminal {
		u.nav.chatTerminal = false
		if ws := findWorkspace(st, u.nav.workspace); ws != nil && ws.Chat != "" && u.tui[ws.Chat] != nil {
			u.tuiFull(st, ws.Chat)
		} else if ws != nil && ws.Chat != "" {
			u.toggleChatTerminal(st, ws)
		} else if u.paneChatKey(st) {
			u.flipPaneChat(u.nav.focused())
		}
	}
	if u.nav.sidebarKeys {
		u.nav.sidebarKeys = false
		u.toggleSidebarKeys(st)
	}
	u.flushSidebarChange(st)
}

// sessionChanged tells the daemon which session the window shows, and
// starts the switch's fade when it is another one.
func (u *ui) sessionChanged(gtx gl.Context) {
	if u.nav.session == u.showSent || u.nav.session == "" {
		return
	}
	if u.showSent != "" && u.title != "" {
		u.switchAt = gtx.Now
	}
	u.showSent = u.nav.session
	u.send(proto.SessionShow{SessionID: u.nav.session})
}

func (u *ui) layout(gtx gl.Context) {
	u.applyPendingConfig()
	if u.th == nil {
		u.th = newTheme()
	}
	u.hosts = nil
	if h, ok := u.b.(Hoster); ok {
		u.hosts = h.Hosts()
		for i := range u.hosts {
			u.hosts[i].Color = u.cfg.HostColors[u.hosts[i].Name]
		}
	}
	// The board draws with the sidebar's hosts too, sidebar shown or not.
	if u.faces.Fetch == nil {
		u.faces.Fetch = u.agentAvatars()
	}
	u.sidebar.Faces = &u.faces
	u.sidebar.Hosts, u.sidebar.HostOf, u.sidebar.TabNumber = u.hosts, nil, nil
	if len(u.hosts) > 1 {
		u.sidebar.HostOf = u.hostOf
	}
	if n, ok := u.b.(Numberer); ok {
		u.sidebar.TabNumber = n.TabNumber
	}
	u.noteFocus(gtx.Now)
	if u.nav.rows == nil {
		u.nav.rows = func(st *model.State) []string { return u.sidebar.Rows(st, u.nav.session, u.nav.workspace) }
	}
	if u.nav.folded == nil {
		u.nav.folded = u.sidebar.KidsFolded
	}
	u.nav.machine = nil
	if len(u.hosts) > 1 {
		u.nav.machine = u.machineRank
	}
	if u.nav.inbox == nil {
		u.nav.inbox = func() bool { return u.sidebar.Inbox }
	}
	// Before navigation reads the order, and while the sidebar is hidden.
	u.sidebar.Inbox, u.sidebar.WorkingShelf = u.cfg.Sidebar.Inbox, u.cfg.Sidebar.WorkingShelf
	u.sidebar.SeparateWorkers = u.cfg.Sidebar.SeparateWorkers
	u.sidebar.HostSections = u.cfg.HostSections
	u.sidebar.HideSessions = !u.cfg.Sidebar.Sessions
	u.sidebar.SessionPreview = u.cfg.Sidebar.SessionPreview
	u.sidebar.HidePorts = !u.cfg.Sidebar.Ports
	u.sidebar.MachineLoad = u.cfg.Sidebar.MachineLoad
	u.sidebar.TabSidebar = u.nav.sidebarTabs
	u.sidebar.GroupSidebar = u.nav.sidebarFolders
	u.sidebar.CloseDoneWorkers = u.link().Level >= proto.CloseDoneWorkersLevel
	u.sidebar.AllowWeb = u.link().Level >= proto.TrustLevel
	u.sidebar.MergeGreen = u.link().Level >= proto.MergeWhenGreenLevel
	u.sidebar.Forks = u.link().Level >= proto.ForkLevel
	u.sidebar.Recap = u.link().Level >= proto.CacheRecapLevel
	u.sidebar.Moves = u.canMove()
	if u.sidebar.Slash == nil {
		u.sidebar.Slash = new(chatin.SlashMenu)
	}
	// why: before drawing; the board's cards read it while the sidebar is hidden.
	u.sidebar.Answers = u.canAnswer()
	u.sidebar.Shelves = u.link().Level >= proto.InboxLevel
	st, syncedHosts, hasSynced := u.snapshot()
	u.syncSidebarRev(&st)
	u.sidebar.DevProxyPort = st.DevProxyPort
	u.sidebar.RemoteDevProxyPort = u.remoteDevProxyPort()
	u.sidebar.SlashCommands = func(ws, pane string) ([]session.Command, model.Provider) { return u.replyCommands(&st, ws, pane) }
	for _, p := range u.panes {
		p.rect = image.Rectangle{}
	}
	link := u.link()
	u.syncLink(link)
	u.offline = link.State != LinkUp
	u.nav.sync(&st)
	u.syncFleetScope(&st)
	u.applyFocus(&st)
	if m, ok := u.b.(Mover); ok {
		for _, f := range m.TakeMoves() {
			u.nav.focusDir(&st, f.Pane, f.Dir)
		}
	}
	u.applyJump(&st)
	u.pollCrewSendResults()
	u.syncFleetRespawn(&st)
	if OpenBoard && !u.boardOn && u.nav.workspace != "" {
		OpenBoard = false
		u.toggleBoard()
	}
	if OpenFleet != "" && !u.fleet.on && u.nav.workspace != "" {
		u.fleet.view.Selected, OpenFleet = OpenFleet, ""
		u.toggleFleet()
	}
	if OpenPanel && u.nav.workspace != "" {
		OpenPanel = false
		u.nav.setPanel(true)
	}
	if PeekTab != "" && u.nav.workspace != "" {
		u.openPeek(&st, PeekTab, "")
		PeekTab = ""
	}
	if OpenSkillshare != "" && u.nav.workspace != "" {
		u.demoSkillshare(&st)
	}
	u.showHost()
	u.openRequested(&st, gtx.Now)
	u.keepSidebarKeys()

	wasVisible := u.nav.switcherVisible()
	wasMode, wasPane := u.nav.tabMode, u.nav.paneMode
	defer func() {
		if u.nav.tabMode != wasMode || u.nav.paneMode != wasPane {
			gtx.Execute(op.InvalidateCmd{}) // draw the mode pill's new state now
		}
	}()
	// A dialog takes every key: none of the window's shortcuts run behind it.
	dialog := u.modal.kind != modalNone
	// A peek covers the page, so its keys, Escape first, are the peek's.
	// So does the disconnected dialog: nothing behind it would reach the daemon.
	if !u.sw.open && !u.pal.open && !u.browser.open && !dialog && !u.offline && !u.sidebar.Focused() && u.nav.peek == "" {
		u.settingsKeys(gtx) // before the shortcuts, so a chord being recorded is not run
		if !u.settings.Shown() {
			u.reader.Keys(gtx)
		}
		u.reviewKeys(gtx, &st)
	}
	for id, p := range u.panes {
		u.focusClicks(gtx, p, id)
	}
	palEdChanged := u.paletteEdUpdate(gtx, &st)
	now := gtx.Now
	u.nav.onKeyAction = func(st *model.State, a config.Action) any { return u.windowOp(st, a, now) }
	for u.modal.kind == modalNone && !u.offline {
		u.nav.paneChatKey, u.nav.chatTextKey, u.nav.fleetKey = u.paneChatKey(&st), u.chatTextKeys(&st), u.fleetKeys(&st)
		filters := append(u.nav.keyFilters(&st), u.popupFilters()...)
		if u.fleetShown() && u.nav.peek != "" {
			filters = append(filters, key.Filter{Name: key.NameSpace})
		}
		if u.sw.open || u.pal.open || u.hints.on || u.browser.open || u.sidebar.Focused() && !u.sidebar.Editing() {
			all := key.ModAlt | key.ModShift | key.ModCtrl | key.ModSuper | key.ModCommand
			filters = append(filters, key.Filter{Optional: all}, key.Filter{Name: key.NameTab, Optional: all})
		}
		ev, ok := gtx.Event(asFilters(filters)...)
		if !ok {
			break
		}
		u.sidebar.HideHover() // keyboard navigation
		mods, _ := gotoKeys(u.nav.bind())
		u.hint.key(ev.(key.Event), mods, gtx.Now)
		if u.browser.open {
			u.commandBrowserKey(gtx, ev.(key.Event))
			continue
		}
		if u.pal.open {
			ke := ev.(key.Event)
			if !(palEdChanged && u.paletteEditable() && isPrintablePaletteKey(ke)) {
				u.paletteKey(&st, ke)
				u.pal.syncEditor()
			}
			st, syncedHosts, hasSynced = u.snapshot()
			u.nav.sync(&st)
			u.openRequested(&st, gtx.Now)
			continue
		}
		if u.sw.open {
			u.switcherKey(&st, ev.(key.Event))
			st, syncedHosts, hasSynced = u.snapshot()
			u.nav.sync(&st)
			continue
		}
		if u.hints.on && u.hintKey(gtx, &st, ev.(key.Event)) {
			continue
		}
		// The open agent switcher takes its keys first: Ctrl's release, Shift+Tab.
		if !u.nav.agents.isOpen() && (u.settingsShortcut(ev.(key.Event)) || u.fleetKey(ev.(key.Event)) || u.sidebarKey(&st, ev.(key.Event))) {
			continue
		}
		if !u.nav.agents.isOpen() && u.popupKey(&st, ev.(key.Event)) {
			continue
		}
		if msg := u.nav.key(&st, ev.(key.Event)); msg != nil {
			// A key queued after a tab switch is for the new tab, which the
			// monitor no longer covers.
			if _, in := msg.(proto.Input); in && u.nav.peek == "" &&
				(u.mon.on && u.nav.workspace == u.mon.ws || u.fleetShown() ||
					u.boardOn && u.nav.workspace == u.boardWS) {
				continue
			}
			u.sendOrAsk(&st, msg)
			// Keys queued behind this one act on the state it produced.
			st, syncedHosts, hasSynced = u.snapshot()
			u.nav.sync(&st)
		}
		u.openRequested(&st, gtx.Now) // the keys after this one are the switcher's or the palette's
	}
	u.nav.onKeyAction = nil
	u.syncCovering()
	if prev := u.showSent; prev != "" && prev != u.nav.session && st.Session(prev) == nil {
		log.Printf("session %s ended; the window shows %s", prev, u.nav.session)
	}
	u.keepSidebarKeys()
	u.showHost()
	u.sessionChanged(gtx)
	u.markSeen(&st)
	u.writeClipboard(gtx, st.Clipboard)
	if !wasVisible && u.nav.switcherVisible() {
		u.shownAt = gtx.Now
	}
	if id := u.nav.renameTab; id != "" {
		u.nav.renameTab = ""
		if w := findWorkspace(&st, id); w != nil {
			u.sidebar.StartRename(w.ID, tabTitle(*w))
		}
	}
	u.pruneSidebar(&st, u.confirmedHosts(&st, syncedHosts, hasSynced, link))
	hidden := u.sidebarHidden(&st)
	if !u.sidebarInit && u.nav.workspace != "" {
		u.sidebarInit = true
		u.sidebarShown = hidden
	} else if hidden != u.sidebarShown {
		u.sidebarShown = hidden
		u.slideAt = gtx.Now
	}
	if u.sidebar.Dragging() {
		// Before the panes, which would take Escape as input.
		if _, ok := gtx.Event(key.Filter{Name: key.NameEscape}); ok {
			u.sidebar.CancelDrag()
		}
	}
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: &u.modeTag}); !ok {
			break
		}
	}
	event.Op(gtx.Ops, &u.modeTag)
	if u.pal.open {
		u.panel.view.Blur()
	}
	// While the link is down the disconnected dialog holds focus; an
	// overlay taking it back each frame would make them trade it forever.
	if !u.offline && u.paletteEditable() {
		if !gtx.Focused(&u.pal.ed) {
			gtx.Execute(key.FocusCmd{Tag: &u.pal.ed})
		}
	} else if !u.offline && (u.nav.tabMode || u.nav.paneMode || u.sw.open || u.nav.agents.isOpen() || u.browser.open || u.pal.open || u.hints.on || u.sidebar.Focused() && !u.sidebar.Editing()) && !gtx.Focused(&u.modeTag) {
		gtx.Execute(key.FocusCmd{Tag: &u.modeTag})
	}
	paint.Fill(gtx.Ops, u.th.Bg)
	sw := gtx.Dp(sidebarWidth)
	// The panes take their final width at once, so the PTYs resize once.
	// The sidebar slides in or out and pushes them along; the agent panel
	// slides in from the right edge (aide's 200ms ease-out).
	u.syncCrewAutoOpen(&st)
	u.flushSidebarChange(&st)
	shown := u.slide(gtx, u.slideAt, !hidden) // how much of the sidebar shows
	sideOpen := u.nav.panelOpen() && !u.settings.Shown() && !u.review.on && !u.fleetShown()
	if u.nav.workspace != u.panelWS {
		// why: a slide here would show one tab's panel leaving with another tab's content
		u.panelWS, u.panelShown, u.panelAt = u.nav.workspace, sideOpen, time.Time{}
	} else if sideOpen != u.panelShown {
		u.panelShown, u.panelAt = sideOpen, gtx.Now
	}
	pshown := u.slide(gtx, u.panelAt, sideOpen)
	left := 0
	if !hidden {
		left = sw + 1
	}
	area := image.Rectangle{Min: image.Pt(left, 0), Max: gtx.Constraints.Max}
	var side image.Rectangle // the agent panel, right of the panes
	if pshown > 0 {
		if pw := panelWidth(area.Dx(), gtx.Dp(panel.Width)+1, gtx.Dp(panel.MinWidth)+1, gtx.Dp(minPaneArea)); pw > 0 {
			if sideOpen {
				area.Max.X -= pw
			}
			x := gtx.Constraints.Max.X - int(float32(pw)*pshown+0.5)
			side = image.Rectangle{Min: image.Pt(x, 0), Max: image.Pt(x+pw, gtx.Constraints.Max.Y)}
		}
	}
	edge := int(float32(sw+1)*shown + 0.5) // the sidebar's right edge now
	visible := image.Rectangle{Min: image.Pt(edge, 0), Max: gtx.Constraints.Max}
	if !side.Empty() {
		visible.Max.X = side.Min.X
	}
	pc := clip.Rect(visible).Push(gtx.Ops)
	u.contentOrigin = area.Min.Add(image.Pt(edge-left, 0))
	off := op.Offset(u.contentOrigin).Push(gtx.Ops)
	pgtx := gtx
	pgtx.Constraints = gl.Exact(area.Size())
	// Another session fades in, so the change of context shows.
	fade := anim.At(gtx, u.switchAt, anim.Long)
	fo := paint.PushOpacity(gtx.Ops, 0.25+0.75*fade)
	u.keepFind(&st)
	if u.settings.Shown() || u.reader.On() || u.review.on || u.boardOn || u.fleetShown() || u.mon.on {
		u.paneMenu.close()
		if u.nav.peek != "" {
			u.showPanes(map[string]bool{u.nav.peek: true}) // no pane under the page or the board
		}
	}
	inPanes := false
	if u.settings.Shown() {
		u.layoutSettings(pgtx, &st)
	} else if u.reader.On() {
		u.layoutReader(pgtx, &st)
	} else if u.review.on {
		u.layoutReview(pgtx, &st)
	} else if u.boardOn {
		u.layoutBoard(pgtx, &st)
	} else if u.mon.on {
		u.layoutMonitorView(pgtx, &st)
	} else if u.fleetShown() {
		u.layoutFleet(pgtx, &st)
	} else {
		u.layoutPanes(pgtx, &st)
		u.drawWelcome(pgtx, &st)
		u.drawPiP(pgtx, &st)
		inPanes = true
	}
	if !u.fleetShown() && u.fleet.shown {
		u.fleet.shown = false
		u.fleet.view.Focus()
		u.fleet.view.ResetMotion()
	}
	fo.Pop()
	u.syncMonitors(&st)
	u.takeFile(pgtx)
	u.takeSends(pgtx, &st)
	u.takeHandoffs(&st)
	u.tickReplyImage()
	if n := u.updates.takeNote(); n != "" {
		u.sendFailed(n)
	}
	if u.nav.noLastPrompt {
		u.nav.noLastPrompt = false
		u.showNotice(pgtx, "No prompt pane is open", image.Rectangle{Max: pgtx.Constraints.Max})
	}
	u.applyDone(&st)
	u.drawNotice(pgtx)
	staleBottom := u.drawStaleNotice(pgtx, &st)
	u.drawDone(pgtx)
	u.drawStateNotice(pgtx, cmp.Or(st.Notice, u.limits.shown(), u.sends.err), staleBottom)
	if inPanes {
		u.layoutForm(pgtx, &st)
	}
	off.Pop()
	pc.Pop()
	u.layoutPanel(gtx, &st, side)
	if u.nav.tabMode || u.nav.paneMode {
		u.drawModePill(gtx, area)
	}

	u.sidebar.SkillshareWaiting = u.tickSkillshare(gtx, &st)
	u.sidebar.Skillshare = ssShown
	if edge > 0 {
		so := op.Offset(image.Pt(edge-sw-1, 0)).Push(gtx.Ops)
		u.picker.at = image.Pt(edge-sw-1+sw-gtx.Dp(44), gtx.Dp(50)) // under the header's +
		sgtx := gtx
		sgtx.Constraints = gl.Exact(image.Pt(sw, gtx.Constraints.Max.Y))
		u.sidebar.Update, u.sidebar.Host, u.sidebar.RepoIcons = u.updateLabel(), u.sessionHost(u.nav.session), u.repoIcons() // the session's host: a shared session's is this machine

		u.sidebar.Window = gtx.Constraints.Max
		mods, digits := gotoKeys(u.nav.bind())
		on, at := u.hint.shown(mods, gtx.Now)
		if !on {
			digits = [9]bool{}
			if !at.IsZero() {
				gtx.Execute(op.InvalidateCmd{At: at})
			}
		}
		u.sidebar.Numbers = digits
		u.sidebar.GH = ghInstalled()
		u.sidebar.Installed = reviewersInstalled()
		u.sidebar.Council = func(ws model.Workspace) string { return u.councilBlocked(&st, &ws) }
		u.sidebar.ShowCost = u.cfg.ShowCost
		u.sidebar.Profiles = u.cfg.Profiles
		u.sidebar.Limits = nil
		if u.cfg.LimitsInSidebar {
			u.sidebar.Limits = u.limits.get()
		}
		u.syncSidebarRev(&st)
		u.sidebar.BoardOn = u.boardOn
		u.sidebar.MonitorOn = u.mon.on
		u.sidebar.NeedYou = u.cachedNeedYou(&st, gtx.Now)
		u.sidebar.Pane = u.nav.focused()
		u.sidebar.PiP = ""
		if p := findPane(&st, u.nav.pip); p != nil {
			u.sidebar.PiP = p.WorkspaceID
		}
		u.sidebar.Hints = u.sidebarHints()
		u.usage.prune(&st)
		invalidate := u.invalidate
		if invalidate == nil {
			invalidate = func() {}
		}
		u.sidebar.Usage = func(ws string) *flow.Usage { return u.usage.of(&st, ws, invalidate) }
		u.sidebar.DriverLabel = chatin.DriverLabel
		u.sidebar.CrewFeed = func(ws string) *flow.Feed { return u.crewFeed(&st, ws, invalidate) }
		for _, ev := range drawSidebar(sgtx, &u.sidebar, u.th, &st, u.nav.session, u.nav.workspace) {
			u.sidebarPointer(&st, ev)
		}
		paint.FillShape(gtx.Ops, u.th.Border, clip.Rect{Min: image.Pt(sw, 0), Max: image.Pt(sw+1, area.Max.Y)}.Op())
		so.Pop()
	} else {
		u.sidebar.CloseReply() // a hidden sheet would keep the keys from the panes
	}

	u.drawPeek(gtx, &st)
	u.layoutPicker(gtx, &st)
	u.layoutModal(gtx, &st)
	if u.hostPages(&st, gtx.Now) { // after the dialog, which may just have closed on one
		gtx.Execute(op.InvalidateCmd{})
	}
	u.tickReview(gtx, &st)
	u.drawSessions(gtx, &st)
	u.drawPalette(gtx, &st)
	u.drawCommandBrowser(gtx, &st)
	u.drawAgentSwitcher(gtx, &st)
	if u.nav.switcherVisible() {
		u.drawSwitcher(gtx, &st)
		if u.nav.pinned {
			for {
				ev, ok := gtx.Event(pointer.Filter{Target: &u.closeTag, Kinds: pointer.Press})
				if !ok {
					break
				}
				if _, ok := ev.(pointer.Event); ok {
					u.nav.altHeld, u.nav.pinned = false, false
				}
			}
			// The press still reaches what is under it.
			cl := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
			pass := pointer.PassOp{}.Push(gtx.Ops)
			event.Op(gtx.Ops, &u.closeTag)
			pass.Pop()
			cl.Pop()
		}
	}
	u.layoutLink(gtx, &st, link)
	if u.notifications != nil {
		u.notifications.setView(nil, u.doneView(&st), u.nav.session)
	}
}

func asFilters(fs []key.Filter) []event.Filter {
	out := make([]event.Filter, len(fs))
	for i, f := range fs {
		out[i] = f
	}
	return out
}

func hostsSig(hs []sidebar.HostInfo) uint64 {
	h := fnv.New64a()
	var b [1]byte
	for _, hi := range hs {
		h.Write([]byte(hi.Name))
		h.Write([]byte{0})
		if hi.Up {
			b[0] = 1
		} else {
			b[0] = 0
		}
		h.Write(b[:])
		h.Write([]byte(hi.Note))
		h.Write([]byte{0})
		if hi.Login != nil {
			h.Write([]byte(hi.Login.URL))
			h.Write([]byte{1})
		}
		h.Write([]byte(hi.Color))
		h.Write([]byte{0})
		for _, s := range hi.Sessions {
			h.Write([]byte(s))
			h.Write([]byte{0})
		}
		h.Write([]byte{1})
	}
	return h.Sum64()
}

func (u *ui) syncSidebarRev(st *model.State) {
	if st.Version == 0 {
		u.sidebar.Rev = 0
		return
	}
	hsig := hostsSig(u.hosts)
	// why: markSeen changes st without a new Version, and the sidebar caches by Rev.
	if u.sidebarRev == 0 || st.Version != u.lastStateVer || hsig != u.lastHostSig || u.seenLocal != u.lastSeenLocal {
		u.sidebarRev++
		u.lastStateVer, u.lastHostSig, u.lastSeenLocal = st.Version, hsig, u.seenLocal
	}
	u.sidebar.Rev = u.sidebarRev
}

func (u *ui) cachedNeedYou(st *model.State, now time.Time) int {
	if u.sidebar.Rev != 0 && u.needYouRev == u.sidebar.Rev && (u.needYouAt.IsZero() || now.Before(u.needYouAt)) {
		return u.needYou
	}
	u.needYou = board.NeedCount(st, u.boardHosts(st), now)
	u.needYouRev = u.sidebar.Rev
	var soonest time.Time
	for _, w := range st.Workspaces {
		if w.SnoozedUntil.After(now) && (soonest.IsZero() || w.SnoozedUntil.Before(soonest)) {
			soonest = w.SnoozedUntil
		}
	}
	u.needYouAt = soonest
	return u.needYou
}

func (u *ui) sidebarEvent(st *model.State, ev sidebar.Event) {
	switch e := ev.(type) {
	case sidebar.SelectWorkspace:
		u.settings.Hide()
		u.review.hide()
		u.reader.Close()
		u.boardOn, u.mon.on = false, false
		u.nav.selectWorkspace(st, e.WorkspaceID, e.PaneID)
	case sidebar.OpenForm:
		u.send(proto.ReopenSignOff{WorkspaceID: e.WorkspaceID})
	case sidebar.ForkPane:
		u.send(proto.ForkPane{Pane: e.Pane})
	case sidebar.MoveToWorktree:
		u.openMove(st, e.WorkspaceID, "")
	case sidebar.NewTabOnHost:
		u.openOn(st, e.Host)
	case sidebar.NewTab:
		if e.Loose && len(u.hosts) > 1 {
			u.openPicker(st)
			break
		}
		if e.Loose {
			u.send(u.nav.looseTab(st))
			break
		}
		u.send(u.nav.newTab(st, e.After, e.GroupID))
	case sidebar.MoveToGroup:
		for _, id := range e.WorkspaceIDs {
			u.send(proto.SetSessionGroup{WorkspaceID: id, GroupID: e.GroupID})
		}
	case sidebar.NewGroup:
		u.send(proto.NewGroup{Name: "New group", WorkspaceIDs: e.WorkspaceIDs})
	case sidebar.RenameGroup:
		u.send(proto.RenameGroup{GroupID: e.GroupID, Name: e.Name})
	case sidebar.Ungroup:
		u.send(proto.DeleteGroup{GroupID: e.GroupID})
	case sidebar.DetachSession:
		u.send(proto.DetachSession{WorkspaceID: e.WorkspaceID, Detached: true})
	case sidebar.AttachSession:
		u.send(proto.DetachSession{WorkspaceID: e.WorkspaceID, Detached: false})
		u.nav.attachSession(st, e.WorkspaceID)
	case sidebar.KillSession:
		u.sendOrAsk(st, proto.KillSession{WorkspaceID: e.WorkspaceID})
	case sidebar.GroupByFolder:
		u.send(proto.GroupByFolder{WorkspaceID: e.WorkspaceID})
	case sidebar.DeleteWorkspace:
		u.openDelete(st, e.WorkspaceID)
	case sidebar.AddProject:
		u.modal.open(modalAddProject, "")
	case sidebar.OpenSettings:
		u.openSettings()
	case sidebar.ToggleSkillshare:
		u.toggleSkillshare(st)
	case sidebar.RunUpdate:
		if u.updates.label() == "" && u.windowBehind() {
			u.relaunchWindow(st)
			break
		}
		if u.updates.label() == "" && u.daemonBehind() {
			u.modal.open(modalRestart, "")
			break
		}
		name := ""
		if s := st.Session(u.nav.session); s != nil {
			name = s.Name
		}
		u.relaunched = u.updates.click(name, u.nav.workspace, func() {
			if u.invalidate != nil {
				u.invalidate()
			}
		})
	case sidebar.ShowSession:
		u.settings.Hide()
		u.review.hide()
		u.nav.switchSession(st, e.SessionID)
	case sidebar.OpenSessions:
		u.sw.openAt(st, u.nav.session, "pick", time.Now())
	case sidebar.NewWorktreeSession:
		u.openNewWorktree(st, e.GroupID)
	case sidebar.NewTaskIn:
		u.openTask(st, e.GroupID)
	case sidebar.DropTask:
		if e.Start {
			u.nav.expectSession(st)
		}
		u.send(proto.DropTask{ID: e.ID, Start: e.Start})
	case sidebar.SetProjectAppearance:
		u.send(proto.SetProjectAppearance{ProjectID: e.ProjectID, Icon: e.Icon, Color: e.Color})
	case sidebar.MoveSession:
		u.send(proto.MoveSession{WorkspaceID: e.WorkspaceID, GroupID: e.GroupID, Before: e.Before})
	case sidebar.MoveGroup:
		u.send(proto.MoveGroup{GroupID: e.GroupID, Before: e.Before})
	case sidebar.CloseDoneWorkers:
		u.send(proto.CloseDoneWorkers{WorkspaceID: e.WorkspaceID})
	case sidebar.AllowWebAccess:
		u.send(proto.AllowWebAccess{WorkspaceID: e.WorkspaceID})
	case sidebar.CloseTab:
		u.sendOrAsk(st, proto.CloseTab{WorkspaceID: e.WorkspaceID})
	case sidebar.Peek:
		u.openPeek(st, e.WorkspaceID, e.PaneID)
	case sidebar.PictureInPicture:
		if p := findPane(st, u.nav.pip); p != nil && p.WorkspaceID == e.WorkspaceID {
			u.nav.pip = ""
		} else {
			u.nav.pip = u.nav.focusIn(st, e.WorkspaceID)
		}
	case sidebar.SetHostColor:
		u.setHostColor(e.Host, e.Color)
	case sidebar.SetTabOptions:
		u.send(proto.SetTabOptions{WorkspaceID: e.WorkspaceID, Pinned: e.Pinned, Color: e.Color})
	case sidebar.SetInbox:
		u.send(proto.SetTabInbox(e))
	case sidebar.SetView:
		u.setSidebarView(e.Inbox)
	case sidebar.SetMachineLoad:
		u.setMachineLoad(e.Mode)
	case sidebar.SetTabSidebar:
		u.nav.setTabSidebar(e.WorkspaceID, e.Mode)
		u.flushSidebarChange(st)
	case sidebar.SetGroupSidebar:
		u.nav.setFolderSidebar(e.GroupID, e.Mode)
		u.flushSidebarChange(st)
	case sidebar.RenameTab:
		u.send(proto.RenameTab{WorkspaceID: e.WorkspaceID, Name: e.Name})
	case sidebar.ViewDiff:
		u.nav.selectWorkspace(st, e.WorkspaceID, "")
		u.openReview(st, e.WorkspaceID, "")
	case sidebar.Answer:
		u.send(proto.Answer{Pane: e.PaneID, At: e.At, Allow: e.Allow})
	case sidebar.Press:
		u.send(proto.Press{Pane: e.PaneID, At: e.At, Label: e.Label})
	case sidebar.RequestChanges:
		// why: queued like Send failures, so it waits for the user to answer the plan dialog.
		if p := findPane(st, e.PaneID); p != nil {
			u.sends.mu.Lock()
			u.sends.done = append(u.sends.done, agentSend{ws: p.WorkspaceID, pane: p.ID, act: "request_changes", text: e.Text})
			u.sends.mu.Unlock()
			if u.invalidate != nil {
				u.invalidate()
			}
		}
	case sidebar.Reply:
		u.reply(st, e)
	case sidebar.OpenLogin:
		openLink(e.URL)
	case sidebar.RetryHosts:
		if l, ok := u.b.(Linker); ok {
			l.Reconnect()
		}
	case sidebar.ToggleBoard:
		u.toggleBoard()
	case sidebar.ToggleMonitor:
		u.toggleMonitor()
	case sidebar.CloseBoard:
		u.boardOn = false
	case sidebar.AttachImage:
		u.attachImage(st, e)
	case sidebar.RestartRecap:
		u.send(proto.CacheRecap{Pane: e.Pane})
	case sidebar.CancelResume:
		for _, a := range st.Activities {
			if a.WorkspaceID == e.WorkspaceID && !a.Resumes.IsZero() {
				u.send(proto.CancelResume{Pane: a.PaneID})
			}
		}
	case sidebar.ViewFileDiff:
		u.nav.selectWorkspace(st, e.WorkspaceID, "")
		if curHost() == "" {
			u.openReview(st, e.WorkspaceID, e.Path)
		} else if m := u.nav.fileDiff(st, e.WorkspaceID, e.Path); m != nil {
			u.send(m)
		}
	case sidebar.CreatePR:
		if m := u.nav.review(st, e.WorkspaceID, "create_pr"); m != nil {
			u.send(m)
		}
	case sidebar.OpenPR:
		u.prAction(st, e.WorkspaceID, "open_pr")
	case sidebar.OpenCompare:
		if c := st.Stats[e.WorkspaceID].Compare; c != "" {
			openLink(c)
		}
	case sidebar.OpenPort:
		if e.URL != "" {
			openLink(e.URL)
		} else {
			openLink(fmt.Sprintf("http://localhost:%d", e.Port))
		}
	case sidebar.MergePR:
		u.prAction(st, e.WorkspaceID, "merge_pr")
	case sidebar.MergeWhenGreen:
		u.prAction(st, e.WorkspaceID, "merge_when_green")
	case sidebar.ClearMergeGreen:
		u.send(proto.MergeWhenGreen{WorkspaceID: e.WorkspaceID})
	case sidebar.RerunChecks:
		u.prAction(st, e.WorkspaceID, "rerun_checks")
	case sidebar.SendFailures:
		u.prAction(st, e.WorkspaceID, "send_failures")
	case sidebar.SendReview:
		u.prAction(st, e.WorkspaceID, "send_review")
	case sidebar.SecondOpinion:
		u.secondOpinion(st, e.WorkspaceID, e.Agent)
	case sidebar.AskCouncil:
		u.askCouncil(st, e.WorkspaceID, "")
	case sidebar.Archive:
		u.modal.open(modalDelete, e.WorkspaceID)
		u.modal.archive, u.modal.removeBranch = true, true
	}
}

func (u *ui) layoutPanes(gtx gl.Context, st *model.State) {
	live := map[string]bool{}
	if p := u.nav.peek; p != "" {
		live[p] = true // drawPeek draws it over the panes
	}
	clear(u.drawn)
	defer func() { // a pane no longer drawn has lost focus
		for id, c := range u.composers {
			if !u.drawn[id] { // a tab switch or Alt+T hid it: its popover goes too
				c.CloseMenu()
			}
		}
		if ws := findWorkspace(st, u.nav.workspace); ws == nil || ws.Chat == "" || !u.drawn[ws.Chat] {
			u.chatHead.closeTools()
		}
		for id, h := range u.paneHeads {
			if !u.drawn[id] {
				h.closeTools()
			}
		}
		u.showPanes(live)
		for id, p := range u.panes {
			if live[id] {
				continue
			}
			if b := p.view.Blur(); b != nil {
				u.send(proto.Input{Pane: id, Data: b})
			}
		}
	}()
	ws := findWorkspace(st, u.nav.workspace)
	if ws == nil {
		u.paneMenu.close()
		if st.Session(u.nav.session) != nil { // every tab detached
			u.emptyState(gtx, "Open a tab   "+firstChord(u.nav.bind().Global["new_tab"]), func() { u.send(u.nav.newTab(st, "", "")) })
		}
		return
	}
	tab := shownTab(ws)
	var root *layout.Node
	tabID := ""
	if tab != nil {
		root, tabID = tab.Layout, tab.ID
	}
	if u.drag != nil && u.dragWS == ws.ID && u.dragTab == tabID && (u.dragUntil == 0 || st.Version <= u.dragUntil) {
		root = u.drag
	} else {
		u.drag = nil
	}
	if c := findChat(st, ws.Chat); ws.Chat != "" && (c == nil || c.Terminal == "" || root == nil || u.tui[ws.Chat] != nil) {
		u.paneMenu.close()
		u.layoutChat(gtx, st, ws)
		return
	} else if ws.Chat != "" {
		// The terminal view: its bar, then the tab's one pane as any tab's.
		bar := u.layoutTerminalBar(gtx, st, ws)
		defer op.Offset(image.Pt(0, bar)).Push(gtx.Ops).Pop()
		gtx.Constraints.Max.Y = max(0, gtx.Constraints.Max.Y-bar)
		gtx.Constraints.Min.Y = min(gtx.Constraints.Min.Y, gtx.Constraints.Max.Y)
	}
	if ws.Monitor {
		u.paneMenu.close()
		u.layoutMonitor(gtx, st, ws.ID, ws)
		return
	}
	if root == nil {
		u.paneMenu.close()
		u.emptyState(gtx, "Open a terminal   "+firstChord(u.nav.bind().Global["split_right"]), func() {
			u.nav.expectPane(st)
			u.send(proto.OpenPane{WorkspaceID: ws.ID, TabID: tabID})
		})
		return
	}

	unseen := map[string]model.Activity{}
	for _, a := range st.Activities {
		if a.Unseen && a.WorkspaceID == ws.ID && ws.Council.Seat(a.PaneID) == nil {
			unseen[a.PaneID] = a
		}
	}
	// Pane frames sit pane_margin in from the edges and pane_gap apart on
	// the canvas's surface fill; the dividers are the gaps.
	m, gap := gtx.Dp(unit.Dp(u.cfg.PaneMargin)), gtx.Dp(unit.Dp(u.cfg.PaneGap))
	area := layout.Rect{X: m, Y: m, W: max(0, gtx.Constraints.Max.X-2*m), H: max(0, gtx.Constraints.Max.Y-2*m)}
	paint.FillShape(gtx.Ops, u.th.Surface, clip.Rect{Max: gtx.Constraints.Max}.Op())
	focused := u.nav.focused()
	if u.keysHeld(st) || u.nav.peek != "" {
		focused = "" // a dialog, a rename field, tab mode, the palette, a form, hints mode, a pane menu, the browser or a peek holds key focus
	}
	findFocus := focused != "" && focused == u.find.pane
	if u.find.pane != "" {
		focused = "" // the find bar holds key focus
	}
	u.nav.area = area
	zoom := u.nav.zoomed()
	if zoom != "" {
		root = layout.Leaf(zoom)
	}
	// A lone pane flush with the edges needs no frame.
	sole := root.Pane != "" && m == 0
	order := panesOf(root)
	if pop := u.nav.popup(); pop != "" {
		order = append(order, pop)
	}
	hints := u.layoutHints(st, ws.ID, order)
	rects := rectsOf(root, area, gap)
	split := len(rects) > 1
	active := u.nav.focused()
	for id, r := range rects {
		live[id] = true
		p, pn := u.paneView(st, id), findPane(st, id)
		p.view.SetHints(u.hints.on && slices.Contains(u.hints.panes, id), hints[id])
		var att *model.Activity
		if a, ok := unseen[id]; ok {
			att = &a
		}
		dim := u.dimPane(split, active, id)
		if u.paneChatShown(st, ws, id) {
			u.layoutPaneChat(gtx, st, ws, p, id, r, id == focused, sole)
			u.drawPaneVeil(gtx, p, r, sole, split, dim)
			continue
		}
		u.layoutPane(gtx, st, p, id, r, id == focused, findFocus && id == u.find.pane, sole, att)
		if pn != nil && pn.HooksMissing && !u.welcome.on && u.hooksNotice() { // the welcome card offers the install already
			u.drawHooksNotice(gtx, p, r)
		}
		if id == zoom {
			u.drawZoomHint(gtx, r)
		}
		u.drawPaneVeil(gtx, p, r, sole, split, dim)
	}
	pop := u.nav.popup()
	if pop != "" && ws.Popup != nil && ws.Popup.Pane == pop {
		live[pop] = true
	}
	for id, p := range u.panes {
		if !live[id] {
			p.view.DropImages()
		}
		if !live[id] && findPane(st, id) == nil {
			delete(u.panes, id)
			delete(u.paneHeads, id)
		}
	}
	u.layoutDividers(gtx, ws.ID, tabID, root, area, gap)
	if live[pop] {
		u.paneView(st, pop).view.SetHints(u.hints.on && slices.Contains(u.hints.panes, pop), hints[pop])
		u.layoutPopup(gtx, st, *ws.Popup, area, pop == focused, findFocus && pop == u.find.pane)
	}
	u.layoutPaneMenu(gtx, st)
}

// paneView is pane id's view, set up for this frame.
func (u *ui) paneView(st *model.State, id string) *paneUI {
	p := u.panes[id]
	if p == nil {
		p = &paneUI{}
		u.panes[id] = p
	}
	p.view.Keys = u.nav.bind()
	p.view.CopyOnSelect = u.cfg.CopyOnSelect
	p.view.Links = u.cfg.Links
	pn := findPane(st, id)
	p.view.PasteImages = pn != nil && pastesImages(pn.Provider)
	p.view.HostPaste = true // save local and remote clipboard images through the daemon
	p.view.HoldPaste = func(text string) bool { return pasteAsks(text, u.hostOf(id), id, u.moved, time.Now()) }
	return p

}

// pastesImages reports whether prov's agent attaches an image whose path
// is pasted to it; pitwall saves a clipboard image through the daemon for
// those, so it works when the agent runs on another machine.
func pastesImages(prov model.Provider) bool {
	return prov == model.ProviderClaude || prov == model.ProviderCodex || prov == model.ProviderAntigravity
}

func findPane(st *model.State, id string) *model.Pane {
	for i := range st.Panes {
		if st.Panes[i].ID == id {
			return &st.Panes[i]
		}
	}
	return nil
}

// paneChrome draws aide's pane frame (getPaneFrameClassName) and terminal
// pane box (TerminalPane.tsx) inside frame and returns the rect left for the
// grid. A split pane gets rounded-lg border p-4 bg-surface, the focused one
// with border-strong; a sole pane drops that frame. Every terminal sits in
// rounded-lg border border-border bg-background with p-3.
// paneChrome draws one rounded terminal surface per pane, as aide's canvas
// does, with a blue border on the focused pane when there is more than one.
// It returns the rect the terminal fills; the term view pads itself.
func paneChrome(gtx gl.Context, th *theme.Theme, frame image.Rectangle, border color.NRGBA, sole bool) image.Rectangle {
	if sole {
		paint.FillShape(gtx.Ops, th.TermBg, clip.Rect(frame).Op())
		return frame
	}
	r := gtx.Dp(10)
	paint.FillShape(gtx.Ops, border, clip.UniformRRect(frame, r).Op(gtx.Ops))
	return frame.Inset(1)
}

// paneBorder is a split pane's frame color, focused or not.
func paneBorder(th *theme.Theme, focused bool) color.NRGBA {
	if focused {
		return theme.Mix(th.TermBg, th.Primary, 0.75)
	}
	return theme.Mix(th.TermBg, th.TermFg, 0.08)
}

// roundedFor is the terminal's corner radius inside paneChrome's border.
func roundedFor(gtx gl.Context, sole bool) int {
	if sole {
		return 0
	}
	return gtx.Dp(10) - 1
}

// dimPane reports whether pane id should be veiled in a visible split.
func (u *ui) dimPane(split bool, active, id string) bool {
	return u.cfg.DimInactivePanes && split && active != "" && id != active
}

// drawPaneVeil draws a subtle theme veil over an unfocused pane in a split.
// A single pane is never dimmed.
func (u *ui) drawPaneVeil(gtx gl.Context, p *paneUI, r layout.Rect, sole, split, dim bool) {
	if !u.cfg.DimInactivePanes || !split {
		p.veil = anim.Value{}
		return
	}
	target := float32(0)
	if dim {
		target = 1
	}
	p.veil.Set(gtx.Now, target, anim.Focus)
	a := p.veil.Get(gtx)
	if a <= 0 {
		return
	}
	veil := u.th.PaneVeil
	veil.A = uint8(float32(veil.A)*a + 0.5)
	if veil.A == 0 {
		return
	}
	in := image.Rect(r.X, r.Y, r.X+r.W, r.Y+r.H).Inset(1)
	if in.Empty() {
		return
	}
	paint.FillShape(gtx.Ops, veil, clip.UniformRRect(in, roundedFor(gtx, sole)).Op(gtx.Ops))
}

// focusClicks moves the keys to pane id on a press in it. The window
// takes the presses before it asks for its keys, since the keys queued
// behind a click are the newly focused pane's.
func (u *ui) focusClicks(gtx gl.Context, p *paneUI, id string) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &p.focusClick, Kinds: pointer.Press})
		if !ok {
			return
		}
		if e, ok := ev.(pointer.Event); ok && e.Kind == pointer.Press {
			if id != u.nav.peek { // a peek's pane is not the shown tab's
				u.nav.setFocus(id)
			}
			u.panel.view.Blur()
			u.leaveSidebar()
		}
	}
}

func (u *ui) layoutPane(gtx gl.Context, st *model.State, p *paneUI, id string, r layout.Rect, focused, findFocus, sole bool, att *model.Activity) {
	rect := image.Rect(r.X, r.Y, r.X+r.W, r.Y+r.H)
	p.rect = rect.Add(u.contentOrigin)
	defer op.Offset(rect.Min).Push(gtx.Ops).Pop()
	gtx.Constraints = gl.Exact(rect.Size())

	u.focusClicks(gtx, p, id)

	g, m, ok := u.b.Frame(id)
	u.searchAllJump(id)
	if !ok {
		g = vt.Grid{}
	}
	if s, ok := u.b.(Scroller); ok {
		p.view.SetScroll(s.Scroll(id))
	}
	if im, ok := u.b.(Imager); ok {
		p.view.Images = func(key uint64) (vt.Image, bool) { return im.Image(id, key) }
	}
	finding := id == u.find.pane
	q, cur := "", image.Pt(0, -1)
	if finding {
		u.find.keep = p.view.CopyMode() != ""
		q, cur = u.findFrame(gtx, &g)
		finding = u.find.pane != "" // Escape closed it
	}
	p.view.SetFind(q, cur)
	cl := clip.Rect{Max: rect.Size()}.Push(gtx.Ops)
	// Pane mode and the find bar take the pane's keys; the frame shows it
	// still has focus.
	lit := focused || finding || (u.nav.paneMode || u.hints.on) && id == u.nav.focused()
	host := u.hostOf(id)
	down := u.hostDown(host)
	ring := paneBorder(u.th, lit)
	switch {
	case lit && down:
		ring = u.th.Red
	case lit && host != "":
		ring = u.hostColor(host)
	}
	frame := image.Rectangle{Max: rect.Size()}
	grid := paneChrome(gtx, u.th, frame, p.border.Get(gtx, ring, anim.Focus), sole)
	var input []byte
	cols, rows := g.Cols, g.Rows
	if !grid.Empty() {
		rad := roundedFor(gtx, sole)
		termR := grid
		if host != "" {
			// The tag hangs into a row and a half above the terminal.
			paint.FillShape(gtx.Ops, u.th.TermBg, clip.UniformRRect(grid, rad).Op(gtx.Ops))
			termR.Min.Y = min(termR.Max.Y, termR.Min.Y+tagPad(p.view.CellSize(gtx, u.th)))
		}
		tg := gtx
		tg.Constraints = gl.Exact(termR.Size())
		o := op.Offset(termR.Min).Push(gtx.Ops)
		rr := clip.RRect{Rect: image.Rectangle{Max: termR.Size()}, SE: rad, SW: rad}
		if termR.Min.Y == grid.Min.Y {
			rr.NE, rr.NW = rad, rad
		}
		rc := rr.Push(gtx.Ops)
		var dim paint.OpacityStack
		if down {
			dim = paint.PushOpacity(gtx.Ops, 0.4)
		}
		input, cols, rows = drawTerm(tg, &p.view, u.th, &g, m, focused)
		input = u.awayEsc(st, id, input)
		if down {
			dim.Pop()
			input = nil // typing is off, never queued, until the host is back
		}
		rc.Pop()
		o.Pop()
		if held := p.view.TakeHeld(); held != nil {
			if down {
				held = nil
			} else {
				u.modal.open(modalPaste, id)
				u.modal.then = proto.Input{Pane: id, Data: held}
			}
		}
	}
	if host != "" {
		u.remoteTag(gtx, st, p, id, host, frame, lit, down)
		if down && lit {
			u.drawOffline(gtx, p, host, frame)
		}
	}
	if att != nil && !down { // a down host's state is its last one, and its ring is red
		u.attentionRing(gtx, id, *att, image.Rectangle{Max: rect.Size()}, sole, lit)
	}
	if finding {
		u.drawFind(gtx, grid, findFocus)
	}
	u.copyBadge(gtx, p, grid)
	u.layoutAwayPane(gtx, st, id, grid)
	if u.hints.on && id == u.hints.pane {
		u.badge(gtx, "HINTS", [][2]string{{"a-z", "copy"}, {"Shift", "open"}, {"Esc", "exit"}}, grid)
	}
	// Clicking anywhere in the frame focuses the pane, as aide's onMouseDown
	// on the pane article does; PassOp lets the grid see the press too.
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, &p.focusClick)
	pass.Pop()
	cl.Pop()

	if at, ok := p.view.ContextMenu(); ok {
		u.closeHints()
		u.paneMenu.close()
		u.paneMenu.pane, u.paneMenu.at = id, rect.Min.Add(grid.Min).Add(at)
	}
	u.paneCopy(gtx, st, p, id, rect)
	u.panePaste(gtx, p, id, rect, m)
	if l := p.view.OpenLink(); l != "" && !u.openReader(st, id, l, rect) {
		u.openPaneLink(st, id, l)
	}
	if len(input) > 0 {
		u.send(proto.Input{Pane: id, Data: input})
	}
	if d, n := p.view.ScrollDelta(), p.view.PromptDelta(); d != 0 || n != 0 {
		u.scrollPane(id, d, n)
	}
	cell := p.view.CellSize(gtx, u.th)
	if (cols != g.Cols || rows != g.Rows || cell != p.sentCell) && (cols != p.sentCols || rows != p.sentRows || cell != p.sentCell) {
		if ok, held := resizes.Allow(id, gtx.Now); ok {
			log.Printf("pane %s: sending size %dx%d (frame %dx%d; %d more since the last line)", id, cols, rows, g.Cols, g.Rows, held)
		}
		// A size that failed to send is sent again on the next frame.
		if u.send(proto.Resize{Pane: id, Cols: cols, Rows: rows, CellW: cell.X, CellH: cell.Y}) {
			p.sentCols, p.sentRows, p.sentCell = cols, rows, cell
		}
	}
}

// emptyState is a centred button labelled label that runs click, with the
// command palette's key under it.
func (u *ui) emptyState(gtx gl.Context, label string, click func()) {
	if u.open.Clicked(gtx) {
		click()
	}
	hint := gl.Spacer{}.Layout
	if k := firstChord(u.nav.bind().Global["command_palette"]); k != "" {
		hint = func(gtx gl.Context) gl.Dimensions {
			call, sz := textCall(gtx, u.th, u.th.UIFont, u.th.Sp(theme.Small), u.th.Muted, k+": all commands")
			call.Add(gtx.Ops)
			return gl.Dimensions{Size: sz}
		}
	}
	gl.Center.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
		return gl.Flex{Axis: gl.Vertical, Alignment: gl.Middle}.Layout(gtx,
			gl.Rigid(u.emptyButton(label)),
			gl.Rigid(gl.Spacer{Height: 12}.Layout),
			gl.Rigid(hint))
	})
}

// emptyButton is the empty state's button.
func (u *ui) emptyButton(label string) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		return kit.Button(gtx, u.th, &u.open, kit.Secondary, kit.Large, strings.TrimSpace(label))
	}
}

// walkSplits visits every node with its rect. A split's children share its
// space by ratio, with gap pixels between them; path is the child indexes
// from the root.
func walkSplits(n *layout.Node, r layout.Rect, gap int, path []int, fn func(n *layout.Node, r layout.Rect, path []int)) {
	fn(n, r, path)
	if n.Pane != "" || len(n.Children) == 0 {
		return
	}
	total := r.W
	if n.Dir == layout.Vertical {
		total = r.H
	}
	avail := max(0, total-gap*(len(n.Children)-1))
	cum, start := 0.0, 0
	for i, c := range n.Children {
		ratio := 1 / float64(len(n.Children))
		if len(n.Ratios) == len(n.Children) {
			ratio = n.Ratios[i]
		}
		cum += ratio
		end := int(float64(avail)*cum + 0.5)
		if i == len(n.Children)-1 {
			end = avail
		}
		cr := layout.Rect{X: r.X + start + i*gap, Y: r.Y, W: end - start, H: r.H}
		if n.Dir == layout.Vertical {
			cr = layout.Rect{X: r.X, Y: r.Y + start + i*gap, W: r.W, H: end - start}
		}
		walkSplits(c, cr, gap, append(path[:len(path):len(path)], i), fn)
		start = end
	}
}

func cloneNode(n *layout.Node) *layout.Node {
	if n == nil {
		return nil
	}
	c := *n
	c.Ratios = append([]float64(nil), n.Ratios...)
	c.Children = make([]*layout.Node, len(n.Children))
	for i, ch := range n.Children {
		c.Children[i] = cloneNode(ch)
	}
	return &c
}

// dragRatios moves the divider after child i of n to pos, measured along the
// split's axis from the split's origin, and keeps every child at minRatio
// and minPx or more; when two floors don't fit, the pair splits evenly.
func dragRatios(n *layout.Node, avail, gap, i, pos, minPx int) {
	if len(n.Ratios) != len(n.Children) {
		n.Ratios = make([]float64, len(n.Children))
		for j := range n.Ratios {
			n.Ratios[j] = 1 / float64(len(n.Children))
		}
	}
	before := 0.0
	for _, r := range n.Ratios[:i] {
		before += r
	}
	pair := n.Ratios[i] + n.Ratios[i+1]
	frac := float64(pos-i*gap) / float64(max(1, avail))
	lo := min(max(minRatio, float64(minPx)/float64(max(1, avail))), pair/2)
	left := min(max(frac-before, lo), pair-lo)
	n.Ratios[i], n.Ratios[i+1] = left, pair-left
}

func (u *ui) layoutDividers(gtx gl.Context, ws, tab string, root *layout.Node, area layout.Rect, gap int) {
	slop := gtx.Dp(4) // the hit area reaches past a narrow gap
	if gap == 0 {
		slop = gtx.Dp(2) // with no gap it overlaps the panes: take less of their text
	}
	k := 0
	walkSplits(root, area, gap, nil, func(n *layout.Node, r layout.Rect, path []int) {
		if n.Pane != "" {
			return
		}
		vertical := n.Dir == layout.Vertical
		axis, total := gesture.Horizontal, r.W
		if vertical {
			axis, total = gesture.Vertical, r.H
		}
		avail := total - gap*(len(n.Children)-1)
		var bounds []int // divider offsets along the axis, from walking children
		walkSplits(n, r, gap, nil, func(c *layout.Node, cr layout.Rect, p []int) {
			if len(p) == 1 && p[0] < len(n.Children)-1 {
				if vertical {
					bounds = append(bounds, cr.Y+cr.H)
				} else {
					bounds = append(bounds, cr.X+cr.W)
				}
			}
		})
		for i, b := range bounds {
			if k == len(u.drags) {
				u.drags = append(u.drags, new(gesture.Drag))
				u.divHover = append(u.divHover, gesture.Hover{})
			}
			d, hv, dk := u.drags[k], &u.divHover[k], k
			k++
			for {
				e, ok := d.Update(gtx.Metric, gtx.Source, axis)
				if !ok {
					break
				}
				switch e.Kind {
				case pointer.Press:
					if u.divPress.k == dk && gtx.Now.Sub(u.divPress.at) < doubleClick {
						u.divPress.at = time.Time{}
						u.equalizeSplit(ws, tab, root, path)
						break
					}
					u.divPress.k, u.divPress.at = dk, gtx.Now
				case pointer.Drag:
					if u.drag == nil || u.dragWS != ws || u.dragTab != tab || u.dragUntil != 0 {
						u.drag, u.dragWS, u.dragTab, u.dragUntil = cloneNode(root), ws, tab, 0
					}
					node := u.drag
					for _, j := range path {
						node = node.Children[j]
					}
					pos := int(e.Position.X) - r.X
					if vertical {
						pos = int(e.Position.Y) - r.Y
					}
					dragRatios(node, avail, gap, i, pos, gtx.Dp(minPaneDp))
				case pointer.Release, pointer.Cancel:
					if u.drag != nil && u.dragUntil == 0 {
						st := u.b.State()
						u.dragUntil = st.Version
						u.send(proto.SetLayout{WorkspaceID: ws, TabID: tab, Layout: cloneNode(u.drag)})
					}
				}
			}
			hit := image.Rect(b-slop, r.Y, b+gap+slop, r.Y+r.H)
			cursor := pointer.CursorColResize
			if vertical {
				hit = image.Rect(r.X, b-slop, r.X+r.W, b+gap+slop)
				cursor = pointer.CursorRowResize
			}
			if hv.Update(gtx.Source) || d.Dragging() {
				// The divider shows where it is while it can be dragged.
				line := image.Rect(b, r.Y, b+max(gap, gtx.Dp(2)), r.Y+r.H)
				if gap == 0 {
					line = line.Sub(image.Pt(gtx.Dp(1), 0))
				}
				if vertical {
					line = image.Rect(r.X, b, r.X+r.W, b+max(gap, gtx.Dp(2)))
					if gap == 0 {
						line = line.Sub(image.Pt(0, gtx.Dp(1)))
					}
				}
				paint.FillShape(gtx.Ops, u.th.Primary, clip.Rect(line).Op())
			}
			s := clip.Rect(hit).Push(gtx.Ops)
			cursor.Add(gtx.Ops)
			d.Add(gtx.Ops)
			hv.Add(gtx.Ops)
			s.Pop()
		}
	})
}

// equalizeSplit gives the panes of the split at path in tab's layout
// root equal shares, as a double click on one of its dividers asks.
func (u *ui) equalizeSplit(ws, tab string, root *layout.Node, path []int) {
	c := cloneNode(root)
	node := c
	for _, j := range path {
		node = node.Children[j]
	}
	node.Ratios = make([]float64, len(node.Children))
	for j := range node.Ratios {
		node.Ratios[j] = 1 / float64(len(node.Children))
	}
	st := u.b.State()
	u.drag, u.dragWS, u.dragTab, u.dragUntil = c, ws, tab, st.Version
	u.send(proto.SetLayout{WorkspaceID: ws, TabID: tab, Layout: cloneNode(c)})
}

// slide is how far a 200ms ease-out slide that started at at has shown its
// subject, heading to open or closed: 0 is hidden, 1 fully shown. A zero at
// means no slide. It asks for the next frame until the slide ends.
func (u *ui) slide(gtx gl.Context, at time.Time, open bool) float32 {
	t := anim.At(gtx, at, anim.Long)
	if open {
		return t
	}
	return 1 - t

}
