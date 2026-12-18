package fleet

import (
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/board"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func (h *harness) key(name key.Name) {
	h.r.Queue(key.Event{Name: name, State: key.Press})
}

// inspected is the fake fleet with w3, the worker with a question,
// selected and its inspector filled.
func inspected() *harness {
	f := Fake(shotNow)
	f.Inspect = Inspect{
		Question: "Wide tables: scroll the table or wrap its cells?",
		Options:  []crew.Option{{Label: "Scroll", SendText: "1"}, {Label: "Wrap", SendText: "2"}, {Label: "Off", Disabled: true}},
		Messages: []Post{{At: shotNow.Add(-2 * time.Minute), From: "pitwall", To: "ENG-3533", Text: "Past the 30 min timebox."}},
		Presets:  []string{"Opus high", "Sol xhigh"},
	}
	h := newHarness(f)
	h.v.Selected = "w3"
	return h
}

// TestFleetKeys: Enter shows the selected worker's tab, Space peeks at
// it, F closes the view, and none of them act while a peek covers it.
func TestFleetKeys(t *testing.T) {
	for _, c := range []struct {
		k     key.Name
		act   ActKind
		close bool
	}{
		{key.NameReturn, ActShow, false},
		{key.NameSpace, ActPeek, false},
		{"F", ActNone, true},
	} {
		h := inspected()
		h.frame(0) // takes the keyboard
		h.frame(0)
		h.key(c.k)
		h.frame(time.Millisecond)
		if h.res.Act.Kind != c.act || h.res.Close != c.close || c.act != ActNone && h.res.Act.Lane != "w3" {
			t.Errorf("%s: act %+v close %v; want %v close %v", c.k, h.res.Act, h.res.Close, c.act, c.close)
		}
		h.f.Covered = true
		h.frame(0)
		h.key(c.k)
		h.frame(time.Millisecond)
		if h.res.Act.Kind != ActNone || h.res.Close {
			t.Errorf("%s under a peek: act %+v close %v", c.k, h.res.Act, h.res.Close)
		}
	}
}

// TestFleetEscOrder: Esc closes the Messages menu, then the Respawn as
// confirm row, then the inspector, and only then the view.
func TestFleetEscOrder(t *testing.T) {
	h := inspected()
	h.frame(0)
	h.frame(0)
	h.v.ddOpen = true
	h.v.insp.pick = "Opus high"
	for i, want := range []struct{ dd, pick, sel, close bool }{{false, true, true, false}, {false, false, true, false}, {false, false, false, false}, {false, false, false, true}} {
		h.key(key.NameEscape)
		h.frame(time.Millisecond)
		if h.v.ddOpen != want.dd || (h.v.insp.pick != "") != want.pick || (h.v.Selected != "") != want.sel || h.res.Close != want.close {
			t.Fatalf("Esc %d: menu %v, confirm %q, selected %q, close %v", i+1, h.v.ddOpen, h.v.insp.pick, h.v.Selected, h.res.Close)
		}
	}
}

// TestInspectorClose: the inspector's × closes it and leaves the view open.
func TestInspectorClose(t *testing.T) {
	h := inspected()
	h.frame(0)
	h.v.insp.close.Click()
	h.frame(time.Millisecond)
	if h.v.Selected != "" || h.res.Close {
		t.Fatalf("×: selected %q, close %v", h.v.Selected, h.res.Close)
	}
}

// TestInspectorArming: an ask takes no clicks and no y for board.Arming
// after it shows, and a new ask on the same worker arms again.
func TestInspectorArming(t *testing.T) {
	h := inspected()
	h.f.Inspect.Options = []crew.Option{{Label: "Allow", Approval: true, Allow: true}, {Label: "Deny", Approval: true}}
	h.frame(0)
	h.frame(0)
	h.v.insp.opts[0].Click()
	h.frame(time.Millisecond)
	if h.res.Act.Kind != ActNone || h.res.AnswersVisible {
		t.Fatalf("a click right after the ask showed: %+v, answers visible %v", h.res.Act, h.res.AnswersVisible)
	}
	h.key("Y")
	h.frame(time.Millisecond)
	if h.res.Act.Kind != ActNone {
		t.Fatalf("y right after the ask showed: %+v", h.res.Act)
	}
	h.frame(board.Arming)
	h.key("Y")
	h.frame(time.Millisecond)
	if a := h.res.Act; a.Kind != ActAnswer || a.Option != 0 || a.Lane != "w3" {
		t.Fatalf("y once armed: %+v", a)
	}
	h.f.Inspect.Question = "Approve another command?"
	h.frame(time.Millisecond)
	h.v.insp.opts[1].Click()
	h.frame(time.Millisecond)
	if h.res.Act.Kind != ActNone {
		t.Fatalf("a click on a new ask: %+v", h.res.Act)
	}
	h.frame(board.Arming)
	h.v.insp.opts[1].Click()
	h.frame(time.Millisecond)
	if a := h.res.Act; a.Kind != ActAnswer || a.Option != 1 {
		t.Fatalf("Deny once armed: %+v", a)
	}
}

// TestInspectorRearmsSameText: a new ask on the same worker with the same
// words and buttons, as a second identical approval, arms again: its time
// is part of what the arming tracks.
func TestInspectorRearmsSameText(t *testing.T) {
	h := inspected()
	h.f.Inspect.Options = []crew.Option{{Label: "Allow", Approval: true, Allow: true}, {Label: "Deny", Approval: true}}
	h.f.Inspect.AskedAt = shotNow
	h.frame(0)
	h.frame(board.Arming)
	h.f.Inspect.AskedAt = shotNow.Add(time.Second)
	h.frame(time.Millisecond)
	h.key("Y")
	h.frame(time.Millisecond)
	if h.res.Act.Kind != ActNone {
		t.Fatalf("y on a second ask with the same words, right after it came: %+v", h.res.Act)
	}
	h.frame(board.Arming)
	h.key("Y")
	h.frame(time.Millisecond)
	if h.res.Act.Kind != ActAnswer {
		t.Fatalf("y once the second ask armed: %+v", h.res.Act)
	}
}

// TestInspectorStaleShow: Show tab and Peek clicked as a key moves the
// selection were the last worker's, so they never act on the new one.
func TestInspectorStaleShow(t *testing.T) {
	for _, mode := range []Mode{ModeTimeline, ModeTriage} {
		for _, c := range []func(h *harness) *widget.Clickable{
			func(h *harness) *widget.Clickable { return &h.v.insp.show },
			func(h *harness) *widget.Clickable { return &h.v.insp.peek },
		} {
			h := inspected()
			h.v.Mode = mode
			h.frame(0)
			h.frame(0)
			c(h).Click()
			h.key("J")
			h.frame(time.Millisecond)
			if h.v.Selected == "w3" || h.res.Act.Kind != ActNone && h.res.Act.Lane != "w3" {
				t.Fatalf("mode %v, click with j: act %+v, selected %q", mode, h.res.Act, h.v.Selected)
			}
		}
	}
}

// TestInspectorHostBeside: a remote worker's CI callout keeps its host.
func TestInspectorHostBeside(t *testing.T) {
	f := Fake(shotNow)
	var l *graph.Lane
	for _, x := range f.Graph.Lanes() {
		if x.Attention == graph.AttentionFailed && x.Ring != nil && x.Ring.CI == model.CheckFail {
			l = x
		}
	}
	if l == nil {
		t.Fatal("the fake fleet has no red CI lane")
	}
	v, th := &View{}, theme.Dark()
	height := func(w layout.Widget) int {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(268, 2000)}}
		return w(gtx).Size.Y
	}
	ci := v.triageCallout(th, f, l)
	if ci == nil || v.triageBlock(th, f, l) == nil {
		t.Fatal("no CI callout")
	}
	alone := height(v.triageBlock(th, f, l))
	f.HostOf = func(string) string { return "box" }
	if b := v.triageBlock(th, f, l); height(b) <= alone {
		t.Fatalf("the CI callout on box is %d high, as without its host line (%d)", height(b), alone)
	}
}

// TestInspectorAnswerAndRespawn: an answer button asks for that option,
// a disabled one for nothing; Respawn as asks before it acts.
func TestInspectorAnswerAndRespawn(t *testing.T) {
	h := inspected()
	h.f.Inspect.RespawnPane = "confirmed-pane"
	h.frame(0)
	h.frame(board.Arming)
	h.v.insp.opts[1].Click()
	h.frame(time.Millisecond)
	if a := h.res.Act; a.Kind != ActAnswer || a.Option != 1 || a.Lane != "w3" {
		t.Fatalf("Wrap clicked: %+v", a)
	}
	h.v.insp.opts[2].Click()
	h.frame(time.Millisecond)
	if h.res.Act.Kind != ActNone {
		t.Fatalf("a disabled option acted: %+v", h.res.Act)
	}

	h.v.insp.respawn.Click()
	h.frame(time.Millisecond)
	if !h.v.insp.open {
		t.Fatal("Respawn as opened no list")
	}
	h.frame(time.Second)
	h.v.insp.rows[0].Click()
	h.frame(time.Millisecond)
	if h.res.Act.Kind != ActNone || h.v.insp.pick != "Opus high" {
		t.Fatalf("picking a preset acted at once: %+v, pick %q", h.res.Act, h.v.insp.pick)
	}
	h.v.insp.no.Click()
	h.frame(time.Millisecond)
	if h.v.insp.pick != "" || h.res.Act.Kind != ActNone {
		t.Fatalf("Cancel: pick %q act %+v", h.v.insp.pick, h.res.Act)
	}
	h.v.insp.respawn.Click()
	h.frame(time.Millisecond)
	h.frame(time.Second)
	h.v.insp.rows[1].Click()
	h.frame(time.Millisecond)
	h.f.Inspect.RespawnPane = "replacement-pane"
	h.v.insp.yes.Click()
	h.frame(time.Millisecond)
	if a := h.res.Act; a.Kind != ActRespawn || a.Preset != "Sol xhigh" || a.Lane != "w3" || a.Pane != "confirmed-pane" {
		t.Fatalf("Respawn confirmed: %+v", a)
	}
}

func TestLandsUsesPRBase(t *testing.T) {
	r := &graph.Ring{PR: 23, Base: "release"}
	l := &graph.Lane{Ring: r, Land: graph.LandOwn}
	if got := Lands(l, "main"); got != "PR #23 into release" {
		t.Errorf("own PR: %q", got)
	}
	l.Land = graph.LandGroup
	if got := Lands(l, "main"); got != "In group PR #23 into release" {
		t.Errorf("group PR: %q", got)
	}
	l.Land, r.Under = graph.LandOwn, &graph.Ring{PR: 22}
	if got := Lands(l, "main"); got != "PR #23, stacked on #22" {
		t.Errorf("stacked PR: %q", got)
	}
}

// TestInspectorFacts: the inspector's words for the fake fleet's
// respawned worker: its meter, driver with the reason and the one it
// replaced, and where it lands.
func TestInspectorFacts(t *testing.T) {
	f := Fake(shotNow)
	var w5, w3 *graph.Lane
	for _, l := range f.Graph.Lanes() {
		switch l.ID {
		case "w5":
			w5 = l
		case "w3":
			w3 = l
		}
	}
	if l, r := MeterText(w3, shotNow); l != "38 of 30 min, small lane" || r != "past timebox" {
		t.Errorf("w3 meter %q %q", l, r)
	}
	h := newHarness(f)
	h.v.Selected = "w5"
	h.frame(0)
	if h.v.mapRect.Dx() != 1440-int(inspW) {
		t.Errorf("map %d wide beside the inspector, want %d", h.v.mapRect.Dx(), 1440-int(inspW))
	}
	secs, qRow := inspSections(h.th, f, w5, "main", &h.v.insp, true)
	if len(secs) < 6 || qRow != -1 {
		t.Fatalf("%d sections, qRow %d", len(secs), qRow)
	}
	namedSecs, _ := inspSections(h.th, f, &graph.Lane{ID: w5.ID, Ticket: w5.Ticket, Agent: "designer", Driver: w5.Driver}, "main", &h.v.insp, true)
	if len(namedSecs) != len(secs)+1 {
		t.Fatalf("named lane sections = %d, want %d (Cast added)", len(namedSecs), len(secs)+1)
	}
	kv := inspFacts(w5, "main")
	want := [][2]string{{"Driver", DriverText(w5)}, {"Why", "second red CI run"}, {"Before", "sol-xhigh"}, {"Branch", "eng-3534-cdp-endpoint"}, {"Lands", "PR #651 into main"}}
	if !slices.Equal(kv, want) {
		t.Errorf("facts %q\nwant %q", kv, want)
	}
	if !strings.Contains(DriverText(w5), "→") && !strings.Contains(DriverText(w5), "->") {
		t.Errorf("driver %q names no old -> new", DriverText(w5))
	}

	named := *w5
	named.Agent = "designer"
	named.Skills = []string{"pitwall", "ux-ui", "agent-desktop"}
	namedKV := inspFacts(&named, "main")
	wantNamed := [][2]string{
		{"Agent", "designer"},
		{"Driver", DriverText(&named)},
		{"Why", "second red CI run"},
		{"Skills", "pitwall, ux-ui, agent-desktop"},
		{"Before", "sol-xhigh"},
		{"Branch", "eng-3534-cdp-endpoint"},
		{"Lands", "PR #651 into main"},
	}
	if !slices.Equal(namedKV, wantNamed) {
		t.Errorf("named agent facts %q\nwant %q", namedKV, wantNamed)
	}

	staged := named
	staged.Agent = "frontend"
	staged.StageChain = "designer ✓ → frontend ● → reviewer → qa"
	staged.Spec = "design/ENG-3600.md"
	stagedKV := inspFacts(&staged, "main")
	wantStaged := [][2]string{
		{"Agent", "frontend"},
		{"Stage", "designer ✓ → frontend ● → reviewer → qa"},
		{"Driver", DriverText(&staged)},
		{"Why", "second red CI run"},
		{"Skills", "pitwall, ux-ui, agent-desktop"},
		{"Before", "sol-xhigh"},
		{"Branch", "eng-3534-cdp-endpoint"},
		{"Spec", "design/ENG-3600.md"},
		{"Lands", "PR #651 into main"},
	}
	if !slices.Equal(stagedKV, wantStaged) {
		t.Errorf("staged facts %q\nwant %q", stagedKV, wantStaged)
	}
}

// TestNoInspectorWithoutSelection: with no worker selected the map takes
// the whole width.
func TestNoInspectorWithoutSelection(t *testing.T) {
	h := newHarness(Fake(shotNow))
	h.frame(0)
	if h.v.mapRect.Dx() != 1440 {
		t.Errorf("map %d wide with nothing selected", h.v.mapRect.Dx())
	}
}
