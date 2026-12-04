package app

import (
	"errors"
	"fmt"
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/fleet"
)

func TestFleetRetainedPlanHasWorkerActions(t *testing.T) {
	u, b, _, _, _ := fleetWindow(t)
	st := b.State()
	st.Closed = append(st.Closed, model.ClosedTab{Tab: *st.Workspace("orch")})
	st.Workspaces = slices.DeleteFunc(st.Workspaces, func(w model.Workspace) bool { return w.ID == "orch" })
	u.nav.workspace, u.fleet.view.Selected = "w11", "w3"
	f, workers := u.fleetFrame(&st, time.Now())
	w := workers["w3"]
	if w == nil || w.PaneID != "pw3" || len(f.Inspect.Options) == 0 || f.Inspect.RespawnPane != "pw3" {
		t.Fatalf("retained worker: %+v, inspector %+v", w, f.Inspect)
	}
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActPeek, Lane: "w3"}, w, f.Inspect)
	if u.nav.peek != "pw3" {
		t.Fatalf("peeked at %q", u.nav.peek)
	}
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActShow, Lane: "w3"}, w, f.Inspect)
	if u.nav.workspace != "w3" {
		t.Fatalf("show switched to %q", u.nav.workspace)
	}
}

func TestFleetScopeFiltersGraph(t *testing.T) {
	u, b, _, _, _ := fleetWindow(t)
	st := b.State()
	st.Workspaces = append(st.Workspaces, model.Workspace{ID: "other", SessionID: "s1", Name: "Other"})
	st.Fleet["other"] = model.FleetPlan{Tasks: []model.FleetTask{{ID: "next", Ticket: "T-200"}}}
	f, _ := u.fleetFrame(&st, time.Now())
	if len(f.Graph.Orchestrators) != 2 {
		t.Fatalf("default scope: %+v", f.Graph.Orchestrators)
	}
	u.fleet.view.Scope = "other"
	f, _ = u.fleetFrame(&st, time.Now())
	if len(f.Orchestrators) != 2 || len(f.Graph.Orchestrators) != 1 || f.Graph.Orchestrators[0].ID != "other" ||
		len(f.Graph.Lanes()) != 1 || f.Graph.Lanes()[0].Ticket != "T-200" {
		t.Fatalf("scoped graph: %+v", f.Graph)
	}
	delete(st.Fleet, "other")
	f, _ = u.fleetFrame(&st, time.Now())
	if u.fleet.view.Scope != "" || len(f.Graph.Orchestrators) != 1 || f.Graph.Orchestrators[0].ID != "orch" {
		t.Fatalf("scope after the orchestrator left: %q, %+v", u.fleet.view.Scope, f.Graph.Orchestrators)
	}
}

func TestFleetScopeFollowsSavedChoice(t *testing.T) {
	u, b, keys, frame, _ := fleetWindow(t)
	b.st.Workspaces = append(b.st.Workspaces, model.Workspace{ID: "other", SessionID: "s1", Name: "Other"})
	b.st.Fleet["other"] = model.FleetPlan{Tasks: []model.FleetTask{{ID: "next", Ticket: "T-200"}}}
	s := b.st.Session("s1")
	s.FleetOwner = "other"
	frame()
	keys(press("F", ctrlAlt))
	check := func(want string, count int) {
		t.Helper()
		st := b.State()
		f, _ := u.fleetFrame(&st, time.Now())
		if u.fleet.view.Scope != want || len(f.Graph.Orchestrators) != count ||
			want != "" && f.Graph.Orchestrators[0].ID != want {
			t.Fatalf("scope %q, graph %+v, want %q with %d orchestrators", u.fleet.view.Scope, f.Graph.Orchestrators, want, count)
		}
	}
	check("other", 1)
	u.fleet.view.Scope = ""
	frame()
	check("", 2)
	s.FleetOwner = "orch"
	frame()
	check("orch", 1)
	s.FleetOwner = ""
	frame()
	check("", 2)

	delete(b.st.Fleet, "other")
	s.FleetOwner = "other"
	frame()
	st := b.State()
	f, _ := u.fleetFrame(&st, time.Now())
	if u.fleet.view.Scope != "other" || len(f.Graph.Lanes()) != 0 ||
		!slices.ContainsFunc(f.Orchestrators, func(o graph.Orchestrator) bool { return o.ID == "other" }) {
		t.Fatalf("saved scope with no workers: %q, graph %+v, choices %+v", u.fleet.view.Scope, f.Graph, f.Orchestrators)
	}
}

func TestFleetSelectedSubagentCrew(t *testing.T) {
	u, b, _, _, _ := fleetWindow(t)
	st := b.State()
	now := time.Now()
	p := findPane(&st, "pw3")
	p.Transcript = "/test/agent.jsonl"
	u.usage.panes = map[string]*paneUsage{p.ID: {
		key: string(p.Provider) + "\x00" + p.Transcript,
		feed: &flow.Feed{
			Turns:     []flow.Turn{{Start: now.Add(-time.Minute), Subagents: []int{0}}},
			Subagents: []flow.Subagent{{ID: "reader", Start: now.Add(-time.Minute), End: now.Add(-time.Second)}},
		},
	}}
	u.fleet.view.Selected = "w3"
	f, _ := u.fleetFrame(&st, now)
	items := f.Crew["w3"]
	if len(items) != 1 || items[0].Subagent == nil || items[0].Subagent.ID != "reader" {
		t.Fatalf("subagent-only Crew: %+v", items)
	}
}

type fleetTestBackend struct {
	*FakeFleet
	failAnswer, failJournal bool
	answer                  *proto.SendResult
}

func (b *fleetTestBackend) Send(m any) error {
	switch m.(type) {
	case proto.Send, proto.Answer:
		if b.failAnswer {
			return errors.New("offline")
		}
	case proto.FleetMessages:
		if b.failJournal {
			_ = b.FakeBackend.Send(m)
			return errors.New("offline")
		}
	}
	return b.FakeFleet.Send(m)
}

func (b *fleetTestBackend) TakeSendResult(pane string) (proto.SendResult, bool) {
	if b.answer != nil && b.answer.Pane == pane {
		r := *b.answer
		b.answer = nil
		return r, true
	}
	return proto.SendResult{}, false
}

func TestFleetAnswerFeedback(t *testing.T) {
	u, b, keys, frame, _ := fleetWindow(t)
	fb := &fleetTestBackend{FakeFleet: b, failAnswer: true}
	u.b = fb
	u.fleet.view.Selected = "w3"
	keys(press("F", ctrlAlt))
	st := b.State()
	f, workers := u.fleetFrame(&st, time.Now())
	act := fleet.Act{Kind: fleet.ActAnswer, Lane: "w3", Option: 0}
	check := func(note string, isErr bool) {
		t.Helper()
		frame()
		if in := u.fleet.shownInspect; in.Feedback != note || in.FeedbackErr != isErr {
			t.Fatalf("inspector feedback %q, error %v; want %q, %v", in.Feedback, in.FeedbackErr, note, isErr)
		}
	}
	u.fleetAct(&st, act, workers["w3"], f.Inspect)
	check("not connected to daemon", true)
	fb.failAnswer = false
	u.fleetAct(&st, act, workers["w3"], f.Inspect)
	check("sending…", false)
	fb.answer = &proto.SendResult{Pane: "pw3", Err: "prompt changed"}
	check("prompt changed", true)
	u.fleetAct(&st, act, workers["w3"], f.Inspect)
	fb.answer = &proto.SendResult{Pane: "pw3", Delivered: true}
	check("delivered", false)
}

func TestFleetSelectionInvalidates(t *testing.T) {
	u, b, _, _, _ := fleetWindow(t)
	st := b.State()
	u.toggleFleet()
	u.fleet.view.Selected = "w3"
	var r input.Router
	var ops op.Ops
	now := time.Now()
	frame := func() {
		ops.Reset()
		u.layoutFleet(gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Now: now, Constraints: gl.Exact(image.Pt(1440, 860))}, &st)
		r.Frame(&ops)
	}
	frame()
	frame()
	r.WakeupTime()
	r.Queue(press(key.NameDownArrow, 0))
	frame()
	if wake, ok := r.WakeupTime(); !ok || !wake.IsZero() {
		t.Fatalf("selection redraw scheduled for %v, active %v", wake, ok)
	}
	frame()
	if w := u.fleet.shownWorker; w == nil || w.ID == "w3" || w.ID != u.fleet.view.Selected {
		t.Fatalf("inspector still shows %+v, selected %q", w, u.fleet.view.Selected)
	}
}

func TestFleetMessagesStayInSessionAndPage(t *testing.T) {
	b := NewFakeFleet()
	u := &ui{b: b, nav: nav{session: "s1"}}
	now := time.Now()
	b.msgs = nil
	for i := 2001; i > 0; i-- {
		b.msgs = append(b.msgs, model.FleetMessage{ID: fmt.Sprint(i), At: now, Seq: uint64(i)})
	}
	var ops op.Ops
	frame := func() { ops.Reset(); u.fleetMessages(gl.Context{Ops: &ops, Now: now}) }
	for range 6 {
		frame()
	}
	if got := u.fleet.msgs; len(got) != 2001 || got[0].ID != "2001" || got[2000].ID != "1" {
		t.Fatalf("got %d messages across pages", len(got))
	}
	var requests []proto.FleetMessages
	for _, m := range b.Sent() {
		if q, ok := m.(proto.FleetMessages); ok {
			requests = append(requests, q)
		}
	}
	if len(requests) != 4 || requests[0].Session != "s1" || requests[1].AfterSeq != 512 || requests[1].AfterID != "512" {
		t.Fatalf("journal requests: %+v", requests)
	}
	now = now.Add(fleetPoll)
	frame() // b now holds the first reply from s1's refresh
	u.nav.session = "other"
	frame()
	if len(u.fleet.msgs) != 0 {
		t.Fatal("a reply from the previous session populated the ticker")
	}
	frame()
	if len(u.fleet.msgs) != 0 {
		t.Fatal("the new session's reply populated the ticker with old messages")
	}
}

func TestFleetFailedJournalReadWaitsToRetry(t *testing.T) {
	b := &fleetTestBackend{FakeFleet: NewFakeFleet(), failJournal: true}
	u := &ui{b: b, nav: nav{session: "s1"}}
	var r input.Router
	var ops op.Ops
	now := time.Now()
	for i := range 3 {
		ops.Reset()
		u.fleetMessages(gl.Context{Ops: &ops, Source: r.Source(), Now: now.Add(time.Duration(i) * time.Millisecond)})
		r.Frame(&ops)
		if wake, ok := r.WakeupTime(); !ok || !wake.Equal(now.Add(fleetPoll)) {
			t.Fatalf("failed request redraw at %v, active %v", wake, ok)
		}
	}
	if got := len(b.Sent()); got != 1 {
		t.Fatalf("sent %d requests in three frames, want one", got)
	}
}
