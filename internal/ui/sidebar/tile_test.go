package sidebar

import (
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestStateMark: the dot takes the state's color, or rings in Muted for
// Background and Watching, pulses for Working and Connecting; the word is
// colored only for Working, Connecting and the three that need the user.
func TestStateMark(t *testing.T) {
	th := theme.Dark()
	cases := []struct {
		a                  model.Activity
		word               string
		loud, ring, pulses bool
	}{
		{model.Activity{State: model.StatePendingApproval}, "Approval", true, false, false},
		{model.Activity{State: model.StateAwaitingInput}, "Input", true, false, false},
		{model.Activity{State: model.StateError}, "Error", true, false, false},
		{model.Activity{State: model.StateWorking}, "Working", true, false, true},
		{model.Activity{State: model.StateWorking, Background: true}, "Background", false, true, false},
		{model.Activity{State: model.StateConnecting}, "Connecting", true, false, true},
		{model.Activity{State: model.StateWatching}, "Watching", false, true, false},
		{model.Activity{State: model.StatePROpen}, "PR open", false, false, false},
		{model.Activity{State: model.StateTerminalRunning}, "Running", false, false, false},
		{model.Activity{State: model.StateTerminalRunning, Detail: "btop"}, "btop", false, false, false},
		{model.Activity{State: model.StatePlanReady}, "Plan Ready", false, false, false},
		{model.Activity{State: model.StateCompleted}, "Done", false, false, false},
		{model.Activity{State: model.StateParked}, "Parked", false, false, false},
	}
	for _, c := range cases {
		m := markOf(th, c.a)
		if m.word != c.word || m.loud != c.loud || m.ring != c.ring || m.pulses != c.pulses {
			t.Errorf("%s: got %q loud=%v ring=%v pulses=%v, want %q %v %v %v", c.a.State, m.word, m.loud, m.ring, m.pulses, c.word, c.loud, c.ring, c.pulses)
		}
		want := StateColor(th, c.a.State)
		if c.ring {
			want = th.Muted
		}
		if m.dot != want {
			t.Errorf("%s: dot %v, want %v", c.a.State, m.dot, want)
		}
	}
}

// TestTileStyle: Quiet Rail rows sit flat on th.Sidebar when idle, live or
// finished; only active/selected tabs and blocked/plan/error action cards take
// a tinted fill and 1dp inset ring at 8dp radius.
func TestTileStyle(t *testing.T) {
	th := theme.Dark()
	act := func(s model.AgentState) *model.Activity { return &model.Activity{State: s} }

	if tileRadius != 8 {
		t.Errorf("tileRadius = %v, want 8", tileRadius)
	}
	for _, tc := range []struct {
		name string
		a    *model.Activity
		dim  bool
	}{
		{"idle", nil, true},
		{"working", act(model.StateWorking), false},
		{"completed", act(model.StateCompleted), true},
		{"parked", act(model.StateParked), true},
	} {
		if f := tileStyle(th, tc.a, false); f != th.Sidebar {
			t.Errorf("%s fill = %v, want flat th.Sidebar %v", tc.name, f, th.Sidebar)
		}
		if r := tileRing(th, tc.a, false); r.A != 0 {
			t.Errorf("%s ring = %v, want no ring", tc.name, r)
		}
		c, bold := titleStyle(th, tc.a)
		if tc.dim && (c == th.Fg || bold) {
			t.Errorf("%s title stays bright/bold", tc.name)
		}
		if !tc.dim && (c != th.Fg || !bold) {
			t.Errorf("%s title dims", tc.name)
		}
	}

	if f := tileStyle(th, act(model.StateCompleted), true); f != theme.Mix(th.Sidebar, th.Primary, 0.13) {
		t.Errorf("selected fill = %v", f)
	}
	if r := tileRing(th, act(model.StateCompleted), true); r != theme.Mix(th.Sidebar, th.Primary, 0.28) {
		t.Errorf("selected ring = %v", r)
	}

	amberFill, amberRing := theme.Mix(th.Sidebar, th.Yellow, 0.10), theme.Mix(th.Sidebar, th.Yellow, 0.24)
	if f, r := tileStyle(th, act(model.StatePendingApproval), true), tileRing(th, act(model.StatePendingApproval), true); f != amberFill || r != amberRing {
		t.Errorf("selected approval = (%v, %v), want amber (%v, %v)", f, r, amberFill, amberRing)
	}
	if f, r := tileStyle(th, act(model.StateAwaitingInput), false), tileRing(th, act(model.StateAwaitingInput), false); f != amberFill || r != amberRing {
		t.Errorf("input = (%v, %v), want amber (%v, %v)", f, r, amberFill, amberRing)
	}
	purpleFill, purpleRing := theme.Mix(th.Sidebar, th.Purple, 0.10), theme.Mix(th.Sidebar, th.Purple, 0.24)
	if f, r := tileStyle(th, act(model.StatePlanReady), false), tileRing(th, act(model.StatePlanReady), false); f != purpleFill || r != purpleRing {
		t.Errorf("plan = (%v, %v), want purple (%v, %v)", f, r, purpleFill, purpleRing)
	}
	if c, bold := titleStyle(th, act(model.StatePlanReady)); c != th.Fg || !bold {
		t.Error("plan card title dims")
	}
	redFill, redRing := theme.Mix(th.Sidebar, th.Red, 0.10), theme.Mix(th.Sidebar, th.Red, 0.24)
	if f, r := tileStyle(th, act(model.StateError), false), tileRing(th, act(model.StateError), false); f != redFill || r != redRing {
		t.Errorf("error = (%v, %v), want red (%v, %v)", f, r, redFill, redRing)
	}

	if whyLine(&model.Activity{State: model.StatePendingApproval, Detail: "Run: go test\nmore"}) != "Run: go test" {
		t.Error("an approval's reason is its detail's first line")
	}
	if whyLine(&model.Activity{State: model.StatePlanReady, Detail: "Plan ready (4 files)"}) != "Plan ready (4 files)" {
		t.Error("a plan's reason is its detail's first line")
	}
	if whyLine(&model.Activity{State: model.StateWorking, Detail: "x"}) != "" {
		t.Error("a working tab has no reason line")
	}
	if drawerFill(th, amberFill) == amberFill {
		t.Error("drawer fill does not deepen card fill")
	}
}

// TestSeenDone: a finished turn reads Done or PR open until the user has looked at it,
// and other states stay.
func TestSeenDone(t *testing.T) {
	for _, tc := range []struct {
		name string
		a    model.Activity
		want string // "" for no state on the row
	}{
		{"unseen", model.Activity{State: model.StateCompleted, Unseen: true}, "Done"},
		{"seen", model.Activity{State: model.StateCompleted}, ""},
		{"unseen PR", model.Activity{State: model.StatePROpen, Unseen: true}, "PR open"},
		{"seen PR", model.Activity{State: model.StatePROpen}, ""},
		{"seen, resumes", model.Activity{State: model.StateCompleted, Resumes: time.Now().Add(time.Hour)}, "Resumes"},
		{"working", model.Activity{State: model.StateWorking}, "Working"},
		{"seen error", model.Activity{State: model.StateError}, "Error"},
	} {
		tc.a.PaneID, tc.a.WorkspaceID, tc.a.Provider = "p", "u2", model.ProviderClaude
		h := &dragHarness{t: t, now: time.Unix(1e9, 0), st: model.State{
			Workspaces: []model.Workspace{{ID: "u1", Name: "u1"}, {ID: "u2", Name: "u2"}},
			Panes:      []model.Pane{{ID: "p", WorkspaceID: "u2", Provider: model.ProviderClaude}},
			Activities: []model.Activity{tc.a},
		}}
		h.frame()
		got := ""
		for _, l := range semanticLabels(&h.r) {
			for _, word := range []string{"Done", "PR open", "Resumes", "Working", "Error"} {
				if strings.HasPrefix(l, word) {
					got = word
				}
			}
		}
		if got != tc.want {
			t.Errorf("%s: the row says %q, want %q", tc.name, got, tc.want)
		}
	}
}
