package daemon

import "github.com/quanticstudios/pitwall/internal/errlog"

// logError keeps the tab identity even after the tab closes. Callers hold d.mu.
func (d *Daemon) logError(tab string, e errlog.Event) {
	e.Tab = tab
	// A refusal is found after it happened, maybe in an earlier turn.
	if t := d.turns.Started(e.Pane); !e.T.Before(t) {
		e.Turn = t
	}
	if w := d.workspace(tab); w != nil {
		e.Name, e.Branch = w.Name, w.Branch
	}
	d.o.Errors.Add(e)
}
