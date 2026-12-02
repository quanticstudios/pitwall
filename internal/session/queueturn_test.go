package session

import (
	"testing"
	"time"
)

// The queue line names the elapsed time, then the subagents and the
// background commands: one by name, more as a count.
func TestQueueTurnLine(t *testing.T) {
	start := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		q    QueueTurn
		at   time.Duration
		want string
	}{
		{QueueTurn{}, 3 * time.Minute, "After this turn (running 3m)"},
		{QueueTurn{}, 20 * time.Second, "After this turn (running <1m)"},
		{QueueTurn{}, 75 * time.Minute, "After this turn (running 1h 15m)"},
		{QueueTurn{Subagents: 1}, 3 * time.Minute, "After this turn (running 3m): 1 subagent"},
		{QueueTurn{Subagents: 2, Commands: []string{"npm test"}}, 3 * time.Minute, "After this turn (running 3m): 2 subagents, npm test"},
		{QueueTurn{Commands: []string{"a", "b"}}, 3 * time.Minute, "After this turn (running 3m): 2 background commands"},
		{QueueTurn{Commands: []string{""}}, 3 * time.Minute, "After this turn (running 3m): 1 background command"},
		{QueueTurn{Commands: []string{"go test ./... -run TestSomethingVeryLongIndeed -count=1\nmore"}}, 3 * time.Minute, "After this turn (running 3m): go test ./... -run TestSomethingVeryLon…"},
	} {
		c.q.StartedAt = Stamp(start)
		if got := c.q.Line(start.Add(c.at)); got != c.want {
			t.Errorf("%+v: %q, want %q", c.q, got, c.want)
		}
	}
	if got := (&QueueTurn{StartedAt: "bad"}).Line(start); got != "After this turn" {
		t.Errorf("no start: %q", got)
	}
}

// QueueTurnOf reads only the running turn, and none without a start.
func TestQueueTurnOf(t *testing.T) {
	t0, t1 := "t0", "t1"
	s := &Snapshot{Turns: []TurnSummary{{ID: t0, State: TurnCompleted}}, Content: []Item{
		{ID: "x", TurnID: &t0, Tool: &ToolCall{ToolName: "Task", Status: "running"}},
	}}
	if q := QueueTurnOf(s); q != nil {
		t.Fatalf("no running turn: %+v", q)
	}
	s.Turns = append(s.Turns, TurnSummary{ID: t1, State: TurnRunning})
	if q := QueueTurnOf(s); q != nil {
		t.Fatalf("no start: %+v", q)
	}
	s.Turns[1].StartedAt = "2026-12-02T10:00:00.000Z"
	s.Content = append(s.Content, Item{ID: "y", TurnID: &t1, Tool: &ToolCall{ToolName: "Bash", Command: "make", Background: "running"}})
	if q := QueueTurnOf(s); q == nil || q.Subagents != 0 || len(q.Commands) != 1 || q.Commands[0] != "make" {
		t.Fatalf("running turn: %+v", q)
	}
}
