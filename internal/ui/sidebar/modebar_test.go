package sidebar

import (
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

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/board"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func semanticLabels(r *input.Router) []string {
	var out []string
	var walk func([]input.SemanticNode)
	walk = func(nodes []input.SemanticNode) {
		for _, n := range nodes {
			if n.Desc.Label != "" {
				out = append(out, n.Desc.Label)
			}
			walk(n.Children)
		}
	}
	walk(r.AppendSemantics(nil))
	return out
}

func TestModeBarClicks(t *testing.T) {
	var s Sidebar
	var r input.Router
	var ops op.Ops
	st := model.State{
		Workspaces: []model.Workspace{{ID: "w1", Name: "one"}},
	}
	th := theme.Dark()
	now := time.Unix(1e9, 0)
	frame := func() []Event {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now,
			Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(288, 600))}
		_, evs := s.Layout(gtx, th, &st, "", "w1")
		r.Frame(&ops)
		return evs
	}
	click := func(x, y float32) []Event {
		p := f32.Pt(x, y)
		r.Queue(
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p},
		)
		return frame()
	}

	frame()
	y := float32(headerH + modeBarH/2)
	inboxX := float32(288 * 3 / 4)
	treeX := float32(288 / 4)

	if evs := click(inboxX, y); !s.Inbox || !slices.Equal(evs, []Event{SetView{Inbox: true}}) {
		t.Fatalf("click Inbox: Inbox=%v evs=%#v, want Inbox=true SetView{Inbox:true}", s.Inbox, evs)
	}
	if evs := click(inboxX, y); len(evs) != 0 || !s.Inbox {
		t.Fatalf("click already-active Inbox: Inbox=%v evs=%#v, want no event", s.Inbox, evs)
	}
	if evs := click(treeX, y); s.Inbox || !slices.Equal(evs, []Event{SetView{Inbox: false}}) {
		t.Fatalf("click Tree: Inbox=%v evs=%#v, want Inbox=false SetView{Inbox:false}", s.Inbox, evs)
	}
	if evs := click(treeX, y); len(evs) != 0 || s.Inbox {
		t.Fatalf("click already-active Tree: Inbox=%v evs=%#v, want no event", s.Inbox, evs)
	}
}

func TestModeBarBlockedBadge(t *testing.T) {
	now := time.Unix(1e9, 0)
	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main"}, {ID: "s2", Name: "other"}},
		Workspaces: []model.Workspace{
			{ID: "w-work", SessionID: "s1", Name: "work"},
			{ID: "w-done", SessionID: "s1", Name: "done"},
			{ID: "w-detached", SessionID: "s1", Name: "det", Detached: true},
			{ID: "w-other", SessionID: "s2", Name: "other"},
		},
		Activities: []model.Activity{
			{WorkspaceID: "w-work", State: model.StateWorking, UpdatedAt: now},
			{WorkspaceID: "w-done", State: model.StateCompleted, UpdatedAt: now},
			{WorkspaceID: "w-detached", State: model.StateError, UpdatedAt: now},
			{WorkspaceID: "w-other", State: model.StatePendingApproval, UpdatedAt: now},
		},
	}

	var s Sidebar
	var r input.Router
	var ops op.Ops
	th := theme.Dark()
	render := func() []string {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now,
			Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(288, 36))}
		v := s.sessionView(gtx, th, &st, "s1", "w-work")
		s.modeBar(gtx, v)
		r.Frame(&ops)
		return semanticLabels(&r)
	}

	// No live blocked tabs in s1: only Tree and Inbox labels, no count chip.
	if got := render(); !slices.Contains(got, "Tree") || !slices.Contains(got, "Inbox") || slices.Contains(got, "0") {
		t.Fatalf("0 blocked: labels=%q, want Tree and Inbox with no badge", got)
	}
	if n := blockedCount(s.sessionView(layout.Context{Now: now}, th, &st, "s1", "w-work")); n != 0 {
		t.Fatalf("blockedCount = %d, want 0", n)
	}

	// Add blocked tabs and a blocked worker under w-work (must not double-count parent).
	st.Workspaces = append(st.Workspaces,
		model.Workspace{ID: "w-appr", SessionID: "s1", Name: "appr", Parent: "w-work"},
		model.Workspace{ID: "w-input", SessionID: "s1", Name: "input"},
		model.Workspace{ID: "w-plan", SessionID: "s1", Name: "plan"},
		model.Workspace{ID: "w-err", SessionID: "s1", Name: "err"},
	)
	st.Activities = append(st.Activities,
		model.Activity{WorkspaceID: "w-appr", State: model.StatePendingApproval, UpdatedAt: now},
		model.Activity{WorkspaceID: "w-input", State: model.StateAwaitingInput, UpdatedAt: now},
		model.Activity{WorkspaceID: "w-plan", State: model.StatePlanReady, UpdatedAt: now},
		model.Activity{WorkspaceID: "w-err", State: model.StateError, UpdatedAt: now},
	)

	for _, inbox := range []bool{false, true} {
		s.Inbox = inbox
		if n := blockedCount(s.sessionView(layout.Context{Now: now}, th, &st, "s1", "w-work")); n != 4 {
			t.Fatalf("inbox=%v: blockedCount = %d, want 4", inbox, n)
		}
		if got := render(); !slices.Contains(got, "Tree") || !slices.Contains(got, "Inbox") || !slices.Contains(got, "4") {
			t.Fatalf("inbox=%v with 4 blocked: labels=%q, want Tree, Inbox, and badge 4", inbox, got)
		}
	}

	// Snoozing a blocked tab and settling another drop both from the count.
	// A blocked worker under a snoozed parent counts only with its own row
	// (SeparateWorkers), as on the board; folded into the parent's row, the
	// default, it is put away with it and the Inbox shows no row for it.
	for i := range st.Workspaces {
		switch st.Workspaces[i].ID {
		case "w-input":
			st.Workspaces[i].SnoozedUntil = now.Add(time.Hour)
		case "w-plan":
			st.Workspaces[i].Settled = now
		case "w-work":
			st.Workspaces[i].SnoozedUntil = now.Add(time.Hour)
		}
	}
	for _, inbox := range []bool{false, true} {
		s.Inbox = inbox
		for _, separate := range []bool{false, true} {
			s.SeparateWorkers = separate
			want := 1
			if separate {
				want = 2
			}
			if n := blockedCount(s.sessionView(layout.Context{Now: now}, th, &st, "s1", "w-work")); n != want {
				t.Fatalf("inbox=%v separate=%v, one snoozed, one settled, one under a snoozed parent: blockedCount = %d, want %d", inbox, separate, n, want)
			}
		}
	}
	s.SeparateWorkers = false
	// The board, which shows every worker on its own card, counts as
	// SeparateWorkers does, less w-err: it puts errors under Failed.
	s1 := st
	s1.Workspaces = slices.DeleteFunc(slices.Clone(st.Workspaces), func(w model.Workspace) bool { return w.SessionID != "s1" })
	if n := board.NeedCount(&s1, nil, now); n != 1 {
		t.Fatalf("board.NeedCount = %d for the same tabs, want 1: the worker under the snoozed parent", n)
	}

	// Verify chip contrast across every built-in theme on both active and inactive segment fills.
	for _, name := range config.Themes {
		c, _ := config.Builtin(name)
		bt, err := theme.New(c, config.Font{})
		if err != nil {
			t.Fatal(name, err)
		}
		for _, bg := range []struct {
			label string
			col   color.NRGBA
		}{
			{"surface", bt.Surface},
			{"elevated", bt.SurfaceElevated},
		} {
			chipBg, chipFg := bt.Chip(bt.Yellow, bg.col)
			if got := theme.Contrast(chipFg, chipBg); got < theme.MinContrast {
				t.Errorf("%s/%s: mode badge contrast %.2f, want %.1f", name, bg.label, got, theme.MinContrast)
			}
		}
	}
}

func TestModeBarTreeOnly(t *testing.T) {
	s := Sidebar{TreeOnly: true}
	var r input.Router
	var ops op.Ops
	st := model.State{
		Workspaces: []model.Workspace{{ID: "w1", Name: "one"}},
	}
	th := theme.Dark()
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: time.Unix(1e9, 0),
		Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(288, 600))}
	v := s.sessionView(gtx, th, &st, "", "w1")
	if d := s.modeBar(gtx, v); d.Size != (image.Point{}) {
		t.Fatalf("TreeOnly modeBar size = %v, want 0x0", d.Size)
	}

	// Full Layout with TreeOnly must not render modeBar or handle Inbox clicks.
	ops.Reset()
	s.Layout(gtx, th, &st, "", "w1")
	r.Frame(&ops)
	if labels := semanticLabels(&r); slices.Contains(labels, "Inbox") || slices.Contains(labels, "Tree") {
		t.Fatalf("TreeOnly rendered mode bar labels: %q", labels)
	}
	p := f32.Pt(288*3/4, float32(headerH+modeBarH/2))
	r.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p},
	)
	ops.Reset()
	_, evs := s.Layout(gtx, th, &st, "", "w1")
	r.Frame(&ops)
	if s.Inbox || slices.Contains(evs, Event(SetView{Inbox: true})) {
		t.Fatalf("TreeOnly click switched to inbox: Inbox=%v evs=%#v", s.Inbox, evs)
	}
}
