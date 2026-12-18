package sidebar

import (
	"fmt"
	"image"
	"image/color"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	lay "github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/board"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// boardHarness draws the board 800 by 600 against st, n approvals that
// ask for a short command, each in a tab of its own, and a finished tab.
type boardHarness struct {
	s   Sidebar
	st  model.State
	r   input.Router
	ops op.Ops
	now time.Time
}

func newBoardHarness(n int) *boardHarness {
	h := &boardHarness{now: time.Unix(1e9, 0)}
	h.s.Answers = true
	add := func(id string, a model.Activity) {
		h.st.Workspaces = append(h.st.Workspaces, model.Workspace{ID: id, Label: id, Tabs: []model.Tab{{ID: "t" + id, Layout: &lay.Node{Pane: "p" + id}}}, ActiveTab: "t" + id})
		h.st.Panes = append(h.st.Panes, model.Pane{ID: "p" + id, WorkspaceID: id, Provider: model.ProviderClaude})
		a.PaneID, a.WorkspaceID, a.Provider = "p"+id, id, model.ProviderClaude
		h.st.Activities = append(h.st.Activities, a)
	}
	for i := range n {
		add(fmt.Sprintf("a%02d", i), model.Activity{State: model.StatePendingApproval, Command: "ls", UpdatedAt: h.now.Add(time.Duration(i-100) * time.Minute)})
	}
	add("done", model.Activity{State: model.StateCompleted, UpdatedAt: h.now.Add(-time.Hour)})
	h.s.BoardFocus()
	h.frame()
	h.frame()
	return h
}

func (h *boardHarness) frame() []Event {
	h.ops.Reset()
	gtx := layout.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(800, 600)), Now: h.now}
	evs := h.s.Board(gtx, theme.Dark(), &h.st, BoardOptions{})
	h.r.Frame(&h.ops)
	return evs
}

// key presses k on the focused board and draws the frames that follow.
func (h *boardHarness) key(k key.Name) {
	h.r.Queue(key.Event{Name: k, State: key.Press})
	h.frame()
	h.frame()
}

// TestBoardScrollKeepsAway: a selected card does not pull the board back
// to its column after the user scrolls sideways away from it.
func TestBoardScrollKeepsAway(t *testing.T) {
	h := newBoardHarness(1)
	h.s.bd.cur = "a00" // clicked
	h.frame()
	h.s.bd.x = 600
	h.frame()
	h.frame()
	if h.s.bd.x == 0 {
		t.Fatalf("scrolling away from the selected card's column snapped back")
	}
	h.key(key.NameDownArrow)
	if h.s.bd.cur != "a00" || h.s.bd.x != 0 {
		t.Errorf("Down: cursor %q, scrolled to %d, want a00 in view at 0", h.s.bd.cur, h.s.bd.x)
	}
}

// TestBoardAnswersShownCards: allow_prompt answers the focused card only
// while it is drawn whole on screen; an arrow key scrolls its column so it
// is.
func TestBoardAnswersShownCards(t *testing.T) {
	h := newBoardHarness(12)
	h.s.bd.cur = "a11" // below the column's fold
	for range 3 {
		h.now = h.now.Add(time.Second)
		h.frame()
	}
	if ev, ok := h.s.BoardAnswer(true, h.now); ok {
		t.Fatalf("answered a card below the fold: %+v", ev)
	}
	h.s.bd.cur = "a10"
	h.key(key.NameDownArrow) // back to a11, which the column scrolls to
	for range 3 {
		h.now = h.now.Add(time.Second)
		h.frame()
	}
	ev, ok := h.s.BoardAnswer(true, h.now)
	if a, _ := ev.(Answer); !ok || a.PaneID != "pa11" || !a.Allow {
		t.Fatalf("after Down onto a11: %+v %v, scroll %d", ev, ok, h.s.bd.colY[0])
	}
}

// TestScopeMenuBlocksClickThrough verifies that clicking outside the open
// scope menu closes it without clicking cards underneath.
func TestScopeMenuBlocksClickThrough(t *testing.T) {
	h := newBoardHarness(2)
	h.now = h.now.Add(2 * time.Second)
	h.frame()
	h.s.bd.open = true
	h.s.bd.menu.Open(h.now)
	h.frame()
	if !h.s.bd.open {
		t.Fatal("scope menu did not stay open")
	}
	// Click on the NeedsYou card area outside the scope menu (menu is x:[70,310], y:[44,142]).
	pt := f32.Pt(100, 220)
	h.r.Queue(
		pointer.Event{Kind: pointer.Press, Position: pt, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: pt, Source: pointer.Mouse},
	)
	evs := h.frame()
	evs = append(evs, h.frame()...)
	if h.s.bd.open {
		t.Fatal("clicking outside scope menu did not close it")
	}
	if h.s.bd.cur != "" {
		t.Fatalf("click passed through scope menu to card %q", h.s.bd.cur)
	}
	if len(evs) > 0 {
		t.Fatalf("click passed through scope menu and emitted %+v", evs)
	}
}

// TestScopeMenuEscKeepsBoardKeys: Esc closes the scope menu and gives the
// keyboard back to the board, so Down still moves the cursor.
func TestScopeMenuEscKeepsBoardKeys(t *testing.T) {
	h := newBoardHarness(2)
	h.s.bd.cur = "a00"
	h.frame()
	h.s.bd.open = true
	h.s.bd.menu.Open(h.now)
	h.frame()
	h.key(key.NameEscape)
	if h.s.bd.open {
		t.Fatal("Esc left the scope menu open")
	}
	h.key(key.NameDownArrow)
	if h.s.bd.cur != "a01" {
		t.Fatalf("Down after Esc: cursor on %q, want a01", h.s.bd.cur)
	}
}

// TestScopeMenuPressOutsideBoard: a press beside the board closes its
// scope menu and still reaches what is there, such as the sidebar.
func TestScopeMenuPressOutsideBoard(t *testing.T) {
	h := newBoardHarness(2)
	var side widget.Clickable
	clicks := 0
	frame := func() {
		h.ops.Reset()
		gtx := layout.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1000, 600)), Now: h.now}
		for side.Clicked(gtx) {
			clicks++
		}
		g := gtx
		g.Constraints = layout.Exact(image.Pt(200, 600))
		side.Layout(g, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: gtx.Constraints.Max} })
		o := op.Offset(image.Pt(200, 0)).Push(gtx.Ops)
		g.Constraints = layout.Exact(image.Pt(800, 600))
		c := clip.Rect{Max: g.Constraints.Max}.Push(gtx.Ops)
		h.s.Board(g, theme.Dark(), &h.st, BoardOptions{})
		c.Pop()
		o.Pop()
		h.r.Frame(&h.ops)
	}
	frame()
	h.s.bd.open = true
	h.s.bd.menu.Open(h.now)
	frame()
	pt := f32.Pt(100, 300)
	h.r.Queue(
		pointer.Event{Kind: pointer.Press, Position: pt, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: pt, Source: pointer.Mouse},
	)
	frame()
	frame()
	if h.s.bd.open || clicks != 1 {
		t.Fatalf("press beside the board: menu open %v, sidebar clicks %d; want closed, 1", h.s.bd.open, clicks)
	}
}

// TestScopeMenuStaysInBoard: a scope menu with more groups than fit stays
// inside the board and scrolls.
func TestScopeMenuStaysInBoard(t *testing.T) {
	h := newBoardHarness(1)
	for i := range 30 {
		h.st.Projects = append(h.st.Projects, model.Project{ID: fmt.Sprintf("g%02d", i), Name: fmt.Sprintf("Group %02d", i)})
	}
	h.s.bd.open = true
	h.s.bd.menu.Open(h.now)
	h.frame()
	h.frame()
	if r := h.s.bd.menu.Rect(); !h.s.bd.open || !r.In(image.Rect(0, 0, 800, 600)) {
		t.Fatalf("menu %v open %v, board 800x600", r, h.s.bd.open)
	}
}

// TestScopeMenuUnderButton: the scope menu opens under its button, which
// moves right as a bigger UI size widens the board's title, and the
// board's chips and buttons grow with the text.
func TestScopeMenuUnderButton(t *testing.T) {
	at := map[unit.Sp]image.Point{}
	pr := map[unit.Sp]int{}
	for _, size := range []unit.Sp{13, 20} {
		h := newBoardHarness(1)
		th := theme.Dark()
		th.TextSize = size
		h.s.bd.open = true
		h.s.bd.menu.Open(h.now)
		for range 2 {
			h.ops.Reset()
			gtx := layout.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(image.Pt(800, 600)), Now: h.now}
			h.s.Board(gtx, th, &h.st, BoardOptions{})
			h.r.Frame(&h.ops)
		}
		at[size] = h.s.bd.scopeAt
		if r := h.s.bd.menu.Rect(); r.Min.X != at[size].X {
			t.Errorf("size %v: menu at x %d, under its button at %d", size, r.Min.X, at[size].X)
		}
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(200, 100)}}
		pr[size] = PRChip(gtx, th, model.PR{Number: 12, State: model.PROpen}, th.Sidebar).Size.Y
	}
	if at[13].X < 60 || at[13].X > 80 || at[20].X <= at[13].X || at[20].Y <= at[13].Y {
		t.Errorf("scope menu at %v at 13sp and %v at 20sp", at[13], at[20])
	}
	if pr[20] <= pr[13] {
		t.Errorf("PR chip %dpx high at 20sp, %dpx at 13sp", pr[20], pr[13])
	}
}

// TestOnePRMapping: the Crew lane, the board's column and its card kind
// color a PR open, a merge and done as StateColor does, in every theme.
func TestOnePRMapping(t *testing.T) {
	for _, name := range config.Themes {
		c, _ := config.Builtin(name)
		th, err := theme.New(c, config.Font{})
		if err != nil {
			t.Fatal(name, err)
		}
		for _, tc := range []struct {
			what      string
			got, want color.NRGBA
		}{
			{"lane PR open", LaneColor(th, model.LanePROpen, model.WorkDone), StateColor(th, model.StatePROpen)},
			{"lane merged", LaneColor(th, model.LaneMerged, model.WorkDone), th.StateMerged},
			{"lane done", LaneColor(th, model.LaneDone, model.WorkDone), th.StateDone},
			{"column PR open", first(columnStyle(th, board.PROpen)), th.StatePROpen},
			{"column done", first(columnStyle(th, board.Done)), th.StateDone},
			{"card PR", kindColor(th, board.KindPR), th.StatePROpen},
			{"card done", kindColor(th, board.KindDone), th.StateDone},
		} {
			if tc.got != tc.want {
				t.Errorf("%s: %s = %v, want %v", name, tc.what, tc.got, tc.want)
			}
		}
	}
}

func first[A, B any](a A, _ B) A { return a }
