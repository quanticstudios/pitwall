// Package sidebar draws the tab list with agent status, the way aide's
// SidebarTree does: ungrouped tabs, then collapsible groups of tabs. A tab
// is a model.Workspace.
package sidebar

import (
	"image"
	"image/color"
	"maps"
	"slices"
	"strconv"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Width is aide's w-72.
const Width unit.Dp = 288

type Sidebar struct {
	// Slash is the reply field's / menu, nil for none, and SlashCommands
	// the commands of the agent a reply on tab ws goes to, pane's ("" for
	// the tab's agent), and its provider.
	Slash         SlashMenu
	SlashCommands func(ws, pane string) ([]session.Command, model.Provider)

	DevProxyPort       int // zero keeps direct port URLs for local tabs
	RemoteDevProxyPort int // local dev proxy port forwarding remote tabs; zero hides remote port links
	// Forks is whether the daemon supports terminal forks.
	CloseDoneWorkers bool
	// AllowWeb is whether the daemon takes Allow web access.
	AllowWeb bool
	// MergeGreen is whether the daemon takes Merge when green.
	MergeGreen bool
	Forks      bool
	// Recap is whether the daemon takes Restart from recap.
	Recap bool
	// Moves is whether the daemon takes Move to worktree with its preview.
	Moves    bool
	Profiles map[string]config.Profile
	// ExpandAll starts every group expanded, for a drawing of a session
	// the window does not show (the session switcher's preview).
	ExpandAll bool
	// TreeOnly draws the rows alone, without the header and footer, for
	// the session switcher's preview.
	TreeOnly bool
	// Fill takes the whole width given, not Width: the phone app, where
	// the tree is the screen.
	Fill bool
	// Touch is a phone's sidebar: rows show no hover-only "…" and "×",
	// Reply opens the tab, and answer pills take touches past their top
	// and bottom, 58dp tall at the phone's zoom. No hover cards show.
	Touch bool
	// Update labels the footer's update button; "" hides it.
	Update string
	// Host is the ssh host the daemon runs on, named in the header; ""
	// for this machine.
	Host string
	// RepoIcons, when set, asks host's daemon, "" the window's, for a
	// folder's repo root and that repo's icon files: for every row of a
	// window whose daemon runs on another machine, and for the rows of
	// another host when HostOf is set. Other rows read this machine's
	// disk. It reports false while the answer is out, and for good from a
	// daemon too old to give one.
	RepoIcons func(host, dir string) (proto.FaviconResult, bool)
	// Numbers marks the rows, first to ninth from the top, that show their
	// goto_tab digit in place of their icon.
	Numbers [9]bool
	// GH is whether the gh CLI is installed, for Create pull request.
	GH bool
	// Installed is whether Claude Code's and Codex's CLIs are on PATH, for
	// Second opinion.
	Installed map[model.Provider]bool
	// Council is why no council can start on tab ws, "" when one can;
	// nil leaves Ask the council out of the tab's menu.
	Council func(ws model.Workspace) string
	// Usage is the token use of a tab's agents for its hover card, nil
	// when unknown. ShowCost adds what the tokens cost.
	Usage    func(workspace string) *flow.Usage
	ShowCost bool
	// CrewFeed is the transcript feed whose subagents an orchestrator's
	// hover card lists beside its child tabs, nil when none is read.
	// DriverLabel names a chat's model at its effort on the card, as
	// chatin.DriverLabel does; nil shows the model id.
	CrewFeed    func(workspace string) *flow.Feed
	DriverLabel func(model, effort string) string
	// Limits are the plan limits the footer's meter shows; nil hides it.
	Limits []flow.Limit
	// Answers shows Allow and Deny on a row whose permission prompt they
	// answer (remote.Answerable): the daemon takes proto.Answer.
	Answers bool
	// Restartable, when set, reports whether tab id's row offers Restart:
	// its command exited and its machine restarts it. A tap is a Restart.
	Restartable func(id string) bool
	// Pane is the focused pane of the active tab, whose agent sub-row is
	// marked.
	Pane string
	// PiP is the tab whose pane shows in picture in picture, "" for none:
	// its menu offers to close it.
	PiP string
	// Hosts are the machines of a window that shows more than one, this
	// one first: their sessions and the agents waiting anywhere show above
	// the tabs. One or none draws nothing.
	Hosts []HostInfo
	// HostOf is the host of a tab or group id in a shared session, "" for
	// this machine; nil when every tab is on one machine. Rows and group
	// headers of another host show its chip.
	HostOf func(id string) string
	// IconHostOf, when HostOf is nil, is the host of a tab or group id for
	// RepoIcons alone: a session preview's rows show no chips but take
	// their icons from their own host.
	IconHostOf func(id string) string
	// Faces is the shared decoded portrait and glyph cache for named agents.
	// If nil, the sidebar maintains its own cache.
	Faces *FaceCache
	// AgentAvatars fetches portrait bytes for a host and content hash.
	AgentAvatars func(host, hash string) (name string, data []byte, ok bool)
	ownFaces     *FaceCache
	// TabNumber is a tab's number on its host ("box:3"), for a hover card;
	// nil for none.
	TabNumber func(id string) string
	// Rev, when not zero, is the state's revision, which the caller
	// raises whenever the state it passes changes. Until Rev, the
	// session, the active tab or SeparateWorkers changes, the tree keeps
	// the session's state and indexes from the last frame instead of
	// building them again. Zero builds them every frame.
	Rev uint64
	// AllHosts is a sidebar where no machine is this one, the phone app's:
	// HostOf names a host for every tab and group, rows and group headers
	// never show a host chip, and a session draws its machines' lines only
	// when its tabs are on more than one, for those machines alone.
	AllHosts bool
	// HostSections draws a shared session's machines in the tree as
	// headers that fold, not divider lines (machines.go).
	HostSections bool
	// HideSessions hides the host headings and sessions, keeping waiting agents.
	HideSessions bool
	// SessionPreview opens a session's tab list when its host row is hovered.
	SessionPreview bool
	// HidePorts keeps dev server ports off the rows, [sidebar] ports = false.
	HidePorts bool
	// MachineLoad controls the footer's machine load strip and warning cards:
	// "" or "always" always shows them, "warn" shows them only while a machine
	// is overloaded, and "off" hides all load UI.
	MachineLoad string
	// TabSidebar and GroupSidebar hold per-tab and per-folder left sidebar
	// overrides ("open" or "closed"), by tab or group id; absent means
	// SidebarInherit ("Same as window").
	TabSidebar   map[string]string
	GroupSidebar map[string]string
	// Inbox shows the inbox in place of the tree; WorkingShelf gives
	// working tabs their own section in it. Shelves is whether the daemon
	// takes SetInbox, to settle and snooze; pinning works without it.
	Inbox, WorkingShelf, Shelves bool
	// SeparateWorkers gives each worker tab (model.State.Root) a row of
	// its own: under its parent behind a fleet strip in the tree, sorted on
	// its own in the inbox. Off, workers are sub-rows of their parent's row.
	SeparateWorkers bool
	// BoardOn shows the board button pressed; NeedYou is its badge, the
	// cards that wait on the user anywhere.
	BoardOn bool
	NeedYou int
	// MonitorOn shows the monitor button pressed.
	MonitorOn bool
	// Skillshare shows the footer's skillshare button, while the CLI is on
	// PATH; SkillshareWaiting is its badge: what waits for a sync or has
	// an update.
	Skillshare        bool
	SkillshareWaiting int
	skillshareBt      widget.Clickable
	bd                boardState // the board's own state, see Sidebar.Board
	boardBt           widget.Clickable
	monitorBt         widget.Clickable

	undo              *undoNote
	undoBtn, viewBtn  widget.Clickable
	treeBtn, inboxBtn widget.Clickable
	snoozeBtn         [4]widget.Clickable
	sidebarBtn        [3]widget.Clickable
	presets           []snoozePreset // the Snooze flyout's, as drawn
	flyAct            int            // the menu entry whose flyout shows: actMove, actSnooze or actSidebar
	inboxDrawn        bool           // the elems are the inbox's

	hostBtn map[string]*widget.Clickable // the host list's rows, "s:" session or "a:" pane
	// The machine lines of a shared session's tree: their input by host,
	// the folded sections by session and host, and the active tab as of
	// the last frame, whose section unfolds when it moves there.
	machines   map[string]*machineState
	hostFold   map[string]bool
	foldFollow string
	preview    sessionPreview
	cache      *viewCache // the last view built while Rev was set

	epoch         time.Time
	expanded      map[string]bool // explicit toggles; absent means "active project only"
	activeProject string

	projects map[string]*projectState
	rows     map[string]*rowState
	list     layout.List

	detached, settings, newTab, sessions, upgrade, loadModeBt widget.Clickable
	newMenuOpen                                               bool
	newMenuItem                                               [2]widget.Clickable
	loadModeOpen                                              bool
	loadModeItem                                              [3]widget.Clickable
	footTipOf                                                 *widget.Clickable
	footTipSince, footTipShown                                time.Time

	// session is the session drawn; switchedAt is when it last changed, for
	// the header's flash.
	session    string
	switchedAt time.Time

	// Ctrl+click toggles a tab in the selection, Shift+click selects
	// the range from anchor. Group actions on a selected row apply to all.
	selected map[string]bool
	anchor   string

	// Window is the window's size, which popovers keep inside; the
	// sidebar's own height when zero.
	Window image.Point
	height int         // the sidebar's height this frame
	rowAt  image.Point // the top left of the row or header being drawn, in the sidebar
	// The open menu and its submenu's entrances: menuKey names the open
	// menu, menuAt is when it opened, subAt when the submenu did.
	menuKey string
	menuAt  time.Time
	subAt   time.Time
	// A group's rows fade in when it opens: whether each group was open
	// last frame, and when each one opened.
	wasExpanded map[string]bool
	expandAt    map[string]time.Time

	menuWS   string // workspace whose overflow menu is open
	menuItem [actCount]widget.Clickable
	moveOpen bool                         // the "Move to group" flyout shows
	moveBtn  map[string]*widget.Clickable // flyout entries by group id
	dismiss  int                          // tag for the click-outside catcher

	groupMenu string // group whose overflow menu is open
	groupItem [6]widget.Clickable

	// pending holds the group ids from before a NewGroup; the id that is
	// not in it once the state changes is the new group, renamed inline.
	pending map[string]bool

	detachedOpen bool
	killBtn      map[string]*widget.Clickable
	attachBtn    map[string]*widget.Clickable
	killArmed    string // detached tab whose Kill waits for a second click

	appearance string               // project whose icon and color popover is open
	iconBtn    [35]widget.Clickable // one per projectIcons entry
	repoIcon   widget.Clickable     // the picker's tile for the repo's icon
	colorBtn   [len(projectColorIDs)]widget.Clickable
	tabColor   [len(tabColorIDs)]widget.Clickable
	// hostColor is the host whose color row shows under its machine line,
	// "" for none, and hostSwatch that row's swatches.
	hostColor     string
	hostSwatch    [len(tabColorIDs)]widget.Clickable
	hostSwatchBox bool // its address is the color row's pointer tag
	popover       int  // tag that keeps clicks on a popover's body from closing it

	renaming      string // tab whose name is being edited
	replying      string // or the tab whose plan gets Request changes…
	replyPane     string // the pane showing that plan
	renamingGroup string // or the group's
	focusEditor   bool
	editorLaidOut bool
	selectAll     bool   // select the name once the field has focus
	renameFrom    string // the name the field started with
	editor        widget.Editor

	// Drag and drop: the gesture and its pointer tag, the elements laid
	// out this frame, the list's scroll offset, and the slides that move
	// rows apart and back. landing holds where dragged rows were drawn when
	// the drag ended, for their slide into place.
	drag    dragState
	dragTag int
	elems   []elem
	scroll  int
	slides  map[string]*slide
	sliding bool // some row still slid in the last frame
	prevTop map[string]int
	landing map[string]float32
	now     time.Time

	// The hover card: its state, and where the row it is for was drawn
	// this frame (cardAt's top in window px).
	hover  hoverState
	cardY  int
	cardAt string
	// The card's conflict radar: the pointer on the card (cardTag), and
	// its file buttons, by other tab and path, for tab fileFor. Its PR's
	// Send failures and Send review comments buttons.
	cardTag                        int
	crewTag                        int    // the card's crew lanes, for the wheel
	crewFor                        string // the tab whose card crewY scrolls
	crewY, crewMax                 int
	cardHover                      bool
	cardURL                        string
	fileBtn                        map[string]*widget.Clickable
	fileFor                        string
	cardFails, cardNotes, cardPort widget.Clickable

	// The queued tasks: this frame's blocks, and each task's row state.
	queue    []queueBlock
	taskRows map[string]*taskRow

	// Sub-rows: each agent pane's or worker's row state by its id, and
	// the tabs whose sub-rows are folded away.
	subs   map[string]*subRow
	folded map[string]bool
	// With SeparateWorkers, the fleets whose workers hang under their
	// strip; the rest are folded into it (fleet.go).
	kidsOpen map[string]bool
	favicons map[string]*favicon // repo root: its icon, nil when it has none
	roots    map[string]string   // folder: the repo root above it, "" outside one

	// Hints draws the keys the sidebar takes above the footer's buttons
	// while it has the keyboard; nil hides them.
	Hints layout.Widget
	cur   cursor // the keyboard cursor, see cursor.go

	// Machine load warnings, per-machine 60-sample CPU history, row hover/focus
	// state and right-click menu.
	loadDismissed  map[string]model.LoadAlert
	loadShown      map[string]model.LoadAlert
	loadDismissBtn map[string]*widget.Clickable
	loadDismissPos map[string]image.Rectangle
	loadHist       map[string]*loadHistory
	loadRowBtn     map[string]*widget.Clickable
	loadRowPos     map[string]image.Rectangle
	loadStripPos   image.Rectangle
	loadLast       []machineLoad
	loadHover      hoverState
	loadFocusKey   string
	loadWasFocused bool
	loadCtxTag     int
	loadMenuOpen   bool
	loadHideBtn    widget.Clickable

	reply replyState // the reply sheet, see reply.go

	events []Event
}

// Session menu actions, in menu order.
const (
	actRename = iota
	actClose
	actCloseDoneWorkers
	actMove
	actNewGroup
	actUngroup
	actGroupFolder
	actDetach
	actDelete
	actNewBelow
	actFork
	actDiff
	actPR
	actOpenPR
	actMergePR
	actMergeGreen
	actClearGreen
	actRerun
	actSendFailures
	actSendReview
	actArchive
	actPin
	actCancelResume
	actOpinionClaude
	actOpinionCodex
	actCouncil
	actCompare
	actSettle
	actSnooze
	actWake
	actReply
	actPiP
	actSidebar
	actRecap
	actMoveWorktree
	actAllowWeb
	actCount
)

const groupActSidebar = 5

type projectState struct {
	toggle, add, more widget.Clickable
	ctx               int        // tag for right-click
	chev              anim.Value // the chevron's turn, 0 closed to 1 open
}

// tabColorIDs are the colors a tab can take, "" for none: eight of the
// group colors, a hue apart, so two tabs never look alike.
var tabColorIDs = [...]string{"", "red", "orange", "amber", "green", "teal", "sky", "violet", "pink"}

// projectColorIDs is aide's PROJECT_COLOR_OPTIONS order.
var projectColorIDs = [...]string{
	"neutral", "red", "orange", "amber", "yellow", "lime", "green", "emerald", "teal",
	"cyan", "sky", "blue", "indigo", "violet", "purple", "fuchsia", "pink", "rose",
}

type rowState struct {
	click, more, close widget.Clickable
	allow, deny        widget.Clickable // a pending approval's answers
	plan               widget.Clickable // a plan's Request changes…
	reply              widget.Clickable // a question's Reply
	restart            widget.Clickable // an exited tab's Restart
	choices            choices          // the answers its Buttons name
	pr, archive        widget.Clickable // the PR chip, and Archive once it merged
	settle             widget.Clickable // the inbox's Settle or Unsettle
	settleSaw          rowKey           // the row as drawn when that press began
	port               widget.Clickable // the port chip: opens the dev server
	fold               widget.Clickable // the count, which folds the sub-rows
	foldT              anim.Value       // its chevron's turn
	kids               widget.Clickable // a fleet's strip, which folds its workers
	kidsT              anim.Value       // its chevron's turn
	ctx                int              // tag for right- and middle-click
	tileH              int              // the tile's height, its sub-rows in, as the tree placed it
	tile               color.NRGBA      // the tile's fill as last drawn, under its sub-rows
	easedFill
}

// easedFill eases a row's fill to each new one: anim.Hover when only the
// hover changed it, anim.State otherwise.
type easedFill struct {
	bg       anim.Color
	wasHover bool
}

// fill is the row's fill on its way to target, which hovered is part of.
func (r *easedFill) fill(gtx layout.Context, target color.NRGBA, hovered bool) color.NRGBA {
	dur := anim.State
	if hovered != r.wasHover {
		r.wasHover, dur = hovered, anim.Hover
	}
	return r.bg.Get(gtx, target, dur)
}

// Layout draws session's groups and tabs in st and returns events from this
// frame's input.
func (s *Sidebar) Layout(gtx layout.Context, th *theme.Theme, st *model.State, session, activeWorkspace string) (layout.Dimensions, []Event) {
	if s.projects == nil {
		s.epoch = gtx.Now
		s.projects = map[string]*projectState{}
		s.rows = map[string]*rowState{}
		s.killBtn = map[string]*widget.Clickable{}
		s.attachBtn = map[string]*widget.Clickable{}
		s.moveBtn = map[string]*widget.Clickable{}
		s.selected = map[string]bool{}
		s.list.Axis = layout.Vertical
		s.editor.SingleLine = true
		s.editor.Submit = true
	}
	s.events = s.events[:0]
	s.now = gtx.Now
	if session != s.session {
		if s.session != "" {
			s.switchedAt = gtx.Now
		}
		s.session = session
	}
	name := ""
	if ss := st.Session(session); ss != nil {
		name = ss.Name
	}
	all := st
	v := s.sessionView(gtx, th, st, session, activeWorkspace)
	v.load, v.loadSet = all.Load, true
	st = v.st
	for _, id := range []string{s.renaming, s.replying} {
		_, ok := v.activity[id]
		if id != "" && !ok && !slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.ID == id }) {
			s.cancelRename()
		}
	}
	if s.renamingGroup != "" && !slices.ContainsFunc(st.Projects, func(p model.Project) bool { return p.ID == s.renamingGroup }) {
		s.cancelRename()
	}
	if s.expanded == nil {
		s.expanded = map[string]bool{}
	}
	if s.ExpandAll {
		for _, p := range st.Projects {
			if _, set := s.expanded[p.ID]; !set {
				s.expanded[p.ID] = true
			}
		}
	}
	s.follow(v)
	for id := range s.selected {
		if _, ok := v.activity[id]; !ok {
			delete(s.selected, id) // gone or detached
		}
	}
	if s.pending != nil {
		for _, p := range st.Projects {
			if !s.pending[p.ID] {
				s.pending = nil
				s.expanded[p.ID] = true
				s.startRename("", p.ID, p.Name)
				break
			}
		}
	}
	before := s.snapshot()
	s.update(gtx, v)
	s.noteMenus(gtx.Now)
	s.hoverFrame(gtx)
	if s.snapshot() != before || len(s.events) > 0 {
		// The input landed this frame; draw its result now, and give the
		// window a frame to act on the events.
		gtx.Execute(op.InvalidateCmd{})
	}

	touchSlop = 0
	if s.Touch {
		touchSlop = gtx.Dp(touchPad)
	}
	w := min(gtx.Dp(Width), gtx.Constraints.Max.X)
	if s.Fill {
		w = gtx.Constraints.Max.X
	}
	h := gtx.Constraints.Max.Y
	s.height = h
	size := image.Pt(w, h)
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, th.Sidebar, clip.Rect{Max: size}.Op())

	gtx.Constraints = layout.Exact(image.Pt(w-1, h))
	animating, moving := false, false
	s.editorLaidOut, s.reply.laidOut = false, false
	top := 0
	bar := func(f func(gtx layout.Context) layout.Dimensions) layout.FlexChild {
		if s.TreeOnly {
			f = func(layout.Context) layout.Dimensions { return layout.Dimensions{} }
		}
		return layout.Rigid(f)
	}
	layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		bar(func(gtx layout.Context) layout.Dimensions {
			d := s.header(gtx, th, name)
			top += d.Size.Y
			return d
		}),
		bar(func(gtx layout.Context) layout.Dimensions {
			d := s.modeBar(gtx, v)
			top += d.Size.Y
			return d
		}),
		bar(func(gtx layout.Context) layout.Dimensions {
			d := s.hostList(gtx, th, all)
			top += d.Size.Y
			return d
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			// px-2: rows and group headers keep clear of both edges.
			d := layout.Inset{Left: listPad, Right: listPad}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				d, a, m := s.tree(gtx, v, top)
				animating, moving = a, m
				return d
			})
			s.undoBar(gtx, th, d.Size.X, d.Size.Y)
			return d
		}),
		bar(func(gtx layout.Context) layout.Dimensions { return s.footer(gtx, v) }),
	)
	if !s.editorLaidOut {
		s.cancelRename()
	}
	if !s.reply.laidOut {
		s.closeReply() // its row scrolled away or left
	}
	paint.FillShape(gtx.Ops, th.Border, clip.Rect{Min: image.Pt(w-1, 0), Max: size}.Op())
	s.drawHover(gtx, v, w, h)
	s.drawLoadCard(gtx, th, all, w, h)
	s.drawLoadMenu(gtx, th)
	s.drawSessionPreview(gtx, th, all)

	switch {
	case moving:
		// Rows sliding, a drag following the pointer: every frame, and
		// only until they stop.
		gtx.Execute(op.InvalidateCmd{})
	case animating:
		// The pulse, spin and shimmer are 1-3s loops; 30 fps is smooth
		// enough and halves the cost of redrawing while agents work.
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
	default:
		// Relative timestamps tick every 10s in aide too.
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(10 * time.Second)})
	}
	return layout.Dimensions{Size: size}, s.events
}

// view is st indexed for one frame.
type view struct {
	th            *theme.Theme
	st            *model.State
	now           time.Time
	active        string
	activeProject string
	byID          map[string]model.Workspace
	projects      map[string]model.Project
	groupOfMap    map[string]string
	draftHeld     map[string]bool
	queueLabel    map[string]string
	byProject     map[string][]model.Workspace // "" holds the ungrouped sessions
	activity      map[string]*model.Activity   // a key for every live session
	unseen        map[string]*model.Activity   // a live session's first unseen activity by priority
	top           []string                     // groups and live ungrouped sessions, in order
	groups        map[string]bool
	agent         map[string]model.Provider    // a live session's agent, idle or busy
	agents        map[string][]model.AgentPane // a live tab's agent panes, when it has two or more
	queued        map[string][]model.Task      // the session's queued tasks by the group they show under, "" for none
	remote        map[string]bool              // a tab with an agent under remote control
	cold          map[string]bool              // a tab whose idle Claude Code's prompt cache ran out
	kids          map[string][]model.Workspace // a live tab's workers, its sub-rows after its agents' (model.State.Root)
	own           map[string]*model.Activity   // a tab with workers: its own activity, which activity mixes theirs into
	rootOf        map[string]string            // a live worker's root, the tab it hangs under
	status        map[string]string            // a live tab's status line (pitwall status)
	program       map[string]*model.Program    // a live tab's program report, its most urgent
	separate      bool                         // workers have rows of their own (Sidebar.SeparateWorkers)
	session       string
	acts          map[string][]model.Activity // a tab's activities

	// The tree of a shared session (sectionView): its machines in order,
	// "" first, and each one's top-level items, folded sections' too.
	sectioned bool
	hosts     []string
	parts     map[string][]string

	// The inbox, when it shows (toInbox): each section's tabs in order,
	// and each tab's section and status.
	inbox    bool
	sections [secCount][]string
	secOf    map[string]section
	need     map[string]status
	load     *model.MachineLoad // fresh per-frame local load (bypasses viewCache)
	loadSet  bool
}

// viewOf is newView sorted into the inbox when the sidebar shows it.
func (s *Sidebar) viewOf(gtx layout.Context, th *theme.Theme, st *model.State, session, active string) *view {
	v := buildView(gtx, th, st, session, active, s.SeparateWorkers)
	if s.Inbox && !s.TreeOnly {
		s.toInbox(v)
	}
	s.sectionView(v)
	return v
}

// sessionView is viewOf over session's part of all. With Rev set it
// reuses the last frame's state and indexes while they still hold.
func (s *Sidebar) sessionView(gtx layout.Context, th *theme.Theme, all *model.State, session, active string) *view {
	key := viewKey{s.Rev, session, active, s.SeparateWorkers}
	if s.Rev == 0 {
		s.cache = nil
		st := all.View(session)
		return s.viewOf(gtx, th, &st, session, active)
	}
	now := gtx.Now
	if now.IsZero() {
		now = time.Now()
	}
	if c := s.cache; c == nil || c.key != key || stale(c.built, c.until, now) {
		st := all.View(session)
		v := buildView(gtx, th, &st, session, active, s.SeparateWorkers)
		s.cache = &viewCache{key: key, v: v, built: v.now, until: coldExpiry(&st, v.now)}
	}
	// why: sectionView replaces top, hosts and parts, so a copy keeps the cached ones.
	v := *s.cache.v
	v.th, v.now = th, now
	if s.Inbox && !s.TreeOnly {
		s.cachedInbox(&v)
	}
	s.sectionView(&v)
	return &v
}

// stale reports whether a cache built at built and good until until (zero
// for no end) no longer holds at now: its end passed, or the clock went
// back past its build.
func stale(built, until, now time.Time) bool {
	return now.Before(built) || !until.IsZero() && !now.Before(until)
}

// coldExpiry is the soonest prompt-cache end after now in st, when a row's
// cold mark (CacheCold) can turn on with no new state; zero for none.
func coldExpiry(st *model.State, now time.Time) time.Time {
	var at time.Time
	for _, p := range st.Panes {
		if t := p.CacheExpires; t.After(now) && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	return at
}

// cachedInbox is toInbox over v, a copy of the cached view, reusing the
// last frame's sections until WorkingShelf changes or the clock passes a
// snooze end or a usage-limit reset, or goes back past the sort. It never
// writes the cached activity map: toInbox gets a copy of it.
func (s *Sidebar) cachedInbox(v *view) {
	c := s.cache
	if ib := c.inbox; ib == nil || ib.shelf != s.WorkingShelf || stale(ib.built, ib.until, v.now) {
		v.activity = maps.Clone(v.activity)
		s.toInbox(v)
		c.inbox = &inboxCache{shelf: s.WorkingShelf, built: v.now, until: inboxExpiry(v), activity: v.activity,
			sections: v.sections, secOf: v.secOf, need: v.need}
		return
	}
	ib := c.inbox
	v.inbox = true
	v.activity, v.sections, v.secOf, v.need = ib.activity, ib.sections, ib.secOf, ib.need
}

// inboxExpiry is when v's inbox sections can next change with no new
// state: the soonest snooze end or usage-limit reset after v.now, zero
// for never.
func inboxExpiry(v *view) time.Time {
	var at time.Time
	soonest := func(t time.Time) {
		if t.After(v.now) && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	for _, w := range v.st.Workspaces {
		soonest(w.SnoozedUntil)
	}
	for _, acts := range v.acts {
		for _, a := range acts {
			if a.State == model.StateError {
				_, resets, _ := agent.UsageLimit(a.Detail, v.now)
				soonest(resets)
			}
		}
	}
	return at
}

// viewKey is what a cached view was built for.
type viewKey struct {
	rev      uint64
	session  string
	active   string
	separate bool
}

// viewCache is the last view built while Rev was set, before sectionView,
// and the inbox sorted from it. It was built at built and holds until
// until, the next prompt-cache end (zero for none).
type viewCache struct {
	key          viewKey
	v            *view
	built, until time.Time
	inbox        *inboxCache
}

// inboxCache is what toInbox gave the cached view, for WorkingShelf as
// shelf, sorted at built and good until until (zero for as long as the view).
type inboxCache struct {
	shelf        bool
	built, until time.Time
	activity     map[string]*model.Activity
	sections     [secCount][]string
	secOf        map[string]section
	need         map[string]status
}

// newView is st indexed with workers folded into their parents' rows.
func newView(gtx layout.Context, th *theme.Theme, st *model.State, session, active string) *view {
	return buildView(gtx, th, st, session, active, false)
}

// buildView is st indexed for one frame, workers on rows of their own
// when separate.
func buildView(gtx layout.Context, th *theme.Theme, st *model.State, session, active string, separate bool) *view {
	v := &view{th: th, st: st, now: gtx.Now, active: active, session: session, separate: separate,
		byID: make(map[string]model.Workspace, len(st.Workspaces)), projects: make(map[string]model.Project, len(st.Projects)),
		groupOfMap: make(map[string]string, len(st.Workspaces)), draftHeld: map[string]bool{}, queueLabel: map[string]string{},
		byProject: map[string][]model.Workspace{}, activity: map[string]*model.Activity{}, unseen: map[string]*model.Activity{}, agent: map[string]model.Provider{},
		agents: map[string][]model.AgentPane{}, kids: map[string][]model.Workspace{}, rootOf: map[string]string{}, status: map[string]string{}, program: map[string]*model.Program{}}
	if v.now.IsZero() {
		v.now = time.Now()
	}
	tabActs := st.TabActivities()
	acts, unseen := map[string][]model.Activity{}, map[string][]model.Activity{}
	for _, a := range st.TabShared(st.Activities) {
		a = st.AwaitPR(a)
		acts[a.WorkspaceID] = append(acts[a.WorkspaceID], a)
		if a.Unseen {
			unseen[a.WorkspaceID] = append(unseen[a.WorkspaceID], a)
		}
	}
	v.acts = acts
	groups := map[string]bool{}
	for _, p := range st.Projects {
		groups[p.ID] = true
		v.projects[p.ID] = p
	}
	v.groups = groups
	v.remote = map[string]bool{}
	for _, p := range st.Panes {
		if p.RemoteControl {
			v.remote[p.WorkspaceID] = true
		}
	}
	detached := map[string]bool{}
	for _, ws := range st.Workspaces {
		detached[ws.ID] = ws.Detached
		v.byID[ws.ID] = ws
	}
	for _, ws := range st.Workspaces {
		g := ws.ProjectID
		if !groups[g] {
			g = "" // a session whose group is gone shows as ungrouped
		}
		v.groupOfMap[ws.ID] = g
		if ws.ID == active {
			v.activeProject = g
		}
		if ws.Detached {
			continue
		}
		if r := st.Root(ws); r != "" && !detached[r] {
			v.kids[r] = append(v.kids[r], ws)
			v.rootOf[ws.ID] = r
		} else {
			v.byProject[g] = append(v.byProject[g], ws)
		}
		v.activity[ws.ID] = tabActs[ws.ID]
		if CacheCold(st, ws.ID, v.now) {
			if v.cold == nil {
				v.cold = map[string]bool{}
			}
			v.cold[ws.ID] = true
		}
		if ws.Status != "" {
			v.status[ws.ID] = ws.Status
		}
		if u := model.Aggregate(unseen[ws.ID]); u != nil && (v.activity[ws.ID] == nil || v.activity[ws.ID].State != model.StateWatching) {
			v.unseen[ws.ID] = u
		}
		if p := AgentOf(st, ws); p != "" {
			v.agent[ws.ID] = p
		}
		aps := st.AgentPanes(ws)
		if len(aps) > 1 {
			v.agents[ws.ID] = aps
		}
		if p := tabProgram(st, ws, v.agents[ws.ID]); p != nil {
			v.program[ws.ID] = p
		}
		qn, qheld := 0, false
		if ws.Chat != "" {
			q := st.ChatQueues[ws.Chat]
			qn, qheld = qn+q.N, qheld || q.Held != ""
		}
		for _, ap := range aps {
			if st.DraftHeld[ap.Pane.ID] {
				v.draftHeld[ws.ID] = true
			}
			if q, ok := st.ChatQueues[ap.Pane.ID]; ok {
				qn, qheld = qn+q.N, qheld || q.Held != ""
			}
		}
		if qn > 0 {
			if qheld {
				v.queueLabel[ws.ID] = strconv.Itoa(qn) + " held"
			} else {
				v.queueLabel[ws.ID] = strconv.Itoa(qn) + " queued"
			}
		}
	}
	v.own = map[string]*model.Activity{}
	for r, kids := range v.kids {
		// TabActivities already promoted finished roots with working children
		// to StateWatching; keep that as v.own[r] before asking workers fold in.
		v.own[r] = v.activity[r]
		// Folded, the row then shows the most urgent of it and its
		// workers that ask, so a worker that asks shows on it folded or
		// not; a tie stays its own. Separate, each worker's row shows its own.
		if separate {
			continue
		}
		// why: only a worker that asks for input marks the parent. A finished
		// turn, a PR or plain work stays on the worker's own row.
		for _, k := range kids {
			if !asks(v.activity[k.ID]) {
				continue
			}
			v.activity[r] = urgent(v.activity[r], v.activity[k.ID])
			if u := urgent(v.unseen[r], v.unseen[k.ID]); u != nil {
				v.unseen[r] = u
			}
		}
	}
	for _, id := range st.TopOrder(session) {
		if _, live := v.activity[id]; live && v.rootOf[id] == "" || groups[id] {
			v.top = append(v.top, id)
		}
	}
	v.queued = map[string][]model.Task{}
	for _, t := range st.Tasks {
		if t.SessionID == session {
			g := t.GroupID
			if !groups[g] {
				g = ""
			}
			v.queued[g] = append(v.queued[g], t)
		}
	}
	return v
}

// asks reports whether a waits on the user's input: a question, an
// approval or a plan.
func asks(a *model.Activity) bool {
	return a != nil && (a.State == model.StateAwaitingInput || a.State == model.StatePendingApproval || a.State == model.StatePlanReady)
}

// urgent is b when its state ranks above a's (model.StateRank), else a.
func urgent(a, b *model.Activity) *model.Activity {
	if b != nil && (a == nil || model.StateRank(b.State) > model.StateRank(a.State)) {
		return b
	}
	return a
}

// ownActivity is tab id's own agents' activity: v.activity, which for a
// tab with workers shows theirs too, before they were folded in.
func (v *view) ownActivity(id string) *model.Activity {
	if a, ok := v.own[id]; ok {
		return a
	}
	return v.activity[id]
}

// groupOf is the group a live session shows under, "" when ungrouped.
func (v *view) groupOf(id string) string {
	if r := v.rootOf[id]; r != "" {
		id = r
	}
	if v.groupOfMap != nil {
		return v.groupOfMap[id]
	}
	for g, wss := range v.byProject {
		for _, ws := range wss {
			if ws.ID == id {
				return g
			}
		}
	}
	return ""
}

// order is the tab rows top to bottom as drawn: the top-level items in
// order, an expanded group's tabs at its place; or the inbox's. Folded,
// workers are sub-rows, not rows, and are left out; separate, the shown
// ones follow their parent.
func (s *Sidebar) order(v *view) []string {
	if v.inbox {
		return inboxOrder(v)
	}
	var out []string
	add := func(id string) {
		out = append(out, id)
		for _, k := range s.kidsShown(v, id) {
			out = append(out, k.ID)
		}
	}
	for _, id := range v.top {
		switch {
		case !v.groups[id]:
			add(id)
		case s.isExpanded(id):
			for _, ws := range v.byProject[id] {
				add(ws.ID)
			}
		}
	}
	return out
}

// follow expands the active tab's group when the active tab moved to
// another group.
func (s *Sidebar) follow(v *view) {
	if v.activeProject == s.activeProject {
		return
	}
	s.activeProject = v.activeProject
	if v.activeProject != "" {
		if s.expanded == nil {
			s.expanded = map[string]bool{}
		}
		s.expanded[v.activeProject] = true
	}
}

// Rows is session's tabs top to bottom as the sidebar lists them, without
// detached tabs, folded workers and the tabs of collapsed groups: the rows goto_tab_N
// counts; the inbox's rows while it shows. Like Layout, it expands the
// active tab's group when the active tab moved to another one, so the
// count holds while the sidebar is hidden.
func (s *Sidebar) Rows(st *model.State, session, active string) []string {
	view := st.View(session)
	v := s.viewOf(layout.Context{}, nil, &view, session, active)
	s.follow(v)
	return s.order(v)
}

// KidsFolded reports whether tab id's workers are folded away: into its
// row's count, or with SeparateWorkers into its fleet strip in the tree.
// The inbox gives separate workers rows of their own, folded never.
func (s *Sidebar) KidsFolded(id string) bool {
	if s.SeparateWorkers {
		return !s.Inbox && !s.kidsOpen[id]
	}
	return s.folded[id]
}

func (s *Sidebar) isExpanded(projectID string) bool { return s.expanded[projectID] }

func (s *Sidebar) project(id string) *projectState {
	p := s.projects[id]
	if p == nil {
		p = &projectState{}
		s.projects[id] = p
	}
	return p
}

// hovered reports whether the pointer is over the row or its buttons.
func (r *rowState) hovered() bool {
	return r.click.Hovered() || r.more.Hovered() || r.close.Hovered() || r.allow.Hovered() || r.deny.Hovered() || r.reply.Hovered() || r.choices.hovered() ||
		r.pr.Hovered() || r.archive.Hovered() || r.settle.Hovered() || r.fold.Hovered() || r.kids.Hovered()
}

func (s *Sidebar) row(id string) *rowState {
	r := s.rows[id]
	if r == nil {
		r = &rowState{}
		s.rows[id] = r
	}
	return r
}
