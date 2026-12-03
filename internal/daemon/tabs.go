package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// tabIndex is the index of w's tab id, or -1. "" means the active tab, else
// the first.
func tabIndex(w *model.Workspace, id string) int {
	find := func(id string) int { return slices.IndexFunc(w.Tabs, func(t model.Tab) bool { return t.ID == id }) }
	if id != "" {
		return find(id)
	}
	if i := find(w.ActiveTab); i >= 0 || len(w.Tabs) == 0 {
		return i
	}
	return 0
}

// paneTab is the index of the tab holding pane, or -1.
func paneTab(w *model.Workspace, pane string) int {
	return slices.IndexFunc(w.Tabs, func(t model.Tab) bool { return slices.Contains(layout.Panes(t.Layout), pane) })
}

// addTab opens a tab running cmd in cwd, or a shell when cmd is empty, with
// env added to its environment, and makes it active. A command's pane is
// held: it stays after it exits, until closed, across restarts too. Callers
// hold d.mu.
func (d *Daemon) addTab(w *model.Workspace, cwd string, cmd, env []string) error {
	id := newID()
	if err := d.start(id, cmd, cwd, w.Ports, env); err != nil {
		return err
	}
	p := paneRecord(id, w.ID, cwd, cmd, env)
	p.Held = len(cmd) > 0
	d.st.Panes = append(d.st.Panes, p)
	w.Tabs = append(w.Tabs, model.Tab{ID: newID(), Layout: &layout.Node{Pane: id}})
	w.ActiveTab = w.Tabs[len(w.Tabs)-1].ID
	return nil
}

func paneRecord(id, workspace, cwd string, cmd, env []string) model.Pane {
	p := model.Pane{ID: id, WorkspaceID: workspace, Cmd: cmd, Cwd: cwd, Env: env}
	if len(cmd) > 0 {
		p.Model, p.Effort, _ = config.SplitArgs(cmd[0], cmd[1:])
	}
	return p
}

// removePane forgets a pane and takes it out of its tab. A tab left without
// panes goes, and so does a session left without tabs. Callers hold d.mu and
// close the returned handles outside it.
func (d *Daemon) removePane(id string) []Pane {
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id })
	if i < 0 {
		return nil
	}
	gone := d.liveCwd(d.st.Panes[i])
	ws := gone.WorkspaceID
	d.st.Panes = slices.Delete(d.st.Panes, i, i+1)
	out := []Pane{d.dropPane(id)}
	w := d.workspace(ws)
	if w == nil {
		return out
	}
	if w.Popup != nil && w.Popup.Pane == id {
		w.Popup = nil
	}
	if ti := paneTab(w, id); ti >= 0 {
		if w.Tabs[ti].Layout = d.o.Remove(w.Tabs[ti].Layout, id); w.Tabs[ti].Layout == nil {
			out = append(out, d.removeTab(w, ti, gone)...)
		}
	}
	return out
}

// removeTab closes a tab's panes and drops it, and its session when it was
// the last. gone are panes of it already taken out of st.Panes, for the
// closed tab's record. Callers hold d.mu.
func (d *Daemon) removeTab(w *model.Workspace, ti int, gone ...model.Pane) []Pane {
	var out []Pane
	for _, id := range layout.Panes(w.Tabs[ti].Layout) {
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }); i >= 0 {
			gone = append(gone, d.liveCwd(d.st.Panes[i]))
			d.st.Panes = slices.Delete(d.st.Panes, i, i+1)
		}
		out = append(out, d.dropPane(id))
	}
	panes := layout.Panes(w.Tabs[ti].Layout)
	for _, g := range gone {
		panes = append(panes, g.ID) // removePane took its own out of the layout
	}
	w.Tabs = slices.Delete(w.Tabs, ti, ti+1)
	if len(w.Tabs) == 0 && w.Chat != "" {
		// A chat tab's only tab is its terminal view; the chat stays.
		w.ActiveTab = ""
		d.terminalClosed(w.Chat, panes)
		return out
	}
	if len(w.Tabs) == 0 {
		return append(out, d.removeWorkspace(w.ID, gone...)...)
	}
	if tabIndex(w, w.ActiveTab) < 0 {
		w.ActiveTab = w.Tabs[min(ti, len(w.Tabs)-1)].ID
	}
	return out
}

// removeWorkspace drops a tab and its panes, and its session when it was
// the last tab, and records it in State.Closed. gone are its panes already
// taken out of st.Panes. It removes saved images and deletes checkpoints in
// the background. Callers hold d.mu.
func (d *Daemon) removeWorkspace(id string, gone ...model.Pane) []Pane {
	if err := os.RemoveAll(pasteDir(id)); err != nil {
		log.Printf("tab %s: remove pasted images: %v", id, err)
	}
	if w := d.workspace(id); w != nil {
		d.tabClosed(*w)
		d.recordClosed(*w, gone)
		if w.Chat != "" {
			d.dropChat(w.Chat)
		}
		d.unwatchTab(w.ID) // the window may no longer reach this daemon to stop it
	}
	if w := d.workspace(id); w != nil && d.o.DropTurns != nil {
		// A removed worktree's checkpoints are in the repository it was of.
		dir := cmp.Or(w.WorktreeRoot, d.st.LivePath(*w))
		go func() {
			unlock := d.lockTurn(id) // after a checkpoint that is under way
			defer unlock()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := d.o.DropTurns(ctx, dir, id); err != nil {
				log.Printf("tab %s: drop checkpoints: %q", id, err)
			}
		}()
	}
	var out []Pane
	for _, p := range d.st.Panes {
		if p.WorkspaceID == id {
			out = append(out, d.dropPane(p.ID))
		}
	}
	d.st.Panes = slices.DeleteFunc(d.st.Panes, func(p model.Pane) bool { return p.WorkspaceID == id })
	session := d.st.SessionOf(id)
	d.st.Workspaces = slices.DeleteFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.ID == id })
	delete(d.st.Stats, id)
	delete(d.st.PRs, id)
	d.endSession(session)
	return out
}

// newTab opens a tab, which is a session of its own: placed right after
// m.WorkspaceID (or FromPane's session) in the same group, with a shell in
// FromPane's live directory, else Cwd, else that session's Path.
func (d *Daemon) newTab(ctx context.Context, m proto.NewTab) error {
	return d.newTabID(ctx, m, "")
}

// newTabID is newTab, the tab's id id when set.
func (d *Daemon) newTabID(ctx context.Context, m proto.NewTab, id string) error {
	d.mu.Lock()
	from := m.WorkspaceID
	if from == "" {
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == m.FromPane }); i >= 0 {
			from = d.st.Panes[i].WorkspaceID
		}
	}
	w := d.workspace(from)
	var cwd string
	if w != nil {
		cwd = cmp.Or(m.Cwd, w.Path)
	}
	d.mu.Unlock()
	if w == nil {
		return fmt.Errorf("no tab %s", cmp.Or(m.WorkspaceID, m.FromPane))
	}
	return d.addSession(ctx, proto.NewSession{Cwd: cwd, FromPane: m.FromPane, Profile: m.Profile, ID: id}, from, nil, nil)
}

// renameTab names the session of m.Pane or m.WorkspaceID: a tab and its
// session are one thing. An empty name clears it.
func (d *Daemon) renameTab(m proto.RenameTab) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := m.WorkspaceID
	if m.Pane != "" {
		i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == m.Pane })
		if i < 0 {
			return fmt.Errorf("no pane %s", m.Pane)
		}
		id = d.st.Panes[i].WorkspaceID
	}
	w := d.workspace(id)
	if w == nil {
		return fmt.Errorf("no tab %s", id)
	}
	switch name := strings.TrimSpace(m.Name); {
	case name == "":
		w.Name, w.NameSet = "", false
	case d.nameTaken(w.SessionID, name, w.ID):
		return fmt.Errorf("a tab is already named %s", name)
	default:
		w.Name, w.NameSet = name, true
	}
	d.changed()
	return nil
}

func (d *Daemon) killSession(m proto.KillSession) error {
	d.mu.Lock()
	w := d.workspace(m.WorkspaceID)
	if w == nil {
		d.mu.Unlock()
		return fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	if w.Pinned {
		d.mu.Unlock()
		return fmt.Errorf("tab %q is pinned; unpin it to close it", w.Name)
	}
	if d.taskRunEnded(w, true) {
		d.queueTaskCleanup(w.ID, true)
		d.mu.Unlock()
		return nil
	}
	closing := d.removeWorkspace(m.WorkspaceID)
	d.changed()
	d.mu.Unlock()
	closeAll(closing)
	return nil
}

// focusSession brings a tab back and opens it on TabID, then asks the GUIs
// showing its session to show it. Without a tab it asks the GUIs showing
// m.SessionID to raise their windows.
func (d *Daemon) focusSession(m proto.FocusSession) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if m.WorkspaceID == "" {
		if d.st.Session(m.SessionID) == nil {
			return fmt.Errorf("no session %s", m.SessionID)
		}
		d.forward(m.SessionID, m)
		return nil
	}
	w := d.workspace(m.WorkspaceID)
	if w == nil {
		return fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	if m.TabID != "" {
		if tabIndex(w, m.TabID) < 0 {
			return fmt.Errorf("no tab %s in session %s", m.TabID, w.ID)
		}
		w.ActiveTab = m.TabID
	}
	w.Detached = false
	delete(d.doneWorkers, w.ID)
	d.changed()
	m.SessionID = w.SessionID
	d.forward(w.SessionID, m)
	return nil
}

// focusDir passes m to the GUIs that show m.Pane focused in a focused
// window; the window knows the layout's geometry.
func (d *Daemon) focusDir(m proto.FocusDir) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.panes[m.Pane] == nil {
		return fmt.Errorf("no pane %s", m.Pane)
	}
	for c := range d.clients {
		if c.moves && c.focus == m.Pane {
			c.queue(m)
		}
	}
	return nil
}

// forward queues m to every GUI that shows session. Callers hold d.mu.
func (d *Daemon) forward(session string, m any) {
	for c := range d.clients {
		if c.session == session {
			c.queue(m)
		}
	}
}

func (d *Daemon) renameWorkspace(m proto.RenameWorkspace) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(m.WorkspaceID)
	if w == nil {
		return fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("tab name is empty")
	}
	if d.nameTaken(w.SessionID, m.Name, w.ID) {
		return fmt.Errorf("a tab is already named %s", m.Name)
	}
	w.Name, w.NameSet = m.Name, true
	d.changed()
	return nil
}

// statusRunes caps a tab's status line; the row shows one line of it.
const statusRunes = 120

// setStatus is proto.SetStatus: the line under a tab's row, on one line
// and cut to statusRunes.
func (d *Daemon) setStatus(m proto.SetStatus) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(m.WorkspaceID)
	if w == nil {
		return fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	text := strings.Join(strings.Fields(m.Text), " ")
	if r := []rune(text); len(r) > statusRunes {
		text = string(r[:statusRunes-1]) + "…"
	}
	if w.Status != text {
		w.Status = text
		d.changed()
	}
	return nil
}

// nameTaken reports whether a tab of session other than except was given
// name. Callers hold d.mu.
func (d *Daemon) nameTaken(session, name, except string) bool {
	return slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool {
		return w.SessionID == session && w.NameSet && w.Name == name && w.ID != except
	})
}

// groupByFolder puts every ungrouped, attached session with the same
// RepoRoot as m.WorkspaceID into the project rooted there, made if needed.
func (d *Daemon) groupByFolder(ctx context.Context, m proto.GroupByFolder) error {
	d.mu.Lock()
	w := d.workspace(m.WorkspaceID)
	var root, session string
	if w != nil {
		root, session = cmp.Or(w.RepoRoot, w.Path), w.SessionID
	}
	d.mu.Unlock()
	if w == nil {
		return fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	kind := model.ProjectFolder
	if _, git := d.o.RepoRoot(ctx, root); git {
		kind = model.ProjectGit
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	var moving []string
	for _, w := range d.st.Workspaces {
		if w.SessionID == session && w.ProjectID == "" && !w.Detached && cmp.Or(w.RepoRoot, w.Path) == root {
			moving = append(moving, w.ID)
		}
	}
	pi := slices.IndexFunc(d.st.Projects, func(p model.Project) bool { return p.SessionID == session && p.Root == root })
	if pi < 0 {
		d.st.Projects = append(d.st.Projects, model.Project{ID: newID(), SessionID: session, Name: filepath.Base(root), Root: root, Kind: kind, Color: "neutral"})
		pi = len(d.st.Projects) - 1
		d.st.PlaceTop(d.st.Projects[pi].ID, d.firstTop(moving))
	}
	for _, id := range moving {
		d.workspace(id).ProjectID = d.st.Projects[pi].ID
	}
	d.changed()
	return nil
}

// projectAt is session's project whose Root holds path, the deepest one
// when several do, or "". Callers hold d.mu.
func (d *Daemon) projectAt(session, path string) string {
	id, best := "", ""
	for _, p := range d.st.Projects {
		if p.SessionID == session && p.Root != "" && len(p.Root) > len(best) && (path == p.Root || strings.HasPrefix(path, strings.TrimSuffix(p.Root, string(filepath.Separator))+string(filepath.Separator))) {
			id, best = p.ID, p.Root
		}
	}
	return id
}

// repoRoot is the git toplevel of path, or path outside a repo.
func (d *Daemon) repoRoot(ctx context.Context, path string) string {
	if root, ok := d.o.RepoRoot(ctx, path); ok && root != "" {
		return root
	}
	return path
}

// setTitle records a pane's title, cleaned, and pushes state only when the
// cleaned title changed: a spinner turning is no change.
func (d *Daemon) setTitle(id string, p Pane, raw string) {
	t := cleanTitle(raw)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.panes[id] != p {
		return
	}
	i := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == id })
	if i < 0 {
		return
	}
	t = codexTitle(t, d.st.Panes[i].Cwd)
	if d.st.Panes[i].TmuxTitle != "" {
		t = d.st.Panes[i].TmuxTitle
	}
	if d.st.Panes[i].Title == t {
		return
	}
	d.st.Panes[i].Title = t
	d.changed()
}

// retitle sets every tab's Title and every session's Label. Callers hold
// d.mu.
func (d *Daemon) retitle() {
	panes := make(map[string]*model.Pane, len(d.st.Panes))
	for i := range d.st.Panes {
		panes[d.st.Panes[i].ID] = &d.st.Panes[i]
	}
	running := map[string]string{}
	for _, a := range d.st.Activities {
		if a.State == model.StateTerminalRunning {
			running[a.PaneID] = a.Detail
		}
	}
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		for j := range w.Tabs {
			w.Tabs[j].Title = tabTitle(w, &w.Tabs[j], panes, running)
		}
		switch ti := tabIndex(w, ""); {
		case ti >= 0:
			w.Label = w.Tabs[ti].Title
		case w.Chat != "" && !w.NameSet && d.chats[w.Chat] != nil && d.chats[w.Chat].title != "":
			w.Label = d.chats[w.Chat].title
		case w.Monitor && !w.NameSet:
			w.Label = "Monitor"
		default:
			w.Label = tabTitle(w, &model.Tab{}, panes, running)
		}
		if ci := slices.IndexFunc(d.st.Chats, func(c model.Chat) bool { return c.ID == w.Chat }); w.Chat != "" && ci >= 0 {
			d.st.Chats[ci].Title = w.Label
		}
	}
}

// tabTitle is the tab's title by the priority model.Tab.Title documents.
// It is never empty.
func tabTitle(w *model.Workspace, t *model.Tab, panes map[string]*model.Pane, running map[string]string) string {
	if w.NameSet {
		return w.Name
	}
	ids := layout.Panes(t.Layout)
	for _, id := range ids {
		if p := panes[id]; p != nil && model.IsAgent(p.Provider) && !genericTitle(w, p.Title) {
			return p.Title
		}
	}
	for _, id := range ids {
		if p := panes[id]; p != nil && p.Prompt != "" {
			return p.Prompt
		}
	}
	// A shell at its prompt titles itself user@host:dir, which the
	// directory says better; a running program's own title counts.
	for _, id := range ids {
		if p := panes[id]; p != nil && running[id] != "" && !genericTitle(w, p.Title) {
			return p.Title
		}
	}
	for _, id := range ids {
		if c := running[id]; c != "" {
			return c
		}
	}
	if len(ids) > 0 && panes[ids[0]] != nil && panes[ids[0]].Cwd != "" {
		return dirName(panes[ids[0]].Cwd)
	}
	return cmp.Or(dirName(w.Path), w.Name)
}

// dirName is how a title shows a directory: "~" for home, else its base name.
func dirName(dir string) string {
	switch dir {
	case "":
		return ""
	case homeDir():
		return "~"
	}
	return filepath.Base(dir)
}

// genericTitle reports a title that says nothing about the work: empty, an
// agent's own name, a directory path, the name of the session's directory,
// repo or user, or the program path ConPTY uses until it sets a title.
func genericTitle(w *model.Workspace, title string) bool {
	switch strings.ToLower(title) {
	case "", "~", "claude", "claude code", "codex", "pi", "π", "omp":
		return true
	}
	if strings.HasPrefix(title, "/") || strings.HasPrefix(title, "~/") || strings.HasPrefix(title, "./") || strings.HasPrefix(title, "../") || strings.HasPrefix(title, `\\`) ||
		len(title) > 2 && title[1] == ':' && (title[2] == '\\' || title[2] == '/') {
		return true
	}
	for _, s := range []string{filepath.Base(w.Path), filepath.Base(w.RepoRoot), loginName()} {
		if s != "" && s != "." && s != "/" && strings.EqualFold(title, s) {
			return true
		}
	}
	return false
}

var loginName = sync.OnceValue(func() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
})

// promptTitle is a prompt's first non-blank line with whitespace collapsed,
// cut at a word boundary to at most promptRunes runes ending in "…".
func promptTitle(prompt string) string {
	line := ""
	for l := range strings.Lines(prompt) {
		if line = strings.Join(strings.Fields(l), " "); line != "" {
			break
		}
	}
	r := []rune(line)
	if len(r) <= promptRunes {
		return line
	}
	cut := string(r[:promptRunes-1])
	if r[promptRunes-1] != ' ' {
		if i := strings.LastIndexByte(cut, ' '); i > 0 {
			cut = cut[:i]
		}
	}
	return strings.TrimRight(cut, " ") + "…"
}

const promptRunes = 48

// codexTitle is a Codex title without what the sidebar already says: the
// status it puts first, "[ . ] Action Required | ", and the folder, cwd's
// base name, it puts last.
func codexTitle(t, cwd string) string {
	if strings.HasPrefix(t, "[") {
		if _, rest, ok := strings.Cut(t, " | "); ok && strings.Contains(t[:len(t)-len(rest)], "] ") {
			t = rest
		}
	}
	if base := filepath.Base(cwd); cwd != "" && base != "." && base != string(filepath.Separator) {
		t = strings.TrimSuffix(t, " | "+base)
	}
	return t
}

// cleanTitle strips the spinner and status glyphs agents put before their
// title (Codex a braille spinner, Claude Code ✳ and its kin) and spaces.
// pi titles itself "π - <folder>" or "π - <session name> - <folder>", where
// the folder is its own directory's base name; only the session name says
// anything about the work.
func cleanTitle(s string) string {
	strip := func(s string) string {
		return strings.TrimSpace(strings.TrimLeftFunc(s, func(r rune) bool {
			return unicode.IsSpace(r) || (r >= 0x2800 && r <= 0x28ff) || strings.ContainsRune("✳✶✻✽✢✺·•*●○◐◓◑◒⏺", r)
		}))
	}
	s = strip(s)
	if rest, ok := strings.CutPrefix(s, "π "); ok {
		s = strip(rest)
	} else {
		return s
	}
	if rest, ok := strings.CutPrefix(s, "- "); ok {
		i := strings.LastIndex(rest, " - ")
		if i < 0 {
			return ""
		}
		return strings.TrimSpace(rest[:i])
	}
	return s
}
