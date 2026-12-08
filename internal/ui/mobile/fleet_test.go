package mobile

import (
	"context"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/agent"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	uifleet "github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

var fleetNow = time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)

// fakeSnaps is the desktop's fake fleet as machine m1's stream sends it:
// ids with the machine in front, as the phone client namespaces them.
func fakeSnaps(now time.Time) map[string][]graph.Snapshot {
	g := uifleet.Fake(now).Graph
	ns := func(id string) string { return phone.NS("m1", id) }
	for i := range g.Orchestrators {
		g.Orchestrators[i].ID = ns(g.Orchestrators[i].ID)
	}
	for _, l := range g.Lanes() {
		l.ID, l.Owner = ns(l.ID), ns(l.Owner)
		if l.Workspace != "" {
			l.Workspace = ns(l.Workspace)
		}
	}
	return map[string][]graph.Snapshot{"m1": {{Session: &graph.SessionRef{ID: ns("s1"), Name: "main"}, Graph: g}}}
}

// fleetApp is an app paired with one machine, m1, that serves fleets and
// runs the fake fleet; its orchestrator tab lists w3 asking for an approval.
func fleetApp(th *theme.Theme, now time.Time) *App {
	ms := []phone.Machine{{ID: "m1", Name: "desktop"}}
	a := &App{th: th, fleet: phone.NewFleet(ms), links: map[string]*link{"m1": {m: ms[0], online: true,
		hello: phone.Hello{Fleet: true, Press: true, Form: true, Peek: true, Close: true}}}}
	a.sb.TreeOnly, a.sb.Fill, a.sb.Touch, a.sb.ExpandAll, a.sb.Answers = true, true, true, true, true
	a.sb.AllHosts, a.sb.SeparateWorkers, a.sb.Rev = true, true, 1
	a.sb.Restartable = a.restartable
	a.fleet.Set("m1", []remote.Tab{
		{Item: remote.Item{Pane: "p-orch", Tab: "orchestrator", Agent: "claude", Session: "main"}, ID: uifleet.FakeOrchestrator, Send: true,
			Workers: []remote.Worker{{
				Worker:        model.Worker{ID: "w3", Name: "eng-3533-wide-tables", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-3 * time.Minute)},
				Pane:          "p-w3",
				Agent:         "claude",
				State:         model.LaneNeedsYou,
				At:            now.Add(-3 * time.Minute).UnixNano(),
				ActivityState: string(model.StatePendingApproval),
				Command:       "go test ./internal/ui/mobile",
				Answer:        true,
			}}},
		{Item: remote.Item{Pane: "p-w3", Tab: "eng-3533-wide-tables", Agent: "claude", Session: "main"}, ID: "w3", Parent: uifleet.FakeOrchestrator},
	})
	a.refresh()
	a.fleetSnaps = fakeSnaps(now)
	return a
}

func fleetFrame(a *App, w int, now time.Time) {
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: zoom, PxPerSp: zoom}, Constraints: layout.Exact(image.Pt(w, 780)), Now: now}
	a.fleetLayout(gtx)
}

func fleetLabels(a *App, w int) []string {
	var r input.Router
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: zoom, PxPerSp: zoom}, Constraints: layout.Exact(image.Pt(w, 780)), Now: fleetNow}
	a.fleetLayout(gtx)
	r.Frame(&ops)
	var labels []string
	for _, n := range r.AppendSemantics(nil) {
		labels = append(labels, n.Desc.Label)
	}
	return labels
}

func laneIDs(rows []fleetRow) []string {
	var out []string
	for _, r := range rows {
		switch r.kind {
		case fleetWork:
			out = append(out, r.lane.Ticket)
		default:
			out = append(out, "["+r.title+"]")
		}
	}
	return out
}

func TestFleetRowsGroupByStackAndPinNeedsYou(t *testing.T) {
	ms := []phone.Machine{{ID: "m1", Name: "desktop"}}
	rows := fleetRows(ms, fakeSnaps(fleetNow))
	want := []string{"[Needs you]", "ENG-3533",
		"[pitwall]",
		"[fleet/chat-tables]", "ENG-3531", "ENG-3532", "ENG-3538",
		"[fleet/browser-pane · eng-3534-cdp-endpoint]", "ENG-3534", "ENG-3530", "ENG-3539",
		"[On their own]", "ENG-3536", "ENG-3529"}
	if got := laneIDs(rows); !slices.Equal(got, want) {
		t.Fatalf("rows = %v\nwant %v", got, want)
	}
	if !rows[1].pinned || rows[1].title != "fleet/chat-tables" {
		t.Fatalf("pinned row = %+v, want w3 pinned with its stack's name", rows[1])
	}
	if rows[2].sub != "into main" || rows[3].sub != "#652 · CI running" || rows[7].sub != "#651 · CI failed" {
		t.Fatalf("heads = %q %q %q", rows[2].sub, rows[3].sub, rows[7].sub)
	}

	// Two machines: each repo head names its machine, and nothing waits:
	// no Needs you section.
	snaps := fakeSnaps(fleetNow)
	_, w3, _ := findLane(snaps, "m1/w3")
	w3.Attention = graph.AttentionNone
	snaps["m2"] = nil
	rows = fleetRows([]phone.Machine{{ID: "m1", Name: "desktop"}, {ID: "m2", Name: "box"}}, snaps)
	if rows[0].kind != fleetHead || rows[0].title != "pitwall · desktop" {
		t.Fatalf("first row = %+v, want the repo head with its machine", rows[0])
	}
	if got := laneIDs(rows)[2:5]; !slices.Equal(got, []string{"ENG-3531", "ENG-3532", "ENG-3533"}) {
		t.Fatalf("unpinned w3 not back in its stack: %v", laneIDs(rows))
	}
}

func TestFleetNamedStackShowsBranch(t *testing.T) {
	snaps := fakeSnaps(fleetNow)
	g := &snaps["m1"][0].Graph.Repos[0].Groups[0]
	g.Name = "chat-tables"
	rows := fleetRows([]phone.Machine{{ID: "m1", Name: "desktop"}}, snaps)
	if !slices.Contains(laneIDs(rows), "[chat-tables · fleet/chat-tables]") {
		t.Fatalf("named stack lost its branch: %v", laneIDs(rows))
	}
}

func TestFleetPinnedRowsAndSheetNameTheirMachine(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	m := phone.Machine{ID: "m2", Name: "laptop"}
	a.fleet.Machines = append(a.fleet.Machines, m)
	a.links[m.ID] = &link{m: m}
	a.fleetSnaps[m.ID] = fakeSnaps(fleetNow)["m1"]
	_, lane, _ := findLane(map[string][]graph.Snapshot{m.ID: a.fleetSnaps[m.ID]}, "m1/w3")
	lane.ID = "m2/w3"
	labels := fleetLabels(a, 390)
	for _, name := range []string{"desktop · fleet/chat-tables", "laptop · fleet/chat-tables"} {
		if !slices.Contains(labels, name) {
			t.Errorf("pinned row lacks %q: %q", name, labels)
		}
	}
	a.openFleet("m2/w3")
	if labels := fleetLabels(a, 390); !slices.Contains(labels, "laptop") {
		t.Fatalf("sheet lacks its machine: %q", labels)
	}
}

func TestFleetStepperPerStage(t *testing.T) {
	cases := []struct {
		stage graph.Stage
		att   graph.Attention
		queue bool
		cur   int
		mark  stepMark
		word  string
	}{
		{graph.StageClaimed, 0, false, 0, stepOn, "Claimed"},
		{graph.StageWorking, 0, false, 1, stepOn, "Working"},
		{graph.StagePushed, 0, false, 2, stepOn, "Pushed"},
		{graph.StagePR, 0, false, 3, stepOn, "PR"},
		{graph.StageCI, 0, false, 4, stepOn, "CI"},
		{graph.StageMerged, 0, false, 5, stepOn, "Merged"},
		{graph.StageWorking, graph.AttentionNeedsYou, false, 1, stepNeeds, "Needs you"},
		{graph.StageWorking, graph.AttentionFailed, false, 1, stepFailed, "Failed"},
		{graph.StageQueued, 0, true, -1, stepOn, "Queued"},
	}
	for _, c := range cases {
		l := &graph.Lane{Stage: c.stage, Attention: c.att, Queued: c.queue}
		cur, mark := fleetStep(l)
		if cur != c.cur || mark != c.mark || fleetState(l) != c.word {
			t.Errorf("stage %d att %d: step %d mark %d %q, want %d %d %q", c.stage, c.att, cur, mark, fleetState(l), c.cur, c.mark, c.word)
		}
	}
	red := &graph.Lane{Stage: graph.StageCI, Attention: graph.AttentionFailed, Ring: &graph.Ring{PR: 1, CI: model.CheckFail}}
	if cur, mark := fleetStep(red); cur != 4 || mark != stepFailed || fleetState(red) != "CI failed" {
		t.Errorf("red CI: %d %d %q", cur, mark, fleetState(red))
	}
	// Every mark draws without color alone: a different shape and word.
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	for _, m := range []stepMark{stepOn, stepNeeds, stepFailed} {
		if d := stepper(gtx, Theme(), 2, m, Theme().Surface); d.Size.X < 6*int(stepperGap)-int(stepperGap) {
			t.Errorf("stepper width %d too small for six steps", d.Size.X)
		}
	}
}

func TestFleetMeterAndQueuedRows(t *testing.T) {
	snaps := fakeSnaps(fleetNow)
	_, w3, _ := findLane(snaps, "m1/w3")
	if m, over := fleetMeter(w3, fleetNow); m != "38/30m" || !over {
		t.Fatalf("w3 meter = %q over=%v, want 38/30m over", m, over)
	}
	run := &graph.Lane{Start: fleetNow.Add(-29 * time.Minute), Timebox: 30 * time.Minute, State: model.LaneWorking, Elapsed: 29 * time.Minute}
	later := fleetNow.Add(2 * time.Minute)
	if m, over := fleetMeter(run, later); m != "31/30m" || !over {
		t.Errorf("running meter = %q %v, want 31/30m over", m, over)
	}
	if b := crewBadges(run, later); b.meter != "31/30m" || !b.over {
		t.Errorf("running Crew badge = %+v, want 31/30m over", b)
	}
	run.State = model.LaneDone
	if m, over := fleetMeter(run, later); m != "29/30m" || over {
		t.Errorf("finished meter = %q %v, want recorded 29/30m", m, over)
	}
	_, q1, _ := findLane(snaps, "m1/orch/q1")
	_, q2, _ := findLane(snaps, "m1/orch/q2")
	if q1 == nil || !q1.Queued || q2 == nil {
		t.Fatal("queued lanes not found")
	}
	if m, _ := fleetMeter(q1, fleetNow); m != "" {
		t.Fatalf("queued meter = %q, want none", m)
	}
	if got := fleetWaits(q1); got != "Waits for ENG-3533 to merge" {
		t.Fatalf("q1 waits = %q", got)
	}
	if got := fleetWaits(q2); got != "Waits for ENG-3530 to open its PR" {
		t.Fatalf("q2 waits = %q", got)
	}
	if got := fleetWaits(&graph.Lane{Queued: true, WaitsFor: []graph.Wait{{Task: "o/t9", Until: model.WaitCI}}}); got != "Waits for t9 to pass CI" {
		t.Fatalf("untitled wait = %q", got)
	}
}

func TestFleetSheetSectionsFromFixture(t *testing.T) {
	snaps := fakeSnaps(fleetNow)
	_, w3, _ := findLane(snaps, "m1/w3")
	_, q1, _ := findLane(snaps, "m1/orch/q1")
	_, w5, _ := findLane(snaps, "m1/w5")
	w5.Crew = []graph.Crew{{ID: "m1/w5c", Name: "ENG-3534a", State: model.LaneWorking}, {ID: "sub", Name: "Explore", Subagent: true}}
	for _, c := range []struct {
		l     *graph.Lane
		needs bool
		want  []string
	}{
		{w3, true, []string{secTitle, secStage, secQuestion, secMessages, secDriver, secBranch, secLands}},
		{q1, false, []string{secTitle, secStage, secWaits, secDriver, secBranch, secLands}},
		{w5, false, []string{secTitle, secStage, secWorker, secMessages, secCrew, secDriver, secBranch, secLands}},
	} {
		if got := fleetSections(c.l, c.needs, len(c.l.Crew) > 0); !slices.Equal(got, c.want) {
			t.Errorf("%s sections = %v, want %v", c.l.Ticket, got, c.want)
		}
	}
	if got := uifleet.Lands(q1, "main"); got != "Next PR, stacked on #652" {
		t.Errorf("q1 lands = %q", got)
	}
	if got := uifleet.DriverText(w5); got != "Sol xhigh → Opus high" {
		t.Errorf("w5 driver = %q", got)
	}
	named := *w5
	named.Agent = "frontend"
	if got := fleetSections(&named, false, false); !slices.Contains(got, secCast) {
		t.Errorf("named lane sections = %v, want %q", got, secCast)
	}

	// Drawn: the worker's Crew lane is found in its orchestrator's tab and
	// its drawer opens with the approval's two answers.
	a := fleetApp(Theme(), fleetNow)
	a.openFleet("m1/w3")
	fleetFrame(a, 390, fleetNow)
	if a.fleetUI.sel != "m1/w3" {
		t.Fatal("sheet closed on its first frame")
	}
	lu := a.fleetUI.sheet.cv.sheet.lane("w:w3")
	if !lu.open || len(lu.optBtn) < 2 {
		t.Fatalf("w3 drawer open=%v answers=%d, want open with Allow and Deny", lu.open, len(lu.optBtn))
	}
}

func TestFleetAnswerReachesClient(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	spy := &crewSpyAPI{}
	a.fleetUI.do = func(call func(context.Context, chatAPI) error, done func(error)) {
		done(call(context.Background(), spy))
	}
	a.openFleet("m1/w3")
	fleetFrame(a, 390, fleetNow)
	lu := a.fleetUI.sheet.cv.sheet.lane("w:w3")
	lu.optBtn[0].Click()
	fleetFrame(a, 390, fleetNow)
	at := fleetNow.Add(-3 * time.Minute).UnixNano()
	if len(spy.answers) != 1 || spy.answers[0].pane != "p-w3" || spy.answers[0].at != at || !spy.answers[0].allow {
		t.Fatalf("answers = %+v, want Answer(p-w3, at, allow)", spy.answers)
	}
	if len(spy.sends) != 0 {
		t.Fatalf("an approval sent text: %+v", spy.sends)
	}
	if lu.feedback != "Delivered" {
		t.Fatalf("feedback = %q", lu.feedback)
	}
	// Offline, the answers disable.
	a.links["m1"].online = false
	lu.optBtn[1].Click()
	fleetFrame(a, 390, fleetNow)
	if len(spy.answers) != 1 {
		t.Fatalf("an offline tap answered: %+v", spy.answers)
	}
}

func TestFleetSilentWorkerAskStatusReachesClient(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	a.links["m1"].hello.AskStatus = true
	_, w3, _ := findLane(a.fleetSnaps, "m1/w3")
	w3.State = model.LaneIdle
	w3.Idle = graph.IdleSilent
	w3.Silent = true
	w3.Attention = graph.AttentionNeedsYou
	tabs := a.fleet.TabsOf("m1")
	tabs[0].Workers[0].State = model.LaneIdle
	tabs[0].Workers[0].ActivityState = string(model.StateCompleted)
	tabs[0].Workers[0].Answer = false
	a.fleet.Set("m1", tabs)

	spy := &crewSpyAPI{}
	a.fleetUI.do = func(call func(context.Context, chatAPI) error, done func(error)) {
		done(call(context.Background(), spy))
	}
	a.openFleet("m1/w3")
	if !slices.Contains(fleetLabels(a, 390), "Ask for status") {
		t.Fatalf("silent worker sheet missing Ask for status button")
	}
	a.fleetUI.sheet.askBtn.Click()
	fleetFrame(a, 390, fleetNow)
	if len(spy.asked) != 1 || spy.asked[0].tab != "w3" || spy.asked[0].pane != "" {
		t.Fatalf("AskStatus = %+v, want [{w3 \"\"}]", spy.asked)
	}
	if a.fleetUI.sheet.askFeedback != "Asked for status" {
		t.Fatalf("askFeedback = %q", a.fleetUI.sheet.askFeedback)
	}
	// Older daemon without AskStatus capability ignores tap.
	a.links["m1"].hello.AskStatus = false
	a.fleetUI.sheet.askBtn.Click()
	fleetFrame(a, 390, fleetNow)
	if len(spy.asked) != 1 {
		t.Fatalf("older daemon accepted AskStatus: %+v", spy.asked)
	}
	// Offline machine ignores tap even when capability is advertised.
	a.links["m1"].hello.AskStatus = true
	a.links["m1"].online = false
	a.fleetUI.sheet.askBtn.Click()
	fleetFrame(a, 390, fleetNow)
	if len(spy.asked) != 1 {
		t.Fatalf("offline tap sent AskStatus: %+v", spy.asked)
	}
}

func TestFleetAnswerIgnoresReplacedRequest(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	spy := &crewSpyAPI{}
	a.fleetUI.do = func(call func(context.Context, chatAPI) error, done func(error)) {
		done(call(context.Background(), spy))
	}
	a.openFleet("m1/w3")
	fleetFrame(a, 390, fleetNow)
	a.fleetUI.sheet.cv.sheet.lane("w:w3").optBtn[0].Click()
	tabs := a.fleet.TabsOf("m1")
	w := &tabs[0].Workers[0]
	w.At++
	a.fleet.Set("m1", tabs)
	fleetFrame(a, 390, fleetNow)
	if len(spy.answers) != 0 {
		t.Fatalf("old tap answered replacement: %+v", spy.answers)
	}
	a.fleetUI.sheet.cv.sheet.lane("w:w3").optBtn[0].Click()
	fleetFrame(a, 390, fleetNow)
	if len(spy.answers) != 1 || spy.answers[0].at != w.At {
		t.Fatalf("tap on replacement sent %+v", spy.answers)
	}
}

type fleetQuestionSpy struct {
	crewSpyAPI
	pane, id string
	opt      int
}

func (s *fleetQuestionSpy) Question(_ context.Context, pane, id string, opt int, _ string) error {
	s.pane, s.id, s.opt = pane, id, opt
	return nil
}

func TestFleetQuestionWithThreeChoicesUsesDropdown(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	tabs := a.fleet.TabsOf("m1")
	tabs[0].Workers[0].Question = &agent.Question{ID: "q1", Prompt: "Which approach?",
		Options: []agent.QuestionOption{{Label: "First"}, {Label: "Second"}, {Label: "Third"}}}
	a.fleet.Set("m1", tabs)
	spy := &fleetQuestionSpy{}
	a.fleetUI.do = func(call func(context.Context, chatAPI) error, done func(error)) {
		done(call(context.Background(), spy))
	}
	a.openFleet("m1/w3")
	fleetFrame(a, 360, fleetNow)
	lu := a.fleetUI.sheet.cv.sheet.lane("w:w3")
	if len(lu.optBtn) != 0 {
		t.Fatalf("closed dropdown rendered %d choices", len(lu.optBtn))
	}
	lu.answerBtn.Click()
	fleetFrame(a, 360, fleetNow)
	if !lu.answersOpen || len(lu.optBtn) != 3 {
		t.Fatalf("dropdown open=%v, choices=%d", lu.answersOpen, len(lu.optBtn))
	}
	lu.optBtn[2].Click()
	fleetFrame(a, 360, fleetNow)
	if spy.pane != "p-w3" || spy.id != "q1" || spy.opt != 2 || lu.answersOpen {
		t.Fatalf("choice sent %q %q %d, dropdown open=%v", spy.pane, spy.id, spy.opt, lu.answersOpen)
	}
}

func TestFleetQuestionDoesNotRepeatNeedsYouOrWait(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	a.openFleet("m1/w3")
	needs, waits := 0, 0
	for _, label := range fleetLabels(a, 360) {
		if strings.Contains(strings.ToLower(label), "needs you") {
			needs++
		}
		if strings.Contains(strings.ToLower(label), "waiting ") {
			waits++
		}
	}
	// The list behind the sheet contributes its section header, row state, and
	// compact legend entry; the sheet adds its own stage line.
	if needs != 4 || waits != 1 {
		t.Fatalf("needs-you labels = %d, waiting labels = %d", needs, waits)
	}
}

func TestFleetMessagesDropdownPages(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	type call struct{ machine, window, ws, cursor string }
	var calls []call
	msg := func(id string, ago time.Duration) model.FleetMessage {
		return model.FleetMessage{ID: id, At: fleetNow.Add(-ago), From: model.FleetActor{Kind: model.FleetOrchestrator, Workspace: "m1/orch"},
			To: model.FleetActor{Kind: model.FleetPane, Workspace: "m1/w3"}, Kind: model.FleetSend, State: model.FleetDelivered, Excerpt: "msg " + id}
	}
	pages := map[string]remote.FleetPage{
		"":   {Messages: []model.FleetMessage{msg("a", 10*time.Minute), msg("b", 8*time.Minute)}, Next: "c1"},
		"c1": {Messages: []model.FleetMessage{msg("c", 5*time.Minute)}},
	}
	a.fleetUI.fetch = func(machine, window, ws, cursor string, done func(remote.FleetPage, error)) {
		calls = append(calls, call{machine, window, ws, cursor})
		done(pages[cursor], nil)
	}
	a.openFleet("m1/w3")
	fleetFrame(a, 390, fleetNow)
	s := &a.fleetUI.sheet
	if s.win != 0 || len(calls) != 0 {
		t.Fatalf("messages start Off: win %d, %d reads", s.win, len(calls))
	}
	s.winBtn.Click()
	fleetFrame(a, 390, fleetNow)
	if !s.winOpen {
		t.Fatal("dropdown did not open")
	}
	s.winRows[1].Click() // Live, last 15 min
	fleetFrame(a, 390, fleetNow)
	if s.winOpen || len(calls) != 1 || calls[0] != (call{"m1", "live", "m1/w3", ""}) {
		t.Fatalf("Live read = %+v open=%v", calls, s.winOpen)
	}
	if len(s.msgs) != 2 || s.next != "c1" {
		t.Fatalf("page 1 = %d messages, next %q", len(s.msgs), s.next)
	}
	s.more.Click()
	fleetFrame(a, 390, fleetNow)
	if len(calls) != 2 || calls[1].cursor != "c1" || len(s.msgs) != 3 || s.next != "" {
		t.Fatalf("page 2: calls %+v, %d messages, next %q", calls, len(s.msgs), s.next)
	}
	// A message off the stream about this worker joins; one about another
	// worker or machine does not.
	a.fleetMessage("m1", msg("d", time.Minute))
	other := msg("e", time.Minute)
	other.To.Workspace = "m1/w4"
	a.fleetMessage("m1", other)
	a.fleetMessage("m2", msg("f", time.Minute))
	if len(s.msgs) != 4 || s.msgs[3].ID != "d" {
		t.Fatalf("stream messages = %v", s.msgs)
	}
	// Live drops what is older than 15 minutes.
	if n := len(s.shownMessages(fleetNow.Add(6 * time.Minute))); n != 3 {
		t.Fatalf("live after 6 min shows %d, want 3", n)
	}
	// Today reads again from the start; Off clears.
	s.winBtn.Click()
	fleetFrame(a, 390, fleetNow)
	s.winRows[2].Click()
	fleetFrame(a, 390, fleetNow)
	if len(calls) != 3 || calls[2] != (call{"m1", "today", "m1/w3", ""}) {
		t.Fatalf("Today read = %+v", calls)
	}
	s.winBtn.Click()
	fleetFrame(a, 390, fleetNow)
	s.winRows[0].Click()
	fleetFrame(a, 390, fleetNow)
	if len(s.msgs) != 0 || len(calls) != 3 {
		t.Fatalf("Off kept %d messages or read again (%d reads)", len(s.msgs), len(calls))
	}
}

func TestFleetNarrowMessageShowsDeliveryAndLoadMore(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	a.openFleet("m1/w5")
	s := &a.fleetUI.sheet
	s.win, s.next = 2, "next"
	_, l, _ := findLane(a.fleetSnaps, "m1/w5")
	s.msgs = []model.FleetMessage{{At: fleetNow, Kind: model.FleetPrompt, State: model.FleetQueued,
		From: model.FleetActor{Kind: model.FleetOrchestrator}, To: model.FleetActor{Workspace: l.Workspace}}}
	labels := fleetLabels(a, 360)
	for _, label := range []string{"Queued", "Load more"} {
		if !slices.Contains(labels, label) {
			t.Errorf("360 dp sheet lacks %q: %q", label, labels)
		}
	}
}

func TestFleetHistoryIgnoresClosedAndReplacedSheets(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	var replies []func(remote.FleetPage, error)
	a.fleetUI.fetch = func(_, _, _, _ string, done func(remote.FleetPage, error)) {
		replies = append(replies, done)
	}
	a.openFleet("m1/w3")
	s := &a.fleetUI.sheet
	s.win = 1
	_, lane, _ := findLane(a.fleetSnaps, "m1/w3")
	a.loadMessages("m1", lane, false)
	a.fleetBack()
	replies[0](remote.FleetPage{Next: "closed"}, nil)
	if s.next != "" {
		t.Errorf("closed sheet accepted cursor %q", s.next)
	}

	a.openFleet("m1/w5")
	a.openFleet("m1/w3")
	s.win = 2
	a.loadMessages("m1", lane, false)
	replies[0](remote.FleetPage{Next: "live"}, nil)
	if s.next != "" || !s.loading {
		t.Errorf("old Live reply changed Today: next %q, loading %v", s.next, s.loading)
	}
	replies[1](remote.FleetPage{Next: "today"}, nil)
	if s.next != "today" || s.loading {
		t.Errorf("Today did not complete: next %q, loading %v", s.next, s.loading)
	}
}

func TestFleetHistoryKeepsStreamDelivery(t *testing.T) {
	for _, state := range []model.FleetMessageState{model.FleetDelivered, model.FleetDropped} {
		t.Run(string(state), func(t *testing.T) {
			a := fleetApp(Theme(), fleetNow)
			var reply func(remote.FleetPage, error)
			a.fleetUI.fetch = func(_, _, _, _ string, done func(remote.FleetPage, error)) { reply = done }
			a.openFleet("m1/w3")
			a.fleetUI.sheet.win = 1
			_, lane, _ := findLane(a.fleetSnaps, "m1/w3")
			a.loadMessages("m1", lane, false)
			m := model.FleetMessage{ID: "message", At: fleetNow, To: model.FleetActor{Workspace: lane.Workspace}, State: state}
			a.fleetMessage("m1", m)
			m.State = model.FleetQueued
			reply(remote.FleetPage{Messages: []model.FleetMessage{m}}, nil)
			if got := a.fleetUI.sheet.msgs; len(got) != 1 || got[0].State != state {
				t.Fatalf("history replaced stream delivery: %+v", got)
			}
		})
	}
}

func TestFleetHistoryRefreshesOnReopenAndReconnect(t *testing.T) {
	for _, win := range []int{1, 2} {
		t.Run(fleetWindows[win].api, func(t *testing.T) {
			a := fleetApp(Theme(), fleetNow)
			msg := func(id string, seq uint64) model.FleetMessage {
				return model.FleetMessage{ID: id, At: fleetNow, Seq: seq}
			}
			first := msg("first", 1)
			journal := []model.FleetMessage{first}
			a.fleetUI.fetch = func(_, window, _, cursor string, done func(remote.FleetPage, error)) {
				if window != fleetWindows[win].api {
					t.Fatalf("requested window %q", window)
				}
				if cursor == "" && len(journal) > 1 {
					done(remote.FleetPage{Messages: journal[:1], Next: "after-first"}, nil)
				} else if cursor == "after-first" {
					done(remote.FleetPage{Messages: journal[1:]}, nil)
				} else {
					done(remote.FleetPage{Messages: journal}, nil)
				}
			}
			a.openFleet("m1/w3")
			_, lane, _ := findLane(a.fleetSnaps, "m1/w3")
			a.fleetUI.sheet.win = win
			a.loadMessages("m1", lane, false)
			a.fleetBack()
			journal = append(journal, msg("while closed", 2))
			a.openFleet("m1/w3")
			if got := a.fleetUI.sheet.msgs; !slices.Equal(got, journal) {
				t.Errorf("reopen shows %v, want %v", got, journal)
			}
			journal = append(journal, msg("while disconnected", 3))
			a.event(a.fleet, a.links["m1"], phone.Event{Name: "hello", Hello: phone.Hello{Fleet: true}})
			if got := a.fleetUI.sheet.msgs; !slices.Equal(got, journal) {
				t.Errorf("reconnect shows %v, want %v", got, journal)
			}
		})
	}
}

func TestFleetBarVisibility(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	if _, n := a.fleetList(); n.workers != 7 {
		t.Fatalf("initial projection counts = %+v", n)
	}
	if !a.fleetBarShown() {
		t.Fatal("bar hidden with a fleet on a machine that serves fleets")
	}
	a.links["m1"].hello.Fleet = false
	if a.fleetBarShown() {
		t.Fatal("bar shown for an older daemon")
	}
	// An older daemon's hello drops what a newer one sent before.
	a.links["m1"].hello.Fleet = true
	a.event(a.fleet, a.links["m1"], phone.Event{Name: "hello"})
	if a.fleetBarShown() || a.fleetSnaps["m1"] != nil {
		t.Fatal("old server's hello kept the fleet")
	}
	if rows, n := a.fleetList(); len(rows) != 0 || n != (fleetCount{}) {
		t.Fatalf("old server's hello kept %d rows and counts %+v", len(rows), n)
	}
	a.event(a.fleet, a.links["m1"], phone.Event{Name: "hello", Hello: phone.Hello{Fleet: true}})
	a.event(a.fleet, a.links["m1"], phone.Event{Name: "fleet-plan", Fleet: []graph.Snapshot{{Graph: graph.Graph{}}}})
	if a.fleetBarShown() {
		t.Fatal("bar shown for a fleet with no lanes")
	}
	a.event(a.fleet, a.links["m1"], phone.Event{Name: "fleet-lanes", Fleet: fakeSnaps(fleetNow)["m1"]})
	if !a.fleetBarShown() {
		t.Fatal("fleet-lanes event did not show the bar")
	}
	if rows, n := a.fleetList(); len(rows) != 14 || n != (fleetCount{workers: 7, queued: 2, needs: 1, failed: 1}) {
		t.Fatalf("fleet-lanes gave %d rows and counts %+v", len(rows), n)
	}
}

func TestCrewSheetFleetBadgesAndEntry(t *testing.T) {
	snaps := fakeSnaps(fleetNow)
	_, w3, _ := findLane(snaps, "m1/w3")
	b := crewBadges(w3, fleetNow)
	if b.driver != "Sonnet 5.5" || b.meter != "38/30m" || !b.over {
		t.Fatalf("badges = %+v", b)
	}
	if crewBadges(nil, fleetNow) != (laneBadges{}) {
		t.Fatal("a worker outside a fleet got badges")
	}

	th := Theme()
	c := newChat("p-orch")
	c.sheet.open = true
	var opened []string
	env := chatEnv{Open: true, Online: true, Now: fleetNow,
		Tab: remote.Tab{Item: remote.Item{Pane: "p-orch", Tab: "orchestrator", Agent: "claude"}, ID: "orch",
			Workers: []remote.Worker{{Worker: model.Worker{ID: "w3", Name: "w3", Group: model.WorkMoving}, State: model.LaneWorking, StartedAt: fleetNow.Add(-time.Minute)}}},
		FleetLane: func(tab string) *graph.Lane { _, l, _ := findLane(snaps, phone.NS("m1", tab)); return l },
		OpenFleet: func(id string) { opened = append(opened, id) },
	}
	runCrewFrame(&c, th, env)
	c.sheet.fleetBtn.Click()
	runCrewFrame(&c, th, env)
	if len(opened) != 1 || c.sheet.open {
		t.Fatalf("Fleet button: opened %v, sheet open %v", opened, c.sheet.open)
	}
	// Without a fleet the header has no Fleet button to tap.
	env.OpenFleet = nil
	c.sheet.open = true
	runCrewFrame(&c, th, env)
	c.sheet.fleetBtn.Click()
	runCrewFrame(&c, th, env)
	if !c.sheet.open {
		t.Fatal("a hidden Fleet button closed the sheet")
	}
}

func TestFleetBackFromCrewPreservesDraftAndScroll(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.links["m1"].conn = new(phone.Conn)
	a.openChat("m1/p-orch")
	a.chat.cmp.ed.SetText("Draft from Crew")
	a.chat.sheet.open = true
	a.chat.sheet.fleetBtn.Click()
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: zoom, PxPerSp: zoom}, Constraints: layout.Exact(image.Pt(390, 780)), Now: fleetNow}
	a.chatLayout(gtx)
	pos := layout.Position{First: 3, Offset: 11, BeforeEnd: true}
	a.chat.list.Position = pos
	a.drain()
	if !a.fleetUI.open {
		t.Fatal("Crew did not open Fleet")
	}
	origin := a.fleetUI.ret
	older := flow.Entry{Seq: 1, Kind: flow.EntryUser, Text: "An older message"}
	last := flow.Entry{Seq: 2, Kind: flow.EntryAssistant, Text: "An answer"}
	origin.data.Add([]flow.Entry{older, last})
	a.pickFleetLane("m1/w3")
	a.openChat("m1/p-w3")
	a.closeChat()
	a.fleetBack()
	a.fleetBack()
	if a.chat == nil {
		t.Fatal("Back did not return to chat")
	}
	if a.chat.pane != "p-orch" || a.chat.cmp.ed.Text() != "Draft from Crew" || a.chat.list.Position != pos {
		t.Fatalf("Back returned pane %q, draft %q, position %+v", a.chat.pane, a.chat.cmp.ed.Text(), a.chat.list.Position)
	}
	a.event(a.fleet, a.links["m1"], phone.Event{Name: "reset", Pane: "p-orch", Entries: phone.Entries{Entries: []flow.Entry{last}}})
	if a.chat.list.Position != pos || a.chat.data.First() != older.Seq {
		t.Fatalf("stream replay lost scroll position or older messages: %+v, first %d", a.chat.list.Position, a.chat.data.First())
	}
}

func TestFleetCrewUsesWatchedWorkerFeed(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	a.openFleet("m1/w3")
	l := a.links["m1"]
	if l.watching != "p-w3" {
		t.Fatalf("watching %q, want selected worker pane", l.watching)
	}
	f := remote.FeedFromFlowAt(flow.Feed{Subagents: []flow.Subagent{{ID: "review", Name: "Review", Start: fleetNow.Add(-time.Minute)}}}, fleetNow)
	a.event(a.fleet, l, phone.Event{Name: "feed", Pane: "p-orch", Feed: f})
	if slices.Contains(fleetLabels(a, 390), "Its crew · 1") {
		t.Fatal("the orchestrator's feed appeared in the worker's crew")
	}
	a.event(a.fleet, l, phone.Event{Name: "feed", Pane: "p-w3", Feed: f})
	if labels := fleetLabels(a, 390); !slices.Contains(labels, "Its crew · 1") || !slices.Contains(labels, "Review") {
		t.Fatalf("worker's subagent missing from labels: %q", labels)
	}
	a.fleetBack()
	if l.watching != "" {
		t.Fatalf("closing the sheet kept watching %q", l.watching)
	}
}

func TestOlderMachineCrewHidesFleetEntry(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	old := phone.Machine{ID: "old", Name: "old machine"}
	a.fleet.Machines = append(a.fleet.Machines, old)
	a.fleet.Set(old.ID, a.fleet.TabsOf("m1"))
	a.links[old.ID] = &link{m: old, conn: new(phone.Conn)}
	a.openChat("old/p-orch")
	a.chat.sheet.open = true
	a.chat.sheet.fleetBtn.Click()
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: zoom, PxPerSp: zoom}, Constraints: layout.Exact(image.Pt(390, 780)), Now: fleetNow}
	a.chatLayout(gtx)
	a.drain()
	if !a.fleetBarShown() || a.chat == nil || !a.chat.sheet.open || a.fleetUI.open {
		t.Fatal("the newer machine's fleet enabled Fleet in the older machine's Crew")
	}
}

func TestFleetTouchTargets(t *testing.T) {
	a := fleetApp(Theme(), fleetNow)
	th := a.th
	measure := func(w layout.Widget) image.Point {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(336, 800)}, Now: fleetNow}
		return w(gtx).Size
	}
	for _, r := range fleetRows(a.fleet.Machines, a.fleetSnaps) {
		if r.kind != fleetWork {
			continue
		}
		if sz := measure(func(gtx C) D { return a.fleetLaneRow(gtx, r, fleetNow) }); sz.Y-6 < 56 {
			t.Errorf("%s row is %ddp tall, want >= 56", r.lane.Ticket, sz.Y-6)
		}
	}
	a.openFleet("m1/w3")
	if sz := measure(a.messagesHead); sz.Y < 44 {
		t.Errorf("messages dropdown %ddp, want >= 44", sz.Y)
	}
	if sz := measure(a.crewRow(graph.Crew{ID: "m1/c", Name: "child", State: model.LaneWorking})); sz.Y < 44 {
		t.Errorf("crew row %ddp, want >= 44", sz.Y)
	}
	if sz := measure(func(gtx C) D {
		return menuRow(gtx, th, &a.fleetUI.sheet.winRows[0], false, func(gtx C) D {
			gtx.Constraints.Min.Y = gtx.Dp(crewHit - 10)
			return D{Size: gtx.Constraints.Min}
		})
	}); sz.Y < 44 {
		t.Errorf("dropdown row %ddp, want >= 44", sz.Y)
	}
	// The Fleet bar sits in the zoomed list: its row height is 44dp or more on screen.
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: zoom, PxPerSp: zoom}, Constraints: layout.Constraints{Max: image.Pt(360, 800)}, Now: fleetNow}
	if d := a.fleetBar(gtx); float32(d.Size.Y)-8*zoom < 44 {
		t.Errorf("Fleet bar %.0fdp, want >= 44", float32(d.Size.Y)-8*zoom)
	}
	// The Fleet scope button is at least 44dp tall.
	if sz := measure(func(gtx C) D { return a.fleetScopeButton(gtx, "All (no tab open)") }); sz.Y-8 < 44 {
		t.Errorf("scope button %ddp, want >= 44", sz.Y-8)
	}
}

func multiFleetApp(th *theme.Theme, now time.Time) *App {
	ms := []phone.Machine{{ID: "m1", Name: "desktop"}}
	a := &App{th: th, fleet: phone.NewFleet(ms), links: map[string]*link{"m1": {m: ms[0], online: true,
		hello: phone.Hello{Fleet: true, Press: true, Form: true, Peek: true, Close: true}}}}
	a.fleet.Set("m1", []remote.Tab{
		{Item: remote.Item{Pane: "p-oa", Tab: "pitwall", Agent: "claude", Session: "main"}, ID: "orch-a", Send: true},
		{Item: remote.Item{Pane: "p-wa1", Tab: "eng-1-done", Agent: "codex", Session: "main"}, ID: "wa1", Parent: "orch-a"},
		{Item: remote.Item{Pane: "p-wa2", Tab: "eng-2-idle", Agent: "claude", Session: "main"}, ID: "wa2", Parent: "orch-a"},
		{Item: remote.Item{Pane: "p-wa2sub", Tab: "eng-2-sub", Agent: "claude", Session: "main"}, ID: "wa2sub", Parent: "wa2"},
		{Item: remote.Item{Pane: "p-ob", Tab: "arke", Agent: "codex", Session: "main"}, ID: "orch-b", Send: true},
		{Item: remote.Item{Pane: "p-wb1", Tab: "eng-9-other", Agent: "codex", Session: "main"}, ID: "wb1", Parent: "orch-b"},
		{Item: remote.Item{Pane: "p-solo", Tab: "scratch", Agent: "claude", Session: "main"}, ID: "solo"},
	})
	a.refresh()
	g := graph.Graph{
		Orchestrators: []graph.Orchestrator{
			{ID: "m1/orch-a", Name: "pitwall"},
			{ID: "m1/orch-b", Name: "arke"},
		},
		Repos: []graph.Repo{
			{
				Root: "m1/pitwall", Base: "main",
				Groups: []graph.Group{{
					Name: graph.OwnGroup,
					Lanes: []*graph.Lane{
						{ID: "m1/wa1", Workspace: "m1/wa1", Owner: "m1/orch-a", Ticket: "ENG-1", Title: "Finished worker", State: model.LaneDone, Stage: graph.StageWorking, Start: now.Add(-15 * time.Minute), Elapsed: 12 * time.Minute},
						{ID: "m1/wa2", Workspace: "m1/wa2", Owner: "m1/orch-a", Ticket: "ENG-2", Title: "Idle worker", State: model.LaneIdle, Stage: graph.StageWorking, Start: now.Add(-20 * time.Minute), Elapsed: 20 * time.Minute, StateSince: now.Add(-4 * time.Minute), StateFor: 4 * time.Minute},
						{ID: "m1/wa6", Workspace: "m1/wa6", Owner: "m1/orch-a", Ticket: "ENG-6", Title: "Stalled worker", State: model.LaneIdle, Stage: graph.StagePushed, Start: now.Add(-25 * time.Minute), Elapsed: 25 * time.Minute, StateSince: now.Add(-12 * time.Minute), StateFor: 12 * time.Minute},
						{ID: "m1/wa3", Workspace: "m1/wa3", Owner: "m1/orch-a", Ticket: "ENG-3", Title: "Merged worker", State: model.LaneMerged, Stage: graph.StageMerged, Start: now.Add(-40 * time.Minute), Elapsed: 35 * time.Minute},
						{ID: "m1/wa4", Workspace: "m1/wa4", Owner: "m1/orch-a", Ticket: "ENG-4", Title: "Needs answer", State: model.LaneNeedsYou, Stage: graph.StageWorking, Attention: graph.AttentionNeedsYou, Start: now.Add(-8 * time.Minute), StateSince: now.Add(-3 * time.Minute), StateFor: 3 * time.Minute},
						{ID: "m1/wa5", Workspace: "m1/wa5", Owner: "m1/orch-a", Ticket: "ENG-5", Title: "Open PR", State: model.LanePROpen, Stage: graph.StagePR, Start: now.Add(-18 * time.Minute), StateSince: now.Add(-6 * time.Minute), StateFor: 6 * time.Minute},
					},
				}},
			},
			{
				Root: "m1/arke", Base: "main",
				Groups: []graph.Group{{
					Name: graph.OwnGroup,
					Lanes: []*graph.Lane{
						{ID: "m1/wb1", Workspace: "m1/wb1", Owner: "m1/orch-b", Ticket: "ENG-9", Title: "Other orchestrator work", State: model.LaneWorking, Stage: graph.StageWorking, Start: now.Add(-5 * time.Minute)},
					},
				}},
			},
		},
	}
	a.fleetSnaps = map[string][]graph.Snapshot{"m1": {{Session: &graph.SessionRef{ID: "m1/s1", Name: "main"}, Graph: g}}}
	return a
}

func TestFleetDefaultScopeToOpenTab(t *testing.T) {
	a := multiFleetApp(Theme(), fleetNow)

	// No tab open: defaults to All and says so.
	a.openFleet("")
	if a.fleetUI.scope != "" || a.fleetUI.fallback != fleetFallbackNoTab {
		t.Fatalf("no tab: scope=%q fb=%v, want empty/NoTab", a.fleetUI.scope, a.fleetUI.fallback)
	}
	labels := fleetLabels(a, 390)
	if !slices.Contains(labels, "All (no tab open)") {
		t.Fatalf("no-tab label missing: %q", labels)
	}
	if rows, n := a.fleetList(); n.workers != 7 || len(rows) == 0 {
		t.Fatalf("no-tab counts = %+v, want all 7 workers", n)
	}

	// Open orchestrator tab: defaults to that orchestrator's own fleet.
	a.showChat("m1", "p-oa")
	a.fleetUI.ret, a.fleetUI.retM = a.chat, a.chatM
	a.chat, a.chatM = nil, ""
	a.openFleet("")
	if a.fleetUI.scope != "m1/orch-a" || a.fleetUI.fallback != fleetFallbackNone {
		t.Fatalf("orch tab: scope=%q fb=%v, want m1/orch-a/None", a.fleetUI.scope, a.fleetUI.fallback)
	}
	rows, n := a.fleetList()
	if n.workers != 6 || slices.Contains(laneIDs(rows), "ENG-9") {
		t.Fatalf("orch-a rows included other fleet: count=%+v ids=%v", n, laneIDs(rows))
	}

	// Open worker tab: defaults to the fleet of its orchestrator.
	a.showChat("m1", "p-wb1")
	a.openFleet("")
	if a.fleetUI.scope != "m1/orch-b" {
		t.Fatalf("worker tab: scope=%q, want m1/orch-b", a.fleetUI.scope)
	}
	rows, n = a.fleetList()
	if n.workers != 1 || !slices.Contains(laneIDs(rows), "ENG-9") || slices.Contains(laneIDs(rows), "ENG-1") {
		t.Fatalf("orch-b rows = %v (count %+v), want only ENG-9", laneIDs(rows), n)
	}

	// Open grandchild worker tab: walks up to its orchestrator's fleet.
	a.showChat("m1", "p-wa2sub")
	a.openFleet("")
	if a.fleetUI.scope != "m1/orch-a" {
		t.Fatalf("grandchild tab: scope=%q, want m1/orch-a", a.fleetUI.scope)
	}

	// Open tab with no workers: falls back to All and says so.
	a.showChat("m1", "p-solo")
	a.fleetUI.ret, a.fleetUI.retM = a.chat, a.chatM
	a.chat, a.chatM = nil, ""
	a.openFleet("")
	if a.fleetUI.scope != "" || a.fleetUI.fallback != fleetFallbackNoWorkers {
		t.Fatalf("solo tab: scope=%q fb=%v, want empty/NoWorkers", a.fleetUI.scope, a.fleetUI.fallback)
	}
	if labels := fleetLabels(a, 390); !slices.Contains(labels, "All (no workers here)") {
		t.Fatalf("solo fallback label missing: %q", labels)
	}

	// Switching orchestrators and picking All orchestrators is one pick away.
	a.fleetUI.scopeBtn.Click()
	fleetFrame(a, 390, fleetNow)
	if !a.fleetUI.scopeOpen {
		t.Fatal("tapping scope button did not open menu")
	}
	a.fleetUI.scopeRow("m1/orch-b").Click()
	fleetFrame(a, 390, fleetNow)
	if a.fleetUI.scope != "m1/orch-b" || a.fleetUI.scopeOpen {
		t.Fatalf("picked orch-b: scope=%q open=%v", a.fleetUI.scope, a.fleetUI.scopeOpen)
	}
	a.fleetUI.scopeBtn.Click()
	fleetFrame(a, 390, fleetNow)
	a.fleetUI.scopeRow("").Click()
	fleetFrame(a, 390, fleetNow)
	if a.fleetUI.scope != "" || a.fleetUI.fallback != fleetFallbackNone {
		t.Fatalf("picked All: scope=%q fb=%v, want empty/None", a.fleetUI.scope, a.fleetUI.fallback)
	}
	if labels := fleetLabels(a, 390); !slices.Contains(labels, "All orchestrators") {
		t.Fatalf("explicit All label missing: %q", labels)
	}
}

func TestFleetStateColorsAndCompactLegend(t *testing.T) {
	for _, th := range []*theme.Theme{theme.Dark(), lightTheme(t)} {
		cases := []struct {
			name string
			lane *graph.Lane
			tok  color.NRGBA
			mark stepMark
			word string
		}{
			{"working", &graph.Lane{State: model.LaneWorking, Stage: graph.StageWorking}, th.StateWorking, stepOn, "Working"},
			{"pr-open", &graph.Lane{State: model.LanePROpen, Stage: graph.StagePR}, th.StatePROpen, stepPROpen, "PR"},
			{"needs-you", &graph.Lane{State: model.LaneNeedsYou, Stage: graph.StageWorking, Attention: graph.AttentionNeedsYou}, th.StateNeedsYou, stepNeeds, "Needs you"},
			{"failed", &graph.Lane{State: model.LaneFailed, Stage: graph.StageCI, Attention: graph.AttentionFailed}, th.StateFailed, stepFailed, "Failed"},
			{"done", &graph.Lane{State: model.LaneDone, Stage: graph.StageWorking}, th.StateDone, stepDone, "Done"},
			{"done-pushed", &graph.Lane{State: model.LaneDone, Stage: graph.StagePushed}, th.StateDone, stepDone, "Pushed"},
			{"merged", &graph.Lane{State: model.LaneMerged, Stage: graph.StageMerged}, th.StateMerged, stepOn, "Merged"},
			{"idle", &graph.Lane{State: model.LaneIdle, Stage: graph.StageWorking, StateFor: 4 * time.Minute}, th.StateIdle, stepIdle, "Idle"},
			{"stalled", &graph.Lane{State: model.LaneIdle, Stage: graph.StagePushed, StateFor: 12 * time.Minute}, th.StateStalled, stepStalled, "Stalled"},
		}
		for _, tc := range cases {
			if got := stateToken(th, tc.lane); got != tc.tok {
				t.Errorf("%s token = %v, want %v", tc.name, got, tc.tok)
			}
			if _, mark := fleetStep(tc.lane); mark != tc.mark {
				t.Errorf("%s mark = %v, want %v", tc.name, mark, tc.mark)
			}
			if word := fleetState(tc.lane); word != tc.word {
				t.Errorf("%s word = %q, want %q", tc.name, word, tc.word)
			}
			if ratio := theme.Contrast(stateColor(th, tc.lane, th.Surface), th.Surface); ratio < theme.MinContrast {
				t.Errorf("%s contrast on Surface = %.2f:1, want >= %.1f:1", tc.name, ratio, theme.MinContrast)
			}
		}
		if th.StateDone.G <= th.StateDone.R || th.StateDone.G <= th.StateDone.B {
			t.Errorf("StateDone %v is not green", th.StateDone)
		}
		if th.StateDone == th.StateMerged || th.StateDone == th.StateIdle {
			t.Errorf("StateDone %v must differ from StateMerged %v and StateIdle %v", th.StateDone, th.StateMerged, th.StateIdle)
		}
	}

	a := multiFleetApp(Theme(), fleetNow)
	a.openFleet("")
	rows, _ := a.fleetList()
	items := fleetLegendItemsAt(a.th, rows, fleetNow)
	byLabel := map[string]fleetLegendItem{}
	for _, it := range items {
		byLabel[it.label] = it
	}
	for _, want := range []string{"Working", "PR open", "Needs you", "Done", "Merged", "Idle", "Stalled"} {
		if _, ok := byLabel[want]; !ok {
			t.Errorf("legend missing %q; got %+v", want, items)
		}
	}
	if _, ok := byLabel["Failed"]; ok {
		t.Errorf("legend included absent Failed state: %+v", items)
	}
	if byLabel["Done"].kind != fleetLegendCheckRing || byLabel["Done"].col != a.th.StateDone {
		t.Errorf("Done legend = %+v, want check-ring in StateDone", byLabel["Done"])
	}
	if byLabel["Merged"].kind != fleetLegendDot || byLabel["Merged"].col != a.th.StateMerged {
		t.Errorf("Merged legend = %+v, want solid dot in StateMerged", byLabel["Merged"])
	}
	if byLabel["Idle"].kind != fleetLegendDot || byLabel["Idle"].col != a.th.StateIdle {
		t.Errorf("Idle legend = %+v, want dot in StateIdle", byLabel["Idle"])
	}
	if byLabel["Stalled"].kind != fleetLegendRing || byLabel["Stalled"].col != a.th.StateStalled {
		t.Errorf("Stalled legend = %+v, want amber ring in StateStalled", byLabel["Stalled"])
	}
}
