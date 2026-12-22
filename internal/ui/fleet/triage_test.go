package fleet

import (
	"image"
	"os"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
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

// fakeTriage is the mock's fleet: two workers asking, five in flight, two
// queued and two landed. Tickets, PRs and times are made up.
func fakeTriage(now time.Time) Frame {
	m := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	opus, sol, neon, fable := "claude-opus-5-5", "gpt-6-2-sol", "gemini-4-neon", "claude-fable-5-2"
	lane := func(id, ticket, title, agent, mdl, effort string, prov model.Provider, st model.LaneState, stage graph.Stage, start, box int) *graph.Lane {
		return &graph.Lane{ID: id, Workspace: id, Owner: FakeOrchestrator, Task: id, Ticket: ticket, Title: title, Branch: "eng-" + ticket[4:] + "-" + id,
			Agent: agent, Face: &model.AgentFace{Name: agent}, State: st, Stage: stage,
			Driver: graph.Driver{Provider: prov, Model: mdl, Effort: effort},
			Lane:   map[int]string{30: "small", 60: "normal"}[box], Start: now.Add(-m(start)), Elapsed: m(start), Timebox: m(box),
			StateFor: m(min(start, 22)), Land: graph.LandRail}
	}
	ask := lane("w11", "ENG-3711", "Sessions drop after the box wakes", "investigator", sol, "high", model.ProviderCodex, model.LaneNeedsYou, graph.StageWorking, 30, 60)
	ask.Attention, ask.StateFor = graph.AttentionNeedsYou, m(6)
	sign := lane("w06", "ENG-3706", "Compact row for the fleet list", "designer", opus, "high", model.ProviderClaude, model.LaneNeedsYou, graph.StageWorking, 41, 60)
	sign.Attention, sign.StateFor = graph.AttentionNeedsYou, m(3)
	sign.Stages = []graph.StageInfo{{Agent: "designer", Model: opus}, {Agent: "frontend"}, {Agent: "reviewer"}, {Agent: "qa"}}
	sign.CurrentStage = "designer"
	ci := lane("w02", "ENG-3702", "Respawn keeps the lane timebox", "engineer", sol, "high", model.ProviderCodex, model.LaneFailed, graph.StageCI, 71, 60)
	ci.Attention, ci.Land = graph.AttentionFailed, graph.LandOwn
	ci.Ring = &graph.Ring{Branch: ci.Branch, Base: "main", PR: 688, State: model.PROpen, CI: model.CheckFail}
	chain := lane("w00", "ENG-3700", "Inspector scroll jumps on resize", "reviewer", opus, "high", model.ProviderClaude, model.LaneCI, graph.StageCI, 48, 60)
	chain.Stages = []graph.StageInfo{{Agent: "engineer", Model: neon, FinishedAt: now.Add(-m(20))}, {Agent: "reviewer", Model: opus}, {Agent: "qa"}}
	chain.StageIndex, chain.CurrentStage, chain.Land = 1, "reviewer", graph.LandOwn
	chain.Ring = &graph.Ring{Branch: chain.Branch, Base: "main", PR: 686, State: model.PROpen, CI: model.CheckPending}
	green := lane("w99", "ENG-3699", "Guard deny list in the usage docs", "docs", fable, "medium", model.ProviderClaude, model.LanePROpen, graph.StageCI, 9, 30)
	green.Land, green.Ring = graph.LandOwn, &graph.Ring{Branch: green.Branch, Base: "main", PR: 685, State: model.PROpen, CI: model.CheckPass}
	keep := lane("w04", "ENG-3704", "Keep the fleet view open per tab", "frontend", opus, "high", model.ProviderClaude, model.LaneWorking, graph.StageWorking, 22, 60)
	keep.Stages = []graph.StageInfo{{Agent: "designer", FinishedAt: now.Add(-m(30))}, {Agent: "frontend", Model: opus}, {Agent: "reviewer"}, {Agent: "qa"}}
	keep.StageIndex, keep.CurrentStage = 1, "frontend"
	box := lane("w09", "ENG-3709", "Phone usage tab: weekly bars", "frontend", opus, "high", model.ProviderClaude, model.LaneDone, graph.StagePushed, 18, 30)
	box.StateFor = m(4)
	q5 := &graph.Lane{ID: FakeOrchestrator + "/q5", Owner: FakeOrchestrator, Task: "q5", Ticket: "ENG-3705", Title: "Tests for per-tab fleet state",
		Queued: true, Lane: "small", Agent: "engineer", WaitsFor: []graph.Wait{{Task: "w04", Ticket: "ENG-3704", Until: model.WaitPR}}}
	q12 := &graph.Lane{ID: FakeOrchestrator + "/q12", Owner: FakeOrchestrator, Task: "q12", Ticket: "ENG-3712", Title: "Log a line on daemon resume",
		Queued: true, Lane: "small", Agent: "engineer", WaitsFor: []graph.Wait{{Task: "w11", Ticket: "ENG-3711"}}}
	m97 := lane("w97", "ENG-3697", "Ticker wraps long hand-offs", "frontend", opus, "high", model.ProviderClaude, model.LaneMerged, graph.StageMerged, 90, 60)
	m97.Land, m97.Ring = graph.LandOwn, &graph.Ring{Base: "main", PR: 690, State: model.PRMerged, CI: model.CheckPass}
	m95 := lane("w95", "ENG-3695", "Company row dims roles that are off", "frontend", opus, "high", model.ProviderClaude, model.LaneMerged, graph.StageMerged, 120, 60)
	m95.Land, m95.Ring = graph.LandOwn, &graph.Ring{Base: "main", PR: 689, State: model.PRMerged, CI: model.CheckPass}
	g := graph.Graph{
		Orchestrators: []graph.Orchestrator{{ID: FakeOrchestrator, Name: "orchestrator", Provider: model.ProviderClaude, Workers: 9, Queued: 2}},
		Repos: []graph.Repo{{Root: "/src/pitwall", Base: "main", Groups: []graph.Group{
			{Name: graph.OwnGroup, Lanes: []*graph.Lane{m97, keep, q5, chain, ci, ask, q12, green, box, sign, m95}},
		}}},
	}
	return Frame{
		Graph: g, Now: now,
		HostOf: func(id string) string {
			if id == "w09" {
				return "box"
			}
			return ""
		},
		Rows: map[string]Row{
			"w11": {Ask: "asks to run a command", Detail: "journalctl --user -u pitwall --since -1h"},
			"w06": {Ask: "design ready to sign off"},
			"w02": {CISent: 2},
		},
		Last: &Post{At: now, From: "pitwall", To: "ENG-3702", Text: "Sent the failed checks, 2 of 2"},
	}
}

// inspectFor is f with the inspector's data for lane id, as the app fills it.
func inspectFor(f Frame, id string) Frame {
	switch id {
	case "w11":
		f.Inspect = Inspect{Question: "Approve command: journalctl --user -u pitwall --since -1h",
			Options: []crew.Option{{Label: "Allow", Approval: true, Allow: true}, {Label: "Deny", Approval: true}}}
	case "w06":
		f.Inspect = Inspect{SignOff: &SignOff{Next: "frontend", Open: true, Spec: "design/ENG-3706.md",
			Summary: "Rows at 56 px with the stage track as a fixed column. Drawn for working, asking and CI failed.",
			Thumbs:  []Thumb{{Name: "working.png"}, {Name: "asking.png"}, {Name: "ci-failed.png"}}}}
	}
	return f
}

func ids(gs []TriageGroup) [][]string {
	var out [][]string
	for _, g := range gs {
		row := []string{BucketNames[g.Bucket]}
		for _, l := range g.Lanes {
			row = append(row, l.ID)
		}
		out = append(out, row)
	}
	return out
}

func TestTriageGroupsOrder(t *testing.T) {
	got := ids(TriageGroups(fakeTriage(shotNow).Graph, 0))
	want := [][]string{
		{"Needs you", "w11", "w06"},
		{"In flight", "w02", "w04", "w00", "w99", "w09"},
		{"Queued from the plan", "orch/q5", "orch/q12"},
		{"Landed today", "w97", "w95"},
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("groups\n got %v\nwant %v", got, want)
	}
	// Empty groups are left out.
	one := graph.Graph{Repos: []graph.Repo{{Groups: []graph.Group{{Lanes: []*graph.Lane{{ID: "a", Stage: graph.StageWorking}}}}}}}
	if got := ids(TriageGroups(one, 0)); len(got) != 1 || got[0][0] != "In flight" {
		t.Fatalf("one worker: %v", got)
	}
}

// TestLocalLaneCard: the card of a local-only lane promises no pull request,
// until someone opened one for its branch.
func TestLocalLaneCard(t *testing.T) {
	l := &graph.Lane{Stage: graph.StageWorking, State: model.LaneDone}
	if got := StateText(l); got != "Working" {
		t.Errorf("a done lane that still owes a pull request reads %q", got)
	}
	l.Local = true
	if got := StateText(l); got != "Done" {
		t.Errorf("a done local-only lane reads %q", got)
	}
	l.State = model.LaneWorking
	if got := StateText(l); got != "Working" {
		t.Errorf("a working local-only lane reads %q", got)
	}
	for _, tc := range []struct {
		ring *graph.Ring
		want string
	}{
		{nil, "Local only, stays on its branch"},
		{&graph.Ring{}, "Local only, stays on its branch"},
		{&graph.Ring{PR: 7}, "PR #7 into main"},
	} {
		l.Ring = tc.ring
		if got := Lands(l, "main"); got != tc.want {
			t.Errorf("Lands with ring %+v = %q, want %q", tc.ring, got, tc.want)
		}
	}
}

func TestStateLines(t *testing.T) {
	f := fakeTriage(shotNow)
	done, _ := findLane(f.Graph, "w09")
	local := *done
	local.Local = true
	if a, _ := StateLine(&local, f.Rows["w09"], f.Graph, 0); a != "done, local only" {
		t.Errorf("a finished local-only lane reads %q", a)
	}
	for id, want := range map[string][2]string{
		"w11":      {"asks to run a command", "waiting 6m"},
		"w06":      {"design ready to sign off", "waiting 3m"},
		"w02":      {"CI failed", "#688 · sent 2/2 · 71 of 60 min"},
		"w00":      {"CI running", "#686 · 48 of 60 min"},
		"w99":      {"green, ready to merge", "#685 · 9 of 30 min"},
		"w04":      {"working 22m", "22 of 60 min"},
		"w09":      {"done, no PR yet", "18 of 30 min"},
		"orch/q5":  {"queued", "ENG-3704 working 22m"},
		"w97":      {"merged #690", ""},
		"orch/q12": {"queued", "ENG-3711 needs you 6m"},
	} {
		l, _ := findLane(f.Graph, id)
		a, b := StateLine(l, f.Rows[id], f.Graph, 0)
		if a != want[0] || b != want[1] {
			t.Errorf("%s: %q, %q; want %q, %q", id, a, b, want[0], want[1])
		}
	}
	q5, _ := findLane(f.Graph, "orch/q5")
	if got := UntilText(q5); got != "until ENG-3704 opens its PR" {
		t.Errorf("until: %q", got)
	}
	chain, _ := findLane(f.Graph, "w00")
	if got := RoleText(chain); got != "reviewer · Opus high, stage 2 of 3" {
		t.Errorf("role: %q", got)
	}
}

func TestMatches(t *testing.T) {
	l := &graph.Lane{Ticket: "ENG-3706", Title: "Compact row", Agent: "designer"}
	for q, want := range map[string]bool{"": true, "eng-3706": true, "COMPACT": true, "design": true, "frontend": false} {
		if Matches(l, q) != want {
			t.Errorf("%q: %v", q, !want)
		}
	}
	g := filterGraph(fakeTriage(shotNow).Graph, "phone")
	if got := g.Lanes(); len(got) != 1 || got[0].ID != "w09" {
		t.Fatalf("filter phone: %v", got)
	}
}

// triageHarness runs the view in Triage through a router, for keys.
type triageHarness struct {
	t   *testing.T
	v   *View
	r   input.Router
	ops op.Ops
	th  *theme.Theme
	res Result
}

func (h *triageHarness) frame(f Frame) Result {
	h.ops.Reset()
	gtx := layout.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1280, 800)), Now: f.Now}
	h.res = h.v.Layout(gtx, h.th, f)
	h.r.Frame(&h.ops)
	return h.res
}

func (h *triageHarness) key(f Frame, name key.Name) Result {
	h.r.Queue(key.Event{Name: name, State: key.Press})
	return h.frame(f)
}

func newTriageHarness(t *testing.T) (*triageHarness, Frame) {
	h := &triageHarness{t: t, v: &View{Mode: ModeTriage}, th: theme.Dark()}
	f := fakeTriage(shotNow)
	h.frame(f)
	h.frame(f)
	return h, f
}

func TestTriageKeys(t *testing.T) {
	h, f := newTriageHarness(t)
	// j goes down the list in Triage order, queued tasks included.
	for _, want := range []string{"w11", "w06", "w02"} {
		if res := h.key(f, "J"); res.Picked != want || h.v.Selected != want {
			t.Fatalf("j: picked %q, selected %q; want %q", res.Picked, h.v.Selected, want)
		}
	}
	h.key(f, "K")
	if h.v.Selected != "w06" {
		t.Fatalf("k: %q", h.v.Selected)
	}
	// n jumps to the next worker asking, wrapping around.
	h.key(f, "N")
	if h.v.Selected != "w11" {
		t.Fatalf("n: %q", h.v.Selected)
	}
	// y allows the selected approval from the list.
	fi := inspectFor(f, "w11")
	h.frame(fi)
	fi.Now = fi.Now.Add(board.Arming)
	if res := h.key(fi, "Y"); res.Act.Kind != ActAnswer || res.Act.Option != 0 || res.Act.Lane != "w11" {
		t.Fatalf("y: %+v", res.Act)
	}
	if res := h.key(fi, "D"); res.Act.Kind != ActAnswer || res.Act.Option != 1 {
		t.Fatalf("d: %+v", res.Act)
	}
	if !h.res.AnswersVisible {
		t.Fatal("the row's ask should count as the question in view")
	}
	// b and s sign off only while the sign-off form is open.
	h.key(f, "N")
	fs := inspectFor(f, "w06")
	if res := h.key(fs, "B"); res.Act.Kind != ActBuild || res.Act.Lane != "w06" {
		t.Fatalf("b: %+v", res.Act)
	}
	if res := h.key(fs, "S"); res.Act.Kind != ActSendBack {
		t.Fatalf("s: %+v", res.Act)
	}
	fs.Inspect.SignOff.Open = false
	if res := h.key(fs, "B"); res.Act.Kind != ActNone {
		t.Fatalf("b on a closed form: %+v", res.Act)
	}
	// v switches to Timeline and back, keeping the selection.
	h.key(f, "V")
	if h.v.Mode != ModeTimeline || h.v.Selected != "w06" {
		t.Fatalf("v: mode %v, selected %q", h.v.Mode, h.v.Selected)
	}
	h.key(f, "V")
	if h.v.Mode != ModeTriage || h.v.Selected != "w06" {
		t.Fatalf("v back: mode %v, selected %q", h.v.Mode, h.v.Selected)
	}
	// Esc closes the inspector, then the view.
	if res := h.key(f, key.NameEscape); res.Close || h.v.Selected != "" {
		t.Fatalf("Esc should close the inspector: close %v, selected %q", res.Close, h.v.Selected)
	}
	if res := h.key(f, key.NameEscape); !res.Close {
		t.Fatal("Esc should close")
	}
}

func TestTriageFilterKey(t *testing.T) {
	h, f := newTriageHarness(t)
	h.key(f, "/")
	if !h.v.tri.filtering {
		t.Fatal("/ should open the filter")
	}
	h.r.Queue(key.EditEvent{Text: "phone"})
	h.frame(f)
	if h.v.Filter != "phone" {
		t.Fatalf("filter %q", h.v.Filter)
	}
	h.key(f, "J")
	if h.v.Selected != "" {
		t.Fatalf("j typed into the filter moved to %q", h.v.Selected)
	}
	// Esc clears the filter before it closes the view.
	if res := h.key(f, key.NameEscape); res.Close || h.v.Filter != "" || h.v.tri.filtering {
		t.Fatalf("Esc: close %v, filter %q", res.Close, h.v.Filter)
	}
}

// TestTriageFilterEscRedraws: Esc after Enter clears the filter from the
// list's keyboard and asks for the frame that draws every worker again.
func TestTriageFilterEscRedraws(t *testing.T) {
	h, f := newTriageHarness(t)
	h.key(f, "/")
	h.r.Queue(key.EditEvent{Text: "phone"})
	h.frame(f)
	h.key(f, key.NameReturn)
	if h.v.tri.filtering || h.v.Filter != "phone" {
		t.Fatalf("Enter: filtering %v, filter %q", h.v.tri.filtering, h.v.Filter)
	}
	h.r.WakeupTime()
	h.key(f, key.NameEscape)
	if h.v.Filter != "" {
		t.Fatalf("Esc kept filter %q", h.v.Filter)
	}
	if at, ok := h.r.WakeupTime(); !ok || !at.IsZero() {
		t.Fatalf("Esc asked for no frame now: %v at %v", ok, at)
	}
	h.v.Filter = "phone"
	h.v.ClearFilter()
	if h.v.Filter != "" || h.v.tri.filtering || h.v.tri.filter.Text() != "" {
		t.Fatal("ClearFilter left the filter")
	}
}

// TestTriageStaleSignOffClick: a click on Build it, Send back or Spec
// queued while a key moves the selection is the last lane's, so it does
// nothing to the new one.
func TestTriageStaleSignOffClick(t *testing.T) {
	h, f := newTriageHarness(t)
	h.v.Selected = "w06"
	fs := inspectFor(f, "w06")
	h.frame(fs)
	h.v.tri.spec.Click()
	if res := h.frame(fs); res.Act.Kind != ActSpec || res.Act.Lane != "w06" {
		t.Fatalf("spec: %+v", res.Act)
	}
	for _, c := range []*widget.Clickable{&h.v.tri.build, &h.v.tri.back, &h.v.tri.spec} {
		h.v.Selected = "w06"
		h.frame(fs)
		c.Click()
		if res := h.key(fs, "J"); res.Act.Kind != ActNone || h.v.Selected == "w06" {
			t.Fatalf("click with j: act %+v, selected %q", res.Act, h.v.Selected)
		}
	}
}

// TestTriageFilterClickAway: a click in the list takes the keyboard from
// an empty filter, so the status line shows messages again and Esc
// closes the view.
func TestTriageFilterClickAway(t *testing.T) {
	h, f := newTriageHarness(t)
	h.key(f, "/")
	at := f32.Pt(300, 400)
	h.r.Queue(pointer.Event{Kind: pointer.Press, Position: at, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: at, Source: pointer.Mouse})
	h.frame(f)
	h.frame(f)
	if h.v.tri.filtering {
		t.Fatal("the filter kept the keyboard after a click in the list")
	}
	if res := h.key(f, key.NameEscape); res.Close || h.v.Selected != "" {
		t.Fatalf("Esc after the click should close the inspector first: close %v, selected %q", res.Close, h.v.Selected)
	}
	if res := h.key(f, key.NameEscape); !res.Close {
		t.Fatal("Esc after that should close the view")
	}
}

// TestTriageFilterKeepsBlocker: a filter that hides a queued task's
// blocker still names it and selects it, clearing the filter.
func TestTriageFilterKeepsBlocker(t *testing.T) {
	h, f := newTriageHarness(t)
	q5 := FakeOrchestrator + "/q5"
	h.v.Filter, h.v.Selected = "3705", q5
	h.frame(f)
	l, _ := findLane(h.v.full, q5)
	if _, s := StateLine(l, Row{}, h.v.full, 0); s != "ENG-3704 working 22m" {
		t.Fatalf("queued row under a filter: %q", s)
	}
	h.v.tri.blocker.Click()
	h.frame(f)
	if h.v.Selected != "w04" || h.v.Filter != "" {
		t.Fatalf("Select blocker: selected %q, filter %q; want w04 and none", h.v.Selected, h.v.Filter)
	}
}

// TestTriageClockTick: Triage asks for a frame when a minute display
// next changes, as Timeline does.
func TestTriageClockTick(t *testing.T) {
	h, f := newTriageHarness(t)
	h.r.WakeupTime()
	h.frame(f)
	if at, ok := h.r.WakeupTime(); !ok || !at.After(f.Now) {
		t.Fatalf("no clock wakeup: %v at %v", ok, at)
	}
}

// TestTriageShots draws Triage in the mock's states into
// $PITWALL_RENDER_DIR.
func TestTriageShots(t *testing.T) {
	if os.Getenv("PITWALL_RENDER_DIR") == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	size := image.Pt(1090, 800) // a 1280 window less the sidebar
	f := fakeTriage(shotNow)
	for _, c := range []struct{ name, sel string }{
		{"approval", "w11"},
		{"signoff", "w06"},
		{"ci-failed", "w02"},
		{"queued", "orch/q5"},
		{"chain", "w00"},
		{"host", "w09"},
	} {
		shot(t, "triage-"+c.name, size, &View{Mode: ModeTriage, Selected: c.sel}, inspectFor(f, c.sel), nil)
	}
	shot(t, "triage-empty", size, &View{Mode: ModeTriage}, Frame{Now: shotNow}, nil)
	landed := f
	landed.Graph = filterGraph(f.Graph, "ENG-369")
	landed.Graph.Repos[0].Groups[0].Lanes = slices.DeleteFunc(landed.Graph.Repos[0].Groups[0].Lanes, func(l *graph.Lane) bool { return l.Stage != graph.StageMerged })
	shot(t, "triage-finished", size, &View{Mode: ModeTriage}, landed, nil)
	shot(t, "triage-filter", size, &View{Mode: ModeTriage, Filter: "frontend"}, f, nil)
	shot(t, "timeline-switch", size, &View{Mode: ModeTimeline, Selected: "w00"}, f, nil)
}

// TestSignOffZoom: a sign-off screenshot zooms on a click, a click on the
// zoom shows the next, and Esc closes the zoom before the inspector.
func TestSignOffZoom(t *testing.T) {
	h, f := newTriageHarness(t)
	h.v.Selected = "w06"
	fs := inspectFor(f, "w06")
	fs.Inspect.SignOff.Thumbs = append(fs.Inspect.SignOff.Thumbs, Thumb{Name: "landed.png"})
	h.frame(fs)
	h.v.tri.thumbs[2].Click()
	h.frame(fs)
	if h.v.tri.zoom != 3 {
		t.Fatalf("third screenshot clicked: zoom %d", h.v.tri.zoom)
	}
	h.frame(fs)
	h.v.tri.box.Click()
	h.frame(fs)
	if h.v.tri.zoom != 4 {
		t.Fatalf("click on the zoom: %d, want the fourth", h.v.tri.zoom)
	}
	if res := h.key(fs, key.NameEscape); res.Close || h.v.tri.zoom != 0 || h.v.Selected != "w06" {
		t.Fatalf("Esc: close %v, zoom %d, selected %q", res.Close, h.v.tri.zoom, h.v.Selected)
	}
}

// TestTriageColumnsNeverOverlap: from a wide list down to a narrow one
// beside the inspector, the state column ends left of nothing it would
// cover: it starts past the track, which starts past the text.
func TestTriageColumnsNeverOverlap(t *testing.T) {
	for W := float32(1400); W >= 540; W -= 4 {
		x0, sw := triCols(W)
		if x0 < textX || x0+trackW+16 > W-16-sw+0.01 || sw < 96 || sw > stateW {
			t.Fatalf("W %v: track at %v, state %v wide from %v", W, x0, sw, W-16-sw)
		}
	}
	if x0, sw := triCols(1280); x0 != 1280-16-stateW-16-trackW || sw != stateW {
		t.Fatalf("a wide list changed its columns: %v, %v", x0, sw)
	}
}

// TestTriageRowsGrowWithText: a bigger UI size makes the Triage rows taller,
// so their two lines keep fitting.
func TestTriageRowsGrowWithText(t *testing.T) {
	f := fakeTriage(shotNow)
	l, _ := findLane(f.Graph, "w02")
	h := map[unit.Sp]int{}
	for _, size := range []unit.Sp{13, 18} {
		th := theme.Dark()
		th.TextSize = size
		v := &View{Mode: ModeTriage}
		v.tri.rows, v.tri.asks = map[string]*widget.Clickable{}, map[string]*widget.Clickable{}
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(900, 400)}, Now: f.Now}
		h[size] = v.drawRow(gtx, th, f, l, 0).Size.Y
	}
	if h[13] != int(triRowH) || h[18] <= h[13] {
		t.Errorf("row %d high at 13sp, %d at 18sp", h[13], h[18])
	}
}

// TestTriagePaletteArming: in Triage, the palette's allow and deny
// (AnswersVisible) wait for board.Arming after a selected row's ask
// comes, as y and d do.
func TestTriagePaletteArming(t *testing.T) {
	h, f := newTriageHarness(t)
	h.v.Selected = "w11"
	fi := inspectFor(f, "w11")
	if res := h.frame(fi); res.AnswersVisible {
		t.Fatal("the palette could answer an ask that just came")
	}
	if res := h.key(fi, "Y"); res.Act.Kind != ActNone {
		t.Fatalf("y on an ask that just came: %+v", res.Act)
	}
	fi.Now = fi.Now.Add(board.Arming)
	if res := h.frame(fi); !res.AnswersVisible {
		t.Fatal("the palette still could not answer once the ask armed")
	}
}
