package daemon

import (
	"maps"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
)

// workerClock is transient: a restart starts a fresh delay. Guarded by d.mu.
type workerClock struct {
	since time.Time
	turn  time.Time
	turns uint64
}

// touchWorker restarts a tab's clock on focus or input. Callers hold d.mu.
func (d *Daemon) touchWorker(pane string) {
	for _, p := range d.st.Panes {
		if p.ID == pane {
			delete(d.doneWorkers, p.WorkspaceID)
			return
		}
	}
}

// finishedWorker also checks pending input and background work, which can
// outlive a Stop hook. Callers hold d.mu.
func (d *Daemon) finishedWorker(st model.State, w model.Workspace) bool {
	if !st.FinishedWorker(w) {
		return false
	}
	for _, p := range st.Panes {
		if p.WorkspaceID != w.ID {
			continue
		}
		if d.live.background[p.ID] || len(d.mail.queue[p.ID]) > 0 || len(d.inputs[p.ID]) > 0 {
			return false
		}
		if i := d.activityIndex(p.ID); i >= 0 && d.mail.typed[p.ID].After(d.st.Activities[i].UpdatedAt) {
			return false
		}
	}
	return true
}

// checkDoneWorkers runs on the liveness tick. A focused tab waits until
// focus leaves before its uninterrupted delay can start.
func (d *Daemon) checkDoneWorkers(now time.Time) {
	d.mu.Lock()
	after := config.DefaultCloseDoneWorkers
	if d.o.CloseDoneWorkers != nil {
		after = d.o.CloseDoneWorkers()
	}
	if after <= 0 || d.closing || d.frozen {
		d.doneWorkers = nil
		d.mu.Unlock()
		return
	}
	st := d.st
	st.Panes = slices.Clone(st.Panes)
	st.Activities = d.attended()
	next := map[string]workerClock{}
	var closing []Pane
	for _, w := range slices.Clone(st.Workspaces) {
		if d.workspace(w.ID) == nil || !d.finishedWorker(st, w) { // closed with its parent
			continue
		}
		focused := false
		var turn time.Time
		var turns uint64
		for _, p := range st.Panes {
			if p.WorkspaceID == w.ID {
				focused = focused || d.shownFocused(p.ID)
				turns += d.turnCount[p.ID]
			}
		}
		for _, a := range st.TabShared(st.Activities) {
			if a.WorkspaceID == w.ID && a.UpdatedAt.After(turn) {
				turn = a.UpdatedAt
			}
		}
		if focused {
			continue
		}
		clock, ok := d.doneWorkers[w.ID]
		if !ok || !clock.turn.Equal(turn) || clock.turns != turns {
			clock = workerClock{since: now, turn: turn, turns: turns}
		}
		if now.Sub(clock.since) < after {
			next[w.ID] = clock
			continue
		}
		closing = append(closing, d.removeWorkspace(w.ID)...)
	}
	d.doneWorkers = next
	if len(closing) > 0 {
		d.changed()
	}
	d.mu.Unlock()
	closeAll(closing)
}

// closeDoneWorkers rechecks the parent's workers under the lock, so a new
// turn or PR since the menu opened keeps its tab. The workers' own workers
// count, as they hang under parent in the sidebar.
func (d *Daemon) closeDoneWorkers(parent string) error {
	d.mu.Lock()
	st := d.st
	st.Panes = slices.Clone(st.Panes)
	st.Activities = d.attended()
	var closing []Pane
	for _, w := range slices.Clone(st.Workspaces) {
		if (w.Parent == parent || st.Root(w) == parent) && d.workspace(w.ID) != nil && d.finishedWorker(st, w) {
			closing = append(closing, d.removeWorkspace(w.ID)...)
		}
	}
	if len(closing) > 0 {
		d.changed()
	}
	d.mu.Unlock()
	closeAll(closing)
	return nil
}

// closeFinishedWorkers closes tab id's finished workers, and theirs, as it
// closes, keeping their replies, so none stays open without its parent.
// A focused one stays, as checkDoneWorkers leaves it. Callers hold d.mu.
func (d *Daemon) closeFinishedWorkers(id string) []Pane {
	if !slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.Parent == id }) {
		return nil
	}
	st := d.st
	st.Panes = slices.Clone(st.Panes)
	st.Activities = d.attended()
	var out []Pane
	for _, w := range slices.Clone(st.Workspaces) {
		if w.Parent != id || w.RemoteParent || d.workspace(w.ID) == nil || !d.finishedWorker(st, w) {
			continue
		}
		if slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.WorkspaceID == w.ID && d.shownFocused(p.ID) }) {
			continue
		}
		out = append(out, d.removeWorkspace(w.ID)...)
	}
	return out
}

// keepWorkerResult preserves replies alongside the existing bounded closed
// tab history. Only metadata goes to clients; replies stay in the daemon.
// Callers hold d.mu, before the panes are dropped.
func (d *Daemon) keepWorkerResult(c *model.ClosedTab, panes []model.Pane) {
	if !d.finishedWorker(d.st, c.Tab) {
		return
	}
	c.FinishedWorker = true
	if !model.IsAgent(c.Pane.Provider) {
		if agents := d.st.AgentPanes(c.Tab); len(agents) > 0 {
			c.Pane = d.liveCwd(agents[0].Pane)
			c.Pane.History = nil
		}
	}
	if d.workerReplies == nil {
		d.workerReplies = map[string]map[string]string{}
	}
	replies := map[string]string{}
	for _, p := range panes {
		reply, ok := d.replies[p.ID]
		if !ok {
			reply, ok = d.keepScreenReply(p.ID)
		}
		if ok {
			replies[p.ID] = reply
		}
	}
	d.workerReplies[c.ID] = replies
}

// keepScreenReply keeps pane's screen as its reply when its agent has no
// final-message hook: the same bounded, redacted text that read --screen
// could read before closing. The screen of any other agent is no report, as
// after a restart, which loses the reply: that one is gone. Callers hold d.mu.
func (d *Daemon) keepScreenReply(pane string) (string, bool) {
	h := d.panes[pane]
	reports := slices.ContainsFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane && agent.ReportsFinal(p.Provider) })
	if i := d.activityIndex(pane); i >= 0 {
		reports = reports || agent.ReportsFinal(d.st.Activities[i].Provider)
	}
	if h == nil || reports {
		return "", false
	}
	d.keepReply(pane, screenText(h.Snapshot()))
	return d.replies[pane], true
}

// replyGone reports whether pane, which is not open, was a closed tab's or
// an earlier stage's, so it may have had a reply. Callers hold d.mu.
func (d *Daemon) replyGone(pane string) bool {
	stage := func(w model.Workspace) bool {
		return slices.ContainsFunc(w.Lane.Stages, func(s model.StageStep) bool { return s.Pane == pane })
	}
	return slices.ContainsFunc(d.st.Workspaces, stage) ||
		slices.ContainsFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.Pane.ID == pane || stage(c.Tab) })
}

// keepStageReply preserves a handed-off stage pane's last reply under its live
// workspace id until the tab closes and moves its replies onto the closed record.
// Callers hold d.mu, before the old pane is dropped.
func (d *Daemon) keepStageReply(wsID, paneID, fallback string) {
	reply, ok := d.replies[paneID]
	if !ok {
		if fallback != "" {
			d.keepReply(paneID, fallback)
			reply, ok = d.replies[paneID]
		} else {
			reply, ok = d.keepScreenReply(paneID)
		}
	}
	if !ok {
		return
	}
	if d.workerReplies == nil {
		d.workerReplies = map[string]map[string]string{}
	}
	if d.workerReplies[wsID] == nil {
		d.workerReplies[wsID] = map[string]string{}
	}
	d.workerReplies[wsID][paneID] = reply
}

// moveStageReplies transfers any retained stage replies from a closing tab onto
// its closed-tab record so closed history bounds their lifetime. Callers hold d.mu.
func (d *Daemon) moveStageReplies(wsID, closedID string) {
	kept := d.workerReplies[wsID]
	if len(kept) == 0 {
		return
	}
	delete(d.workerReplies, wsID)
	if d.workerReplies[closedID] == nil {
		d.workerReplies[closedID] = kept
		return
	}
	maps.Copy(d.workerReplies[closedID], kept)
}

func (d *Daemon) pruneWorkerReplies() {
	for id := range d.workerReplies {
		if d.workspace(id) != nil {
			continue
		}
		if !slices.ContainsFunc(d.st.Closed, func(c model.ClosedTab) bool { return c.ID == id }) {
			delete(d.workerReplies, id)
		}
	}
}
