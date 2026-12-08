package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/gitstat"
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

	if got := lastQuestion("Done. Should we change config.go? Say."); got != "Should we change config.go?" {
		t.Errorf("a file name split the question: %q", got)
	}

	// A call names a base name: it takes the one changed file of that name,
	// and none for a name two changed files share.
	turn := flow.Turn{Calls: []flow.Call{{Tool: "Edit", Arg: "a.go"}, {Tool: "Bash", Arg: "go test"}, {Tool: "Write", Arg: "b.go"}, {Tool: "Edit", Arg: "a.go"}, {Tool: "Edit", Arg: "c.go"}}}
	changed := []gitstat.FileStat{{Path: "internal/x/a.go"}, {Path: "b.go"}, {Path: "p/c.go"}, {Path: "q/c.go"}}
	if got := editedFiles(turn, changed); !slices.Equal(got, []string{"internal/x/a.go", "b.go"}) {
		t.Errorf("editedFiles = %v", got)
	}

	now := time.Now()
	limits := []flow.Limit{
		{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Minutes: 300, Used: 90}, {Minutes: 10080, Used: 58.4}}},
		{Provider: model.ProviderCodex, Name: "spark", Windows: []flow.Window{{Minutes: 10080, Used: 99}}},
	}
	if w, peak := seatUsage(limits, model.ProviderCodex, now); w != 58 || peak != 90 {
		t.Errorf("seatUsage codex = %d, %v", w, peak)
	}
	limits[0].Windows[0].Resets = now.Add(-time.Minute) // the 5 h window reset: no reading of the new one
	if _, peak := seatUsage(limits, model.ProviderCodex, now); peak != 58.4 {
		t.Errorf("an expired window still counts: peak %v", peak)
	}
	if w, _ := seatUsage(limits, model.ProviderClaude, now); w != -1 {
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

// A council seat's pane is no part of its tab: tab search doesn't read its
// prompt and its activity doesn't make the tab recently used.
func TestCouncilSeatsLeaveTab(t *testing.T) {
	old, now := time.Now().Add(-time.Hour), time.Now()
	w := model.Workspace{ID: "w", UpdatedAt: old, Council: &model.Council{Seats: []model.CouncilSeat{{Name: "Sage", Pane: "seat"}}}}
	st := &model.State{
		Workspaces: []model.Workspace{w},
		Panes:      []model.Pane{{ID: "main", WorkspaceID: "w", Prompt: "fix retries"}, {ID: "seat", WorkspaceID: "w", Prompt: "council brief"}},
		Activities: []model.Activity{{PaneID: "seat", WorkspaceID: "w", UpdatedAt: now}},
	}
	if _, rest := tabText(st, w); !strings.Contains(rest, "fix retries") || strings.Contains(rest, "council brief") {
		t.Errorf("tab search text %q", rest)
	}
	if got := tabUsed(st, w); !got.Equal(old) {
		t.Errorf("a seat's activity made the tab used at %v", got)
	}
}
