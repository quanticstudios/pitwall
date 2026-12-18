package app

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// FakeBackend is an in-memory Backend with a few tabs, two groups and
// panes showing static text. Tick moves agent states so the UI has
// something to redraw. Like the daemon, every workspace is one tab (one
// model.Tab of panes), and it drops exited panes and the tabs they empty.
type FakeBackend struct {
	// Parked is a tab whose agents are parked, as park_idle_after leaves them.
	Parked   string
	mu       sync.Mutex
	st       model.State
	sizes    map[string][2]int       // pane -> cols, rows
	scroll   map[string]int          // pane -> lines scrolled back
	queries  map[string]string       // pane -> its last Search query
	texts    map[string]vt.Selection // pane -> its Text not yet taken
	sent     []any
	changed  chan struct{}
	focus    chan proto.FocusSession
	ticks    int
	nextID   int
	seen     map[string]time.Time // pane -> when SeePane last named it
	tree     proto.WorktreeInfo   // the reply to the last WorktreeQuery
	hand     []chatin.Result      // HandoffResults' answers
	stray    []model.Orphan       // worktrees no tab uses, for Clean up worktrees
	clipHost string               // the host of st.Clipboard, see SetClipboard
}

// fakeHome is $HOME, so the fake's paths shorten to ~ like real ones.
var fakeHome = func() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return "/home/me"
}()

// NewFakeBackend returns three sessions. swift-otter, the most recently
// used, has five ungrouped tabs (a terminal running `go test` split three
// ways, an idle Claude, a named log tail, an idle shell, a Claude and a
// Codex working side by side), two groups (one with a working Codex), and
// two detached tabs; pane c of the first tab and the log tail carry OSC
// notifications nobody has seen yet. calm-heron has a "ledger" group with a Claude walking the states and
// a Codex waiting for an answer, and a psql tab. brave-lynx has a Claude
// writing docs and a shell.
func NewFakeBackend() *FakeBackend {
	f := &FakeBackend{sizes: map[string][2]int{}, scroll: map[string]int{}, queries: map[string]string{}, texts: map[string]vt.Selection{}, seen: map[string]time.Time{}, changed: make(chan struct{}, 1),
		focus: make(chan proto.FocusSession, 8)}
	now := time.Now()
	f.st.Sessions = []model.Session{
		{ID: "s1", Name: "swift-otter", UsedAt: now},
		{ID: "s2", Name: "calm-heron", UsedAt: now.Add(-20 * time.Minute)},
		{ID: "s3", Name: "brave-lynx", UsedAt: now.Add(-3 * time.Hour)},
	}
	f.st.Projects = []model.Project{
		{ID: "g1", SessionID: "s1", Name: "billing", Kind: model.ProjectGroup, Color: "violet", Icon: "bot"},
		{ID: "g2", SessionID: "s1", Name: "web-app", Root: fakeHome + "/src/web-app", Kind: model.ProjectGit, Color: "green"},
		{ID: "g3", SessionID: "s2", Name: "ledger", Root: fakeHome + "/src/ledger", Kind: model.ProjectGit, Color: "amber", Icon: "briefcase"},
	}
	ws := func(id, group, name, label, branch, path string, ago time.Duration, tab, title string, root *layout.Node) model.Workspace {
		w := model.Workspace{ID: id, SessionID: "s1", ProjectID: group, Name: name, Label: label, Branch: branch, Path: path, RepoRoot: path,
			UpdatedAt: now.Add(-ago)}
		if tab != "" {
			w.Tabs, w.ActiveTab = []model.Tab{{ID: tab, Title: title, Layout: root}}, tab
		}
		return w
	}
	split := func(d layout.Dir, kids ...*layout.Node) *layout.Node {
		r := make([]float64, len(kids))
		for i := range r {
			r[i] = 1 / float64(len(kids))
		}
		return &layout.Node{Dir: d, Ratios: r, Children: kids}
	}
	leaf := func(id string) *layout.Node { return &layout.Node{Pane: id} }
	pw := fakeHome + "/src/acme-api"
	logs := ws("w1c", "", "logs", "tail -f server.log", "main", pw, 4*time.Minute, "t3", "tail", leaf("j"))
	logs.NameSet = true
	spike := ws("w3", "", "spike", "Try a cache for search results", "", "/tmp/spike", 2*time.Minute, "t6", "claude", split(layout.Horizontal, leaf("e"), leaf("f")))
	spike.NameSet = true
	otter := ws("w7", "", "swift-otter", "Upgrade the ORM", "main", pw, time.Hour, "t7", "claude", leaf("k"))
	otter.Detached = true
	heron := ws("w8", "", "calm-heron", "tmp", "", "/tmp", 5*time.Hour, "t8", "zsh", leaf("l"))
	heron.Detached = true
	worktree := ws("w4", "g1", "brave-ant", "Fix the checkout race", "fix-checkout-race", fakeHome+"/src/web-app/.worktrees/fix-checkout-race", 5*time.Minute, "t4", "claude", leaf("g"))
	worktree.WorktreeRoot, worktree.Ports = fakeHome+"/src/web-app", model.PortBlock{First: 3010, Last: 3019}
	f.st.Workspaces = []model.Workspace{
		ws("w1", "", "fast-bee", "go test", "main", pw, 20*time.Second, "t1", "go test", split(layout.Horizontal, leaf("a"), split(layout.Vertical, leaf("b"), leaf("c")))),
		ws("w1b", "", "bold-fox", "Add rate limiting to the public API", "main", pw, 40*time.Second, "t2", "claude", leaf("i")),
		logs,
		ws("w2", "", "warm-elk", "~", "", fakeHome, 3*time.Hour, "t5", "zsh", leaf("d")),
		spike,
		worktree,
		ws("w5", "g1", "tidy-yak", "notes", "", fakeHome+"/notes", 26*time.Hour, "", "", nil),
		ws("w6", "g2", "lazy-cod", "Cut release 1.4", "release/1.4", fakeHome+"/src/web-app", 9*time.Minute, "t9", "codex", leaf("h")),
		otter, heron,
	}
	ledger := fakeHome + "/src/ledger"
	for _, w := range []model.Workspace{
		ws("w9", "g3", "", "Migrate the billing schema", "billing-migration", ledger+"/.worktrees/billing-migration", time.Minute, "t10", "claude", leaf("m")),
		ws("w10", "g3", "", "Fix invoice rounding", "fix-rounding", ledger+"/.worktrees/fix-rounding", 3*time.Minute, "t11", "codex", leaf("n")),
		ws("w11", "", "", "psql ledger_dev", "main", ledger, 12*time.Minute, "t12", "psql", leaf("o")),
	} {
		w.SessionID = "s2"
		f.st.Workspaces = append(f.st.Workspaces, w)
	}
	for _, w := range []model.Workspace{
		ws("w12", "", "", "Draft the onboarding guide", "main", fakeHome+"/src/handbook", 2*time.Hour, "t13", "claude", leaf("p")),
		ws("w13", "", "", "~", "", fakeHome, 3*time.Hour, "t14", "zsh", leaf("q")),
	} {
		w.SessionID = "s3"
		f.st.Workspaces = append(f.st.Workspaces, w)
	}
	for i := range f.st.Workspaces {
		if w := &f.st.Workspaces[i]; !w.NameSet {
			w.Name = "" // like the daemon, tabs carry only names a person set
		}
	}
	// The handbook draft is done and settled; psql is snoozed until tonight.
	for i := range f.st.Workspaces {
		switch w := &f.st.Workspaces[i]; w.ID {
		case "w12":
			w.Settled = now.Add(-time.Hour)
		case "w11":
			w.SnoozedAt, w.SnoozedUntil = now.Add(-time.Hour), now.Add(5*time.Hour)
		}
	}
	f.st.Stats = map[string]model.BranchStats{
		"w1":  {Additions: 412, Deletions: 38, Ahead: 3, MergeStatus: model.MergeClean, Base: "refs/remotes/origin/main"},
		"w1b": {Additions: 412, Deletions: 38}, "w1c": {Additions: 412, Deletions: 38},
		"w4": {Additions: 18, Deletions: 44, MergeStatus: model.MergeConflicts, Base: "refs/remotes/origin/main"},
		"w6": {Additions: 6, Deletions: 6},
		"w9": {Additions: 231, Deletions: 57}, "w10": {Additions: 4, Deletions: 2},
	}
	agents := map[string]model.Provider{"a": model.ProviderTerminal, "e": model.ProviderClaude, "f": model.ProviderCodex, "g": model.ProviderClaude,
		"h": model.ProviderCodex, "i": model.ProviderClaude, "k": model.ProviderClaude,
		"m": model.ProviderClaude, "n": model.ProviderCodex, "o": model.ProviderTerminal, "p": model.ProviderClaude}
	for _, w := range f.st.Workspaces {
		for _, t := range w.Tabs {
			for _, p := range panesOf(t.Layout) {
				f.st.Panes = append(f.st.Panes, model.Pane{ID: p, WorkspaceID: w.ID, Cwd: w.Path, Provider: agents[p], HooksMissing: p == "c"})
			}
		}
	}
	f.setActivities()
	f.st.Closed = fakeClosed(now)
	f.stray = fakeStray(now)
	f.st.Version = 1
	return f
}

// fakeClosed are three closed tabs for tab search: a Claude whose pull
// request is open, a Codex whose worktree Archive removed, and a shell.
func fakeClosed(now time.Time) []model.ClosedTab {
	web := fakeHome + "/src/web-app"
	tree := web + "/.worktrees/fix-flaky-checkout"
	return []model.ClosedTab{
		{ID: "c3", Tab: model.Workspace{ID: "old3", SessionID: "s3", Label: "~/src/acme-api", Path: fakeHome + "/src/acme-api", RepoRoot: fakeHome + "/src/acme-api", Branch: "main"},
			Pane: model.Pane{Cwd: fakeHome + "/src/acme-api"}, Session: "brave-lynx", ClosedAt: now.Add(-74 * time.Hour)},
		{ID: "c2", Tab: model.Workspace{ID: "old2", SessionID: "s1", ProjectID: "g2", Label: "Fix the flaky checkout test", Branch: "fix-flaky-checkout", Path: tree, RepoRoot: tree, WorktreeRoot: web},
			Pane:    model.Pane{Cwd: tree, Provider: model.ProviderCodex, SessionID: "019a2b", Prompt: "Fix the flaky checkout test"},
			Session: "swift-otter", Group: model.Project{ID: "g2", Name: "web-app", Root: web, Kind: model.ProjectGit}, PR: 38, ClosedAt: now.Add(-26 * time.Hour), Gone: true},
		{ID: "c1", Tab: model.Workspace{ID: "old1", SessionID: "s1", ProjectID: "g2", Label: "Add OAuth login", Branch: "oauth-login", Path: web, RepoRoot: web},
			Pane:    model.Pane{Cwd: web, Provider: model.ProviderClaude, SessionID: "7f3c", Prompt: "Add OAuth login with GitHub"},
			Session: "swift-otter", Group: model.Project{ID: "g2", Name: "web-app", Root: web, Kind: model.ProjectGit}, PR: 41, ClosedAt: now.Add(-2 * time.Hour)},
	}
}

var fakeCycle = []model.AgentState{
	model.StateWorking, model.StatePendingApproval, model.StateWorking,
	model.StateAwaitingInput, model.StatePlanReady, model.StateCompleted, model.StateError,
}

// fakeNotices are the OSC notifications the fake starts with, by pane;
// each goes once SeePane names its pane, as in the daemon.
var fakeNotices = map[string]string{"c": "Gemini CLI: waiting for your reply", "j": "server restarted"}

// setActivities gives each agent pane its state for this tick. The
// terminal keeps running `go test` and the agents in w3 keep working; the
// grouped agents walk fakeCycle. An activity keeps its UpdatedAt while its
// state holds, and is Unseen like the daemon's.
func (f *FakeBackend) setActivities() {
	prev := map[string]model.Activity{}
	for _, a := range f.st.Activities {
		prev[a.PaneID] = a
	}
	f.st.Activities = nil
	for i, p := range f.st.Panes {
		a := model.Activity{PaneID: p.ID, WorkspaceID: p.WorkspaceID, Provider: p.Provider, SessionID: "s-" + p.ID, UpdatedAt: time.Now()}
		switch {
		case fakeNotices[p.ID] != "" && f.seen[p.ID].IsZero():
			a.Provider, a.SessionID = model.ProviderTerminal, ""
			a.State, a.Detail = model.StateAwaitingInput, fakeNotices[p.ID]
		case p.Provider == "":
			continue
		case p.WorkspaceID == f.Parked:
			a.State, a.Detail = model.StateParked, fakeParked
		case p.Provider == model.ProviderTerminal:
			a.State, a.Detail, a.SessionID = model.StateTerminalRunning, map[bool]string{true: "psql", false: "go"}[p.ID == "o"], ""
		case p.WorkspaceID == "w10":
			a.State, a.Detail = model.StateAwaitingInput, "Round half to even, or half up?"
		case p.WorkspaceID == "w4":
			a.State, a.Detail, a.Command = model.StatePendingApproval, "Run the checkout tests", "go test ./checkout/..."
		case p.WorkspaceID == "w12":
			a.State, a.Detail = model.StateCompleted, "Drafted the guide; two links still 404."
		case p.WorkspaceID == "w1b":
			continue // Claude idle at its prompt: no activity, still an agent tab
		case p.WorkspaceID == "w3", p.WorkspaceID == "w6":
			a.State = model.StateWorking
		default:
			a.State = fakeCycle[(f.ticks+i*2)%len(fakeCycle)]
		}
		if old, ok := prev[p.ID]; ok && old.State == a.State && old.Detail == a.Detail {
			a.UpdatedAt = old.UpdatedAt
		}
		a.Unseen = model.NeedsYou(a.State) && a.UpdatedAt.After(f.seen[p.ID])
		f.st.Activities = append(f.st.Activities, a)
	}
}

// fakeParked is a parked agent's notice, as the daemon words it.
const fakeParked = "Parked after 1h idle. Press Enter to resume."

// Tick advances every agent to its next state.
func (f *FakeBackend) Tick() {
	f.mu.Lock()
	f.ticks++
	f.setActivities()
	f.bump()
	f.mu.Unlock()
}

// Run ticks every d until stop is closed.
func (f *FakeBackend) Run(d time.Duration, stop <-chan struct{}) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			f.Tick()
		case <-stop:
			return
		}
	}
}

// bump must be called with mu held.
func (f *FakeBackend) bump() {
	f.st.Version++
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

// SetClipboard makes c, from a pane on host, the state's latest OSC 52
// write.
func (f *FakeBackend) SetClipboard(c model.Clipboard, host string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st.Clipboard, f.clipHost = c, host
	f.bump()
}

// ClipboardHost is app.ClipboardHoster's: the host SetClipboard named.
func (f *FakeBackend) ClipboardHost(seq uint64) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clipHost, seq == f.st.Clipboard.Seq
}

func (f *FakeBackend) State() model.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.st
	s.Sessions = slices.Clone(s.Sessions)
	for i := range s.Sessions {
		s.Sessions[i].Order = slices.Clone(s.Sessions[i].Order)
	}
	s.Projects = append([]model.Project(nil), s.Projects...)
	s.Closed = slices.Clone(s.Closed)
	s.Panes = append([]model.Pane(nil), s.Panes...)
	s.Activities = append([]model.Activity(nil), s.Activities...)
	s.Workspaces = append([]model.Workspace(nil), s.Workspaces...)
	s.Forms = slices.Clone(s.Forms)
	for i := range s.Workspaces {
		w := &s.Workspaces[i]
		w.Tabs = append([]model.Tab(nil), w.Tabs...)
		for j := range w.Tabs {
			w.Tabs[j].Layout = cloneNode(w.Tabs[j].Layout)
		}
	}
	return s
}

func (f *FakeBackend) Changed() <-chan struct{} { return f.changed }

// Focus implements Focuser.
func (f *FakeBackend) Focus() <-chan proto.FocusSession { return f.focus }

// RequestFocus stands in for `pitwall attach`: the daemon un-detaches the
// session and tells GUIs to show it. The fake leaves Detached for a later
// state, so the window has to show the session on its own first.
func (f *FakeBackend) RequestFocus(fs proto.FocusSession) { f.focus <- fs }

// tabFor is w's tab id, or its active one for "", creating a first tab for a
// session that has none. Called with mu held.
func (f *FakeBackend) tabFor(w *model.Workspace, id string) *model.Tab {
	if id == "" {
		id = w.ActiveTab
	}
	for i := range w.Tabs {
		if w.Tabs[i].ID == id {
			return &w.Tabs[i]
		}
	}
	if len(w.Tabs) > 0 {
		return &w.Tabs[0]
	}
	f.nextID++
	w.Tabs = []model.Tab{{ID: fmt.Sprintf("nt%d", f.nextID)}}
	w.ActiveTab = w.Tabs[0].ID
	return &w.Tabs[0]
}

// prune drops empty tabs and the sessions they leave empty, as the daemon
// does, moving ActiveTab to a neighbour. Called with mu held.
func (f *FakeBackend) prune(id string) {
	i := slices.IndexFunc(f.st.Workspaces, func(w model.Workspace) bool { return w.ID == id })
	if i < 0 || len(f.st.Workspaces[i].Tabs) == 0 {
		return
	}
	w := &f.st.Workspaces[i]
	if j := slices.IndexFunc(w.Tabs, func(t model.Tab) bool { return t.Layout == nil }); j >= 0 {
		w.Tabs = slices.Delete(w.Tabs, j, j+1)
		if len(w.Tabs) > 0 && !slices.ContainsFunc(w.Tabs, func(t model.Tab) bool { return t.ID == w.ActiveTab }) {
			w.ActiveTab = w.Tabs[min(j, len(w.Tabs)-1)].ID
		}
	}
	if len(w.Tabs) == 0 {
		f.st.Workspaces = slices.Delete(f.st.Workspaces, i, i+1)
		f.endSessions()
	}
	live := map[string]bool{}
	for _, w := range f.st.Workspaces {
		for _, t := range w.Tabs {
			for _, p := range panesOf(t.Layout) {
				live[p] = true
			}
		}
	}
	f.st.Panes = slices.DeleteFunc(f.st.Panes, func(p model.Pane) bool { return p.WorkspaceID == id && !live[p.ID] })
	f.setActivities()
}

// endSessions drops sessions without tabs, with their groups, as the
// daemon does. Called with mu held.
func (f *FakeBackend) endSessions() {
	live := map[string]bool{}
	for _, w := range f.st.Workspaces {
		live[w.SessionID] = true
	}
	f.st.Sessions = slices.DeleteFunc(f.st.Sessions, func(s model.Session) bool { return !live[s.ID] })
	f.st.Projects = slices.DeleteFunc(f.st.Projects, func(p model.Project) bool { return !live[p.SessionID] })
}

// sessionFor is the session a new tab goes to: id, else pane's session,
// else the most recently used one. Called with mu held.
func (f *FakeBackend) sessionFor(id, pane string) string {
	if id != "" {
		return id
	}
	for _, p := range f.st.Panes {
		if p.ID == pane && pane != "" {
			return f.st.SessionOf(p.WorkspaceID)
		}
	}
	if s := f.st.Recent(); s != nil {
		return s.ID
	}
	return ""
}

// newWorkspace makes a one-tab workspace with a shell in cwd and adds its
// pane, in group's session. Called with mu held.
func (f *FakeBackend) newWorkspace(group, cwd string) model.Workspace {
	f.nextID++
	id := fmt.Sprintf("ns%d", f.nextID)
	label := filepath.Base(cwd)
	if cwd == fakeHome {
		label = "~"
	}
	f.st.Panes = append(f.st.Panes, model.Pane{ID: id + "p", WorkspaceID: id, Cwd: cwd})
	return model.Workspace{ID: id, SessionID: f.st.SessionOf(group), ProjectID: group, Label: label,
		Path: cwd, RepoRoot: cwd, UpdatedAt: time.Now(), ActiveTab: id + "t",
		Tabs: []model.Tab{{ID: id + "t", Title: "zsh", Layout: &layout.Node{Pane: id + "p"}}}}
}

// fakeScrollback is how many lines of history every fake pane has.
const fakeScrollback = 200

// Scroll implements Scroller. The fake screen does not move as it
// scrolls, so its top row is always line 0, as Found has it.
func (f *FakeBackend) Scroll(pane string) (offset, max int, pushed uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scroll[pane], fakeScrollback, uint64(f.scroll[pane])
}

// Found implements Finder by searching the pane's fake screen, which has
// no history and does not move as it scrolls: row y is line y.
func (f *FakeBackend) Found(pane string) (proto.SearchResult, uint64) {
	f.mu.Lock()
	q, ok := f.queries[pane]
	f.mu.Unlock()
	if !ok {
		return proto.SearchResult{}, 0
	}
	g, _, _ := f.Frame(pane)
	r := proto.SearchResult{Pane: pane, Query: q}
	fd := vt.NewFinder(q)
	for y := range g.Rows {
		r.Matches = fd.Row(r.Matches, uint64(y), g.Cells[y*g.Cols:(y+1)*g.Cols])
	}
	return r, 0
}

// TakeText implements Texter for the fake's static screen, whose top row
// is line 0.
func (f *FakeBackend) TakeText(pane string) (proto.TextResult, bool) {
	f.mu.Lock()
	sel, ok := f.texts[pane]
	delete(f.texts, pane)
	f.mu.Unlock()
	if !ok {
		return proto.TextResult{}, false
	}
	g, _, _ := f.Frame(pane)
	return proto.TextResult{Pane: pane, Sel: sel, Text: sel.Text(vt.GridLines(&g, 0))}, true
}

// Sent returns every message passed to Send, oldest first.
func (f *FakeBackend) Sent() []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]any(nil), f.sent...)
}

func (f *FakeBackend) Frame(pane string) (vt.Grid, vt.Modes, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p *model.Pane
	for i := range f.st.Panes {
		if f.st.Panes[i].ID == pane {
			p = &f.st.Panes[i]
		}
	}
	if p == nil {
		return vt.Grid{}, vt.Modes{}, false
	}
	sz, ok := f.sizes[pane]
	if !ok {
		sz = [2]int{80, 24}
	}
	g := vt.Grid{Cols: sz[0], Rows: sz[1], Cells: make([]vt.Cell, sz[0]*sz[1]), Cursor: vt.Cursor{Visible: true}}
	who := string(p.Provider)
	if who == "" {
		who = "shell"
	}
	lines := []string{
		fmt.Sprintf("pane %s (%s) in %s", p.ID, who, p.WorkspaceID),
		fmt.Sprintf("%dx%d", sz[0], sz[1]),
		"$ " + strings.Repeat("~", 3),
		"docs: https://example.com/guide (or www.example.org)",
		"see the release notes for this build",
	}
	for i := range g.Cells {
		g.Cells[i] = vt.Cell{Content: " ", Width: 1}
	}
	for y, l := range lines {
		for x, r := range l {
			if x < g.Cols && y < g.Rows {
				g.Cells[y*g.Cols+x].Content = string(r)
			}
		}
	}
	if p.WorkspaceID == f.Parked && g.Rows > len(lines) {
		for x, r := range fakeParked {
			if x < g.Cols {
				g.Cells[(g.Rows-1)*g.Cols+x] = vt.Cell{Content: string(r), Width: 1, Attrs: vt.Faint}
			}
		}
	}
	// "release notes" carries an OSC 8 hyperlink, as a program would set.
	for x := 8; x < 21 && x < g.Cols && len(lines) <= g.Rows; x++ {
		g.Cells[(len(lines)-1)*g.Cols+x].Link = "https://example.com/releases"
	}
	return g, vt.Modes{}, true
}

func (f *FakeBackend) Send(msg any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, msg)
	ws := func(id string) *model.Workspace {
		for i := range f.st.Workspaces {
			if f.st.Workspaces[i].ID == id {
				return &f.st.Workspaces[i]
			}
		}
		return nil
	}
	switch m := msg.(type) {
	case proto.SeePane:
		f.seen[m.Pane] = time.Now()
		f.setActivities()
	case proto.Resize:
		f.sizes[m.Pane] = [2]int{m.Cols, m.Rows}
	case proto.Scroll:
		f.scroll[m.Pane] = min(max(f.scroll[m.Pane]+m.Lines, 0), fakeScrollback)
	case proto.Search:
		f.queries[m.Pane] = m.Query
	case proto.WorktreeQuery:
		f.tree = f.worktreeQuery(m)
	case proto.DeleteWorktree:
		f.stray = slices.DeleteFunc(f.stray, func(o model.Orphan) bool { return o.Path == m.Path })
	case proto.Text:
		f.texts[m.Pane] = m.Sel
	case proto.SetLayout:
		if w := ws(m.WorkspaceID); w != nil {
			f.tabFor(w, m.TabID).Layout = cloneNode(m.Layout)
		}
	case proto.OpenPane:
		w := ws(m.WorkspaceID)
		if w == nil {
			return fmt.Errorf("no workspace %q", m.WorkspaceID)
		}
		f.nextID++
		id := fmt.Sprintf("n%d", f.nextID)
		t := f.tabFor(w, m.TabID)
		if m.Target == "" && t.Layout != nil { // beside the whole tree, as the daemon does
			t.Layout = &layout.Node{Dir: m.Dir, Ratios: []float64{0.5, 0.5}, Children: []*layout.Node{t.Layout, layout.Leaf(id)}}
		} else {
			t.Layout = splitTree(t.Layout, m.Target, id, m.Dir)
		}
		f.st.Panes = append(f.st.Panes, model.Pane{ID: id, WorkspaceID: w.ID, Cmd: m.Cmd})
	case proto.ClosePane:
		for _, p := range f.st.Panes {
			if w := ws(p.WorkspaceID); p.ID == m.Pane && w != nil {
				if t := tabOf(w, p.ID); t != nil {
					t.Layout = removeTree(t.Layout, p.ID)
				}
				f.prune(w.ID)
				break
			}
		}
	case proto.NewTab:
		// A new workspace right after WorkspaceID in its group, with a
		// shell where FromPane's shell is.
		i := slices.IndexFunc(f.st.Workspaces, func(w model.Workspace) bool { return w.ID == m.WorkspaceID })
		if i < 0 {
			return fmt.Errorf("no workspace %q", m.WorkspaceID)
		}
		src := f.st.Workspaces[i]
		cwd := src.Path
		for _, p := range f.st.Panes {
			if p.ID == m.FromPane && p.Cwd != "" {
				cwd = p.Cwd
			}
		}
		w := f.newWorkspace(src.ProjectID, cwd)
		w.Branch, w.SessionID = src.Branch, src.SessionID
		w.Profile = m.Profile
		f.st.Workspaces = slices.Insert(f.st.Workspaces, i+1, w)
		if src.ProjectID == "" {
			f.st.PlaceTopAfter(w.ID, src.ID)
		}
	case proto.CloseTab:
		f.st.Workspaces = slices.DeleteFunc(f.st.Workspaces, func(w model.Workspace) bool { return w.ID == m.WorkspaceID })
		f.st.Panes = slices.DeleteFunc(f.st.Panes, func(p model.Pane) bool { return p.WorkspaceID == m.WorkspaceID })
		f.endSessions()
		f.setActivities()
	case proto.RenameTab:
		if w := ws(m.WorkspaceID); w != nil {
			w.Name, w.NameSet = m.Name, m.Name != ""
		}
	case proto.MoveSession:
		i := slices.IndexFunc(f.st.Workspaces, func(w model.Workspace) bool { return w.ID == m.WorkspaceID })
		if i < 0 || m.Before == m.WorkspaceID {
			return nil
		}
		if m.GroupID == "" {
			f.st.Workspaces[i].ProjectID = ""
			f.st.PlaceTop(m.WorkspaceID, m.Before)
			break
		}
		w := f.st.Workspaces[i]
		w.ProjectID = m.GroupID
		f.st.Workspaces = slices.Delete(f.st.Workspaces, i, i+1)
		j := slices.IndexFunc(f.st.Workspaces, func(w model.Workspace) bool { return w.ID == m.Before })
		if j < 0 {
			j = len(f.st.Workspaces)
		}
		f.st.Workspaces = slices.Insert(f.st.Workspaces, j, w)
	case proto.MoveGroup:
		if m.Before != m.GroupID {
			f.st.PlaceTop(m.GroupID, m.Before)
		}
	case proto.SelectTab:
		if w := ws(m.WorkspaceID); w != nil {
			w.ActiveTab = m.TabID
		}
	case proto.DetachSession:
		if w := ws(m.WorkspaceID); w != nil {
			w.Detached = m.Detached
		}
	case proto.ReopenTab:
		i := slices.IndexFunc(f.st.Closed, func(c model.ClosedTab) bool { return c.ID == m.ID })
		if i < 0 {
			return nil
		}
		c := f.st.Closed[i]
		f.st.Closed = slices.Delete(f.st.Closed, i, i+1)
		w := c.Tab
		w.ID, w.UpdatedAt = c.ID, time.Now()
		if w.ClientID {
			w.ID = c.Tab.ID
		}
		if f.st.Session(w.SessionID) == nil {
			w.SessionID = f.st.Sessions[0].ID
		}
		if m.AtRoot {
			w.Path, w.WorktreeRoot = c.Root(), ""
		}
		f.nextID++
		pane := fmt.Sprintf("r%d", f.nextID)
		w.Tabs = []model.Tab{{ID: pane + "t", Layout: &layout.Node{Pane: pane}}}
		w.ActiveTab = pane + "t"
		f.st.Workspaces = append(f.st.Workspaces, w)
		f.st.Panes = append(f.st.Panes, model.Pane{ID: pane, WorkspaceID: w.ID, Cwd: w.Path, Provider: c.Pane.Provider})
		f.setActivities()
	case proto.ForgetTab:
		f.st.Closed = slices.DeleteFunc(f.st.Closed, func(c model.ClosedTab) bool { return c.ID == m.ID })
	case proto.KillSession:
		f.st.Workspaces = slices.DeleteFunc(f.st.Workspaces, func(w model.Workspace) bool { return w.ID == m.WorkspaceID })
		f.st.Panes = slices.DeleteFunc(f.st.Panes, func(p model.Pane) bool { return p.WorkspaceID == m.WorkspaceID })
		f.endSessions()
		f.setActivities()
	case proto.SessionShow:
		for i := range f.st.Sessions {
			s := &f.st.Sessions[i]
			s.Windows = 0
			if s.ID == m.SessionID {
				s.Windows, s.UsedAt = 1, time.Now()
			}
		}
	case proto.SessionNew:
		f.nextID++
		id := fmt.Sprintf("ss%d", f.nextID)
		f.st.Sessions = append(f.st.Sessions, model.Session{ID: id, Name: m.Name, UsedAt: time.Now()})
		w := f.newWorkspace("", fakeHome)
		w.SessionID = id
		f.st.Workspaces = append(f.st.Workspaces, w)
	case proto.SessionRename:
		if s := f.st.Session(m.SessionID); s != nil {
			s.Name = m.Name
		}
	case proto.SessionKill:
		gone := map[string]bool{}
		for _, w := range f.st.Workspaces {
			gone[w.ID] = w.SessionID == m.SessionID
		}
		f.st.Workspaces = slices.DeleteFunc(f.st.Workspaces, func(w model.Workspace) bool { return gone[w.ID] })
		f.st.Panes = slices.DeleteFunc(f.st.Panes, func(p model.Pane) bool { return gone[p.WorkspaceID] })
		f.endSessions()
		f.setActivities()
	case proto.GroupByFolder:
		w := ws(m.WorkspaceID)
		if w == nil || w.RepoRoot == "" {
			return nil
		}
		root, group := w.RepoRoot, ""
		for _, p := range f.st.Projects {
			if p.Root == root {
				group = p.ID
			}
		}
		if group == "" {
			f.nextID++
			group = fmt.Sprintf("ng%d", f.nextID)
			f.st.Projects = append(f.st.Projects, model.Project{ID: group, SessionID: w.SessionID, Name: filepath.Base(root), Root: root, Kind: model.ProjectFolder, Color: "neutral"})
		}
		for i := range f.st.Workspaces {
			x := &f.st.Workspaces[i]
			if x.SessionID == w.SessionID && x.RepoRoot == root && !slices.ContainsFunc(f.st.Projects, func(p model.Project) bool { return p.ID == x.ProjectID }) {
				x.ProjectID = group
			}
		}
	case proto.NewSession:
		if m.Monitor {
			f.openMonitor(m.SessionID)
			break
		}
		cwd := m.Cwd
		if cwd == "" {
			cwd = fakeHome
		}
		for _, p := range f.st.Panes {
			if p.ID == m.FromPane && p.Cwd != "" {
				cwd = p.Cwd
			}
		}
		w := f.newWorkspace(m.GroupID, cwd)
		w.Profile = m.Profile
		if m.Name != "" {
			w.Name, w.NameSet = m.Name, true
		}
		if w.SessionID == "" {
			w.SessionID = f.sessionFor(m.SessionID, m.FromPane)
		}
		f.st.Workspaces = append(f.st.Workspaces, w)
	case proto.SetSessionGroup:
		if w := ws(m.WorkspaceID); w != nil {
			old := w.ProjectID
			w.ProjectID = m.GroupID
			if m.GroupID == "" && old != "" {
				f.st.PlaceTopAfter(w.ID, old)
			}
		}
	case proto.NewGroup:
		f.nextID++
		id := fmt.Sprintf("ng%d", f.nextID)
		session := ""
		if len(m.WorkspaceIDs) > 0 {
			session = f.st.SessionOf(m.WorkspaceIDs[0])
		}
		f.st.Projects = append(f.st.Projects, model.Project{ID: id, SessionID: session, Name: m.Name, Kind: model.ProjectGroup, Color: "neutral"})
		if len(m.WorkspaceIDs) > 0 {
			f.st.PlaceTop(id, m.WorkspaceIDs[0])
		}
		for _, w := range m.WorkspaceIDs {
			if w := ws(w); w != nil {
				w.ProjectID = id
			}
		}
	case proto.RenameGroup:
		for i := range f.st.Projects {
			if f.st.Projects[i].ID == m.GroupID {
				f.st.Projects[i].Name = m.Name
			}
		}
	case proto.DeleteGroup:
		f.st.DeleteGroup(m.GroupID)
	case proto.NewWorkspace:
		f.nextID++
		id := fmt.Sprintf("nw%d", f.nextID)
		name := cmp.Or(m.Name, m.From.Name(), "workspace "+id)
		f.st.Workspaces = append(f.st.Workspaces, model.Workspace{ID: id, SessionID: f.st.SessionOf(m.ProjectID), ProjectID: m.ProjectID, Name: name, Label: name, Branch: name, UpdatedAt: time.Now()})
	case proto.RenameWorkspace:
		if w := ws(m.WorkspaceID); w != nil {
			w.Name, w.NameSet = m.Name, true
		}
	case proto.DeleteWorkspace:
		f.st.Workspaces = slices.DeleteFunc(f.st.Workspaces, func(w model.Workspace) bool { return w.ID == m.WorkspaceID })
		f.st.Panes = slices.DeleteFunc(f.st.Panes, func(p model.Pane) bool { return p.WorkspaceID == m.WorkspaceID })
		f.endSessions()
		f.setActivities()
	case proto.AddProject:
		f.nextID++
		f.st.Projects = append(f.st.Projects, model.Project{ID: fmt.Sprintf("np%d", f.nextID), SessionID: f.sessionFor(m.SessionID, ""), Name: filepath.Base(m.Path), Root: m.Path, Kind: model.ProjectFolder})
	case proto.SetTabOptions:
		if w := f.st.Workspace(m.WorkspaceID); w != nil {
			w.Pinned, w.Color = m.Pinned, m.Color
		}
	case proto.SetProjectAppearance:
		for i := range f.st.Projects {
			if f.st.Projects[i].ID == m.ProjectID {
				f.st.Projects[i].Icon, f.st.Projects[i].Color = m.Icon, m.Color
			}
		}
	case proto.FormAnswer:
		f.st.Forms = slices.DeleteFunc(f.st.Forms, func(x model.Form) bool { return x.ID == m.ID })
	default:
		return nil // Input and the rest change nothing here
	}
	f.bump()
	return nil
}

// AddForm opens a form from pitwall form, as the daemon does for OpenForm.
func (f *FakeBackend) AddForm(fm model.Form) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st.Forms = append(f.st.Forms, fm)
	f.bump()
}

// FakeShared is the fake state as a shared session whose tab Tab, and
// that tab's panes, are on a host named box, for pwdemo-app's -remote.
type FakeShared struct {
	*FakeBackend
	Tab string
}

// SessionHost is "": the session is this machine's, shared with box.
func (FakeShared) SessionHost(string) string { return "" }

// HostOf is box for Tab and its panes.
func (f FakeShared) HostOf(id string) string {
	st := f.State()
	if p := findPane(&st, id); p != nil {
		id = p.WorkspaceID
	}
	if id == f.Tab {
		return "box"
	}
	return ""
}

// Hosts is this machine and box.
func (FakeShared) Hosts() []sidebar.HostInfo {
	return []sidebar.HostInfo{{Up: true}, {Name: "box", SSH: "me@box", Up: true, Latency: 38 * time.Millisecond}}
}
