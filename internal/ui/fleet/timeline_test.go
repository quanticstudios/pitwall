package fleet

import (
	"image"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/config"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Faces for the Timeline fixture, as the roster ships them.
var (
	tlEngineer     = &model.AgentFace{Name: "engineer", Title: "Engineer", Color: "#D9822B", Glyph: "wrench"}
	tlDesigner     = &model.AgentFace{Name: "designer", Title: "Designer", Color: "#CF8A28", Glyph: "pen"}
	tlFrontend     = &model.AgentFace{Name: "frontend", Title: "Frontend engineer", Color: "#2BB3B1", Glyph: "code"}
	tlReviewer     = &model.AgentFace{Name: "reviewer", Title: "Reviewer", Color: "#C273D3", Glyph: "eye"}
	tlQA           = &model.AgentFace{Name: "qa", Title: "QA", Color: "#46B07C", Glyph: "check"}
	tlInvestigator = &model.AgentFace{Name: "investigator", Title: "Investigator", Color: "#EA6A67", Glyph: "search"}
)

// tlStage is one stage of a fixture lane: begun when at is set.
type tlStage struct {
	face  *model.AgentFace
	model string
	prov  model.Provider
	at    graph.Stage
}

// staged gives l the stages, the current one at idx.
func staged(l *graph.Lane, idx int, now time.Time, ss ...tlStage) *graph.Lane {
	l.StageIndex = idx
	for i, s := range ss {
		st := graph.StageInfo{Agent: s.face.Name, Face: s.face}
		if i <= idx {
			st.Model, st.Provider, st.At = s.model, s.prov, s.at
			st.StartedAt = now.Add(-time.Duration(60-10*i) * time.Minute)
		}
		if i < idx {
			st.FinishedAt = now.Add(-time.Duration(55-10*i) * time.Minute)
		}
		l.Stages = append(l.Stages, st)
	}
	cur := ss[idx]
	l.Agent, l.Face = cur.face.Name, cur.face
	l.Driver.Model, l.Driver.Provider = cur.model, cur.prov
	if idx > 0 {
		l.Driver.PrevModel = ss[idx-1].model // as the daemon hands a stage off
	}
	return l
}

// fakeTimeline is the mock's Timeline: a three-stage chain under review,
// a four-stage chain at frontend with a task queued behind it, a design
// waiting for sign-off, a failed CI run, green checks waiting to merge, a
// question with a task queued until it merges, a chain whose three
// hand-offs crowd Claimed and Working, and two landed lanes.
func fakeTimeline(now time.Time) Frame {
	m := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	sol, opus, neon, sonnet := "gpt-6-2-sol", "claude-opus-5-5", "gemini-4-neon", "claude-sonnet-5-5"
	claude, codex, agy := model.ProviderClaude, model.ProviderCodex, model.ProviderAntigravity
	own := func(l *graph.Lane, pr int, ci model.CheckState) {
		l.Land, l.Ring = graph.LandOwn, &graph.Ring{Branch: l.Branch, Base: "main", PR: pr, State: model.PROpen, CI: ci}
	}

	chain := fakeLane{"t1", "ENG-3700", "Inspector scroll jumps on resize", "eng-3700-inspector-scroll", claude, opus, "high", model.LaneCI, graph.StageCI, 0, m(48), m(48), m(60), 64, 12}.lane(now)
	staged(chain, 1, now, tlStage{tlEngineer, neon, agy, graph.StageClaimed}, tlStage{tlReviewer, opus, claude, graph.StagePR}, tlStage{face: tlQA})
	own(chain, 686, model.CheckPending)

	failed := fakeLane{"t2", "ENG-3702", "Respawn keeps the lane timebox", "eng-3702-respawn-timebox", codex, sol, "high", model.LaneFailed, graph.StageCI, graph.AttentionFailed, m(71), m(71), m(60), 40, 8}.lane(now)
	failed.Agent, failed.Face = "engineer", tlEngineer
	own(failed, 688, model.CheckFail)

	front := fakeLane{"t3", "ENG-3704", "Keep the fleet view open per tab", "eng-3704-fleet-per-tab", agy, neon, "high", model.LaneWorking, graph.StageWorking, 0, m(22), m(22), m(60), 120, 30}.lane(now)
	staged(front, 1, now, tlStage{tlDesigner, opus, claude, graph.StageClaimed}, tlStage{tlFrontend, neon, agy, graph.StageWorking}, tlStage{face: tlReviewer}, tlStage{face: tlQA})

	queued := &graph.Lane{ID: FakeOrchestrator + "/q1", Owner: FakeOrchestrator, Task: "q1", Ticket: "ENG-3705", Title: "Tests for per-tab fleet state",
		Queued: true, Lane: "small", Driver: graph.Driver{Provider: codex, Model: sol, Effort: "high"},
		WaitsFor: []graph.Wait{{Task: "t3", Ticket: "ENG-3704", Until: model.WaitPR}}, Land: graph.LandRail}

	signoff := fakeLane{"t4", "ENG-3706", "Compact row for the fleet list", "eng-3706-fleet-row", claude, opus, "high", model.LaneNeedsYou, graph.StageWorking, graph.AttentionNeedsYou, m(41), m(41), m(60), 0, 0}.lane(now)
	staged(signoff, 0, now, tlStage{tlDesigner, opus, claude, graph.StageClaimed}, tlStage{face: tlFrontend}, tlStage{face: tlReviewer}, tlStage{face: tlQA})
	signoff.StateSince, signoff.StateFor = now.Add(-m(3)), m(3)

	pushed := fakeLane{"t5", "ENG-3709", "Phone usage tab: weekly bars", "eng-3709-usage-bars", claude, opus, "high", model.LaneWorking, graph.StagePushed, 0, m(18), m(18), m(30), 50, 4}.lane(now)
	pushed.Agent, pushed.Face = "frontend", tlFrontend
	pushed.StateSince, pushed.StateFor = now.Add(-m(4)), m(4)

	asks := fakeLane{"t6", "ENG-3711", "Sessions drop after the box wakes", "eng-3711-wake-sessions", codex, sol, "xhigh", model.LaneNeedsYou, graph.StageWorking, graph.AttentionNeedsYou, m(34), m(34), m(120), 12, 2}.lane(now)
	asks.Agent, asks.Face = "investigator", tlInvestigator
	asks.StateSince, asks.StateFor = now.Add(-m(6)), m(6)

	crowd := fakeLane{"t7", "ENG-3690", "Stage state survives a daemon restart", "eng-3690-stage-restart", claude, sonnet, "high", model.LaneWorking, graph.StageWorking, 0, m(30), m(30), m(60), 70, 9}.lane(now)
	staged(crowd, 2, now, tlStage{tlEngineer, sol, codex, graph.StageClaimed}, tlStage{tlReviewer, opus, claude, graph.StageWorking}, tlStage{tlQA, sonnet, claude, graph.StageWorking})

	fresh := fakeLane{"t8", "", "eng-3713-log-resume", "eng-3713-log-resume", codex, sol, "high", model.LaneWorking, graph.StageClaimed, 0, 20 * time.Second, 20 * time.Second, m(30), 0, 0}.lane(now)
	fresh.Ticket = "ENG-3713"
	fresh.StateSince, fresh.StateFor = now.Add(-20*time.Second), 20*time.Second

	green := fakeLane{"t9", "ENG-3699", "Guard deny list in the usage docs", "eng-3699-guard-docs", claude, "claude-fable-5-2", "medium", model.LanePROpen, graph.StageCI, 0, m(26), m(26), m(30), 31, 2}.lane(now)
	green.Agent, green.Face = "docs", &model.AgentFace{Name: "docs", Title: "Docs", Color: "#8A94A6", Glyph: "book"}
	own(green, 685, model.CheckPass)

	afterMerge := &graph.Lane{ID: FakeOrchestrator + "/q2", Owner: FakeOrchestrator, Task: "q2", Ticket: "ENG-3712", Title: "Log a line on daemon resume",
		Queued: true, Lane: "small", Driver: graph.Driver{Provider: claude, Model: sonnet, Effort: "medium"},
		WaitsFor: []graph.Wait{{Task: "t6", Ticket: "ENG-3711"}}, Land: graph.LandRail}

	landed := func(id, ticket, title, branch string, prov model.Provider, mdl string, face *model.AgentFace, pr int, ago int) *graph.Lane {
		l := fakeLane{id, ticket, title, branch, prov, mdl, "high", model.LaneMerged, graph.StageMerged, 0, m(ago + 30), m(30), m(30), 20, 3}.lane(now)
		l.Agent, l.Face = face.Name, face
		l.Land, l.Ring = graph.LandOwn, &graph.Ring{Branch: branch, Base: "main", PR: pr, State: model.PRMerged, CI: model.CheckPass}
		return l
	}
	ticker := landed("t10", "ENG-3697", "Ticker wraps long hand-offs", "eng-3697-ticker-wrap", claude, opus, tlFrontend, 690, 18)
	company := landed("t11", "ENG-3695", "Company row dims roles that are off", "eng-3695-company-dim", agy, neon, tlFrontend, 689, 60)

	g := graph.Graph{
		Orchestrators: []graph.Orchestrator{{ID: FakeOrchestrator, Name: "orchestrator", Provider: claude, Workers: 9, Queued: 2}},
		Repos: []graph.Repo{{Root: "/src/pitwall", Base: "main", Groups: []graph.Group{
			{Name: graph.OwnGroup, Lanes: []*graph.Lane{chain, failed, front, queued, signoff, pushed, green, asks, afterMerge, crowd, fresh, ticker, company}},
		}}},
	}
	return Frame{Graph: g, Now: now,
		Last: &Post{At: now.Add(-m(1)), From: "pitwall", To: "ENG-3702", Text: "Sent its failed checks, 2 of 2"}}
}

// runes measures 6.5 dp a rune, about Geist at 12.
func runes(s string) float32 { return 6.5 * float32(utf8.RuneCountInString(s)) }

// tlHandoffs lays the fixture out at width and returns lane id's box and
// hand-offs.
func tlHandoffs(t *testing.T, width float32, id string) (graph.Diagram, graph.LaneBox, []handoff) {
	t.Helper()
	f := fakeTimeline(shotNow)
	d := graph.Layout(f.Graph, graph.Options{Width: width})
	lb := laneBox(t, &d, laneOf(t, f, id))
	return d, lb, handoffs(&d, lb, runes)
}

func TestHandoffsThreeStageChain(t *testing.T) {
	d, _, hs := tlHandoffs(t, 1000, "t1")
	if len(hs) != 2 {
		t.Fatalf("%d hand-offs, want engineer and reviewer: %+v", len(hs), hs)
	}
	eng, rev := hs[0], hs[1]
	if eng.Text != "Engineer · Neon" || !eng.Done || eng.Compact || eng.More != "" || eng.X != d.StageX(graph.StageClaimed)-6 {
		t.Errorf("engineer %+v, want a done label at Claimed", eng)
	}
	if rev.Text != "Reviewer · Opus" || rev.Done || rev.Compact || rev.More != "+qa" {
		t.Errorf("reviewer %+v, want the current label with +qa", rev)
	}
	if rev.X < d.StageX(graph.StagePR) || rev.X > d.StageX(graph.StageCI) {
		t.Errorf("reviewer at %v, want where review began, past PR %v", rev.X, d.StageX(graph.StagePR))
	}
	// A next stage with no agent name still counts as one.
	d, lb, _ := tlHandoffs(t, 1000, "t1")
	lb.Lane.Stages[len(lb.Lane.Stages)-1].Agent = ""
	if hs := handoffs(&d, lb, runes); hs[1].More != "+1" {
		t.Errorf("unnamed next stage reads %q, want +1", hs[1].More)
	}
	// Further stages wait: a chain at its first stage of four reads +3.
	_, _, hs = tlHandoffs(t, 1000, "t4")
	if len(hs) != 1 || hs[0].Text != "Designer · Opus" || hs[0].More != "+3" || hs[0].Done {
		t.Errorf("sign-off hand-offs %+v, want Designer · Opus +3", hs)
	}
	// A lane without stages has one hand-off, its agent and driver.
	_, _, hs = tlHandoffs(t, 1000, "t2")
	if len(hs) != 1 || hs[0].Text != "Engineer · Sol" || hs[0].Done || hs[0].Compact {
		t.Errorf("unstaged hand-offs %+v, want Engineer · Sol", hs)
	}
	// A queued lane has none.
	if _, _, hs := tlHandoffs(t, 1000, FakeOrchestrator+"/q1"); len(hs) != 0 {
		t.Errorf("queued lane has hand-offs %+v", hs)
	}
}

func TestHandoffsCollide(t *testing.T) {
	_, _, hs := tlHandoffs(t, 1000, "t7")
	if len(hs) != 3 {
		t.Fatalf("%d hand-offs, want 3", len(hs))
	}
	for i, h := range hs {
		if i > 0 && h.X < hs[i-1].X+hoFace+hoGap {
			t.Errorf("face %d at %v overlaps face %d at %v", i, h.X, i-1, hs[i-1].X)
		}
	}
	// Reviewer and QA both began at Working: their labels drop to faces,
	// and hover names them.
	if !hs[1].Compact || !hs[2].Compact {
		t.Errorf("crowded reviewer and qa keep labels: %+v", hs)
	}
	if hs[2].Name() != "QA · Sonnet, now" || hs[1].Name() != "Reviewer · Opus, done" {
		t.Errorf("hover names %q, %q", hs[1].Name(), hs[2].Name())
	}
	if hs[0].Compact {
		t.Errorf("engineer at Claimed has room, lost its label: %+v", hs[0])
	}
	// The same chain on a wide map has room for every label.
	_, _, wide := tlHandoffs(t, 1000, "t3")
	for _, h := range wide {
		if h.Compact {
			t.Errorf("%s lost its label at 1000 dp", h.Text)
		}
	}
}

// TestNarrowPaneKeepsRail lays the fleet out in the 692 dp pane the
// inspector leaves at 944: the map fits, so nothing pans the rail away,
// and no hand-off label runs into a ring, a line or the rail.
func TestNarrowPaneKeepsRail(t *testing.T) {
	f := fakeTimeline(shotNow)
	for _, w := range []float32{692, graph.MinWidth} {
		d := graph.Layout(f.Graph, graph.Options{Width: w})
		if d.Width > w {
			t.Errorf("at %v the map is %v wide", w, d.Width)
		}
		if r := d.Rails[0]; r.X+runes(r.Base)/2 > w {
			t.Errorf("at %v the rail and %q end at %v", w, r.Base, r.X+runes(r.Base)/2)
		}
		for _, lb := range d.Lanes {
			for _, h := range handoffs(&d, lb, runes) {
				end := h.X + h.W
				if h.Compact && h.W > hoFace && h.More == "" {
					t.Errorf("at %v %s %q is a face alone %v wide", w, lb.Lane.ID, h.Text, h.W)
				}
				// A lone face has nowhere else to go; anything beside it must fit.
				if free := d.FreeRight(graph.Rect{Min: graph.Point{X: h.X, Y: lb.Y + hoDrop}, Max: graph.Point{X: d.Width, Y: lb.Y + hoDrop + hoFace}}); end > free && h.W > hoFace {
					t.Errorf("at %v %s %q ends at %v, past %v", w, lb.Lane.ID, h.Text, end, free)
				}
				if end > d.Rails[0].X-4 {
					t.Errorf("at %v %s %q reaches the rail", w, lb.Lane.ID, h.Text)
				}
			}
		}
	}
	h := newHarness(f)
	h.size = image.Pt(944, 800)
	h.v.Selected = "t1"
	h.frame(0)
	if x := h.v.origin.X + int(h.v.d.Rails[0].X); x <= 0 || x >= h.v.mapRect.Dx() {
		t.Errorf("rail at %d, outside the %d px map", x, h.v.mapRect.Dx())
	}
}

func TestLaneLabelText(t *testing.T) {
	f := fakeTimeline(shotNow)
	d := graph.Layout(f.Graph, graph.Options{Width: 1000})
	lb := laneBox(t, &d, laneOf(t, f, "t8"))
	if lb.Label.Ticket != "ENG-3713" || lb.Label.Title != "Log resume" {
		t.Errorf("label %q %q, want the branch once, as words", lb.Label.Ticket, lb.Label.Title)
	}
	if got := meta(laneOf(t, f, "t8")); got != "claimed · just started" {
		t.Errorf("meta %q, want no 0m", got)
	}
	// An old lane back at work under a minute ago is not just started.
	old := *laneOf(t, f, "t8")
	old.Elapsed, old.StateFor, old.StateSince = 40*time.Minute, 0, shotNow
	if got := meta(&old); got != "claimed · working" {
		t.Errorf("resumed meta %q, want claimed · working", got)
	}
	for _, l := range f.Graph.Lanes() {
		if strings.Contains(meta(l), " 0m") {
			t.Errorf("%s meta %q", l.ID, meta(l))
		}
	}
}

// TestTimelineShots draws the mock's Timeline states: the whole fleet,
// tall enough for the landed lanes, the 692 dp pane beside the inspector,
// and hover on a crowded face.
func TestTimelineShots(t *testing.T) {
	f := fakeTimeline(shotNow)
	shot(t, "timeline-1010x1100", image.Pt(1010, 1100), &View{}, f, nil)
	shot(t, "timeline-1440x800", image.Pt(1440, 800), &View{}, f, nil)
	shot(t, "timeline-inspector-692-944x800", image.Pt(944, 800), &View{Selected: "t1"}, f, nil)
	shot(t, "timeline-narrow-560x800", image.Pt(560, 800), &View{}, f, nil)
	lc, _ := config.Builtin("aide-light")
	light, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	shotIn(t, "timeline-light-1010x800", light, image.Pt(1010, 800), &View{}, f, nil)
	v := &View{}
	shot(t, "timeline-hover-crowded-1010x1100", image.Pt(1010, 1100), v, f, func(r *input.Router, i int) {
		lb, _, ok := v.lane(f.Graph, "t7")
		if !ok {
			return
		}
		hs := handoffs(&v.d, lb, runes)
		h := hs[len(hs)-1]
		p := f32.Pt(float32(v.origin.X)+h.X+hoFace/2+float32(i%2), float32(v.origin.Y)+lb.Y+hoDrop+hoFace/2)
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: time.Duration(i+1) * time.Millisecond})
	})
}

func TestHandoffText(t *testing.T) {
	staged := &graph.Lane{Agent: "reviewer", Face: tlReviewer, StageIndex: 1,
		Driver: graph.Driver{Model: "claude-opus-5-5", PrevModel: "gemini-4-neon"},
		Stages: []graph.StageInfo{{Agent: "engineer", Face: tlEngineer, Model: "gemini-4-neon"}, {Agent: "reviewer", Face: tlReviewer}}}
	for _, tc := range []struct {
		name string
		l    *graph.Lane
		i    int
		want string
	}{
		{"a stage hand-off is no respawn", staged, 1, "Reviewer · Opus"},
		{"a finished stage keeps its model", staged, 0, "Engineer · Neon"},
		{"a respawn without stages", &graph.Lane{Agent: "engineer", Face: tlEngineer, Driver: graph.Driver{Model: "claude-opus-5-5", PrevModel: "gpt-6-2-sol"}}, -1, "Engineer · Sol → Opus"},
		{"a respawn known by preset", &graph.Lane{Driver: graph.Driver{Preset: "opus", PrevPreset: "sol-xhigh"}}, -1, "sol-xhigh → opus"},
		{"no agent: the model alone", &graph.Lane{Driver: graph.Driver{Model: "gpt-6-2-sol"}}, -1, "Sol"},
		{"no model: the preset", &graph.Lane{Agent: "qa", Face: tlQA, Driver: graph.Driver{Preset: "sonnet"}}, -1, "QA · sonnet"},
		{"no face title: the agent's name", &graph.Lane{Agent: "émile", Face: &model.AgentFace{Title: "  "}, Driver: graph.Driver{Model: "claude-opus-5-5"}}, -1, "Émile · Opus"},
		{"an id with no name", &graph.Lane{Agent: "qa", Driver: graph.Driver{Model: "[1m]", Preset: "p"}}, -1, "Qa · p"},
		{"nothing", &graph.Lane{}, -1, ""},
	} {
		if got := handoffText(tc.l, tc.i); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	// The fixture's chain hands off as the daemon does, with PrevModel set.
	if _, _, hs := tlHandoffs(t, 1000, "t1"); strings.Contains(hs[len(hs)-1].Text, "→") {
		t.Errorf("staged lane's current hand-off %q joins models", hs[len(hs)-1].Text)
	}
}

// TestHandoffsClearTheTrain: a lane's train, ring or done disc sits on its
// line with an outer radius of 11 dp; a hand-off face and its halo start
// below that.
func TestHandoffsClearTheTrain(t *testing.T) {
	const train = 9.5 + 3.0/2 // trainRot's ring and half its stroke
	if top := float32(hoDrop) + hoFace/2 - (hoFace/2 + 1.5); top <= train {
		t.Errorf("hand-off halo top %v dp under the line, inside the train's %v", top, train)
	}
}

func TestCompactHandoffKeepsItsMore(t *testing.T) {
	d, lb, _ := tlHandoffs(t, 1000, "t1")
	lb.Lane.Stages = append(lb.Lane.Stages, graph.StageInfo{Agent: "docs"})
	// Squeeze the reviewer's label: its face stays, with "+2" beside it.
	narrow := func(s string) float32 {
		if strings.Contains(s, "·") {
			return 1000
		}
		return runes(s)
	}
	hs := handoffs(&d, lb, narrow)
	rev := hs[len(hs)-1]
	if !rev.Compact || rev.More != "+2" || rev.W != hoFace+2*hoGap+runes("+2") {
		t.Errorf("reviewer %+v, want a compact face with +2", rev)
	}
	if !hs[0].Compact || !hs[0].Done || hs[0].W != hoFace {
		t.Errorf("engineer %+v, want a lone done face", hs[0])
	}
}

func TestLandedHandoffsAreDone(t *testing.T) {
	for _, id := range []string{"t10", "t11"} {
		_, _, hs := tlHandoffs(t, 1000, id)
		if len(hs) == 0 {
			t.Fatalf("%s: no hand-offs", id)
		}
		for _, h := range hs {
			if !h.Done || h.More != "" {
				t.Errorf("%s: %+v, want done with no +more on a landed lane", id, h)
			}
		}
	}
}

func TestHandoffName(t *testing.T) {
	for _, tc := range []struct {
		h    handoff
		want string
	}{
		{handoff{Text: "Engineer · Neon", Done: true}, "Engineer · Neon, done"},
		{handoff{Text: "Reviewer · Opus"}, "Reviewer · Opus, now"},
		{handoff{}, "now"},
		{handoff{Done: true}, "done"},
	} {
		if got := tc.h.Name(); got != tc.want {
			t.Errorf("Name(%+v) = %q, want %q", tc.h, got, tc.want)
		}
	}
}

func TestHandoffAt(t *testing.T) {
	const y = 100
	hs := []handoff{{Text: "a", X: 10}, {Text: "b", X: 20}}
	for _, tc := range []struct {
		pt   graph.Point
		want string
	}{
		{graph.Point{X: 12, Y: y + 2}, "a"},
		{graph.Point{X: 22, Y: y + hoFace - 1}, "b"}, // over both faces: the later one, drawn on top
		{graph.Point{X: 9, Y: y + 2}, ""},
		{graph.Point{X: 12, Y: y + hoFace}, ""},
		{graph.Point{X: 20 + hoFace, Y: y + 2}, ""},
	} {
		h, ok := handoffAt(hs, y, tc.pt)
		if got := map[bool]string{true: h.Text}[ok]; got != tc.want {
			t.Errorf("handoffAt(%v) = %q, want %q", tc.pt, got, tc.want)
		}
	}
}
