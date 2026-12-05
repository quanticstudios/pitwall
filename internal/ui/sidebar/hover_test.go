package sidebar

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/control"
	lay "github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/board"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestHoverState(t *testing.T) {
	t0 := time.Unix(1e9, 0)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	var h hoverState
	if wake := h.step(at(0), "a"); h.shown != "" || !wake.Equal(at(hoverDelay)) {
		t.Fatalf("on entering: shown %q, wake %v", h.shown, wake)
	}
	h.step(at(hoverDelay-time.Millisecond), "a")
	if h.shown != "" {
		t.Fatal("opened before the delay")
	}
	h.step(at(hoverDelay), "a")
	if h.shown != "a" || !h.shownAt.Equal(at(hoverDelay)) {
		t.Fatalf("after the delay: %q", h.shown)
	}
	// Off the rows (a gap between two): the card stays through the grace,
	// and the next row takes it over with no second delay or fade.
	off := hoverDelay + time.Second
	if wake := h.step(at(off), ""); h.shown != "a" || !wake.Equal(at(off+hoverGrace)) {
		t.Fatalf("in the grace: %q, wake %v", h.shown, wake)
	}
	h.step(at(off+10*time.Millisecond), "b")
	if h.shown != "b" || !h.shownAt.Equal(at(hoverDelay)) {
		t.Fatalf("switching: %q at %v", h.shown, h.shownAt)
	}
	h.step(at(off+20*time.Millisecond), "")
	h.step(at(off+20*time.Millisecond+hoverGrace), "")
	if h.shown != "" {
		t.Fatal("still open after the grace")
	}
	// Closed again, the next row waits out the delay.
	h.step(at(off+time.Second), "c")
	if h.shown != "" {
		t.Fatal("a closed card reopened without the delay")
	}
	h.step(at(off+time.Second+hoverDelay), "c")
	if h.shown != "c" {
		t.Fatal("no card after the delay")
	}
	// Dismissed, it stays closed on the same row, and another row opens
	// after its own delay.
	h.dismiss()
	h.step(at(off+5*time.Second), "c")
	if h.shown != "" {
		t.Fatal("a dismissed card came back on the same row")
	}
	h.step(at(off+6*time.Second), "d")
	h.step(at(off+6*time.Second+hoverDelay), "d")
	if h.shown != "d" {
		t.Fatal("another row after a dismissal opened no card")
	}
}

// cardState: an agent tab with a question in group g1, on a branch with
// two panes; a plain shell at the top level.
func cardState() *model.State {
	return &model.State{
		Projects: []model.Project{{ID: "g1", Name: "web-app", Color: "sky"}},
		Workspaces: []model.Workspace{
			{ID: "agent", Name: "fix-login", NameSet: true, ProjectID: "g1", Branch: "fix/login", Path: "/srv/demo/web-app", Ports: model.PortBlock{First: 3010, Last: 3019}},
			{ID: "shell", Name: "shell", Path: "/srv/demo/notes"},
		},
		Panes: []model.Pane{
			{ID: "p1", WorkspaceID: "agent", Provider: model.ProviderClaude},
			{ID: "p2", WorkspaceID: "agent"},
			{ID: "p3", WorkspaceID: "shell"},
		},
		Activities: []model.Activity{{PaneID: "p1", WorkspaceID: "agent", Provider: model.ProviderClaude,
			State: model.StateAwaitingInput, Detail: "Which database\n\nshould the  tests use?"}},
		Stats:     map[string]model.BranchStats{"agent": {Additions: 12, Deletions: 3}},
		Listening: map[string][]int{"agent": {3010, 3012}},
	}
}

func TestCardLines(t *testing.T) {
	st := cardState()
	v := newView(layout.Context{}, theme.Dark(), st, "", "")
	c := cardFor(v, st.Workspaces[0])
	if got := c.lines(); got != "tfbosdp" {
		t.Errorf("agent tab lines %q, want tfbosdp", got)
	}
	if c.group != "web-app" || c.ports != "3010-3019" || c.open != "3010 3012" || c.agent != model.ProviderClaude || c.add != 12 || c.del != 3 || c.panes != 2 ||
		c.detail != "Which database should the tests use?" || c.act == nil || markOf(theme.Dark(), *c.act).word != "Input" {
		t.Errorf("agent card %+v", c)
	}
	c = cardFor(v, st.Workspaces[1])
	if got := c.lines(); got != "tf" || c.path != "/srv/demo/notes" || c.group != "" || c.agent != "" {
		t.Errorf("shell card %+v, lines %q", c, got)
	}
	if got := (card{title: "x"}).lines(); got != "t" {
		t.Errorf("bare card lines %q", got)
	}
	// A quiet working agent and a status line from pitwall status.
	st.Activities[0].State, st.Activities[0].QuietSince = model.StateWorking, time.Now().Add(-25*time.Minute)
	st.Workspaces[0].Status = "CI 3/7"
	v = newView(layout.Context{}, theme.Dark(), st, "", "")
	if c := cardFor(v, st.Workspaces[0]); c.quiet != "quiet 25m" || c.status != "CI 3/7" || c.lines() != "tfbosdmp" {
		t.Errorf("quiet card %q %q, lines %q", c.quiet, c.status, c.lines())
	}
	// A named agent tab shows its role and loaded skills on the card.
	st.Workspaces[0].Lane.Agent = "designer"
	st.Workspaces[0].Lane.Skills = []string{"pitwall", "ux-ui"}
	v = newView(layout.Context{}, theme.Dark(), st, "", "")
	if c := cardFor(v, st.Workspaces[0]); c.role != "designer" || c.skills != "pitwall, ux-ui" || c.lines() != "tkfbosdmp" {
		t.Errorf("named agent card role=%q skills=%q lines=%q", c.role, c.skills, c.lines())
	}
}

func TestCardClaudeAutoContinue(t *testing.T) {
	st := cardState()
	st.Activities[0].State = model.StateError
	st.Activities[0].AutoContinues = true
	v := newView(layout.Context{}, theme.Dark(), st, "", "")
	c := cardFor(v, st.Workspaces[0])
	if c.resume != "Claude will continue on its own" || !strings.Contains(c.lines(), "l") {
		t.Fatalf("Claude's continue missing from card: %+v", c)
	}
	if c := cardFor(v, st.Workspaces[1]); c.resume != "" || strings.Contains(c.lines(), "l") {
		t.Fatalf("another tab shows Claude's continue: %+v", c)
	}
	st.Activities[0].AutoContinues = false
	v = newView(layout.Context{}, theme.Dark(), st, "", "")
	if c := cardFor(v, st.Workspaces[0]); c.resume != "" || strings.Contains(c.lines(), "l") {
		t.Fatalf("card still shows Claude's continue: %+v", c)
	}
}

func TestClampDetail(t *testing.T) {
	long := strings.Repeat("word ", 500)
	got := clampDetail(long)
	if r := []rune(got); len(r) != detailRunes || !strings.HasSuffix(got, "…") {
		t.Errorf("long detail: %d runes, ends %q", len(r), got[len(got)-8:])
	}
	// Laid out, it wraps to three lines at most.
	th := theme.Dark()
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(260, 1000)}}
	one := detailLabel(gtx, th, th.Fg, "short").Size.Y
	three := detailLabel(gtx, th, th.Fg, got).Size.Y
	if three <= 2*one || three > 3*one+2 {
		t.Errorf("long detail is %dpx tall, one line %dpx: want three lines", three, one)
	}
}

// TestGroupIndent: grouped rows lay out indented and loose rows flush; a
// press in the indent is on no row, a press on the row arms its drag; and
// resting on a row opens its card, which a press closes.
func TestGroupIndent(t *testing.T) {
	h := newDragHarness(t)
	for _, e := range h.s.elems {
		want := 0
		if e.kind == 's' && e.group != "" {
			want = 12
		}
		if e.x != want {
			t.Errorf("%s at x %d, want %d", e.key(), e.x, want)
		}
	}
	p := h.at("a", 20)
	h.pointer(pointer.Press, f32.Pt(6, p.Y))
	if h.s.drag.kind != 0 {
		t.Fatalf("a press in the indent armed a drag on %q", h.s.drag.id)
	}
	h.pointer(pointer.Release, f32.Pt(6, p.Y))
	onRow := float32(listPad + 16) // past the list's inset and the 12dp group indent
	h.pointer(pointer.Press, f32.Pt(onRow, p.Y))
	if h.s.drag.id != "a" {
		t.Fatalf("a press on the indented row armed %q", h.s.drag.id)
	}
	h.pointer(pointer.Release, f32.Pt(onRow, p.Y))

	h.r.Queue(pointer.Event{Kind: pointer.Move, Position: h.at("u2", 20), Source: pointer.Mouse})
	h.frame()
	h.now = h.now.Add(hoverDelay)
	h.frame()
	if h.s.hover.shown != "u2" {
		t.Fatalf("resting on u2 opened %q", h.s.hover.shown)
	}
	if want := h.at("u2", 0).Y; float32(h.s.cardY) != want {
		t.Errorf("card at y %d, want %v", h.s.cardY, want)
	}
	h.pointer(pointer.Press, h.at("u2", 20))
	if h.s.hover.shown != "" {
		t.Fatal("a press left the card open")
	}
}

func TestHoverCardHostListOffset(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		hide, waiting, inbox bool
		oneHost, treeOnly    bool
	}{
		{name: "hosts"},
		{name: "hosts and waiting", waiting: true},
		{name: "waiting only", hide: true, waiting: true},
		{name: "hidden", hide: true},
		{name: "inbox", waiting: true, inbox: true},
		{name: "one host", oneHost: true},
		{name: "tree only", treeOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := model.State{
				Sessions: []model.Session{{ID: "local", Name: "here"}, {ID: "remote", Name: "there"}},
				Workspaces: []model.Workspace{
					{ID: "target", SessionID: "local", Name: "hover-target"},
					{ID: "other", SessionID: "remote", Name: "remote-tab"},
				},
			}
			if tc.waiting {
				st.Activities = []model.Activity{{PaneID: "rp", WorkspaceID: "other", State: model.StatePendingApproval}}
			}
			s := Sidebar{HideSessions: tc.hide, Inbox: tc.inbox, TreeOnly: tc.treeOnly, Hosts: []HostInfo{
				{Up: true, Sessions: []string{"local"}}, {Name: "box", Up: true, Sessions: []string{"remote"}},
			}}
			if tc.oneHost {
				s.Hosts = s.Hosts[:1]
			}
			var r input.Router
			var ops op.Ops
			now := time.Unix(1e9, 0)
			frame := func() {
				ops.Reset()
				gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(288, 800)), Now: now}
				s.Layout(gtx, theme.Dark(), &st, "local", "target")
				r.Frame(&ops)
			}
			frame()
			var row image.Rectangle
			label := "hover-target"
			var find func(input.SemanticNode) bool
			find = func(n input.SemanticNode) bool {
				found := n.Desc.Label == label
				for _, child := range n.Children {
					found = find(child) || found
				}
				if found && n.Desc.Gestures&input.ClickGesture != 0 {
					row = n.Desc.Bounds
				}
				return found
			}
			for _, n := range r.AppendSemantics(nil) {
				find(n)
			}
			if row.Empty() {
				t.Fatal("tab row is missing from the layout semantics")
			}
			for i := range 2 {
				r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse,
					Position: f32.Pt(float32(row.Min.X+30+i), float32(row.Min.Y+20))})
				frame()
			}
			now = now.Add(hoverDelay)
			frame()
			if s.cardAt != "target" || s.hover.shown != "target" {
				t.Fatalf("hover card is for %q, shown %q", s.cardAt, s.hover.shown)
			}
			if s.cardY != row.Min.Y || s.rowAt.Y != row.Min.Y {
				t.Fatalf("card y %d, row anchor y %d, want drawn row y %d", s.cardY, s.rowAt.Y, row.Min.Y)
			}
			if !tc.inbox {
				st.Projects = []model.Project{{ID: "group", SessionID: "local", Name: "hover-group"}}
				frame()
				label, row = "hover-group", image.Rectangle{}
				for _, n := range r.AppendSemantics(nil) {
					find(n)
				}
				if row.Empty() || s.rowAt.Y != row.Min.Y {
					t.Fatalf("group anchor y %d, want drawn header %v", s.rowAt.Y, row)
				}
			}
		})
	}
}

func cardLabels(th *theme.Theme, c card) []string {
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Source:      r.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(400, 800)),
		Now:         time.Unix(1e9, 0),
	}
	drawCard(gtx, th, c, 1)
	r.Frame(&ops)
	var out []string
	var walk func(input.SemanticNode)
	walk = func(n input.SemanticNode) {
		if n.Desc.Label != "" {
			out = append(out, n.Desc.Label)
		}
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	for _, n := range r.AppendSemantics(nil) {
		walk(n)
	}
	return out
}

// TestHoverMatchesRowState checks that for every model.AgentState (plus
// Background, Resumes, TerminalRunning detail and multi-pane tabs), the hover
// card draws the exact same state label as the sidebar row, and checks the
// board card kind and pitwall ls --json state (which tracks the main pane).
func TestHoverMatchesRowState(t *testing.T) {
	th := theme.Dark()
	now := time.Unix(1e9, 0)
	resumes := now.Add(time.Hour)

	type tc struct {
		name      string
		setup     func() model.State
		wantLS    string
		wantBoard board.Kind
	}
	single := func(a model.Activity, pr *model.PR) func() model.State {
		return func() model.State {
			a.PaneID, a.WorkspaceID = "p1", "w1"
			if a.Provider == "" {
				a.Provider = model.ProviderAntigravity
			}
			a.UpdatedAt = now
			st := model.State{
				Sessions:   []model.Session{{ID: "s1", Name: "main", Order: []string{"w1"}}},
				Workspaces: []model.Workspace{{ID: "w1", SessionID: "s1", Name: "worker", NameSet: true, Tabs: []model.Tab{{ID: "t1", Layout: &lay.Node{Pane: "p1"}}}, ActiveTab: "t1"}},
				Panes:      []model.Pane{{ID: "p1", WorkspaceID: "w1", Provider: a.Provider}},
				Activities: []model.Activity{a},
			}
			if pr != nil {
				st.Workspaces[0].Branch = "feat/x"
				st.PRs = map[string]model.PR{"w1": *pr}
			}
			return st
		}
	}

	cases := []tc{
		{"pending-approval", single(model.Activity{State: model.StatePendingApproval, Detail: "Run make?"}, nil), "blocked", board.KindApproval},
		{"awaiting-input", single(model.Activity{State: model.StateAwaitingInput, Detail: "Pick one"}, nil), "blocked", board.KindInput},
		{"working", single(model.Activity{State: model.StateWorking}, nil), "working", board.KindWorking},
		{"working-background", single(model.Activity{State: model.StateWorking, Background: true, Detail: "Finished; waiting on subagent"}, nil), "working", board.KindWorking},
		{"connecting", single(model.Activity{State: model.StateConnecting}, nil), "working", board.KindWorking},
		{"plan-ready", single(model.Activity{State: model.StatePlanReady, Detail: "Approve plan"}, nil), "blocked", board.KindPlan},
		{"completed", single(model.Activity{State: model.StateCompleted, Detail: "All done"}, nil), "done", board.KindDone},
		{"completed-resumes", single(model.Activity{State: model.StateCompleted, Resumes: resumes}, nil), "done", board.KindLimit},
		{"error", single(model.Activity{State: model.StateError, Detail: "API error"}, nil), "done", board.KindError},
		{"terminal-running", single(model.Activity{State: model.StateTerminalRunning, Detail: "btop", Provider: model.ProviderClaude}, nil), "working", board.KindRunning},
		{"pr-open", single(model.Activity{State: model.StateCompleted}, &model.PR{State: model.PROpen}), "pr-open", board.KindPR},
		{"parked", single(model.Activity{State: model.StateParked}, nil), "parked", board.KindDone},
		{"watching", func() model.State {
			return model.State{
				Sessions: []model.Session{{ID: "s1", Name: "main", Order: []string{"w1"}}},
				Workspaces: []model.Workspace{
					{ID: "w1", SessionID: "s1", Name: "orch", NameSet: true, Tabs: []model.Tab{{ID: "t1", Layout: &lay.Node{Pane: "p1"}}}, ActiveTab: "t1"},
					{ID: "w2", SessionID: "s1", Name: "kid", NameSet: true, Parent: "w1", Tabs: []model.Tab{{ID: "t2", Layout: &lay.Node{Pane: "p2"}}}, ActiveTab: "t2"},
				},
				Panes: []model.Pane{
					{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
					{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderAntigravity},
				},
				Activities: []model.Activity{
					{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: now},
					{PaneID: "p2", WorkspaceID: "w2", Provider: model.ProviderAntigravity, State: model.StateWorking, UpdatedAt: now},
				},
			}
		}, "done", board.KindWatching},
		{"multi-pane-done-and-working", func() model.State {
			return model.State{
				Sessions: []model.Session{{ID: "s1", Name: "main", Order: []string{"w1"}}},
				Workspaces: []model.Workspace{
					{ID: "w1", SessionID: "s1", Name: "split", NameSet: true, Tabs: []model.Tab{{ID: "t1", Layout: &lay.Node{Children: []*lay.Node{{Pane: "p1"}, {Pane: "p2"}}}}}, ActiveTab: "t1"},
				},
				Panes: []model.Pane{
					{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
					{ID: "p2", WorkspaceID: "w1", Provider: model.ProviderCodex},
				},
				Activities: []model.Activity{
					{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: now},
					{PaneID: "p2", WorkspaceID: "w1", Provider: model.ProviderCodex, State: model.StateWorking, UpdatedAt: now},
				},
			}
		}, "done", board.KindWorking},
		{"multi-pane-done-and-background", func() model.State {
			return model.State{
				Sessions: []model.Session{{ID: "s1", Name: "main", Order: []string{"w1"}}},
				Workspaces: []model.Workspace{
					{ID: "w1", SessionID: "s1", Name: "split", NameSet: true, Tabs: []model.Tab{{ID: "t1", Layout: &lay.Node{Children: []*lay.Node{{Pane: "p1"}, {Pane: "p2"}}}}}, ActiveTab: "t1"},
				},
				Panes: []model.Pane{
					{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
					{ID: "p2", WorkspaceID: "w1", Provider: model.ProviderAntigravity},
				},
				Activities: []model.Activity{
					{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: now},
					{PaneID: "p2", WorkspaceID: "w1", Provider: model.ProviderAntigravity, State: model.StateWorking, Background: true, UpdatedAt: now},
				},
			}
		}, "done", board.KindWorking},
		{"multi-pane-error-beats-approval", func() model.State {
			return model.State{
				Sessions: []model.Session{{ID: "s1", Name: "main", Order: []string{"w1"}}},
				Workspaces: []model.Workspace{
					{ID: "w1", SessionID: "s1", Name: "split", NameSet: true, Tabs: []model.Tab{{ID: "t1", Layout: &lay.Node{Children: []*lay.Node{{Pane: "p1"}, {Pane: "p2"}}}}}, ActiveTab: "t1"},
				},
				Panes: []model.Pane{
					{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
					{ID: "p2", WorkspaceID: "w1", Provider: model.ProviderCodex},
				},
				Activities: []model.Activity{
					{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateError, Detail: "boom", UpdatedAt: now},
					{PaneID: "p2", WorkspaceID: "w1", Provider: model.ProviderCodex, State: model.StatePendingApproval, Detail: "Run make?", UpdatedAt: now},
				},
			}
		}, "done", board.KindApproval},
		{"multi-pane-asking-subrow", func() model.State {
			return model.State{
				Sessions: []model.Session{{ID: "s1", Name: "main", Order: []string{"w1"}}},
				Workspaces: []model.Workspace{
					{ID: "w1", SessionID: "s1", Name: "split", NameSet: true, Tabs: []model.Tab{{ID: "t1", Layout: &lay.Node{Children: []*lay.Node{{Pane: "p1"}, {Pane: "p2"}}}}}, ActiveTab: "t1"},
				},
				Panes: []model.Pane{
					{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
					{ID: "p2", WorkspaceID: "w1", Provider: model.ProviderCodex},
				},
				Activities: []model.Activity{
					{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
					{PaneID: "p2", WorkspaceID: "w1", Provider: model.ProviderCodex, State: model.StatePendingApproval, Detail: "Run make?", UpdatedAt: now},
				},
			}
		}, "working", board.KindApproval},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := c.setup()
			v := newView(layout.Context{Now: now}, th, &st, "s1", "")
			rowAct := v.rowActivity("w1")
			if rowAct == nil {
				t.Fatalf("rowActivity(w1) is nil")
			}
			rowMark := markOf(th, *rowAct)
			card := cardFor(v, st.Workspaces[0])
			if card.act == nil {
				t.Fatalf("card.act is nil, row has %+v", rowAct)
			}
			cardMark := markOf(th, *card.act)
			if cardMark.word != rowMark.word || cardMark.dot != rowMark.dot || cardMark.ring != rowMark.ring {
				t.Errorf("hover mark (%q, dot=%v, ring=%v) != row mark (%q, dot=%v, ring=%v)",
					cardMark.word, cardMark.dot, cardMark.ring, rowMark.word, rowMark.dot, rowMark.ring)
			}
			labels := cardLabels(th, card)
			// Verify the rendered state label itself matches rowMark.word (not
			// merely a detail or sub-pane label further down the card).
			stateIdx := 1 // after title when there is no folder/branch/PR
			if st.PRs["w1"].State != "" {
				stateIdx = 3 // title, branch, PR summary, then state
			}
			if len(labels) <= stateIdx || labels[stateIdx] != rowMark.word {
				t.Errorf("hover card state label at [%d] = %q (all %q), want row state %q", stateIdx, labels[min(stateIdx, len(labels)-1)], labels, rowMark.word)
			}

			bd := board.Derive(&st, board.Options{Session: "s1", Now: now})
			if got := bd.All["w1"].Kind; got != c.wantBoard {
				t.Errorf("board kind = %v, want %v", got, c.wantBoard)
			}
			lsRows := control.Tabs(st, "s1", nil)
			var gotLS string
			for _, r := range lsRows {
				if r.ID == "w1" {
					gotLS = r.State
				}
			}
			if gotLS != c.wantLS {
				t.Errorf("ls --json state = %q, want %q", gotLS, c.wantLS)
			}
		})
	}
}
