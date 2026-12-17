package sidebar

import (
	"fmt"
	"image"
	"image/color"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	lay "github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// manyTabs is a session of n agent tabs, every third one asking for an
// approval, as a phone's list of a busy session.
func manyTabs(n int) model.State {
	st := model.State{Sessions: []model.Session{{ID: "s", Name: "main"}}}
	for i := range n {
		id, pane := fmt.Sprint("w", i), fmt.Sprint("p", i)
		st.Workspaces = append(st.Workspaces, model.Workspace{ID: id, SessionID: "s", Name: id, Tabs: []model.Tab{{Layout: &lay.Node{Pane: pane}}}})
		st.Panes = append(st.Panes, model.Pane{ID: pane, WorkspaceID: id, Provider: model.ProviderClaude})
		state := model.StateWorking
		if i%3 == 0 {
			state = model.StatePendingApproval
		}
		st.Activities = append(st.Activities, model.Activity{PaneID: pane, WorkspaceID: id, Provider: model.ProviderClaude, State: state})
	}
	return st
}

// BenchmarkPhoneFrame lays out the phone's sidebar over 60 tabs, a frame
// with no change, as the app draws while a row's spinner turns.
func BenchmarkPhoneFrame(b *testing.B) {
	st := manyTabs(60)
	s := Sidebar{TreeOnly: true, Fill: true, Touch: true, ExpandAll: true, Answers: true, SeparateWorkers: true, Rev: 1}
	th := theme.Dark()
	var r input.Router
	var ops op.Ops
	now := time.Now()
	for b.Loop() {
		ops.Reset()
		now = now.Add(16 * time.Millisecond)
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 3.6, PxPerSp: 3.6}, Constraints: layout.Exact(image.Pt(1080, 2000)), Now: now}
		s.Layout(gtx, th, &st, "s", "")
		r.Frame(&ops)
	}
}

// TestViewCache keeps the session's view while Rev holds: a tab added
// without a new Rev stays out, a new Rev or another session shows it,
// and Rev zero shows it at once.
func TestViewCache(t *testing.T) {
	now := time.Now()
	for _, rev := range []uint64{0, 1} {
		st := manyTabs(2)
		s := Sidebar{TreeOnly: true, Rev: rev}
		draw := func() []string {
			return labels(func(gtx layout.Context) { s.Layout(gtx, theme.Dark(), &st, "s", "") }, 288, now)
		}
		draw()
		st.Workspaces = append(st.Workspaces, model.Workspace{ID: "late", SessionID: "s", Name: "late-tab"})
		st.Activities = append(st.Activities, model.Activity{WorkspaceID: "late", PaneID: "pl", State: model.StateWorking})
		if got := slices.Contains(draw(), "late-tab"); got != (rev == 0) {
			t.Fatalf("Rev %d: the new tab shows %v before Rev changed", rev, got)
		}
		s.Rev++
		if !slices.Contains(draw(), "late-tab") {
			t.Fatalf("Rev %d: the new tab is missing after Rev changed", rev)
		}
	}
}

// TestNearRows polls the rows near the view and the busy ones: a row two
// screens down takes no polling until the list scrolls to it or its menu
// opens, and a tap on a row on screen still opens its tab.
func TestNearRows(t *testing.T) {
	st := manyTabs(60)
	s := Sidebar{TreeOnly: true, Touch: true, Rev: 1}
	var r input.Router
	var ops op.Ops
	var evs []Event
	now := time.Now()
	frame := func() {
		ops.Reset()
		now = now.Add(16 * time.Millisecond)
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(288, 300)), Now: now}
		_, e := s.Layout(gtx, theme.Dark(), &st, "s", "")
		evs = append(evs, e...)
		r.Frame(&ops)
	}
	if s.nearRows() != nil {
		t.Fatal("before the first frame, not every row polls")
	}
	frame()
	near := s.nearRows()
	if !near["w0"] || near["w59"] {
		t.Fatalf("near rows %v; want w0 and not w59", near)
	}
	gtx := layout.Context{Ops: new(op.Ops), Source: r.Source()}
	if s.rowBusy(gtx, "w59", s.row("w59")) {
		t.Fatal("an idle row off screen is busy")
	}
	s.menuWS = "w59"
	if !s.rowBusy(gtx, "w59", s.row("w59")) {
		t.Fatal("a row with its menu open is not busy")
	}
	s.menuWS = ""
	at := f32.Pt(100, 30)
	r.Queue(
		pointer.Event{Kind: pointer.Press, Position: at, Buttons: pointer.ButtonPrimary, Source: pointer.Touch},
		pointer.Event{Kind: pointer.Release, Position: at, Source: pointer.Touch},
	)
	frame()
	frame()
	if !slices.ContainsFunc(evs, func(e Event) bool { sw, ok := e.(SelectWorkspace); return ok && sw.WorkspaceID == "w0" }) {
		t.Fatalf("a tap on the first row gave %v", evs)
	}
	s.list.Position.Offset = s.elems[len(s.elems)-1].bot
	if near := s.nearRows(); !near["w59"] {
		t.Fatalf("scrolled to the end, near rows %v lack w59", near)
	}
}

// TestNearRowsSliding takes a tap on a row mid-slide where it is drawn:
// the first row, moved to the end, still sits at the top while it slides
// down, though its destination is far below the view.
func TestNearRowsSliding(t *testing.T) {
	st := manyTabs(60)
	s := Sidebar{TreeOnly: true, Touch: true, Rev: 1}
	var r input.Router
	var ops op.Ops
	var evs []Event
	now := time.Now()
	frame := func() {
		ops.Reset()
		now = now.Add(16 * time.Millisecond)
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(288, 300)), Now: now}
		_, e := s.Layout(gtx, theme.Dark(), &st, "s", "")
		evs = append(evs, e...)
		r.Frame(&ops)
	}
	frame()
	st.Workspaces = append(st.Workspaces[1:], st.Workspaces[0])
	s.Rev++
	frame()
	at := f32.Pt(100, 20)
	r.Queue(
		pointer.Event{Kind: pointer.Press, Position: at, Buttons: pointer.ButtonPrimary, Source: pointer.Touch},
		pointer.Event{Kind: pointer.Release, Position: at, Source: pointer.Touch},
	)
	frame()
	frame()
	if !slices.ContainsFunc(evs, func(e Event) bool { sw, ok := e.(SelectWorkspace); return ok && sw.WorkspaceID == "w0" }) {
		t.Fatalf("a tap on the sliding first row gave %v", evs)
	}
}

// TestNearRowsDetached keeps the Detached tabs menu's Attach and Kill
// working: its tabs have no rows in the tree for nearRows to find.
func TestNearRowsDetached(t *testing.T) {
	st := manyTabs(2)
	st.Workspaces = append(st.Workspaces, model.Workspace{ID: "d", SessionID: "s", Name: "d", Detached: true})
	s := Sidebar{Rev: 1}
	var r input.Router
	var ops op.Ops
	var evs []Event
	now := time.Now()
	frame := func() {
		ops.Reset()
		now = now.Add(16 * time.Millisecond)
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(288, 600)), Now: now}
		_, e := s.Layout(gtx, theme.Dark(), &st, "s", "")
		evs = append(evs, e...)
		r.Frame(&ops)
	}
	frame()
	s.detachedOpen = true
	frame()
	if s.attachBtn["d"] == nil || s.killBtn["d"] == nil {
		t.Fatal("the Detached tabs menu drew no buttons for d")
	}
	s.killBtn["d"].Click()
	frame()
	if s.killArmed != "d" {
		t.Fatalf("Kill's first click armed %q, want d", s.killArmed)
	}
	s.attachBtn["d"].Click()
	frame()
	if !slices.ContainsFunc(evs, func(e Event) bool { a, ok := e.(AttachSession); return ok && a.WorkspaceID == "d" }) {
		t.Fatalf("Attach gave %v", evs)
	}
}

// TestSidebarReduceMotion verifies working rows do not request 30fps redraws
// when anim.ReduceMotion is enabled.
func TestSidebarReduceMotion(t *testing.T) {
	prev := anim.Reduced()
	anim.SetReduced(true)
	t.Cleanup(func() { anim.SetReduced(prev) })

	st := manyTabs(5)
	s := Sidebar{Rev: 1}
	var r input.Router
	var ops op.Ops
	now := time.Unix(1e9, 0)
	frame := func(ts time.Time) (time.Time, bool) {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(288, 600)), Now: ts}
		s.Layout(gtx, theme.Dark(), &st, "s", "")
		r.Frame(&ops)
		return r.WakeupTime()
	}
	frame(now)
	wake, ok := frame(now.Add(time.Second))
	if !ok {
		t.Fatal("expected 10s relative-time wakeup")
	}
	if d := wake.Sub(now.Add(time.Second)); d < time.Second {
		t.Fatalf("reduce_motion scheduled fast redraw in %v, want >= 1s", d)
	}
}

// BenchmarkIconEase draws an icon whose color eases a step each frame, so
// every frame misses the tinted image cache.
func BenchmarkIconEase(b *testing.B) {
	var ops op.Ops
	gtx := layout.Context{Ops: &ops}
	for i := 0; b.Loop(); i++ {
		ops.Reset()
		drawIcon(gtx, icSettings, 40, color.NRGBA{R: 200, G: uint8(i), B: uint8(i >> 8), A: 255}, 0)
	}
}
