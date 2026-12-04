package daemon

import (
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
)

func (d *Daemon) phoneFleetMessages(after remote.FleetCursor, workspace string, limit int) ([]model.FleetMessage, error) {
	return d.fleetMessagesAfter(model.FleetMessage{At: after.At, Seq: after.Seq, ID: after.ID}, "", workspace, limit, false)
}

func (d *Daemon) watchFleetMessages() (<-chan model.FleetMessage, func()) {
	ch := make(chan model.FleetMessage, 64)
	d.mu.Lock()
	if d.fleetJournal.watchers == nil {
		d.fleetJournal.watchers = make(map[chan model.FleetMessage]struct{})
	}
	d.fleetJournal.watchers[ch] = struct{}{}
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.fleetJournal.watchers, ch)
		d.mu.Unlock()
	}
}

// publish never waits for a phone. A full stream reconnects and can read
// the missed messages from the journal.
func (j *fleetJournal) publish(m model.FleetMessage) {
	for ch := range j.watchers {
		select {
		case ch <- m:
		default:
			delete(j.watchers, ch)
			close(ch)
		}
	}
}
