package app

import (
	"context"
	"encoding/json"
	"image"
	"slices"
	"strings"
	"sync"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/form"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// SendReporter is optionally implemented by a Backend: TakeSendResult returns
// the daemon's latest proto.SendResult for pane, once.
type SendReporter interface {
	TakeSendResult(pane string) (proto.SendResult, bool)
}

const (
	// minPaneArea is the width the panes keep before the side panel
	// shrinks, then hides.
	minPaneArea unit.Dp = 360
	// filesEvery is how often the open panel asks git for the changed files.
	filesEvery = 3 * time.Second
	filesWait  = 10 * time.Second
)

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
// from flow.Watch and the changed files from gitstat.Files, both filled in
// from their own goroutines. The UI goroutine never waits on either.
type sidePanel struct {
	view panel.Panel

	mu        sync.Mutex
	watching  string // pane id, provider and transcript Watch follows, "" for none
	stopWatch context.CancelFunc
	watchGen  int
	feed      *flow.Feed

	filesDir  string // the directory listed, "" for none
	stopFiles context.CancelFunc
	filesGen  int
	base      string
	files     []gitstat.FileStat
	git       bool
	listed    bool // git has answered once for filesDir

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

// follow points the panel at pane, whose live directory is dir: a pane,
// provider or transcript change cancels the old Watch and starts a new one, a
// directory change restarts the file listing. A nil pane and "" stop
// both. invalidate is called after new data lands.
func (s *sidePanel) follow(p *model.Pane, dir string, invalidate func()) {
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
	if dir != s.filesDir {
		if s.stopFiles != nil {
			s.stopFiles()
			s.stopFiles = nil
		}
		s.filesGen++
		s.filesDir, s.base, s.files, s.git, s.listed = dir, "", nil, false, false
		if dir != "" {
			ctx, cancel := context.WithCancel(context.Background())
			s.stopFiles = cancel
			// why: read the swappable listFiles once here, so a test that swaps it
			// never races this goroutine.
			go s.listFiles(ctx, listFiles, s.filesGen, dir, invalidate)
		}
	}
}

// listFiles lists dir's changed files every filesEvery until ctx is done,
// and invalidates when the list changed.
func (s *sidePanel) listFiles(ctx context.Context, list func(context.Context, string) (string, []gitstat.FileStat, error), gen int, dir string, invalidate func()) {
	t := time.NewTicker(filesEvery)
	defer t.Stop()
	for {
		c, cancel := context.WithTimeout(ctx, filesWait)
		base, files, err := list(c, dir)
		cancel()
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		changed := s.filesGen == gen && (!s.listed || s.base != base || s.git != (err == nil) || !slices.Equal(s.files, files))
		if changed {
			s.base, s.files, s.git, s.listed = base, files, err == nil, true
		}
		s.mu.Unlock()
		if changed {
			invalidate()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *sidePanel) stop() { s.follow(nil, "", nil) }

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
	if v == panel.ViewChanges && !hasCrew {
		// Changes is the sole fallback when Crew is absent: keep an explicit
		// Changes choice made while Crew existed, otherwise leave the tab
		// unpinned so Crew becomes the default again when it returns.
		if u.panel.tabView[wsID] != panel.ViewChanges {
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
		u.panel.view.Blur()
		return
	}
	in := panel.Input{
		Pane:      findPane(st, u.nav.focused()),
		Now:       gtx.Now,
		ShowCost:  u.cfg.ShowCost,
		CanAnswer: u.canAnswer(),
		CanPress:  u.link().Level >= proto.Since(proto.Press{}),
	}
	dir, chat := "", ""
	if ws := findWorkspace(st, u.nav.workspace); ws != nil {
		if u.panel.lastWS != "" && u.panel.lastWS != ws.ID {
			u.saveTabView(u.panel.lastWS, u.panel.lastHadCrew)
			u.panel.view.SetView(u.panel.tabView[ws.ID])
			u.panel.lastHadCrew = false
		}
		u.panel.lastWS = ws.ID
		in.Branch = st.Stats[ws.ID]
		in.Ports, in.Listening = ws.Ports, st.Listening[ws.ID]
		if u.hostOf(ws.ID) == "" {
			in.DevURL = ws.DevURL(st.DevProxyPort)
		} else {
			in.DevURL = ws.DevURL(u.remoteDevProxyPort())
		}
		dir = ws.Path
		if c := findChat(st, ws.Chat); c != nil {
			// A chat has no pane; the panel follows it as one that runs its agent.
			in.Pane, chat = &model.Pane{ID: c.ID, WorkspaceID: ws.ID, Provider: c.Provider, Prompt: c.Title, Cwd: ws.Path}, c.ID
		}
		in.Workers = u.crewWorkers(st, *ws)
	}
	if in.Pane != nil {
		for i := range st.Activities {
			if st.Activities[i].PaneID == in.Pane.ID {
				in.Activity = &st.Activities[i]
			}
		}
		if in.Pane.Cwd != "" {
			dir = in.Pane.Cwd
		}
	}
	invalidate := u.invalidate
	if invalidate == nil {
		invalidate = func() {}
	}
	if curHost() != "" { // the transcript and the folder are on the host
		u.panel.follow(nil, "", invalidate)
	} else {
		u.panel.follow(in.Pane, dir, invalidate)
	}
	u.panel.mu.Lock()
	in.Feed, in.Base, in.Files, in.Git = u.panel.feed, u.panel.base, u.panel.files, u.panel.git
	in.WaitGit = u.panel.filesDir != "" && !u.panel.listed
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

	u.pollCrewSendResults()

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
	if url := u.panel.view.OpenURL(); url != "" {
		openLink(url)
	}
	off.Pop()
	for _, act := range u.panel.view.Actions() {
		u.crewAction(st, act)
	}
	if f, ok := u.panel.view.Diff(); ok && dir != "" && in.Base != "" {
		if curHost() == "" {
			u.openReview(st, u.nav.workspace, f.Path)
		} else {
			u.nav.expectPane(st)
			u.send(proto.OpenPane{WorkspaceID: u.nav.workspace, Dir: layout.Horizontal, Cmd: diffCmd(dir, in.Base, &f)})
		}
	}
}

func (u *ui) crewWorkers(st *model.State, ws model.Workspace) []panel.Worker {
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
	if len(rows) == 0 {
		return nil
	}
	wantPeek := map[string]bool{}
	for _, id := range u.panel.view.OpenWorkers() {
		wantPeek[id] = true
	}
	out := make([]panel.Worker, 0, len(rows))
	for _, row := range rows {
		w := st.Workspace(row.ID)
		if w == nil {
			continue
		}
		var acts []model.Activity
		for _, a := range st.Activities {
			if a.WorkspaceID == w.ID {
				acts = append(acts, st.AwaitPR(a))
			}
		}
		act := model.Aggregate(acts)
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
						if p.WorkspaceID == w.ID {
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
		if wantPeek[w.ID] {
			screen = u.workerPeek(st, paneID, chatID, act, 6)
		}
		started := w.Lane.Start
		if started.IsZero() {
			started = w.UpdatedAt
		}
		out = append(out, panel.Worker{
			Worker:      row,
			PaneID:      paneID,
			ChatID:      chatID,
			State:       laneState,
			Activity:    act,
			PR:          pr,
			Queued:      queued,
			History:     st.WorkerHistory[w.ID],
			Screen:      screen,
			StartedAt:   started,
			FormID:      formID,
			FormTitle:   formTitle,
			FormButtons: formBtns,
		})
	}
	return out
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
		switch {
		case act.Approval:
			// Never fall through to typed text for a permission prompt.
			if !u.canAnswer() || act.ChatID != "" || act.PaneID == "" {
				return
			}
			i := slices.IndexFunc(st.Activities, func(a model.Activity) bool { return a.PaneID == act.PaneID })
			if i < 0 || !remote.Answerable(st.Activities[i]) {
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
			textLines, toolLine, thoughtLine, statusLine = extractChatPeek(snap)
			if len(textLines) > 0 {
				return finishPeek(textLines, toolLine, n)
			}
		}
	}
	if g, _, ok := u.b.Frame(paneID); ok {
		lv := agent.LiveScreen(prov, g)
		for _, r := range lv.Rows {
			r = strings.TrimRight(r, " \t\u00a0")
			if strings.TrimSpace(r) != "" {
				textLines = append(textLines, panel.ScreenLine{Text: r, Tone: panel.TonePlain})
			}
		}
		if len(textLines) == 0 && lv.Thinking != "" {
			thoughtLine = lv.Thinking
		}
		if toolLine == "" {
			if lv.Command != "" {
				toolLine = "Running " + lv.Command
			} else if verb, detail := agent.SplitStatus(lv.Status); verb != "" {
				statusLine = strings.TrimSpace(verb + " " + detail)
			}
		}
	}
	if len(textLines) == 0 && thoughtLine != "" {
		for _, ln := range splitNonBlankLines(thoughtLine) {
			textLines = append(textLines, panel.ScreenLine{Text: ln, Tone: panel.ToneMuted})
		}
	}
	if toolLine == "" {
		toolLine = statusLine
	}
	return finishPeek(textLines, toolLine, n)
}

func chatPeekLines(snap session.Snapshot, n int) []panel.ScreenLine {
	textLines, toolLine, thoughtLine, statusLine := extractChatPeek(snap)
	if len(textLines) == 0 && thoughtLine != "" {
		for _, ln := range splitNonBlankLines(thoughtLine) {
			textLines = append(textLines, panel.ScreenLine{Text: ln, Tone: panel.ToneMuted})
		}
	}
	if toolLine == "" {
		toolLine = statusLine
	}
	return finishPeek(textLines, toolLine, n)
}

func extractChatPeek(snap session.Snapshot) (textLines []panel.ScreenLine, toolLine, thoughtLine, statusLine string) {
	turnRunning := len(snap.Turns) == 0 || snap.Turns[len(snap.Turns)-1].State == session.TurnRunning
	var lastTurnID string
	if len(snap.Turns) > 0 {
		lastTurnID = snap.Turns[len(snap.Turns)-1].ID
	}
	for _, items := range [][]session.Item{snap.Content, snap.Live} {
		for i := range items {
			if items[i].Kind == session.KindUserPrompt && items[i].TurnID != nil && *items[i].TurnID != "" {
				lastTurnID = *items[i].TurnID
			}
		}
	}
	inLastTurn := func(it *session.Item) bool {
		if lastTurnID == "" {
			return true
		}
		return it.TurnID != nil && *it.TurnID == lastTurnID
	}
	var lastText string
	var runningTool *session.ToolCall
	visit := func(items []session.Item) {
		for i := range items {
			it := &items[i]
			switch it.Kind {
			case session.KindUserPrompt:
				lastText = ""
				runningTool = nil
				thoughtLine = ""
			case session.KindAssistantText:
				if inLastTurn(it) && strings.TrimSpace(it.Text) != "" {
					lastText = it.Text
				}
			case session.KindReasoningText, session.KindReasoningSummaryText:
				if inLastTurn(it) && strings.TrimSpace(it.Text) != "" {
					thoughtLine = it.Text
				}
			case session.KindToolCall:
				if turnRunning && inLastTurn(it) && it.Tool != nil && it.Tool.Status == "running" {
					runningTool = it.Tool
				}
			case session.KindSystem:
				if it.ID == session.LiveStatus && strings.TrimSpace(it.Text) != "" {
					statusLine = strings.TrimSpace(it.Text)
				}
			}
		}
	}
	visit(snap.Content)
	visit(snap.Live)
	for _, ln := range splitNonBlankLines(lastText) {
		textLines = append(textLines, panel.ScreenLine{Text: ln, Tone: panel.TonePlain})
	}
	if runningTool != nil {
		toolLine = runningToolLine(runningTool)
	}
	return textLines, toolLine, thoughtLine, statusLine
}

func finishPeek(textLines []panel.ScreenLine, toolLine string, n int) []panel.ScreenLine {
	if n <= 0 {
		return nil
	}
	limit := n
	if toolLine != "" {
		limit = max(0, n-1)
	}
	if len(textLines) > limit {
		textLines = textLines[len(textLines)-limit:]
	}
	if toolLine != "" {
		textLines = append(textLines, panel.ScreenLine{Text: toolLine, Tone: panel.ToneBlue})
	}
	if len(textLines) == 0 {
		return nil
	}
	return textLines
}

func splitNonBlankLines(s string) []string {
	if s == "" {
		return nil
	}
	raw := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	for _, ln := range raw {
		ln = strings.TrimRight(ln, " \t\u00a0")
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	return out
}

func runningToolLine(c *session.ToolCall) string {
	arg := flow.ToolArg(*c)
	switch c.ToolName {
	case "Bash", "bash", "exec_command", "shell_command", "shell", "run_shell_command", "run_command", "BashOutput":
		if arg != "" {
			return "Running " + arg
		}
		return "Running command"
	case "Read", "read", "read_file", "NotebookRead":
		if arg != "" {
			return "Reading " + arg
		}
		return "Reading file"
	case "Edit", "MultiEdit", "Write", "NotebookEdit", "edit", "write", "write_file", "replace", "apply_patch", "edit_file":
		if arg != "" {
			return "Editing " + arg
		}
		return "Editing file"
	case "Grep", "Glob", "grep", "find", "glob", "search_file_content", "grep_search":
		if arg != "" {
			return "Searching " + arg
		}
		return "Searching"
	default:
		if arg != "" {
			return "Running " + c.ToolName + " " + arg
		}
		if c.ToolName != "" {
			return "Running " + c.ToolName
		}
		return ""
	}
}

// lastScreenLines extracts the last n non-blank lines from a plain shell pane's
// grid g along with a coarse color tone derived from each line's first colored
// cell.
func lastScreenLines(g vt.Grid, n int) []panel.ScreenLine {
	if g.Rows <= 0 || g.Cols <= 0 || len(g.Cells) < g.Rows*g.Cols || n <= 0 {
		return nil
	}
	all := make([]panel.ScreenLine, 0, g.Rows)
	for y := range g.Rows {
		var b strings.Builder
		tone := panel.TonePlain
		for x := range g.Cols {
			c := g.At(x, y)
			if c.Width == 0 {
				continue
			}
			ch := c.Content
			if ch == "" {
				ch = " "
			}
			b.WriteString(ch)
			if tone == panel.TonePlain && strings.TrimSpace(ch) != "" {
				tone = cellTone(c)
			}
		}
		text := strings.TrimRight(b.String(), " \u00a0")
		if strings.TrimSpace(text) == "" {
			continue
		}
		all = append(all, panel.ScreenLine{Text: text, Tone: tone})
	}
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return all
}

func cellTone(c vt.Cell) panel.ScreenTone {
	if c.Attrs&vt.Faint != 0 {
		return panel.ToneMuted
	}
	if c.FG&vt.PaletteFlag != 0 {
		switch c.FG & 0xff {
		case 1, 9:
			return panel.ToneRed
		case 2, 10:
			return panel.ToneGreen
		case 3, 11:
			return panel.ToneYellow
		case 4, 6, 12, 14:
			return panel.ToneBlue
		case 8:
			return panel.ToneMuted
		}
	}
	return panel.TonePlain
}
