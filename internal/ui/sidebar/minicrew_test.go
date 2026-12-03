package sidebar

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"

	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// crewState is an orchestrator chat on Opus at medium effort with four
// worker tabs: merged, failed CI twice, waiting on you, and working.
func crewState(now time.Time) model.State {
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	ev := func(s model.LaneState, m int) model.WorkerEvent { return model.WorkerEvent{State: s, At: ago(m)} }
	st := model.State{
		Sessions:   []model.Session{{ID: "s", Name: "main"}},
		Workspaces: []model.Workspace{{ID: "orch", SessionID: "s", Name: "orchestrator", Chat: "c1", UpdatedAt: ago(1)}, {ID: "solo", SessionID: "s", Name: "solo"}},
		Chats:      []model.Chat{{ID: "c1", WorkspaceID: "orch", Provider: model.ProviderClaude, Model: "claude-opus-5-5", Effort: "medium"}},
		Activities: []model.Activity{{PaneID: "c1", WorkspaceID: "orch", Provider: model.ProviderClaude, State: model.StateWatching, UpdatedAt: ago(1)}},
		WorkerHistory: map[string][]model.WorkerEvent{
			"w1": {ev(model.LaneWorking, 95), ev(model.LaneCI, 70), ev(model.LanePROpen, 60), ev(model.LaneMerged, 30)},
			"w2": {ev(model.LaneWorking, 80), ev(model.LaneCI, 48), ev(model.LaneFailed, 39), ev(model.LaneWorking, 37), ev(model.LaneCI, 25), ev(model.LaneFailed, 16)},
			"w3": {ev(model.LaneWorking, 70), ev(model.LaneNeedsYou, 5)},
			"w4": {ev(model.LaneWorking, 45)},
		},
	}
	for _, w := range []struct {
		id, name string
		agent    model.Provider
		state    model.AgentState
	}{
		{"w1", "ENG-3531", model.ProviderCodex, model.StateCompleted},
		{"w2", "ENG-3534", model.ProviderCodex, model.StateError},
		{"w3", "ENG-3530", model.ProviderClaude, model.StatePendingApproval},
		{"w4", "ENG-3536", model.ProviderAntigravity, model.StateWorking},
	} {
		st.Workspaces = append(st.Workspaces, model.Workspace{ID: w.id, SessionID: "s", Name: w.name, Parent: "orch", UpdatedAt: ago(2)})
		st.Activities = append(st.Activities, model.Activity{PaneID: "p" + w.id, WorkspaceID: w.id, Provider: w.agent, State: w.state, UpdatedAt: ago(2)})
	}
	return st
}

// TestCardCrew: an orchestrator's card holds a lane per child tab and
// subagent, its model as a driver label and the Crew line; a tab with no
// workers gets neither.
func TestCardCrew(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)
	st := crewState(now)
	v := &view{st: &st, now: now, agent: map[string]model.Provider{}}
	for _, ws := range st.Workspaces {
		v.agent[ws.ID] = AgentOf(&st, ws)
	}
	feed := &flow.Feed{Subagents: []flow.Subagent{{ID: "s1", Name: "recon", Start: now.Add(-3 * time.Minute)}}}
	s := Sidebar{
		CrewFeed:    func(id string) *flow.Feed { return map[string]*flow.Feed{"orch": feed}[id] },
		DriverLabel: func(m, e string) string { return m + "@" + e },
	}
	var c card
	s.cardCrew(v, st.Workspaces[0], &c)
	workers, subs := crew.SplitSections(c.crew)
	if len(workers) != 4 || len(subs) != 1 {
		t.Fatalf("crew: %d workers, %d subagents; want 4 and 1", len(workers), len(subs))
	}
	if got := crewTitle(c.crew); got != "Crew · 4 workers, 1 subagent" {
		t.Errorf("title %q", got)
	}
	if c.driver != "claude-opus-5-5@medium" {
		t.Errorf("driver %q", c.driver)
	}
	if !strings.HasSuffix(c.lines(), "w") {
		t.Errorf("lines %q lack the crew", c.lines())
	}
	for _, it := range c.crew {
		want := model.Provider("")
		if it.Worker != nil {
			want = v.agent[it.Worker.ID]
		}
		if got := c.agentOf(it); got != want || (it.Worker != nil && got == "") {
			t.Errorf("%s: agent %q, want %q", it.Name, got, want)
		}
	}
	var solo card
	s.cardCrew(v, st.Workspaces[1], &solo)
	if solo.crew != nil || solo.driver != "" || strings.Contains(solo.lines(), "w") {
		t.Errorf("a tab with no workers: %+v", solo)
	}
	s.CrewFeed = nil
	var one card
	s.cardCrew(v, st.Workspaces[0], &one)
	if got := crewTitle(one.crew); got != "Crew · 4 workers" {
		t.Errorf("without a feed: %q", got)
	}
}

// TestOrchestratorHoverShot hovers the orchestrator's row and draws its
// card with the mini crew.
func TestOrchestratorHoverShot(t *testing.T) {
	base := time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)
	st := crewState(base)
	feed := &flow.Feed{Subagents: []flow.Subagent{{ID: "s1", Name: "recon", Type: "Explore", Start: base.Add(-12 * time.Minute)}}}
	s := Sidebar{HideSessions: true,
		CrewFeed:    func(id string) *flow.Feed { return map[string]*flow.Feed{"orch": feed}[id] },
		DriverLabel: func(m, e string) string { return "Opus " + e }}
	var row image.Rectangle
	now := func(i int) time.Time {
		switch {
		case i < 4:
			return base
		case i < 6:
			return base.Add(hoverDelay + time.Second)
		}
		return base.Add(hoverDelay + 2*time.Second) // faded in
	}
	shot(t, "sidebar-orchestrator-hover", image.Pt(640, 360), 2, 8, now, func(gtx layout.Context, r *input.Router, i int) {
		if i == 2 {
			var find func(n input.SemanticNode)
			find = func(n input.SemanticNode) {
				if n.Desc.Label == "orchestrator" || strings.HasPrefix(n.Desc.Label, "orchestrator") {
					row = n.Desc.Bounds
				}
				for _, c := range n.Children {
					find(c)
				}
			}
			for _, n := range r.AppendSemantics(nil) {
				find(n)
			}
			if row.Empty() {
				t.Fatal("the orchestrator's row is missing")
			}
		}
		if i == 2 || i == 3 {
			r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(row.Min.X+40+i), float32(row.Min.Y+10))})
		}
		g := gtx
		g.Constraints = layout.Exact(image.Pt(gtx.Dp(288), gtx.Constraints.Max.Y))
		s.Layout(g, theme.Dark(), &st, "s", "")
	})
	if s.hover.shown != "orch" {
		t.Fatalf("hover card shown for %q, want orch", s.hover.shown)
	}
}
