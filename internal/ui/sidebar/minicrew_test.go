package sidebar

import (
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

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

// TestCardCrewTerminalModel: a terminal orchestrator, with no chat, takes
// its model from its transcript's latest, and the card shows it on a line
// of its own when no activity gives it a state; with one, both share it.
func TestCardCrewTerminalModel(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)
	st := crewState(now)
	st.Workspaces[0].Chat, st.Chats, st.Activities = "", nil, st.Activities[1:]
	v := &view{st: &st, now: now, agent: map[string]model.Provider{}}
	s := Sidebar{
		CrewFeed:    func(string) *flow.Feed { return &flow.Feed{Usage: flow.Usage{Model: "claude-opus-5-5"}} },
		DriverLabel: func(m, e string) string { return m + "@" + e },
	}
	var c card
	s.cardCrew(v, st.Workspaces[0], &c)
	if c.driver != "claude-opus-5-5@" || !strings.Contains(c.lines(), "s") {
		t.Fatalf("driver %q, lines %q; want the transcript's model on its own line", c.driver, c.lines())
	}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(640, 2000))}
	without := c
	without.driver = ""
	if drawCard(gtx, theme.Dark(), c, 1).Y <= drawCard(gtx, theme.Dark(), without, 1).Y {
		t.Error("the model-only line drew nothing")
	}
	c.act = &model.Activity{State: model.StatePendingApproval}
	if strings.Count(c.lines(), "s") != 1 {
		t.Errorf("lines %q: want one state line with the model", c.lines())
	}
}

// TestCardCrewFits: a crew too tall for the window keeps the card within
// maxH and scrolls its lanes instead.
func TestCardCrewFits(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)
	st := crewState(now)
	for i := range 12 {
		id := "x" + string(rune('a'+i))
		st.Workspaces = append(st.Workspaces, model.Workspace{ID: id, SessionID: "s", Name: id, Parent: "orch", UpdatedAt: now})
	}
	v := &view{st: &st, now: now, agent: map[string]model.Provider{}}
	var s Sidebar
	var c card
	s.cardCrew(v, st.Workspaces[0], &c)
	if len(c.crew) != 16 {
		t.Fatalf("%d lanes, want 16", len(c.crew))
	}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(640, 2000))}
	var port crewPort
	c.crewOut = &port
	full := drawCard(gtx, theme.Dark(), c, 1)
	if port.max != 0 || full.Y < 16*20 {
		t.Fatalf("no limit: height %d, scroll %d", full.Y, port.max)
	}
	c.maxH = 344 // a 360dp window less its margins
	c.crewY = 1 << 20
	size := drawCard(gtx, theme.Dark(), c, 1)
	if size.Y > c.maxH || port.max <= 0 || port.max != full.Y-size.Y {
		t.Fatalf("limited: height %d of %d, scroll %d; want within, scrolling the rest", size.Y, c.maxH, port.max)
	}
}

// TestCrewScroll: the wheel over the card's crew scrolls its lanes within
// what the card could not fit.
func TestCrewScroll(t *testing.T) {
	var s Sidebar
	var r input.Router
	var ops op.Ops
	s.crewMax = 50
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
		s.crewScroll(gtx)
		a := clip.Rect(image.Rect(0, 0, 100, 100)).Push(gtx.Ops)
		event.Op(gtx.Ops, &s.crewTag)
		a.Pop()
		r.Frame(&ops)
	}
	wheel := func(dy float32) {
		r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(50, 50), Scroll: f32.Pt(0, dy)})
		frame()
	}
	frame()
	if wheel(30); s.crewY != 30 {
		t.Fatalf("scrolled to %d, want 30", s.crewY)
	}
	if wheel(80); s.crewY != 50 {
		t.Fatalf("scrolled to %d, want the end, 50", s.crewY)
	}
	if wheel(-200); s.crewY != 0 {
		t.Fatalf("scrolled to %d, want the top", s.crewY)
	}
}

// TestCardBusyFits: a 360dp window, a card whose PR checks and conflicts
// leave no room for a crew lane: the whole card stays within maxH and
// scrolls the rest.
func TestCardBusyFits(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)
	st := crewState(now)
	v := &view{st: &st, now: now, agent: map[string]model.Provider{}}
	var s Sidebar
	c := card{title: "orchestrator", path: "~/w/repo", branch: "eng-1", pr: &model.PR{Number: 7, State: model.PROpen}}
	for i := range 8 {
		c.pr.Checks = append(c.pr.Checks, model.Check{Name: fmt.Sprintf("check %d", i), State: model.CheckFail})
	}
	for i := range 3 {
		c.radar = append(c.radar, radarEntry{name: fmt.Sprintf("tab %d", i), o: model.Overlap{Files: []string{"a.go", "b.go"}, Conflicts: 1}})
	}
	s.cardCrew(v, st.Workspaces[0], &c)
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(640, 2000))}
	var port crewPort
	c.crewOut = &port
	full := drawCard(gtx, theme.Dark(), c, 1)
	c.maxH = 344 // a 360dp window less its margins
	size := drawCard(gtx, theme.Dark(), c, 1)
	if full.Y <= c.maxH {
		t.Fatalf("card %d tall, want one taller than %d for this test", full.Y, c.maxH)
	}
	if size.Y > c.maxH || port.max != full.Y-c.maxH || port.r != (image.Rectangle{Max: size}) {
		t.Fatalf("height %d of %d, port %v; want the whole card scrolling %d", size.Y, c.maxH, port, full.Y-c.maxH)
	}
}

func TestLaneColorDoneGreenIdleGrey(t *testing.T) {
	th := theme.Dark()
	done := LaneColor(th, model.LaneDone, model.WorkDone)
	merged := LaneColor(th, model.LaneMerged, model.WorkDone)
	idle := LaneColor(th, model.LaneIdle, model.WorkDone)
	if done != th.StateDone {
		t.Fatalf("LaneDone color = %v, want StateDone %v", done, th.StateDone)
	}
	if done.G <= done.R || done.G <= done.B {
		t.Fatalf("LaneDone color %v is not green", done)
	}
	if merged != th.StateMerged || done == merged {
		t.Fatalf("LaneMerged = %v (want StateMerged %v) and must differ from LaneDone %v", merged, th.StateMerged, done)
	}
	if idle != th.Muted || idle == done {
		t.Fatalf("LaneIdle = %v (want Muted %v) and must be the grey state distinct from LaneDone %v", idle, th.Muted, done)
	}
}
