package sidebar

import (
	"image"
	"slices"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestDevURLClicks(t *testing.T) {
	w := model.Workspace{ID: "w", Branch: "fix/login", Path: "/srv/web-app/.worktrees/fix-login", WorktreeRoot: "/srv/web-app", Ports: model.PortBlock{First: 3010, Last: 3019}}
	s := Sidebar{DevProxyPort: 7778}
	v := &view{st: &model.State{Listening: map[string][]int{"w": {3010}}}}
	s.rows = map[string]*rowState{}
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Constraints: layout.Exact(image.Pt(288, 800))}
	for _, port := range []int{7778, 0} {
		s.DevProxyPort = port
		s.events = nil
		s.row(w.ID).port.Click()
		s.prClicks(gtx, v, w)
		if len(s.events) != 1 || s.events[0] != (OpenPort{Port: 3010, URL: w.DevURL(port)}) {
			t.Fatalf("port %d: %v", port, s.events)
		}
	}
	s.events = nil
	s.hover.shown, s.cardURL = w.ID, w.DevURL(7778)
	s.cardPort.Click()
	s.radarInput(gtx)
	if len(s.events) != 1 || s.events[0] != (OpenPort{URL: s.cardURL}) {
		t.Fatalf("hover events: %v", s.events)
	}
}

func TestDevURLLocalOnly(t *testing.T) {
	w := model.Workspace{ID: "w", Branch: "fix/login", Path: "/srv/web-app/.worktrees/fix-login", WorktreeRoot: "/srv/web-app", Ports: model.PortBlock{First: 3010, Last: 3019}}
	s := Sidebar{DevProxyPort: 7778}
	if s.devURL(w) != "http://fix-login.web-app.localhost:7778" {
		t.Fatal("local URL missing")
	}
	s.DevProxyPort = 0
	if s.devURL(w) != "" {
		t.Fatal("disabled proxy URL")
	}
	s.DevProxyPort, s.Host = 7778, "box"
	if s.devURL(w) != "" {
		t.Fatal("remote URL")
	}
	s.Host = ""
	s.HostOf = func(string) string { return "box" }
	if s.devURL(w) != "" {
		t.Fatal("shared remote URL without remote dev proxy")
	}

	// With RemoteDevProxyPort set, both standalone --host and shared remote tabs
	// get named URLs and clickable port chips.
	s.RemoteDevProxyPort = 7778
	if got := s.devURL(w); got != "http://fix-login.web-app.localhost:7778" {
		t.Fatalf("shared remote URL = %q", got)
	}
	s.Host, s.HostOf = "box", nil
	if got := s.devURL(w); got != "http://fix-login.web-app.localhost:7778" {
		t.Fatalf("--host remote URL = %q", got)
	}

	// Non-worktree remote server port uses the direct host-port route.
	plain := model.Workspace{ID: "plain"}
	v := &view{st: &model.State{Servers: map[string][]model.Server{"plain": {{PID: 9, Ports: []int{5173}}}}}}
	s.rows = map[string]*rowState{}
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Constraints: layout.Exact(image.Pt(288, 800))}
	s.row(plain.ID).port.Click()
	s.prClicks(gtx, v, plain)
	if len(s.events) != 1 || s.events[0] != (OpenPort{Port: 5173, URL: "http://p5173.box.host.localhost:7778"}) {
		t.Fatalf("remote server chip events: %+v", s.events)
	}
}

// TestCardHoldsForURL: a card whose only button is its dev-server URL
// stays open under the pointer, so the URL can be clicked.
func TestCardHoldsForURL(t *testing.T) {
	if (card{}).holds(crewPort{}) {
		t.Fatal("a card with nothing to click held")
	}
	if !(card{url: "http://fix-login.web-app.localhost:7778"}).holds(crewPort{}) {
		t.Fatal("a card with a dev-server URL closed under the pointer")
	}
}

// TestClearMergeAlert: the red mark pitwall leaves when it turns Merge when
// green off can be cleared, with or without a pull request. There is nothing
// to clear while it is on, or off with no reason.
func TestClearMergeAlert(t *testing.T) {
	const why = "the pull request was closed"
	for _, c := range []struct {
		am   model.AutoMerge
		pr   model.PRState
		want bool
	}{
		{model.AutoMerge{Why: why}, "", true},
		{model.AutoMerge{Why: why}, model.PRClosed, true},
		{model.AutoMerge{Why: why}, model.PROpen, true},
		{model.AutoMerge{On: true, Why: "checks are running"}, model.PROpen, false},
		{model.AutoMerge{}, model.PROpen, false},
	} {
		h := newWorkersHarness(t, false, true)
		h.s.MergeGreen = true
		h.st.Workspaces[1].AutoMerge = c.am
		if c.pr != "" {
			h.st.Stats = map[string]model.BranchStats{"x": {}}
			h.st.PRs = map[string]model.PR{"x": {Number: 9, State: c.pr}}
		}
		h.s.menuWS = "x"
		h.frame()
		h.s.menuItem[actClearGreen].Click()
		if got := slices.Contains(h.frame(), Event(ClearMergeGreen{WorkspaceID: "x"})); got != c.want {
			t.Errorf("%+v, pull request %q: cleared %t, want %t", c.am, c.pr, got, c.want)
		}
	}
}
