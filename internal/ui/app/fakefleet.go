package app

import (
	"cmp"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// OpenFleet opens the fleet view on the window's first frame, with this
// lane selected; the demo sets it.
var OpenFleet string

// FakeFleet is a fake backend whose shown tab orchestrates a fleet of
// twelve workers in one repo: a group pull request three workers land in,
// a stacked pair on a failing pull request whose worker was respawned on a
// stronger model, a worker with a question, one with its own crew, pull
// requests in CI and merged, and two queued tickets. Ticket ids, pull
// request numbers and times are made up.
type FakeFleet struct {
	*FakeBackend
	msgs []model.FleetMessage
	res  []proto.FleetMessagesResult
}

// NewFakeFleet returns the fleet view's demo state.
func NewFakeFleet() *FakeFleet {
	f := &FakeFleet{FakeBackend: NewFakeBackend()}
	now := time.Now()
	m := time.Minute
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	root := fakeHome + "/src/pitwall"
	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "fleet", UsedAt: now}},
		Projects: []model.Project{{ID: "pw", SessionID: "s1", Name: "pitwall", Root: root, Kind: model.ProjectGit, Color: "blue"}},
		Stats:    map[string]model.BranchStats{},
		PRs:      map[string]model.PR{},
		Fleet:    map[string]model.FleetPlan{},
	}
	tab := func(id, parent, title, branch string, p model.Provider, l model.Lane) {
		pane := "p" + id
		w := model.Workspace{ID: id, SessionID: "s1", ProjectID: "pw", Label: title, Branch: branch, Parent: parent, RepoRoot: root,
			Path:      root + "/.worktrees/" + branch,
			Tabs:      []model.Tab{{ID: "t" + id, Title: title, Layout: &layout.Node{Pane: pane}}},
			Lane:      l,
			ActiveTab: "t" + id, UpdatedAt: now}
		if parent == "" {
			w.Path = root
		}
		st.Workspaces = append(st.Workspaces, w)
		st.Panes = append(st.Panes, model.Pane{ID: pane, WorkspaceID: id, Cwd: w.Path, Provider: p, Model: l.Model, Effort: l.Effort})
	}
	act := func(id string, p model.Provider, s model.AgentState, at time.Duration) {
		st.Activities = append(st.Activities, model.Activity{PaneID: "p" + id, WorkspaceID: id, Provider: p, State: s, UpdatedAt: ago(at)})
	}
	lane := func(name string, box, start time.Duration, driver, mdl, effort string) model.Lane {
		return model.Lane{Name: name, Timebox: box, Start: ago(start), AttemptStart: ago(start), OrigStart: ago(start), Driver: driver, Model: mdl, Effort: effort}
	}
	pr := func(id string, n int, base string, s model.PRState, ci model.CheckState) {
		p := model.PR{Number: n, State: s, Base: base, Head: "h" + id}
		if ci != model.CheckNone {
			p.Checks = fakeChecks(6, ci)
		}
		st.PRs[id] = p
	}
	sol, opus, sonnet := "gpt-6-2-sol", "claude-opus-5-5", "claude-sonnet-5-5"

	tab("orch", "", "orchestrator", "main", model.ProviderClaude, model.Lane{})
	act("orch", model.ProviderClaude, model.StateWorking, 0)

	type w struct {
		id, ticket, title, branch string
		p                         model.Provider
		l                         model.Lane
		s                         model.AgentState
		add, del                  int
	}
	workers := []w{
		{"w1", "ENG-3531", "Select table cells on the phone", "eng-3531-phone-cells", model.ProviderCodex, lane("small", 30*m, 87*m, "Sol high", sol, "high"), model.StateCompleted, 62, 7},
		{"w2", "ENG-3532", "Copy a table as Markdown", "eng-3532-copy-table", model.ProviderAntigravity, lane("small", 30*m, 52*m, "Neon high", "gemini-4-neon", "high"), model.StateCompleted, 83, 0},
		{"w3", "ENG-3533", "Wide tables scroll sideways", "eng-3533-wide-tables", model.ProviderClaude, lane("small", 30*m, 38*m, "Sonnet", sonnet, ""), model.StateAwaitingInput, 18, 3},
		{"w5", "ENG-3534", "CDP endpoint per worktree", "eng-3534-cdp-endpoint", model.ProviderClaude, lane("big", 2*time.Hour, 15*m, "Opus high", opus, "high"), model.StateWorking, 23, 5},
		{"w4", "ENG-3530", "Browser column on the strip", "eng-3530-browser-strip", model.ProviderClaude, lane("big", 2*time.Hour, 110*m, "Opus medium", opus, "medium"), model.StateWorking, 182, 9},
		{"w6", "ENG-3536", "Timebox marker on Crew lanes", "eng-3536-crew-timebox", model.ProviderCodex, lane("small", 30*m, 37*m, "Sol high", sol, "high"), model.StateCompleted, 50, 2},
		{"w7", "ENG-3529", "Peek closes on Esc", "eng-3529-peek-esc", model.ProviderCodex, lane("small", 30*m, 112*m, "Sol medium", sol, "medium"), model.StateCompleted, 6, 1},
		{"w8", "ENG-3540", "Pane titles follow OSC 2", "eng-3540-osc-title", model.ProviderCodex, lane("normal", time.Hour, 21*m, "Sol high", sol, "high"), model.StateWorking, 40, 12},
		{"w9", "ENG-3541", "Copy mode keeps the selection on resize", "eng-3541-copy-resize", model.ProviderClaude, lane("normal", time.Hour, 64*m, "Opus high", opus, "high"), model.StateWorking, 120, 33},
		{"w10", "ENG-3542", "Sidebar badges for remote hosts", "eng-3542-remote-badges", model.ProviderCodex, lane("small", 30*m, 9*m, "Sol high", sol, "high"), model.StateWorking, 4, 0},
		{"w11", "ENG-3543", "Settings search finds key names", "eng-3543-settings-keys", model.ProviderClaude, lane("normal", time.Hour, 44*m, "Sonnet", sonnet, ""), model.StateCompleted, 71, 18},
		{"w12", "ENG-3544", "Release notes link in the update toast", "eng-3544-update-notes", model.ProviderCodex, lane("small", 30*m, 26*m, "Sol medium", sol, "medium"), model.StateWorking, 15, 2},
	}
	plan := model.FleetPlan{Stacks: []model.FleetStack{{Name: "chat-tables", Branch: "fleet/chat-tables", Base: "main", PR: 652,
		Pull: &model.PR{Number: 652, State: model.PROpen, Base: "main", Checks: fakeChecks(6, model.CheckPending)}}}}
	for _, x := range workers {
		tab(x.id, "orch", x.ticket, x.branch, x.p, x.l)
		act(x.id, x.p, x.s, 2*m)
		st.Stats[x.id] = model.BranchStats{Additions: x.add, Deletions: x.del}
		t := model.FleetTask{ID: "t" + x.id, Ticket: x.ticket, Title: x.title, Lane: x.l.Name, Driver: x.l.Driver, Branch: x.branch, Workspace: x.id}
		if x.id == "w1" || x.id == "w2" || x.id == "w3" {
			t.Stack = "chat-tables"
		}
		plan.Tasks = append(plan.Tasks, t)
	}
	plan.Tasks = append(plan.Tasks,
		model.FleetTask{ID: "q1", Ticket: "ENG-3538", Title: "Copy a table as CSV", Stack: "chat-tables", Lane: "small", Driver: "Sol high",
			Onto: "eng-3533-wide-tables", WaitsFor: []model.FleetWait{{Task: "tw3"}}},
		model.FleetTask{ID: "q2", Ticket: "ENG-3539", Title: "Browser pane keeps its URL", Lane: "normal", Driver: "Opus medium",
			Onto: "eng-3530-browser-strip", WaitsFor: []model.FleetWait{{Task: "tw4", Until: model.WaitPR}}},
	)
	st.Fleet["orch"] = plan

	// w3 asks which way to go, with Crew's answer buttons.
	for i := range st.Activities {
		if st.Activities[i].WorkspaceID == "w3" {
			st.Activities[i].Detail = "Wide tables: scroll the table sideways, or wrap its cells?"
			st.Activities[i].Options = []string{"Scroll sideways", "Wrap cells"}
		}
	}
	// w5 was respawned on Opus after its second red run on #651.
	for i := range st.Workspaces {
		if st.Workspaces[i].ID == "w5" {
			l := &st.Workspaces[i].Lane
			l.PrevDriver, l.PrevModel, l.Escalated, l.EscalatedAt = "Sol xhigh", sol, true, ago(15*m)
			l.RouteReason = "CI failed 3 times on Sol xhigh. Next in the normal lane is Opus high."
			l.OrigStart = ago(80 * m)
		}
	}
	pr("w5", 651, "main", model.PROpen, model.CheckFail)
	pr("w4", 655, "eng-3534-cdp-endpoint", model.PROpen, model.CheckNone)
	pr("w6", 653, "main", model.PROpen, model.CheckPass)
	pr("w7", 650, "main", model.PRMerged, model.CheckPass)
	pr("w11", 654, "main", model.PROpen, model.CheckPending)
	// w4's own crew: a child tab on Codex.
	tab("w4c", "w4", "ENG-3530a", "eng-3530a-strip-icons", model.ProviderCodex, lane("small", 30*m, 20*m, "Sol high", sol, "high"))
	act("w4c", model.ProviderCodex, model.StateWorking, m)

	msg := func(i int, at time.Duration, from, to model.FleetActor, k model.FleetMessageKind, text string) model.FleetMessage {
		return model.FleetMessage{ID: "m" + string(rune('a'+i)), At: ago(at), From: from, To: to, Kind: k, State: model.FleetDelivered, Excerpt: text}
	}
	o := model.FleetActor{Kind: model.FleetOrchestrator, Workspace: "orch"}
	pw := model.FleetActor{Kind: model.FleetPitwall}
	you := model.FleetActor{Kind: model.FleetYou}
	wk := func(id string) model.FleetActor { return model.FleetActor{Kind: model.FleetPane, Workspace: id} }
	f.msgs = []model.FleetMessage{ // newest first
		msg(0, 2*m, pw, wk("w3"), model.FleetNudge, "Past the 30 min timebox. Finish, or say what blocks you."),
		msg(1, 3*m, wk("w3"), you, model.FleetAnswer, "Wide tables: scroll the table sideways, or wrap its cells?"),
		msg(2, 12*m, pw, wk("w6"), model.FleetCI, "Checks on #653 passed."),
		msg(3, 15*m, o, wk("w5"), model.FleetEscalation, "You take over this branch: #651 failed again after two sends."),
		msg(4, 16*m, pw, wk("w5"), model.FleetCI, "TestEndpointPerWorktree failed on #651."),
		msg(5, 36*m, o, wk("w3"), model.FleetSend, "Brief: ENG-3533 on the small lane, stacked on fleet/chat-tables."),
		msg(6, 52*m, o, wk("w2"), model.FleetSend, "Brief: ENG-3532 on the small lane."),
	}
	f.mu.Lock()
	f.st = st
	f.mu.Unlock()
	return f
}

// Send answers FleetMessages from the canned journal and passes the rest
// on.
func (f *FakeFleet) Send(msg any) error {
	if q, ok := msg.(proto.FleetMessages); ok {
		f.mu.Lock()
		r := proto.FleetMessagesResult{ID: q.ID}
		if q.Session == "s1" {
			for _, m := range slices.Backward(f.msgs) {
				if q.AfterID != "" && cmp.Or(m.At.Compare(q.Since), cmp.Compare(m.Seq, q.AfterSeq), cmp.Compare(m.ID, q.AfterID)) <= 0 {
					continue
				}
				r.Messages = append(r.Messages, m)
				if q.Limit > 0 && len(r.Messages) == q.Limit {
					break
				}
			}
		}
		f.res = append(f.res, r)
		select {
		case f.changed <- struct{}{}:
		default:
		}
		f.mu.Unlock()
	}
	return f.FakeBackend.Send(msg)
}

// FleetMessageResults implements FleetReader.
func (f *FakeFleet) FleetMessageResults() []proto.FleetMessagesResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.res
	f.res = nil
	return r
}
