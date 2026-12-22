package agent

import (
	"io"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// TestReadQuestionRepeatedRule reads the question Claude Code 2.1.355 draws
// under a rule it sends as "─", REP and "─", after a line that ends in ASCII.
func TestReadQuestionRepeatedRule(t *testing.T) {
	e := vt.New(80, 20, io.Discard)
	io.WriteString(e, "  Merged PR #2\r\n\r\n─\x1b[78b─\r\n"+
		"  Ask  Tracker   Familiar   Submit\r\n\r\n"+
		"  Where should the tickets live?\r\n"+
		"  ❯ 1. QS Linear\r\n       Tickets are tracked in Linear.\r\n"+
		"    2. GitHub Issues\r\n       Tickets are issues in the repository.\r\n"+
		"    3. Type something else\r\n\r\n"+
		"  ↑/↓ to navigate · ←/→ to switch · enter to select · esc to cancel")
	q := ReadQuestion(model.ProviderClaude, e.Snapshot())
	if q == nil {
		t.Fatal("no question")
	}
	if q.Prompt != "Where should the tickets live?" || len(q.Options) != 2 || len(q.Tabs) != 2 || !q.Other {
		t.Fatalf("question %+v", q)
	}
}
