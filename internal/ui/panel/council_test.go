package panel

import (
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

// The leading position is the one most seats hold; a seat that changed
// it since the last round moved; the foot counts each round's holders
// and the seats still writing.
func TestCouncilPositions(t *testing.T) {
	c := shotSitting()
	if got := leading(c.Turns[0]); got != "Postgres row" {
		t.Fatalf("leading %q", got)
	}
	if !moved(c, 1, "Astra") || moved(c, 1, "Fable") || moved(c, 1, "Neon") || moved(c, 0, "Astra") {
		t.Fatal("moved")
	}
	if got, want := agreeLine(c), "2 of 3 after round 1. 2 of 3 so far in round 2, one seat still writing."; got != want {
		t.Fatalf("agreeLine %q, want %q", got, want)
	}
	if got := councilStatus(c); got != "Round 2 of 2, rebuttals" {
		t.Fatalf("status %q", got)
	}
	if got := peekTarget(c); got != "Neon" {
		t.Fatalf("peek %q", got)
	}
	d := shotDone()
	d.End = d.End.AddDate(0, 0, 0)
	if got := peekTarget(d); got != "Fable" {
		t.Fatalf("peek when all are done %q", got)
	}
	s := shotSitting()
	s.Turns[1][2].End = s.Turns[1][2].Start.Add(1)
	if got := councilStatus(s); got != "Fable is writing the verdict" {
		t.Fatalf("status after the last round %q", got)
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
	in.Council.End = shotNow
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
