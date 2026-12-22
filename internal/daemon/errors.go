package daemon

import (
	"time"

	"github.com/quanticstudios/pitwall/internal/errlog"
)

// logError keeps the tab identity even after the tab closes, and e in the
// running turn when it happened in it. Callers hold d.mu.
func (d *Daemon) logError(tab string, e errlog.Event) {
	e.Tab = tab
	if t := d.turns.Started(e.Pane); inTurn(e.T, t) {
		e.Turn = t
	}
	if w := d.workspace(tab); w != nil {
		e.Name, e.Branch = w.Name, w.Branch
	}
	d.o.Errors.Add(e)
}

// inTurn reports whether at is in the turn that started at turn, or after
// it. A session file's times are in whole milliseconds, so turn's are too.
func inTurn(at, turn time.Time) bool {
	return !turn.IsZero() && !at.Before(turn.Truncate(time.Millisecond))
}
