package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// freshName is an adjective-noun name no session has. Callers hold d.mu.
func (d *Daemon) freshName() string {
	for n := 0; ; n++ {
		if name := model.SessionName(rand.IntN, n); d.st.SessionNamed(name) == nil {
			return name
		}
	}
}

// sessionName checks a name a person chose for session id ("" for a new
// one). Callers hold d.mu.
func (d *Daemon) sessionName(name, id string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("session name is empty")
	}
	if s := d.st.SessionNamed(name); s != nil && s.ID != id {
		return "", fmt.Errorf("a session is already named %s", name)
	}
	return name, nil
}

// targetSession is the session a new tab goes to: id when set, else the
// pane's session, else the most recently used one. With no session at all
// it makes one. Callers hold d.mu.
func (d *Daemon) targetSession(id, pane string) (string, error) {
	if id != "" {
		if d.st.Session(id) == nil {
			return "", fmt.Errorf("no session %s", id)
		}
		return id, nil
	}
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); pane != "" && i >= 0 {
		if w := d.workspace(d.st.Panes[i].WorkspaceID); w != nil {
			return w.SessionID, nil
		}
	}
	if s := d.st.Recent(); s != nil {
		return s.ID, nil
	}
	return d.makeSession(""), nil
}

// makeSession adds an empty session named name (generated when "") and
// returns its id. Callers hold d.mu.
func (d *Daemon) makeSession(name string) string {
	if name == "" {
		name = d.freshName()
	}
	s := model.Session{ID: newID(), Name: name, UsedAt: time.Now()}
	d.st.Sessions = append(d.st.Sessions, s)
	return s.ID
}

// sessionNew makes a session with a shell tab.
func (d *Daemon) sessionNew(ctx context.Context, m proto.SessionNew) error {
	if m.Origin != (model.Origin{}) {
		return d.partNew(ctx, m)
	}
	d.mu.Lock()
	name := ""
	if m.Name != "" {
		var err error
		if name, err = d.sessionName(m.Name, ""); err != nil {
			d.mu.Unlock()
			return err
		}
	}
	d.mu.Unlock()
	return d.addSession(ctx, proto.NewSession{Cwd: m.Cwd, FromPane: m.FromPane}, "", &model.Session{Name: name}, nil)
}

// partNew makes the part m.Origin names, under m.Name or the first of
// m.Name-2, m.Name-3... no session has; a part it has already stays.
func (d *Daemon) partNew(ctx context.Context, m proto.SessionNew) error {
	if m.Origin.Daemon == "" || m.Origin.Session == "" {
		return errors.New("a session's origin names a daemon and a session")
	}
	d.mu.Lock()
	if d.st.PartOf(m.Origin) != nil {
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	return d.addSession(ctx, proto.NewSession{Cwd: m.Cwd, FromPane: m.FromPane}, "", &model.Session{Name: strings.TrimSpace(m.Name), Origin: m.Origin}, nil)
}

// setOrigin stamps a part made before parts had an Origin, or moves a
// part to another session of the daemon that made it, as pitwall adopt
// does once that session is gone there. A part never moves to another
// daemon's session.
func (d *Daemon) setOrigin(m proto.SetOrigin) error {
	if m.Origin.Daemon == "" || m.Origin.Session == "" {
		return errors.New("a session's origin names a daemon and a session")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.st.Session(m.SessionID)
	if s == nil {
		return fmt.Errorf("no session %s", m.SessionID)
	}
	if s.Origin == m.Origin {
		return nil
	}
	if s.Origin != (model.Origin{}) && s.Origin.Daemon != m.Origin.Daemon {
		return fmt.Errorf("session %s is the part of another machine's session", s.Name)
	}
	if o := d.st.PartOf(m.Origin); o != nil {
		return fmt.Errorf("session %s is already that session's part", o.Name)
	}
	if old := s.Origin; old != (model.Origin{}) {
		// Its closed tabs move with it, so the new session can reparent them.
		for i := range d.st.Closed {
			if c := &d.st.Closed[i]; c.Tab.SessionID == s.ID && c.Origin == old {
				c.Origin = m.Origin
			}
		}
	}
	s.Origin = m.Origin
	d.changed()
	return nil
}

// remoteWorkers edits a session's record of its workers on other
// machines; see proto.RemoteWorkers. A record cannot expire just because
// it is old: its worker may still be running or its host unreachable.
func (d *Daemon) remoteWorkers(m proto.RemoteWorkers) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.st.Session(m.SessionID)
	if s == nil {
		return fmt.Errorf("no session %s", m.SessionID)
	}
	at := func(id string) int {
		return slices.IndexFunc(s.Workers, func(w model.RemoteWorker) bool { return w.ID == id })
	}
	for _, w := range m.Add {
		if w.ID == "" || w.Host == "" || w.Parent == "" {
			return errors.New("a remote worker needs an id, a host and a parent")
		}
		if i := at(w.ID); i >= 0 && (s.Workers[i].Host != w.Host || s.Workers[i].Parent != w.Parent) {
			return fmt.Errorf("remote worker %s belongs to another host or parent", w.ID)
		}
	}
	s.Workers = slices.Clone(s.Workers)
	for _, w := range m.Add {
		if at(w.ID) < 0 {
			s.Workers = append(s.Workers, w)
		}
	}
	for _, w := range m.Set {
		if i := at(w.ID); i >= 0 {
			// A comparison made before a reopen or a new start attempt
			// must not replace that newer record or mark it lost.
			old := s.Workers[i]
			if w.Lost != "" && (w.Host != old.Host || w.Parent != old.Parent || !w.Since.Equal(old.Since)) {
				continue
			}
			s.Workers[i] = w
		}
	}
	s.Workers = slices.DeleteFunc(s.Workers, func(w model.RemoteWorker) bool {
		return slices.Contains(m.Drop, w.ID)
	})
	if len(s.Workers) == 0 {
		s.Workers = nil
	}
	d.changed()
	return nil
}

// reparent points a remote worker at its parent's new id, or adopts a
// local orphan into a live parent of the same session; see proto.Reparent.
func (d *Daemon) reparent(m proto.Reparent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(m.WorkspaceID)
	live := w != nil
	var origin model.Origin
	if w != nil {
		if s := d.st.Session(w.SessionID); s != nil {
			origin = s.Origin
		}
	} else {
		for i := range d.st.Closed {
			if c := &d.st.Closed[i]; c.Tab.ID == m.WorkspaceID {
				w, origin = &c.Tab, c.Origin
				break
			}
		}
	}
	if w == nil {
		return fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	if m.Origin == (model.Origin{}) && !w.RemoteParent {
		parent := d.workspace(m.ParentTab)
		if !live || w.Parent == "" || d.workspace(w.Parent) != nil || parent == nil || parent.ID == w.ID || parent.SessionID != w.SessionID {
			return errors.New("only an open orphan in the new parent's session can be adopted")
		}
		// A descendant cannot adopt its ancestor, even through a closed
		// tab between them, whose reopening would close the loop.
		if d.st.AncestorOf(w.ID, parent.ID) {
			return errors.New("a worker cannot adopt its ancestor")
		}
		d.takeFleetPlan(w.Parent, parent.ID)
		w.Parent = parent.ID
		d.changed()
		return nil
	}
	if m.Origin == (model.Origin{}) || m.ParentTab == "" || origin != m.Origin {
		return errors.New("only the session that made a tab's part can change its parent")
	}
	w.Parent, w.RemoteParent = m.ParentTab, true
	d.changed()
	return nil
}

func (d *Daemon) sessionRename(m proto.SessionRename) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.st.Session(m.SessionID)
	if s == nil {
		return fmt.Errorf("no session %s", m.SessionID)
	}
	name, err := d.sessionName(m.Name, s.ID)
	if err != nil {
		return err
	}
	s.Name = name
	d.changed()
	return nil
}

// sessionKill closes every pane of the session and forgets its tabs and
// groups; the session ends with them.
func (d *Daemon) sessionKill(m proto.SessionKill) error {
	d.mu.Lock()
	if d.st.Session(m.SessionID) == nil {
		d.mu.Unlock()
		return fmt.Errorf("no session %s", m.SessionID)
	}
	var closing []Pane
	for _, w := range slices.Clone(d.st.Workspaces) {
		if w.SessionID == m.SessionID {
			closing = append(closing, d.removeWorkspace(w.ID)...)
		}
	}
	if s := d.st.Session(m.SessionID); s != nil {
		s.Remotes = nil // a window kills the other hosts' parts
	}
	d.endSession(m.SessionID) // one with only empty groups had no tab to end it
	d.changed()
	log.Printf("session %s: killed; closing %d panes; %d windows showed it", m.SessionID, len(closing), d.windowsOn(m.SessionID))
	d.mu.Unlock()
	closeAll(closing)
	return nil
}

// sessionShow records that client c shows session id.
func (d *Daemon) sessionShow(c *client, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.st.Session(id)
	if s == nil {
		return fmt.Errorf("no session %s", id)
	}
	c.session, s.UsedAt = id, time.Now()
	d.changed()
	return nil
}

// sessionLink adds, changes or drops a host's part of a shared session.
func (d *Daemon) sessionLink(m proto.SessionLink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.st.Session(m.SessionID)
	if s == nil {
		return fmt.Errorf("no session %s", m.SessionID)
	}
	if m.Kill {
		s.Killing = true
		d.changed()
		return nil
	}
	if m.Host == "" {
		return errors.New("a shared session's part needs a host")
	}
	// why: two windows may each forget a tab of a down host from the same
	// old list, so Forget adds to the part's ids instead of replacing them.
	var forget []string
	if r := s.Remote(m.Host); r != nil && r.Session == m.Remote {
		forget = slices.Clone(r.Forget)
	}
	for _, id := range m.Forget {
		if !slices.Contains(forget, id) {
			forget = append(forget, id)
		}
	}
	forget = slices.DeleteFunc(forget, func(id string) bool { return slices.Contains(m.Unforget, id) })
	s.Remotes = slices.DeleteFunc(slices.Clone(s.Remotes), func(r model.RemoteSession) bool { return r.Host == m.Host })
	if m.Remote != "" {
		s.Remotes = append(s.Remotes, model.RemoteSession{Host: m.Host, Session: m.Remote, Forget: forget})
	}
	if len(s.Remotes) == 0 {
		s.Remotes = nil
		s.Order = d.st.TopOrder(s.ID) // drops the other hosts' ids
		d.endSession(s.ID)
	}
	d.changed()
	return nil
}

// sessionOrder sets a shared session's Order, as a window computed it.
func (d *Daemon) sessionOrder(m proto.SessionOrder) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.st.Session(m.SessionID)
	if s == nil {
		return fmt.Errorf("no session %s", m.SessionID)
	}
	s.Order = slices.Clone(m.Order)
	s.Order = d.st.TopOrder(s.ID) // drops repeats and this host's stale ids
	d.changed()
	return nil
}

// endSession drops session, with its groups, once it has no tabs left, the
// way a tmux session ends with its last window. A shared session stays
// while other hosts have a part in it. Callers hold d.mu.
func (d *Daemon) endSession(session string) {
	if slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.SessionID == session }) {
		return
	}
	if s := d.st.Session(session); s != nil && len(s.Remotes) > 0 {
		return
	}
	d.st.Sessions = slices.DeleteFunc(d.st.Sessions, func(s model.Session) bool { return s.ID == session })
	d.st.Projects = slices.DeleteFunc(d.st.Projects, func(p model.Project) bool { return p.SessionID == session })
	d.st.Tasks = slices.DeleteFunc(d.st.Tasks, func(t model.Task) bool { return t.SessionID == session })
}

// adopt puts every tab and group whose session is unknown into the first
// session, made as "main" when there is none. Callers hold d.mu.
func (d *Daemon) adopt() {
	home := ""
	for _, s := range d.st.Sessions {
		home = s.ID
		break
	}
	orphan := func(id string) bool { return d.st.Session(id) == nil }
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; orphan(w.SessionID) {
			if home == "" {
				home = d.makeSession("main")
			}
			w.SessionID = home
		}
	}
	for i := range d.st.Projects {
		if p := &d.st.Projects[i]; orphan(p.SessionID) {
			if home == "" {
				home = d.makeSession("main")
			}
			p.SessionID = home
		}
	}
}

// fixOrders repairs every session's Order. Callers hold d.mu.
func (d *Daemon) fixOrders() {
	for i := range d.st.Sessions {
		d.st.Sessions[i].Order = d.st.TopOrder(d.st.Sessions[i].ID)
	}
}

// firstSession readies the session a GUI opens on: the one named name,
// made with a shell in cwd when missing, or with name "" the most recently
// used one, made when there is none. A session whose tabs are all detached
// gets a shell, so a window always lands in one. helloMu keeps two GUIs
// that connect at once from making two.
// windowsOn counts the GUI windows showing session id. Callers hold d.mu.
// ponytail: a window counts once it sends SessionShow, so two pitwalls
// started in the same instant can both take the same free session.
func (d *Daemon) windowsOn(id string) int {
	n := 0
	for c := range d.clients {
		if c.session == id {
			n++
		}
	}
	return n
}

func (d *Daemon) firstSession(ctx context.Context, cwd, name string) error {
	d.helloMu.Lock()
	defer d.helloMu.Unlock()
	if fi, err := os.Stat(cwd); cwd == "" || err != nil || !fi.IsDir() {
		cwd = ""
	}
	d.mu.Lock()
	// A window without -s takes the most recent session no window shows, so
	// a second pitwall opens a new session in its folder instead of a copy.
	var s *model.Session
	if name != "" {
		s = d.st.SessionNamed(name)
	} else {
		for i := range d.st.Sessions {
			c := &d.st.Sessions[i]
			if d.windowsOn(c.ID) == 0 && (s == nil || c.UsedAt.After(s.UsedAt)) {
				s = c
			}
		}
	}
	if s == nil {
		d.mu.Unlock()
		return d.addSession(ctx, proto.NewSession{Cwd: cwd}, "", &model.Session{Name: name}, nil)
	}
	id := s.ID
	// A shared session may have its tabs on other hosts only.
	open := len(s.Remotes) > 0 || slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.SessionID == id && !w.Detached })
	d.mu.Unlock()
	if open {
		return nil
	}
	return d.newSession(ctx, proto.NewSession{Cwd: cwd, SessionID: id})
}
