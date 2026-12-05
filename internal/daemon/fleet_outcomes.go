package daemon

import (
	"cmp"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/timelog"
)

// fleetOutcome returns a copy. Replace its slices when adding observations,
// since snapshots can still refer to them. Callers hold d.mu.
func (d *Daemon) fleetOutcome(w model.Workspace) model.FleetOutcome {
	_, task, _ := d.st.FleetTaskOf(w.ID)
	if o := cmp.Or(task.Outcome, w.Lane.Outcome); o != nil {
		return *o
	}
	return model.FleetOutcome{Escalated: w.Lane.Escalated}
}

func (d *Daemon) storeFleetOutcome(w *model.Workspace, out model.FleetOutcome) {
	if owner, task, ok := d.st.FleetTaskOf(w.ID); ok {
		p := d.st.Fleet[owner]
		p.Tasks = slices.Clone(p.Tasks)
		p.Task(task.ID).Outcome = &out
		d.st.Fleet[owner] = p
		w.Lane.Outcome = nil
	} else {
		w.Lane.Outcome = &out
	}
}

func (d *Daemon) fleetAttempt(w *model.Workspace, previous *model.Lane, now time.Time) {
	_, _, planned := d.st.FleetTaskOf(w.ID)
	if w.Lane.Name == "" && w.Lane.Agent == "" && !planned {
		return
	}
	out := d.fleetOutcome(*w)
	kind := timelog.Spawn
	if previous != nil {
		kind = timelog.Respawn
		out.Respawns++
		if len(out.Drivers) == 0 {
			out.Drivers = []string{previous.Driver}
		}
	} else if out.Started.IsZero() && len(out.Drivers) == 0 {
		out.Started = now
	}
	out.Drivers = append(slices.Clone(out.Drivers), w.Lane.Driver)
	if w.Lane.Agent != "" {
		out.Agent = w.Lane.Agent
	}
	d.storeFleetOutcome(w, out)
	e := d.fleetTiming(*w, now)
	e.Kind, e.PrevPreset = kind, w.Lane.PrevDriver
	if previous != nil {
		e.PrevModel = w.Lane.PrevModel
	}
	d.o.Timing.Add(e)
}

func (d *Daemon) fleetTiming(w model.Workspace, now time.Time) timelog.Event {
	_, task, planned := d.st.FleetTaskOf(w.ID)
	e := timelog.Event{T: now, Tab: w.ID, Project: w.ProjectID, Name: w.Name, Branch: w.Branch}
	if w.Lane.Name != "" || w.Lane.Agent != "" || planned {
		out := d.fleetOutcome(w)
		e.Repo = cmp.Or(w.WorktreeRoot, w.RepoRoot, w.Path)
		e.Task = cmp.Or(task.ID, w.ID)
		e.Attempt = max(1, len(out.Drivers))
		e.AgentName = cmp.Or(w.Lane.Agent, out.Agent)
		e.Preset, e.ModelName, e.Effort = w.Lane.Driver, w.Lane.Model, w.Lane.Effort
	}
	return e
}

// fleetPRMilestones returns false for tabs outside the fleet. A stack's
// group PR belongs to the stack even when a worker has that branch open.
func (d *Daemon) fleetPRMilestones(w model.Workspace, old model.PR, same bool, pr model.PR, now time.Time) bool {
	e := d.fleetTiming(w, now)
	if e.Task == "" {
		return false
	}
	owner, task, _ := d.st.FleetTaskOf(w.ID)
	for _, stack := range d.st.Fleet[owner].Stacks {
		if stack.Name == task.Stack && stack.Branch == w.Branch {
			return true
		}
	}
	e.PR = pr.Number
	out := d.fleetOutcome(w)
	if out.FirstPR.IsZero() {
		out.FirstPR = now
		line := e
		line.Kind, line.Start = timelog.PR, out.Started
		d.o.Timing.Add(line)
	}
	switch ci := pr.CI(); {
	case ci == model.CheckFail && pr.Head == "":
		out.UnknownCI = true
	case ci == model.CheckFail && !slices.Contains(out.FailingHeads, pr.Head):
		out.FailingHeads = append(slices.Clone(out.FailingHeads), pr.Head)
		line := e
		line.Kind, line.CI, line.Head = timelog.Checks, string(ci), pr.Head
		d.o.Timing.Add(line)
	case ci == model.CheckPass && same && ci != old.CI():
		line := e
		line.Kind, line.CI = timelog.Checks, string(ci)
		d.o.Timing.Add(line)
	}
	switch {
	case pr.State == model.PRMerged && out.Result != model.PRMerged:
		out.Result = pr.State
		e.Kind = timelog.Merged
		e.FirstTry = !out.Started.IsZero() && len(out.Drivers) == 1 && len(out.FailingHeads) == 0 && !out.UnknownCI
		d.o.Timing.Add(e)
	case pr.State == model.PRClosed && out.Result != model.PRClosed && out.Result != model.PRMerged:
		out.Result = pr.State
		e.Kind = timelog.PRClosed
		d.o.Timing.Add(e)
	case pr.State == model.PROpen && out.Result == model.PRClosed:
		out.Result = ""
	}
	if live := d.workspace(w.ID); live != nil {
		d.storeFleetOutcome(live, out)
	}
	return true
}

// FleetOutcomes returns 30 days of display statistics for repo.
func (d *Daemon) FleetOutcomes(repo string) (timelog.FleetSummary, error) {
	return d.o.Timing.FleetOutcomes(repo, time.Now())
}
