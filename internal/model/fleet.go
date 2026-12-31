package model

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"
)

// FleetMeta records what work a tab runs, even without a fleet plan.
type FleetMeta struct {
	Ticket string `json:",omitempty"`
	Title  string `json:",omitempty"`
	Stack  string `json:",omitempty"`
}

// FleetPlan is an orchestrator's declared work: the stacks its workers'
// branches land in and the tasks it means to run, launched or queued. The
// daemon keeps one per orchestrator tab in State.Fleet.
type FleetPlan struct {
	Stacks []FleetStack      `json:",omitempty"`
	Tasks  []FleetTask       `json:",omitempty"`
	Cast   map[string]string `json:",omitempty"` // agent name -> model id, this cycle's cast
}

// FleetStack is a branch that several tasks' work lands on, and its group
// pull request once there is one.
type FleetStack struct {
	Name   string
	Branch string `json:",omitempty"`
	Base   string `json:",omitempty"` // the branch the stack merges into
	PR     int    `json:",omitempty"` // the group pull request, 0 before it opens
	// Pull is the group pull request as last polled. The daemon fills it
	// in; it is not saved.
	Pull *PR `json:"-"`
}

// WaitUntil is how far a task's dependency must get before the task starts.
type WaitUntil string

const (
	WaitPR     WaitUntil = "pr"     // its pull request is open
	WaitCI     WaitUntil = "ci"     // its checks pass
	WaitMerged WaitUntil = "merged" // its pull request merged; "" means this too
)

// FleetWait is one task another waits for, and until when.
type FleetWait struct {
	Task  string
	Until WaitUntil `json:",omitempty"`
}

// FleetTask is one piece of planned work. A task with no Workspace is
// queued until it lands; launching it, or attaching a tab to it, sets
// Workspace.
type FleetTask struct {
	ID       string      // stable within its plan
	Ticket   string      `json:",omitempty"`
	Title    string      `json:",omitempty"`
	Stack    string      `json:",omitempty"`
	Lane     string      `json:",omitempty"`
	Driver   string      `json:",omitempty"` // the preset asked for
	Stages   []string    `json:",omitempty"` // explicit ordered agent stages
	Branch   string      `json:",omitempty"` // the worker branch
	Onto     string      `json:",omitempty"` // the branch it starts from and diffs against
	WaitsFor []FleetWait `json:",omitempty"`
	Local    bool        `json:",omitempty"` // Lane.Local for its worker
	// Workspace is the worker tab's id once launched, kept after it closes.
	Workspace string        `json:",omitempty"`
	QueuedAt  time.Time     `json:",omitzero"`
	Outcome   *FleetOutcome `json:",omitempty"`
	// Landed is when the default branch got a commit for the ticket of a
	// task no tab ran, or whose tab closed before it finished. The daemon
	// fills it in.
	Landed time.Time `json:",omitzero"`
}

// Queued reports whether t has no tab yet and its work has not landed.
func (t FleetTask) Queued() bool { return t.Workspace == "" && t.Landed.IsZero() }

// Task returns the task with id, or nil.
func (p *FleetPlan) Task(id string) *FleetTask {
	if i := slices.IndexFunc(p.Tasks, func(t FleetTask) bool { return t.ID == id }); i >= 0 {
		return &p.Tasks[i]
	}
	return nil
}

// Clone copies p deeply enough that changing the copy leaves p alone.
func (p FleetPlan) Clone() FleetPlan {
	p.Stacks = slices.Clone(p.Stacks)
	p.Tasks = slices.Clone(p.Tasks)
	p.Cast = maps.Clone(p.Cast)
	for i := range p.Tasks {
		p.Tasks[i].WaitsFor = slices.Clone(p.Tasks[i].WaitsFor)
		p.Tasks[i].Stages = slices.Clone(p.Tasks[i].Stages)
	}
	return p
}

// Validate reports the first problem in p: a stack or task without a name or
// id or with a duplicate one, a task on an unknown stack, a wait on an
// unknown task or with an unknown condition, or a cycle of waits.
func (p FleetPlan) Validate() error {
	stacks := map[string]bool{}
	for _, s := range p.Stacks {
		if s.Name == "" {
			return fmt.Errorf("a stack has no name")
		}
		if stacks[s.Name] {
			return fmt.Errorf("duplicate stack %q", s.Name)
		}
		stacks[s.Name] = true
	}
	tasks := map[string]FleetTask{}
	for _, t := range p.Tasks {
		if t.ID == "" {
			return fmt.Errorf("a task has no id")
		}
		if _, dup := tasks[t.ID]; dup {
			return fmt.Errorf("duplicate task %q", t.ID)
		}
		if t.Stack != "" && !stacks[t.Stack] {
			return fmt.Errorf("task %q: unknown stack %q", t.ID, t.Stack)
		}
		tasks[t.ID] = t
	}
	for _, t := range p.Tasks {
		for _, w := range t.WaitsFor {
			if _, ok := tasks[w.Task]; !ok {
				return fmt.Errorf("task %q waits for unknown task %q", t.ID, w.Task)
			}
			switch w.Until {
			case "", WaitPR, WaitCI, WaitMerged:
			default:
				return fmt.Errorf("task %q: unknown wait condition %q", t.ID, w.Until)
			}
		}
	}
	// Depth-first search; 1 is on the current path, 2 is done.
	mark := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		switch mark[id] {
		case 1:
			return fmt.Errorf("tasks wait for each other in a cycle through %q", id)
		case 2:
			return nil
		}
		mark[id] = 1
		for _, w := range tasks[id].WaitsFor {
			if err := visit(w.Task); err != nil {
				return err
			}
		}
		mark[id] = 2
		return nil
	}
	for _, t := range p.Tasks {
		if err := visit(t.ID); err != nil {
			return err
		}
	}
	return nil
}

// FleetPatch changes part of a plan: stacks and tasks upserted by name and
// id, then the named ones removed.
type FleetPatch struct {
	Stacks       []FleetStack `json:",omitempty"`
	Tasks        []FleetTask  `json:",omitempty"`
	RemoveStacks []string     `json:",omitempty"`
	RemoveTasks  []string     `json:",omitempty"`
}

// Validate reports a stack or task that patch upserts twice, which Apply
// would merge into one without a trace.
func (patch FleetPatch) Validate() error {
	stacks, tasks := map[string]bool{}, map[string]bool{}
	for _, s := range patch.Stacks {
		if stacks[s.Name] {
			return fmt.Errorf("patch upserts stack %q twice", s.Name)
		}
		stacks[s.Name] = true
	}
	for _, t := range patch.Tasks {
		if tasks[t.ID] {
			return fmt.Errorf("patch upserts task %q twice", t.ID)
		}
		tasks[t.ID] = true
	}
	return nil
}

// Apply returns p with patch applied. An upserted task without a Workspace
// keeps the one it had. A stack on the same branch keeps its base and PR
// when the patch omits them.
func (p FleetPlan) Apply(patch FleetPatch) FleetPlan {
	p = p.Clone()
	for _, s := range patch.Stacks {
		if i := slices.IndexFunc(p.Stacks, func(o FleetStack) bool { return o.Name == s.Name }); i >= 0 {
			if old := p.Stacks[i]; old.Branch == s.Branch {
				s.PR = cmp.Or(s.PR, old.PR)
				s.Base = cmp.Or(s.Base, old.Base)
				if s.PR == old.PR {
					s.Pull = old.Pull
				}
			}
			p.Stacks[i] = s
		} else {
			p.Stacks = append(p.Stacks, s)
		}
	}
	for _, t := range patch.Tasks {
		t.WaitsFor = slices.Clone(t.WaitsFor)
		t.Stages = slices.Clone(t.Stages)
		if old := p.Task(t.ID); old != nil {
			if t.Workspace == "" {
				t.Workspace = old.Workspace
			}
			if t.QueuedAt.IsZero() {
				t.QueuedAt = old.QueuedAt
			}
			*old = t
		} else {
			p.Tasks = append(p.Tasks, t)
		}
	}
	p.Stacks = slices.DeleteFunc(p.Stacks, func(s FleetStack) bool { return slices.Contains(patch.RemoveStacks, s.Name) })
	p.Tasks = slices.DeleteFunc(p.Tasks, func(t FleetTask) bool { return slices.Contains(patch.RemoveTasks, t.ID) })
	return p
}

var ticketRe = regexp.MustCompile(`[A-Z][A-Z0-9]+-[0-9]+`)

// ParseTicket returns the first ticket id such as "ENG-3564" in s, or "".
func ParseTicket(s string) string { return ticketRe.FindString(s) }

// FleetTaskOf returns the task tab id is linked to and the orchestrator
// whose plan holds it.
func (s State) FleetTaskOf(id string) (owner string, t FleetTask, ok bool) {
	for o, p := range s.Fleet {
		if i := slices.IndexFunc(p.Tasks, func(t FleetTask) bool { return t.Workspace == id }); i >= 0 {
			return o, p.Tasks[i], true
		}
	}
	return "", FleetTask{}, false
}

// Ticket is w's ticket id: its fleet task's, else one parsed from its name,
// else from its branch; "" when none.
func (s State) Ticket(w Workspace) string {
	if _, t, ok := s.FleetTaskOf(w.ID); ok && t.Ticket != "" {
		return t.Ticket
	}
	if w.FleetMeta.Ticket != "" {
		return w.FleetMeta.Ticket
	}
	if t := ParseTicket(w.Name); t != "" {
		return t
	}
	return ParseTicket(w.Branch)
}
