package panel

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

var shotNow = time.Date(2026, 12, 8, 16, 22, 0, 0, time.UTC)

func shotSeats() []CouncilSeat {
	return []CouncilSeat{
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
	return &Council{
		Question: shotQuestion, Seats: shotSeats(), Chair: "Fable", Rounds: 2, Start: at(0),
		Turns: [][]CouncilTurn{
			{
				{Seat: "Fable", Position: "Postgres row", Text: "Keep it on the delivery row.", Start: at(0), End: at(55)},
				{Seat: "Astra", Position: "Redis stream", Text: "A stream redelivers for free.", Start: at(0), End: at(62)},
				{Seat: "Neon", Position: "Postgres row", Text: "Partial index on next_attempt_at.", Start: at(0), End: at(49)},
			},
			{
				{Seat: "Fable", Position: "Postgres row", ReplyTo: []string{"Astra"}, Text: "Six attempts are a few rows a minute.", Start: at(63), End: at(90)},
				{Seat: "Astra", Position: "Postgres row", ReplyTo: []string{"Fable"}, Text: "Fair. Six attempts over 2 h 50 min is a few rows a minute, so a stream's redelivery buys nothing here. I move to the delivery row, with Neon's partial index.", Start: at(63), End: at(94)},
				{Seat: "Neon", ReplyTo: []string{"Fable", "Astra"}, Text: "Agree with both. One addition: wake the worker with NOTIFY on the first attempt only, since later retries are minutes apart", Start: at(63)},
			},
		},
	}
}

func shotDone() *Council {
	c := shotSitting()
	n := &c.Turns[1][2]
	n.Position, n.End = "Postgres row", n.Start.Add(40*time.Second)
	c.End = c.Start.Add(151 * time.Second)
	c.Verdict = &CouncilVerdict{
		Agreed: []string{
			"Keep the queue on the delivery row in Postgres. No second store.",
			"Claim due rows with FOR UPDATE SKIP LOCKED, so two workers never take one delivery.",
			"Add a partial index on next_attempt_at where the status is pending.",
		},
		Splits: []CouncilSplit{{Point: "Wake the worker with LISTEN/NOTIFY", Votes: []CouncilVote{
			{Seat: "Neon", For: true, Why: "first attempt only"},
			{Seat: "Astra", For: true, Why: "cheap to add"},
			{Seat: "Fable", Why: "a 1 s poll is fine here"},
		}}},
		Handoff: "The council agreed on 3 points and split on 1. Check each point against deliver.ts before you change anything, and say which you drop and why.",
		Sent:    true,
		Tokens:  145_500,
	}
	return c
}

// TestCouncilShots draws the Council tab's three views in the dark and
// light themes into $PITWALL_RENDER_DIR; it skips without it.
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
	views := map[string]*Council{"convene": nil, "deliberate": shotSitting(), "verdict": shotDone()}
	for tn, th := range themes {
		for vn, c := range views {
			in := Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude},
				Council: c, Convene: shotConvene()}
			var p Panel
			p.SetView(ViewCouncil)
			shotPanel(t, &p, th, in, filepath.Join(dir, "council-"+vn+"-"+tn+".png"), image.Pt(432, 760), 2)
		}
	}
}

// shotPanel draws p at scale into a PNG at path.
func shotPanel(t *testing.T, p *Panel, th *theme.Theme, in Input, path string, dp image.Point, scale float32) {
	t.Helper()
	size := image.Pt(int(float32(dp.X)*scale), int(float32(dp.Y)*scale))
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var ops op.Ops
	for range 3 {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(size), Now: shotNow}
		p.Layout(gtx, th, in)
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
