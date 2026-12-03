package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
)

const fleetRecentLimit = 256

// fleetJournal holds the newest messages for each orchestrator under d.mu.
// Disk reads and rotation share a lock that the send path never takes.
type fleetJournal struct {
	path     string
	recent   map[string][]model.FleetMessage
	now      func() time.Time
	seq      uint64
	disk     sync.Mutex
	writer   *logs.Writer
	watchers map[chan model.FleetMessage]struct{}
}

type fleetLogFile struct {
	*logs.Rotating
	mu *sync.Mutex
}

func (f fleetLogFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Rotating.Write(p)
}

func (j *fleetJournal) open(path string) {
	if path == "" {
		return
	}
	j.path = path
	j.now = time.Now
	j.recent = make(map[string][]model.FleetMessage)
	if rows, err := j.read(func(m model.FleetMessage) bool { return m.ID != "" }); err == nil {
		for _, m := range rows {
			j.keep(m)
		}
	} else {
		log.Printf("fleet message history: %v", err)
	}
	j.openWriter()
}

func (j *fleetJournal) openWriter() {
	if j.path == "" || j.writer != nil {
		return
	}
	j.disk.Lock()
	defer j.disk.Unlock()
	r, err := logs.OpenRotating(j.path, logs.MaxSize)
	if err != nil {
		log.Printf("fleet message log: %v", err)
		return
	}
	j.writer = logs.NewWriter("fleet messages ", r, fleetLogFile{Rotating: r, mu: &j.disk})
}

func (j *fleetJournal) close() {
	if j.writer != nil {
		j.writer.Close(time.Second)
		j.writer = nil
	}
}

func (d *Daemon) closeFleetJournal() {
	d.mu.Lock()
	w := d.fleetJournal.writer
	d.fleetJournal.writer = nil
	d.mu.Unlock()
	if w != nil {
		w.Close(time.Second)
	}
}

// keep changes a message in place, even when it completes after newer sends.
func (j *fleetJournal) keep(m model.FleetMessage) bool {
	j.seq = max(j.seq, m.Seq)
	a, b := m.From.Orchestrator, m.To.Orchestrator
	changed := j.keepFor(b, m)
	if a != "" && a != b {
		j.keepFor(a, m)
	}
	return changed
}

func (j *fleetJournal) keepFor(owner string, m model.FleetMessage) bool {
	rows := j.recent[owner]
	i, found := slices.BinarySearchFunc(rows, m, compareFleetMessages)
	if found {
		if rows[i].State != model.FleetQueued {
			return false
		}
		rows[i] = m
		return true
	}
	if len(rows) == fleetRecentLimit {
		if i == 0 {
			return true // still goes to disk
		}
		copy(rows, rows[1:])
		rows = rows[:len(rows)-1]
		i--
	}
	j.recent[owner] = slices.Insert(rows, i, m)
	return true
}

func compareFleetMessages(a, b model.FleetMessage) int {
	if n := a.At.Compare(b.At); n != 0 {
		return n
	}
	if n := cmp.Compare(a.Seq, b.Seq); n != 0 {
		return n
	}
	return cmp.Compare(a.ID, b.ID)
}

func (j *fleetJournal) add(m model.FleetMessage, state model.FleetMessageState) {
	if m.ID == "" {
		return
	}
	m.State = state
	if !j.keep(m) {
		return
	}
	j.publish(m)
	if j.writer != nil {
		if b, err := json.Marshal(m); err == nil {
			j.writer.Write(b)
		}
	}
}

func fleetExcerpt(text string) string {
	runes := []rune(logs.Redact(remote.Clean(text)))
	if len(runes) > 240 {
		return string(runes[:239]) + "…"
	}
	return string(runes)
}

// fleetActor resolves pane or managed chat id. Callers hold d.mu.
func (d *Daemon) fleetActor(id string) model.FleetActor {
	a := model.FleetActor{Kind: model.FleetUnknown, Pane: id}
	if id == "" {
		return a
	}
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }); i >= 0 {
		a.Workspace = d.st.Panes[i].WorkspaceID
	} else if i := slices.IndexFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.Chat == id }); i >= 0 {
		a.Pane, a.Workspace = "", d.st.Workspaces[i].ID
	} else {
		return a
	}
	a.Kind = model.FleetPane
	a.Orchestrator, _, _ = d.st.FleetTaskOf(a.Workspace)
	if w := d.workspace(a.Workspace); a.Orchestrator == "" && w != nil {
		a.Orchestrator = cmp.Or(d.st.Root(*w), w.Parent, w.ID)
	}
	if a.Orchestrator == a.Workspace && a.Workspace != "" {
		a.Kind = model.FleetOrchestrator
	}
	return a
}

// newFleetMessage captures the routing before it can change. Callers hold d.mu.
func (d *Daemon) newFleetMessage(from model.FleetActor, to string, kind model.FleetMessageKind, text string) model.FleetMessage {
	j := &d.fleetJournal
	if j.path == "" || d.closing {
		return model.FleetMessage{}
	}
	j.seq++
	return model.FleetMessage{ID: newUUID(), At: j.now().UTC(), Seq: j.seq, From: from, To: d.fleetActor(to), Kind: kind, Excerpt: fleetExcerpt(text)}
}

func (d *Daemon) fleetAnswer(to, text string, err error) error {
	if err == nil && d.fleetJournal.path != "" {
		d.mu.Lock()
		m := d.newFleetMessage(model.FleetActor{Kind: model.FleetYou}, to, model.FleetAnswer, text)
		d.fleetJournal.add(m, model.FleetDelivered)
		d.mu.Unlock()
	}
	return err
}

func fleetQuestionText(questions []session.Question, answers map[string][]string) string {
	var text []string
	for _, q := range questions {
		text = append(text, answers[q.ID]...)
	}
	return strings.Join(text, "\n")
}

func (j *fleetJournal) read(keep func(model.FleetMessage) bool) ([]model.FleetMessage, error) {
	if j.path == "" {
		return nil, nil
	}
	j.disk.Lock()
	defer j.disk.Unlock()
	return logs.ReadJSONL(j.path, keep)
}

func fleetMessageIn(m model.FleetMessage, after model.FleetMessage, workspace string) bool {
	return m.ID != "" && !m.At.Before(after.At) && (workspace == "" ||
		m.ID == after.ID && m.At.Equal(after.At) ||
		m.From.Workspace == workspace || m.To.Workspace == workspace ||
		m.From.Orchestrator == workspace || m.To.Orchestrator == workspace)
}

// FleetMessages returns messages at or after since, oldest first. A workspace
// filter includes its own messages and those of the fleet it owns. A limit of
// zero or less returns the retained window.
func (d *Daemon) FleetMessages(since time.Time, workspace string, limit int) ([]model.FleetMessage, error) {
	return d.FleetMessagesAfter(since, "", workspace, limit)
}

// FleetMessagesAfter orders messages by time and send sequence. Pass the last
// retained message's At and ID to get the next page.
func (d *Daemon) FleetMessagesAfter(at time.Time, id, workspace string, limit int) ([]model.FleetMessage, error) {
	return d.fleetMessagesAfter(model.FleetMessage{At: at, ID: id}, "", workspace, limit, false)
}

// NewestFleetMessages returns the newest messages at or after since, newest first.
func (d *Daemon) NewestFleetMessages(since time.Time, workspace string, limit int) ([]model.FleetMessage, error) {
	return d.fleetMessagesAfter(model.FleetMessage{At: since}, "", workspace, limit, true)
}

func (d *Daemon) readFleetMessages(q proto.FleetMessages, level int) proto.FleetMessagesResult {
	r := proto.FleetMessagesResult{ID: q.ID}
	var err error
	if level < proto.FleetViewActionsLevel {
		r.Messages, err = d.NewestFleetMessages(q.Since, q.Workspace, q.Limit)
	} else {
		r.Messages, err = d.fleetMessagesAfter(model.FleetMessage{At: q.Since, Seq: q.AfterSeq, ID: q.AfterID}, q.Session, q.Workspace, q.Limit, false)
	}
	if err != nil {
		r.Err = err.Error()
	}
	return r
}

func (d *Daemon) fleetMessagesAfter(after model.FleetMessage, session, workspace string, limit int, newest bool) ([]model.FleetMessage, error) {
	d.mu.Lock()
	var tabs map[string]bool
	if session != "" {
		tabs = make(map[string]bool)
		for _, w := range d.st.Workspaces {
			if w.SessionID == session {
				tabs[w.ID] = true
			}
		}
		for _, c := range d.st.Closed {
			if c.Tab.SessionID == session {
				tabs[c.Tab.ID] = true
			}
		}
	}
	keep := func(m model.FleetMessage) bool {
		return fleetMessageIn(m, after, workspace) && (tabs == nil ||
			tabs[m.From.Workspace] || tabs[m.To.Workspace] || tabs[m.From.Orchestrator] || tabs[m.To.Orchestrator])
	}
	byID := make(map[string]model.FleetMessage)
	for _, rows := range d.fleetJournal.recent {
		for _, m := range rows {
			if keep(m) {
				byID[m.ID] = m
			}
		}
	}
	d.mu.Unlock()
	disk, err := d.fleetJournal.read(keep)
	for _, m := range disk {
		// A completed record wins over a queued copy in either source.
		if cur, ok := byID[m.ID]; !ok || cur.State == model.FleetQueued {
			byID[m.ID] = m
		}
	}
	if cursor, ok := byID[after.ID]; ok && after.Seq == 0 && cursor.At.Equal(after.At) {
		after.Seq = cursor.Seq
	}
	out := make([]model.FleetMessage, 0, len(byID))
	for _, m := range byID {
		if compareFleetMessages(m, after) > 0 {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, compareFleetMessages)
	if newest {
		slices.Reverse(out)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, err
}

// RecentFleetMessages returns the in-memory history for an orchestrator,
// oldest first.
func (d *Daemon) RecentFleetMessages(owner string) []model.FleetMessage {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.fleetJournal.recent[owner])
}

// BroadcastFleet queues one copy per distinct recipient. It takes the pane
// list at the call site so membership changes can't add deliveries later.
func (d *Daemon) BroadcastFleet(from string, panes []string, text string) error {
	var errs []error
	seen := make(map[string]bool, len(panes))
	id := newUUID()
	for _, pane := range panes {
		if seen[pane] {
			continue
		}
		seen[pane] = true
		m := proto.Send{Pane: pane, From: from, Text: text}
		if _, err := d.enqueueFleetSend(m, "", false, 0, nil, false, "", model.FleetBroadcast, id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
