//go:build !android

package mobile

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/phone"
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
