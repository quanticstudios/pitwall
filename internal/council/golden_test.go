package council

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// TestCouncilGolden freezes the three-seat council from before Parliament:
// its files, its steps and the verdict its agent gets. Parliament is a mode
// of the same record, so a change here is a change to Council.
func TestCouncilGolden(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	c := &model.Council{Pane: "a", Question: "Postgres or Redis?", Context: model.CouncilContext{Diff: true, Files: []string{"queue.go"}},
		Chair: "Opus", Rounds: 2, Phase: model.CouncilAnswers, Started: t0}
	for _, n := range []string{"Opus", "Sol", "Neon"} {
		c.Seats = append(c.Seats, model.CouncilSeat{Name: n, Pane: "p-" + n, State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: t0}}})
	}
	var b strings.Builder
	show := func(what, text string) { fmt.Fprintf(&b, "=== %s\n%s\n", what, text) }
	show("brief", Brief(BriefInput{Question: c.Question, Context: c.Context, Seats: names(c.Seats, false)}))
	end := func(seat, reply string) {
		show("step after "+seat, fmt.Sprintf("%s, phase %s", TurnEnded(c, "p-"+seat, reply, t0.Add(time.Minute)), c.Phase))
	}
	end("Opus", "Row.\nPosition: Postgres row")
	end("Neon", "Stream.\nPosition: Redis stream")
	end("Sol", "Row, tested.\nPosition: Postgres row")
	show("round 2", RebuttalBrief(*c))
	end("Sol", "Replying to: Neon\nNo.\nPosition: Postgres row")
	end("Opus", "Replying to: Neon\nSame.\nPosition: Postgres row")
	end("Neon", "Replying to: Opus, Sol\nMoved.\nPosition: Postgres row")
	show("chair", ChairBrief(*c))
	end("Opus", "Agreed:\n- Keep the row.\nSplit: Add a stream later\n- Neon: for. Fan-out.\n- Sol: against. No need yet.\nNext: write the worker.")
	show("handoff", c.Handoff())

	const file = "testdata/council.golden"
	if *update {
		if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("the council changed; run with -update if you meant it\n%s", got)
	}
}
