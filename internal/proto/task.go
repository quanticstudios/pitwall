package proto

import (
	"encoding/gob"

	"github.com/quanticstudios/pitwall/internal/model"
)

// ScheduleLevel is the first daemon level that honors task schedules.
const ScheduleLevel = 38

// TaskWorktreeLevel is the first daemon level that honors disposable task worktrees.
const TaskWorktreeLevel = 71

// NewTask starts Task in a tab of its own, or with Queue adds it last to
// its session's queue (model.State.Tasks). The daemon gives it its ID,
// its SessionID when "" (FromPane's session, else the most recently used
// one) and its GroupID when "" (the group whose folder holds Dir).
type NewTask struct {
	Task     model.Task
	Queue    bool
	FromPane string
}

// DropTask takes task ID out of its queue, and with Start starts it now.
type DropTask struct {
	ID    string
	Start bool
}

type TriggerAutomation struct{ Name string }

func init() {
	Messages = append(Messages, NewTask{}, DropTask{}, TriggerAutomation{})
	gob.Register(NewTask{}) // as in appearance.go
	gob.Register(DropTask{})
	gob.Register(TriggerAutomation{})
}
