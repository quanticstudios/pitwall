package app

import (
	"image"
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
