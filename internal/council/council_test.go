package council

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

var t0 = time.Date(2026, 12, 8, 16, 0, 0, 0, time.UTC)

// The brief holds the question, the picked context and the rules.
func TestBrief(t *testing.T) {
	b := Brief(BriefInput{
		Question:   "Postgres row or Redis stream for retries?",
		Context:    model.CouncilContext{ChatSince: t0, Diff: true, Files: []string{"deliver.ts", "/abs/schema.sql"}},
		Transcript: "/home/u/.claude/projects/x/s.jsonl",
		Base:       "origin/main",
		Seats:      []string{"Fable", "Astra", "Neon"},
	})
	for _, want := range []string{
		"Postgres row or Redis stream for retries?",
		"/home/u/.claude/projects/x/s.jsonl", "2026-12-08 16:00",
		"git diff --merge-base origin/main",
		"- deliver.ts", "- /abs/schema.sql",
		"Change nothing", "Fable, Astra and Neon",
		`End with one line "Position: <a few words naming your answer>".`, "reuse its Position words exactly",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q:\n%s", want, b)
		}
	}
	bare := Brief(BriefInput{Question: "Q?", Seats: []string{"A", "B"}})
	for _, not := range []string{"git diff", "transcript", "## Context"} {
		if strings.Contains(bare, not) {
			t.Errorf("brief without context has %q:\n%s", not, bare)
		}
	}
	// A chat picked with no transcript says so rather than pointing nowhere.
	if b := Brief(BriefInput{Question: "Q?", Context: model.CouncilContext{ChatSince: t0}, Seats: []string{"A", "B"}}); !strings.Contains(b, "no transcript") {
		t.Errorf("chat without a transcript:\n%s", b)
	}
}

func TestParsePosition(t *testing.T) {
	for in, want := range map[string]string{
		"Long answer.\n\nPosition: Postgres row":                                                           "Postgres row",
		"x\n**Position:** keep the delivery row\n":                                                         "keep the delivery row",
		"Position: first\nmore\nposition: second":                                                          "second",
		"- Position: Redis stream.":                                                                        "Redis stream.",
		"No position line here":                                                                            "",
		"The position: of the row matters\nPosition: up":                                                   "up",
		"```css\n.header {\n  position: sticky;\n}\n```":                                                   "",
		"```css\n.header {\n  position: sticky;\n}\n```\nPosition: Sticky header":                          "Sticky header",
		"Position: Postgres row\n```css\n.box {\n  position: relative;\n}\n```":                            "Postgres row",
		"1. Keep the header sticky:\n\n    ```css\n    .header {\n      position: sticky;\n    }\n    ```": "",
		"1. ```css\n   .header {\n     position: sticky;\n   }\n   ```\n\nPosition: Sticky":                "Sticky",
		"10. Keep it:\n    ```css\n    position: sticky;\n    ```":                                         "",
		"> ```css\n> position: sticky;\n> ```":                                                             "",
		"Example:\n\n    .header {\n      position: sticky;\n    }\n\nPosition: Keep header":               "Keep header",
	} {
		if got := ParsePosition(in); got != want {
			t.Errorf("ParsePosition(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseRepliesTo(t *testing.T) {
	others := []string{"Fable", "Neon"}
	if got := ParseRepliesTo("Replying to: fable and Neon\n\nFair.", others); !slices.Equal(got, []string{"Fable", "Neon"}) {
		t.Errorf("both: %q", got)
	}
	if got := ParseRepliesTo("**Replying to:** Fable\nFair.", others); !slices.Equal(got, []string{"Fable"}) {
		t.Errorf("one: %q", got)
	}
	if got := ParseRepliesTo("Fair point.", others); !slices.Equal(got, others) {
		t.Errorf("none named defaults to all others: %q", got)
	}
	if got := ParseRepliesTo("```\nReplying to: Fable\n```\nFair point.", others); !slices.Equal(got, others) {
		t.Errorf("fenced replying-to must be ignored: %q", got)
	}
}

func TestClassifyLinesEmptyFences(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []LineKind
	}{
		{
			name: "empty closed backtick fence",
			src:  "```\n```\nPosition: Postgres row",
			want: []LineKind{LineFence, LineFence, LineProse},
		},
		{
			name: "empty unclosed backtick fence at EOF",
			src:  "Hello\n```",
			want: []LineKind{LineProse, LineFence},
		},
		{
			name: "empty closed fence with info string",
			src:  "```go\n```\nAfter",
			want: []LineKind{LineFence, LineFence, LineProse},
		},
		{
			name: "empty tilde fence",
			src:  "~~~\n~~~",
			want: []LineKind{LineFence, LineFence},
		},
		{
			name: "fence with only thematic break",
			src:  "```\n---\n```",
			want: []LineKind{LineFence, LineCode, LineFence},
		},
	}
	for _, tc := range cases {
		if got := ClassifyLines(tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ClassifyLines(%q) = %v, want %v", tc.name, tc.src, got, tc.want)
		}
	}
	if got := ParsePosition("```\n```\nPosition: Postgres row"); got != "Postgres row" {
		t.Errorf("ParsePosition after empty fence = %q, want Postgres row", got)
	}
}

func TestParseVerdict(t *testing.T) {
	seats := []string{"Fable", "Astra", "Neon"}
	raw := `Here is the verdict.

## Agreed
- Keep the queue on the delivery row in Postgres. No second store.
- Claim due rows with FOR UPDATE SKIP LOCKED.
* Add a partial index on next_attempt_at.

**Split:** Wake the worker with LISTEN/NOTIFY
- Neon: for. First attempt only.
- **Astra**: for, cheap to add
- Fable: against — a 1 s poll is fine here
- Nobody: for. not a seat

Next: write the migration, then the worker with SKIP LOCKED.
`
	v := ParseVerdict(raw, "Fable", seats)
	if !v.Parsed || v.Raw != raw || v.Chair != "Fable" {
		t.Fatalf("verdict %+v", v)
	}
	if len(v.Agreed) != 3 || v.Agreed[1] != "Claim due rows with FOR UPDATE SKIP LOCKED." {
		t.Errorf("agreed %q", v.Agreed)
	}
	if len(v.Splits) != 1 || v.Splits[0].Point != "Wake the worker with LISTEN/NOTIFY" {
		t.Fatalf("splits %+v", v.Splits)
	}
	want := []model.CouncilVote{{Seat: "Neon", For: true, Reason: "First attempt only."}, {Seat: "Astra", For: true, Reason: "cheap to add"}, {Seat: "Fable", For: false, Reason: "a 1 s poll is fine here"}}
	if !slices.Equal(v.Splits[0].Votes, want) {
		t.Errorf("votes %+v", v.Splits[0].Votes)
	}
	if v.Next != "write the migration, then the worker with SKIP LOCKED." {
		t.Errorf("next %q", v.Next)
	}

	// The next step may sit on the line under its label.
	if v := ParseVerdict("Agreed:\n- one\n\nNext step:\nShip it.", "A", seats); v.Next != "Ship it." || !slices.Equal(v.Agreed, []string{"one"}) {
		t.Errorf("next below its label: %+v", v)
	}
	// Prose with neither agreed points nor a next step keeps only Raw.
	if v := ParseVerdict("I think Postgres is fine.", "A", seats); v.Parsed || v.Raw != "I think Postgres is fine." || len(v.Agreed)+len(v.Splits) != 0 {
		t.Errorf("unparsed: %+v", v)
	}
}

// sitting is a council of three seats in round 1, Neon's pane "n" sat out
// when sitOut is set.
func sitting(rounds int, sitOut bool) *model.Council {
	c := &model.Council{Pane: "tab", Question: "Q?", Chair: "Fable", Rounds: rounds, Phase: model.CouncilAnswers, Started: t0}
	for _, s := range []struct{ name, pane string }{{"Fable", "f"}, {"Astra", "a"}, {"Neon", "n"}} {
		c.Seats = append(c.Seats, model.CouncilSeat{Name: s.name, Pane: s.pane, State: model.SeatWriting, Turns: []model.CouncilTurn{{Round: 1, Started: t0}}})
	}
	if sitOut {
		c.Seats[2] = model.CouncilSeat{Name: "Neon", State: model.SeatSatOut, Reason: "Agy weekly at 91% (limit 85%)"}
	}
	return c
}

// Two rounds: every seat answers, then rebuts, then the chair rules.
func TestTwoRounds(t *testing.T) {
	c := sitting(2, false)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	if s := TurnEnded(c, "f", "Postgres.\nPosition: Postgres row", at(30)); s != Wait {
		t.Fatalf("after one answer: %v", s)
	}
	if s := TurnEnded(c, "f", "again", at(31)); s != Wait || c.Seats[0].Turns[0].Text != "Postgres.\nPosition: Postgres row" {
		t.Errorf("a done seat's later turn must not count: %v %+v", s, c.Seats[0])
	}
	TurnEnded(c, "a", "Position: Redis stream", at(40))
	if s := TurnEnded(c, "n", "Position: Postgres row", at(62)); s != Rebut {
		t.Fatalf("all answered: %v", s)
	}
	if c.Phase != model.CouncilRebuttals || c.Round() != 2 {
		t.Errorf("phase %s round %d", c.Phase, c.Round())
	}
	for _, s := range c.Seats {
		if s.State != model.SeatWriting || len(s.Turns) != 2 || s.Turns[1].Round != 2 || !s.Turns[1].Started.Equal(at(62)) {
			t.Errorf("seat in round 2: %+v", s)
		}
	}
	if a := c.Seats[1].Turns[0]; a.Position != "Redis stream" || a.Duration() != 40*time.Second {
		t.Errorf("Astra's answer %+v", a)
	}
	TurnEnded(c, "a", "Replying to: Fable\nFair.\nPosition: Postgres row", at(93))
	if got := c.Seats[1].Turns[1]; !slices.Equal(got.RepliesTo, []string{"Fable"}) || got.Position != "Postgres row" {
		t.Errorf("Astra's rebuttal %+v", got)
	}
	TurnEnded(c, "n", "Agree.\nPosition: Postgres row", at(100))
	if s := TurnEnded(c, "f", "Position: Postgres row", at(108)); s != Chair {
		t.Fatalf("all rebutted: %v", s)
	}
	chair := c.Seats[0]
	if c.Phase != model.CouncilChairing || chair.State != model.SeatWriting || len(chair.Turns) != 3 || chair.Turns[2].Round != 3 {
		t.Fatalf("chairing: %s %+v", c.Phase, chair)
	}
	if c.Seats[1].State != model.SeatDone {
		t.Errorf("non-chair seats rest: %+v", c.Seats[1])
	}
	if s := TurnEnded(c, "a", "late", at(110)); s != Wait {
		t.Errorf("a resting seat's turn: %v", s)
	}
	if s := TurnEnded(c, "f", "Agreed:\n- Postgres row\nNext: build it", at(150)); s != Verdict {
		t.Fatalf("verdict: %v", s)
	}
	if c.Phase != model.CouncilDone || c.Verdict == nil || c.Verdict.Next != "build it" || c.Verdict.Chair != "Fable" || c.Elapsed(at(999)) != 150*time.Second {
		t.Errorf("done: %s %+v %v", c.Phase, c.Verdict, c.Elapsed(at(999)))
	}
	if c.Sitting() {
		t.Error("a council with its verdict still sits")
	}
}

// One round goes from the answers straight to the chair; a sat-out seat
// takes no turn.
func TestOneRound(t *testing.T) {
	c := sitting(1, true)
	TurnEnded(c, "a", "Position: Redis", t0)
	if s := TurnEnded(c, "f", "Position: Postgres", t0); s != Chair || c.Phase != model.CouncilChairing || c.Round() != 1 {
		t.Fatalf("one round: %v %s", s, c.Phase)
	}
	if n := c.Seats[2]; n.State != model.SeatSatOut || len(n.Turns) != 0 {
		t.Errorf("sat-out seat %+v", n)
	}
}

// A seat whose pane goes fails; the rest go on without it, and a chair
// that exits while writing the verdict ends the council with no verdict
// instead of promoting another seat, keeping the completed rounds intact.
func TestSeatGone(t *testing.T) {
	c := sitting(2, false)
	if s := SeatGone(c, "n", "Pane exited", t0); s != Wait || c.Seats[2].State != model.SeatFailed || c.Seats[2].Reason != "Pane exited" {
		t.Fatalf("gone mid-round: %v %+v", s, c.Seats[2])
	}
	if len(c.Errors) != 1 || c.Errors[0] != "Neon: Pane exited" {
		t.Errorf("errors %q", c.Errors)
	}
	TurnEnded(c, "f", "Position: x", t0)
	if s := TurnEnded(c, "a", "Position: y", t0); s != Rebut {
		t.Fatalf("two left rebut: %v", s)
	}
	TurnEnded(c, "f", "Position: x", t0)
	if s := TurnEnded(c, "a", "Position: x", t0); s != Chair {
		t.Fatalf("chair: %v", s)
	}
	// Chair exits while writing the verdict: no verdict, no promotion, rounds kept.
	if s := SeatGone(c, "f", "Pane exited", t0); s != Fail || c.Phase != model.CouncilFailed || c.Ended.IsZero() || c.Verdict != nil {
		t.Fatalf("chair gone: step=%v phase=%s ended=%v verdict=%v", s, c.Phase, c.Ended, c.Verdict)
	}
	if c.Chair != "Fable" || c.Seats[0].State != model.SeatFailed || c.Seats[0].Reason != "Pane exited" {
		t.Fatalf("chair state: chair=%q seat=%+v", c.Chair, c.Seats[0])
	}
	if c.Seats[1].State != model.SeatDone || len(c.Seats[1].Turns) != 2 || len(c.Seats[0].Turns) != 3 {
		t.Fatalf("rounds not kept or another seat promoted: fable=%+v astra=%+v", c.Seats[0], c.Seats[1])
	}
	if s := SeatGone(c, "a", "again", t0); s != Wait {
		t.Errorf("an ended council: %v", s)
	}

	// If the configured chair fails before chairing starts, the surviving seat chairs.
	c = sitting(2, true)
	SeatGone(c, "f", "Pane exited", t0)
	if s := TurnEnded(c, "a", "Position: x", t0); s != Chair || c.Phase != model.CouncilChairing || c.Chair != "Astra" {
		t.Errorf("configured chair failed before chairing: %v %s chair=%q", s, c.Phase, c.Chair)
	}

	// If all active seats fail in round 1, the council fails.
	c = sitting(2, true)
	SeatGone(c, "f", "Pane exited", t0)
	if s := SeatGone(c, "a", "Pane exited", t0); s != Fail || c.Phase != model.CouncilFailed || c.Ended.IsZero() {
		t.Errorf("no seat left: %v %s", s, c.Phase)
	}

	// With one seat left after round 1 there is no one to rebut: it chairs.
	c = sitting(2, true)
	SeatGone(c, "a", "Pane exited", t0)
	if s := TurnEnded(c, "f", "Position: x", t0); s != Chair || c.Phase != model.CouncilChairing {
		t.Errorf("one seat left: %v %s", s, c.Phase)
	}
}

// Round 2 shows every answer; the chair's file shows both rounds and the
// verdict's form.
func TestRoundBriefs(t *testing.T) {
	c := sitting(2, true)
	TurnEnded(c, "f", "Row answer.\nPosition: row", t0)
	TurnEnded(c, "a", "Stream answer.\nPosition: stream", t0)
	r := RebuttalBrief(*c)
	for _, want := range []string{"Q?", "## Fable\n\nRow answer.", "## Astra\n\nStream answer.", "Replying to:", "Change nothing",
		`End with one line "Position: <a few words naming your answer>".`, "If\nyou agree with another seat, reuse its Position words exactly."} {
		if !strings.Contains(r, want) {
			t.Errorf("round 2 lacks %q:\n%s", want, r)
		}
	}
	if strings.Contains(r, "Neon") {
		t.Errorf("round 2 names the seat that sat out:\n%s", r)
	}
	TurnEnded(c, "f", "Replying to: Astra\nStill row.\nPosition: row", t0)
	TurnEnded(c, "a", "Replying to: Fable\nMoved.\nPosition: row", t0)
	ch := ChairBrief(*c)
	for _, want := range []string{"Seats: Fable and Astra.", "## Round 1, answers", "### Astra\n\nStream answer.", "## Round 2, rebuttals", "### Astra\n\nReplying to: Fable", "Agreed:", "Split:", "Next:"} {
		if !strings.Contains(ch, want) {
			t.Errorf("chair's file lacks %q:\n%s", want, ch)
		}
	}
}
