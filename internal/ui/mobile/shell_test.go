//go:build !android

package mobile

import (
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
)

func runShellFrame(a *App, r *input.Router, now time.Time) []string {
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Source:      r.Source(),
		Now:         now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(360, 760)),
	}
	a.layoutFrame(gtx)
	r.Frame(&ops)
	var labels []string
	for _, n := range r.AppendSemantics(nil) {
		if n.Desc.Label != "" {
			labels = append(labels, n.Desc.Label)
		}
	}
	return labels
}

func TestFloatingPromptBoxOpensNewTabWithTextAndMachine(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.fleet.Client("b").Server = ":"
	a.fleet.Client("l").Server = ":"
	var r input.Router

	// Tabs screen defaults to first online Start-capable machine (box).
	runShellFrame(a, &r, now)
	if id, name := a.targetNewMachine(); id != "b" || name != "box" {
		t.Fatalf("default target = (%q, %q), want (b, box)", id, name)
	}

	// Touching the laptop section switches the floating box target to laptop.
	a.list.btn("m:l").Click()
	runShellFrame(a, &r, now)
	if id, name := a.targetNewMachine(); id != "l" || name != "laptop" {
		t.Fatalf("after touching laptop, target = (%q, %q), want (l, laptop)", id, name)
	}

	// Typing text and tapping Send opens newtab.go with machine and text prefilled.
	a.list.prompt.SetText("Fix the retry loop")
	a.list.promptSend.Click()
	runShellFrame(a, &r, now)
	if !a.form.on {
		t.Fatal("floating box send did not open New tab form")
	}
	if a.form.machine != "l" {
		t.Fatalf("form machine = %q, want l", a.form.machine)
	}
	if got := a.form.brief.Text(); got != "Fix the retry loop" {
		t.Fatalf("form brief = %q, want Fix the retry loop", got)
	}
	if got := a.list.prompt.Text(); got != "" {
		t.Fatalf("floating box not cleared after opening form: %q", got)
	}

	// Agents screen opens New tab with text filled in too.
	a.form = newForm{}
	a.list.feed = true
	runShellFrame(a, &r, now)
	a.list.prompt.SetText("Audit alerts")
	a.list.promptAdd.Click()
	runShellFrame(a, &r, now)
	if !a.form.on || a.form.brief.Text() != "Audit alerts" {
		t.Fatalf("Agents floating box: on=%v brief=%q", a.form.on, a.form.brief.Text())
	}
}

func TestTabsGroupFoldAndInlineApproval(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.fleet.Client("b").Server = ":"
	var r input.Router

	labels := runShellFrame(a, &r, now)
	if !slices.Contains(labels, "Add rate limits") || !slices.Contains(labels, "Allow") || !slices.Contains(labels, "Deny") {
		t.Fatalf("Tabs initial labels missing approval row or inline actions: %v", labels)
	}

	// Inline Allow answers without opening chat.
	a.list.tabBtn(phone.NS("b", "rate")).allow.Click()
	runShellFrame(a, &r, now)
	if a.chat != nil {
		t.Fatalf("inline Allow opened chat %q", a.chat.pane)
	}

	// Tapping the api group header folds its child tabs away; tapping again unfolds them.
	gid := "s:b/demo/g:api"
	a.list.btn("g:" + gid).Click()
	labels = runShellFrame(a, &r, now)
	if !a.list.folded[gid] {
		t.Fatal("api group did not fold")
	}
	if slices.Contains(labels, "Add rate limits") {
		t.Fatalf("folded api group still rendered child tab: %v", labels)
	}
	a.list.btn("g:" + gid).Click()
	labels = runShellFrame(a, &r, now)
	if a.list.folded[gid] || !slices.Contains(labels, "Add rate limits") {
		t.Fatalf("api group did not unfold: folded=%v labels=%v", a.list.folded[gid], labels)
	}
}

func TestMoreMenuOpensMachinesAndTogglesSearch(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalAgentsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	var r input.Router

	runShellFrame(a, &r, now)
	a.list.searchBtn.Click()
	runShellFrame(a, &r, now)
	if !a.triage.searching {
		t.Fatal("search round button did not open Agents search")
	}

	a.list.moreBtn.Click()
	runShellFrame(a, &r, now)
	if a.list.menu != "more" {
		t.Fatalf("more button menu = %q, want more", a.list.menu)
	}
	a.list.moreMachines.Click()
	runShellFrame(a, &r, now)
	if !a.machines || a.list.menu != "" {
		t.Fatalf("Machines from more menu: machines=%v menu=%q", a.machines, a.list.menu)
	}
}

func TestMachinesRowsExpandRemoveAndCheckDaily(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	dir := t.TempDir()
	ms := []phone.Machine{
		{ID: "d", Name: "desktop", Server: "https://desktop.invalid"},
		{ID: "b", Name: "box", Server: "https://box.invalid"},
	}
	if err := phone.SaveMachines(dir, ms); err != nil {
		t.Fatal(err)
	}
	a := &App{
		th:       Theme(),
		dir:      dir,
		w:        new(app.Window),
		ui:       make(chan func(), 16),
		machines: true,
		fleet:    phone.NewFleet(ms),
		links: map[string]*link{
			"d": {m: ms[0], online: true, conn: new(phone.Conn), hello: phone.Hello{Version: "v0.6.0"}},
			"b": {m: ms[1], online: true, conn: new(phone.Conn), hello: phone.Hello{Version: "v0.6.0"}},
		},
	}
	a.updates.settings.CheckUpdates = true
	var r input.Router

	runShellFrame(a, &r, now)
	// Tapping a machine row expands its inline rename/remove detail.
	a.mach.rows["d"].Click()
	runShellFrame(a, &r, now)
	if a.mach.expanded != "d" {
		t.Fatalf("expanded = %q, want d", a.mach.expanded)
	}

	// Check daily dropdown switches from On to Off and persists.
	a.mach.dailyBtn.Click()
	runShellFrame(a, &r, now)
	if a.mach.menu != "daily" {
		t.Fatalf("menu = %q, want daily", a.mach.menu)
	}
	a.mach.dailyOff.Click()
	runShellFrame(a, &r, now)
	if a.updates.settings.CheckUpdates || a.mach.menu != "" {
		t.Fatalf("CheckUpdates=%v menu=%q, want false / empty", a.updates.settings.CheckUpdates, a.mach.menu)
	}

	// Two-tap Remove deletes the machine.
	a.mach.remove["d"].Click()
	runShellFrame(a, &r, now)
	if a.mach.armed != "d" || len(a.fleet.Machines) != 2 {
		t.Fatalf("first remove tap: armed=%q machines=%d", a.mach.armed, len(a.fleet.Machines))
	}
	a.mach.remove["d"].Click()
	runShellFrame(a, &r, now)
	if len(a.fleet.Machines) != 1 || a.fleet.Machines[0].ID != "b" {
		t.Fatalf("second remove tap left machines %+v", a.fleet.Machines)
	}

	// Add machine row enters pairing flow.
	a.mach.add.Click()
	runShellFrame(a, &r, now)
	if !a.adding {
		t.Fatal("Add machine row did not open pairing")
	}
}

func TestAgentsCardLaterAndWhyButtons(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalAgentsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	for _, l := range a.links {
		l.conn = new(phone.Conn)
	}
	var r input.Router

	runShellFrame(a, &r, now)
	c := a.triage.card(phone.NS("b", "p-arke"))
	c.why.Click()
	runShellFrame(a, &r, now)
	if !c.explained {
		t.Fatal("Why? button did not toggle explanation")
	}
	c.later.Click()
	runShellFrame(a, &r, now)
	if _, ok := a.updates.settings.Later[phone.NS("b", "p-arke")]; !ok {
		t.Fatalf("Later button did not defer arke: %v", a.updates.settings.Later)
	}
	if a.chat != nil {
		t.Fatalf("Later button opened chat %q", a.chat.pane)
	}
}

func TestTitleCollapseFraction(t *testing.T) {
	cases := []struct {
		name    string
		offset  int
		travel  int
		reduced bool
		want    float32
	}{
		{name: "zero travel", offset: 40, travel: 0, want: 0},
		{name: "negative travel", offset: 40, travel: -10, want: 0},
		{name: "overscroll negative", offset: -12, travel: 100, want: 0},
		{name: "at top", offset: 0, travel: 100, want: 0},
		{name: "quarter", offset: 25, travel: 100, want: 0.25},
		{name: "midpoint", offset: 50, travel: 100, want: 0.5},
		{name: "exact travel", offset: 100, travel: 100, want: 1},
		{name: "past travel", offset: 240, travel: 100, want: 1},
		{name: "reduced at top", offset: 0, travel: 100, reduced: true, want: 0},
		{name: "reduced below midpoint", offset: 49, travel: 100, reduced: true, want: 0},
		{name: "reduced at midpoint", offset: 50, travel: 100, reduced: true, want: 1},
		{name: "reduced past travel", offset: 150, travel: 100, reduced: true, want: 1},
	}
	for _, tc := range cases {
		if got := titleCollapseFraction(tc.offset, tc.travel, tc.reduced); got != tc.want {
			t.Errorf("%s: titleCollapseFraction(%d, %d, %v) = %v, want %v", tc.name, tc.offset, tc.travel, tc.reduced, got, tc.want)
		}
	}

	posCases := []struct {
		pos    layout.Position
		travel int
		want   int
	}{
		{pos: layout.Position{First: 0, Offset: -10}, travel: 100, want: 0},
		{pos: layout.Position{First: 0, Offset: 0}, travel: 100, want: 0},
		{pos: layout.Position{First: 0, Offset: 42}, travel: 100, want: 42},
		{pos: layout.Position{First: 0, Offset: 140}, travel: 100, want: 100},
		{pos: layout.Position{First: 1, Offset: 0}, travel: 100, want: 100},
		{pos: layout.Position{First: 4, Offset: 18}, travel: 100, want: 100},
		{pos: layout.Position{First: 2, Offset: 5}, travel: 0, want: 0},
	}
	for _, tc := range posCases {
		if got := listScrollOffset(tc.pos, tc.travel); got != tc.want {
			t.Errorf("listScrollOffset(%+v, %d) = %d, want %d", tc.pos, tc.travel, got, tc.want)
		}
	}
}

func TestCollapsedTitleOpensSessionSwitcher(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)

	t.Run("agents", func(t *testing.T) {
		a := proposalAgentsApp(Theme(), now)
		a.w, a.ui = new(app.Window), make(chan func(), 16)
		var r input.Router

		// At top: session chip is shown, collapsed title button is hidden.
		labels := runShellFrame(a, &r, now)
		if !slices.Contains(labels, "Session main") {
			t.Fatalf("at top, expected Session main label, got %v", labels)
		}
		if slices.Contains(labels, "Agents — switch session") {
			t.Fatalf("at top, collapsed title should be hidden: %v", labels)
		}

		// Scroll past the title band so the large title collapses into the top bar.
		a.triage.list.Position = layout.Position{First: 1, Offset: 10}
		labels = runShellFrame(a, &r, now)
		if slices.Contains(labels, "Session main") {
			t.Fatalf("when collapsed, Session main chip should be hidden, got %v", labels)
		}
		if !slices.Contains(labels, "Agents — switch session") {
			t.Fatalf("when collapsed, collapsed title missing: %v", labels)
		}

		// Tapping the collapsed title opens the session switcher.
		a.list.collapsedTitle.Click()
		runShellFrame(a, &r, now)
		if a.list.menu != "sessions" {
			t.Fatalf("tapping collapsed Agents title: menu = %q, want sessions", a.list.menu)
		}

		// Scrolling back to top restores the session chip and hides collapsed title.
		a.list.menu = ""
		a.triage.list.Position = layout.Position{}
		labels = runShellFrame(a, &r, now)
		if !slices.Contains(labels, "Session main") {
			t.Fatalf("after scrolling back to top, Session main missing: %v", labels)
		}
		if slices.Contains(labels, "Agents — switch session") {
			t.Fatalf("back at top, collapsed title should be hidden: %v", labels)
		}
	})

	t.Run("tabs", func(t *testing.T) {
		a := proposalTabsScrollApp(Theme(), now)
		a.w, a.ui = new(app.Window), make(chan func(), 16)
		var r input.Router

		labels := runShellFrame(a, &r, now)
		if !slices.Contains(labels, "Session demo") {
			t.Fatalf("at top, expected Session demo label, got %v", labels)
		}
		if slices.Contains(labels, "Tabs — switch session") {
			t.Fatalf("at top, collapsed title should be hidden: %v", labels)
		}

		a.list.tabsList.Position = layout.Position{First: 1, Offset: 10}
		labels = runShellFrame(a, &r, now)
		if slices.Contains(labels, "Session demo") {
			t.Fatalf("when collapsed, Session demo chip should be hidden, got %v", labels)
		}
		if !slices.Contains(labels, "Tabs — switch session") {
			t.Fatalf("when collapsed, collapsed title missing: %v", labels)
		}

		a.list.collapsedTitle.Click()
		runShellFrame(a, &r, now)
		if a.list.menu != "sessions" {
			t.Fatalf("tapping collapsed Tabs title: menu = %q, want sessions", a.list.menu)
		}
	})

	t.Run("machines", func(t *testing.T) {
		a := proposalMachinesScrollApp(Theme(), now)
		a.w, a.ui = new(app.Window), make(chan func(), 16)
		var r input.Router

		runShellFrame(a, &r, now)
		if a.mach.list.Position.First != 0 || a.mach.list.Position.Offset != 0 {
			t.Fatalf("machines initial position = %+v, want zero", a.mach.list.Position)
		}
		a.mach.list.Position = layout.Position{First: 1, Offset: 10}
		runShellFrame(a, &r, now)
		if a.mach.list.Position.First < 1 {
			t.Fatalf("machines did not stay scrolled past spacer: %+v", a.mach.list.Position)
		}
	})

	t.Run("reduced_motion", func(t *testing.T) {
		prev := anim.Reduced()
		anim.SetReduced(true)
		t.Cleanup(func() { anim.SetReduced(prev) })

		a := proposalAgentsApp(Theme(), now)
		a.w, a.ui = new(app.Window), make(chan func(), 16)
		var r input.Router

		// Below midpoint: stays expanded (session chip still present, collapsed title hidden).
		a.triage.list.Position = layout.Position{First: 0, Offset: 20}
		labels := runShellFrame(a, &r, now)
		if !slices.Contains(labels, "Session main") || slices.Contains(labels, "Agents — switch session") {
			t.Fatalf("reduced motion below midpoint: labels = %v", labels)
		}

		// Past midpoint: snaps straight to collapsed (session chip gone, collapsed title shown).
		a.triage.list.Position = layout.Position{First: 1, Offset: 0}
		labels = runShellFrame(a, &r, now)
		if slices.Contains(labels, "Session main") || !slices.Contains(labels, "Agents — switch session") {
			t.Fatalf("reduced motion collapsed: labels = %v", labels)
		}
	})
}

func tapShellLabel(t *testing.T, r *input.Router, label string) {
	t.Helper()
	for _, n := range r.AppendSemantics(nil) {
		if n.Desc.Label != label {
			continue
		}
		b := n.Desc.Bounds
		center := b.Min.Add(b.Max).Div(2)
		center.X = b.Min.X + b.Dx()/4 // Stay clear of inline controls on wide rows.
		pos := f32.Pt(float32(center.X), float32(center.Y))
		r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: pos},
			pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 1, Position: pos})
		return
	}
	t.Fatalf("no tap target %q", label)
}

func workerTabsApp(now time.Time, tabs ...remote.Tab) *App {
	ms := []phone.Machine{{ID: "b", Name: "box"}}
	a := &App{th: Theme(), links: map[string]*link{"b": {m: ms[0], online: true}}, fleet: phone.NewFleet(ms)}
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	for i := range tabs {
		tabs[i].At = now.UnixNano()
	}
	a.fleet.Set("b", tabs)
	a.refresh()
	return a
}

func workerTab(id, name, parent, state string) remote.Tab {
	t := remote.Tab{ID: id, Repo: "app", Branch: "b-" + id, Icon: remote.NoIcon, Parent: parent}
	t.Pane, t.Tab, t.Session, t.Agent, t.State = "p-"+id, name, "demo", "claude", state
	return t
}

func TestTabsFoldWorkersUnderRoot(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := workerTabsApp(now,
		workerTab("orch", "Orchestrator", "", "working"),
		workerTab("w1", "Fold rows", "orch", "working"),
		workerTab("w2", "Fix search", "orch", "awaiting-input"),
		workerTab("w3", "Write docs", "orch", "completed"),
		workerTab("solo", "Lone tab", "", "completed"),
	)
	var r input.Router
	workers := []string{"Fold rows", "Fix search", "Write docs"}
	shown := func(labels []string) (n int) {
		for _, w := range workers {
			if slices.Contains(labels, w) {
				n++
			}
		}
		return n
	}

	labels := runShellFrame(a, &r, now)
	if !slices.Contains(labels, "Orchestrator") || !slices.Contains(labels, "Lone tab") || shown(labels) != 0 {
		t.Fatalf("folded by default: want the root and the lone tab, no workers; got %v", labels)
	}

	tapShellLabel(t, &r, "Show 3 workers, 1 waiting")
	labels = runShellFrame(a, &r, now)
	if !slices.Contains(labels, "Orchestrator") || shown(labels) != 3 {
		t.Fatalf("unfolded: want the root and its 3 workers; got %v", labels)
	}
	if a.chat != nil {
		t.Fatalf("the workers toggle opened chat %q", a.chat.pane)
	}

	tapShellLabel(t, &r, "Hide 3 workers, 1 waiting")
	runShellFrame(a, &r, now)
	a.list.searching = true
	a.list.search.SetText("fix search")
	labels = runShellFrame(a, &r, now)
	if !slices.Contains(labels, "Orchestrator") || !slices.Contains(labels, "Fix search") || shown(labels) != 1 || slices.Contains(labels, "Lone tab") {
		t.Fatalf("search while folded: want the root and the matched worker only; got %v", labels)
	}
	for _, label := range labels {
		if strings.Contains(label, "worker") {
			t.Fatalf("search offers a fold toggle: %v", labels)
		}
	}
	a.list.search.SetText("orchestrator")
	labels = runShellFrame(a, &r, now)
	if !slices.Contains(labels, "Orchestrator") || shown(labels) != 0 {
		t.Fatalf("root-only search: %v", labels)
	}
	a.list.search.SetText("")
	a.list.searching = false
	labels = runShellFrame(a, &r, now)
	if shown(labels) != 0 {
		t.Fatalf("search changed fold state: %v", labels)
	}
	tapShellLabel(t, &r, "Orchestrator")
	runShellFrame(a, &r, now)
	if a.chat == nil || a.chat.pane != "p-orch" {
		t.Fatal("root tap did not open the orchestrator chat")
	}
}

func TestTabsFoldGroupedWorkers(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	root := workerTab("root", "Lead", "", "completed")
	child := workerTab("child", "Build", "root", "working")
	root.Group, child.Group = "Backend", "Backend"
	a := workerTabsApp(now, root, child, workerTab("lost", "Orphan", "missing", "completed"), workerTab("other", "Outside", "root", "completed"))
	var r input.Router
	frame := func() []string { return runShellFrame(a, &r, now) }
	labels := frame()
	for _, want := range []string{"Backend", "Lead", "Show 1 worker, 1 working", "Orphan", "Outside"} {
		if !slices.Contains(labels, want) {
			t.Fatalf("missing %q: %v", want, labels)
		}
	}
	if slices.Contains(labels, "Build") {
		t.Fatalf("worker visible by default: %v", labels)
	}
	tapShellLabel(t, &r, "Show 1 worker, 1 working")
	if labels = frame(); !slices.Contains(labels, "Build") {
		t.Fatalf("missing expanded worker: %v", labels)
	}
	tapShellLabel(t, &r, "Backend")
	labels = frame()
	if slices.Contains(labels, "Lead") || slices.Contains(labels, "Build") || !slices.Contains(labels, "1 working") || !slices.Contains(labels, "Outside") {
		t.Fatalf("collapsed group: %v", labels)
	}
	tapShellLabel(t, &r, "Backend")
	if labels = frame(); !slices.Contains(labels, "Build") {
		t.Fatalf("group lost worker expansion: %v", labels)
	}
	child.State = "completed"
	a.fleet.Set("b", []remote.Tab{root, child})
	a.refresh()
	if labels = frame(); !slices.Contains(labels, "Hide 1 worker") {
		t.Fatalf("idle worker count: %v", labels)
	}
	tapShellLabel(t, &r, "Backend")
	if labels = frame(); !slices.Contains(labels, "2") {
		t.Fatalf("group total excludes worker: %v", labels)
	}
}

func TestWorkerToggleFitsBesideApprovalActions(t *testing.T) {
	now := time.Now()
	root := workerTab("root", "Lead", "", "pending-approval")
	root.Answer = true
	child := workerTab("child", "Build", "root", "awaiting-input")
	root.Group, child.Group = "Backend", "Backend"
	a := workerTabsApp(now, root, child)
	var r input.Router
	var ops op.Ops
	a.layoutFrame(layout.Context{
		Ops: &ops, Source: r.Source(), Now: now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1.25},
		Constraints: layout.Exact(image.Pt(315, 760)),
	})
	r.Frame(&ops)
	var toggle, allow image.Rectangle
	for _, n := range r.AppendSemantics(nil) {
		switch n.Desc.Label {
		case "Show 1 worker, 1 waiting":
			toggle = n.Desc.Bounds
		case "Allow":
			allow = n.Desc.Bounds
		}
	}
	if toggle.Empty() || allow.Empty() || toggle.Max.X+10 > allow.Min.X {
		t.Fatalf("want 10dp between worker toggle %v and approval actions %v", toggle, allow)
	}
}

// TestInlineAnswerTouchTargets: a row's Allow and Deny each take a 44dp
// square of taps, which neither shares with the other, and go when the
// machine is offline, as a dimmed row's answer could only fail.
func TestInlineAnswerTouchTargets(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 64)
	a.fleet.Client("b").Server = ":"
	var r input.Router
	at := func() (allow, deny image.Point) {
		runShellFrame(a, &r, now)
		// The clickable's node comes first, its text's after.
		for _, n := range r.AppendSemantics(nil) {
			switch {
			case n.Desc.Label == "Allow" && allow == image.Point{}:
				allow = n.Desc.Bounds.Min
			case n.Desc.Label == "Deny" && deny == image.Point{}:
				deny = n.Desc.Bounds.Min
			}
		}
		return allow, deny
	}
	b := a.list.tabBtn(phone.NS("b", "rate"))
	allow, deny := at()
	if allow == (image.Point{}) || deny == (image.Point{}) {
		t.Fatal("no inline Allow and Deny")
	}
	for _, c := range []struct {
		name   string
		origin image.Point
		btn    *widget.Clickable
	}{{"Allow", allow, &b.allow}, {"Deny", deny, &b.deny}} {
		for _, d := range []image.Point{{1, 1}, {43, 1}, {1, 43}, {43, 43}} {
			before := len(c.btn.History())
			p := c.origin.Add(d)
			tapAt(&r, func() { runShellFrame(a, &r, now) }, f32.Pt(float32(p.X), float32(p.Y)))
			if len(c.btn.History()) == before {
				t.Errorf("%s: a tap %v into its 44dp square at %v missed it", c.name, d, c.origin)
			}
			a.dock.busy, a.chat = nil, nil // undo what the tap started, so the next one finds the row
		}
	}
	a.links["b"].online = false
	if allow, deny := at(); allow != (image.Point{}) || deny != (image.Point{}) {
		t.Errorf("offline machine still offers Allow at %v, Deny at %v", allow, deny)
	}
}
