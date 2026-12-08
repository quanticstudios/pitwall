package panel

import (
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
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
	if got, want := agreeLine(rs), "2 of 3 after round 1. 2 of 3 so far in round 2, one seat still writing."; got != want {
		t.Fatalf("agreeLine %q, want %q", got, want)
	}
	if got := councilStatus(c); got != "Round 2 of 2, rebuttals" {
		t.Fatalf("status %q", got)
	}
	if got := peekTarget(c); got != "s3" {
		t.Fatalf("peek %q", got)
	}
	d := shotDone()
	if got := peekTarget(d); got != "s1" {
		t.Fatalf("peek when all are done %q", got)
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
	c.Phase = model.CouncilChairing
	if got := councilStatus(c); got != "Fable is writing the verdict" {
		t.Fatalf("status while chairing %q", got)
	}
	c.Phase, c.Errors = model.CouncilFailed, []string{"Astra's pane exited"}
	if got := councilStatus(c); got != "Failed: Astra's pane exited" {
		t.Fatalf("failed status %q", got)
	}
}

// Council is a tab while the view is open or a council has sat, with a
// live dot while it sits; a shell's tab has none.
func TestCouncilTab(t *testing.T) {
	in := &Input{Pane: &model.Pane{Provider: model.ProviderClaude}}
	if tabs := councilTabs(in, false); len(tabs) != 0 {
		t.Fatalf("Council without a council or the view open: %+v", tabs)
	}
	tabs := councilTabs(in, true)
	if len(tabs) != 1 || tabs[0].view != ViewCouncil || tabs[0].live {
		t.Fatalf("tabs %+v", tabs)
	}
	in.Council = shotSitting()
	if tabs := councilTabs(in, false); len(tabs) != 1 || !tabs[0].live {
		t.Fatal("no live dot while the council sits")
	}
	in.Council.Phase = model.CouncilDone
	if tabs := councilTabs(in, false); tabs[0].live {
		t.Fatal("live dot after the council rose")
	}
	shell := &Input{Pane: &model.Pane{}}
	for _, tb := range councilTabs(shell, true) {
		if tb.view == ViewCouncil {
			t.Fatal("Council on a shell's tab")
		}
	}
}
