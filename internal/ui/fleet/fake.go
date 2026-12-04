package fleet

import (
	"fmt"
	"time"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// Demo data for tests and the demo app: ticket ids, PR numbers and times
// are made up.

// FakeOrchestrator is the fake fleet's orchestrator tab id.
const FakeOrchestrator = "orch"

type fakeLane struct {
	id, ticket, title, branch string
	agent                     model.Provider
	model, effort             string
	state                     model.LaneState
	stage                     graph.Stage
	att                       graph.Attention
	start                     time.Duration // before now
	elapsed, box              time.Duration
	add, del                  int
}

func (f fakeLane) lane(now time.Time) *graph.Lane {
	return &graph.Lane{
		ID: f.id, Workspace: f.id, Owner: FakeOrchestrator, Ticket: f.ticket, Title: f.title, Branch: f.branch,
		Stage: f.stage, Attention: f.att, State: f.state,
		Driver: graph.Driver{Provider: f.agent, Model: f.model, Effort: f.effort},
		Lane:   map[time.Duration]string{30 * time.Minute: "small", time.Hour: "normal", 2 * time.Hour: "big"}[f.box],
		Start:  now.Add(-f.start), Timebox: f.box, Elapsed: f.elapsed, Additions: f.add, Deletions: f.del,
		Land: graph.LandRail,
	}
}

// Fake is the mockup's example fleet at now: a group PR with three lanes
// fanning in and a ticket queued behind one of them, a stacked pair on a
// failing PR with a queued third, and two lanes on their own.
func Fake(now time.Time) Frame {
	m := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	sol, opus, sonnet, neon := "gpt-6-2-sol", "claude-opus-5-5", "claude-sonnet-5-5", "gemini-4-neon"

	g652 := &graph.Ring{Branch: "fleet/chat-tables", Base: "main", PR: 652, State: model.PROpen, CI: model.CheckPending, Group: true}
	w1 := fakeLane{"w1", "ENG-3531", "Select table cells on the phone", "eng-3531-phone-cells", model.ProviderCodex, sol, "high", model.LaneDone, graph.StagePushed, 0, m(87), m(26), m(30), 62, 7}.lane(now)
	w2 := fakeLane{"w2", "ENG-3532", "Copy a table as Markdown", "eng-3532-copy-table", model.ProviderAntigravity, neon, "high", model.LaneDone, graph.StagePushed, 0, m(52), m(26), m(30), 83, 0}.lane(now)
	w3 := fakeLane{"w3", "ENG-3533", "Wide tables scroll sideways", "eng-3533-wide-tables", model.ProviderClaude, sonnet, "", model.LaneNeedsYou, graph.StageWorking, graph.AttentionNeedsYou, m(38), m(38), m(30), 18, 3}.lane(now)
	w3.StateSince, w3.StateFor = now.Add(-m(3)), m(3)
	for _, l := range []*graph.Lane{w1, w2, w3} {
		l.Land, l.Ring = graph.LandGroup, g652
	}
	q1 := &graph.Lane{ID: FakeOrchestrator + "/q1", Owner: FakeOrchestrator, Task: "q1", Ticket: "ENG-3538", Title: "Copy a table as CSV",
		Onto: "eng-3533-wide-tables", Queued: true, Lane: "small", Driver: graph.Driver{Provider: model.ProviderCodex, Model: sol, Effort: "high"},
		WaitsFor: []graph.Wait{{Task: "w3", Ticket: "ENG-3533"}}, Land: graph.LandOwn, Ring: &graph.Ring{Base: "eng-3533-wide-tables", Under: g652}}

	r651 := &graph.Ring{Branch: "eng-3534-cdp-endpoint", Base: "main", PR: 651, State: model.PROpen, CI: model.CheckFail}
	w5 := fakeLane{"w5", "ENG-3534", "CDP endpoint per worktree", "eng-3534-cdp-endpoint", model.ProviderClaude, opus, "high", model.LaneFailed, graph.StageCI, graph.AttentionFailed, m(80), m(80), m(60), 23, 5}.lane(now)
	w5.Driver.PrevModel, w5.Driver.PrevEffort, w5.Driver.PrevPreset = sol, "xhigh", "sol-xhigh"
	w5.Driver.Reason = "second red CI run"
	w5.Escalated = true
	w5.Land, w5.Ring = graph.LandOwn, r651
	r4 := &graph.Ring{Branch: "eng-3530-browser-strip", Base: r651.Branch, Under: r651}
	w4 := fakeLane{"w4", "ENG-3530", "Browser column on the strip", "eng-3530-browser-strip", model.ProviderClaude, opus, "medium", model.LaneWorking, graph.StageWorking, 0, m(110), m(110), m(120), 182, 9}.lane(now)
	w4.Land, w4.Ring, w4.Onto = graph.LandOwn, r4, r651.Branch
	q2 := &graph.Lane{ID: FakeOrchestrator + "/q2", Owner: FakeOrchestrator, Task: "q2", Ticket: "ENG-3539", Title: "Browser pane keeps its URL",
		Onto: r4.Branch, Queued: true, Lane: "normal", Driver: graph.Driver{Provider: model.ProviderClaude, Model: opus, Effort: "medium"},
		WaitsFor: []graph.Wait{{Task: "w4", Ticket: "ENG-3530", Until: model.WaitPR}}, Land: graph.LandOwn, Ring: &graph.Ring{Base: r4.Branch, Under: r4}}

	w6 := fakeLane{"w6", "ENG-3536", "Timebox marker on Crew lanes", "eng-3536-crew-timebox", model.ProviderCodex, sol, "high", model.LanePROpen, graph.StageCI, 0, m(37), m(35), m(30), 50, 2}.lane(now)
	w6.Land, w6.Ring = graph.LandOwn, &graph.Ring{Branch: w6.Branch, Base: "main", PR: 653, State: model.PROpen, CI: model.CheckPass}
	w7 := fakeLane{"w7", "ENG-3529", "Peek closes on Esc", "eng-3529-peek-esc", model.ProviderCodex, sol, "medium", model.LaneMerged, graph.StageMerged, 0, m(112), m(68), m(30), 6, 1}.lane(now)
	w7.Land, w7.Ring = graph.LandOwn, &graph.Ring{Branch: w7.Branch, Base: "main", PR: 650, State: model.PRMerged, CI: model.CheckPass}

	g := graph.Graph{
		Orchestrators: []graph.Orchestrator{{ID: FakeOrchestrator, Name: "orchestrator", Provider: model.ProviderClaude, Workers: 7, Queued: 2}},
		Repos: []graph.Repo{{Root: "/src/pitwall", Base: "main", Groups: []graph.Group{
			{Name: "fleet/chat-tables", Ring: g652, Lanes: []*graph.Lane{w1, w2, w3, q1}},
			{Name: "fleet/browser-pane", Ring: r651, Lanes: []*graph.Lane{w5, w4, q2}},
			{Name: graph.OwnGroup, Lanes: []*graph.Lane{w6, w7}},
		}}},
	}
	at := func(n int) time.Time { return now.Add(-m(n)) }
	msgs := []graph.Message{
		{From: FakeOrchestrator, To: "w3", At: at(36), Kind: "brief", Delivered: true},
		{From: FakeOrchestrator, To: "w1", At: at(85), Kind: "brief", Delivered: true},
		{From: FakeOrchestrator, To: "w2", At: at(50), Kind: "brief", Delivered: true},
		{From: FakeOrchestrator, To: "w5", At: at(78), Kind: "brief", Delivered: true},
		{From: FakeOrchestrator, To: "w4", At: at(108), Kind: "brief", Delivered: true},
		{From: FakeOrchestrator, To: "w6", At: at(35), Kind: "brief", Delivered: true},
		{From: FakeOrchestrator, To: "w7", At: at(110), Kind: "brief", Delivered: true},
		{From: graph.NodePitwall, To: "w5", At: at(29), Kind: "ci", Delivered: true},
		{From: graph.NodePitwall, To: "w5", At: at(16), Kind: "ci", Delivered: true},
		{From: FakeOrchestrator, To: "w5", At: at(15), Kind: "respawn", Delivered: true},
		{From: graph.NodePitwall, To: "w6", At: at(12), Kind: "ci", Delivered: true},
		{From: "w3", To: graph.NodeYou, At: at(3), Kind: "ask", Delivered: true},
		{From: graph.NodePitwall, To: "w3", At: at(2), Kind: "nudge", Delivered: true},
	}
	for _, w := range []string{"w3", "w4", "w5", "w6"} {
		msgs = append(msgs, graph.Message{From: FakeOrchestrator, To: w, At: at(24), Kind: "status", Delivered: true, All: true})
	}
	paths := map[string]string{}
	for _, l := range g.Lanes() {
		if !l.Queued {
			paths[l.ID] = "~/src/pitwall-wt/" + l.Branch
		}
	}
	sub := crew.Item{Key: "w4/sub", Name: "Explore browser code", State: model.LaneWorking, Group: model.WorkMoving, Start: at(20), History: []model.WorkerEvent{{State: model.LaneWorking, At: at(20)}}}
	tab := crew.Item{Key: "w4c", Name: "ENG-3530a", State: model.LanePROpen, Start: at(60),
		Worker:  &crew.Worker{Worker: model.Worker{ID: "w4c"}},
		History: []model.WorkerEvent{{State: model.LaneWorking, At: at(60)}, {State: model.LaneCI, At: at(30)}, {State: model.LanePROpen, At: at(18)}}}
	return Frame{
		Graph: g, Messages: msgs, Now: now, Paths: paths,
		Last:   &Post{At: at(2), From: "pitwall", To: "ENG-3533", Text: "Past the 30 min timebox. Finish, or say what blocks you."},
		Crew:   map[string][]crew.Item{"w4": {tab, sub}},
		Agents: map[string]model.Provider{"w4c": model.ProviderCodex},
	}
}

// FakeMany is a fleet of n workers in stacks of four plus a queued lane
// each, two repos, for the benchmark and the big shot.
func FakeMany(now time.Time, n int) Frame {
	sol := "gpt-6-2-sol"
	stages := []graph.Stage{graph.StageWorking, graph.StagePushed, graph.StageWorking, graph.StageClaimed}
	var repos []graph.Repo
	var lanes int
	for r := 0; lanes < n; r++ {
		repo := graph.Repo{Root: fmt.Sprintf("/src/repo%d", r), Base: []string{"main", "trunk"}[r%2]}
		for s := 0; s < 3 && lanes < n; s++ {
			ring := &graph.Ring{Branch: fmt.Sprintf("fleet/stack-%d-%d", r, s), Base: repo.Base, PR: 700 + lanes, State: model.PROpen,
				CI: []model.CheckState{model.CheckPending, model.CheckPass, model.CheckFail}[s%3], Group: true}
			gr := graph.Group{Name: ring.Branch, Ring: ring}
			for i := 0; i < 4 && lanes < n; i++ {
				l := fakeLane{fmt.Sprintf("w%d", lanes), fmt.Sprintf("ENG-%d", 4000+lanes), fmt.Sprintf("Worker number %d does a thing", lanes),
					fmt.Sprintf("eng-%d", 4000+lanes), []model.Provider{model.ProviderCodex, model.ProviderClaude, model.ProviderAntigravity}[lanes%3],
					sol, "high", model.LaneWorking, stages[i], 0, time.Duration(20+lanes) * time.Minute, time.Duration(10+lanes) * time.Minute, time.Hour, lanes, 1}.lane(now)
				if i == 2 {
					l.State, l.Attention = model.LaneNeedsYou, graph.AttentionNeedsYou
				}
				l.Land, l.Ring = graph.LandGroup, ring
				gr.Lanes = append(gr.Lanes, l)
				lanes++
			}
			gr.Lanes = append(gr.Lanes, &graph.Lane{ID: fmt.Sprintf("q%d", lanes), Owner: FakeOrchestrator, Ticket: fmt.Sprintf("ENG-%d", 5000+lanes),
				Title: "Queued follow-up", Queued: true, Driver: graph.Driver{Provider: model.ProviderCodex, Model: sol, Effort: "medium"},
				WaitsFor: []graph.Wait{{Ticket: gr.Lanes[0].Ticket}}, Land: graph.LandOwn, Ring: &graph.Ring{Base: gr.Lanes[0].Branch, Under: ring}})
			repo.Groups = append(repo.Groups, gr)
		}
		repos = append(repos, repo)
	}
	var msgs []graph.Message
	for i := range n {
		msgs = append(msgs, graph.Message{From: FakeOrchestrator, To: fmt.Sprintf("w%d", i), At: now.Add(-time.Duration(i%20) * time.Minute), Kind: "brief", Delivered: true})
	}
	return Frame{
		Graph:    graph.Graph{Orchestrators: []graph.Orchestrator{{ID: FakeOrchestrator, Name: "orchestrator", Provider: model.ProviderClaude, Workers: n}}, Repos: repos},
		Messages: msgs, Now: now,
		Last: &Post{At: now, From: "orchestrator", To: "all", Text: "Wave 2 starts when every stack is green."},
	}
}
