package model

import (
	"strings"
	"testing"
)

func testPlan() FleetPlan {
	return FleetPlan{
		Stacks: []FleetStack{{Name: "data", Branch: "fleet/data", Base: "main", PR: 652}},
		Tasks: []FleetTask{
			{ID: "a1", Ticket: "ENG-1", Stack: "data"},
			{ID: "a2", Ticket: "ENG-2", Stack: "data", WaitsFor: []FleetWait{{Task: "a1", Until: WaitCI}}},
			{ID: "b1", WaitsFor: []FleetWait{{Task: "a1"}, {Task: "a2", Until: WaitPR}}},
		},
	}
}

func TestFleetPlanValidate(t *testing.T) {
	if err := testPlan().Validate(); err != nil {
		t.Fatalf("valid plan: %v", err)
	}
	if err := (FleetPlan{}).Validate(); err != nil {
		t.Fatalf("empty plan: %v", err)
	}
	for _, c := range []struct {
		name, want string
		edit       func(*FleetPlan)
	}{
		{"unknown stack", "unknown stack", func(p *FleetPlan) { p.Tasks[0].Stack = "nope" }},
		{"duplicate task", "duplicate task", func(p *FleetPlan) { p.Tasks[2].ID = "a1" }},
		{"duplicate stack", "duplicate stack", func(p *FleetPlan) { p.Stacks = append(p.Stacks, p.Stacks[0]) }},
		{"no id", "no id", func(p *FleetPlan) { p.Tasks[2].ID = "" }},
		{"unknown wait", "unknown task", func(p *FleetPlan) { p.Tasks[0].WaitsFor = []FleetWait{{Task: "zz"}} }},
		{"bad condition", "condition", func(p *FleetPlan) { p.Tasks[1].WaitsFor[0].Until = "soon" }},
		{"cycle", "cycle", func(p *FleetPlan) { p.Tasks[0].WaitsFor = []FleetWait{{Task: "b1"}} }},
		{"self wait", "cycle", func(p *FleetPlan) { p.Tasks[0].WaitsFor = []FleetWait{{Task: "a1"}} }},
	} {
		p := testPlan()
		c.edit(&p)
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error with %q", c.name, err, c.want)
		}
	}
}

func TestFleetPlanApply(t *testing.T) {
	p := testPlan()
	p.Cast = map[string]string{"engineer": "sol"}
	p.Tasks[0].Workspace = "w1"
	got := p.Apply(FleetPatch{
		Tasks:       []FleetTask{{ID: "a1", Title: "renamed", Stack: "data"}, {ID: "c1"}},
		RemoveTasks: []string{"b1"},
		Stacks:      []FleetStack{{Name: "ui", Branch: "fleet/ui"}},
	})
	if len(got.Tasks) != 3 || got.Tasks[0].Title != "renamed" || got.Tasks[0].Workspace != "w1" || got.Task("b1") != nil || got.Task("c1") == nil {
		t.Fatalf("tasks after patch: %+v", got.Tasks)
	}
	if len(got.Stacks) != 2 {
		t.Fatalf("stacks after patch: %+v", got.Stacks)
	}
	got.Cast["engineer"] = "neon"
	if p.Cast["engineer"] != "sol" {
		t.Fatalf("Clone aliased Cast map: %+v", p.Cast)
	}
	if p.Tasks[0].Title != "" || len(p.Tasks) != 3 {
		t.Fatalf("patch changed the original: %+v", p.Tasks)
	}
}

func TestFleetPatchKeepsStackPR(t *testing.T) {
	pull := &PR{Number: 12}
	plan := FleetPlan{Stacks: []FleetStack{{Name: "ui", Branch: "fleet/ui", Base: "main", PR: 12, Pull: pull}}}
	stack := FleetStack{Name: "ui", Branch: "fleet/ui"}
	if got := plan.Apply(FleetPatch{Stacks: []FleetStack{stack}}).Stacks[0]; got.Pull != pull || got.PR != 12 || got.Base != "main" {
		t.Fatalf("refreshed stack lost its PR: %+v", got)
	}
	stack.PR = 13
	if got := plan.Apply(FleetPatch{Stacks: []FleetStack{stack}}).Stacks[0]; got.Pull != nil || got.PR != 13 {
		t.Fatalf("stack kept the wrong PR: %+v", got)
	}
}

func TestTicket(t *testing.T) {
	for in, want := range map[string]string{
		"eng-3564-fleet-plan":       "",
		"ENG-3564 fleet plan":       "ENG-3564",
		"fix/AB2-17-thing":          "AB2-17",
		"no ticket here":            "",
		"worker for INV-9 and X-12": "INV-9",
	} {
		if got := ParseTicket(in); got != want {
			t.Errorf("ParseTicket(%q) = %q, want %q", in, got, want)
		}
	}
	st := State{Fleet: map[string]FleetPlan{"orch": {Tasks: []FleetTask{{ID: "t", Ticket: "PLAN-1", Workspace: "w1"}}}}}
	for _, c := range []struct {
		w    Workspace
		want string
	}{
		{Workspace{ID: "w1", Name: "ENG-5 named"}, "PLAN-1"},
		{Workspace{ID: "w2", Name: "ENG-5 named", Branch: "ENG-6-branch"}, "ENG-5"},
		{Workspace{ID: "w3", Name: "worker", Branch: "fleet/ENG-6-branch"}, "ENG-6"},
		{Workspace{ID: "w4", Name: "worker", Branch: "main"}, ""},
		{Workspace{ID: "w5", Name: "ENG-7 named", FleetMeta: FleetMeta{Ticket: "EXPLICIT-1"}}, "EXPLICIT-1"},
	} {
		if got := st.Ticket(c.w); got != c.want {
			t.Errorf("Ticket(%+v) = %q, want %q", c.w, got, c.want)
		}
	}
}

func TestFleetPatchValidate(t *testing.T) {
	if err := (FleetPatch{Tasks: []FleetTask{{ID: "a"}, {ID: "b"}}, Stacks: []FleetStack{{Name: "s"}}}).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []FleetPatch{
		{Tasks: []FleetTask{{ID: "a"}, {ID: "a"}}},
		{Stacks: []FleetStack{{Name: "s"}, {Name: "s"}}},
	} {
		if p.Validate() == nil {
			t.Errorf("%+v: no error", p)
		}
	}
}
