package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/store"
)

// maxConflictFiles bounds the files one pair names in a warning.
const maxConflictFiles = 10

// toldConflict is a file whose conflict between workers A and B, tab ids in
// order, orchestrator tab Owner was told about.
type toldConflict struct{ Owner, A, B, File string }

func newToldConflict(owner, a, b, file string) toldConflict {
	return toldConflict{owner, min(a, b), max(a, b), file}
}

// conflictsTold is what orchestrators were told, in Options.FleetConflicts.
// Daemon.mu guards it.
type conflictsTold struct {
	files map[toldConflict]bool
	dirty bool // files has changes the file on disk lacks
}

func (c *conflictsTold) open(path string) {
	c.files = map[toldConflict]bool{}
	if path == "" {
		return
	}
	var told []toldConflict
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(b, &told)
	}
	if err != nil {
		log.Printf("fleet conflicts: %v; orchestrators may hear of a conflict again", err)
	}
	for _, k := range told {
		c.files[k] = true
	}
}

// repoint makes what was told about tab old true of tab id, which reopened
// it.
func (c *conflictsTold) repoint(old, id string) {
	is := func(tab string) string {
		if tab == old {
			return id
		}
		return tab
	}
	for k := range c.files {
		if n := newToldConflict(is(k.Owner), is(k.A), is(k.B), k.File); n != k {
			delete(c.files, k)
			c.files[n] = true
			c.dirty = true
		}
	}
}

// warnConflicts sends each orchestrator one line about its workers whose
// commits would conflict in files it was not told about, pull request or
// not. It reads the last scan's State.Overlaps and runs no git, so it runs
// at every scan: a line that could not go out goes out at a later one.
// Callers hold d.radar.scan.
func (d *Daemon) warnConflicts() {
	s, on := d.fleetOn()
	type warning struct {
		note
		says []string
		keys []toldConflict
	}
	var owners []string
	warns := map[string]*warning{}
	d.mu.Lock()
	var pairs []fleet.Overlap
	if on {
		pairs = fleet.Overlaps(d.st)
	}
	for _, o := range pairs {
		a, b := o.Workers[0], o.Workers[1]
		// why: a squash-merged branch conflicts with every branch that took
		// its changes from the default branch since.
		if d.workerMerged(a.Tab) || d.workerMerged(b.Tab) {
			continue
		}
		var files []string
		var keys []toldConflict
		for _, f := range o.Conflicts {
			if k := newToldConflict(o.Owner, a.Tab, b.Tab, f); !d.conflicts.files[k] && !s.Fleet.ExcludesConflict(f) {
				files, keys = append(files, f), append(keys, k)
			}
		}
		lead := d.workspace(o.Owner)
		if len(files) == 0 || lead == nil {
			continue
		}
		// Not agentPane: a tab the user opened these from may be a shell.
		agents := d.st.AgentPanes(*lead)
		i := slices.IndexFunc(agents, func(p model.AgentPane) bool { return !p.Pane.Exited })
		if i < 0 {
			continue
		}
		w := warns[o.Owner]
		if w == nil {
			w = &warning{note: note{pane: agents[i].Pane.ID, kind: model.FleetNudge}}
			warns[o.Owner] = w
			owners = append(owners, o.Owner)
		}
		what := strings.Join(files[:min(len(files), maxConflictFiles)], ", ")
		if n := len(files) - maxConflictFiles; n > 0 {
			what += fmt.Sprintf(" and %d more (pitwall fleet ls)", n)
		}
		w.says = append(w.says, fmt.Sprintf("%s and %s would conflict in %s", d.conflictWorker(a), d.conflictWorker(b), what))
		w.keys = append(w.keys, keys...)
	}
	d.mu.Unlock()

	for _, id := range owners {
		w := warns[id]
		do := "Stack one branch on the other, or give one worker the file."
		switch {
		case len(w.says) > 1:
			do = "For each pair, stack one branch on the other, or give one worker the files."
		case len(w.keys) > 1:
			do = "Stack one branch on the other, or give one worker the files."
		}
		// Fields: a file's name can hold a line break.
		w.text = strings.Join(strings.Fields("pitwall: "+strings.Join(w.says, "; ")+". "+do), " ")
		if err := d.sendNote(w.note); err != nil {
			log.Printf("fleet: pane %s: %q", w.pane, err)
			continue
		}
		d.mu.Lock()
		for _, k := range w.keys {
			d.conflicts.files[k] = true
		}
		d.conflicts.dirty = true
		d.mu.Unlock()
	}
	d.saveConflicts()
}

// workerMerged reports whether tab id's pull request merged. A fleet
// worker's saved outcome says so before the first poll after a restart.
// Callers hold d.mu.
func (d *Daemon) workerMerged(id string) bool {
	return d.st.PRs[id].State == model.PRMerged || d.fleetOutcome(*d.workspace(id)).Result == model.PRMerged
}

// conflictWorker is "worker #4.1 fix-login (FEAT-12)". Callers hold d.mu.
func (d *Daemon) conflictWorker(o fleet.OverlapWorker) string {
	w := d.workspace(o.Tab)
	s := "worker " + d.workerName(*w, d.agentPane(*w))
	if o.Ticket != "" {
		s += " (" + o.Ticket + ")"
	}
	return s
}

// saveConflicts writes what changed since the last save, without the tabs
// that are gone for good.
func (d *Daemon) saveConflicts() {
	d.mu.Lock()
	if !d.conflicts.dirty || d.o.FleetConflicts == "" {
		d.mu.Unlock()
		return
	}
	known := map[string]bool{}
	for _, w := range d.st.Workspaces {
		known[w.ID] = true
	}
	for _, c := range d.st.Closed {
		known[c.Tab.ID] = true
	}
	told := []toldConflict{}
	for k := range d.conflicts.files {
		if known[k.Owner] && known[k.A] && known[k.B] {
			told = append(told, k)
		} else {
			delete(d.conflicts.files, k)
		}
	}
	d.conflicts.dirty = false
	d.mu.Unlock()
	slices.SortFunc(told, func(a, b toldConflict) int {
		return slices.Compare([]string{a.Owner, a.A, a.B, a.File}, []string{b.Owner, b.A, b.B, b.File})
	})
	b, err := json.Marshal(told)
	if err == nil {
		err = store.WriteAtomic(d.o.FleetConflicts, b)
	}
	if err != nil {
		log.Printf("fleet conflicts: %v", err)
		d.mu.Lock()
		d.conflicts.dirty = true
		d.mu.Unlock()
	}
}
