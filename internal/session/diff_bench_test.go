package session

import (
	"fmt"
	"slices"
	"testing"
)

// BenchmarkDiffAppend is diff of a 500-item chat whose last item grew, as
// a streamed reply does on every chunk.
func BenchmarkDiffAppend(b *testing.B) {
	var s Snapshot
	s.SessionID = "c"
	turn := "t1"
	for i := range 500 {
		it := Item{ID: fmt.Sprint("i", i), Kind: "assistant_message", Text: fmt.Sprintf("reply %d with some words in it", i), TurnID: &turn, UpdatedAt: "t"}
		if i%3 == 0 {
			it.Tool = &ToolCall{CallID: fmt.Sprint("c", i)}
		}
		s.Content = append(s.Content, it)
	}
	n := s
	n.Content = slices.Clone(s.Content)
	n.Content[499].Text += " and more"
	for b.Loop() {
		if ds, ok := diff(s, n); !ok || len(ds) != 1 {
			b.Fatal(ok, len(ds))
		}
	}
}
