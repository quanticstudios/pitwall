package daemon

import "time"

// repeatAfter is how many failed calls in a row, with one errlog.Signature,
// flag a working pane as repeating an error.
const repeatAfter = 5

// repeatRun is a pane's latest failed calls in a row that share one
// signature. Guarded by d.mu.
type repeatRun struct {
	sig string
	n   int
	// since is when the latest run was last ended by a call that worked or
	// the user: a refusal from before it, found late, is not part of a new one.
	since time.Time
	last  time.Time // when the run's latest call failed
}

// noteFailure counts a call of pane that failed at at with signature sig:
// one more in the run when sig matches, else a new run. Callers hold d.mu.
func (d *Daemon) noteFailure(pane, sig string, at time.Time) {
	r := d.repeats[pane]
	shown := r.n >= repeatAfter
	if r.sig != sig {
		r = repeatRun{sig: sig, since: r.since}
	}
	r.n++
	if at.After(r.last) {
		r.last = at
	}
	if d.repeats == nil {
		d.repeats = map[string]repeatRun{}
	}
	d.repeats[pane] = r
	if shown || r.n >= repeatAfter {
		d.changed() // the count on the row moves
	}
}

// noteRefusal counts a call of pane that a hook refused at at, as
// noteFailure does, unless the run it belonged to is over by now: ended, or
// followed by another error. Callers hold d.mu.
func (d *Daemon) noteRefusal(pane, sig string, at time.Time) {
	r := d.repeats[pane]
	if !inTurn(at, d.turns.Started(pane)) || at.Before(r.since.Truncate(time.Millisecond)) ||
		r.sig != sig && at.Before(r.last.Truncate(time.Millisecond)) {
		return
	}
	d.noteFailure(pane, sig, at)
}

// dropRepeat ends pane's run: a call succeeded, the turn ended or the user
// typed. Callers hold d.mu.
func (d *Daemon) dropRepeat(pane string) {
	if d.repeats[pane].n >= repeatAfter {
		d.changed()
	}
	if d.repeats == nil {
		d.repeats = map[string]repeatRun{}
	}
	d.repeats[pane] = repeatRun{since: time.Now()}
}
