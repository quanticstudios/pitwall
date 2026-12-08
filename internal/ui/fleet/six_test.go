package fleet

import (
	"image"
	"math"
	"testing"
	"time"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// sixWorkers is the mock's before and after: six workers at Working, two
// working, one that reported, one that stopped without a word, one done
// but not pushed and one waiting on a shell.
func sixWorkers(now time.Time) Frame {
	m := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	opus, neon := "claude-opus-5-5", "gemini-4-neon"
	claude, agy := model.ProviderClaude, model.ProviderAntigravity
	lane := func(id, ticket, title, branch string, prov model.Provider, mdl string, face *model.AgentFace, st model.LaneState, idle graph.IdleKind, inState, elapsed, box int) *graph.Lane {
		l := fakeLane{id, ticket, title, branch, prov, mdl, "", st, graph.StageWorking, 0, m(elapsed), m(elapsed), m(box), 0, 0}.lane(now)
		l.Agent, l.Face, l.Idle = face.Name, face, idle
		l.StateSince, l.StateFor = now.Add(-m(inState)), m(inState)
		return l
	}
	turn := lane("a1", "ENG-3722", "Turn navigation in chat", "eng-3722-turn-nav", claude, opus, tlEngineer, model.LaneWorking, "", 30, 30, 60)
	picker := lane("a2", "ENG-3723", "Code picker", "eng-3723-code-picker", claude, opus, tlFrontend, model.LaneIdle, graph.IdleReported, 1, 22, 60)
	picker.ReportLine = "Picker drawn, keys next"
	issue := lane("a3", "ENG-3725", "Issue screen", "eng-3725-issue-screen", agy, neon, tlDesigner, model.LaneIdle, graph.IdleSilent, 3, 12, 30)
	issue.Silent = true
	frame := lane("a4", "ENG-3726", "Window frame", "eng-3726-window-frame", agy, neon, tlFrontend, model.LaneDone, graph.IdleUnpushed, 4, 41, 60)
	chips := lane("a5", "", "Fleet header chips", "n2-fleet", agy, neon, tlFrontend, model.LaneIdle, graph.IdleShell, 2, 33, 60)
	side := lane("a6", "", "Sidebar host sections", "n3-sidebar", agy, neon, tlEngineer, model.LaneWorking, "", 19, 19, 60)
	g := graph.Graph{
		Orchestrators: []graph.Orchestrator{{ID: FakeOrchestrator, Name: "orchestrator", Provider: claude, Workers: 6}},
		Repos: []graph.Repo{{Root: "/src/pitwall", Base: "main", Groups: []graph.Group{
			{Name: graph.OwnGroup, Lanes: []*graph.Lane{turn, picker, issue, frame, chips, side}},
		}}},
	}
	return Frame{Graph: g, Now: now,
		Last: &Post{At: now.Add(-m(1)), From: "pitwall", To: "ENG-3722", Text: "Sent the brief"}}
}

// TestSixWorkersShots draws the mock's six workers, the before and after
// of its first section.
func TestSixWorkersShots(t *testing.T) {
	f := sixWorkers(shotNow)
	shot(t, "six-1010x560", image.Pt(1010, 560), &View{}, f, nil)
	shot(t, "six-selected-1440x560", image.Pt(1440, 560), &View{Selected: "a1"}, f, nil)
}

// TestTimeboxPlacement checks that Working to Pushed carries the timebox:
// a working marker sits Elapsed / Timebox of the way to the mark, says so,
// and past the mark reads over and stops a little beyond it.
func TestTimeboxPlacement(t *testing.T) {
	f := sixWorkers(shotNow)
	d := graph.Layout(f.Graph, graph.Options{Width: 1000})
	w, p := d.StageX(graph.StageWorking), d.StageX(graph.StagePushed)
	if span := d.StageX(graph.StageMerged) - d.StageX(graph.StageClaimed); math.Abs(float64((p-w)/span-0.41)) > 0.005 { // Working's 92 dp minimum takes a little on a narrow map
		t.Errorf("Working to Pushed takes %v of the map, want 0.41", (p-w)/span)
	}
	if mark := TimeboxMark(&d); math.Abs(float64(mark-(w+0.84*(p-w)))) > 0.001 {
		t.Errorf("timebox mark at %v, want 84%% of Working to Pushed", mark)
	}
	turn := laneBox(t, &d, laneOf(t, f, "a1"))
	x, ok := TrainX(&d, turn)
	if want := w + 0.5*(TimeboxMark(&d)-w); !ok || math.Abs(float64(x-want)) > 0.001 {
		t.Errorf("30 of 60 min at %v %v, want halfway to the mark at %v", x, ok, want)
	}
	if h := laneHead(&d, turn, x, ok, 0); h.label != "working 30m of 60m" {
		t.Errorf("label %q, want working 30m of 60m", h.label)
	}
	over := *turn.Lane
	over.Elapsed = 71 * time.Minute
	ob := turn
	ob.Lane = &over
	x, ok = TrainX(&d, ob)
	if want := w + timeboxOver*(TimeboxMark(&d)-w); !ok || math.Abs(float64(x-want)) > 0.001 || x >= p {
		t.Errorf("71 of 60 min at %v, want stopped past the mark at %v, before Pushed %v", x, want, p)
	}
	if h := laneHead(&d, ob, x, ok, 0); h.label != "over timebox, 71m of 60m" {
		t.Errorf("over label %q", h.label)
	}
	// The clock's advance moves the words, not just the build.
	if h := laneHead(&d, turn, x, ok, 2*time.Minute); h.label != "working 32m of 60m" {
		t.Errorf("label two minutes on %q", h.label)
	}
	// Idle and done markers sit on the same scale.
	frame := laneBox(t, &d, laneOf(t, f, "a4"))
	if got, want := solidX(&d, frame), w+41.0/60*(TimeboxMark(&d)-w); math.Abs(float64(got-want)) > 0.001 {
		t.Errorf("done at 41 of 60 min solid to %v, want %v", got, want)
	}
}

// TestIdleKinds checks that the four reasons an idle worker stopped each
// draw their own marker and words, and that a silent lane takes the
// needs-you color.
func TestIdleKinds(t *testing.T) {
	f := sixWorkers(shotNow)
	th := theme.Dark()
	for _, tc := range []struct {
		id   string
		kind markKind
		meta string
	}{
		{"a1", markWorking, "working 30m"},
		{"a2", markPaused, "reported 1m: Picker drawn, keys next"},
		{"a3", markSilent, "stopped 3m, no report"},
		{"a4", markDone, "done 4m, not pushed"},
		{"a5", markShell, "background shell 2m"},
	} {
		l := laneOf(t, f, tc.id)
		if got := markerKind(l); got != tc.kind {
			t.Errorf("%s marker %v, want %v", tc.id, got, tc.kind)
		}
		if got := meta(l); got != tc.meta {
			t.Errorf("%s meta %q, want %q", tc.id, got, tc.meta)
		}
	}
	silent := laneOf(t, f, "a3")
	if laneColor(th, silent) != th.StateNeedsYou {
		t.Errorf("silent lane in %v, want needs-you %v", laneColor(th, silent), th.StateNeedsYou)
	}
	quiet := *silent
	quiet.Silent, quiet.StateFor = false, 30*time.Second
	if laneColor(th, &quiet) == th.StateNeedsYou || meta(&quiet) != "stopped just now, no report" {
		t.Errorf("not yet silent: %v %q", laneColor(th, &quiet), meta(&quiet))
	}
	// An idle worker with no reason known keeps the pause and "idle".
	plain := *laneOf(t, f, "a2")
	plain.Idle, plain.ReportLine = "", ""
	if markerKind(&plain) != markPaused || meta(&plain) != "idle 1m" {
		t.Errorf("idle with no reason: %v %q", markerKind(&plain), meta(&plain))
	}
	// Only the working marker breathes.
	for _, l := range f.Graph.Lanes() {
		if live := markerKind(l) == markWorking && workingHead(l); live != (l.State == model.LaneWorking) {
			t.Errorf("%s breathes %v", l.ID, live)
		}
	}
}
