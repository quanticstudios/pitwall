package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/store"
)

const (
	fleetWorkers = 24
	fleetSession = "fleet"
	fleetParent  = "orchestrator"
	fleetInspect = "worker-01"
)

// seedFleet puts the benchmark's tabs and journal where a real daemon loads them.
func seedFleet(dir, exe string, now time.Time) error {
	st := model.State{
		Sessions: []model.Session{{ID: fleetSession, Name: fleetSession, UsedAt: now}},
		Fleet:    make(map[string]model.FleetPlan),
	}
	add := func(id, parent, branch, title string, at time.Time) {
		paneID := "pane-" + id
		st.Workspaces = append(st.Workspaces, model.Workspace{
			ID: id, SessionID: fleetSession, Name: id, Label: title, Path: dir, RepoRoot: dir,
			Parent: parent, Branch: branch, ActiveTab: id, UpdatedAt: at,
			Tabs: []model.Tab{{ID: id, Title: title, Layout: layout.Leaf(paneID)}},
		})
		st.Panes = append(st.Panes, model.Pane{ID: paneID, WorkspaceID: id, Cwd: dir,
			Cmd: []string{exe, "fixture", "fleet24", title}})
	}
	add(fleetParent, "", "main", "Fleet benchmark", now)
	plan := model.FleetPlan{}
	for i := range 4 {
		stack := fmt.Sprintf("stack-%d", i+1)
		plan.Stacks = append(plan.Stacks, model.FleetStack{Name: stack, Branch: stack, Base: "main", PR: 100 + i})
	}
	for i := range fleetWorkers {
		id := fmt.Sprintf("worker-%02d", i+1)
		title := fmt.Sprintf("Review and update parser %02d", i+1)
		branch := "parser-" + id
		at := now.Add(-time.Duration(i+1) * time.Minute)
		add(id, fleetParent, branch, title, at)
		st.Workspaces[len(st.Workspaces)-1].Lane = model.Lane{Name: "normal", Start: at, AttemptStart: at, Timebox: time.Hour}
		plan.Tasks = append(plan.Tasks, model.FleetTask{ID: id, Workspace: id, Ticket: fmt.Sprintf("ENG-%d", 100+i),
			Title: title, Branch: branch, Stack: plan.Stacks[i/6].Name, Lane: "normal"})
	}
	for i := range 6 {
		plan.Tasks = append(plan.Tasks, model.FleetTask{ID: fmt.Sprintf("queued-%d", i+1), Ticket: fmt.Sprintf("ENG-%d", 200+i),
			Title: "Document parser behavior", Stack: plan.Stacks[i%4].Name,
			WaitsFor: []model.FleetWait{{Task: plan.Tasks[i].ID, Until: model.WaitPR}}})
	}
	st.Fleet[fleetParent] = plan
	stateDir := filepath.Join(dir, "state", "pitwall")
	if err := store.Save(filepath.Join(stateDir, "state.json"), st); err != nil {
		return err
	}
	path := filepath.Join(stateDir, "fleet-messages.jsonl")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(file)
	for i := range 128 {
		target := plan.Tasks[i%fleetWorkers].Workspace
		if err := enc.Encode(model.FleetMessage{
			ID: fmt.Sprint(i + 1), Seq: uint64(i + 1), At: now,
			From: model.FleetActor{Kind: model.FleetOrchestrator, Workspace: fleetParent, Orchestrator: fleetParent},
			To:   model.FleetActor{Kind: model.FleetPane, Workspace: target, Orchestrator: fleetParent},
			Kind: model.FleetSend, State: model.FleetDelivered, Excerpt: "Review the parser changes and report the test result.",
		}); err != nil {
			file.Close()
			return err
		}
	}
	return file.Close()
}
