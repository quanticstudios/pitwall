package app

import (
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestCouncilHelpers(t *testing.T) {
	for reply, want := range map[string]string{
		"I fixed it. Should due retries queue in Postgres, or in a Redis stream? Tell me.": "Should due retries queue in Postgres, or in a Redis stream?",
		"Done.\n\n**Which one do you want?**":                                              "Which one do you want?",
		"All tests pass.":                                                                  "",
	} {
		if got := lastQuestion(reply); got != want {
			t.Errorf("lastQuestion(%q) = %q, want %q", reply, got, want)
		}
	}

	turn := flow.Turn{Calls: []flow.Call{{Tool: "Edit", Arg: "a.go"}, {Tool: "Bash", Arg: "go test"}, {Tool: "Write", Arg: "b.go"}, {Tool: "Edit", Arg: "a.go"}}}
	if got := editedFiles(turn); !slices.Equal(got, []string{"a.go", "b.go"}) {
		t.Errorf("editedFiles = %v", got)
	}

	now := time.Now()
	limits := []flow.Limit{
		{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Minutes: 300, Used: 90}, {Minutes: 10080, Used: 58.4}}},
		{Provider: model.ProviderCodex, Name: "spark", Windows: []flow.Window{{Minutes: 10080, Used: 99}}},
	}
	if w, peak := seatUsage(limits, model.ProviderCodex); w != 58 || peak != 90 {
		t.Errorf("seatUsage codex = %d, %v", w, peak)
	}
	if w, _ := seatUsage(limits, model.ProviderClaude); w != -1 {
		t.Errorf("seatUsage with no limit = %d, want -1", w)
	}

	c := &model.Council{Rounds: 2, Phase: model.CouncilAnswers, Seats: []model.CouncilSeat{
		{Name: "Fable", State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 1}}},
		{Name: "Astra", State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1}}},
	}}
	if got := councilNotice(c); got != "The council is sitting, round 1 of 2: Fable answered, Astra writing." {
		t.Errorf("sitting notice %q", got)
	}
	c.Phase, c.Verdict = model.CouncilDone, &model.CouncilVerdict{}
	if got := councilNotice(c); got != "The council's verdict is ready to send." {
		t.Errorf("verdict notice %q", got)
	}
	if councilNotice(nil) != "" || joinAnd([]string{"a", "b", "c"}) != "a, b and c" {
		t.Error("no council or joinAnd")
	}
}
