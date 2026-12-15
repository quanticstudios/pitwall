package panel

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

var shotNow = time.Date(2026, 12, 8, 16, 22, 0, 0, time.UTC)

func shotSeats() []SeatInfo {
	return []SeatInfo{
		{Name: "Fable", Provider: model.ProviderClaude, Summary: "Claude Code, fable-5-2, high", Limit: 34},
		{Name: "Astra", Provider: model.ProviderCodex, Summary: "Codex, gpt-6-astra, high", Limit: 58},
		{Name: "Neon", Provider: model.ProviderAntigravity, Summary: "Antigravity, Gemini 4 Neon, high", Limit: 81},
	}
}

const shotQuestion = "Should due retries queue in Postgres on the delivery row, or in a Redis stream?"

const shotLongQuestion = "Should due retries queue in Postgres on the delivery row, or in a Redis stream?\nWe send about 40k webhooks a day and retry six times over 2 h 50 min with backoff. The worker pool scales to four replicas, and Redis is already deployed for sessions. Losing a retry when a worker dies matters most; keeping the deploy simple comes second."

const shotVerdictMD = "Queue retries on the delivery row. All three seats agree after round 2; Sol moved from a Redis stream.\n\n## Points\n\n- Add `next_attempt_at` and `attempts` to the delivery row, with a partial index.\n- Workers take due rows with `SKIP LOCKED`.\n- `NOTIFY` wakes a worker on the first attempt only.\n\n## Check against the code\n\n- `src/deliver.ts` writes the row and the retry in one transaction."

func shotBoardBase(elSec int) *Council {
	start := shotNow.Add(-time.Duration(elSec) * time.Second)
	return &Council{
		Pane: "p", Question: shotLongQuestion, Chair: "Fable", Rounds: 2, Phase: model.CouncilAnswers, Started: start,
		Seats: []model.CouncilSeat{
			{Name: "Fable", Model: "fable-5-2", Effort: "high", Provider: model.ProviderClaude, Pane: "s1", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: start}}},
			{Name: "Sol", Model: "gpt-6-sol", Effort: "high", Provider: model.ProviderCodex, Pane: "s2", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: start}}},
			{Name: "Neon", Model: "Gemini 4 Neon", Effort: "high", Provider: model.ProviderAntigravity, Pane: "s3", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: start}}},
		},
	}
}

func shotFirstPosition() (*Council, map[string]string) {
	c := shotBoardBase(66)
	at := func(s int) time.Time { return c.Started.Add(time.Duration(s) * time.Second) }
	c.Seats[0].State = model.SeatDone
	c.Seats[0].Turns[0].Position = "Postgres row"
	c.Seats[0].Turns[0].Ended = at(62)
	c.Seats[0].Turns[0].Text = "## Postgres row\n\nPut `next_attempt_at` and `attempts` on the delivery row, with a partial index on `next_attempt_at` where status is retrying."
	live := map[string]string{
		"Sol":  "A consumer group gives redelivery through XAUTOCLAIM and keeps polling off the",
		"Neon": "The volume is small, and keeping retries next to the delivery avoids a dual write.",
	}
	return c, live
}

func shotRebuttalsMock() (*Council, map[string]string) {
	c := shotBoardBase(118)
	at := func(s int) time.Time { return c.Started.Add(time.Duration(s) * time.Second) }
	c.Phase = model.CouncilRebuttals
	c.Seats[0].State = model.SeatDone
	c.Seats[0].Turns = []model.CouncilTurn{
		{Round: 1, Position: "Postgres row", Started: at(0), Ended: at(62), Text: "Put `next_attempt_at` and `attempts` on the delivery row, with a partial index."},
		{Round: 2, Position: "Postgres row", RepliesTo: []string{"Sol"}, Started: at(82), Ended: at(109), Text: "A worker that dies mid-attempt needs its row back. **SKIP LOCKED covers it**."},
	}
	c.Seats[1].State = model.SeatDone
	c.Seats[1].Turns = []model.CouncilTurn{
		{Round: 1, Position: "Redis stream", Started: at(0), Ended: at(80), Text: "A consumer group gives redelivery through `XAUTOCLAIM` and keeps polling off the primary."},
		{Round: 2, Position: "Postgres row", RepliesTo: []string{"Fable"}, Started: at(82), Ended: at(113), Text: "Six attempts over 2 h 50 min is a few rows a minute, so a stream's redelivery buys nothing here. I take the delivery row, with Neon's partial index."},
	}
	c.Seats[2].State = model.SeatWriting
	c.Seats[2].Turns = []model.CouncilTurn{
		{Round: 1, Position: "Postgres row", Started: at(0), Ended: at(72), Text: "The volume is small, and keeping retries next to the delivery avoids a dual write."},
		{Round: 2, RepliesTo: []string{"Fable", "Sol"}, Started: at(82)},
	}
	live := map[string]string{
		"Neon": "The delivery row wins on volume and on the dual write. Wake the worker with NOTIFY on the first attempt",
	}
	return c, live
}

func shotChairWriting() (*Council, map[string]string) {
	c, _ := shotRebuttalsMock()
	c.Started = shotNow.Add(-150 * time.Second)
	at := func(s int) time.Time { return c.Started.Add(time.Duration(s) * time.Second) }
	c.Phase = model.CouncilChairing
	c.Seats[0].Turns[0].Started, c.Seats[0].Turns[0].Ended = at(0), at(62)
	c.Seats[0].Turns[1].Started, c.Seats[0].Turns[1].Ended = at(82), at(109)
	c.Seats[0].Turns = append(c.Seats[0].Turns, model.CouncilTurn{Round: 3, Started: at(128)})
	c.Seats[0].State = model.SeatWriting
	c.Seats[1].Turns[0].Started, c.Seats[1].Turns[0].Ended = at(0), at(80)
	c.Seats[1].Turns[1].Started, c.Seats[1].Turns[1].Ended = at(82), at(113)
	c.Seats[2].State = model.SeatDone
	c.Seats[2].Turns[0].Started, c.Seats[2].Turns[0].Ended = at(0), at(72)
	c.Seats[2].Turns[1].Started, c.Seats[2].Turns[1].Ended = at(82), at(126)
	c.Seats[2].Turns[1].Position = "Postgres row"
	c.Seats[2].Turns[1].Text = "The delivery row wins on volume and on the dual write. Wake the worker with `NOTIFY` on the **first attempt only**."
	live := map[string]string{
		"Fable": "Queue retries on the delivery row. All three seats agree",
	}
	return c, live
}

func shotVerdictMock() *Council {
	c, _ := shotChairWriting()
	c.Started = shotNow.Add(-175 * time.Second)
	at := func(s int) time.Time { return c.Started.Add(time.Duration(s) * time.Second) }
	c.Phase = model.CouncilDone
	c.Ended = at(175)
	c.SentAt = at(170)
	c.Seats[0].State = model.SeatDone
	c.Seats[0].Turns[0].Started, c.Seats[0].Turns[0].Ended = at(0), at(62)
	c.Seats[0].Turns[1].Started, c.Seats[0].Turns[1].Ended = at(82), at(109)
	c.Seats[0].Turns[2].Started, c.Seats[0].Turns[2].Ended = at(128), at(170)
	c.Seats[1].Turns[0].Started, c.Seats[1].Turns[0].Ended = at(0), at(80)
	c.Seats[1].Turns[1].Started, c.Seats[1].Turns[1].Ended = at(82), at(113)
	c.Seats[2].Turns[0].Started, c.Seats[2].Turns[0].Ended = at(0), at(72)
	c.Seats[2].Turns[1].Started, c.Seats[2].Turns[1].Ended = at(82), at(126)
	c.Verdict = &model.CouncilVerdict{
		Chair: "Fable", Parsed: true, Raw: shotVerdictMD,
		Agreed: []string{
			"Add `next_attempt_at` and `attempts` to the delivery row, with a partial index.",
			"Workers take due rows with `SKIP LOCKED`.",
			"`NOTIFY` wakes a worker on the first attempt only.",
		},
		Next: "`src/deliver.ts` writes the row and the retry in one transaction.",
	}
	return c
}

func shotSatOut() (*Council, map[string]string) {
	c := shotBoardBase(40)
	c.Seats[1].State = model.SeatSatOut
	c.Seats[1].Pane = ""
	c.Seats[1].Reason = "weekly usage 91%, over the 85% line"
	c.Seats[1].Turns = nil
	return c, map[string]string{"Fable": "Put"}
}

func shotFailed() (*Council, map[string]string) {
	c := shotBoardBase(60)
	c.Seats[2].State = model.SeatFailed
	c.Seats[2].FailCause = model.FailPaneExited
	c.Seats[2].Reason = "Pane exited"
	return c, map[string]string{
		"Fable": "Put next_attempt_at and attempts on the delivery row, with a partial index",
		"Sol":   "A consumer group gives redelivery through XAUTOCLAIM",
	}
}

func shotVerdictHeld() *Council {
	c := shotVerdictMock()
	c.Hold = true
	c.SentAt = time.Time{}
	return c
}

func shotChairFailed() *Council {
	c, _ := shotChairWriting()
	c.Started = shotNow.Add(-160 * time.Second)
	at := func(s int) time.Time { return c.Started.Add(time.Duration(s) * time.Second) }
	c.Phase = model.CouncilFailed
	c.Ended = at(160)
	c.Seats[0].State = model.SeatFailed
	c.Seats[0].FailCause = model.FailPaneExited
	c.Seats[0].Reason = "Pane exited"
	c.Seats[0].Turns[0].Started, c.Seats[0].Turns[0].Ended = at(0), at(62)
	c.Seats[0].Turns[1].Started, c.Seats[0].Turns[1].Ended = at(82), at(109)
	c.Seats[0].Turns[2].Started, c.Seats[0].Turns[2].Ended = at(128), time.Time{}
	c.Seats[1].Turns[0].Started, c.Seats[1].Turns[0].Ended = at(0), at(80)
	c.Seats[1].Turns[1].Started, c.Seats[1].Turns[1].Ended = at(82), at(113)
	c.Seats[2].Turns[0].Started, c.Seats[2].Turns[0].Ended = at(0), at(72)
	c.Seats[2].Turns[1].Started, c.Seats[2].Turns[1].Ended = at(82), at(126)
	return c
}

func shotStopped() *Council {
	c := shotBoardBase(80)
	at := func(s int) time.Time { return c.Started.Add(time.Duration(s) * time.Second) }
	c.Phase = model.CouncilStopped
	c.Ended = at(70)
	c.Seats[0].State = model.SeatDone
	c.Seats[0].Turns[0].Position = "Postgres row"
	c.Seats[0].Turns[0].Ended = at(62)
	c.Seats[0].Turns[0].Text = "Put `next_attempt_at` and `attempts` on the delivery row, with a partial index."
	for i := range c.Seats {
		c.Seats[i].Pane = ""
	}
	return c
}

func shotStoppedAfterFail() *Council {
	c := shotStopped()
	at := func(s int) time.Time { return c.Started.Add(time.Duration(s) * time.Second) }
	c.Seats[1].State = model.SeatFailed
	c.Seats[1].FailCause = model.FailPaneExited
	c.Seats[1].Reason = "Pane exited"
	c.Seats[1].Turns[0].Position = "Redis stream"
	c.Seats[1].Turns[0].Ended = at(58)
	c.Seats[1].Turns[0].Text = "A consumer group gives redelivery through `XAUTOCLAIM`."
	return c
}

func shotFencedCodeReply() *Council {
	c, _ := shotRebuttalsMock()
	c.Seats[1].Turns[1].Text = "Keep the header pinned with CSS:\n\n```css\n.header {\n  position: sticky;\n  top: 0;\n}\n```\n\nPosition: Postgres row"
	return c
}

func shotFourSeats() (*Council, map[string]string) {
	c, live := shotFirstPosition()
	c.Started = shotNow.Add(-70 * time.Second)
	at := func(s int) time.Time { return c.Started.Add(time.Duration(s) * time.Second) }
	c.Seats[0].Turns[0].Started, c.Seats[0].Turns[0].Ended = at(0), at(62)
	c.Seats[1].Turns[0].Started = at(0)
	c.Seats[2].Turns[0].Started = at(0)
	c.Seats = append(c.Seats, model.CouncilSeat{
		Name: "Opus", Model: "opus-4-6", Effort: "high", Provider: model.ProviderClaude, Pane: "s4", State: model.SeatWriting,
		Turns: []model.CouncilTurn{{Round: 1, Started: at(0)}},
	})
	live["Opus"] = "Four replicas polling with SKIP LOCKED never take the same row, so the pool"
	return c, live
}

func shotConvene() Convene {
	return Convene{
		Question: shotQuestion, From: "Claude's last reply", Agent: "Claude", Rounds: 2, Seats: shotSeats(),
		Context: []CouncilChip{
			{Key: "chat", Label: "This chat since 16:02"},
			{Key: "diff", Label: "Branch diff", Add: 11, Del: 4},
			{Key: "file:deliver.ts", Label: "deliver.ts", Mono: true},
		},
	}
}

// shotSitting is a council in round 2: Astra moved, Neon still writing.
func shotSitting() *Council {
	at := func(s int) time.Time { return shotNow.Add(time.Duration(s-108) * time.Second) }
	turn := func(r int, pos, text string, from, to int, replies ...string) model.CouncilTurn {
		t := model.CouncilTurn{Round: r, Position: pos, Text: text, RepliesTo: replies, Started: at(from), Tokens: 16_000}
		if to > 0 {
			t.Ended = at(to)
		}
		return t
	}
	return &Council{
		Pane: "p", Question: shotQuestion, Chair: "Fable", Rounds: 2, Phase: model.CouncilRebuttals, Started: at(0),
		Seats: []model.CouncilSeat{
			{Name: "Fable", Model: "fable-5-2", Effort: "high", Provider: model.ProviderClaude, Pane: "s1", State: model.SeatDone, Turns: []model.CouncilTurn{
				turn(1, "Postgres row", "Keep it on the delivery row.", 0, 55),
				turn(2, "Postgres row", "Six attempts are a few rows a minute.", 63, 90, "Astra")}},
			{Name: "Astra", Model: "gpt-6-astra", Effort: "high", Provider: model.ProviderCodex, Pane: "s2", State: model.SeatDone, Turns: []model.CouncilTurn{
				turn(1, "Redis stream", "A stream redelivers for free.", 0, 62),
				turn(2, "Postgres row", "Fair. Six attempts over 2 h 50 min is a few rows a minute, so a stream's redelivery buys nothing here. I move to the delivery row, with Neon's partial index.", 63, 94, "Fable")}},
			{Name: "Neon", Model: "Gemini 4 Neon", Effort: "high", Provider: model.ProviderAntigravity, Pane: "s3", State: model.SeatWriting, Turns: []model.CouncilTurn{
				turn(1, "Postgres row", "Partial index on next_attempt_at.", 0, 49),
				turn(2, "", "", 63, 0, "Fable", "Astra")}},
		},
	}
}

func shotLive() map[string]string {
	return map[string]string{"Neon": "Agree with both. One addition: wake the worker with NOTIFY on the first attempt only, since later retries are minutes apart"}
}

func shotDone() *Council {
	c := shotSitting()
	n := &c.Seats[2]
	n.State = model.SeatDone
	n.Turns[1].Position, n.Turns[1].Text, n.Turns[1].Ended = "Postgres row", "Agree with both.", n.Turns[1].Started.Add(40*time.Second)
	c.Seats[0].Turns = append(c.Seats[0].Turns, model.CouncilTurn{Round: 3, Started: c.Started.Add(135 * time.Second), Ended: c.Started.Add(151 * time.Second), Tokens: 1500})
	c.Phase, c.Ended, c.SentAt = model.CouncilDone, c.Started.Add(151*time.Second), c.Started.Add(151*time.Second)
	c.Verdict = &model.CouncilVerdict{
		Chair: "Fable", Parsed: true,
		Agreed: []string{
			"Keep the queue on the delivery row in Postgres. No second store.",
			"Claim due rows with FOR UPDATE SKIP LOCKED, so two workers never take one delivery.",
			"Add a partial index on next_attempt_at where the status is pending.",
		},
		Splits: []model.CouncilSplit{{Point: "Wake the worker with LISTEN/NOTIFY", Votes: []model.CouncilVote{
			{Seat: "Neon", For: true, Reason: "first attempt only"},
			{Seat: "Astra", For: true, Reason: "cheap to add"},
			{Seat: "Fable", Reason: "a 1 s poll is fine here"},
		}}},
		Next: "Check each point against deliver.ts before you change anything, and say which you drop and why.",
		Raw:  "Agreed: keep the queue on the delivery row in Postgres, claim due rows with FOR UPDATE SKIP LOCKED, add a partial index on next_attempt_at.\nSplit: wake the worker with LISTEN/NOTIFY. Neon and Astra for, Fable against.\nNext: check each point against deliver.ts first.",
	}
	return c
}

// TestCouncilShots draws the Council tab's views (including Timeline with
// Council always listed, ready Convene, and blocked Convene states) in dark
// and light themes into $PITWALL_RENDER_DIR; it skips without it.
func TestCouncilShots(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	themes := map[string]*theme.Theme{"dark": theme.Dark()}
	if lc, ok := config.Builtin("aide-light"); ok {
		lt, err := theme.New(lc, config.Font{})
		if err != nil {
			t.Fatal(err)
		}
		themes["light"] = lt
	}
	noSeats := shotConvene()
	noSeats.Seats = nil
	noSeats.Blocked = "no seats set"
	noHooks := shotConvene()
	noHooks.Blocked = "no hooks"
	feed := &flow.Feed{
		Provider: model.ProviderClaude,
		Turns: []flow.Turn{{
			Prompt: "Should due retries queue in Postgres on the delivery row, or in a Redis stream?",
			Start:  shotNow.Add(-4 * time.Minute),
			Calls:  []flow.Call{{Time: shotNow.Add(-3 * time.Minute), Tool: "Read", Arg: "deliver.ts"}},
		}},
	}
	type shotCase struct {
		name    string
		view    View
		clickCn bool
		open    []string
		width   int
		in      Input
	}
	firstPos, firstLive := shotFirstPosition()
	rebutC, rebutLive := shotRebuttalsMock()
	chairC, chairLive := shotChairWriting()
	satC, satLive := shotSatOut()
	failC, failLive := shotFailed()
	fourC, fourLive := shotFourSeats()
	readCalls := map[string]flow.Call{
		"Fable": {Tool: "Read", Arg: "db/schema.sql", Running: true},
		"Sol":   {Tool: "Read", Arg: "src/queue/redis.ts", Running: true},
	}
	pane := &model.Pane{ID: "p", Provider: model.ProviderClaude}
	cv := shotConvene()
	cases := []shotCase{
		{name: "timeline", view: ViewTimeline, in: Input{Now: shotNow, Pane: pane, Feed: feed, Convene: cv}},
		{name: "convene", view: ViewTimeline, clickCn: true, in: Input{Now: shotNow, Pane: pane, Convene: cv}},
		{name: "convene-noseats", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Convene: noSeats}},
		{name: "convene-nohooks", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Convene: noHooks}},
		// All 13 board-first states from the approved mock (plus opened markdown verdict).
		{name: "01-starting", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: shotBoardBase(3), Convene: cv}},
		{name: "02-reading-thinking", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: shotBoardBase(16), Convene: cv, CouncilCalls: readCalls}},
		{name: "03-first-position", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: firstPos, Convene: cv, CouncilLive: firstLive}},
		{name: "04-rebuttals", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: rebutC, Convene: cv, CouncilLive: rebutLive}},
		{name: "05-chair-writing", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: chairC, Convene: cv, CouncilLive: chairLive}},
		{name: "06-verdict-queued", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: shotVerdictMock(), Convene: cv}},
		{name: "06b-verdict-open", view: ViewCouncil, open: []string{"V"}, in: Input{Now: shotNow, Pane: pane, Council: shotVerdictMock(), Convene: cv}},
		{name: "07-verdict-held", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: shotVerdictHeld(), Convene: cv}},
		{name: "08-sat-out", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: satC, Convene: cv, CouncilLive: satLive}},
		{name: "09-seat-fails", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: failC, Convene: cv, CouncilLive: failLive}},
		{name: "10-chair-fails", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: shotChairFailed(), Convene: cv}},
		{name: "11-stopped", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: shotStopped(), Convene: cv}},
		{name: "11b-stopped-after-fail", view: ViewCouncil, in: Input{Now: shotNow, Pane: pane, Council: shotStoppedAfterFail(), Convene: cv}},
		{name: "12-four-seats", view: ViewCouncil, width: 392, in: Input{Now: shotNow, Pane: pane, Council: fourC, Convene: cv, CouncilLive: fourLive}},
		{name: "13-long-question", view: ViewCouncil, open: []string{"q"}, in: Input{Now: shotNow, Pane: pane, Council: shotBoardBase(16), Convene: cv, CouncilCalls: readCalls}},
		{name: "14-fenced-code-open", view: ViewCouncil, open: []string{seatCellKey("Sol", 1)}, in: Input{Now: shotNow, Pane: pane, Council: shotFencedCodeReply(), Convene: cv}},
	}
	for tn, th := range themes {
		for _, sc := range cases {
			var p Panel
			p.SetView(sc.view)
			w := sc.width
			if w == 0 {
				w = 432
			}
			shotPanel(t, &p, th, sc.in, sc.clickCn, sc.open, filepath.Join(dir, "council-"+sc.name+"-"+tn+".png"), image.Pt(w, 760), 2)
		}
	}
}

// shotPanel draws p at scale into a PNG at path.
func shotPanel(t *testing.T, p *Panel, th *theme.Theme, in Input, clickCouncil bool, openKeys []string, path string, dp image.Point, scale float32) {
	t.Helper()
	size := image.Pt(int(float32(dp.X)*scale), int(float32(dp.Y)*scale))
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	run := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(size), Now: shotNow}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
	}
	run()
	if clickCouncil && p.tabBtn[ViewCouncil] != nil {
		p.tabBtn[ViewCouncil].Click()
	}
	if len(openKeys) > 0 {
		if p.cn.open == nil {
			p.cn.open = map[string]bool{}
		}
		for _, k := range openKeys {
			p.cn.open[k] = true
		}
	}
	for range 3 {
		run()
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
