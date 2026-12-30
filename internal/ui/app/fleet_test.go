package app

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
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
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/board"
	"github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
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

// armAnswers runs frames, 16ms apart, until a worker's ask has shown for
// board.Arming and its answers take keys.
func armAnswers(frame func()) {
	for range int(board.Arming/(16*time.Millisecond)) + 2 {
		frame()
	}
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
		u.nav.setPanel(true)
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
		if u.find.pane != "porch" || !focused(&u.find.ed) || u.panel.view.CrewFocused() {
			t.Fatalf("close first %v: find %q focused %v, Crew focused %v",
				closeFirst, u.find.pane, focused(&u.find.ed), u.panel.view.CrewFocused())
		}
		if closeFirst {
			if u.fleet.on {
				t.Fatal("close first true: Fleet unexpectedly open")
			}
		} else {
			if !u.fleet.on || u.fleet.ws != "orch" {
				t.Fatalf("close first false: fleet on=%v ws=%q; want open on orch behind Find", u.fleet.on, u.fleet.ws)
			}
			keys(press(key.NameEscape, 0))
			if u.find.pane != "" || !u.fleet.on || !focused(&u.fleet.view) {
				t.Fatalf("Esc Find: find %q, fleet %v, fleet focused %v; want Find closed and Fleet back", u.find.pane, u.fleet.on, focused(&u.fleet.view))
			}
		}
	}
}

func TestFleetApprovalShortcuts(t *testing.T) {
	u, b, keys, frame, _ := fleetWindow(t)
	for i := range b.st.Activities {
		a := &b.st.Activities[i]
		if a.WorkspaceID == "orch" || a.WorkspaceID == "w3" {
			a.State, a.Detail, a.Options = model.StatePendingApproval, "Allow bash?", nil
		}
	}
	keys(press("F", ctrlAlt), press("Y", key.ModCtrl|key.ModShift))
	u.fleet.view.Selected = "w3"
	keys(press("D", key.ModCtrl|key.ModShift)) // The inspector has not drawn the selection yet.
	armAnswers(frame)
	keys(press("Y", key.ModCtrl|key.ModShift), press("D", key.ModCtrl|key.ModShift))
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
// map, Esc closes the peek and leaves Fleet, a second Esc closes the
// inspector, a third closes Fleet and the keyboard is the pane's again.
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
	if u.fleet.view.Selected != "" || !u.fleet.on {
		t.Fatalf("second Esc: selected %q, fleet %v; want the inspector closed, Fleet open", u.fleet.view.Selected, u.fleet.on)
	}
	keys(press(key.NameEscape, 0))
	if u.fleet.on {
		t.Fatal("third Esc left Fleet open")
	}
	if !paneHasKeys(u, focused) {
		t.Fatal("after Fleet closed the pane did not get the keyboard back")
	}
}

// TestFleetShowTab: Enter shows the selected worker's tab, gives its pane
// the keyboard, and leaves Fleet open in the tab it was opened in.
func TestFleetShowTab(t *testing.T) {
	u, b, keys, frame, focused := fleetWindow(t)
	u.fleet.view.Selected = "w5"
	keys(press("F", ctrlAlt), press(key.NameReturn, 0))
	if !u.fleet.on || u.fleet.ws != "orch" || u.nav.workspace != "w5" {
		t.Fatalf("Enter: fleet %v on %q, shown tab %q; want open on orch while showing w5", u.fleet.on, u.fleet.ws, u.nav.workspace)
	}
	if !paneHasKeys(u, focused) || u.panes["pw5"] == nil || u.panes["pw5"].rect.Empty() {
		t.Fatalf("on w5: paneHasKeys=%v, rect=%v; want w5 pane drawn and focused", paneHasKeys(u, focused), u.panes["pw5"])
	}
	st := b.State()
	u.nav.selectWorkspace(&st, "orch", "porch")
	frame()
	frame()
	if !u.fleet.on || u.fleet.ws != "orch" || !focused(&u.fleet.view) || u.fleet.view.Selected != "w5" {
		t.Fatalf("back to orch: fleet %v on %q, focused %v, selected %q", u.fleet.on, u.fleet.ws, focused(&u.fleet.view), u.fleet.view.Selected)
	}
}

// TestFleetHidesSidePanelAndPanes: the side panel hides while Fleet is
// open and the focused pane does not count as seen.
func TestFleetHidesSidePanelAndPanes(t *testing.T) {
	u, b, keys, _, _ := fleetWindow(t)
	u.winFocused = true
	u.nav.setPanel(true)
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
	u.nav.setPanel(true)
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
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActAskStatus, Lane: "w3"}, workers["w3"], f.Inspect)
	if !slices.Contains(b.Sent(), any(proto.AskStatus{Workspace: "w3", Pane: "pw3"})) {
		t.Fatalf("Ask for status sent no AskStatus: %+v", b.Sent())
	}
	u.b = &levelBackend{FakeBackend: b.FakeBackend, level: proto.AskStatusLevel - 1}
	before := len(b.Sent())
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActAskStatus, Lane: "w3"}, workers["w3"], f.Inspect)
	if len(b.Sent()) != before || !u.fleet.noteErr {
		t.Fatalf("older daemon should refuse ActAskStatus: sent %d -> %d, noteErr=%v", before, len(b.Sent()), u.fleet.noteErr)
	}
}

// TestFleetAltF: in the aide preset, Alt+F opens and closes Fleet while the
// session has a fleet or Fleet is open, reaches the pane as ESC f when there
// is no fleet, and yields to a user rebinding of Alt+F.
func TestFleetAltF(t *testing.T) {
	runWindow := func(b Backend, ks *config.Bindings, ws, pane string) (*ui, func(...key.Event) string, func(), func(any) bool) {
		t.Helper()
		u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: ks}}
		var r input.Router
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
		u.nav.selectWorkspace(&st, ws, pane)
		frame()
		frame()
		sent := func() []any {
			switch x := b.(type) {
			case *FakeFleet:
				return x.Sent()
			case *FakeBackend:
				return x.Sent()
			}
			return nil
		}
		return u, func(es ...key.Event) string {
			for _, e := range es {
				r.Queue(e)
				frame()
				r.Queue(key.Event{Name: e.Name, Modifiers: e.Modifiers, State: key.Release})
				frame()
			}
			var s string
			for _, m := range sent() {
				if in, ok := m.(proto.Input); ok {
					s += string(in.Data)
				}
			}
			return s
		}, frame, func(tag any) bool { return r.Source().Focused(tag) }
	}

	// 1 & 2. With a fleet in aide, Alt+F opens Fleet and a second Alt+F closes it,
	// without typing into the pane.
	ff := NewFakeFleet()
	u, keys, frame, focused := runWindow(ff, aide, "orch", "porch")
	if got := keys(press("F", key.ModAlt)); !u.fleet.on || got != "" {
		t.Fatalf("Alt+F with fleet: on=%v, typed=%q; want true, empty", u.fleet.on, got)
	}
	if got := keys(press("F", key.ModAlt)); u.fleet.on || got != "" || !paneHasKeys(u, focused) {
		t.Fatalf("second Alt+F: on=%v, typed=%q, paneFocused=%v; want false, empty, true", u.fleet.on, got, paneHasKeys(u, focused))
	}

	// With Fleet open, Alt+F still closes it even if the fleet disappears while open.
	keys(press("F", key.ModAlt))
	ff.mu.Lock()
	ff.st.Workspaces = ff.st.Workspaces[:1]
	ff.st.Fleet = nil
	ff.st.Version++
	ff.mu.Unlock()
	frame()
	if got := keys(press("F", key.ModAlt)); u.fleet.on || got != "" {
		t.Fatalf("Alt+F closing empty open Fleet: on=%v, typed=%q; want false, empty", u.fleet.on, got)
	}

	// 3. With no fleet in the shown session (even if another session has a fleet),
	// Alt+F leaves Fleet closed and reaches the pane as ESC f.
	fb := NewFakeBackend()
	fb.mu.Lock()
	fb.st.Sessions = append(fb.st.Sessions, model.Session{ID: "s2", Name: "other"})
	fb.st.Workspaces = append(fb.st.Workspaces,
		model.Workspace{ID: "s2o", SessionID: "s2", Name: "o"},
		model.Workspace{ID: "s2w", SessionID: "s2", Parent: "s2o", Name: "w"},
	)
	fb.mu.Unlock()
	uNoFleet, keysNoFleet, _, _ := runWindow(fb, aide, "w1", "a")
	if got := keysNoFleet(press("F", key.ModAlt)); uNoFleet.fleet.on || got != "\x1bf" {
		t.Fatalf("Alt+F without fleet: on=%v, typed=%q; want false, %q", uNoFleet.fleet.on, got, "\x1bf")
	}

	// A fleet plan alone (queued task, no live workers yet) counts as a fleet.
	fbPlan := NewFakeBackend()
	fbPlan.mu.Lock()
	fbPlan.st.Fleet = map[string]model.FleetPlan{
		"w1": {Tasks: []model.FleetTask{{ID: "t1", Ticket: "ENG-1", Title: "queued"}}},
	}
	fbPlan.mu.Unlock()
	uPlan, keysPlan, _, _ := runWindow(fbPlan, aide, "w1", "a")
	if got := keysPlan(press("F", key.ModAlt)); !uPlan.fleet.on || got != "" {
		t.Fatalf("Alt+F with fleet plan only: on=%v, typed=%q; want true, empty", uPlan.fleet.on, got)
	}

	// 4. A user rebinding of Alt+F to another action wins over toggle_fleet.
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[keys]\npreset = \"aide\"\ntoggle_fleet = \"Ctrl+Alt+F\"\nfind = \"Alt+F\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, probs := config.LoadFile(cfgPath)
	if len(probs) > 0 {
		t.Fatalf("rebound config: %v", probs)
	}
	rebound := s.Keys
	uRebound, keysRebound, _, _ := runWindow(NewFakeFleet(), rebound, "orch", "porch")
	if got := keysRebound(press("F", key.ModAlt)); uRebound.fleet.on || uRebound.find.pane != "porch" || got != "" {
		t.Fatalf("rebound Alt+F with fleet: fleet=%v, find=%q, typed=%q; want false, porch, empty", uRebound.fleet.on, uRebound.find.pane, got)
	}
	uReboundNoFleet, keysReboundNoFleet, _, _ := runWindow(NewFakeBackend(), rebound, "w1", "a")
	if got := keysReboundNoFleet(press("F", key.ModAlt)); uReboundNoFleet.fleet.on || uReboundNoFleet.find.pane != "a" || got != "" {
		t.Fatalf("rebound Alt+F without fleet: fleet=%v, find=%q, typed=%q; want false, a, empty", uReboundNoFleet.fleet.on, uReboundNoFleet.find.pane, got)
	}
}

func TestFleetCompanyCounts(t *testing.T) {
	now := time.Date(2026, 12, 5, 14, 30, 0, 0, time.Local)
	// Unnamed fleet yields no Company row.
	plain := model.State{Workspaces: []model.Workspace{{ID: "w1", Parent: "o1"}}}
	if got := fleetCompany(plain, "", now); len(got) != 0 {
		t.Fatalf("unnamed fleet company = %+v, want empty", got)
	}

	// Named fleet counts active roles (On) and completed stages + closed tabs today (Today).
	st := model.State{
		Workspaces: []model.Workspace{
			{
				ID: "w1", Parent: "o1", UpdatedAt: now,
				Lane: model.Lane{
					Agent:      "frontend",
					StageIndex: 1,
					Stages: []model.StageStep{
						{Agent: "designer", StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-20 * time.Minute)},
						{Agent: "frontend", StartedAt: now.Add(-20 * time.Minute)},
					},
				},
			},
			{
				ID: "w2", Parent: "o1", UpdatedAt: now,
				Lane: model.Lane{Agent: "engineer"},
			},
		},
		Activities: []model.Activity{
			{WorkspaceID: "w1", PaneID: "p1", Provider: model.ProviderAntigravity, State: model.StateWorking, UpdatedAt: now},
			{WorkspaceID: "w2", PaneID: "p2", Provider: model.ProviderCodex, State: model.StateWorking, UpdatedAt: now},
		},
		Closed: []model.ClosedTab{
			{
				Tab:      model.Workspace{ID: "c1", Parent: "o1", UpdatedAt: now.Add(-2 * time.Hour), Lane: model.Lane{Agent: "mechanic"}},
				ClosedAt: now.Add(-time.Hour),
			},
		},
	}
	got := fleetCompany(st, "", now)
	// Playbill order: designer (0 on, 1 today), frontend (1 on, 1 today), engineer (1 on, 1 today), mechanic (0 on, 1 today).
	if len(got) != 4 {
		t.Fatalf("len(company) = %d (%+v), want 4", len(got), got)
	}
	want := []struct {
		name      string
		on, today int
	}{
		{"designer", 0, 1},
		{"frontend", 1, 1},
		{"engineer", 1, 1},
		{"mechanic", 0, 1},
	}
	for i, w := range want {
		if got[i].Face.Name != w.name || got[i].On != w.on || got[i].Today != w.today {
			t.Errorf("company[%d] = (%s, on=%d, today=%d), want (%s, on=%d, today=%d)",
				i, got[i].Face.Name, got[i].On, got[i].Today, w.name, w.on, w.today)
		}
	}
}

// TestFleetStaysOpenAcrossTabSwitches: opening Fleet in tab A and switching
// to tab B by sidebar, keyboard shortcut, agent switcher, switcher, notification, or Crew
// open shows B's panes with the keyboard; switching back to A restores A's
// fleet view with its scope, selection and keyboard focus kept.
func TestFleetStaysOpenAcrossTabSwitches(t *testing.T) {
	routes := []string{"sidebar", "shortcut", "agent switcher", "switcher", "notification", "crew"}
	for _, route := range routes {
		t.Run(route, func(t *testing.T) {
			var r *input.Router
			u, b, keys, frame, focused := fleetWindow(t, &r)
			u.winFocused = true
			u.nav.panelTabs = allPanels(b)
			// Open Fleet in orch, set explicit scope (All) and selection (w3).
			keys(press("F", ctrlAlt))
			if !u.fleet.on || u.fleet.ws != "orch" {
				t.Fatalf("open Fleet: on=%v ws=%q", u.fleet.on, u.fleet.ws)
			}
			u.fleet.view.Scope = ""
			u.fleet.view.Selected = "w3"
			frame()

			// Switch from orch to another tab via the route under test.
			switch route {
			case "sidebar":
				st := b.State()
				u.sidebarEvent(&st, sidebar.SelectWorkspace{WorkspaceID: "w5", PaneID: "pw5"})
				frame()
				frame()
			case "shortcut":
				keys(press(key.NamePageDown, key.ModCtrl))
			case "agent switcher":
				r.Queue(press(key.NameTab, key.ModCtrl))
				frame()
				r.Queue(key.Event{Name: key.NameCtrl, State: key.Release})
				frame()
				frame()
			case "switcher":
				keys(press(key.NameSpace, key.ModCtrl|key.ModShift), press("J", 0), press(key.NameReturn, 0))
			case "notification":
				u.queueJump(model.Activity{WorkspaceID: "w5", PaneID: "pw5"})
				frame()
				frame()
			case "crew":
				st := b.State()
				u.crewAction(&st, panel.CrewAction{Kind: panel.CrewOpen, WorkspaceID: "w5", PaneID: "pw5"})
				frame()
				frame()
			}

			otherWS, otherPane := u.nav.workspace, u.nav.focused()
			if otherWS == "" || otherWS == "orch" || otherPane == "" {
				t.Fatalf("%s did not switch away from orch (at ws=%q pane=%q)", route, otherWS, otherPane)
			}
			if !u.fleet.on || u.fleet.ws != "orch" {
				t.Fatalf("%s closed Fleet: on=%v ws=%q", route, u.fleet.on, u.fleet.ws)
			}
			if u.panes[otherPane] == nil || u.panes[otherPane].rect.Empty() || !paneHasKeys(u, focused) {
				t.Fatalf("on %s after %s: pane drawn=%v, paneHasKeys=%v",
					otherWS, route, u.panes[otherPane] != nil && !u.panes[otherPane].rect.Empty(), paneHasKeys(u, focused))
			}
			if !u.panelShown {
				t.Fatalf("on %s after %s: side panel stayed hidden behind orch's Fleet", otherWS, route)
			}
			st := b.State()
			if got := u.doneView(&st); got != otherWS {
				t.Fatalf("on %s after %s: doneView=%q, want %s", otherWS, route, got, otherWS)
			}
			// Typed keys go to the other tab's pane, not orch's Fleet.
			r.Queue(press("X", 0), key.EditEvent{Text: "x"})
			frame()
			r.Queue(key.Event{Name: "X", State: key.Release})
			frame()
			typedOther := false
			for _, m := range b.Sent() {
				if in, ok := m.(proto.Input); ok && in.Pane == otherPane && string(in.Data) == "x" {
					typedOther = true
				}
			}
			if !typedOther {
				t.Fatalf("on %s after %s: typed x did not reach %s", otherWS, route, otherPane)
			}

			// Switch back to orch via sidebar: Fleet is back with scope, selection, and focus kept.
			st = b.State()
			u.sidebarEvent(&st, sidebar.SelectWorkspace{WorkspaceID: "orch", PaneID: "porch"})
			frame()
			frame()
			if !u.fleet.on || u.fleet.ws != "orch" {
				t.Fatalf("back to orch: on=%v ws=%q", u.fleet.on, u.fleet.ws)
			}
			if u.fleet.view.Scope != "" || u.fleet.view.Selected != "w3" {
				t.Fatalf("back to orch: scope=%q selected=%q; want empty and w3", u.fleet.view.Scope, u.fleet.view.Selected)
			}
			if !focused(&u.fleet.view) || paneHasKeys(u, focused) {
				t.Fatalf("back to orch: fleet focused=%v, pane focused=%v", focused(&u.fleet.view), paneHasKeys(u, focused))
			}
			if u.panelShown {
				t.Fatal("back to orch: side panel still shown under Fleet")
			}
		})
	}
}

// TestFleetEscStaysClosedAcrossSwitch: Esc closes Fleet, and switching away
// and back keeps it closed.
func TestFleetEscStaysClosedAcrossSwitch(t *testing.T) {
	u, b, keys, frame, focused := fleetWindow(t)
	keys(press("F", ctrlAlt))
	if !u.fleet.on {
		t.Fatal("Fleet did not open")
	}
	keys(press(key.NameEscape, 0))
	if u.fleet.on {
		t.Fatal("Esc left Fleet open")
	}
	st := b.State()
	u.sidebarEvent(&st, sidebar.SelectWorkspace{WorkspaceID: "w5", PaneID: "pw5"})
	frame()
	u.sidebarEvent(&st, sidebar.SelectWorkspace{WorkspaceID: "orch", PaneID: "porch"})
	frame()
	frame()
	if u.fleet.on || !paneHasKeys(u, focused) {
		t.Fatalf("after Esc and round-trip: fleet=%v, paneHasKeys=%v; want false, true", u.fleet.on, paneHasKeys(u, focused))
	}
}

// TestFleetOtherTabKeysAndMove: while on another tab, approvals answer that
// tab's pane, Space in a peek types Space, Alt+F in a tab with a fleet moves
// Fleet to that tab, and Alt+F in a session with no fleet reaches the pane.
func TestFleetOtherTabKeysAndMove(t *testing.T) {
	var r *input.Router
	u, b, keys, frame, focused := fleetWindow(t, &r)
	u.nav.keys = aide
	for i := range b.st.Activities {
		a := &b.st.Activities[i]
		if a.WorkspaceID == "w3" || a.WorkspaceID == "w5" {
			a.State, a.Detail, a.Options = model.StatePendingApproval, "Allow bash?", nil
		}
	}
	b.st.Sessions = append(b.st.Sessions, model.Session{ID: "s2", Name: "plain"})
	b.st.Workspaces = append(b.st.Workspaces, model.Workspace{
		ID: "plain1", SessionID: "s2", Name: "plain1", NameSet: true,
		ActiveTab: "tplain1", Tabs: []model.Tab{{ID: "tplain1", Layout: layout.Leaf("pplain1")}},
	})
	b.st.Panes = append(b.st.Panes, model.Pane{ID: "pplain1", WorkspaceID: "plain1"})
	b.st.Version++
	frame()

	// Open Fleet in orch with w3 selected (which has a pending approval) and explicit scope All.
	u.fleet.view.Selected = "w3"
	keys(press("F", key.ModAlt))
	if !u.fleet.on || u.fleet.ws != "orch" {
		t.Fatalf("open in orch: on=%v ws=%q", u.fleet.on, u.fleet.ws)
	}
	u.fleet.view.Scope = ""
	frame()

	// Switch to w5: approval shortcut must answer pw5, not w3 in orch's hidden Fleet.
	st := b.State()
	u.sidebarEvent(&st, sidebar.SelectWorkspace{WorkspaceID: "w5", PaneID: "pw5"})
	frame()
	frame()
	keys(press("Y", key.ModCtrl|key.ModShift))
	var answers []proto.Answer
	for _, m := range b.Sent() {
		if a, ok := m.(proto.Answer); ok {
			answers = append(answers, a)
		}
	}
	if len(answers) != 1 || answers[0].Pane != "pw5" || !answers[0].Allow {
		t.Fatalf("approval on w5 sent %+v, want Allow on pw5", answers)
	}

	// Space in a peek opened from w5 must type Space into the peeked pane,
	// not trigger Fleet's Space-closes-peek shortcut.
	st = b.State()
	u.openPeek(&st, "w3", "pw3")
	frame()
	r.Queue(press(key.NameSpace, 0), key.EditEvent{Text: " "})
	frame()
	r.Queue(key.Event{Name: key.NameSpace, State: key.Release})
	frame()
	peekSpaced := false
	for _, m := range b.Sent() {
		if in, ok := m.(proto.Input); ok && in.Pane == "pw3" && string(in.Data) == " " {
			peekSpaced = true
		}
	}
	if u.nav.peek != "pw3" || !peekSpaced {
		t.Fatalf("Space in peek on w5: peek=%q spaced=%v; want pw3 and true", u.nav.peek, peekSpaced)
	}
	keys(press(key.NameEscape, 0))

	// Switch to plain1 in session s2 (no fleet): Alt+F reaches plain1's pane as ESC f,
	// and orch's Fleet stays open with its scope kept when returning to orch.
	st = b.State()
	u.nav.selectWorkspace(&st, "plain1", "pplain1")
	frame()
	frame()
	keys(press("F", key.ModAlt))
	sentEscF := false
	for _, m := range b.Sent() {
		if in, ok := m.(proto.Input); ok && in.Pane == "pplain1" && string(in.Data) == "\x1bf" {
			sentEscF = true
		}
	}
	if !sentEscF || !u.fleet.on || u.fleet.ws != "orch" {
		t.Fatalf("Alt+F on plain1: sentEscF=%v, fleet on=%v ws=%q", sentEscF, u.fleet.on, u.fleet.ws)
	}
	// Returning to orch keeps its All scope across the session round-trip.
	st = b.State()
	u.nav.selectWorkspace(&st, "orch", "porch")
	frame()
	if !u.fleet.on || u.fleet.ws != "orch" || u.fleet.view.Scope != "" {
		t.Fatalf("back from s2 to orch: on=%v ws=%q scope=%q; want true, orch, empty", u.fleet.on, u.fleet.ws, u.fleet.view.Scope)
	}

	// Switch to w5 (in s1, which has a fleet) and press Alt+F: moves Fleet to w5.
	st = b.State()
	u.nav.selectWorkspace(&st, "w5", "pw5")
	frame()
	frame()
	keys(press("F", key.ModAlt))
	if !u.fleet.on || u.fleet.ws != "w5" || !focused(&u.fleet.view) {
		t.Fatalf("Alt+F on w5: on=%v ws=%q focused=%v; want true, w5, true", u.fleet.on, u.fleet.ws, focused(&u.fleet.view))
	}
	// Now switching back to orch shows orch's panes (Fleet moved to w5).
	st = b.State()
	u.nav.selectWorkspace(&st, "orch", "porch")
	frame()
	frame()
	if !paneHasKeys(u, focused) || !u.fleet.on || u.fleet.ws != "w5" {
		t.Fatalf("back to orch after move: paneHasKeys=%v, fleet on=%v ws=%q", paneHasKeys(u, focused), u.fleet.on, u.fleet.ws)
	}
}

// TestFleetSurvivesCoveringViews: Board, Monitor, Find, Reader, and Settings
// take over while open on A; when they close, A's fleet view is back.
func TestFleetSurvivesCoveringViews(t *testing.T) {
	views := []string{"board", "monitor", "find", "reader", "settings"}
	for _, kind := range views {
		t.Run(kind, func(t *testing.T) {
			u, b, keys, frame, focused := fleetWindow(t)
			u.cfg.Path = filepath.Join(t.TempDir(), "config.toml")
			keys(press("F", ctrlAlt))
			u.fleet.view.Scope = ""
			u.fleet.view.Selected = "w3"
			frame()

			switch kind {
			case "board":
				u.toggleBoard()
				frame()
				if !u.boardOn || !u.fleet.on {
					t.Fatalf("board open: board=%v fleet=%v", u.boardOn, u.fleet.on)
				}
				keys(press(key.NameEscape, 0))
				frame()
				if u.boardOn {
					t.Fatal("Esc did not close board")
				}
			case "monitor":
				u.toggleMonitor()
				frame()
				if !u.mon.on || !u.fleet.on {
					t.Fatalf("monitor open: mon=%v fleet=%v", u.mon.on, u.fleet.on)
				}
				keys(press(key.NameEscape, 0))
				frame()
				if u.mon.on {
					t.Fatal("Esc did not close monitor")
				}
			case "find":
				keys(press("F", key.ModCtrl|key.ModShift))
				frame()
				if u.find.pane != "porch" || !focused(&u.find.ed) || !u.fleet.on {
					t.Fatalf("find open: find=%q focused=%v fleet=%v", u.find.pane, focused(&u.find.ed), u.fleet.on)
				}
				keys(press(key.NameEscape, 0))
				frame()
				if u.find.pane != "" {
					t.Fatal("Esc did not close find")
				}
			case "reader":
				md := filepath.Join(t.TempDir(), "note.md")
				if err := os.WriteFile(md, []byte("# Hello\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				st := b.State()
				var ops op.Ops
				gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
				if !openNow(t, u, gtx, &st, "porch", md, image.Rect(0, 0, 100, 100)) {
					t.Fatal("openReader returned false")
				}
				frame()
				if !u.reader.On() || !u.fleet.on {
					t.Fatalf("reader open: reader=%v fleet=%v", u.reader.On(), u.fleet.on)
				}
				keys(press(key.NameEscape, 0))
				frame()
				if u.reader.On() {
					t.Fatal("Esc did not close reader")
				}
			case "settings":
				u.openSettings()
				frame()
				if !u.settings.Shown() || !u.fleet.on {
					t.Fatalf("settings open: settings=%v fleet=%v", u.settings.Shown(), u.fleet.on)
				}
				keys(press(key.NameEscape, 0))
				frame()
				if u.settings.Shown() {
					t.Fatal("Esc did not close settings")
				}
			}

			if !u.fleet.on || u.fleet.ws != "orch" || u.fleet.view.Scope != "" || u.fleet.view.Selected != "w3" || !focused(&u.fleet.view) {
				t.Fatalf("after closing %s: on=%v ws=%q scope=%q selected=%q focused=%v",
					kind, u.fleet.on, u.fleet.ws, u.fleet.view.Scope, u.fleet.view.Selected, focused(&u.fleet.view))
			}
		})
	}
}

// TestFleetClosingTabDropsView: closing tab A drops its fleet view whether
// A is shown or another tab is shown.
func TestFleetClosingTabDropsView(t *testing.T) {
	for _, whileOnOther := range []bool{false, true} {
		u, b, keys, frame, _ := fleetWindow(t)
		keys(press("F", ctrlAlt))
		if !u.fleet.on || u.fleet.ws != "orch" {
			t.Fatal("Fleet did not open on orch")
		}
		if whileOnOther {
			st := b.State()
			u.sidebarEvent(&st, sidebar.SelectWorkspace{WorkspaceID: "w5", PaneID: "pw5"})
			frame()
		}
		b.mu.Lock()
		b.st.Workspaces = slices.DeleteFunc(b.st.Workspaces, func(w model.Workspace) bool { return w.ID == "orch" })
		b.st.Version++
		b.mu.Unlock()
		frame()
		if u.fleet.on || u.fleet.ws != "" {
			t.Fatalf("whileOnOther=%v: closing orch left fleet on=%v ws=%q", whileOnOther, u.fleet.on, u.fleet.ws)
		}
	}
}

// TestFleetModeDefaultAndMemory: the fleet opens on Triage while a worker
// needs you, else on the view its tab last showed, else on the one any
// tab showed last.
func TestFleetModeDefaultAndMemory(t *testing.T) {
	asking := graph.Graph{Repos: []graph.Repo{{Groups: []graph.Group{{Lanes: []*graph.Lane{{ID: "a", Attention: graph.AttentionNeedsYou}}}}}}}
	quiet := graph.Graph{Repos: []graph.Repo{{Groups: []graph.Group{{Lanes: []*graph.Lane{{ID: "a", Stage: graph.StageWorking}}}}}}}
	var f fleetUI
	f.ws = "A"
	if got := f.openMode(quiet); got != fleet.ModeTriage {
		t.Fatalf("first open: %v, want Triage", got)
	}
	f.modes = map[string]fleet.Mode{"A": fleet.ModeTimeline}
	f.lastMode = fleet.ModeTimeline
	if got := f.openMode(quiet); got != fleet.ModeTimeline {
		t.Fatalf("A's last view: %v, want Timeline", got)
	}
	if got := f.openMode(asking); got != fleet.ModeTriage {
		t.Fatalf("a worker asking: %v, want Triage", got)
	}
	f.ws = "B"
	if got := f.openMode(quiet); got != fleet.ModeTimeline {
		t.Fatalf("B without its own: %v, want the last choice, Timeline", got)
	}
	f.modes["B"] = fleet.ModeTriage
	if got := f.openMode(quiet); got != fleet.ModeTriage {
		t.Fatalf("B's own: %v, want Triage", got)
	}
}

// TestFleetSwitchKeepsSelectionAndTab: v switches the view and keeps the
// selected worker, the tab remembers the view, and leaving the tab and
// coming back keeps it.
func TestFleetSwitchKeepsSelectionAndTab(t *testing.T) {
	u, b, keys, frame, _ := fleetWindow(t)
	keys(press("F", ctrlAlt))
	if !u.fleet.on {
		t.Fatal("Fleet did not open")
	}
	start := u.fleet.view.Mode
	u.fleet.view.Selected = "w3"
	frame()
	keys(press("V", 0))
	other := fleet.ModeTriage + fleet.ModeTimeline - start
	if u.fleet.view.Mode != other || u.fleet.view.Selected != "w3" {
		t.Fatalf("v: mode %v selected %q; want %v and w3", u.fleet.view.Mode, u.fleet.view.Selected, other)
	}
	if u.fleet.modes["orch"] != other {
		t.Fatalf("orch's view: %v, want %v", u.fleet.modes["orch"], other)
	}
	st := b.State()
	u.sidebarEvent(&st, sidebar.SelectWorkspace{WorkspaceID: "w5", PaneID: "pw5"})
	frame()
	st = b.State()
	u.sidebarEvent(&st, sidebar.SelectWorkspace{WorkspaceID: "orch", PaneID: "porch"})
	frame()
	frame()
	if !u.fleet.on || u.fleet.view.Mode != other || u.fleet.view.Selected != "w3" {
		t.Fatalf("back on orch: on %v mode %v selected %q", u.fleet.on, u.fleet.view.Mode, u.fleet.view.Selected)
	}
}

// TestFleetRow: a row words what its worker asks and counts today's
// failed-check sends.
func TestFleetRow(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.Local)
	to := func(ws string, at time.Time) model.FleetMessage {
		return model.FleetMessage{Kind: model.FleetCI, At: at, To: model.FleetActor{Workspace: ws}}
	}
	msgs := []model.FleetMessage{to("w1", now.Add(-time.Minute)), to("w2", now.Add(-2*time.Minute)), to("w1", now.Add(-time.Hour)), to("w1", now.Add(-24*time.Hour))}
	w := &panel.Worker{Worker: model.Worker{ID: "w1"}, State: model.LaneFailed}
	if r := fleetRow(w, msgs, now); r.CISent != 2 || r.Ask != "" {
		t.Fatalf("failed worker: %+v", r)
	}
	w.State = model.LaneNeedsYou
	w.Activity = &model.Activity{State: model.StatePendingApproval, Command: "journalctl --user\n-u pitwall"}
	if r := fleetRow(w, nil, now); r.Ask != "asks to run a command" || r.Detail != "journalctl --user" {
		t.Fatalf("approval: %+v", r)
	}
	w.FormID = signOffForm("w1")
	if r := fleetRow(w, nil, now); r.Ask != "design ready to sign off" {
		t.Fatalf("sign-off: %+v", r)
	}
}

// TestFleetForcedTriageKeepsTabView: Triage forced open by a worker that
// needs you does not overwrite the view the tab chose.
func TestFleetForcedTriageKeepsTabView(t *testing.T) {
	u, b, keys, _, _ := fleetWindow(t)
	u.fleet.modes, u.fleet.lastMode = map[string]fleet.Mode{"orch": fleet.ModeTimeline}, fleet.ModeTimeline
	for i := range b.st.Activities {
		if a := &b.st.Activities[i]; a.WorkspaceID == "w3" {
			a.State, a.Detail, a.Options = model.StatePendingApproval, "Allow bash?", nil
		}
	}
	b.st.Version++
	keys(press("F", ctrlAlt))
	if u.fleet.view.Mode != fleet.ModeTriage {
		t.Fatalf("a worker asking: mode %v, want Triage", u.fleet.view.Mode)
	}
	if u.fleet.modes["orch"] != fleet.ModeTimeline || u.fleet.lastMode != fleet.ModeTimeline {
		t.Fatalf("forced Triage overwrote orch's view: %v, last %v", u.fleet.modes["orch"], u.fleet.lastMode)
	}
}

// TestFleetSwitchRedraws: v asks for another frame, so the new view shows
// without waiting for some other event.
func TestFleetSwitchRedraws(t *testing.T) {
	var r *input.Router
	u, _, keys, frame, _ := fleetWindow(t, &r)
	keys(press("F", ctrlAlt))
	for range 3 {
		frame()
	}
	r.WakeupTime()
	start := u.fleet.view.Mode
	r.Queue(press("V", 0))
	frame()
	if u.fleet.view.Mode == start {
		t.Fatal("v did not switch the view")
	}
	if at, ok := r.WakeupTime(); !ok || !at.IsZero() {
		t.Fatalf("v asked for no frame now: wakeup %v at %v", ok, at)
	}
}

// TestFleetKeyAnswersNewSelection: y and d answer a worker selected
// before, once its ask has armed, against the options of the frame they
// arrive in.
func TestFleetKeyAnswersNewSelection(t *testing.T) {
	u, b, keys, frame, _ := fleetWindow(t)
	for i := range b.st.Activities {
		if a := &b.st.Activities[i]; a.WorkspaceID == "w3" || a.WorkspaceID == "w5" {
			a.State, a.Detail, a.Options = model.StatePendingApproval, "Allow bash?", nil
		}
	}
	b.st.Version++
	keys(press("F", ctrlAlt))
	if u.fleet.view.Mode != fleet.ModeTriage {
		t.Fatalf("mode %v, want Triage", u.fleet.view.Mode)
	}
	u.fleet.view.Selected = "w3"
	armAnswers(frame)
	keys(press("Y", 0))
	u.fleet.view.Selected = "w5"
	armAnswers(frame)
	keys(press("D", 0))
	var answers []proto.Answer
	for _, m := range b.Sent() {
		if a, ok := m.(proto.Answer); ok {
			answers = append(answers, a)
		}
	}
	if len(answers) != 2 || answers[0].Pane != "pw3" || !answers[0].Allow || answers[1].Pane != "pw5" || answers[1].Allow {
		t.Fatalf("y on w3 then d on w5 sent %+v", answers)
	}
}

// TestFleetSignOffAct: Build it and Send back answer the worker's sign-off
// form with their button, and only while it is open.
func TestFleetSignOffAct(t *testing.T) {
	u, b, _, _, _ := fleetWindow(t)
	st := b.State()
	w := &panel.Worker{Worker: model.Worker{ID: "w3"}, PaneID: "pw3"}
	in := fleet.Inspect{SignOff: &fleet.SignOff{}}
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActBuild, Lane: "w3"}, w, in)
	in.SignOff.Open = true
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActBuild, Lane: "w3"}, w, in)
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActSendBack, Lane: "w3"}, w, in)
	var got []string
	for _, m := range b.Sent() {
		if a, ok := m.(proto.FormAnswer); ok {
			if a.ID != "stage-signoff-w3" {
				t.Fatalf("answered form %q", a.ID)
			}
			got = append(got, a.Answers)
		}
	}
	if want := []string{`{"button":"build"}`, `{"button":"send-back"}`}; !slices.Equal(got, want) {
		t.Fatalf("sign-off answers %q, want %q", got, want)
	}
}

// TestFleetSignOffFiles: the inspector reads a sign-off's screenshots and
// spec from the worktree wherever its pane went, decodes a screenshot
// again once it is overwritten, and forgets them and the filter on close.
func TestFleetSignOffFiles(t *testing.T) {
	dir := t.TempDir()
	writePNG := func(w, h int, at time.Time) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "working.png")
		if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "design", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "design", "ENG-1.md"), []byte("# Spec\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	writePNG(4, 3, at)
	fs := model.State{Panes: []model.Pane{{ID: "p", Cwd: filepath.Join(dir, "design", "sub")}}}
	w := &model.Workspace{ID: "w", Path: dir, ActiveTab: "t", Tabs: []model.Tab{{ID: "t", Layout: layout.Leaf("p")}}}
	w.Lane.SignOff = &model.StageSignOff{Spec: "design/ENG-1.md", Images: []string{"working.png"}}
	u := &ui{b: NewFakeBackend()}
	now := at.Add(time.Hour)
	so := u.signOff(&fs, w, now)
	if so == nil || len(so.Thumbs) != 1 || so.Thumbs[0].Size != image.Pt(4, 3) {
		t.Fatalf("first sign-off: %+v", so)
	}
	writePNG(6, 5, at.Add(time.Minute))
	if so = u.signOff(&fs, w, now.Add(time.Second)); so.Thumbs[0].Size != image.Pt(6, 5) {
		t.Fatalf("overwritten screenshot drawn at %v, want 6x5", so.Thumbs[0].Size)
	}
	// The pane that wrote it is gone: the spec opens from the worktree.
	spec := mdview.Resolve(so.Spec, signOffDir(&fs, w))
	var ops op.Ops
	if !openNow(t, u, gl.Context{Ops: &ops}, &fs, "gone", spec, image.Rect(0, 0, 100, 100)) || u.reader.Path() != filepath.Join(dir, "design", "ENG-1.md") {
		t.Fatalf("spec opened at %q, notice %q", u.reader.Path(), u.notice)
	}
	u.fleet.on, u.fleet.view.Filter = true, "phone"
	u.closeFleet()
	if u.fleet.thumbs != nil || u.fleet.view.Filter != "" {
		t.Fatalf("close kept thumbs %v, filter %q", u.fleet.thumbs, u.fleet.view.Filter)
	}
}

// TestFleetSignOffRemoteThumb checks that the fleet inspector fetches sign-off
// thumbnails for remote workspaces through WorkspaceImage (480px), updates even
// within the frame cache window when replies arrive, caches them within the
// revalidation window, revalidates overwritten screenshots and recovered
// errors, and forgets them on close.
func TestFleetSignOffRemoteThumb(t *testing.T) {
	t.Cleanup(func() { shownHost = "" })
	fb := NewFakeBackend()
	rf := &remoteImageFake{hostFake: hostFake{fb}, replies: map[wsImageKey]proto.WorkspaceImageResult{}}
	fb.mu.Lock()
	fb.st.Version = 1
	var wsIdx int = -1
	openedAt := time.Now().Add(-time.Minute)
	for i := range fb.st.Workspaces {
		if fb.st.Workspaces[i].ID == "w9" {
			wsIdx = i
			fb.st.Workspaces[i].Parent = "w11"
			fb.st.Workspaces[i].Path = "/srv/box/ledger"
			fb.st.Workspaces[i].Lane = model.Lane{
				Name:    "normal",
				Agent:   "designer",
				SignOff: &model.StageSignOff{Spec: "design/ENG-1.md", Images: []string{"design/card.png", "design/missing.png"}, OpenedAt: openedAt},
			}
			break
		}
	}
	fb.mu.Unlock()
	if wsIdx < 0 {
		t.Fatal("w9 missing from FakeBackend")
	}
	u := &ui{b: rf, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{session: "s2", workspace: "w9", keys: conventional}}
	u.fleet.on, u.fleet.ws, u.fleet.view.Selected = true, "w9", "w9"

	encodePNG := func(w, h int) []byte {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	cardKey := wsImageKey{remote: true, ws: "w9", path: "design/card.png"}
	missKey := wsImageKey{remote: true, ws: "w9", path: "design/missing.png"}

	st := fb.State()
	now := time.Now()
	// Frame 1: pending replies -> loading placeholder and 480px requests.
	f1, _ := u.fleetFrame(&st, now)
	if f1.Inspect.SignOff == nil || len(f1.Inspect.SignOff.Thumbs) != 2 {
		t.Fatalf("frame 1 sign-off = %+v", f1.Inspect.SignOff)
	}
	if f1.Inspect.SignOff.Thumbs[0].Size != (image.Point{}) || !strings.Contains(f1.Inspect.SignOff.Thumbs[0].Name, "Loading") {
		t.Fatalf("pending thumb = %+v, want Loading placeholder", f1.Inspect.SignOff.Thumbs[0])
	}
	if len(rf.calls) != 2 || rf.calls[0].MaxWidth != 480 || rf.calls[0].Workspace != "w9" {
		t.Fatalf("remote thumb requests = %+v", rf.calls)
	}

	// Deliver replies and request a frame within the 1s cache window.
	rf.replies[cardKey] = proto.WorkspaceImageResult{Workspace: "w9", Path: "design/card.png", MaxWidth: 480, Data: encodePNG(20, 10), ModTime: 100}
	rf.replies[missKey] = proto.WorkspaceImageResult{Workspace: "w9", Path: "design/missing.png", MaxWidth: 480, Err: "image not found"}

	f2, _ := u.fleetFrame(&st, now.Add(50*time.Millisecond))
	if f2.Inspect.SignOff == nil || len(f2.Inspect.SignOff.Thumbs) != 2 {
		t.Fatalf("frame 2 sign-off = %+v", f2.Inspect.SignOff)
	}
	if f2.Inspect.SignOff.Thumbs[0].Size != image.Pt(20, 10) || f2.Inspect.SignOff.Thumbs[0].Name != "card.png" {
		t.Fatalf("loaded remote thumb = %+v, want 20x10 card.png", f2.Inspect.SignOff.Thumbs[0])
	}
	if f2.Inspect.SignOff.Thumbs[1].Size != (image.Point{}) || !strings.Contains(f2.Inspect.SignOff.Thumbs[1].Name, "image not found") {
		t.Fatalf("errored remote thumb = %+v, want error in name", f2.Inspect.SignOff.Thumbs[1])
	}

	// Within the revalidation window (even if state version changes), thumbs stay cached.
	before := len(rf.calls)
	st.Version++
	_, _ = u.fleetFrame(&st, now.Add(500*time.Millisecond))
	if len(rf.calls) != before {
		t.Fatalf("remote thumbs re-requested within cache window: before=%d after=%d", before, len(rf.calls))
	}

	// Overwrite card.png and create missing.png on the remote host: after the
	// revalidation window elapses, Fleet revalidates with ModTime and picks up
	// the new 30x15 screenshot and the newly created file.
	rf.replies[cardKey] = proto.WorkspaceImageResult{Workspace: "w9", Path: "design/card.png", MaxWidth: 480, Data: encodePNG(30, 15), ModTime: 200}
	rf.replies[missKey] = proto.WorkspaceImageResult{Workspace: "w9", Path: "design/missing.png", MaxWidth: 480, Data: encodePNG(12, 8), ModTime: 201}
	f3, _ := u.fleetFrame(&st, now.Add(3*time.Second))
	if f3.Inspect.SignOff.Thumbs[0].Size != image.Pt(30, 15) {
		t.Fatalf("overwritten remote screenshot drawn at %v, want 30x15", f3.Inspect.SignOff.Thumbs[0].Size)
	}
	if f3.Inspect.SignOff.Thumbs[1].Size != image.Pt(12, 8) || f3.Inspect.SignOff.Thumbs[1].Name != "missing.png" {
		t.Fatalf("recovered remote screenshot = %+v, want 12x8 missing.png", f3.Inspect.SignOff.Thumbs[1])
	}
	// Verify card.png's revalidation sent the prior ModTime (100).
	var sawCond bool
	for _, c := range rf.calls[before:] {
		if c.Path == "design/card.png" && c.ModTime == 100 {
			sawCond = true
		}
	}
	if !sawCond {
		t.Fatalf("revalidation did not send prior ModTime 100: calls=%+v", rf.calls[before:])
	}

	// A new sign-off reusing the same filename revalidates immediately even
	// within the TTL window.
	rf.replies[cardKey] = proto.WorkspaceImageResult{Workspace: "w9", Path: "design/card.png", MaxWidth: 480, Data: encodePNG(40, 20), ModTime: 300}
	st.Version++
	st.Workspaces[wsIdx].Lane.SignOff = &model.StageSignOff{Spec: "design/ENG-1.md", Images: []string{"design/card.png", "design/missing.png"}, OpenedAt: openedAt.Add(time.Minute)}
	f4, _ := u.fleetFrame(&st, now.Add(3*time.Second+100*time.Millisecond))
	if f4.Inspect.SignOff.Thumbs[0].Size != image.Pt(40, 20) {
		t.Fatalf("new sign-off reusing filename drawn at %v, want 40x20", f4.Inspect.SignOff.Thumbs[0].Size)
	}

	// An unchanged revalidation after the TTL elapses keeps the cached thumb
	// without re-decoding (thumbsLoaded does not increment).
	loadedBefore := u.fleet.thumbsLoaded.Load()
	f5, _ := u.fleetFrame(&st, now.Add(6*time.Second))
	if f5.Inspect.SignOff.Thumbs[0].Size != image.Pt(40, 20) || u.fleet.thumbsLoaded.Load() != loadedBefore {
		t.Fatalf("unchanged revalidation = %+v, thumbsLoaded %d -> %d", f5.Inspect.SignOff.Thumbs[0], loadedBefore, u.fleet.thumbsLoaded.Load())
	}

	// Closing and reopening Fleet immediately (within the 1s frame cache window)
	// drops cached thumbs and re-fetches unconditionally with ModTime == 0.
	u.closeFleet()
	if u.fleet.thumbs != nil {
		t.Fatalf("closeFleet kept thumbs: %v", u.fleet.thumbs)
	}
	u.fleet.on, u.fleet.ws, u.fleet.view.Selected = true, "w9", "w9"
	reopenBefore := len(rf.calls)
	rf.replies[cardKey] = proto.WorkspaceImageResult{Workspace: "w9", Path: "design/card.png", MaxWidth: 480, Data: encodePNG(48, 24), ModTime: 400}
	f6, _ := u.fleetFrame(&st, now.Add(6*time.Second+100*time.Millisecond))
	if f6.Inspect.SignOff == nil || f6.Inspect.SignOff.Thumbs[0].Size != image.Pt(48, 24) {
		t.Fatalf("after reopen sign-off = %+v, want 48x24", f6.Inspect.SignOff)
	}
	var sawUnconditional bool
	for _, c := range rf.calls[reopenBefore:] {
		if c.Path == "design/card.png" && c.ModTime == 0 {
			sawUnconditional = true
		}
	}
	if !sawUnconditional {
		t.Fatalf("reopen did not fetch card.png unconditionally: calls=%+v", rf.calls[reopenBefore:])
	}
}

// TestFleetRemoteThumbExpiryRedraw checks that an idle Fleet inspector schedules
// a redraw for the 2-second remote thumbnail revalidation deadline, revalidates
// at that deadline even inside the 1-second frame cache window, and reschedules
// after an Unchanged reply.
func TestFleetRemoteThumbExpiryRedraw(t *testing.T) {
	t.Cleanup(func() { shownHost = "" })
	fb := NewFakeBackend()
	rf := &remoteImageFake{hostFake: hostFake{fb}, replies: map[wsImageKey]proto.WorkspaceImageResult{}}
	fb.mu.Lock()
	fb.st.Version = 1
	openedAt := time.Now().Add(-time.Minute)
	for i := range fb.st.Workspaces {
		if fb.st.Workspaces[i].ID == "w9" {
			fb.st.Workspaces[i].Parent = "w11"
			fb.st.Workspaces[i].Path = "/srv/box/ledger"
			fb.st.Workspaces[i].Lane = model.Lane{
				Name:    "normal",
				Agent:   "designer",
				SignOff: &model.StageSignOff{Spec: "design/ENG-1.md", Images: []string{"design/card.png"}, OpenedAt: openedAt},
			}
			break
		}
	}
	fb.mu.Unlock()

	encodePNG := func(w, h int) []byte {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	cardKey := wsImageKey{remote: true, ws: "w9", path: "design/card.png"}
	rf.replies[cardKey] = proto.WorkspaceImageResult{Workspace: "w9", Path: "design/card.png", MaxWidth: 480, Data: encodePNG(20, 10), ModTime: 100}

	u := &ui{b: rf, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{session: "s2", workspace: "w9", keys: conventional}}
	u.fleet.on, u.fleet.ws, u.fleet.view.Selected = true, "w9", "w9"
	var r input.Router
	var ops op.Ops
	st := fb.State()
	drawAt := func(at time.Time) {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1440, 860)), Now: at}
		u.layoutFleet(gtx, &st)
		r.Frame(&ops)
	}

	t0 := time.Now()
	drawAt(t0)
	if at, ok := r.WakeupTime(); !ok || !at.Equal(t0.Add(remoteThumbRevalidate)) {
		t.Fatalf("after initial load: wakeup = (%v, %v), want (%v, true)", at, ok, t0.Add(remoteThumbRevalidate))
	}

	// Rebuild frame at t0+1.5s (inside the 2s TTL) so cacheAt is only 0.5s old at t0+2s.
	st.Version++
	drawAt(t0.Add(1500 * time.Millisecond))
	if at, ok := r.WakeupTime(); !ok || !at.Equal(t0.Add(remoteThumbRevalidate)) {
		t.Fatalf("mid-TTL frame: wakeup = (%v, %v), want (%v, true)", at, ok, t0.Add(remoteThumbRevalidate))
	}

	// At t0+2s the frame cache is only 0.5s old, yet expiry must still trigger
	// revalidation and pick up the overwritten 30x15 screenshot.
	rf.replies[cardKey] = proto.WorkspaceImageResult{Workspace: "w9", Path: "design/card.png", MaxWidth: 480, Data: encodePNG(30, 15), ModTime: 200}
	t1 := t0.Add(remoteThumbRevalidate)
	drawAt(t1)
	if u.fleet.shownInspect.SignOff == nil || len(u.fleet.shownInspect.SignOff.Thumbs) != 1 || u.fleet.shownInspect.SignOff.Thumbs[0].Size != image.Pt(30, 15) {
		t.Fatalf("at 2s deadline: sign-off = %+v, want 30x15", u.fleet.shownInspect.SignOff)
	}
	if at, ok := r.WakeupTime(); !ok || !at.Equal(t1.Add(remoteThumbRevalidate)) {
		t.Fatalf("after reload: wakeup = (%v, %v), want (%v, true)", at, ok, t1.Add(remoteThumbRevalidate))
	}

	// An Unchanged revalidation at t1+2s must still schedule the next 2s wakeup.
	t2 := t1.Add(remoteThumbRevalidate)
	drawAt(t2)
	if at, ok := r.WakeupTime(); !ok || !at.Equal(t2.Add(remoteThumbRevalidate)) {
		t.Fatalf("after Unchanged revalidation: wakeup = (%v, %v), want (%v, true)", at, ok, t2.Add(remoteThumbRevalidate))
	}
}
