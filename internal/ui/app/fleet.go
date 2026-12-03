package app

import (
	"slices"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
)

// fleetUI is the fleet view over the panes, opened over tab ws.
type fleetUI struct {
	on   bool
	ws   string
	view fleet.View
	// back is what had the keyboard when it opened, for its close: a pane
	// takes it back by itself, Crew and the sidebar are given it.
	back string // "", "crew" or "sidebar"

	msgID   uint64
	askedAt time.Time
	msgs    []model.FleetMessage // today's, newest first
	note    string               // what happened to the last answer or respawn
	noteErr bool
	noteFor string // the lane the note is about
}

// FleetReader is a backend that hands over FleetMessagesResult replies.
type FleetReader interface {
	FleetMessageResults() []proto.FleetMessagesResult
}

// fleetPoll is how often an open fleet view asks for today's messages.
const fleetPoll = 10 * time.Second

// toggleFleet opens the fleet view in place of the panes and the agent
// panel, or closes it.
func (u *ui) toggleFleet() {
	if u.fleet.on {
		u.closeFleet()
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
	u.settings.Hide()
	u.review.hide()
	u.reader.Close()
	u.boardOn, u.mon.on = false, false
	u.fleet.on, u.fleet.ws = true, u.nav.workspace
	u.fleet.view.Focus()
	u.fleet.askedAt = time.Time{} // ask for messages now
}

// closeFleet closes the fleet view and gives the keyboard back to what
// had it when it opened.
func (u *ui) closeFleet() {
	if !u.fleet.on {
		return
	}
	u.fleet.on = false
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

// layoutFleet draws the fleet view, or the panes again once another tab
// is shown (from the keyboard or the sidebar, say).
func (u *ui) layoutFleet(gtx gl.Context, st *model.State) {
	if u.nav.workspace != u.fleet.ws {
		u.fleet.on, u.fleet.back = false, ""
		u.layoutPanes(gtx, st)
		return
	}
	u.fleetMessages(gtx, st)
	f, workers := u.fleetFrame(st, gtx.Now)
	res := u.fleet.view.Layout(gtx, u.th, f)
	if res.Close {
		u.closeFleet()
	}
	if res.Act.Kind != fleet.ActNone {
		u.fleetAct(st, res.Act, workers[res.Act.Lane], f.Inspect)
		gtx.Execute(op.InvalidateCmd{})
	}
}

// fleetAct does what the inspector or a key asked of worker w.
func (u *ui) fleetAct(st *model.State, a fleet.Act, w *panel.Worker, in fleet.Inspect) {
	if w == nil {
		return
	}
	switch a.Kind {
	case fleet.ActShow:
		u.closeFleet()
		u.crewAction(st, panel.CrewAction{Kind: panel.CrewOpen, WorkspaceID: w.ID, PaneID: w.PaneID, ChatID: w.ChatID})
	case fleet.ActPeek:
		u.openPeek(st, w.ID, w.PaneID)
	case fleet.ActAnswer:
		if a.Option < 0 || a.Option >= len(in.Options) {
			return
		}
		u.crewAction(st, crewAnswer(w, in.Options[a.Option]))
		u.fleetNote(w.ID, "Sent "+in.Options[a.Option].Label, false)
	case fleet.ActRespawn:
		if u.link().Level < proto.Since(proto.RespawnAs{}) {
			u.fleetNote(w.ID, "The daemon runs an older pitwall; update it to respawn from here", true)
			return
		}
		if !u.send(proto.RespawnAs{Workspace: w.ID, Preset: a.Preset}) {
			u.fleetNote(w.ID, "Not connected to the daemon", true)
			return
		}
		u.fleetNote(w.ID, "Respawning as "+a.Preset+"…", false)
	}
}

// crewAnswer is the Crew action an answer button of w's sends, as Crew's
// own buttons build it.
func crewAnswer(w *panel.Worker, o crew.Option) panel.CrewAction {
	if o.FormID != "" {
		return panel.CrewAction{Kind: panel.CrewFormAnswer, WorkspaceID: w.ID, PaneID: w.PaneID, ChatID: w.ChatID,
			FormID: o.FormID, FormButtonID: o.FormButtonID, FormCancel: o.FormCancel}
	}
	var at int64
	if w.Activity != nil {
		at = w.Activity.UpdatedAt.UnixNano()
	}
	return panel.CrewAction{Kind: panel.CrewAnswer, WorkspaceID: w.ID, PaneID: w.PaneID, ChatID: w.ChatID,
		Text: o.SendText, At: at, Menu: o.Menu, Approval: o.Approval, Allow: o.Allow}
}

func (u *ui) fleetNote(lane, note string, isErr bool) {
	u.fleet.note, u.fleet.noteErr, u.fleet.noteFor = note, isErr, lane
}

// fleetMessages asks for today's messages when the view opens and every
// fleetPoll while it stays open, and takes the replies.
func (u *ui) fleetMessages(gtx gl.Context, st *model.State) {
	if r, ok := u.b.(FleetReader); ok {
		for _, res := range r.FleetMessageResults() {
			if res.ID == u.fleet.msgID {
				u.fleet.msgs = res.Messages
			}
		}
	}
	if u.link().Level < proto.Since(proto.FleetMessages{}) {
		return
	}
	if gtx.Now.Sub(u.fleet.askedAt) >= fleetPoll {
		u.fleet.msgID++
		y, m, d := gtx.Now.Local().Date()
		if u.send(proto.FleetMessages{ID: u.fleet.msgID, Since: time.Date(y, m, d, 0, 0, 0, 0, time.Local), Limit: 2000}) {
			u.fleet.askedAt = gtx.Now
		}
	}
	gtx.Execute(op.InvalidateCmd{At: u.fleet.askedAt.Add(fleetPoll)})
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

// fleetFrame is what the fleet view draws of st at now, and the Crew row
// of each worker on it, by lane id.
func (u *ui) fleetFrame(st *model.State, now time.Time) (fleet.Frame, map[string]*panel.Worker) {
	fs := fleetState(st, u.nav.session)
	g := graph.Build(graph.Input{State: fs, Now: now})
	f := fleet.Frame{Graph: g, Now: now, Covered: u.nav.peek != "",
		Paths: map[string]string{}, Crew: map[string][]crew.Item{}, Agents: map[string]model.Provider{}}
	workers := map[string]*panel.Worker{}
	lanes := map[string]*graph.Lane{}
	for _, l := range g.Lanes() {
		lanes[l.ID] = l
	}
	// A worker's Crew row comes from its parent's crew, as Crew draws it.
	parents := map[string]bool{}
	for _, l := range lanes {
		if w := findWorkspace(&fs, l.Workspace); w != nil && w.Parent != "" {
			parents[w.Parent] = true
		}
	}
	for p := range parents {
		pw := findWorkspace(&fs, p)
		if pw == nil {
			continue
		}
		for _, w := range u.crewWorkers(&fs, *pw) {
			if _, ok := lanes[w.ID]; ok {
				workers[w.ID] = &w
			}
		}
	}
	for id := range lanes {
		w := findWorkspace(&fs, id)
		if w == nil {
			continue
		}
		f.Paths[id] = fs.LivePath(*w)
		if own := u.crewWorkers(&fs, *w); len(own) > 0 {
			f.Crew[id] = crew.BuildItems(own, nil, now)
			for _, c := range own {
				if p := agentPane(&fs, findWorkspace(&fs, c.ID)); p != nil {
					f.Agents[c.ID] = p.Provider
				}
			}
		}
	}
	f.Messages, f.Last = fleetPosts(u.fleet.msgs, g, fs)
	if l := lanes[u.fleet.view.Selected]; l != nil && !l.Queued {
		f.Inspect = u.inspect(workers[l.ID], l, g, fs)
	}
	return f, workers
}

// inspect is the inspector's question, messages and presets for lane l,
// worker w.
func (u *ui) inspect(w *panel.Worker, l *graph.Lane, g graph.Graph, fs model.State) fleet.Inspect {
	var in fleet.Inspect
	if w != nil && w.State == model.LaneNeedsYou {
		in.Question = crew.QuestionText(w)
		in.Options = crew.QuestionOptions(w, u.canAnswer(), u.link().Level >= proto.Since(proto.Press{}), remote.Answerable)
	}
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
	if u.link().Level >= proto.Since(proto.RespawnAs{}) {
		for _, p := range u.cfg.Presets {
			in.Presets = append(in.Presets, p.Name)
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
