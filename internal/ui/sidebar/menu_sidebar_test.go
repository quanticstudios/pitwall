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
