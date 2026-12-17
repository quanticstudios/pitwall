package panel

import (
	"fmt"
	"testing"
	"time"

	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestLedgerMinimapFollowsNewPrompts: in Ledger the minimap's marks take
// in a prompt sent after the first frame.
func TestLedgerMinimapFollowsNewPrompts(t *testing.T) {
	th := theme.Dark()
	tr := Transcript{ChatLayout: LayoutLedger}
	var ops op.Ops
	now := time.Now()
	prompts := func(s *session.Snapshot) int {
		n := 0
		for _, m := range tr.cachedMinimapMarks(s) {
			if m.kind == markPrompt {
				n++
			}
		}
		return n
	}
	s := codeChat(3)
	transcriptFrame(&tr, th, s, &ops, now)
	if got := prompts(s); got != 3 {
		t.Fatalf("prompt marks = %d, want 3", got)
	}
	s = codeChat(5)
	transcriptFrame(&tr, th, s, &ops, now.Add(time.Second))
	if got := prompts(s); got != 5 {
		t.Fatalf("after two more prompts, prompt marks = %d, want 5", got)
	}
}

// rowShape is what a frame draws of a row, without its tail widget.
type rowShape struct {
	b                        block
	seg                      rowSeg
	i                        int
	gap                      float32
	rank                     int
	gutter, divider, inTurn  bool
	tail, open, top, running bool
	gutterAt                 time.Time
}

func shapes(rows []trow) []rowShape {
	out := make([]rowShape, len(rows))
	for k, r := range rows {
		out[k] = rowShape{r.b, r.seg, r.i, float32(r.gap), r.rank, r.gutter, r.divider, r.inTurn, r.isTail(), r.open, r.top, r.running, r.gutterAt}
	}
	return out
}

// TestLedgerRowsMatchFreshBuild: a Ledger transcript drawn frame after
// frame lays out the same rows as one that sees each snapshot for the
// first time, while the requests under the last turn come and go, a turn
// stops and headlines fold the finished turns.
func TestLedgerRowsMatchFreshBuild(t *testing.T) {
	th := theme.Dark()
	base := ledgerSnapshot()
	noAsk := *base
	noAsk.PendingApprovals = nil
	limited := noAsk
	limited.UsageLimit = &session.UsageLimit{Label: "Limit reached"}
	stopped := noAsk
	stopped.Running = false
	stopped.Turns = []session.TurnSummary{{ID: "t1", State: session.TurnCompleted}, {ID: "t2", State: session.TurnInterrupted}}
	stoppedAsk := stopped
	stoppedAsk.PendingApprovals = base.PendingApprovals
	heads := []model.Headline{{Turn: "t1", Text: "Resized pastes"}}
	steps := []struct {
		s     *session.Snapshot
		tools string
	}{
		{base, ""}, {base, ""}, {&noAsk, ""}, {&limited, ""}, {base, ""},
		{&stopped, ""}, {&stoppedAsk, ""}, {&stopped, ToolsHeadlines}, {&stoppedAsk, ToolsHeadlines}, {&noAsk, ToolsHeadlines}, {base, ""},
	}
	var ops op.Ops
	now := time.Now()
	kept := Transcript{ChatLayout: LayoutLedger, Headlines: heads}
	seen := map[string]bool{}
	for n, st := range steps {
		kept.ToolCalls = st.tools
		fresh := Transcript{ChatLayout: LayoutLedger, Headlines: heads, ToolCalls: st.tools}
		at := now.Add(time.Duration(n) * time.Second)
		transcriptFrame(&kept, th, st.s, &ops, at)
		transcriptFrame(&fresh, th, st.s, &ops, at)
		got, want := shapes(kept.rows), shapes(fresh.rows)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("step %d: kept rows\n%v\nwant a fresh build's\n%v", n, got, want)
		}
		for _, r := range kept.rows {
			seen["tail"] = seen["tail"] || r.tail != nil
			seen["interrupted"] = seen["interrupted"] || r.seg == segInterrupted
			seen["headline"] = seen["headline"] || r.seg == segHeadline
		}
	}
	if len(seen) != 3 || !seen["tail"] || !seen["interrupted"] || !seen["headline"] {
		t.Fatalf("the steps drew %v, want a tail, an Interrupted and a headline row", seen)
	}
}
