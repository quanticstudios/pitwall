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
		in      Input
	}
	cases := []shotCase{
		{name: "timeline", view: ViewTimeline, in: Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Feed: feed, Convene: shotConvene()}},
		{name: "convene", view: ViewTimeline, clickCn: true, in: Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Convene: shotConvene()}},
		{name: "convene-noseats", view: ViewCouncil, in: Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Convene: noSeats}},
		{name: "convene-nohooks", view: ViewCouncil, in: Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Convene: noHooks}},
		{name: "deliberate", view: ViewCouncil, in: Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Council: shotSitting(), Convene: shotConvene(), CouncilLive: shotLive()}},
		{name: "verdict", view: ViewCouncil, in: Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Council: shotDone(), Convene: shotConvene(), CouncilLive: shotLive()}},
	}
	for tn, th := range themes {
		for _, sc := range cases {
			var p Panel
			p.SetView(sc.view)
			shotPanel(t, &p, th, sc.in, sc.clickCn, filepath.Join(dir, "council-"+sc.name+"-"+tn+".png"), image.Pt(432, 760), 2)
		}
	}
}

// shotPanel draws p at scale into a PNG at path.
func shotPanel(t *testing.T, p *Panel, th *theme.Theme, in Input, clickCouncil bool, path string, dp image.Point, scale float32) {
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
