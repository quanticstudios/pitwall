package sidebar

import (
	"image"
	"math"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Request changes… on a Plan row opens an empty field; Enter sends its
// text for the plan's pane, and an empty field sends nothing.
func TestRequestChangesField(t *testing.T) {
	st := model.State{
		Workspaces: []model.Workspace{{ID: "w", Name: "Session"}},
		Panes:      []model.Pane{{ID: "p", WorkspaceID: "w", Provider: model.ProviderClaude}},
		Activities: []model.Activity{{PaneID: "p", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StatePlanReady}},
	}
	var s Sidebar
	var r input.Router
	var ops op.Ops
	frame := func() []Event {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(288, 600)), Now: time.Now()}
		_, events := s.Layout(gtx, theme.Dark(), &st, "", "w")
		r.Frame(&ops)
		return events
	}
	frame()
	if v := newView(layout.Context{}, theme.Dark(), &st, "", "w"); !s.planning(v, "w", false, v.activity["w"]) {
		t.Fatal("a Plan row shows no Request changes…")
	}
	for _, text := range []string{"  ", "split step 2"} {
		s.startReply("w", "p")
		frame()
		frame()
		if !s.Editing() || !r.Source().Focused(&s.editor) {
			t.Fatal("the reply field took no focus")
		}
		s.editor.SetText(text)
		r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
		events := frame()
		want := []Event{RequestChanges{PaneID: "p", Text: "split step 2"}}
		if text == "  " {
			want = nil
		}
		if !slices.Equal(events, want) || s.Editing() {
			t.Fatalf("%q sent %v, editing %v", text, events, s.Editing())
		}
	}
}

func TestRenameEndsWhenHiddenOrBlurred(t *testing.T) {
	for _, name := range []string{"visible session", "visible group", "collapsed", "deleted session", "deleted group", "detached", "blurred session", "blurred group"} {
		t.Run(name, func(t *testing.T) {
			st := model.State{
				Projects:   []model.Project{{ID: "g", Name: "Group", Kind: model.ProjectGroup}},
				Workspaces: []model.Workspace{{ID: "w", Name: "Session", ProjectID: "g"}},
			}
			var s Sidebar
			var r input.Router
			var ops op.Ops
			th := theme.Dark()
			frame := func() []Event {
				ops.Reset()
				gtx := layout.Context{Ops: &ops, Source: r.Source(),
					Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(288, 600)), Now: time.Now()}
				_, events := s.Layout(gtx, th, &st, "", "w")
				r.Frame(&ops)
				return events
			}
			frame()
			group := name == "visible group" || name == "deleted group" || name == "blurred group"
			if group {
				s.startRename("", "g", "Group")
			} else {
				s.startRename("w", "", "Session")
			}
			frame()
			frame()
			if !s.Editing() || !r.Source().Focused(&s.editor) {
				t.Fatal("visible rename did not retain editor focus")
			}
			switch name {
			case "collapsed":
				s.expanded["g"] = false
			case "deleted session":
				st.Workspaces = nil
				r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
			case "deleted group":
				st.Projects = nil
				r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
			case "detached":
				st.Workspaces[0].Detached = true
			case "blurred session", "blurred group":
				r.Source().Execute(key.FocusCmd{})
			}
			if events := frame(); len(events) != 0 {
				t.Fatalf("cancel emitted events: %v", events)
			}
			want := name == "visible session" || name == "visible group"
			if s.Editing() != want {
				t.Fatalf("Editing() = %v, want %v", s.Editing(), want)
			}
		})
	}
}

func TestRelTime(t *testing.T) {
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		-time.Minute:     "just now",
		4 * time.Second:  "just now",
		42 * time.Second: "42s ago",
		59 * time.Minute: "59m ago",
		3 * time.Hour:    "3h ago",
		50 * time.Hour:   "2d ago",
	} {
		if got := relTime(now, now.Add(-d)); got != want {
			t.Errorf("relTime(-%v) = %q, want %q", d, got, want)
		}
	}
	if got := relTime(now, time.Time{}); got != "" {
		t.Errorf("zero time = %q", got)
	}
}

func TestShortTime(t *testing.T) {
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		-time.Minute:       "now",
		4 * time.Second:    "now",
		42 * time.Second:   "42s",
		3 * time.Minute:    "3m",
		time.Hour:          "1h",
		4 * 24 * time.Hour: "4d",
	} {
		if got := shortTime(now, now.Add(-d)); got != want {
			t.Errorf("shortTime(-%v) = %q, want %q", d, got, want)
		}
	}
	if got := shortTime(now, time.Time{}); got != "" {
		t.Errorf("zero time = %q", got)
	}
	// Exported RelTime stays verbose for hover cards and external callers.
	if got := RelTime(now, now.Add(-3*time.Minute)); got != "3m ago" {
		t.Errorf("RelTime = %q, want 3m ago", got)
	}
}

func TestGroupHeaderHeight(t *testing.T) {
	h := newDragHarness(t)
	g := h.elem('g', "g1")
	if got := g.bot - g.head; got != 32 {
		t.Fatalf("group header height = %d, want 32", got)
	}
}

// QuietText names a working agent's still stretch in minutes, then hours,
// and nothing for any other state.
func TestQuietText(t *testing.T) {
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		state model.AgentState
		ago   time.Duration
		want  string
	}{
		{model.StateWorking, 20 * time.Minute, "quiet 20m"},
		{model.StateWorking, 59*time.Minute + 59*time.Second, "quiet 59m"},
		{model.StateWorking, 3*time.Hour + time.Minute, "quiet 3h"},
		{model.StateWorking, 0, ""}, // zero QuietSince
		{model.StatePlanReady, 30 * time.Minute, ""},
	} {
		a := &model.Activity{State: c.state}
		if c.ago > 0 {
			a.QuietSince = now.Add(-c.ago)
		}
		if got := QuietText(now, a); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.state, c.ago, got, c.want)
		}
	}
	if got := QuietText(now, nil); got != "" {
		t.Errorf("no activity: %q", got)
	}
	// A repeated error says more than a still screen.
	a := &model.Activity{State: model.StateWorking, QuietSince: now.Add(-time.Hour), Repeats: 7, Repeating: "magick not found"}
	if got := QuietText(now, a); got != "same error 7×" {
		t.Errorf("repeats: %q", got)
	}
}

func TestStateColors(t *testing.T) {
	th := &theme.Theme{Sidebar: theme.Hex("#08090c"), Red: theme.Hex("#ff6b6b"), Yellow: theme.Hex("#ffc533"),
		Blue: theme.Hex("#57c1ff"), Purple: theme.Hex("#bd93ff"), Green: theme.Hex("#59d499"),
		Primary: theme.Hex("#2997ff"), SurfaceSecondary: theme.Hex("#1c1f26")}
	th.StatePROpen = theme.Hex("#4fbf88")
	for s, want := range map[model.AgentState]any{
		model.StateError: th.Red, model.StatePendingApproval: th.Yellow, model.StateAwaitingInput: th.Yellow,
		model.StateWorking: th.Blue, model.StateConnecting: th.Blue, model.StateWatching: th.Blue, model.StatePlanReady: th.Purple,
		model.StateCompleted: th.Green, model.StateTerminalRunning: th.Green, model.StatePROpen: th.StatePROpen,
	} {
		if got := StateColor(th, s); got != want {
			t.Errorf("StateColor(%s) = %v, want %v", s, got, want)
		}
	}
}

func TestParsePathArc(t *testing.T) {
	// lucide git-branch: "M15 6a9 9 0 0 0-9 9" is a quarter circle around (15, 15).
	segs := parsePath("M15 6a9 9 0 0 0-9 9V3")
	if len(segs) != 3 || segs[1].op != 'A' || segs[2].op != 'L' {
		t.Fatalf("segs = %+v", segs)
	}
	if c := segs[1].pts[0]; c.Sub(f32.Pt(15, 15)).X > 1e-3 || c.Sub(f32.Pt(15, 15)).Y > 1e-3 {
		t.Errorf("center = %v", c)
	}
	if a := segs[1].angle; math.Abs(float64(a)+math.Pi/2) > 1e-3 {
		t.Errorf("sweep = %v, want -pi/2", a)
	}
	if end := segs[2].pts[0]; end != f32.Pt(6, 3) {
		t.Errorf("V3 ended at %v", end)
	}
}

// Every agent pitwall recognizes has a name and a mark the parser reads.
func TestAgentMarks(t *testing.T) {
	if got := AgentName("agent:My agent"); got != "My agent" {
		t.Errorf("self-reported label = %q", got)
	}
	for _, d := range []string{icClaude, icOpenAI, icGemini, icCursor, icOpenCode, icAmp, icAider, icOmp} {
		if len(parsePath(d)) == 0 { // panics on a command the parser lacks
			t.Errorf("empty path %.20s", d)
		}
	}
	for _, p := range model.Agents {
		if AgentName(p) == "" {
			t.Errorf("%s has no name", p)
		}
	}
}

func TestProjectIcons(t *testing.T) {
	var s Sidebar
	if len(projectIcons) != len(s.iconBtn) {
		t.Fatalf("%d icons, %d buttons", len(projectIcons), len(s.iconBtn))
	}
	for _, ic := range projectIcons {
		if len(parsePath(ic.d)) == 0 { // panics on a command the parser lacks
			t.Errorf("%s: empty path", ic.name)
		}
	}
	if projectIcon("code") == icFolder || projectIcon("no-such-icon") != icFolder || projectIcon("") != icFolder {
		t.Error("projectIcon lookup or fallback is wrong")
	}
}

func TestPillText(t *testing.T) {
	run := model.Activity{Provider: model.ProviderTerminal, State: model.StateTerminalRunning, Detail: "go"}
	if PillText(run) != "go" {
		t.Errorf("running terminal pill = %q", PillText(run))
	}
	run.Detail = ""
	if PillText(run) != "Running" {
		t.Errorf("no command = %q", PillText(run))
	}
	y, m, d := time.Now().Date()
	today := time.Date(y, m, d, 15, 4, 0, 0, time.Local)
	for _, tc := range []struct {
		a    model.Activity
		want string
	}{
		{model.Activity{Provider: model.ProviderClaude, State: model.StatePendingApproval}, "Approval"},
		{model.Activity{Provider: model.ProviderClaude, State: model.StateAwaitingInput}, "Input"},
		{model.Activity{Provider: model.ProviderClaude, State: model.StateCompleted}, "Done"},
		{model.Activity{Provider: model.ProviderClaude, State: model.StateWorking}, "Working"},
		{model.Activity{Provider: model.ProviderCodex, State: model.StateError, Resumes: today}, "Resumes 15:04"},
		{model.Activity{Provider: model.ProviderCodex, State: model.StateError, Resumes: today.AddDate(0, 0, 2)}, today.AddDate(0, 0, 2).Format("Resumes Mon 15:04")},
	} {
		if got := PillText(tc.a); got != tc.want {
			t.Errorf("PillText(%+v) = %q, want %q", tc.a, got, tc.want)
		}
	}
}

// TestSelection walks plain, Ctrl and Shift clicks over ungrouped w1..w3
// and w4 in an expanded group.
func TestSelection(t *testing.T) {
	st := &model.State{
		Projects: []model.Project{{ID: "g", Name: "g", Kind: model.ProjectGroup}},
		Workspaces: []model.Workspace{
			{ID: "w4", ProjectID: "g"}, {ID: "w1"}, {ID: "w2"}, {ID: "w3", ProjectID: "gone"},
		},
	}
	s := Sidebar{expanded: map[string]bool{"g": true}, selected: map[string]bool{}}
	v := newView(layout.Context{}, theme.Dark(), st, "", "w1")
	if got := s.order(v); !slices.Equal(got, []string{"w1", "w2", "w3", "w4"}) {
		t.Fatalf("order %v", got)
	}
	picked := func() []string {
		var out []string
		for _, id := range s.order(v) {
			if s.selected[id] {
				out = append(out, id)
			}
		}
		return out
	}
	s.click(v, "w3", key.ModShortcut)
	if got := picked(); !slices.Equal(got, []string{"w1", "w3"}) {
		t.Fatalf("Ctrl+click from the open session: %v", got)
	}
	if len(s.events) != 0 {
		t.Fatalf("Ctrl+click selected a session: %v", s.events)
	}
	s.click(v, "w4", key.ModShift)
	if got := picked(); !slices.Equal(got, []string{"w3", "w4"}) {
		t.Fatalf("Shift+click from the anchor: %v", got)
	}
	if got := s.targets(v, "w4"); !slices.Equal(got, []string{"w4", "w3"}) {
		t.Fatalf("targets in state order: %v", got)
	}
	if got := s.targets(v, "w2"); !slices.Equal(got, []string{"w2"}) {
		t.Fatalf("a row outside the selection targets itself: %v", got)
	}
	s.click(v, "w2", 0)
	if len(s.selected) != 0 || len(s.events) != 1 || s.events[0] != (SelectWorkspace{WorkspaceID: "w2"}) {
		t.Fatalf("plain click: %v %v", s.selected, s.events)
	}
}

// TestAgentOf: an idle agent still names its tab; with two agents the one
// with the highest-priority activity wins; a plain shell has none.
func TestAgentOf(t *testing.T) {
	st := &model.State{
		Workspaces: []model.Workspace{{ID: "idle"}, {ID: "two"}, {ID: "shell"}},
		Panes: []model.Pane{
			{ID: "p1", WorkspaceID: "idle", Provider: model.ProviderClaude},
			{ID: "p2", WorkspaceID: "two", Provider: model.ProviderClaude},
			{ID: "p3", WorkspaceID: "two", Provider: model.ProviderCodex},
			{ID: "p4", WorkspaceID: "shell"},
		},
		Activities: []model.Activity{
			{PaneID: "p2", WorkspaceID: "two", Provider: model.ProviderClaude, State: model.StateCompleted},
			{PaneID: "p3", WorkspaceID: "two", Provider: model.ProviderCodex, State: model.StatePendingApproval},
			{PaneID: "p4", WorkspaceID: "shell", Provider: model.ProviderTerminal, State: model.StateTerminalRunning},
		},
	}
	for ws, want := range map[string]model.Provider{"idle": model.ProviderClaude, "two": model.ProviderCodex, "shell": ""} {
		if got := AgentOf(st, model.Workspace{ID: ws}); got != want {
			t.Errorf("%s: %q, want %q", ws, got, want)
		}
	}
}

// TestCloseButton: "×" at the right of a hovered row closes the tab; the
// same spot on a row that wasn't hovered (no × drawn) closes nothing.
func TestCloseButton(t *testing.T) {
	h := newDragHarness(t)
	row := h.at("u2", 40) // line 2's centre
	row.X = float32(288 - listPad - 16)
	closes := func(evs []Event) bool {
		for _, e := range evs {
			if c, ok := e.(CloseTab); ok && c.WorkspaceID == "u2" {
				return true
			}
		}
		return false
	}
	if evs := append(h.pointer(pointer.Press, row), h.pointer(pointer.Release, row)...); closes(evs) {
		t.Fatal("a click where the hidden × sits closed the tab")
	}
	h.s.closeMenus()
	h.r.Queue(pointer.Event{Kind: pointer.Move, Position: row, Source: pointer.Mouse})
	h.frame()
	if evs := append(h.pointer(pointer.Press, row), h.pointer(pointer.Release, row)...); !closes(evs) {
		t.Fatal("clicking × on the hovered row did not close the tab")
	}
}

// TestRows: the rows goto_tab_N counts skip detached tabs and collapsed
// groups, and the active tab's group opens as Layout opens it.
func TestRows(t *testing.T) {
	st := &model.State{
		Projects: []model.Project{{ID: "g1", Kind: model.ProjectGroup}, {ID: "g2", Kind: model.ProjectGroup}},
		Workspaces: []model.Workspace{
			{ID: "a"}, {ID: "x", Detached: true}, {ID: "b"},
			{ID: "c", ProjectID: "g1"}, {ID: "d", ProjectID: "g2"}, {ID: "e", ProjectID: "g2"},
		},
	}
	var s Sidebar
	if got := s.Rows(st, "", "a"); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("groups collapsed: %v", got)
	}
	if got := s.Rows(st, "", "e"); !slices.Equal(got, []string{"a", "b", "d", "e"}) {
		t.Fatalf("active in g2: %v", got)
	}
	s.expanded["g2"] = false // the user collapsed it
	if got := s.Rows(st, "", "e"); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("g2 collapsed again: %v", got)
	}
}

// TestReviewBlocked: the diff needs a base branch, and a pull request also
// needs gh, a branch other than the base and a commit ahead of it.
func TestReviewBlocked(t *testing.T) {
	base := model.BranchStats{Ahead: 1, MergeStatus: model.MergeClean, Base: "refs/remotes/origin/main"}
	for _, c := range []struct {
		name     string
		branch   string
		stats    model.BranchStats
		gh       bool
		diff, pr string
	}{
		{"ready", "feature", base, true, "", ""},
		{"no gh", "feature", base, false, "", "no gh CLI"},
		{"default branch", "main", base, true, "", "on main"},
		{"detached HEAD", "", base, true, "", "no branch"},
		{"no commits", "feature", model.BranchStats{MergeStatus: model.MergeUpToDate, Base: "refs/heads/main"}, true, "", "no commits"},
		{"old daemon", "feature", model.BranchStats{Ahead: 1, MergeStatus: model.MergeClean}, true, "restart daemon", "restart daemon"},
		{"no base", "feature", model.BranchStats{}, true, "no base branch", "no base branch"},
	} {
		ws := model.Workspace{ID: "w", Branch: c.branch}
		st := model.State{Workspaces: []model.Workspace{ws}, Stats: map[string]model.BranchStats{"w": c.stats}}
		if diff, pr := ReviewBlocked(&st, ws, c.gh); diff != c.diff || pr != c.pr {
			t.Errorf("%s: %q, %q; want %q, %q", c.name, diff, pr, c.diff, c.pr)
		}
	}
}

// An opt item that does not fit drops out with its gap, the later ones
// kept first, so a row's extras never run under what is drawn beside it.
func TestHrowDropsOpt(t *testing.T) {
	box := func(w int) layout.Widget {
		return func(layout.Context) layout.Dimensions { return layout.Dimensions{Size: image.Pt(w, 10)} }
	}
	row := func(maxW int) int {
		gtx := layout.Context{Ops: new(op.Ops), Constraints: layout.Constraints{Max: image.Pt(maxW, 10)}}
		return hrowFit(gtx, 10, 10, item{shrink: true, w: box(0)}, item{opt: true, w: box(30)}, item{opt: true, w: box(40)}, item{w: box(20)}).Size.X
	}
	if got := row(100); got != 80 {
		t.Errorf("width %d, want 80: the first opt dropped", got)
	}
	if got := row(200); got != 120 {
		t.Errorf("width %d, want 120: all fit", got)
	}
	// An opt item that would shrink to its room, as a label cuts itself,
	// still drops when its whole width does not fit.
	squeeze := func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: image.Pt(min(50, gtx.Constraints.Max.X), 10)}
	}
	gtx := layout.Context{Ops: new(op.Ops), Constraints: layout.Constraints{Max: image.Pt(60, 10)}}
	if got := hrowFit(gtx, 10, 0, item{w: box(30)}, item{opt: true, w: squeeze}).Size.X; got != 30 {
		t.Errorf("width %d, want 30: the squeezed opt dropped", got)
	}
}

// A shrink item with a min keeps that much before the opt items get room,
// so a branch name is cut, never crushed away by the chips after it.
func TestHrowShrinkMin(t *testing.T) {
	box := func(w int) layout.Widget {
		return func(layout.Context) layout.Dimensions { return layout.Dimensions{Size: image.Pt(w, 10)} }
	}
	var got int
	branch := func(gtx layout.Context) layout.Dimensions {
		got = min(120, gtx.Constraints.Max.X)
		return layout.Dimensions{Size: image.Pt(got, 10)}
	}
	gtx := layout.Context{Ops: new(op.Ops), Constraints: layout.Constraints{Max: image.Pt(100, 10)}}
	// Without the min the two chips take all 100px and the branch none.
	hrowFit(gtx, 10, 0, item{shrink: true, min: 40, w: branch}, item{opt: true, w: box(50)}, item{opt: true, w: box(50)})
	if got != 50 {
		t.Errorf("branch %d wide, want 50 with one chip dropped", got)
	}
	hrowFit(gtx, 10, 0, item{shrink: true, w: branch}, item{opt: true, w: box(50)}, item{opt: true, w: box(50)})
	if got != 0 {
		t.Errorf("branch without a min %d wide, want 0", got)
	}
	short := func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: image.Pt(min(20, gtx.Constraints.Max.X), 10)}
	}
	if w := hrowFit(gtx, 10, 0, item{shrink: true, min: 40, w: short}, item{opt: true, w: box(80)}).Size.X; w != 100 {
		t.Errorf("a short branch reserved more than itself: row %d, want 100", w)
	}
}

// A group header counts its tabs that need the user, then those working,
// then those done and unseen; each tab once, its workers too, and an idle
// tab not at all.
func TestGroupSummary(t *testing.T) {
	act := func(s model.AgentState) *model.Activity { return &model.Activity{State: s} }
	v := &view{
		byProject: map[string][]model.Workspace{"g": {{ID: "plan"}, {ID: "ask"}, {ID: "work"}, {ID: "done"}, {ID: "idle"}, {ID: "orch"}}},
		kids:      map[string][]model.Workspace{"orch": {{ID: "w1"}, {ID: "w2"}}},
		activity: map[string]*model.Activity{
			"plan": act(model.StatePlanReady), "ask": act(model.StatePendingApproval), "work": act(model.StateWorking),
			"done": act(model.StateCompleted), "idle": nil, "orch": act(model.StateWatching),
			"w1": act(model.StateConnecting), "w2": act(model.StateAwaitingInput),
		},
		// An unseen question counts as needing the user, not twice.
		unseen: map[string]*model.Activity{"done": act(model.StateCompleted), "w2": act(model.StateAwaitingInput)},
	}
	got := groupSummary(v, v.groupTabs("g"))
	want := []stateCount{{model.StatePendingApproval, 3}, {model.StateWorking, 2}, {model.StateCompleted, 1}}
	if !slices.Equal(got, want) {
		t.Fatalf("summary %v, want %v", got, want)
	}
	if got := groupSummary(v, []model.Workspace{{ID: "idle"}}); len(got) != 0 {
		t.Fatalf("an idle group shows %v", got)
	}
}

func TestWaitingText(t *testing.T) {
	now := time.Now()
	a := model.Activity{State: model.StatePendingApproval, UpdatedAt: now.Add(-2 * time.Hour)}
	if got := waitingText(now, &a); got != "Waiting 2h" {
		t.Fatalf("wait: %q", got)
	}
	a.State = model.StateError
	if got := waitingText(now, &a); got != "" {
		t.Fatalf("error is not an unanswered prompt: %q", got)
	}
}
