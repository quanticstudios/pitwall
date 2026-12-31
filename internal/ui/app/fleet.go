package app

import (
	"cmp"
	"context"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// fleetUI is the fleet view over the panes, opened over tab ws.
type fleetUI struct {
	on    bool
	ws    string
	shown bool // drawn on the previous frame; leaving resets focus and motion
	view  fleet.View
	// back is what had the keyboard when it opened, for its close: a pane
	// takes it back by itself, Crew and the sidebar are given it.
	back string // "", "crew" or "sidebar"

	scopeSession, savedOwner string
	initScope                bool

	// modes is the view each tab last showed the fleet in, by tab id, and
	// lastMode the one shown last in any tab; initMode picks one on open.
	modes    map[string]fleet.Mode
	lastMode fleet.Mode
	initMode bool
	// thumbs are the sign-off screenshots by wsImageKey, while the view is
	// open; thumbsLoaded counts the decoded ones, so the frame cache sees
	// them arrive.
	thumbs          map[wsImageKey]*thumb
	inspectedThumbs []wsImageKey // remote thumbs of the currently inspected sign-off
	thumbsLoaded    atomic.Int64

	shownWorker    *panel.Worker
	shownInspect   fleet.Inspect
	answersVisible bool

	msgID       uint64
	msgSession  string
	askedAt     time.Time
	waiting     bool
	page        []model.FleetMessage // pages in progress, oldest first
	msgs        []model.FleetMessage // today's messages, newest first
	msgsRev     uint64
	note        string // what happened to the last respawn
	noteErr     bool
	noteFor     string // the lane the note is about
	respawnPane string // the pane a respawn is replacing
	oldRefusal  string // the notice dismissed before the current respawn

	cacheValid   bool
	cacheAt      time.Time
	cacheKey     fleetCacheKey
	cacheFrame   fleet.Frame
	cacheWorkers map[string]*panel.Worker
	cacheBuilds  int
}

type fleetCacheKey struct {
	version    uint64
	hostSig    uint64
	session    string
	savedOwner string
	scope      string
	selected   string
	covered    bool
	msgsRev    uint64
	note       string
	noteErr    bool
	noteFor    string
	sendNote   string
	sendErr    bool
	linkLevel  int
	canAnswer  bool
	presets    string
	feedTurns  int
	feedSubs   int
	feedLast   int64
	thumbs     int64
}

// fleetOnTab reports whether the fleet view is open in the shown tab.
func (u *ui) fleetOnTab() bool {
	return u.fleet.on && u.nav.workspace == u.fleet.ws
}

// fleetShown reports whether the fleet view currently covers the shown tab's
// panes (not hidden behind another tab or covering view).
func (u *ui) fleetShown() bool {
	return u.fleetOnTab() && !u.settings.Shown() && !u.reader.On() && !u.review.on &&
		!u.boardOn && !u.mon.on && u.find.pane == ""
}

// syncCovering closes transient tab-scoped overlays once another tab is shown,
// leaving a tab's fleet view intact.
func (u *ui) syncCovering() {
	if u.settings.Shown() && u.settingsWS != "" && u.nav.workspace != u.settingsWS {
		u.settings.Hide()
	}
	if u.reader.On() && u.readerWS != "" && u.nav.workspace != u.readerWS {
		u.reader.Close()
	}
	if u.review.on && u.review.ws != "" && u.nav.workspace != u.review.ws {
		u.review.hide()
	}
	if u.boardOn && u.boardWS != "" && u.nav.workspace != u.boardWS {
		u.boardOn = false
	}
	if u.mon.on && u.mon.ws != "" && u.nav.workspace != u.mon.ws {
		u.mon.on = false
	}
}

// layoutUnderlying draws what sits beneath a closing covering view on the
// shown tab: its fleet view if open, else its panes.
func (u *ui) layoutUnderlying(gtx gl.Context, st *model.State) {
	if u.fleetShown() {
		u.layoutFleet(gtx, st)
	} else {
		u.layoutPanes(gtx, st)
	}
}

func (u *ui) syncFleetScope(st *model.State) {
	session := u.nav.session
	if u.fleet.on {
		if w := findWorkspace(st, u.fleet.ws); w == nil {
			u.fleet.back = ""
			u.closeFleet()
		} else {
			session = w.SessionID
		}
	}
	var owner string
	if s := st.Session(session); s != nil {
		if w := st.Workspace(s.FleetOwner); w != nil && w.SessionID == session {
			owner = s.FleetOwner
		}
	}
	if session != u.fleet.scopeSession || owner != u.fleet.savedOwner {
		sessionChanged := session != u.fleet.scopeSession
		u.fleet.scopeSession, u.fleet.savedOwner = session, owner
		u.fleet.view.Scope = owner
		u.fleet.view.FallbackAll = false
		if sessionChanged && u.fleet.on {
			u.fleet.view.ResetMotion()
			if owner == "" {
				u.applyDefaultFleetScope(st, time.Time{})
			}
		}
	}
}

func (u *ui) applyDefaultFleetScope(st *model.State, now time.Time) {
	fs := fleetState(st, u.nav.session)
	g := graph.Build(graph.Input{State: fs, Settings: u.cfg, Now: now})
	scope := defaultFleetScope(fs, g, u.nav.workspace)
	u.fleet.view.Scope = scope
	u.fleet.view.FallbackAll = scope == ""
}

// FleetReader is a backend that hands over FleetMessagesResult replies.
type FleetReader interface {
	FleetMessageResults() []proto.FleetMessagesResult
}

// fleetPoll is how often an open fleet view asks for today's messages.
const fleetPoll = 10 * time.Second

// toggleFleet opens the fleet view in place of the panes and the agent
// panel, brings it to the front when covered on the shown tab, moves it to
// the shown tab when open on another, or closes it when currently shown.
func (u *ui) toggleFleet() {
	if u.fleetShown() {
		u.closeFleet()
		return
	}
	u.settings.Hide()
	u.review.hide()
	u.reader.Close()
	u.boardOn, u.mon.on = false, false
	if u.find.pane != "" {
		u.closeFind(!u.find.keep)
	}
	u.nav.peek = ""
	if u.fleetOnTab() {
		u.leaveSidebar()
		u.fleet.view.ResetMotion()
		u.fleet.view.Focus()
		return
	}
	u.fleet.back = ""
	switch {
	case u.panel.view.CrewFocused():
		u.fleet.back = "crew"
	case u.sidebar.Focused():
		u.fleet.back = "sidebar"
		u.leaveSidebar() // its mode would keep the keyboard from the view
	}
	u.fleet.shownWorker = nil
	u.fleet.shown = false
	u.fleet.on, u.fleet.ws, u.fleet.initScope, u.fleet.initMode = true, u.nav.workspace, true, true
	u.fleet.view.ResetMotion()
	u.fleet.view.Focus()
	u.fleet.msgID++
	u.fleet.askedAt, u.fleet.waiting, u.fleet.page = time.Time{}, false, nil
}

// closeFleet closes the fleet view and gives the keyboard back to what
// had it when it opened.
func (u *ui) closeFleet() {
	if !u.fleet.on {
		return
	}
	onTab := u.fleetOnTab()
	u.fleet.on, u.fleet.ws, u.fleet.shown = false, "", false
	if onTab {
		u.nav.peek = ""
	}
	u.fleet.shownWorker, u.fleet.thumbs, u.fleet.inspectedThumbs = nil, nil, nil
	u.fleet.cacheValid = false
	u.fleet.view.ClearFilter()
	switch u.fleet.back {
	case "crew":
		u.panel.view.FocusCrew()
	case "sidebar":
		if !u.sidebar.Focused() {
			u.nav.sidebarKeys = true
		}
	}
	u.fleet.back = ""
}

// fleetKeys reports whether toggle_fleet's chords are the window's: the fleet
// view is open on the shown tab, or the shown session has a fleet.
func (u *ui) fleetKeys(st *model.State) bool {
	return u.fleetOnTab() || graph.HasFleet(fleetState(st, u.nav.session))
}

func (u *ui) fleetKey(e key.Event) bool {
	if u.fleetShown() && u.nav.peek != "" && e.State == key.Press && e.Name == key.NameSpace && e.Modifiers == 0 {
		u.nav.peek, u.nav.swallow = "", e.Name
		u.fleet.view.Focus()
		return true
	}
	return false
}

func (u *ui) fleetAnswer(st *model.State, allow bool) {
	w := u.fleet.shownWorker
	if !u.fleetShown() || !u.fleet.answersVisible || w == nil || w.ID != u.fleet.view.Selected {
		return
	}
	for i, o := range u.fleet.shownInspect.Options {
		if o.Approval && !o.Disabled && o.Allow == allow {
			u.fleetAct(st, fleet.Act{Kind: fleet.ActAnswer, Lane: w.ID, Option: i}, w, u.fleet.shownInspect)
			return
		}
	}
}

// layoutFleet draws the fleet view for its owning tab, or the shown tab's
// panes while another tab is shown.
func (u *ui) layoutFleet(gtx gl.Context, st *model.State) {
	if u.nav.workspace != u.fleet.ws {
		u.layoutPanes(gtx, st)
		return
	}
	u.fleet.shown = true
	u.syncFleetScope(st)
	if u.fleet.initScope {
		u.fleet.initScope = false
		if u.fleet.savedOwner == "" {
			u.applyDefaultFleetScope(st, gtx.Now)
		}
	}
	u.fleetMessages(gtx)
	f, workers := u.fleetFrame(st, gtx.Now)
	if at := u.fleetThumbWakeup(); !at.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: at})
	}
	if u.fleet.initMode {
		u.fleet.initMode = false
		u.fleet.view.SetMode(u.fleet.openMode(f.Graph))
	}
	selected, scope, mode := u.fleet.view.Selected, u.fleet.view.Scope, u.fleet.view.Mode
	res := u.fleet.view.Layout(gtx, u.th, f)
	// Only a switch is remembered: Triage forced open by a worker that
	// needs you leaves the tab's own choice alone.
	if m := u.fleet.view.Mode; m != mode {
		if u.fleet.modes == nil {
			u.fleet.modes = map[string]fleet.Mode{}
		}
		u.fleet.modes[u.fleet.ws], u.fleet.lastMode = m, m
	}
	previousWorker, previousInspect := u.fleet.shownWorker, u.fleet.shownInspect
	u.fleet.shownWorker, u.fleet.shownInspect = workers[selected], f.Inspect
	u.fleet.answersVisible = res.AnswersVisible
	if selected != u.fleet.view.Selected || scope != u.fleet.view.Scope || mode != u.fleet.view.Mode {
		gtx.Execute(op.InvalidateCmd{})
	}
	if res.Close {
		u.closeFleet()
		gtx.Execute(op.InvalidateCmd{})
		return
	}
	if res.Act.Kind == fleet.ActSpec {
		if w := workers[res.Act.Lane]; w != nil && f.Inspect.SignOff != nil {
			spec := f.Inspect.SignOff.Spec
			fs := fleetState(st, u.nav.session)
			if ws := findWorkspace(&fs, w.ID); ws != nil {
				spec = mdview.Resolve(spec, signOffDir(&fs, ws))
			}
			u.openReader(st, w.PaneID, spec, image.Rectangle{Max: gtx.Constraints.Max})
		}
		return
	}
	if res.Act.Kind != fleet.ActNone {
		if res.Act.Kind == fleet.ActAnswer && !res.Act.Keyed {
			if previousWorker != nil && previousWorker.ID == res.Act.Lane {
				u.fleetAct(st, res.Act, previousWorker, previousInspect)
			}
		} else {
			u.fleetAct(st, res.Act, workers[res.Act.Lane], f.Inspect)
		}
		gtx.Execute(op.InvalidateCmd{})
	}
}

// openMode is the view the fleet opens in on its tab: Triage while a
// worker in g needs you, else the view the tab last used, else the one
// any tab used last, Triage at first.
func (f *fleetUI) openMode(g graph.Graph) fleet.Mode {
	if fleet.AnyNeedsYou(g) {
		return fleet.ModeTriage
	}
	if m, ok := f.modes[f.ws]; ok {
		return m
	}
	if len(f.modes) > 0 {
		return f.lastMode
	}
	return fleet.ModeTriage
}

// signOffForm is the daemon's id for tab ws's sign-off form, as
// internal/daemon/fleet_stages.go names it.
func signOffForm(ws string) string { return "stage-signoff-" + ws }

// fleetAct does what the inspector or a key asked of worker w.
func (u *ui) fleetAct(st *model.State, a fleet.Act, w *panel.Worker, in fleet.Inspect) {
	if w == nil {
		return
	}
	switch a.Kind {
	case fleet.ActShow:
		u.crewAction(st, panel.CrewAction{Kind: panel.CrewOpen, WorkspaceID: w.ID, PaneID: w.PaneID, ChatID: w.ChatID})
	case fleet.ActPeek:
		u.openPeek(st, w.ID, w.PaneID)
	case fleet.ActAnswer:
		if a.Option < 0 || a.Option >= len(in.Options) || in.Options[a.Option].Disabled {
			return
		}
		if u.fleet.noteFor == w.ID {
			u.fleet.noteFor, u.fleet.respawnPane = "", ""
		}
		u.crewAction(st, panel.AnswerAction(w, in.Options[a.Option]))
	case fleet.ActBuild, fleet.ActSendBack:
		if in.SignOff == nil || !in.SignOff.Open {
			return
		}
		button := "build"
		if a.Kind == fleet.ActSendBack {
			button = "send-back"
		}
		u.crewAction(st, panel.CrewAction{Kind: panel.CrewFormAnswer, WorkspaceID: w.ID, PaneID: w.PaneID, FormID: signOffForm(w.ID), FormButtonID: button})
	case fleet.ActRespawn:
		if u.link().Level < proto.Since(proto.RespawnAs{}) {
			u.fleetNote(w.ID, "The daemon runs an older pitwall; update it to respawn from here", true)
			return
		}
		oldRefusal := ""
		if strings.HasPrefix(st.Notice, proto.RespawnRefusedPrefix) {
			oldRefusal = st.Notice
			u.send(proto.DismissNotice{Notice: oldRefusal})
		}
		if !u.send(proto.RespawnAs{Workspace: w.ID, Pane: a.Pane, Preset: a.Preset}) {
			u.fleetNote(w.ID, "Not connected to the daemon", true)
			return
		}
		u.fleetNote(w.ID, "Respawning as "+a.Preset+"…", false)
		u.fleet.respawnPane, u.fleet.oldRefusal = a.Pane, oldRefusal
	case fleet.ActAskStatus:
		if u.link().Level < proto.Since(proto.AskStatus{}) {
			u.fleetNote(w.ID, "The daemon runs an older pitwall; update it to ask for status from here", true)
			return
		}
		pane := cmp.Or(a.Pane, w.PaneID)
		if !u.send(proto.AskStatus{Workspace: w.ID, Pane: pane}) {
			u.fleetNote(w.ID, "Not connected to the daemon", true)
			return
		}
		u.fleetNote(w.ID, "Asked for status", false)
	}
}

func (u *ui) fleetNote(lane, note string, isErr bool) {
	u.fleet.note, u.fleet.noteErr, u.fleet.noteFor = note, isErr, lane
	u.fleet.respawnPane = ""
}

func (u *ui) syncFleetRespawn(st *model.State) {
	if id := u.fleet.respawnPane; id != "" {
		p := findPane(st, id)
		// shortcut: identical refusals share notice text; use a request ID if a retry needs its own result.
		refused := st.Notice != u.fleet.oldRefusal && strings.HasPrefix(st.Notice, proto.RespawnRefusedPrefix)
		if st.Notice == "" {
			u.fleet.oldRefusal = ""
		}
		if p == nil || p.Exited || refused {
			u.fleet.noteFor, u.fleet.respawnPane = "", ""
		}
	}
}

// fleetMessages asks for today's messages when the view opens and every
// fleetPoll while it stays open, and takes the replies.
func (u *ui) fleetMessages(gtx gl.Context) {
	const limit = 512
	f := &u.fleet
	if f.msgSession != u.nav.session {
		f.msgSession = u.nav.session
		f.msgID++
		f.askedAt, f.waiting, f.page, f.msgs = time.Time{}, false, nil, nil
		f.msgsRev++
	}
	link := u.link()
	if link.State != LinkUp || link.Level < proto.FleetViewActionsLevel || f.msgSession == "" {
		return
	}
	request := func(at time.Time, seq uint64, id string) {
		f.msgID++
		f.askedAt = gtx.Now
		f.waiting = u.send(proto.FleetMessages{ID: f.msgID, Since: at, AfterSeq: seq, AfterID: id, Session: f.msgSession, Limit: limit})
	}
	if r, ok := u.b.(FleetReader); ok {
		for _, res := range r.FleetMessageResults() {
			if !f.waiting || res.ID != f.msgID {
				continue
			}
			f.waiting = false
			f.page = append(f.page, res.Messages...)
			if res.Err == "" && len(res.Messages) == limit {
				last := f.page[len(f.page)-1]
				request(last.At, last.Seq, last.ID)
				continue
			}
			if res.Err == "" || f.msgs == nil {
				slices.Reverse(f.page)
				f.msgs = f.page
				f.msgsRev++
			}
			f.page = nil
		}
	}
	if gtx.Now.Sub(f.askedAt) >= fleetPoll {
		f.page = nil
		y, m, d := gtx.Now.Local().Date()
		request(time.Date(y, m, d, 0, 0, 0, 0, time.Local), 0, "")
	}
	gtx.Execute(op.InvalidateCmd{At: f.askedAt.Add(fleetPoll)})
}

// defaultFleetScope returns the orchestrator id for the focused tab ws: ws
// itself when it owns workers or queued tasks, or the orchestrator whose fleet
// ws (or an ancestor tab) belongs to. Returns "" when ws belongs to no fleet.
func defaultFleetScope(fs model.State, g graph.Graph, ws string) string {
	if ws == "" {
		return ""
	}
	hasFleet := map[string]bool{}
	for _, o := range g.Orchestrators {
		if o.Workers > 0 || o.Queued > 0 {
			hasFleet[o.ID] = true
		}
	}
	if hasFleet[ws] {
		return ws
	}
	for _, l := range g.Lanes() {
		if l.Workspace == ws && hasFleet[l.Owner] {
			return l.Owner
		}
		for _, c := range l.Crew {
			if !c.Subagent && c.ID == ws && hasFleet[l.Owner] {
				return l.Owner
			}
		}
	}
	seen := map[string]bool{ws: true}
	for cur := ws; cur != ""; {
		if owner, _, ok := fs.FleetTaskOf(cur); ok && hasFleet[owner] {
			return owner
		}
		w := fs.Workspace(cur)
		if w == nil || w.Parent == "" || seen[w.Parent] {
			break
		}
		cur = w.Parent
		seen[cur] = true
		if hasFleet[cur] {
			return cur
		}
	}
	return ""
}

// fleetState is st cut to the shown session: its tabs, closed tabs and
// the plans of its orchestrators.
func fleetState(st *model.State, session string) model.State {
	in := map[string]bool{}
	out := *st
	out.Workspaces = nil
	for _, w := range st.Workspaces {
		if w.SessionID == session {
			out.Workspaces = append(out.Workspaces, w)
			in[w.ID] = true
		}
	}
	out.Closed = nil
	for _, c := range st.Closed {
		if c.Tab.SessionID == session {
			out.Closed = append(out.Closed, c)
			in[c.Tab.ID] = true
		}
	}
	out.Fleet = map[string]model.FleetPlan{}
	for o, p := range st.Fleet {
		if in[o] {
			out.Fleet[o] = p
		}
	}
	return out
}

func crewFeedSig(f *flow.Feed) (turns, subs int, last int64) {
	if f == nil {
		return 0, 0, 0
	}
	turns, subs = len(f.Turns), len(f.Subagents)
	if turns > 0 {
		t := &f.Turns[turns-1]
		last = max(last, t.Start.UnixNano(), t.End.UnixNano())
	}
	for i := range f.Subagents {
		s := &f.Subagents[i]
		last = max(last, s.Start.UnixNano(), s.End.UnixNano())
	}
	return turns, subs, last
}

// fleetFrame is what the fleet view draws of st at now, and the Crew row
// of each worker on it, by lane id.
func (u *ui) fleetFrame(st *model.State, now time.Time) (fleet.Frame, map[string]*panel.Worker) {
	var presets strings.Builder
	for i, p := range u.cfg.Presets {
		if i > 0 {
			presets.WriteByte(0)
		}
		presets.WriteString(p.Name)
	}
	sendNote, sendErr := u.panel.view.SendFeedback(u.fleet.view.Selected)
	var selFeed *flow.Feed
	if sel := u.fleet.view.Selected; sel != "" {
		invalidate := u.invalidate
		if invalidate == nil {
			invalidate = func() {}
		}
		selFeed = u.crewFeed(st, sel, invalidate)
	}
	feedTurns, feedSubs, feedLast := crewFeedSig(selFeed)
	for k, c := range u.fleet.thumbs {
		if k.remote && c.checking {
			u.pollRemoteThumb(k, c, now)
		}
	}
	thumbDue := false
	for _, k := range u.fleet.inspectedThumbs {
		if c := u.fleet.thumbs[k]; c != nil && !c.checking && remoteThumbDue(c, now) {
			thumbDue = true
			break
		}
	}
	key := fleetCacheKey{
		version:    st.Version,
		hostSig:    hostsSig(u.hosts),
		session:    u.nav.session,
		savedOwner: u.fleet.savedOwner,
		scope:      u.fleet.view.Scope,
		selected:   u.fleet.view.Selected,
		covered:    u.nav.peek != "",
		msgsRev:    u.fleet.msgsRev,
		note:       u.fleet.note,
		noteErr:    u.fleet.noteErr,
		noteFor:    u.fleet.noteFor,
		sendNote:   sendNote,
		sendErr:    sendErr,
		linkLevel:  u.link().Level,
		canAnswer:  u.canAnswer(),
		presets:    presets.String(),
		feedTurns:  feedTurns,
		feedSubs:   feedSubs,
		feedLast:   feedLast,
		thumbs:     u.fleet.thumbsLoaded.Load(),
	}
	if !thumbDue && st.Version != 0 && u.fleet.cacheValid && u.fleet.cacheKey == key && !now.IsZero() && now.Sub(u.fleet.cacheAt) >= 0 && now.Sub(u.fleet.cacheAt) < time.Second {
		return u.fleet.cacheFrame, u.fleet.cacheWorkers
	}
	u.fleet.cacheBuilds++
	u.fleet.inspectedThumbs = nil
	fs := fleetState(st, u.nav.session)
	g := graph.Build(graph.Input{State: fs, Settings: u.cfg, Now: now})
	orchestrators := g.Orchestrators
	if owner := u.fleet.savedOwner; owner != "" && !slices.ContainsFunc(orchestrators, func(o graph.Orchestrator) bool { return o.ID == owner }) {
		if w := fs.Workspace(owner); w != nil {
			orchestrators = append(slices.Clone(orchestrators), graph.Orchestrator{ID: owner, Name: tabTitle(*w)})
		}
	}
	scope := u.fleet.view.Scope
	if scope != "" {
		if slices.ContainsFunc(orchestrators, func(o graph.Orchestrator) bool { return o.ID == scope }) {
			g = graph.Build(graph.Input{State: fs, Settings: u.cfg, Orchestrator: scope, Now: now})
		} else {
			u.fleet.view.Scope = ""
		}
	}
	f := fleet.Frame{Graph: g, Now: now, Covered: u.nav.peek != "",
		Orchestrators: orchestrators,
		Company:       fleetCompany(fs, scope, now),
		Faces:         &u.faces,
		HostOf:        u.hostOf,
		Paths:         map[string]string{}, Crew: map[string][]crew.Item{}, Agents: map[string]model.Provider{},
		CrewFaces: map[string]*model.AgentFace{}, Rows: map[string]fleet.Row{}}
	workers := map[string]*panel.Worker{}
	for _, l := range g.Lanes() {
		w := findWorkspace(&fs, l.Workspace)
		if w == nil {
			continue
		}
		id := l.ID
		row := u.crewWorker(&fs, w, fs.WorkerRow(*w), false)
		workers[id] = &row
		r := fleetRow(&row, u.fleet.msgs, now)
		r.Ahead = fs.Stats[w.ID].Ahead
		f.Rows[id] = r
		f.Paths[id] = fs.LivePath(*w)
		own := slices.DeleteFunc(u.crewWorkers(&fs, *w), func(w panel.Worker) bool { return w.TabClosed })
		if id == u.fleet.view.Selected {
			f.Crew[id] = crew.BuildItems(own, selFeed, now)
			f.Inspect = u.inspect(&row, l, g, fs)
			f.Inspect.SignOff = u.signOff(&fs, w, now)
		} else if len(own) > 0 {
			f.Crew[id] = crew.BuildItems(own, nil, now)
		}
		for _, c := range own {
			cw := findWorkspace(&fs, c.ID)
			if p := agentPane(&fs, cw); p != nil {
				f.Agents[c.ID] = p.Provider
			}
			if cw != nil {
				if cf := sidebar.FaceFor(&fs, cw.Lane.Agent, cw.Lane.Face); cf != nil {
					f.CrewFaces[c.ID] = cf
				}
			}
		}
	}
	msgs := u.fleet.msgs
	if scope := u.fleet.view.Scope; scope != "" {
		inScope := func(a model.FleetActor) bool {
			return a.Workspace == scope || a.Orchestrator == scope || workers[a.Workspace] != nil
		}
		msgs = nil
		for _, m := range u.fleet.msgs {
			if inScope(m.From) || inScope(m.To) {
				msgs = append(msgs, m)
			}
		}
	}
	f.Messages, f.Last = fleetPosts(msgs, g, fs)
	key.scope = u.fleet.view.Scope
	u.fleet.cacheValid = st.Version != 0
	u.fleet.cacheAt = now
	u.fleet.cacheKey = key
	u.fleet.cacheFrame = f
	u.fleet.cacheWorkers = workers
	return f, workers
}

// fleetRow is what worker w's Triage row says beyond the graph: what it
// asks while it needs you, and how often pitwall sent it failed checks
// today (msgs newest first).
func fleetRow(w *panel.Worker, msgs []model.FleetMessage, now time.Time) fleet.Row {
	var r fleet.Row
	y, m, d := now.Local().Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	for _, msg := range msgs {
		if msg.At.Before(day) {
			break
		}
		if msg.Kind == model.FleetCI && msg.To.Workspace == w.ID {
			r.CISent++
		}
	}
	if w.State != model.LaneNeedsYou {
		return r
	}
	act := w.Activity
	switch {
	case strings.HasPrefix(w.FormID, signOffForm("")):
		r.Ask = "design ready to sign off"
	case w.FormID != "":
		r.Ask, r.Detail = "waiting on a form", w.FormTitle
	case act != nil && act.State == model.StatePendingApproval && act.Command != "":
		r.Ask, r.Detail = "asks to run a command", firstLine(act.Command)
	case act != nil && act.State == model.StatePendingApproval:
		r.Ask, r.Detail = "asks for approval", firstLine(act.Detail)
	case act != nil && act.State == model.StatePlanReady:
		r.Ask, r.Detail = "plan ready to review", firstLine(act.Detail)
	default:
		r.Ask, r.Detail = "asks a question", firstLine(crew.QuestionText(w))
	}
	return r
}

// firstLine is s up to its first line break, trimmed.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}

// remoteThumbRevalidate is how long a cached remote sign-off thumbnail is kept
// before rechecking its modification time with the owning daemon.
const remoteThumbRevalidate = 2 * time.Second

// signOff is tab w's pending designer sign-off for the inspector, its
// screenshots loading in the background; nil for none.
func (u *ui) signOff(fs *model.State, w *model.Workspace, now time.Time) *fleet.SignOff {
	so := w.Lane.SignOff
	if so == nil || w.Lane.PendingAdvance != nil {
		return nil
	}
	out := &fleet.SignOff{Next: so.NextAgent, Summary: so.Summary, Spec: so.Spec,
		Open: slices.ContainsFunc(fs.Forms, func(f model.Form) bool { return f.ID == signOffForm(w.ID) })}
	dir := signOffDir(fs, w)
	remote := u.hostOf(w.ID) != "" || Host != ""
	for _, src := range so.Images {
		out.Thumbs = append(out.Thumbs, u.signOffThumb(w.ID, dir, src, remote, so.OpenedAt, now))
	}
	return out
}

// signOffDir is the folder tab w's sign-off paths are relative to, as its
// form reads them: the worktree, not where the pane has gone since.
func signOffDir(fs *model.State, w *model.Workspace) string {
	return cmp.Or(w.Path, fs.LivePath(*w))
}

// thumb is a sign-off screenshot as decoded from its file at mod, or fetched
// and conditionally revalidated against modNano from a remote daemon.
type thumb struct {
	mod       time.Time
	modNano   int64
	openedAt  time.Time
	checkedAt time.Time
	checking  bool
	img       *formImg
}

// remoteThumbDue reports whether c's remote thumbnail should be revalidated at now.
func remoteThumbDue(c *thumb, now time.Time) bool {
	return now.IsZero() || c.checkedAt.IsZero() || now.Sub(c.checkedAt) < 0 || now.Sub(c.checkedAt) >= remoteThumbRevalidate
}

// fleetThumbWakeup is the earliest revalidation deadline among the currently
// inspected sign-off's remote thumbnails, or zero when none are waiting on a timer.
func (u *ui) fleetThumbWakeup() time.Time {
	var next time.Time
	for _, k := range u.fleet.inspectedThumbs {
		c := u.fleet.thumbs[k]
		if c == nil || c.checking || c.checkedAt.IsZero() {
			continue
		}
		at := c.checkedAt.Add(remoteThumbRevalidate)
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	return next
}

// pollRemoteThumb advances an in-flight remote thumbnail fetch or revalidation.
func (u *ui) pollRemoteThumb(k wsImageKey, c *thumb, now time.Time) {
	if !c.checking {
		return
	}
	res, ok := u.workspaceImage(k.ws, k.path, 480, c.modNano)
	if !ok {
		return
	}
	if res.Unchanged {
		if c.modNano != 0 {
			c.checking = false
			c.checkedAt = now
		}
		return
	}
	c.checking = false
	c.checkedAt = now
	if res.Err != "" {
		c.modNano = 0
	} else {
		c.modNano = res.ModTime
	}
	u.applyRemoteImage(c.img, res, 480, func() { u.fleet.thumbsLoaded.Add(1) })
}

// signOffThumb is the screenshot at src, decoded in the background once per
// change to a local file or fetched and revalidated from wsID's daemon for a
// remote workspace.
func (u *ui) signOffThumb(wsID, dir, src string, remote bool, openedAt, now time.Time) fleet.Thumb {
	src = strings.TrimSpace(src)
	base := filepath.Base(filepath.FromSlash(src))
	t := fleet.Thumb{Name: base}
	if strings.Contains(src, "://") {
		return t
	}
	if u.fleet.thumbs == nil {
		u.fleet.thumbs = map[wsImageKey]*thumb{}
	}
	var fi *formImg
	if remote {
		key := wsImageKey{remote: true, ws: wsID, path: src}
		u.fleet.inspectedThumbs = append(u.fleet.inspectedThumbs, key)
		c := u.fleet.thumbs[key]
		if c == nil {
			c = &thumb{openedAt: openedAt, img: &formImg{}, checking: true}
			u.fleet.thumbs[key] = c
		} else if !c.checking && (!c.openedAt.Equal(openedAt) || remoteThumbDue(c, now)) {
			c.openedAt = openedAt
			c.checking = true
		}
		u.pollRemoteThumb(key, c, now)
		fi = c.img
	} else {
		path := mdview.Resolve(src, dir)
		if !filepath.IsAbs(path) {
			return t
		}
		var mod time.Time
		if st, err := os.Stat(path); err == nil {
			mod = st.ModTime()
		}
		key := wsImageKey{path: path}
		c := u.fleet.thumbs[key]
		if c == nil || !c.mod.Equal(mod) {
			fi = &formImg{}
			u.fleet.thumbs[key] = &thumb{mod: mod, img: fi}
			u.loadFormImg(fi, func() (image.Image, error) {
				return mdview.LoadImage(context.Background(), mdview.Where{Path: path}, 480)
			}, func() { u.fleet.thumbsLoaded.Add(1) })
		} else {
			fi = c.img
		}
	}
	fi.mu.Lock()
	defer fi.mu.Unlock()
	if !fi.loaded {
		t.Name = "Loading " + base + "…"
		return t
	}
	if fi.err != "" {
		t.Name = base + ": " + fi.err
		return t
	}
	t.Img, t.Size = fi.op, fi.size
	return t
}

// inspect is the inspector's question, messages and presets for lane l,
// worker w.
func (u *ui) inspect(w *panel.Worker, l *graph.Lane, g graph.Graph, fs model.State) fleet.Inspect {
	var in fleet.Inspect
	if w != nil && w.State == model.LaneNeedsYou {
		in.Question = crew.QuestionText(w)
		if w.Activity != nil {
			in.AskedAt = w.Activity.UpdatedAt
		}
		in.Options = crew.QuestionOptions(w, u.canAnswer(), u.link().Level >= proto.Since(proto.Press{}), remote.Answerable)
	}
	in.Feedback, in.FeedbackErr = u.panel.view.SendFeedback(l.ID)
	if u.fleet.noteFor == l.ID {
		in.Feedback, in.FeedbackErr = u.fleet.note, u.fleet.noteErr
	}
	for _, m := range u.fleet.msgs { // newest first
		if m.From.Workspace == l.ID || m.To.Workspace == l.ID {
			in.Messages = append(in.Messages, post(m, g, fs))
			if len(in.Messages) == 4 {
				break
			}
		}
	}
	if w != nil && w.ChatID == "" && u.link().Level >= proto.Since(proto.RespawnAs{}) {
		if ws := fs.Workspace(w.ID); ws != nil {
			for _, p := range fs.AgentPanes(*ws) {
				if !p.Pane.Exited && (in.RespawnPane == "" || p.Pane.ID == w.PaneID) {
					in.RespawnPane = p.Pane.ID
				}
			}
			if in.RespawnPane != "" {
				for _, p := range u.cfg.Presets {
					in.Presets = append(in.Presets, p.Name)
				}
			}
		}
	}
	return in
}

// fleetPosts turns the journal's messages, newest first, into the map's
// arrows and the ticker's latest line.
func fleetPosts(msgs []model.FleetMessage, g graph.Graph, fs model.State) ([]graph.Message, *fleet.Post) {
	var out []graph.Message
	for _, m := range slices.Backward(msgs) {
		from, to := actorID(m.From), actorID(m.To)
		if from == "" || to == "" {
			continue
		}
		out = append(out, graph.Message{From: from, To: to, At: m.At, Kind: string(m.Kind),
			Delivered: m.State == model.FleetDelivered, All: m.Broadcast != ""})
	}
	var last *fleet.Post
	if len(msgs) > 0 {
		p := post(msgs[0], g, fs)
		last = &p
	}
	return out, last
}

// actorID is a message end as the map names its nodes.
func actorID(a model.FleetActor) string {
	switch a.Kind {
	case model.FleetYou:
		return graph.NodeYou
	case model.FleetPitwall:
		return graph.NodePitwall
	}
	return a.Workspace
}

// post is m as the ticker and the inspector word it: a worker by its
// ticket, another tab by its name.
func post(m model.FleetMessage, g graph.Graph, fs model.State) fleet.Post {
	name := func(a model.FleetActor) string {
		switch a.Kind {
		case model.FleetYou:
			return "you"
		case model.FleetPitwall:
			return "pitwall"
		}
		for _, l := range g.Lanes() {
			if l.ID == a.Workspace && l.Ticket != "" {
				return l.Ticket
			}
		}
		if w := findWorkspace(&fs, a.Workspace); w != nil {
			return tabTitle(*w)
		}
		return "a closed tab"
	}
	return fleet.Post{At: m.At, From: name(m.From), To: name(m.To), Text: m.Excerpt}
}

// fleetCompany builds the Company row summary (who is on now and who ran today)
// for named agents in fs, optionally scoped to one orchestrator. Returns nil
// when no named agents are active or ran today.
func fleetCompany(fs model.State, scope string, now time.Time) []fleet.CompanyMember {
	if now.IsZero() {
		now = time.Now()
	}
	y, m, d := now.Local().Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	inScope := func(w model.Workspace) bool {
		if scope == "" {
			return true
		}
		if w.ID == scope || w.Parent == scope {
			return true
		}
		if owner, _, ok := fs.FleetTaskOf(w.ID); ok && owner == scope {
			return true
		}
		return false
	}

	on := map[string]int{}
	today := map[string]int{}
	faces := map[string]model.AgentFace{}
	recordFace := func(name string, explicit *model.AgentFace) {
		if name == "" {
			return
		}
		if _, ok := faces[name]; !ok {
			if f := sidebar.FaceFor(&fs, name, explicit); f != nil {
				faces[name] = *f
			}
		}
	}

	for _, w := range fs.Workspaces {
		if !inScope(w) {
			continue
		}
		if w.Lane.Agent != "" {
			recordFace(w.Lane.Agent, w.Lane.Face)
			active := false
			if !w.Detached {
				if model.Orchestrator(w) {
					active = true
				} else {
					st := fs.WorkerLaneState(w)
					active = st != model.LaneDone && st != model.LaneMerged
				}
			}
			if active {
				on[w.Lane.Agent]++
				today[w.Lane.Agent]++
			} else if !w.UpdatedAt.Before(dayStart) || !w.Lane.Start.Before(dayStart) || w.UpdatedAt.IsZero() {
				today[w.Lane.Agent]++
			}
		}
		for i, st := range w.Lane.Stages {
			if st.Agent == "" || i >= w.Lane.StageIndex {
				continue
			}
			recordFace(st.Agent, st.Face)
			if !st.FinishedAt.Before(dayStart) || !st.StartedAt.Before(dayStart) || (st.FinishedAt.IsZero() && st.StartedAt.IsZero()) {
				today[st.Agent]++
			}
		}
	}
	for _, c := range fs.Closed {
		w := c.Tab
		if !inScope(w) {
			continue
		}
		ranToday := !c.ClosedAt.Before(dayStart) || !w.UpdatedAt.Before(dayStart) || !w.Lane.Start.Before(dayStart)
		if !ranToday {
			continue
		}
		if len(w.Lane.Stages) > 0 {
			for _, st := range w.Lane.Stages {
				if st.Agent == "" {
					continue
				}
				if !st.StartedAt.IsZero() || !st.FinishedAt.IsZero() || st.Agent == w.Lane.Agent {
					recordFace(st.Agent, st.Face)
					today[st.Agent]++
				}
			}
		} else if w.Lane.Agent != "" {
			recordFace(w.Lane.Agent, w.Lane.Face)
			today[w.Lane.Agent]++
		}
	}
	if len(on) == 0 && len(today) == 0 {
		return nil
	}

	var out []fleet.CompanyMember
	seen := map[string]bool{}
	add := func(name string) {
		if seen[name] {
			return
		}
		onN, todayN := on[name], max(today[name], on[name])
		if onN == 0 && todayN == 0 {
			return
		}
		seen[name] = true
		f, ok := faces[name]
		if !ok {
			if rf := sidebar.FaceFor(&fs, name, nil); rf != nil {
				f = *rf
			}
		}
		out = append(out, fleet.CompanyMember{Face: f, On: onN, Today: todayN})
	}
	for _, a := range roster.Builtin() {
		add(a.Name)
	}
	var custom []string
	for name := range faces {
		if !seen[name] {
			custom = append(custom, name)
		}
	}
	slices.Sort(custom)
	for _, name := range custom {
		add(name)
	}
	return out
}
