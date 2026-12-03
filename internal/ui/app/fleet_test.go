package app

import (
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// fleetWindow is a window on the fake fleet, showing its orchestrator,
// and a function that presses keys, one frame each, and returns what
// they typed into panes.
func fleetWindow(t *testing.T, router ...**input.Router) (*ui, *FakeFleet, func(...key.Event) string, func(), func(any) bool) {
	t.Helper()
	b := NewFakeFleet()
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}}
	u.cfg.Presets = []config.AgentPreset{{Name: "Opus high", Agent: "claude"}, {Name: "Sol xhigh", Agent: "codex"}}
	var r input.Router
	if len(router) != 0 {
		*router[0] = &r
	}
	var ops op.Ops
	now := time.Now()
	frame := func() {
		now = now.Add(16 * time.Millisecond)
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1440, 860)), Now: now}
		u.layout(gtx)
		r.Frame(&ops)
	}
	frame()
	st := b.State()
	u.nav.selectWorkspace(&st, "orch", "porch")
	frame()
	frame()
	return u, b, func(es ...key.Event) string {
		for _, e := range es {
			r.Queue(e)
			frame()
			r.Queue(key.Event{Name: e.Name, Modifiers: e.Modifiers, State: key.Release})
			frame()
		}
		var s string
		for _, m := range b.Sent() {
			if in, ok := m.(proto.Input); ok {
				s += string(in.Data)
			}
		}
		return s
	}, frame, func(tag any) bool { return r.Source().Focused(tag) }
}

// paneHasKeys reports whether the focused pane's terminal holds the
// keyboard.
func paneHasKeys(u *ui, focused func(any) bool) bool {
	p := u.panes[u.nav.focused()]
	return p != nil && focused(&p.view)
}

var ctrlAlt = key.ModCtrl | key.ModAlt

// TestFleetToggleKeys: Ctrl+Alt+F opens and closes Fleet; a bare F in a
// pane is the pane's; F in Fleet closes it; Ctrl+Shift+F stays Find.
func TestFleetToggleKeys(t *testing.T) {
	var r *input.Router
	u, _, keys, frame, focused := fleetWindow(t, &r)
	r.Queue(press("F", 0), key.EditEvent{Text: "f"})
	frame()
	if got := keys(); got != "f" || u.fleet.on || !paneHasKeys(u, focused) {
		t.Fatalf("bare F in a pane: typed %q, fleet %v, pane has the keys %v", got, u.fleet.on, paneHasKeys(u, focused))
	}
	keys(press("F", ctrlAlt))
	if !u.fleet.on {
		t.Fatal("Ctrl+Alt+F left Fleet closed")
	}
	keys(press("F", 0))
	if u.fleet.on {
		t.Fatal("F in Fleet left it open")
	}
	keys(press("F", ctrlAlt), press("F", ctrlAlt))
	if u.fleet.on {
		t.Fatal("Ctrl+Alt+F twice left Fleet open")
	}
	keys(press("F", key.ModCtrl|key.ModShift))
	if u.fleet.on || u.find.pane == "" {
		t.Fatalf("Ctrl+Shift+F: fleet %v, find on %q", u.fleet.on, u.find.pane)
	}
}

func TestFleetSecondSpaceClosesPeek(t *testing.T) {
	var r *input.Router
	u, _, keys, frame, _ := fleetWindow(t, &r)
	u.fleet.view.Selected = "w3"
	keys(press("F", ctrlAlt), press(key.NameSpace, 0))
	if u.nav.peek != "pw3" {
		t.Fatalf("first Space peeked at %q", u.nav.peek)
	}
	r.Queue(press(key.NameSpace, 0), key.EditEvent{Text: " "})
	frame()
	r.Queue(key.Event{Name: key.NameSpace, State: key.Release})
	frame()
	if got := keys(); u.nav.peek != "" || !u.fleet.on || got != "" {
		t.Fatalf("second Space: peek %q, fleet %v, typed %q", u.nav.peek, u.fleet.on, got)
	}
}

func TestFleetFindTakesFocus(t *testing.T) {
	for _, closeFirst := range []bool{false, true} {
		u, _, keys, frame, focused := fleetWindow(t)
		u.nav.panelOpen = true
		for range 20 {
			frame()
		}
		u.panel.view.FocusCrew()
		frame()
		frame()
		keys(press("F", 0))
		if !u.fleet.on || u.fleet.back != "crew" {
			t.Fatal("Fleet did not open from Crew")
		}
		if closeFirst {
			keys(press(key.NameEscape, 0))
		}
		keys(press("F", key.ModCtrl|key.ModShift))
		for range 20 {
			frame()
		}
		if u.fleet.on || u.find.pane != "porch" || !focused(&u.find.ed) || u.panel.view.CrewFocused() {
			t.Fatalf("close first %v: fleet %v, find %q focused %v, Crew focused %v",
				closeFirst, u.fleet.on, u.find.pane, focused(&u.find.ed), u.panel.view.CrewFocused())
		}
	}
}

func TestFleetApprovalShortcuts(t *testing.T) {
	u, b, keys, _, _ := fleetWindow(t)
	for i := range b.st.Activities {
		a := &b.st.Activities[i]
		if a.WorkspaceID == "orch" || a.WorkspaceID == "w3" {
			a.State, a.Detail, a.Options = model.StatePendingApproval, "Allow bash?", nil
		}
	}
	keys(press("F", ctrlAlt), press("Y", key.ModCtrl|key.ModShift))
	u.fleet.view.Selected = "w3"
	keys(press("D", key.ModCtrl|key.ModShift)) // The inspector has not drawn the selection yet.
	keys(press("Y", key.ModCtrl|key.ModShift), press("D", key.ModCtrl|key.ModShift))
	if got := keys(press(key.NameSpace, 0), press("Y", key.ModCtrl|key.ModShift)); got != "" {
		t.Fatalf("approval shortcut typed %q into Peek", got)
	}
	var answers []proto.Answer
	for _, m := range b.Sent() {
		if a, ok := m.(proto.Answer); ok {
			answers = append(answers, a)
		}
	}
	if len(answers) != 2 || answers[0].Pane != "pw3" || answers[1].Pane != "pw3" || !answers[0].Allow || answers[1].Allow {
		t.Fatalf("approval shortcuts sent %+v", answers)
	}
}

// TestFleetEscPeekThenFleet: Space peeks at the selected worker over the
// map, Esc closes the peek and leaves Fleet, a second Esc closes Fleet
// and the keyboard is the pane's again.
func TestFleetEscPeekThenFleet(t *testing.T) {
	u, _, keys, _, focused := fleetWindow(t)
	u.fleet.view.Selected = "w3"
	keys(press("F", ctrlAlt), press(key.NameSpace, 0))
	if u.nav.peek != "pw3" || !u.fleet.on {
		t.Fatalf("Space: peek %q, fleet %v", u.nav.peek, u.fleet.on)
	}
	keys(press(key.NameEscape, 0))
	if u.nav.peek != "" || !u.fleet.on {
		t.Fatalf("first Esc: peek %q, fleet %v; want the peek closed, Fleet open", u.nav.peek, u.fleet.on)
	}
	keys(press(key.NameEscape, 0))
	if u.fleet.on {
		t.Fatal("second Esc left Fleet open")
	}
	if !paneHasKeys(u, focused) {
		t.Fatal("after Fleet closed the pane did not get the keyboard back")
	}
}

// TestFleetShowTab: Enter shows the selected worker's tab and closes
// Fleet.
func TestFleetShowTab(t *testing.T) {
	u, _, keys, _, _ := fleetWindow(t)
	u.fleet.view.Selected = "w5"
	keys(press("F", ctrlAlt), press(key.NameReturn, 0))
	if u.fleet.on || u.nav.workspace != "w5" {
		t.Fatalf("Enter: fleet %v, shown tab %q", u.fleet.on, u.nav.workspace)
	}
}

// TestFleetHidesSidePanelAndPanes: the side panel hides while Fleet is
// open and the focused pane does not count as seen.
func TestFleetHidesSidePanelAndPanes(t *testing.T) {
	u, b, keys, _, _ := fleetWindow(t)
	u.winFocused = true
	u.nav.panelOpen = true
	lastSee := func() (string, bool) {
		var out *proto.SeePane
		for _, m := range b.Sent() {
			if s, ok := m.(proto.SeePane); ok {
				out = &s
			}
		}
		if out == nil {
			return "", false
		}
		return out.Pane, true
	}
	keys(press("Q", 0))
	if !u.panelShown {
		t.Fatal("the side panel is not shown before Fleet")
	}
	if p, _ := lastSee(); p == "" {
		t.Fatal("no pane seen before Fleet")
	}
	keys(press("F", ctrlAlt))
	if u.panelShown {
		t.Error("the side panel shows under Fleet")
	}
	if p, ok := lastSee(); !ok || p != "" {
		t.Errorf("Fleet shown: last SeePane %q, want none", p)
	}
	keys(press(key.NameEscape, 0))
	if !u.panelShown {
		t.Error("the side panel did not come back after Fleet")
	}
	if p, _ := lastSee(); p != u.nav.focused() {
		t.Errorf("Fleet closed: last SeePane %q, want %q", p, u.nav.focused())
	}
}

// TestFleetFromCrew: Crew's expand opens Fleet; with Crew holding the
// keyboard a bare F opens it, and closing it gives Crew the keyboard back.
func TestFleetFromCrew(t *testing.T) {
	var r *input.Router
	u, _, keys, frame, _ := fleetWindow(t, &r)
	u.nav.panelOpen = true
	for range 20 {
		frame() // the panel slides in and switches to Crew
	}
	if !u.panel.view.HasCrew() {
		t.Fatal("the orchestrator's panel shows no Crew")
	}
	at := f32.Pt(1384, 22)
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
	frame()
	if !u.fleet.on {
		t.Fatal("clicking Crew Expand left Fleet closed")
	}
	frame()
	keys(press(key.NameEscape, 0))
	for range 20 {
		frame()
	}
	u.panel.view.FocusCrew()
	frame()
	frame()
	if !u.panel.view.CrewFocused() {
		t.Fatal("Crew did not take the keyboard")
	}
	keys(press("F", 0))
	if !u.fleet.on || u.fleet.back != "crew" {
		t.Fatalf("F on Crew: fleet %v, back %q", u.fleet.on, u.fleet.back)
	}
	keys(press(key.NameEscape, 0))
	for range 20 {
		frame()
	}
	if u.fleet.on || !u.panel.view.CrewFocused() {
		t.Fatalf("Esc: fleet %v, Crew has the keyboard %v", u.fleet.on, u.panel.view.CrewFocused())
	}
}

// TestFleetInspectorActs: an answer from the inspector goes to the
// worker's agent as Crew sends it, and a confirmed Respawn as asks the
// daemon to respawn it.
func TestFleetInspectorActs(t *testing.T) {
	u, b, keys, _, _ := fleetWindow(t)
	u.fleet.view.Selected = "w3"
	keys(press("F", ctrlAlt))
	st := b.State()
	f, workers := u.fleetFrame(&st, time.Now())
	if len(f.Inspect.Options) != 2 || f.Inspect.Question == "" || len(f.Inspect.Messages) == 0 || len(f.Inspect.Presets) != 2 {
		t.Fatalf("inspect %+v", f.Inspect)
	}
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActAnswer, Lane: "w3", Option: 1}, workers["w3"], f.Inspect)
	answered := slices.ContainsFunc(b.Sent(), func(m any) bool {
		switch m := m.(type) {
		case proto.Send:
			return m.Pane == "pw3" && m.Text == "2"
		case proto.Input:
			return m.Pane == "pw3" && strings.HasPrefix(string(m.Data), "2")
		}
		return false
	})
	if !answered {
		t.Fatalf("the answer did not reach w3's agent: %+v", b.Sent())
	}
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActRespawn, Lane: "w3", Preset: "Opus high", Pane: f.Inspect.RespawnPane}, workers["w3"], f.Inspect)
	if !slices.Contains(b.Sent(), any(proto.RespawnAs{Workspace: "w3", Pane: "pw3", Preset: "Opus high"})) {
		t.Fatal("Respawn as sent no RespawnAs")
	}
}
