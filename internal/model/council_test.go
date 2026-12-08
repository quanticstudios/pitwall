package model

import (
	"strings"
	"testing"
)

// Handoff is the note line, then the chair's reply as it wrote it.
func TestCouncilHandoff(t *testing.T) {
	c := Council{Seats: []CouncilSeat{{Name: "Fable", State: SeatDone}, {Name: "Astra", State: SeatFailed}, {Name: "Neon", State: SeatSatOut}}}
	if got := c.Handoff(); got != "" {
		t.Errorf("no verdict: %q", got)
	}
	c.Verdict = &CouncilVerdict{Agreed: []string{"a", "b", "c"}, Splits: []CouncilSplit{{Point: "d"}}, Raw: "Agreed:\n- a", Parsed: true}
	want := "The council (Fable and Astra) agreed on 3 points and split on 1. Check each point against the code before you change anything, and say which you drop and why.\n\nAgreed:\n- a"
	if got := c.Handoff(); got != want {
		t.Errorf("handoff %q, want %q", got, want)
	}
	c.Verdict = &CouncilVerdict{Agreed: []string{"a"}, Parsed: true}
	if got := c.Handoff(); !strings.HasPrefix(got, "The council (Fable and Astra) agreed on 1 point and split on 0.") {
		t.Errorf("one point: %q", got)
	}
	c.Verdict = &CouncilVerdict{Raw: "prose"}
	if got := c.Handoff(); !strings.HasPrefix(got, "The council (Fable and Astra) gave this verdict.") || !strings.HasSuffix(got, "\n\nprose") {
		t.Errorf("unparsed: %q", got)
	}
}
