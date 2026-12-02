package session

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// QueueTurn is the running turn a queue waits behind, as the daemon's
// hold decision saw it: when it started, and the subagents and background
// shell commands it runs now. It carries the start, not the elapsed time,
// so the snapshot changes when the turn's work does, never per second;
// each reader formats the time itself (QueueTurn.Line).
type QueueTurn struct {
	StartedAt string `json:"startedAt"`
	Subagents int    `json:"subagents,omitempty"`
	// Commands are the turn's background shell commands still running.
	Commands []string `json:"commands,omitempty"`
}

// QueueTurnOf is the running turn of s as a queue behind it shows it; nil
// when no turn runs or it has no start yet.
func QueueTurnOf(s *Snapshot) *QueueTurn {
	var t *TurnSummary
	for i := range s.Turns {
		if s.Turns[i].State == TurnRunning {
			t = &s.Turns[i]
		}
	}
	if t == nil || t.StartedAt == "" {
		return nil
	}
	q := &QueueTurn{StartedAt: t.StartedAt}
	for _, it := range s.Content {
		c := it.Tool
		if c == nil || it.TurnID == nil || *it.TurnID != t.ID {
			continue
		}
		switch {
		case c.Background == "running":
			q.Commands = append(q.Commands, c.Command)
		case c.Status == "running" && (c.ToolName == "Task" || c.ToolName == "Agent"):
			q.Subagents++
		}
	}
	return q
}

// Equal reports whether q and o say the same; either may be nil.
func (q *QueueTurn) Equal(o *QueueTurn) bool {
	if q == nil || o == nil {
		return q == o
	}
	return q.StartedAt == o.StartedAt && q.Subagents == o.Subagents && slices.Equal(q.Commands, o.Commands)
}

// Line is the queue strip's text for q at now: "After this turn (running
// 3m)", and what the turn runs, as "After this turn (running 3m): 2
// subagents, npm test". One background command shows by name, more as a
// count.
func (q *QueueTurn) Line(now time.Time) string {
	line := "After this turn"
	if t, err := time.Parse(time.RFC3339, q.StartedAt); err == nil {
		if d := now.Sub(t); d < time.Minute {
			line += " (running <1m)"
		} else {
			line += " (running " + model.AwayFor(d) + ")"
		}
	}
	var parts []string
	switch q.Subagents {
	case 0:
	case 1:
		parts = append(parts, "1 subagent")
	default:
		parts = append(parts, strconv.Itoa(q.Subagents)+" subagents")
	}
	switch n := len(q.Commands); {
	case n == 1 && strings.TrimSpace(q.Commands[0]) != "":
		parts = append(parts, oneLine(q.Commands[0], 40))
	case n == 1:
		parts = append(parts, "1 background command")
	case n > 1:
		parts = append(parts, strconv.Itoa(n)+" background commands")
	}
	if len(parts) == 0 {
		return line
	}
	return line + ": " + strings.Join(parts, ", ")
}

// oneLine is s's first line, cut to max runes with an ellipsis.
func oneLine(s string, max int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > max {
		return strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}
