package app

import (
	"cmp"
	"context"
	"encoding/json"
	"image"
	"path/filepath"
	"slices"
	"sync"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/form"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// SendReporter is optionally implemented by a Backend: TakeSendResult returns
// the daemon's latest proto.SendResult for pane, once.
type SendReporter interface {
	TakeSendResult(pane string) (proto.SendResult, bool)
}

// minPaneArea is the width the panes keep before the side panel shrinks, then
// hides.
const minPaneArea unit.Dp = 360

// panelWidth is the side panel's width in a window with avail pixels right
// of the sidebar: want, shrunk so the panes keep keep, and 0 when that
// leaves less than least.
func panelWidth(avail, want, least, keep int) int {
	w := min(want, avail-keep)
	if w < least {
		return 0
	}
	return w
}

// sidePanel is one window's side panel and what it reads: the agent's feed
// from flow.Watch, filled in from its own goroutine so the UI goroutine never
// waits on it.
type sidePanel struct {
	view panel.Panel

	councilLine       widget.Clickable       // the chat's council notice, which opens the Council tab
	councilDismiss    widget.Clickable       // the × on a finished council notice
	councilDismissTip time.Time              // when the pointer started hovering councilDismiss
	councilDismissed  map[councilBarKey]bool // dismissed verdict notices, by tab and council Started
	ask               *councilAsk            // an Ask the council waiting for the panel to show its tab

	mu        sync.Mutex
	watching  string // pane id, provider and transcript Watch follows, "" for none
	stopWatch context.CancelFunc
	watchGen  int
	feed      *flow.Feed

	// Crew auto-open, per-tab view, chat feed cache, and delivery tracking;
	// touched only on the UI goroutine.
	crewInit     bool
	hadWorkers   map[string]bool
	autoOpened   map[string]bool
	pendingOpen  map[string]bool
	tabView      map[string]panel.View
	chatSubs     map[string]*chatSubState
	pendingSends map[string]string // paneID -> workspaceID
	pendingChats map[string]string // chatID -> workspaceID
	drawnPanes   map[string]bool
	lastWS       string
	lastHadCrew  bool
	// crewHover is the hovered orchestrator chat's feed, read for its card.
	crewHover struct {
		chat string
		sig  chatSnapSig
		feed flow.Feed
	}
}

type chatSnapSig struct {
	rev      int64
	updated  string
	nContent int
	nLive    int
	lastID   string
	lastUpd  string
}

type chatSubState struct {
	known  bool
	sig    chatSnapSig
	hadSub bool
	feed   flow.Feed
}

func sigOfSnap(s session.Snapshot) chatSnapSig {
	sig := chatSnapSig{rev: s.Revision, updated: s.UpdatedAt, nContent: len(s.Content), nLive: len(s.Live)}
	if n := len(s.Content); n > 0 {
		sig.lastID, sig.lastUpd = s.Content[n-1].ID, s.Content[n-1].UpdatedAt
	}
	return sig
}

// follow points the panel at pane: a pane, provider or transcript change
// cancels the old Watch and starts a new one. A nil pane stops it. invalidate
// is called after new data lands.
func (s *sidePanel) follow(p *model.Pane, invalidate func()) {
	key := ""
	if p != nil && p.Transcript != "" && flow.Reads(p.Provider) {
		key = p.ID + "\x00" + string(p.Provider) + "\x00" + p.Transcript
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if key != s.watching {
		if s.stopWatch != nil {
			s.stopWatch()
			s.stopWatch = nil
		}
		s.watchGen++
		s.watching, s.feed = key, nil
		if key != "" {
			ctx, cancel := context.WithCancel(context.Background())
			s.stopWatch = cancel
			gen, provider, path := s.watchGen, p.Provider, p.Transcript
			go watchFeed(ctx, provider, path, func(f flow.Feed) {
				s.mu.Lock()
				if s.watchGen == gen {
					s.feed = &f
				}
				s.mu.Unlock()
				invalidate()
			})
		}
	}
}

func (s *sidePanel) stop() { s.follow(nil, nil) }

// syncCrewAutoOpen opens the right panel on Crew the first time a tab starts a
// worker. Tabs that already had workers at window start do not pop open, and a
// tab whose panel was already auto-opened once stays closed after dismissal.
// Auto-open for child workers reads st.WorkRail without touching chat
// subscriptions; subagents are checked only on the focused tab's chat, only
// when its snapshot version changes, and never on its first loaded snapshot.
func (u *ui) syncCrewAutoOpen(st *model.State) {
	p := &u.panel
	if len(st.Workspaces) == 0 {
		return
	}
	if !p.crewInit {
		p.crewInit = true
		p.hadWorkers = map[string]bool{}
		p.autoOpened = map[string]bool{}
		p.pendingOpen = map[string]bool{}
		p.tabView = map[string]panel.View{}
		p.chatSubs = map[string]*chatSubState{}
		for _, w := range st.Workspaces {
			if len(st.WorkRail(w.ID, nil)) > 0 {
				p.hadWorkers[w.ID] = true
				p.autoOpened[w.ID] = true
			}
		}
		return
	}
	live := make(map[string]bool, len(st.Workspaces))
	liveChats := make(map[string]bool, len(st.Workspaces))
	for _, w := range st.Workspaces {
		live[w.ID] = true
		if w.Chat != "" {
			liveChats[w.Chat] = true
		}
		has := len(st.WorkRail(w.ID, nil)) > 0
		if has && !p.hadWorkers[w.ID] && !p.autoOpened[w.ID] {
			p.pendingOpen[w.ID] = true
		}
		p.hadWorkers[w.ID] = has
	}
	for id := range p.hadWorkers {
		if !live[id] {
			delete(p.hadWorkers, id)
			delete(p.autoOpened, id)
			delete(p.pendingOpen, id)
			delete(p.tabView, id)
			p.view.DropCouncilTab(id)
		}
	}
	for id := range p.tabView {
		if !live[id] {
			delete(p.tabView, id)
			p.view.DropCouncilTab(id)
		}
	}
	for cid := range p.chatSubs {
		if !liveChats[cid] {
			delete(p.chatSubs, cid)
		}
	}
	// Check Claude/agent subagents only for the focused tab's chat (which the
	// window is already displaying), and only re-parse when its snapshot changes.
	now := time.Now()
	if ws := findWorkspace(st, u.nav.workspace); ws != nil && ws.Chat != "" {
		if ch, ok := u.b.(Chatter); ok {
			if snap, read := ch.Chat(ws.Chat); read {
				cs, changed := p.syncChatFeed(ws.Chat, snap, now)
				if changed && cs.hadSub && !p.autoOpened[ws.ID] {
					p.pendingOpen[ws.ID] = true
				}
			}
		}
	}
	if ws := u.nav.workspace; ws != "" && p.pendingOpen[ws] {
		delete(p.pendingOpen, ws)
		stillHasCrew := p.hadWorkers[ws]
		if !stillHasCrew {
			if w := findWorkspace(st, ws); w != nil && w.Chat != "" {
				if cs := p.chatSubs[w.Chat]; cs != nil && cs.hadSub {
					stillHasCrew = true
				}
			}
		}
		if stillHasCrew {
			p.autoOpened[ws] = true
			u.nav.panelOpen = true
			if p.tabView == nil {
				p.tabView = map[string]panel.View{}
			}
			p.tabView[ws] = panel.ViewCrew
			if p.lastWS == "" || p.lastWS == ws {
				u.panel.view.SetView(panel.ViewCrew)
			}
		}
	}
}

// crewFeed is the feed whose subagents tab id's hover card lists: its
// chat's, read through the backend whether or not the window shows it, or
// its focused agent pane's transcript, followed by the hover cards' watcher. It
// leaves the panel's chat cache alone, so only the active tab auto-opens
// the panel. Nil while none has been read.
func (u *ui) crewFeed(st *model.State, id string, invalidate func()) *flow.Feed {
	w := findWorkspace(st, id)
	if w == nil {
		return nil
	}
	if w.Chat == "" {
		return u.usage.feed(st, id, u.nav.focusIn(st, id), invalidate)
	}
	ch, ok := u.b.(Chatter)
	if !ok {
		return nil
	}
	snap, read := ch.Chat(w.Chat)
	if !read {
		return nil
	}
	sig, hc := sigOfSnap(snap), &u.panel.crewHover
	if hc.chat != w.Chat || hc.sig != sig {
		hc.chat, hc.sig, hc.feed = w.Chat, sig, flow.Chat(snap)
	}
	f := hc.feed
	return &f
}

// syncChatFeed updates the cached flow.Feed for chatID only when snap changes.
// newSubagent is true only when a visible Crew subagent appears after chatID's
// initial snapshot was already known (so past subagents after a GUI restart do
// not auto-open the panel, while a fresh subagent after stale ones dropped out
// still does).
func (s *sidePanel) syncChatFeed(chatID string, snap session.Snapshot, now time.Time) (cs *chatSubState, newSubagent bool) {
	if s.chatSubs == nil {
		s.chatSubs = map[string]*chatSubState{}
	}
	hasSub := func(f *flow.Feed) bool {
		in := panel.Input{Feed: f, Now: now}
		return in.HasCrew()
	}
	sig := sigOfSnap(snap)
	cs = s.chatSubs[chatID]
	if cs == nil {
		f := flow.Chat(snap)
		cs = &chatSubState{known: true, sig: sig, hadSub: hasSub(&f), feed: f}
		s.chatSubs[chatID] = cs
		return cs, false
	}
	if cs.known && cs.sig == sig {
		if cs.hadSub {
			cs.hadSub = hasSub(&cs.feed)
		}
		return cs, false
	}
	prevSub := cs.hadSub
	if prevSub {
		prevSub = hasSub(&cs.feed)
	}
	f := flow.Chat(snap)
	cs.sig = sig
	cs.feed = f
	cs.hadSub = hasSub(&f)
	if !cs.known {
		cs.known = true
		return cs, false
	}
	return cs, cs.hadSub && !prevSub
}

func (u *ui) saveTabView(wsID string, hasCrew bool) {
	if wsID == "" {
		return
	}
	if u.panel.tabView == nil {
		u.panel.tabView = map[string]panel.View{}
	}
	v := u.panel.view.View()
	if v == panel.ViewTimeline && !hasCrew {
		// Timeline is the sole fallback when Crew is absent: keep an explicit
		// Timeline choice made while Crew existed, otherwise leave the tab
		// unpinned so Crew becomes the default again when it returns.
		if u.panel.tabView[wsID] != panel.ViewTimeline {
			delete(u.panel.tabView, wsID)
		}
		return
	}
	u.panel.tabView[wsID] = v
}

// layoutPanel draws the side panel in r for the focused pane and keeps its
// readers following that pane; with r empty it stops them.
func (u *ui) layoutPanel(gtx gl.Context, st *model.State, r image.Rectangle) {
	if r.Empty() {
		u.panel.stop()
		u.panel.view.Hide()
		return
	}
	in := panel.Input{
		Pane:      findPane(st, u.nav.focused()),
		Faces:     &u.faces,
		HostOf:    u.hostOf,
		Now:       gtx.Now,
		ShowCost:  u.cfg.ShowCost,
		CanAnswer: u.canAnswer(),
		CanPress:  u.link().Level >= proto.Since(proto.Press{}),
	}
	chat := ""
	shown := findWorkspace(st, u.nav.workspace)
	if ws := shown; ws != nil {
		in.WorkspaceID = ws.ID
		if u.panel.lastWS != "" && u.panel.lastWS != ws.ID {
			u.saveTabView(u.panel.lastWS, u.panel.lastHadCrew)
			u.panel.view.SetView(u.panel.tabView[ws.ID])
			u.panel.view.ResetCouncil() // a draft belongs to the tab it was written in
			u.panel.lastHadCrew = false
		}
		if a := u.panel.ask; a != nil && a.ws == ws.ID {
			u.panel.ask = nil
			if a.convene {
				u.panel.view.AskCouncil(a.question)
			} else {
				u.panel.view.SetView(panel.ViewCouncil)
			}
		}
		u.panel.lastWS = ws.ID
		if c := findChat(st, ws.Chat); c != nil {
			// A chat has no pane; the panel follows it as one that runs its agent.
			in.Pane, chat = &model.Pane{ID: c.ID, WorkspaceID: ws.ID, Provider: c.Provider, Prompt: c.Title, Cwd: ws.Path}, c.ID
		}
		in.Workers = u.crewWorkersAt(st, *ws, in.Now)
	}
	if in.Pane != nil {
		for i := range st.Activities {
			if st.Activities[i].PaneID == in.Pane.ID {
				in.Activity = &st.Activities[i]
			}
		}
	}
	invalidate := u.invalidate
	if invalidate == nil {
		invalidate = func() {}
	}
	if curHost() != "" { // the transcript is on the host
		u.panel.follow(nil, invalidate)
	} else {
		u.panel.follow(in.Pane, invalidate)
	}
	u.panel.mu.Lock()
	in.Feed = u.panel.feed
	in.WaitFeed = u.panel.watching != "" && u.panel.feed == nil
	u.panel.mu.Unlock()
	var chatSub *chatSubState
	if ch, ok := u.b.(Chatter); ok && chat != "" {
		s, read := ch.Chat(chat)
		if read {
			chatSub, _ = u.panel.syncChatFeed(chat, s, in.Now)
			f := chatSub.feed
			in.Feed = &f
		}
		in.WaitFeed = !read
	}

	if shown != nil {
		u.councilInput(st, shown, &in)
	}
	hasCrew := len(in.Workers) > 0
	if !hasCrew {
		if chatSub != nil {
			hasCrew = chatSub.hadSub
		} else {
			hasCrew = in.HasCrew()
		}
	}
	if u.panel.lastWS != "" && !u.panel.lastHadCrew && hasCrew && u.panel.tabView[u.panel.lastWS] == "" {
		u.panel.view.SetView(panel.ViewCrew)
	}

	paint.FillShape(gtx.Ops, u.th.Border, clip.Rect{Min: r.Min, Max: image.Pt(r.Min.X+1, r.Max.Y)}.Op())
	r.Min.X++
	off := op.Offset(r.Min).Push(gtx.Ops)
	pgtx := gtx
	pgtx.Constraints = gl.Exact(r.Size())
	beforeOpen := slices.Clone(u.panel.view.OpenPanes())
	beforeWorkers := slices.Clone(u.panel.view.OpenWorkers())
	u.panel.view.Layout(pgtx, u.th, in)
	if !slices.Equal(beforeOpen, u.panel.view.OpenPanes()) && u.panel.drawnPanes != nil {
		u.showPanes(u.panel.drawnPanes)
	}
	if !slices.Equal(beforeWorkers, u.panel.view.OpenWorkers()) {
		gtx.Execute(op.InvalidateCmd{})
	}
	if u.panel.lastWS != "" {
		hasCrew = u.panel.view.HasCrew()
		u.saveTabView(u.panel.lastWS, hasCrew)
		u.panel.lastHadCrew = hasCrew
	}
	off.Pop()
	for _, act := range u.panel.view.Actions() {
		u.crewAction(st, act)
	}
	for _, act := range u.panel.view.CouncilActions() {
		u.councilAction(st, act)
	}
	if u.panel.view.ExpandFleet() && !u.fleetShown() {
		u.toggleFleet()
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (u *ui) crewWorkers(st *model.State, ws model.Workspace) []panel.Worker {
	return u.crewWorkersAt(st, ws, time.Now())
}

func (u *ui) crewWorkersAt(st *model.State, ws model.Workspace, now time.Time) []panel.Worker {
	var host func(model.Workspace) string
	if h, ok := u.b.(Hoster); ok {
		at := func(w model.Workspace) string {
			if s := h.HostOf(w.ID); s != "" {
				return s
			}
			return h.SessionHost(w.SessionID)
		}
		own := at(ws)
		host = func(w model.Workspace) string {
			if s := at(w); s != own {
				return s
			}
			return ""
		}
	}
	rows := st.WorkRail(ws.ID, host)
	g := graph.Build(graph.Input{State: *st, Now: now, Orchestrator: ws.ID})
	lanesByWS := map[string]*graph.Lane{}
	var queuedLanes []*graph.Lane
	for _, l := range g.Lanes() {
		if l.Queued {
			queuedLanes = append(queuedLanes, l)
			continue
		}
		if l.Workspace != "" {
			lanesByWS[l.Workspace] = l
		}
	}
	if len(rows) == 0 && len(queuedLanes) == 0 {
		return nil
	}
	wantPeek := map[string]bool{}
	for _, id := range u.panel.view.OpenWorkers() {
		wantPeek[id] = true
	}
	out := make([]panel.Worker, 0, len(rows)+len(queuedLanes))
	for _, row := range rows {
		w := st.Workspace(row.ID)
		if w == nil {
			continue
		}
		pw := u.crewWorker(st, w, row, wantPeek[w.ID])
		applyFleetLane(&pw, st, lanesByWS[w.ID])
		out = append(out, pw)
	}
	for _, ql := range queuedLanes {
		out = append(out, queuedCrewWorker(st, ql))
	}
	return out
}

func applyFleetLane(pw *panel.Worker, st *model.State, l *graph.Lane) {
	if l == nil {
		return
	}
	if l.Title != "" {
		pw.Title = l.Title
	}
	if l.Ticket != "" {
		pw.Ticket = l.Ticket
	}
	role := l.Agent
	if l.CurrentStage != "" && l.CurrentStage != "done" {
		role = l.CurrentStage
	}
	if role != "" {
		pw.Agent = role
		pw.Face = sidebar.FaceFor(st, role, cmp.Or(l.Face, pw.Face))
	} else if l.Face != nil && pw.Face == nil {
		pw.Face = sidebar.FaceFor(st, "", l.Face)
	}
	pw.Provider = cmp.Or(l.Driver.Provider, pw.Provider)
	pw.Model = cmp.Or(l.Driver.Model, pw.Model)
	pw.Effort = cmp.Or(l.Driver.Effort, pw.Effort)
	pw.Driver = cmp.Or(l.Driver.Preset, pw.Driver)
	if l.Stage != graph.StageQueued {
		pw.Stage = l.Stage
	}
	if l.Timebox > 0 {
		pw.Timebox = l.Timebox
	}
	if l.Elapsed > 0 {
		pw.Elapsed = l.Elapsed
	}
	if !l.StateSince.IsZero() {
		pw.StateSince = l.StateSince
	}
	pw.Idle = l.Idle
	pw.ReportLine = l.ReportLine
	pw.Silent = l.Silent
	if len(l.FailedChecks) > 0 {
		pw.FailedChecks = slices.Clone(l.FailedChecks)
	}
	pw.Additions, pw.Deletions = l.Additions, l.Deletions
}

func queuedCrewWorker(st *model.State, l *graph.Lane) panel.Worker {
	var waits string
	if len(l.WaitsFor) > 0 {
		waits = cmp.Or(l.WaitsFor[0].Ticket, l.WaitsFor[0].Task)
	}
	return panel.Worker{
		Worker: model.Worker{
			ID:    l.ID,
			Name:  cmp.Or(l.Title, l.Ticket, l.Task),
			Group: model.WorkDone,
		},
		Title:      l.Title,
		Ticket:     l.Ticket,
		Agent:      l.Agent,
		Face:       sidebar.FaceFor(st, l.Agent, l.Face),
		Provider:   l.Driver.Provider,
		Model:      l.Driver.Model,
		Effort:     l.Driver.Effort,
		Driver:     l.Driver.Preset,
		Stage:      graph.StageQueued,
		QueuedTask: true,
		WaitsFor:   waits,
	}
}

func (u *ui) crewWorker(st *model.State, w *model.Workspace, row model.Worker, wantPeek bool) panel.Worker {
	var acts []model.Activity
	for _, a := range st.Activities {
		if a.WorkspaceID == w.ID {
			acts = append(acts, st.AwaitPR(a))
		}
	}
	act := model.Aggregate(st.TabShared(acts))
	var wf *model.Form
	for i := range st.Forms {
		if st.Forms[i].Waits && st.Forms[i].WorkspaceID == w.ID {
			wf = &st.Forms[i]
			break
		}
	}
	var paneID, chatID string
	if w.Chat != "" {
		chatID = w.Chat
	} else {
		switch {
		case act != nil && act.PaneID != "":
			paneID = act.PaneID
		case wf != nil && wf.PaneID != "":
			paneID = wf.PaneID
		default:
			if p := agentPane(st, w); p != nil {
				paneID = p.ID
			} else {
				for _, p := range st.Panes {
					if p.WorkspaceID == w.ID && w.Council.Seat(p.ID) == nil {
						paneID = p.ID
						break
					}
				}
			}
		}
	}
	var pr *model.PR
	if p, ok := st.PRs[w.ID]; ok {
		pc := p
		pr = &pc
	}
	queued := 0
	if w.Chat != "" {
		queued += st.ChatQueues[w.Chat].N
	}
	for _, p := range st.Panes {
		if p.WorkspaceID == w.ID {
			queued += st.Queued[p.ID] + st.ChatQueues[p.ID].N
		}
	}
	var formID, formTitle string
	var formBtns []panel.FormButton
	if wf != nil {
		formID, formTitle = wf.ID, wf.Title
		if pf, err := form.Parse([]byte(wf.Spec)); err == nil && !formHasFields(pf) {
			for _, b := range pf.Buttons() {
				formBtns = append(formBtns, panel.FormButton{ID: b.ID, Label: b.Text, Cancel: b.Cancel})
			}
		}
	}
	laneState := st.WorkerLaneState(*w)
	var screen []panel.ScreenLine
	if wantPeek {
		screen = u.workerPeek(st, paneID, chatID, act, 6)
	}
	started := w.Lane.Start
	if started.IsZero() {
		started = w.UpdatedAt
	}
	var prov model.Provider
	mdl, eff := w.Lane.Model, w.Lane.Effort
	if paneID != "" {
		if p := findPane(st, paneID); p != nil {
			prov = p.Provider
			if mdl == "" {
				mdl = p.Model
			}
			if eff == "" {
				eff = p.Effort
			}
		}
	}
	if prov == "" && chatID != "" {
		if c := findChat(st, chatID); c != nil {
			prov = c.Provider
		}
	}
	if prov == "" && act != nil {
		prov = act.Provider
	}
	repo := ""
	if root := cmp.Or(w.RepoRoot, w.Path); root != "" {
		repo = filepath.Base(root)
	}
	stats := st.Stats[w.ID]
	var failedChecks []string
	if pr != nil && pr.CI() == model.CheckFail {
		failedChecks = pr.Failed()
	}
	return panel.Worker{
		Worker:       row,
		Title:        cmp.Or(w.FleetMeta.Title, row.Name),
		Ticket:       st.Ticket(*w),
		Repo:         repo,
		Agent:        w.Lane.Agent,
		Face:         sidebar.FaceFor(st, w.Lane.Agent, w.Lane.Face),
		Provider:     prov,
		Model:        mdl,
		Effort:       eff,
		Driver:       w.Lane.Driver,
		Timebox:      w.Lane.Timebox,
		Additions:    stats.Additions,
		Deletions:    stats.Deletions,
		FailedChecks: failedChecks,
		PaneID:       paneID,
		ChatID:       chatID,
		State:        laneState,
		Activity:     act,
		PR:           pr,
		Queued:       queued,
		History:      st.WorkerHistory[w.ID],
		Screen:       screen,
		StartedAt:    started,
		FormID:       formID,
		FormTitle:    formTitle,
		FormButtons:  formBtns,
	}
}

func formHasFields(f *form.Form) bool {
	return slices.ContainsFunc(f.Items, func(it form.Item) bool {
		return it.Kind == form.Input || it.Kind == form.Choice
	})
}

func (u *ui) crewAction(st *model.State, act panel.CrewAction) {
	switch act.Kind {
	case panel.CrewOpen:
		if findWorkspace(st, act.WorkspaceID) == nil {
			return
		}
		u.nav.peek = ""
		u.nav.selectWorkspace(st, act.WorkspaceID, act.PaneID)
	case panel.CrewKill:
		u.sendOrAsk(st, proto.KillSession{WorkspaceID: act.WorkspaceID})
	case panel.CrewFormAnswer:
		if act.FormID == "" {
			return
		}
		u.panel.view.SetSendFeedback(act.WorkspaceID, "", false)
		msg := proto.FormAnswer{ID: act.FormID, Cancel: act.FormCancel}
		if !act.FormCancel {
			b, _ := json.Marshal(map[string]string{"button": act.FormButtonID})
			msg.Answers = string(b)
		}
		if !u.send(msg) {
			u.panel.view.SetSendFeedback(act.WorkspaceID, "not connected to daemon", true)
			return
		}
		u.trackPaneSend(act.PaneID, act.WorkspaceID)
	case panel.CrewAnswer:
		u.panel.view.SetSendFeedback(act.WorkspaceID, "", false)
		switch {
		case act.Approval:
			// Never fall through to typed text for a permission prompt.
			if !u.canAnswer() || act.ChatID != "" || act.PaneID == "" {
				return
			}
			i := slices.IndexFunc(st.Activities, func(a model.Activity) bool { return a.PaneID == act.PaneID })
			if i < 0 || !remote.Answerable(st.Activities[i]) {
				u.panel.view.SetSendFeedback(act.WorkspaceID, "the approval is no longer available", true)
				return
			}
			if !u.send(proto.Answer{Pane: act.PaneID, At: act.At, Allow: act.Allow}) {
				u.panel.view.SetSendFeedback(act.WorkspaceID, "not connected to daemon", true)
				return
			}
			u.trackPaneSend(act.PaneID, act.WorkspaceID)
		case act.Menu:
			// Never fall through to typed text for a TUI menu option.
			if u.link().Level < proto.Since(proto.Press{}) || act.PaneID == "" {
				return
			}
			if !u.send(proto.Press{Pane: act.PaneID, At: act.At, Label: act.Text}) {
				u.panel.view.SetSendFeedback(act.WorkspaceID, "not connected to daemon", true)
				return
			}
			u.trackPaneSend(act.PaneID, act.WorkspaceID)
		default:
			u.sendCrewText(st, act.WorkspaceID, act.PaneID, act.ChatID, act.Text)
		}
	case panel.CrewSend:
		u.sendCrewText(st, act.WorkspaceID, act.PaneID, act.ChatID, act.Text)
	case panel.CrewAskStatus:
		w := &panel.Worker{Worker: model.Worker{ID: act.WorkspaceID}, PaneID: act.PaneID, ChatID: act.ChatID}
		u.fleetAct(st, fleet.Act{Kind: fleet.ActAskStatus, Pane: act.PaneID}, w, fleet.Inspect{})
		if u.fleet.noteFor == act.WorkspaceID && u.fleet.note != "" {
			u.panel.view.SetSendFeedback(act.WorkspaceID, u.fleet.note, u.fleet.noteErr)
		}
	}
}

func (u *ui) trackPaneSend(paneID, wsID string) {
	if paneID == "" {
		return
	}
	if _, ok := u.b.(SendReporter); ok && u.link().Level >= proto.SendResultLevel {
		if u.panel.pendingSends == nil {
			u.panel.pendingSends = map[string]string{}
		}
		u.panel.pendingSends[paneID] = wsID
		u.panel.view.SetSendFeedback(wsID, "sending…", false)
	}
}

func (u *ui) sendCrewText(st *model.State, wsID, paneID, chatID, text string) {
	if chatID == "" {
		if w := findWorkspace(st, wsID); w != nil {
			chatID = w.Chat
		}
	}
	if chatID != "" {
		if !u.send(proto.ChatSend{Chat: chatID, Text: text}) {
			u.panel.view.SetSendFeedback(wsID, "not connected to daemon", true)
			return
		}
		if _, ok := u.b.(ChatResulter); ok {
			if u.panel.pendingChats == nil {
				u.panel.pendingChats = map[string]string{}
			}
			u.panel.pendingChats[chatID] = wsID
			u.panel.view.SetSendFeedback(wsID, "sending…", false)
		}
		return
	}
	if paneID == "" {
		return
	}
	if !u.send(proto.Send{Pane: paneID, Text: text}) {
		u.panel.view.SetSendFeedback(wsID, "not connected to daemon", true)
		return
	}
	if _, ok := u.b.(SendReporter); ok && u.link().Level >= proto.SendResultLevel {
		u.trackPaneSend(paneID, wsID)
		return
	}
	if agentReady(st, paneID) {
		u.panel.view.SetSendFeedback(wsID, "delivered", false)
	} else {
		u.panel.view.SetSendFeedback(wsID, "queued", false)
	}
}

func (u *ui) pollCrewSendResults() {
	if sr, ok := u.b.(SendReporter); ok && len(u.panel.pendingSends) > 0 {
		for pane, wsID := range u.panel.pendingSends {
			res, got := sr.TakeSendResult(pane)
			if !got {
				continue
			}
			delete(u.panel.pendingSends, pane)
			note, isErr := formatSendResult(res)
			u.panel.view.SetSendFeedback(wsID, note, isErr)
		}
	}
	if cr, ok := u.b.(ChatResulter); ok && len(u.panel.pendingChats) > 0 {
		for chatID, wsID := range u.panel.pendingChats {
			results := cr.ChatResults(chatID)
			for _, r := range results {
				if _, ok := r.Req.(proto.ChatSend); !ok {
					continue
				}
				delete(u.panel.pendingChats, chatID)
				switch {
				case r.Message != "":
					u.panel.view.SetSendFeedback(wsID, r.Message, true)
				case r.Note != "":
					u.panel.view.SetSendFeedback(wsID, r.Note, false)
				default:
					u.panel.view.SetSendFeedback(wsID, "delivered", false)
				}
			}
		}
	}
}

func formatSendResult(r proto.SendResult) (string, bool) {
	switch {
	case r.Err != "":
		return r.Err, true
	case r.Delivered:
		return "delivered", false
	case r.Queued && r.Reason != "":
		return "queued: " + r.Reason, false
	case r.Queued:
		return "queued", false
	case r.Reason != "":
		return r.Reason, false
	default:
		return "delivered", false
	}
}

// workerPeek returns up to n lines describing what an expanded worker is
// producing. Agent panes read their pane chat first (last assistant text plus
// any running tool call) and fall back to agent.LiveScreen before the chat has
// assistant text; only plain shell panes keep raw non-blank screen lines.
func (u *ui) workerPeek(st *model.State, paneID, chatID string, act *model.Activity, n int) []panel.ScreenLine {
	if n <= 0 {
		return nil
	}
	ch, hasChatter := u.b.(Chatter)
	if chatID != "" {
		if hasChatter {
			if snap, ok := ch.Chat(chatID); ok {
				return chatPeekLines(snap, n)
			}
		}
		return nil
	}
	if paneID == "" {
		return nil
	}
	pane := findPane(st, paneID)
	var prov model.Provider
	if pane != nil {
		prov = pane.Provider
	}
	if prov == "" && act != nil {
		prov = act.Provider
	}
	if prov == "" || prov == model.ProviderTerminal {
		if g, _, ok := u.b.Frame(paneID); ok {
			return lastScreenLines(g, n)
		}
		return nil
	}

	var textLines []panel.ScreenLine
	var toolLine, thoughtLine, statusLine string
	if hasChatter && pane != nil && model.PaneChat(*pane) {
		if snap, ok := ch.Chat(paneID); ok {
			textLines, toolLine, thoughtLine, statusLine = crew.ExtractChatPeek(snap)
			if len(textLines) > 0 {
				return crew.FinishPeek(textLines, toolLine, n)
			}
		}
	}
	if g, _, ok := u.b.Frame(paneID); ok {
		return crew.LiveScreenPeek(prov, g, toolLine, thoughtLine, statusLine, n)
	}
	if len(textLines) == 0 && thoughtLine != "" {
		for _, ln := range crew.SplitNonBlankLines(thoughtLine) {
			textLines = append(textLines, panel.ScreenLine{Text: ln, Tone: panel.ToneMuted})
		}
	}
	if toolLine == "" {
		toolLine = statusLine
	}
	return crew.FinishPeek(textLines, toolLine, n)
}

func chatPeekLines(snap session.Snapshot, n int) []panel.ScreenLine {
	return crew.ChatPeekLines(snap, n)
}

func lastScreenLines(g vt.Grid, n int) []panel.ScreenLine {
	return crew.LastScreenLines(g, n)
}
