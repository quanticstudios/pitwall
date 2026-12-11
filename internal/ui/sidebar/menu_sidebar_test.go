package sidebar

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func menuStep(s *Sidebar, th *theme.Theme, st *model.State, active string) []Event {
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Source:      r.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(760, 760)),
		Now:         time.Unix(1e9, 0),
	}
	_, evs := s.Layout(gtx, th, st, "", active)
	r.Frame(&ops)
	return evs
}

func TestTabMenuSidebarChoices(t *testing.T) {
	st := model.State{
		Workspaces: []model.Workspace{{ID: "w1", Name: "alpha"}, {ID: "w2", Name: "beta"}},
	}
	th := theme.Dark()
	var s Sidebar
	s.TabSidebar = map[string]string{"w1": SidebarOpen}

	// Open w1's menu and click Sidebar: opens the flyout, never cycles directly.
	s.menuWS = "w1"
	menuStep(&s, th, &st, "w1")
	s.menuItem[actSidebar].Click()
	if evs := menuStep(&s, th, &st, "w1"); len(evs) != 0 || !s.moveOpen || s.flyAct != actSidebar {
		t.Fatalf("clicking Sidebar in tab menu: moveOpen=%v flyAct=%d evs=%#v", s.moveOpen, s.flyAct, evs)
	}

	// Pick each of the three choices from the flyout.
	for i, want := range []string{SidebarInherit, SidebarOpen, SidebarClosed} {
		s.menuWS = "w1"
		s.moveOpen, s.flyAct = true, actSidebar
		menuStep(&s, th, &st, "w1")
		s.sidebarBtn[i].Click()
		evs := menuStep(&s, th, &st, "w1")
		wantEv := SetTabSidebar{WorkspaceID: "w1", Mode: want}
		if !slices.Contains(evs, Event(wantEv)) {
			t.Fatalf("choice %d (%q): got %#v, want %#v", i, want, evs, wantEv)
		}
		if s.menuWS != "" || s.moveOpen {
			t.Fatalf("choice %d left menu open: menuWS=%q moveOpen=%v", i, s.menuWS, s.moveOpen)
		}
	}

	// Keyboard navigation enters the Sidebar flyout and picks Closed.
	s.Focus(&st, "", "w1")
	s.Key(&st, "", "w1", key.Event{Name: key.NameF10, Modifiers: key.ModShift, State: key.Press})
	menuStep(&s, th, &st, "w1")
	for range 12 {
		if s.cur.item == &s.menuItem[actSidebar] {
			break
		}
		s.Key(&st, "", "w1", key.Event{Name: key.NameDownArrow, State: key.Press})
	}
	if s.cur.item != &s.menuItem[actSidebar] {
		t.Fatalf("could not navigate to Sidebar item in tab menu")
	}
	s.Key(&st, "", "w1", key.Event{Name: key.NameRightArrow, State: key.Press})
	menuStep(&s, th, &st, "w1")
	if !s.moveOpen || s.flyAct != actSidebar || !s.cur.inFly {
		t.Fatalf("Right on Sidebar: moveOpen=%v flyAct=%d inFly=%v", s.moveOpen, s.flyAct, s.cur.inFly)
	}
	s.Key(&st, "", "w1", key.Event{Name: key.NameDownArrow, State: key.Press})
	s.Key(&st, "", "w1", key.Event{Name: key.NameDownArrow, State: key.Press})
	s.Key(&st, "", "w1", key.Event{Name: key.NameReturn, State: key.Press})
	evs := menuStep(&s, th, &st, "w1")
	if !slices.Contains(evs, Event(SetTabSidebar{WorkspaceID: "w1", Mode: SidebarClosed})) {
		t.Fatalf("keyboard pick Closed: got %#v", evs)
	}
}

func TestFolderMenuSidebarChoices(t *testing.T) {
	st := model.State{
		Projects:   []model.Project{{ID: "g1", Name: "fleet", Kind: model.ProjectGit}},
		Workspaces: []model.Workspace{{ID: "w1", Name: "alpha", ProjectID: "g1"}},
	}
	th := theme.Dark()
	var s Sidebar
	s.GroupSidebar = map[string]string{"g1": SidebarClosed}

	// Open g1's menu and click Sidebar: opens flyout, never cycles directly.
	s.groupMenu = "g1"
	menuStep(&s, th, &st, "w1")
	s.groupItem[groupActSidebar].Click()
	if evs := menuStep(&s, th, &st, "w1"); len(evs) != 0 || !s.moveOpen || s.flyAct != actSidebar {
		t.Fatalf("clicking Sidebar in folder menu: moveOpen=%v flyAct=%d evs=%#v", s.moveOpen, s.flyAct, evs)
	}

	// Pick each of the three choices from the flyout.
	for i, want := range []string{SidebarInherit, SidebarOpen, SidebarClosed} {
		s.groupMenu = "g1"
		s.moveOpen, s.flyAct = true, actSidebar
		menuStep(&s, th, &st, "w1")
		s.sidebarBtn[i].Click()
		evs := menuStep(&s, th, &st, "w1")
		wantEv := SetGroupSidebar{GroupID: "g1", Mode: want}
		if !slices.Contains(evs, Event(wantEv)) {
			t.Fatalf("folder choice %d (%q): got %#v, want %#v", i, want, evs, wantEv)
		}
		if s.groupMenu != "" || s.moveOpen {
			t.Fatalf("folder choice %d left menu open: groupMenu=%q moveOpen=%v", i, s.groupMenu, s.moveOpen)
		}
	}
}

func TestTabMenuSidebarMultiSelect(t *testing.T) {
	st := model.State{
		Workspaces: []model.Workspace{{ID: "w1", Name: "alpha"}, {ID: "w2", Name: "beta"}, {ID: "w3", Name: "gamma"}},
	}
	th := theme.Dark()
	var s Sidebar
	menuStep(&s, th, &st, "w1") // initialize sidebar state before selecting
	s.selected["w1"] = true
	s.selected["w2"] = true

	// Mixed overrides (w1 open, w2 closed): no choice is marked.
	s.TabSidebar = map[string]string{"w1": SidebarOpen, "w2": SidebarClosed}
	cur, marked := commonSidebarMode([]string{"w1", "w2"}, s.TabSidebar)
	if marked || cur != "" {
		t.Fatalf("mixed open/closed: got (%q, %v), want (\"\", false)", cur, marked)
	}
	for _, r := range s.sidebarFlyoutRows(th, cur, marked) {
		if r.icon != "" {
			t.Fatalf("mixed flyout row %q has icon %q, want none", r.text, r.icon)
		}
	}
	// Mixed override and unset (w1 open, w2 inherit): no choice is marked.
	s.TabSidebar = map[string]string{"w1": SidebarOpen}
	if cur, marked := commonSidebarMode([]string{"w1", "w2"}, s.TabSidebar); marked || cur != "" {
		t.Fatalf("mixed open/inherit: got (%q, %v), want (\"\", false)", cur, marked)
	}
	// All selected tabs share Open: Open is marked.
	s.TabSidebar = map[string]string{"w1": SidebarOpen, "w2": SidebarOpen}
	cur, marked = commonSidebarMode([]string{"w1", "w2"}, s.TabSidebar)
	if !marked || cur != SidebarOpen {
		t.Fatalf("all open: got (%q, %v), want (%q, true)", cur, marked, SidebarOpen)
	}
	rows := s.sidebarFlyoutRows(th, cur, marked)
	if rows[0].icon != "" || rows[1].icon != icCheck || rows[2].icon != "" {
		t.Fatalf("all-open flyout icons = [%q %q %q], want only Open checked", rows[0].icon, rows[1].icon, rows[2].icon)
	}
	// All selected tabs unset: Same as window (SidebarInherit) is marked.
	s.TabSidebar = nil
	cur, marked = commonSidebarMode([]string{"w1", "w2"}, s.TabSidebar)
	if !marked || cur != SidebarInherit {
		t.Fatalf("all inherit: got (%q, %v), want (%q, true)", cur, marked, SidebarInherit)
	}
	rows = s.sidebarFlyoutRows(th, cur, marked)
	if rows[0].icon != icCheck || rows[1].icon != "" || rows[2].icon != "" {
		t.Fatalf("all-inherit flyout icons = [%q %q %q], want only Same as window checked", rows[0].icon, rows[1].icon, rows[2].icon)
	}

	// Clicking Closed in the tab menu applies to every selected tab.
	s.TabSidebar = map[string]string{"w1": SidebarOpen, "w2": SidebarClosed}
	s.menuWS = "w1"
	s.moveOpen, s.flyAct = true, actSidebar
	menuStep(&s, th, &st, "w1")
	s.sidebarBtn[2].Click()
	evs := menuStep(&s, th, &st, "w1")
	want := []Event{
		SetTabSidebar{WorkspaceID: "w1", Mode: SidebarClosed},
		SetTabSidebar{WorkspaceID: "w2", Mode: SidebarClosed},
	}
	for _, w := range want {
		if !slices.Contains(evs, w) {
			t.Fatalf("multi-select pick Closed: got %#v, missing %#v", evs, w)
		}
	}
	if slices.Contains(evs, Event(SetTabSidebar{WorkspaceID: "w3", Mode: SidebarClosed})) {
		t.Fatalf("multi-select touched unselected tab w3: %#v", evs)
	}
}
