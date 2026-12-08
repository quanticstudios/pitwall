package fleet

import (
	"image"
	"os"
	"slices"
	"testing"
	"time"

	"gioui.org/widget"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// fakeIdle is fakeTriage with the mock's four idle workers, one of them
// silent past graph.SilentAfter, and w02's failed checks named.
func fakeIdle(now time.Time) Frame {
	f := fakeTriage(now)
	m := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	opus := "claude-opus-5-5"
	idle := func(id, ticket, title, from string, kind graph.IdleKind, st model.LaneState, state, start int) *graph.Lane {
		return &graph.Lane{ID: id, Workspace: id, Owner: FakeOrchestrator, Task: id, Ticket: ticket, Title: title, TitleFrom: from,
			Branch: "eng-" + id[1:] + "-" + id, Agent: "frontend", Face: &model.AgentFace{Name: "frontend"}, State: st, Stage: graph.StageWorking,
			Driver: graph.Driver{Provider: model.ProviderClaude, Model: opus, Effort: "high"}, Lane: "normal",
			Start: now.Add(-m(start)), Elapsed: m(start), Timebox: m(60), StateFor: m(state), StateSince: now.Add(-m(state)),
			Idle: kind, Land: graph.LandRail}
	}
	rep := idle("w23", "ENG-3723", "Code picker", "branch", graph.IdleReported, model.LaneIdle, 1, 22)
	rep.ReportLine = "Picker drawn, keys next"
	sil := idle("w25", "ENG-3725", "Issue screen", "ticket", graph.IdleSilent, model.LaneIdle, 3, 34)
	sil.Silent = true
	unp := idle("w26", "ENG-3726", "Window frame", "agent", graph.IdleUnpushed, model.LaneDone, 4, 41)
	sh := idle("n2", "", "Fleet header chips", "agent", graph.IdleShell, model.LaneIdle, 2, 27)
	sh.Branch = "fleet-header-chips"
	gr := &f.Graph.Repos[0].Groups[0]
	gr.Lanes = append(gr.Lanes, rep, sil, unp, sh)
	ci, _ := findLane(f.Graph, "w02")
	ci.FailedChecks = []string{"test (ubuntu-latest)"}
	f.Rows["w26"] = Row{Ahead: 3}
	return f
}

func TestTriageSilentNeedsYou(t *testing.T) {
	f := fakeIdle(shotNow)
	got := ids(TriageGroups(f.Graph, 0))
	// The silent worker joins Needs you below the approval and sign-off.
	if want := []string{"Needs you", "w11", "w06", "w25"}; !slices.Equal(got[0], want) {
		t.Fatalf("needs you: %v, want %v", got[0], want)
	}
	if slices.Contains(got[1], "w25") {
		t.Fatalf("w25 also in flight: %v", got[1])
	}
	// Under SilentAfter it stays in flight.
	sil, _ := findLane(f.Graph, "w25")
	sil.Silent = false
	if got := ids(TriageGroups(f.Graph, 0)); slices.Contains(got[0], "w25") || !slices.Contains(got[1], "w25") {
		t.Fatalf("not yet silent: %v", got)
	}
	sil.Silent = true
	if !AnyNeedsYou(graph.Graph{Repos: []graph.Repo{{Groups: []graph.Group{{Lanes: []*graph.Lane{sil}}}}}}) {
		t.Fatal("a silent worker needs you")
	}
	// n reaches it after the approvals.
	if got := nextAsking(f.Graph, triageOrder(f.Graph, 0), "w06"); got != "w25" {
		t.Fatalf("n from w06: %q", got)
	}
}

func TestIdleStateLines(t *testing.T) {
	f := fakeIdle(shotNow)
	ended := shotNow.Add(-3 * time.Minute).Local().Format("15:04")
	for id, want := range map[string][2]string{
		"w23": {"reported 1m", `"Picker drawn, keys next"`},
		"w25": {"stopped 3m, no report", "last turn ended " + ended + " without DONE"},
		"w26": {"done 4m, not pushed", "3 commits ahead · 41 of 60 min"},
		"n2":  {"background shell 2m", "its turn ended with a shell still running"},
		"w02": {"test (ubuntu-latest) failed", "#688 · sent 2/2 · 71 of 60 min"},
	} {
		l, _ := findLane(f.Graph, id)
		a, b := StateLine(l, f.Rows[id], f.Graph, 0)
		if a != want[0] || b != want[1] {
			t.Errorf("%s: %q, %q; want %q, %q", id, a, b, want[0], want[1])
		}
	}
	// Several failed checks: the first, then how many more.
	ci, _ := findLane(f.Graph, "w02")
	ci.FailedChecks = []string{"test (ubuntu-latest)", "vet", "race"}
	if a, _ := StateLine(ci, f.Rows["w02"], f.Graph, 0); a != "test (ubuntu-latest) +2 failed" {
		t.Errorf("several checks: %q", a)
	}
	// Unknown commits ahead leave the timebox alone.
	unp, _ := findLane(f.Graph, "w26")
	if _, b := StateLine(unp, Row{}, f.Graph, 0); b != "41 of 60 min" {
		t.Errorf("no ahead count: %q", b)
	}
	if _, b := StateLine(unp, Row{Ahead: 1}, f.Graph, 0); b != "1 commit ahead · 41 of 60 min" {
		t.Errorf("one ahead: %q", b)
	}
	// A failed worker that also went silent reads as failed, as its track,
	// pill and inspector do.
	ci.Silent, ci.Idle = true, graph.IdleSilent
	if a, _ := StateLine(ci, f.Rows["w02"], f.Graph, 0); a != "test (ubuntu-latest) +2 failed" {
		t.Errorf("failed and silent: %q", a)
	}
	if got := statePillText(ci, 0); got != "Failed" {
		t.Errorf("failed and silent pill: %q", got)
	}
}

func TestInspectorTitleAndChecks(t *testing.T) {
	f := fakeIdle(shotNow)
	for id, want := range map[string]string{"w23": "from the branch", "w25": "from its ticket", "w26": "from the agent", "w11": ""} {
		l, _ := findLane(f.Graph, id)
		got := ""
		for _, kv := range inspFacts(l, "main") {
			if kv[0] == "Title" {
				got = kv[1]
			}
		}
		if got != want {
			t.Errorf("%s: Title %q, want %q", id, got, want)
		}
	}
	for id, want := range map[string]string{"w23": "Reported", "w25": "Stopped", "w26": "Done", "n2": "Background"} {
		l, _ := findLane(f.Graph, id)
		if got := statePillText(l, 0); got != want {
			t.Errorf("%s: pill %q, want %q", id, got, want)
		}
	}
	// Unpushed reads Done whatever the agent's state says.
	unp, _ := findLane(f.Graph, "w26")
	unp.State = model.LaneIdle
	if got := statePillText(unp, 0); got != "Done" {
		t.Errorf("unpushed idle pill: %q", got)
	}
	l, _ := findLane(f.Graph, "w02")
	l.FailedChecks = []string{"test (ubuntu-latest)", "vet"}
	if got := checksText(l); got != "Failed: test (ubuntu-latest), vet." {
		t.Errorf("checks: %q", got)
	}
}

// TestAskForStatus clicks Ask for status in the silent worker's row and
// in its inspector; both ask for ActAskStatus.
func TestAskForStatus(t *testing.T) {
	h, _ := newTriageHarness(t)
	f := fakeIdle(shotNow)
	h.v.Selected = "w25"
	h.frame(f)
	h.frame(f)
	row, insp := h.v.tri.asks["w25"], &h.v.tri.ask
	if row == nil {
		t.Fatal("no Ask for status in w25's row")
	}
	for name, c := range map[string]*widget.Clickable{"row": row, "inspector": insp} {
		c.Click()
		if res := h.frame(f); res.Act.Kind != ActAskStatus || res.Act.Lane != "w25" {
			t.Errorf("%s: %+v", name, res.Act)
		}
		if res := h.frame(f); res.Act.Kind != ActNone {
			t.Errorf("%s: a second frame asks again: %+v", name, res.Act)
		}
	}
}

// TestTriageIdleShots draws the mock's Triage states for this change into
// $PITWALL_RENDER_DIR.
func TestTriageIdleShots(t *testing.T) {
	if os.Getenv("PITWALL_RENDER_DIR") == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	size := image.Pt(1090, 800)
	f := fakeIdle(shotNow)
	for _, c := range []struct{ name, sel string }{
		{"silent", "w25"},
		{"reported", "w23"},
		{"unpushed", "w26"},
		{"shell", "n2"},
		{"ci-checks", "w02"},
	} {
		shot(t, "triage-idle-"+c.name, size, &View{Mode: ModeTriage, Selected: c.sel}, inspectFor(f, c.sel), nil)
	}
	shot(t, "triage-idle-wide", image.Pt(1440, 860), &View{Mode: ModeTriage, Selected: "w25"}, f, nil)
}

func TestUnpushedKeepsMeter(t *testing.T) {
	f := fakeIdle(shotNow)
	unp, _ := findLane(f.Graph, "w26")
	if l, r := MeterText(unp, shotNow); l != "41 of 60 min, normal lane" || r != "19 min left" {
		t.Fatalf("unpushed meter = %q, %q", l, r)
	}
	unp.Idle = ""
	if l, _ := MeterText(unp, shotNow); l != StateText(unp)+" after 41 min" {
		t.Fatalf("finished meter = %q", l)
	}
}
