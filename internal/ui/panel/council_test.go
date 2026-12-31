package panel

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The leading position is the one most seats hold; a seat that changed
// it since the last round moved; the foot counts each round's holders
// and the seats still writing.
func TestCouncilPositions(t *testing.T) {
	c := shotSitting()
	rs := councilRoundsOf(c, shotLive())
	if len(rs) != 2 || len(rs[1]) != 3 || rs[1][2].Text == "" {
		t.Fatalf("rounds %+v", rs)
	}
	if got := leading(rs[0]); got != "Postgres row" {
		t.Fatalf("leading %q", got)
	}
	if !moved(rs, 1, "Astra") || moved(rs, 1, "Fable") || moved(rs, 1, "Neon") || moved(rs, 0, "Astra") {
		t.Fatal("moved")
	}
	if got, want := councilTally(c, rs), "After round 1: 2 for Postgres row, 1 for Redis stream. 2 of 3 rebuttals in."; got != want {
		t.Fatalf("councilTally %q, want %q", got, want)
	}
	if got := peekTarget(c); got != "s3" {
		t.Fatalf("peek %q", got)
	}
	d := shotDone()
	if got := peekTarget(d); got != "s1" {
		t.Fatalf("peek when all are done %q", got)
	}
	// On a sitting council where a failed seat still has its pane open and no
	// seat is writing, Peek picks the first seat with a pane (as on main).
	sittingWithFailed := &Council{
		Phase: model.CouncilRebuttals,
		Seats: []model.CouncilSeat{
			{Name: "Fable", Pane: "s1", State: model.SeatFailed, Reason: "turn failed"},
			{Name: "Astra", Pane: "s2", State: model.SeatDone},
		},
	}
	if got := peekTarget(sittingWithFailed); got != "s1" {
		t.Fatalf("peekTarget(sitting with failed seat pane) = %q, want s1", got)
	}
	// Live positions are sentences: the same claim with more detail is no move.
	same := "Queue due retries in Postgres on the delivery row (`next_attempt_at`, claimed with a lease), not in a Redis stream."
	more := "Queue due retries in postgres on the delivery row, claimed with a lease, with the final UPDATE guarded."
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{same, more, true},
		{same, "Postgres, with a next_attempt_at column, and no Redis stream.", true},
		{same, "Queue due retries in a Redis stream, not Postgres.", false},
		{"Not in Postgres", "Postgres", false},
		{"Redis stream", "Postgres", false},
	} {
		if got := samePosition(c.a, c.b); got != c.want {
			t.Errorf("samePosition(%q, %q) = %v", c.a, c.b, got)
		}
	}
	if got := turnText("Replying to: Quill\n\n**Where Quill is right**\nUse `next_attempt_at`.\nPosition: Postgres."); got != "Where Quill is right\nUse next_attempt_at." {
		t.Errorf("turnText %q", got)
	}
	if positionHead(same) != "Queue due retries in Postgres on the delivery row" {
		t.Fatalf("positionHead %q", positionHead(same))
	}
	if rs := councilRoundsOf(d, nil); len(rs) != 2 {
		t.Fatalf("the chair's turn counted as a round: %d rounds", len(rs))
	}
	if took, n := seatTook(d.Seats[0]); took != (55+27+16)*time.Second || n != 2*16_000+1500 {
		t.Fatalf("seatTook %v %d", took, n)
	}
}

// Each board cell state maps to its label, chat-bar word, and hover tooltip.
func TestCouncilCellStates(t *testing.T) {
	now := shotNow
	c := &Council{Phase: model.CouncilAnswers, Rounds: 2, Started: now.Add(-16 * time.Second)}
	working := func(el time.Duration) model.CouncilSeat {
		return model.CouncilSeat{
			Name: "Fable", Pane: "s1", State: model.SeatWriting,
			Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-el)}},
		}
	}
	// Starting: round 1 under 5s, no call or live words.
	if st := cellStateFor(c, working(3*time.Second), 0, "", flow.Call{}, now); st.kind != cellWorking || st.label != "Starting" || st.word != "starting" {
		t.Errorf("starting = %+v", st)
	}
	// File read: "Reading <base name>" in cell, full tool+path in tooltip.
	if st := cellStateFor(c, working(16*time.Second), 0, "", flow.Call{Tool: "Read", Arg: "db/schema.sql", Time: now.Add(-2 * time.Second)}, now); st.label != "Reading schema.sql" || st.word != "reading" || st.tip != "Read db/schema.sql" {
		t.Errorf("file read = %+v", st)
	}
	// Search: "Searching" for Grep/Glob/rg.
	if st := cellStateFor(c, working(16*time.Second), 0, "", flow.Call{Tool: "Grep", Arg: "XAUTOCLAIM", Running: true}, now); st.label != "Searching" || st.word != "searching" {
		t.Errorf("grep = %+v", st)
	}
	if st := cellStateFor(c, working(16*time.Second), 0, "", flow.Call{Tool: "Bash", Arg: "rg attempts src/", Running: true}, now); st.label != "Searching" || st.word != "searching" {
		t.Errorf("bash rg = %+v", st)
	}
	if st := cellStateFor(c, working(16*time.Second), 0, "", flow.Call{Tool: "Bash", Arg: "head -c 15000 db/schema.sql", Running: true}, now); st.label != "Reading schema.sql" {
		t.Errorf("head = %+v", st)
	}
	// Thinking: no call after 5s, or finished call older than callFresh.
	if st := cellStateFor(c, working(16*time.Second), 0, "", flow.Call{}, now); st.label != "Thinking" || st.word != "thinking" {
		t.Errorf("thinking = %+v", st)
	}
	if st := cellStateFor(c, working(20*time.Second), 0, "", flow.Call{Tool: "Read", Arg: "a.go", Time: now.Add(-12 * time.Second)}, now); st.label != "Thinking" || st.word != "thinking" {
		t.Errorf("stale call = %+v", st)
	}
	// Writing: live text takes precedence over tool calls.
	if st := cellStateFor(c, working(40*time.Second), 0, "Put next_attempt_at on the row", flow.Call{Tool: "Read", Arg: "a.go", Running: true}, now); st.label != "Writing" || st.word != "writing" {
		t.Errorf("writing = %+v", st)
	}
	// Failed: reason in failed round, Skipped in round 2.
	failed := model.CouncilSeat{
		Name: "Neon", State: model.SeatFailed, Reason: "Pane exited",
		Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-60 * time.Second)}},
	}
	if st := cellStateFor(c, failed, 0, "", flow.Call{}, now); st.kind != cellFailed || st.label != "Pane exited" || st.word != "failed" {
		t.Errorf("failed r1 = %+v", st)
	}
	if st := cellStateFor(c, failed, 1, "", flow.Call{}, now); st.kind != cellSkipped || st.label != "Skipped" {
		t.Errorf("failed r2 = %+v, want Skipped", st)
	}
	// Failed after finishing round 1: round 1 keeps its position chip, round 2 shows the failure reason.
	failedAfterR1 := model.CouncilSeat{
		Name: "Sol", State: model.SeatFailed, Reason: "Pane closed",
		Turns: []model.CouncilTurn{{Round: 1, Position: "Redis stream", Started: now.Add(-60 * time.Second), Ended: now.Add(-20 * time.Second)}},
	}
	if st := cellStateFor(c, failedAfterR1, 0, "", flow.Call{}, now); st.kind != cellDone || st.label != "Redis stream" {
		t.Errorf("failedAfterR1 r1 = %+v, want cellDone Redis stream", st)
	}
	if st := cellStateFor(c, failedAfterR1, 1, "", flow.Call{}, now); st.kind != cellFailed || st.label != "Pane closed" {
		t.Errorf("failedAfterR1 r2 = %+v, want cellFailed Pane closed", st)
	}
	// Stopped: working turns say Stopped, missed rounds say Skipped.
	stopped := &Council{Phase: model.CouncilStopped, Rounds: 2, Started: now.Add(-70 * time.Second), Ended: now}
	if st := cellStateFor(stopped, working(70*time.Second), 0, "", flow.Call{}, now); st.kind != cellStopped || st.label != "Stopped" {
		t.Errorf("stopped r1 = %+v, want Stopped", st)
	}
	if st := cellStateFor(stopped, working(70*time.Second), 1, "", flow.Call{}, now); st.kind != cellSkipped || st.label != "Skipped" {
		t.Errorf("stopped r2 = %+v, want Skipped", st)
	}
	// Sat out: excluded from active tally, named in the chat bar notice.
	sat := &Council{
		Phase: model.CouncilAnswers, Rounds: 2, Started: now.Add(-40 * time.Second),
		Seats: []model.CouncilSeat{
			working(40 * time.Second),
			{Name: "Sol", State: model.SeatSatOut, Reason: "weekly usage 91%, over the 85% line"},
		},
	}
	if got := councilTally(sat, councilRoundsOf(sat, nil)); got != "No answers yet. Each cell shows what that seat is doing." {
		t.Errorf("sat out tally = %q", got)
	}
	if txt, sitting := CouncilNotice(sat, "Claude", map[string]string{"Fable": "Put"}, nil, now); !sitting || txt != "Answers · Fable writing, Sol sat out · 0:40" {
		t.Errorf("sat out notice = %q, sitting=%v", txt, sitting)
	}
}

// Tally text matches every council state: none yet, partial round 1, round 2
// in progress, round 2 complete with moves, and failed seat suffix.
func TestCouncilTally(t *testing.T) {
	now := shotNow
	c := &Council{
		Phase: model.CouncilAnswers, Rounds: 2, Started: now.Add(-60 * time.Second),
		Seats: []model.CouncilSeat{
			{Name: "Fable", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-60 * time.Second)}}},
			{Name: "Sol", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-60 * time.Second)}}},
			{Name: "Neon", State: model.SeatFailed, Reason: "Pane exited", Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-60 * time.Second)}}},
		},
	}
	if got, want := councilTally(c, councilRoundsOf(c, nil)), "No answers yet. Each cell shows what that seat is doing. Neon left the council."; got != want {
		t.Errorf("failed tally = %q, want %q", got, want)
	}

	c.Seats[0].State = model.SeatDone
	c.Seats[0].Turns[0].Position = "Postgres row"
	c.Seats[0].Turns[0].Ended = now.Add(-10 * time.Second)
	c.Seats[2].State, c.Seats[2].Reason = model.SeatWriting, ""
	if got, want := councilTally(c, councilRoundsOf(c, nil)), "1 of 3 answered so far: 1 for Postgres row."; got != want {
		t.Errorf("partial r1 tally = %q, want %q", got, want)
	}

	c.Phase, c.Ended = model.CouncilStopped, now
	if got, want := councilTally(c, councilRoundsOf(c, nil)), "Stopped with 1 of 3 answers: 1 for Postgres row."; got != want {
		t.Errorf("stopped tally = %q, want %q", got, want)
	}
	if got := peekTarget(c); got != "" {
		t.Errorf("peekTarget(stopped) = %q, want empty", got)
	}

	// Stopped tally counts only active seats: a failed seat that already
	// answered round 1 must not inflate the numerator above active count ("2 of 1").
	stoppedWithFailed := &Council{
		Phase: model.CouncilStopped, Rounds: 2, Started: now.Add(-70 * time.Second), Ended: now,
		Seats: []model.CouncilSeat{
			{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 1, Position: "Postgres row", Started: now.Add(-70 * time.Second), Ended: now.Add(-10 * time.Second)}}},
			{Name: "Sol", State: model.SeatFailed, Reason: "Pane exited", Turns: []model.CouncilTurn{{Round: 1, Position: "Redis stream", Started: now.Add(-70 * time.Second), Ended: now.Add(-15 * time.Second)}}},
			{Name: "Neon", State: model.SeatSatOut, Reason: "over limit"},
		},
	}
	if got, want := councilTally(stoppedWithFailed, councilRoundsOf(stoppedWithFailed, nil)), "Stopped with 1 of 1 answers: 1 for Postgres row. Sol left the council."; got != want {
		t.Errorf("stopped tally with failed seat = %q, want %q", got, want)
	}

	// Stopped tally when finished active answers have no Position line omits the colon list.
	stoppedNoPos := &Council{
		Phase: model.CouncilStopped, Rounds: 2, Started: now.Add(-70 * time.Second), Ended: now,
		Seats: []model.CouncilSeat{
			{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 1, Text: "Plain reply.", Started: now.Add(-70 * time.Second), Ended: now.Add(-10 * time.Second)}}},
			{Name: "Sol", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-70 * time.Second)}}},
		},
	}
	if got, want := councilTally(stoppedNoPos, councilRoundsOf(stoppedNoPos, nil)), "Stopped with 1 of 2 answers."; got != want {
		t.Errorf("stopped tally without position = %q, want %q", got, want)
	}

	done := shotDone()
	if got, want := councilTally(done, councilRoundsOf(done, nil)), "After round 2: all 3 for Postgres row. Astra moved."; got != want {
		t.Errorf("done tally = %q, want %q", got, want)
	}
	// Last step label is Queued, never Sent.
	labels, doneCount, active, nowText, _ := councilStepInfo(done, "Claude", now)
	if labels[len(labels)-1] != "Queued" || doneCount != len(labels) || active != -1 {
		t.Errorf("queued steps = (%v, done=%d, active=%d)", labels, doneCount, active)
	}
	done.SentAt = time.Time{}
	_, doneCount, active, nowText, _ = councilStepInfo(done, "Claude", now)
	if doneCount != len(labels)-1 || active != len(labels)-1 || nowText != "Held. It goes to Claude when you send it." {
		t.Errorf("held steps = (done=%d, active=%d, now=%q)", doneCount, active, nowText)
	}
	// Reduced motion: Spinner renders a still dot in the seat color.
	anim.SetReduced(true)
	defer anim.SetReduced(false)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(20, 20)), Now: now}
	if dm := Spinner(gtx, 13, theme.Dark().Surface, theme.Dark().Blue, 0.5); dm.Size != image.Pt(13, 13) {
		t.Errorf("reduced Spinner size = %v, want 13x13", dm.Size)
	}
}

// Short questions show no Show all toggle; long questions cap at 2 lines,
// expand on click, stay open while the council updates, and fold back.
func TestCouncilQuestionCap(t *testing.T) {
	th := theme.Dark()
	var p Panel
	var r input.Router
	var ops op.Ops
	p.SetView(ViewCouncil)

	short := shotSitting()
	short.Question = "Postgres or Redis?"
	in := Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Council: short}
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
	}
	frame()
	if p.cn.more["q"] != nil {
		t.Fatal("short 1-line question should not show a Show all toggle")
	}

	long := shotSitting()
	long.Started = shotNow.Add(-200 * time.Second) // distinct council
	long.Question = "Should due retries queue in Postgres on the delivery row, or in a Redis stream?\nWe send about 40k webhooks a day and retry six times over 2 h 50 min with backoff. The worker pool scales to four replicas, and Redis is already deployed for sessions."
	in.Council = long
	frame()
	if p.cn.more["q"] == nil {
		t.Fatal("long question missing Show all toggle")
	}
	if p.cn.open["q"] {
		t.Fatal("long question started expanded")
	}
	p.cn.more["q"].Click()
	frame()
	if !p.cn.open["q"] {
		t.Fatal("Show all click did not expand question")
	}
	// Updating council phase keeps the question open for the same council.
	long.Phase = model.CouncilChairing
	frame()
	if !p.cn.open["q"] {
		t.Fatal("question folded when council advanced")
	}
	// Show less folds it again.
	p.cn.more["q"].Click()
	frame()
	if p.cn.open["q"] {
		t.Fatal("Show less click did not fold question")
	}
}

// Before the first real word arrives, neither a cursor nor an "…" placeholder
// is drawn, and writing seats stay out of the Replies list.
func TestCouncilNoCursorBeforeFirstWord(t *testing.T) {
	for _, s := range []string{"", "   \n\t ", "Replying to: Fable\nPosition: Postgres"} {
		if body, ell := tailWords(s, 16); body != "" || ell {
			t.Errorf("tailWords(%q) = (%q, %v), want empty", s, body, ell)
		}
	}
	// Over 16 words: keeps the newest 16 with an ellipsis flag.
	twenty := "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty"
	body, ell := tailWords(twenty, 16)
	if !ell || body != "five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty" {
		t.Errorf("tailWords(20 words) = (%q, %v)", body, ell)
	}

	th := theme.Dark()
	var p Panel
	p.SetView(ViewCouncil)
	c := &Council{
		Phase: model.CouncilAnswers, Rounds: 2, Started: shotNow.Add(-16 * time.Second),
		Seats: []model.CouncilSeat{
			{Name: "Fable", Provider: model.ProviderClaude, Pane: "s1", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: shotNow.Add(-16 * time.Second)}}},
		},
	}
	in := Input{Now: shotNow, Council: c, CouncilLive: map[string]string{"Fable": ""}}
	d := &drawer{p: &p, th: th, c: palette(th), in: &in}
	if got := d.councilReplies(c, councilRoundsOf(c, in.CouncilLive)); len(got) != 0 {
		t.Fatalf("writing seat with no words appeared in Replies: %+v", got)
	}
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(380, 200)), Now: shotNow}
	if dm := d.liveTail("", d.c.blue, 2)(gtx); dm.Size != (image.Point{}) {
		t.Fatalf("liveTail before first word drew %v, want zero", dm.Size)
	}
	if dm := d.liveTail("Put", d.c.blue, 2)(gtx); dm.Size.X == 0 || dm.Size.Y == 0 {
		t.Fatalf("liveTail after first word drew zero: %v", dm.Size)
	}
}

// Clicking a finished board cell opens that reply; clicking a working cell
// peeks at that seat's pane.
func TestCouncilBoardCellClicks(t *testing.T) {
	th := theme.Dark()
	var p Panel
	var r input.Router
	var ops op.Ops
	p.SetView(ViewCouncil)
	in := Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Council: shotSitting(), CouncilLive: shotLive()}
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
	}
	frame()
	// Finished cell: Astra round 2 ("Astra:1").
	k := seatCellKey("Astra", 1)
	if p.cn.cells[k] == nil {
		t.Fatalf("missing clickable for finished cell %q", k)
	}
	p.cn.cells[k].Click()
	frame()
	if !p.cn.open[k] {
		t.Fatalf("clicking finished cell %q did not open its reply", k)
	}
	if p.cn.flashKey != k {
		t.Fatalf("flashKey = %q, want %q", p.cn.flashKey, k)
	}
	// Working cell: Neon round 2 ("Neon:1").
	wk := seatCellKey("Neon", 1)
	if p.cn.cells[wk] == nil {
		t.Fatalf("missing clickable for working cell %q", wk)
	}
	p.cn.cells[wk].Click()
	frame()
	acts := p.CouncilActions()
	if len(acts) != 1 || acts[0].Kind != CouncilPeek || acts[0].Pane != "s3" {
		t.Fatalf("clicking working cell emitted %+v, want CouncilPeek s3", acts)
	}
}

// Chat bar notice uses the board's state words and elapsed clock.
func TestCouncilNotice(t *testing.T) {
	now := shotNow
	c := &Council{
		Phase: model.CouncilAnswers, Rounds: 2, Chair: "Fable", Started: now.Add(-42 * time.Second),
		Seats: []model.CouncilSeat{
			{Name: "Fable", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-42 * time.Second)}}},
			{Name: "Sol", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-42 * time.Second)}}},
			{Name: "Neon", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: now.Add(-42 * time.Second)}}},
		},
	}
	live := map[string]string{"Neon": "The volume is small"}
	calls := map[string]flow.Call{"Sol": {Tool: "Read", Arg: "src/queue/redis.ts", Running: true}}
	if got, sitting := CouncilNotice(c, "Claude", live, calls, now); !sitting || got != "Answers · Fable thinking, Sol reading, Neon writing · 0:42" {
		t.Errorf("answers notice = %q, sitting=%v", got, sitting)
	}
	// Sat-out seat is named in the chat bar alongside active seats, including during chairing.
	c.Seats[1] = model.CouncilSeat{Name: "Sol", State: model.SeatSatOut, Reason: "weekly usage 91%, over the 85% line"}
	if got, sitting := CouncilNotice(c, "Claude", live, calls, now); !sitting || got != "Answers · Fable thinking, Sol sat out, Neon writing · 0:42" {
		t.Errorf("sat-out answers notice = %q, sitting=%v", got, sitting)
	}
	chairing := c.Clone()
	chairing.Phase = model.CouncilChairing
	chairing.Seats[0].Turns = append(chairing.Seats[0].Turns, model.CouncilTurn{Round: 3, Started: now.Add(-10 * time.Second)})
	if got, sitting := CouncilNotice(chairing, "Claude", map[string]string{"Fable": "Queue retries"}, nil, now); !sitting || got != "Verdict · Fable is writing, Sol sat out · 0:42" {
		t.Errorf("sat-out chairing notice = %q, sitting=%v", got, sitting)
	}
	done := shotDone()
	if got, sitting := CouncilNotice(done, "Claude", nil, nil, now); sitting || got != "Verdict queued for Claude · all 3 agree" {
		t.Errorf("done notice = %q, sitting=%v", got, sitting)
	}
	done.SentAt = time.Time{}
	if got, sitting := CouncilNotice(done, "Claude", nil, nil, now); sitting || got != "Verdict ready for Claude · all 3 agree" {
		t.Errorf("held notice = %q, sitting=%v", got, sitting)
	}
}

// Council is always listed on an agent tab, with a live dot while it sits;
// a shell's tab has none.
func TestCouncilTab(t *testing.T) {
	in := &Input{Pane: &model.Pane{Provider: model.ProviderClaude}}
	tabs := councilTabs(in)
	if len(tabs) != 1 || tabs[0].view != ViewCouncil || tabs[0].live {
		t.Fatalf("agent tab with no council: tabs %+v", tabs)
	}
	in.Council = shotSitting()
	if tabs := councilTabs(in); len(tabs) != 1 || !tabs[0].live {
		t.Fatal("no live dot while the council sits")
	}
	in.Council.Phase = model.CouncilDone
	if tabs := councilTabs(in); tabs[0].live {
		t.Fatal("live dot after the council rose")
	}
	shell := &Input{Pane: &model.Pane{}}
	if tabs := councilTabs(shell); len(tabs) != 0 {
		t.Fatalf("Council on a shell's tab: %+v", tabs)
	}
}

// Clicking the Council tab opens Convene with the question prefilled and the
// caret focused in the question field; Ctrl+Enter convenes with the same
// action as the Convene button, and does nothing when blocked.
func TestCouncilClickOpensReadyAndCtrlEnterConvenes(t *testing.T) {
	th := theme.Dark()
	var p Panel
	var r input.Router
	var ops op.Ops
	in := Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Convene: shotConvene()}
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
	}

	frame()
	if p.View() != ViewTimeline {
		t.Fatalf("initial view = %q, want timeline", p.View())
	}
	if p.tabBtn[ViewCouncil] == nil {
		t.Fatal("Council tab button missing on agent tab with no council")
	}

	// Click the Council tab: opens Convene, prefills question, focuses editor with caret at end.
	p.tabBtn[ViewCouncil].Click()
	frame()
	if p.View() != ViewCouncil {
		t.Fatalf("view after clicking Council = %q, want council", p.View())
	}
	if p.cn.q.Text() != shotQuestion {
		t.Fatalf("question = %q, want %q", p.cn.q.Text(), shotQuestion)
	}
	if start, end := p.cn.q.Selection(); start != p.cn.q.Len() || end != p.cn.q.Len() {
		t.Fatalf("caret = (%d, %d), want end (%d, %d)", start, end, p.cn.q.Len(), p.cn.q.Len())
	}
	if !p.Editing() {
		t.Fatal("Editing() = false right after clicking Council tab")
	}
	frame() // Router delivers focus to &p.cn.q
	if !r.Source().Focused(&p.cn.q) {
		t.Fatal("question editor did not receive keyboard focus")
	}

	// Typing goes straight into the question field at the caret.
	start, end := p.cn.q.Selection()
	r.Queue(key.EditEvent{Range: key.Range{Start: start, End: end}, Text: " Weigh ops cost."})
	frame()
	wantQ := shotQuestion + " Weigh ops cost."
	if p.cn.q.Text() != wantQ {
		t.Fatalf("after typing: question = %q, want %q", p.cn.q.Text(), wantQ)
	}

	// Ctrl+Enter convenes with the exact same action as the Convene button.
	r.Queue(key.Event{Name: key.NameReturn, Modifiers: key.ModCtrl, State: key.Press})
	frame()
	acts := p.CouncilActions()
	if len(acts) != 1 || acts[0].Kind != CouncilConvene {
		t.Fatalf("Ctrl+Enter actions = %+v, want one CouncilConvene", acts)
	}
	wantCtx := []string{"chat", "diff", "file:deliver.ts"}
	if acts[0].Question != wantQ || !slices.Equal(acts[0].Context, wantCtx) || acts[0].Rounds != 2 {
		t.Fatalf("Ctrl+Enter action = %+v, want question=%q ctx=%v rounds=2", acts[0], wantQ, wantCtx)
	}

	// Clicking the Convene button produces the same action.
	p.cn.convene.Click()
	frame()
	btnActs := p.CouncilActions()
	if len(btnActs) != 1 || btnActs[0].Kind != CouncilConvene || btnActs[0].Question != acts[0].Question ||
		!slices.Equal(btnActs[0].Context, acts[0].Context) || btnActs[0].Rounds != acts[0].Rounds {
		t.Fatalf("button action = %+v, want same as Ctrl+Enter %+v", btnActs, acts[0])
	}

	// Blocked Convene refuses Ctrl+Enter.
	in.Convene.Blocked = "no hooks"
	frame()
	r.Queue(key.Event{Name: key.NameReturn, Modifiers: key.ModCtrl, State: key.Press})
	frame()
	if acts := p.CouncilActions(); len(acts) != 0 {
		t.Fatalf("blocked Ctrl+Enter emitted %+v, want none", acts)
	}
}

// Blocked Convene translates short councilBlocked reasons to plain words,
// hides the Convene button, and shows Set up seats when fewer than 2 seats
// are configured.
func TestCouncilBlocked(t *testing.T) {
	for why, want := range map[string]string{
		"no seats set":   "A council needs at least two seats.",
		"no hooks":       "This agent has no pitwall hooks.",
		"daemon too old": "Restart the pitwall daemon to convene a council.",
		"a council sits": "A council is already sitting on this tab.",
		"no agent":       "No live agent is running in this tab.",
		"no tab":         "No tab is open.",
		"custom reason":  "custom reason",
	} {
		if got := councilBlockedText(why); got != want {
			t.Errorf("councilBlockedText(%q) = %q, want %q", why, got, want)
		}
	}

	th := theme.Dark()
	var p Panel
	var ops op.Ops
	in := Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Convene: shotConvene()}
	in.Convene.Blocked = "no seats set"
	in.Convene.Seats = nil
	p.SetView(ViewCouncil)
	for _, w := range []int{432, 320} {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, 760)), Now: shotNow}
		p.Layout(gtx, th, in)
	}
	p.cn.setupSeats.Click()
	ops.Reset()
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
	p.Layout(gtx, th, in)
	acts := p.CouncilActions()
	if len(acts) != 1 || acts[0].Kind != CouncilSettings {
		t.Fatalf("Set up seats actions = %+v, want CouncilSettings", acts)
	}

	// Non-seat block renders cleanly at narrow width too.
	in.Convene.Blocked = "no hooks"
	in.Convene.Seats = shotSeats()
	ops.Reset()
	gtx = layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(320, 760)), Now: shotNow}
	p.Layout(gtx, th, in)
}

// Chair failing while writing the verdict shows "No verdict", keeps the rounds,
// puts the exit reason on the chair's row, and offers Ask again (prefilling the
// question) while the footer shows Close.
func TestCouncilChairFailedPanel(t *testing.T) {
	c := shotChairFailed()
	if !chairFailed(c) {
		t.Fatal("chairFailed = false, want true")
	}
	if got := seatFailRound(c, c.Seats[0]); got != c.Rounds {
		t.Fatalf("seatFailRound(chair) = %d, want %d", got, c.Rounds)
	}
	_, doneCount, active, nowText, emphasis := councilStepInfo(c, "Claude", shotNow)
	if doneCount != 2 || active != -1 || !emphasis || nowText != "No verdict: Fable's pane exited while chairing." {
		t.Fatalf("councilStepInfo = (done=%d, active=%d, emph=%v, now=%q)", doneCount, active, emphasis, nowText)
	}
	// Closed chair pane also formats cleanly.
	closed := c.Clone()
	closed.Seats[0].FailCause = model.FailPaneClosed
	closed.Seats[0].Reason = "Pane closed"
	if _, _, _, msg, _ := councilStepInfo(closed, "Claude", shotNow); msg != "No verdict: Fable's pane closed while chairing." {
		t.Fatalf("closed chair msg = %q", msg)
	}
	// An API error containing the word "closed" must not report that the chair's pane closed.
	apiErr := c.Clone()
	apiErr.Seats[0].FailCause = model.FailTurnError
	apiErr.Seats[0].Reason = "its turn failed: connection closed"
	if _, _, _, msg, _ := councilStepInfo(apiErr, "Claude", shotNow); msg != "No verdict: Fable's turn failed while chairing: connection closed." {
		t.Fatalf("api error chair msg = %q", msg)
	}
	// If only one seat survived round 1 so rebuttals were skipped, a chair exit
	// must mark only round 1 complete (doneCount=1), not both rounds.
	skippedRebut := &Council{
		Phase: model.CouncilFailed, Rounds: 2, Chair: "Fable", Started: shotNow.Add(-90 * time.Second), Ended: shotNow,
		Seats: []model.CouncilSeat{
			{
				Name: "Fable", State: model.SeatFailed, FailCause: model.FailPaneExited, Reason: "Pane exited",
				Turns: []model.CouncilTurn{
					{Round: 1, Position: "Postgres row", Started: shotNow.Add(-90 * time.Second), Ended: shotNow.Add(-40 * time.Second)},
					{Round: 3, Started: shotNow.Add(-40 * time.Second)},
				},
			},
			{
				Name: "Astra", State: model.SeatFailed, FailCause: model.FailPaneExited, Reason: "Pane exited",
				Turns: []model.CouncilTurn{{Round: 1, Started: shotNow.Add(-90 * time.Second)}},
			},
		},
	}
	if _, doneCount, active, _, _ := councilStepInfo(skippedRebut, "Claude", shotNow); doneCount != 1 || active != -1 {
		t.Fatalf("skipped-rebuttal chair exit = (done=%d, active=%d), want (1, -1)", doneCount, active)
	}
	if got := seatFailRound(skippedRebut, skippedRebut.Seats[0]); got != skippedRebut.Rounds {
		t.Fatalf("skipped-rebuttal seatFailRound(chair) = %d, want %d", got, skippedRebut.Rounds)
	}
	if st := cellStateFor(skippedRebut, skippedRebut.Seats[0], 1, "", flow.Call{}, shotNow); st.kind != cellSkipped || st.label != "Skipped" {
		t.Fatalf("skipped-rebuttal chair r2 cell = %+v, want Skipped", st)
	}
	// Clicking Ask again opens Convene prefilled with the failed council's question.
	th := theme.Dark()
	var p Panel
	var r input.Router
	var ops op.Ops
	p.SetView(ViewCouncil)
	in := Input{WorkspaceID: "w1", Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Council: c, Convene: shotConvene()}
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
	}
	frame()
	p.cn.askAgain.Click()
	frame()
	if p.councilStage(&in) != stageConvene {
		t.Fatalf("Ask again did not open Convene: stage=%d", p.councilStage(&in))
	}
	if p.cn.q.Text() != c.Question {
		t.Fatalf("Ask again question = %q, want %q", p.cn.q.Text(), c.Question)
	}
}

// Fenced code blocks keep lines starting with "position:" or "replying to:"
// (such as CSS `position: sticky;`) while outer metadata lines still strip.
func TestCouncilFencedCodePreserved(t *testing.T) {
	raw := "Replying to: Fable\n\nUse sticky positioning:\n\n```css\n.header {\n  position: sticky;\n  top: 0;\n}\n```\n\nPosition: Sticky header"
	got := turnMarkdown(raw)
	want := "Use sticky positioning:\n\n```css\n.header {\n  position: sticky;\n  top: 0;\n}\n```"
	if got != want {
		t.Fatalf("turnMarkdown:\n got %q\nwant %q", got, want)
	}
	if pb := plainBody(raw); pb != "Use sticky positioning: `.header { position: sticky; top: 0; }`" {
		t.Fatalf("plainBody = %q", pb)
	}
	th := theme.Dark()
	if txt, _ := mdview.Inline(th, th.UIFont, plainBody(raw)); txt != "Use sticky positioning: .header { position: sticky; top: 0; }" {
		t.Fatalf("Inline(plainBody(raw)) = %q", txt)
	}

	// A fence nested in an ordered list (4-space indent or on the list marker line)
	// must also keep CSS "position:" lines intact.
	nested := "Replying to: Fable\n\n1. Pin the header:\n\n    ```css\n    .header {\n      position: sticky;\n      top: 0;\n    }\n    ```\n\nPosition: Sticky header"
	wantNested := "1. Pin the header:\n\n    ```css\n    .header {\n      position: sticky;\n      top: 0;\n    }\n    ```"
	if got := turnMarkdown(nested); got != wantNested {
		t.Fatalf("turnMarkdown(nested):\n got %q\nwant %q", got, wantNested)
	}
	if pb := plainBody(nested); pb != "1. Pin the header: `.header { position: sticky; top: 0; }`" {
		t.Fatalf("plainBody(nested) = %q", pb)
	}

	for src, want := range map[string]string{
		"Use ` here:\n\n```\n**literal**\n```": "Use  here: **literal**",
		"> ```\n> ---\n> ```":                  "---",
		"run `go\ntest` now":                   "run go test now",
	} {
		if txt, _ := mdview.Inline(th, th.UIFont, plainBody(src)); txt != want {
			t.Errorf("collapsed %q = %q, want %q", src, txt, want)
		}
	}

	// Fenced text that markdown would read as structure (thematic break, heading,
	// blockquote, list, inline marks, HTML, backticks) stays literal in collapsed replies.
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"rule", "```\n---\n```", "---"},
		{"stars", "```\n***\n```", "***"},
		{"heading", "```\n# not a heading\n```", "# not a heading"},
		{"blockquote", "```\n> not a quote\n```", "> not a quote"},
		{"bullet", "```\n- not a list\n```", "- not a list"},
		{"ordered", "```\n1. not a list\n```", "1. not a list"},
		{"emphasis", "```\n**literal** *text*\n```", "**literal** *text*"},
		{"html", "```\n<div>raw</div>\n```", "<div>raw</div>"},
		{"backticks", "````md\n`ticks`\n````", "`ticks`"},
	} {
		got, styles := mdview.Inline(th, th.UIFont, plainBody(tc.raw))
		if got != tc.want {
			t.Errorf("%s: Inline(plainBody(%q)) = %q, want %q (plainBody=%q)", tc.name, tc.raw, got, tc.want, plainBody(tc.raw))
		}
		if len(styles) != 1 || styles[0].Font != th.MonoFont {
			t.Errorf("%s: styles = %+v, want single MonoFont style", tc.name, styles)
		}
	}
}

// Switching tabs keeps what is open (question, verdict, replies) in each tab's
// Council view, even when ResetCouncil clears the Convene draft between tabs.
func TestCouncilTabOpenStatePreserved(t *testing.T) {
	th := theme.Dark()
	var p Panel
	var r input.Router
	var ops op.Ops
	p.SetView(ViewCouncil)

	c1 := shotSitting()
	c1.Started = shotNow.Add(-180 * time.Second)
	c1.Question = shotLongQuestion
	c2 := shotVerdictMock()
	c2.Started = shotNow.Add(-90 * time.Second)

	pane := &model.Pane{ID: "p", Provider: model.ProviderClaude}
	in1 := Input{WorkspaceID: "w1", Now: shotNow, Pane: pane, Council: c1}
	in2 := Input{WorkspaceID: "w2", Now: shotNow, Pane: pane, Council: c2}
	frame := func(in Input) {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
	}

	// Open question and a reply on tab w1.
	frame(in1)
	p.cn.more["q"].Click()
	k1 := seatCellKey("Astra", 1)
	p.cn.cells[k1].Click()
	frame(in1)
	if !p.cn.open["q"] || !p.cn.open[k1] {
		t.Fatalf("w1 open before switch = %v", p.cn.open)
	}

	// Switch to tab w2 (as app/panel.go does) and open its verdict.
	p.ResetCouncil()
	frame(in2)
	if p.cn.open["q"] || p.cn.open[k1] {
		t.Fatalf("w1 open leaked into w2: %v", p.cn.open)
	}
	p.cn.more["V"].Click()
	frame(in2)
	if !p.cn.open["V"] {
		t.Fatalf("w2 verdict did not open: %v", p.cn.open)
	}

	// Switch back to tab w1: w1's question and reply are still open, w2's verdict is not.
	p.ResetCouncil()
	frame(in1)
	if !p.cn.open["q"] || !p.cn.open[k1] || p.cn.open["V"] {
		t.Fatalf("w1 open after return = %v", p.cn.open)
	}

	// Switch back to tab w2: w2's verdict is still open.
	p.ResetCouncil()
	frame(in2)
	if !p.cn.open["V"] || p.cn.open["q"] {
		t.Fatalf("w2 open after return = %v", p.cn.open)
	}

	// Closing tab w1 discards its saved Council state without disturbing w2.
	p.DropCouncilTab("w1")
	if _, ok := p.cn.saved["w1"]; ok {
		t.Fatalf("DropCouncilTab(w1) left saved entry: %+v", p.cn.saved["w1"])
	}
	if !p.cn.open["V"] {
		t.Fatalf("DropCouncilTab(w1) cleared active w2 open state: %v", p.cn.open)
	}
	p.ResetCouncil()
	frame(in1)
	if p.cn.open["q"] || p.cn.open[k1] {
		t.Fatalf("reopening dropped tab w1 still had open state: %v", p.cn.open)
	}

	// Closing the active tab clears its current state too.
	p.cn.more["q"].Click()
	frame(in1)
	if !p.cn.open["q"] {
		t.Fatalf("w1 question did not reopen")
	}
	p.DropCouncilTab("w1")
	if p.cn.ws != "" || len(p.cn.open) != 0 {
		t.Fatalf("DropCouncilTab(active w1) left ws=%q open=%v", p.cn.ws, p.cn.open)
	}

	// Closing a finished council board stays closed for that tab across a tab switch,
	// without hiding another tab's council, and resets when a newer council arrives.
	cDone1 := shotVerdictMock()
	cDone1.Started = shotNow.Add(-200 * time.Second)
	cDone2 := shotVerdictMock()
	cDone2.Started = shotNow.Add(-100 * time.Second)
	inDone1 := Input{WorkspaceID: "w1", Now: shotNow, Pane: pane, Council: cDone1, Convene: shotConvene()}
	inDone2 := Input{WorkspaceID: "w2", Now: shotNow, Pane: pane, Council: cDone2, Convene: shotConvene()}
	frame(inDone1)
	if p.councilStage(&inDone1) != stageVerdict {
		t.Fatalf("w1 before Close = %d, want stageVerdict", p.councilStage(&inDone1))
	}
	p.cn.closeB.Click()
	frame(inDone1)
	if p.councilStage(&inDone1) != stageConvene {
		t.Fatalf("w1 after Close = %d, want stageConvene", p.councilStage(&inDone1))
	}
	p.ResetCouncil()
	frame(inDone2)
	if p.councilStage(&inDone2) != stageVerdict {
		t.Fatalf("w2 affected by w1 Close: stage=%d, want stageVerdict", p.councilStage(&inDone2))
	}
	p.ResetCouncil()
	frame(inDone1)
	if p.councilStage(&inDone1) != stageConvene {
		t.Fatalf("w1 dismissed board returned after tab switch: stage=%d, want stageConvene", p.councilStage(&inDone1))
	}
	// A newer council on w1 clears the dismissed flag and shows the new board.
	cNew1 := shotVerdictMock()
	cNew1.Started = shotNow.Add(-50 * time.Second)
	inNew1 := Input{WorkspaceID: "w1", Now: shotNow, Pane: pane, Council: cNew1, Convene: shotConvene()}
	frame(inNew1)
	if p.councilStage(&inNew1) != stageVerdict {
		t.Fatalf("w1 newer council stayed hidden: stage=%d, want stageVerdict", p.councilStage(&inNew1))
	}
}

// A sitting council footer shows Stop; stopped and finished councils show Close
// and clicking Close returns to a blank Convene form.
func TestCouncilFooterCloseAndStop(t *testing.T) {
	if got := councilFootLeftLabel(shotSitting()); got != "Stop" {
		t.Fatalf("sitting footer left = %q, want Stop", got)
	}
	for name, c := range map[string]*Council{
		"stopped":      shotStopped(),
		"done":         shotDone(),
		"chair-failed": shotChairFailed(),
	} {
		if got := councilFootLeftLabel(c); got != "Close" {
			t.Errorf("%s footer left = %q, want Close", name, got)
		}
		th := theme.Dark()
		var p Panel
		var r input.Router
		var ops op.Ops
		p.SetView(ViewCouncil)
		in := Input{WorkspaceID: "w-" + name, Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Council: c, Convene: shotConvene()}
		frame := func() {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
			p.Layout(gtx, th, in)
			r.Frame(&ops)
		}
		frame()
		if p.councilStage(&in) == stageConvene {
			t.Fatalf("%s started in stageConvene", name)
		}
		p.cn.closeB.Click()
		frame()
		if p.councilStage(&in) != stageConvene {
			t.Fatalf("%s Close click did not return to Convene: stage=%d", name, p.councilStage(&in))
		}
		if p.cn.q.Text() != "" {
			t.Fatalf("%s Close click left question %q, want empty", name, p.cn.q.Text())
		}
	}
}
