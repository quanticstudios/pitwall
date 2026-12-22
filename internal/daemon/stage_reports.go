package daemon

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/store"
)

// What a finished stage leaves for the next one: its whole report, in a file
// of Options.StageReports the next prompt names when it has to cut it, and
// the messages that still waited for it.

// reportFile is the file that keeps the report named name, such as a pane's
// id, or "" when the daemon keeps none.
func (d *Daemon) reportFile(name string) string {
	if d.o.StageReports == "" {
		return ""
	}
	return filepath.Join(d.o.StageReports, name+".md")
}

// saveReport writes text, redacted, to name's file and returns its path, ""
// when it is not there. Files older than the closed-tab history go.
func (d *Daemon) saveReport(name, text string) string {
	file := d.reportFile(name)
	if file == "" {
		return ""
	}
	if err := store.WriteAtomic(file, []byte(logs.Redact(text)+"\n")); err != nil {
		log.Printf("stage report: %q", err)
		os.Remove(file) // why: an earlier turn's report must not pass for this one
		return ""
	}
	files, _ := os.ReadDir(d.o.StageReports)
	for _, f := range files {
		if fi, err := f.Info(); err == nil && time.Since(fi.ModTime()) > model.ClosedDays*24*time.Hour {
			os.Remove(filepath.Join(d.o.StageReports, f.Name()))
		}
	}
	return file
}

// savedReport is the text of name's file and its path, "" for none.
func (d *Daemon) savedReport(name string) (text, file string) {
	file = d.reportFile(name)
	if file == "" {
		return "", ""
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", ""
	}
	return strings.TrimSpace(string(b)), file
}

// boundIn is bound with a mark that also names file, which has all of s.
func boundIn(s string, n int, file string) string {
	if len(s) <= n || file == "" {
		return bound(s, n)
	}
	head := strings.ToValidUTF8(s[:n], "")
	return fmt.Sprintf("%s\n[pitwall cut the last %d of %d bytes. The full text is in %s, so read the rest there.]", head, len(s)-len(head), len(s), file)
}

// activeStage is the tab whose running stage pane p is, nil when p is none or
// its stage already waits for a sign-off or a hand-off. Callers hold d.mu.
func (d *Daemon) activeStage(p model.Pane) *model.Workspace {
	if _, isReview := d.reviews[p.ID]; isReview {
		return nil
	}
	w := d.workspace(p.WorkspaceID)
	if w == nil || w.Lane.StageIndex < 0 || w.Lane.StageIndex >= len(w.Lane.Stages) ||
		w.Lane.SignOff != nil || w.Lane.PendingAdvance != nil || d.stageAdvancing[w.ID] || d.agentPane(*w) != p.ID {
		return nil
	}
	return w
}

// handingOff is why messages for pane wait although its agent may be ready:
// its stage is being replaced, so they go to the next one, or it is the next
// one and its first turn has not started. Callers hold d.mu.
func (d *Daemon) handingOff(pane string) string {
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane })
	if i < 0 {
		return ""
	}
	if w := d.workspace(d.st.Panes[i].WorkspaceID); w != nil && (w.Lane.PendingAdvance != nil || d.stageAdvancing[w.ID]) && d.stagePaneLocked(*w) == pane {
		return "the worker is being handed to its next stage"
	}
	if !slices.ContainsFunc(d.mail.queue[pane], func(l letter) bool { return l.was != "" }) {
		return ""
	}
	if a := d.activityIndex(pane); a >= 0 && d.st.Activities[a].State != "" && d.st.Activities[a].Provider != model.ProviderTerminal {
		return ""
	}
	if time.Since(d.mail.typed[pane]) >= stageStartWait {
		return "" // why: an agent that never reports is judged as any other, so its sender hears
	}
	return "the agent that took over is starting"
}

// stageStartWait is how long messages wait for the first turn of the agent
// they were moved to.
const stageStartWait = 2 * time.Minute

// moveMail gives the messages that wait for pane from to pane to, whose agent
// takes its place; role is what the old one ran as. Callers hold d.mu, before
// from is removed, which drops what is left.
func (d *Daemon) moveMail(from, to, role string) {
	cq := d.mail.chat[from]
	if len(d.mail.queue[from]) == 0 && cq == nil {
		return
	}
	prov := d.paneProvider(to)
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == to }); prov == "" && i >= 0 && len(d.st.Panes[i].Cmd) > 0 {
		prov = agent.Identify("", d.st.Panes[i].Cmd[0])
	}
	if role == "" {
		role = "agent"
	}
	move := func(l letter) letter {
		if l.was == "" {
			l.was = "the previous " + role
		}
		if l.owner != "" {
			l.owner = prov
		}
		l.restored, l.miss = false, 0
		return l
	}
	var q []letter
	for _, l := range d.mail.queue[from] {
		if l.chat != "" || l.text == restartLine {
			continue // chatSync queues the chat's below; restartLine was for the old session
		}
		l = move(l)
		if l.fleet.ID != "" {
			l.fleet.To = d.fleetActor(to)
			d.fleetJournal.add(l.fleet, model.FleetQueued)
		}
		if l.from != "" {
			d.mail.sent[to]++
		}
		q = append(q, l)
	}
	delete(d.mail.queue, from)
	d.mail.typed[to] = time.Now()
	if len(q) > 0 {
		d.mail.queue[to] = q
		d.wake(to, sendLook.get())
	}
	if cq != nil {
		delete(d.mail.chat, from)
		for i := range cq.sending {
			cq.sending[i].in.Error = mayHaveSent
		}
		cq.rows, cq.sending = append(cq.sending, cq.rows...), nil
		for i := range cq.rows {
			cq.rows[i].l = move(cq.rows[i].l)
		}
		d.mail.chat[to] = cq
		d.chatSync(to)
	}
	d.queuesChanged()
	log.Printf("pane %s: moved %d queued message(s) to pane %s, which replaces it", from, len(d.mail.queue[to]), to)
}

// tellSender queues a line for the agent that sent l, which never reached
// pane to. A sender that waits (pitwall send --wait) gets the error itself.
// Callers hold d.mu.
func (d *Daemon) tellSender(l letter, to, why string) {
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == l.from })
	if l.from == "" || l.notify != nil || d.closing || i < 0 || d.st.Panes[i].Exited || !model.IsAgent(d.paneProvider(l.from)) {
		return
	}
	text := fmt.Sprintf("pitwall: your message to @%s was not delivered: %s. It began: %q", to, why, cut(l.text, reportLineCut))
	n := letter{text: text, plain: true, fleet: d.newFleetMessage(model.FleetActor{Kind: model.FleetPitwall}, l.from, model.FleetSend, text)}
	_, n.restored = d.resumed[l.from]
	n.restored = n.restored || d.isRestoring(l.from)
	d.mail.queue[l.from] = append(d.mail.queue[l.from], n)
	d.fleetJournal.add(n.fleet, model.FleetQueued)
	d.queuesChanged()
	if !d.waitsToWake(l.from) && !d.isRestoring(l.from) {
		d.wake(l.from, 0)
	}
}
