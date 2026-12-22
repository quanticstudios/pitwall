package daemon

import (
	"cmp"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/web"
)

// What a finished stage leaves for the next one: its whole report, in a file
// of Options.StageReports the next prompt names when it has to cut it, and
// the messages that still waited for it, at the end of that prompt. The file
// work happens without d.mu.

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

// keepReport saves reply, a turn that stage pane ended with, and returns it with
// its file. With earlier, it follows the report kept before: a held stage gave
// its findings there. Callers do not hold d.mu.
func (d *Daemon) keepReport(pane, reply string, earlier bool) (report, file string) {
	if earlier {
		if before, _ := d.savedReport(pane); before != "" {
			reply = before + "\n\n" + reply
		}
	}
	return reply, d.saveReport(pane, reply)
}

// boundIn is bound with a mark that also names file, which has all of s.
func boundIn(s string, n int, file string) string {
	if len(s) <= n || file == "" {
		return bound(s, n)
	}
	head := strings.ToValidUTF8(s[:n], "")
	return fmt.Sprintf("%s\n[pitwall cut the last %d of %d bytes. The full text is in %s, so read the rest there.]", head, len(s)-len(head), len(s), file)
}

// startedPane is the pane pitwall started for w's running stage, the zero Pane
// when that left the tab or, after a daemon restart, is not known. Callers
// hold d.mu.
func (d *Daemon) startedPane(w model.Workspace) model.Pane {
	if i := w.Lane.StageIndex; i >= 0 && i < len(w.Lane.Stages) && w.Lane.Stages[i].Pane != "" {
		if j := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == w.Lane.Stages[i].Pane && p.WorkspaceID == w.ID }); j >= 0 {
			return d.st.Panes[j]
		}
	}
	return model.Pane{}
}

// activeStage is the tab whose running stage pane p is, nil when p is none or
// its stage already waits for a sign-off or a hand-off. Only the pane pitwall
// started for the stage is it. lost is for the tab's agent when that pane is
// gone or not known: it can be a split, so it must not end the stage. Callers
// hold d.mu.
func (d *Daemon) activeStage(p model.Pane) (w *model.Workspace, lost bool) {
	if _, isReview := d.reviews[p.ID]; isReview {
		return nil, false
	}
	w = d.workspace(p.WorkspaceID)
	if w == nil || w.Lane.StageIndex < 0 || w.Lane.StageIndex >= len(w.Lane.Stages) ||
		w.Lane.SignOff != nil || w.Lane.PendingAdvance != nil || d.stageAdvancing[w.ID] {
		return nil, false
	}
	own := d.startedPane(*w)
	lost = own.ID == "" || own.Exited
	if !lost && own.ID != p.ID || lost && d.agentPane(*w) != p.ID {
		return nil, false
	}
	return w, lost
}

// handingOff is why messages for pane wait although its agent may be ready:
// its stage is being replaced, and the next one's prompt gets them. Callers
// hold d.mu.
func (d *Daemon) handingOff(pane string) string {
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane })
	if i < 0 {
		return ""
	}
	if w := d.workspace(d.st.Panes[i].WorkspaceID); w != nil && (w.Lane.PendingAdvance != nil || d.stageAdvancing[w.ID]) && d.stagePaneLocked(*w) == pane {
		return "the worker is being handed to its next stage"
	}
	return ""
}

// maxFirstPrompt is how many bytes a first prompt may have with the messages
// in it: Linux takes 128 KiB in one argument.
const maxFirstPrompt = 120 << 10

// withMail is cmd with the messages that wait for pane at the end of its
// prompt, its last argument, for the agent that replaces the one there; role
// is what that one ran as. in went along, and out could not: it has an image,
// or the prompt would be too long. The queue stays as it is until
// replacePane. Callers hold d.mu.
func (d *Daemon) withMail(pane, role string, cmd []string) (with []string, in, out []letter) {
	var all []letter
	cq := d.mail.chat[pane]
	if cq != nil {
		for _, r := range cq.sending { // why: typed or not, it went to the agent that goes away
			all = append(all, r.l)
		}
	}
	all = append(all, d.mail.queue[pane]...)
	if cq != nil {
		for _, r := range cq.rows {
			if !cq.live(r) { // a live one is in the queue
				all = append(all, r.l)
			}
		}
	}
	with = slices.Clone(cmd)
	last := len(with) - 1
	for _, l := range all {
		if l.text == restartLine {
			continue // it was for the old agent's session
		}
		was := with[last]
		text := was
		if len(in) == 0 {
			text += fmt.Sprintf("\n\nMessages that waited for the %s you replace. They are for you now:", cmp.Or(role, "agent"))
		}
		who := d.header(l.from)
		switch {
		case l.window || l.phone != 0 || l.chat != "":
			who = "[pitwall: message from the user]"
		case l.plain:
			who = "[pitwall: message from pitwall]"
		}
		text += "\n\n" + who
		for _, part := range append([]string{l.text}, l.quoted...) {
			text += "\n" + remote.Clean(part)
		}
		with[last] = text
		if len(l.images) > 0 || len(text) > maxFirstPrompt || argvLimit > 0 && windowsArgv(with) > argvLimit {
			with[last] = was
			out = append(out, l)
			continue
		}
		in = append(in, l)
	}
	return with, in, out
}

// replacePane removes pane from, whose place pane to took with the messages
// in, as withMail gave them: those are delivered, and out is dropped. It
// returns the closed handles, and done, which callers run once they let go of
// d.mu: it tells the agents that sent out, and saves the state. Until then the
// queue file keeps the messages, so a crash can repeat one but not lose it.
// Callers hold d.mu.
func (d *Daemon) replacePane(from, to string, in, out []letter) (closing []Pane, done func()) {
	if len(in)+len(out) == 0 {
		return d.removePane(from), func() {}
	}
	if d.o.Queues != "" {
		if d.mail.handed == nil {
			d.mail.handed = map[string]savedQueue{}
		}
		d.mail.handed[from] = d.savedQueues()[from]
	}
	var seq uint64
	none := 0
	for _, l := range in {
		if l.fleet.ID != "" {
			l.fleet.To = d.fleetActor(to)
		}
		d.fleetJournal.add(l.fleet, model.FleetDelivered)
		notifyLetter(l.notify, sendOutcome{delivered: true})
		d.emitEventLocked(web.ControlEvent{Event: "queued.sent", At: time.Now().UTC(), Pane: from, From: l.from, Queued: &none})
		seq = max(seq, l.seq)
	}
	var notes []note
	for _, l := range out {
		i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == l.from })
		if i >= 0 && !d.st.Panes[i].Exited && model.IsAgent(d.paneProvider(l.from)) {
			notes = append(notes, note{pane: l.from, kind: model.FleetEscalation, text: fmt.Sprintf("pitwall: your message to @%s was not delivered: @%s replaced that agent, and its first prompt had no room for it. It began: %q", from, to, cut(l.text, reportLineCut))})
		}
	}
	delete(d.mail.chat, from)
	d.mail.queue[from] = out // removePane drops them, with their events
	closing = d.removePane(from)
	if seq > 0 {
		d.mail.delivered[from] = seq // the window asks by the pane it sent to
	}
	if n := len(out); n > 0 {
		d.st.Notice = fmt.Sprintf("Messages not delivered: %d. The next agent's first prompt cannot take images or that much text", n)
	}
	log.Printf("pane %s: %d queued message(s) went into the first prompt of pane %s, which replaces it; %d could not", from, len(in), to, len(out))
	return closing, func() {
		d.sendNotes(notes)
		if d.o.Queues == "" || d.saveState(false) != nil {
			return
		}
		d.mu.Lock()
		delete(d.mail.handed, from)
		d.queuesChanged()
		d.mu.Unlock()
	}
}
