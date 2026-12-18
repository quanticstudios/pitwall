package panel

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// scrollChat is a long chat that waits on nothing, so no card holds the
// keys.
func scrollChat() *approvalFrames {
	s := longChat(400)
	s.PendingApprovals, s.Running, s.SessionState = nil, false, session.StateReady
	for i := range s.Content {
		if s.Content[i].Tool != nil {
			s.Content[i].Tool.Status = "completed"
		}
	}
	f := &approvalFrames{s: s}
	f.frame()
	f.frame()
	return f
}

// TestTranscriptPageKeys: Home goes to the top, PageDown moves down a
// view, PageUp back, End to the end, which follows the chat again.
func TestTranscriptPageKeys(t *testing.T) {
	f := scrollChat()
	if f.tr.list.Position.BeforeEnd {
		t.Fatal("a new chat starts above its end")
	}
	f.press(key.NameHome)
	f.frame()
	if p := f.tr.list.Position; p.First != 0 || p.Offset != 0 || !p.BeforeEnd {
		t.Fatalf("Home left the view at %+v, want the top", p)
	}
	f.press(key.NamePageDown)
	f.frame()
	down := f.tr.list.Position
	if down.First == 0 && down.Offset == 0 {
		t.Fatal("PageDown did not move the view")
	}
	f.press(key.NamePageUp)
	f.frame()
	if p := f.tr.list.Position; p.First != 0 || p.Offset != 0 {
		t.Fatalf("PageUp from one page down left the view at %+v, want the top", p)
	}
	f.press(key.NameEnd)
	f.frame()
	if f.tr.list.Position.BeforeEnd {
		t.Fatalf("End left the view at %+v, above the end", f.tr.list.Position)
	}
}

// TestJumpPill: scrolled up, the pill offers the way back; it turns into
// "Approval needed" or "Answer needed" while the chat waits on the
// reader, and hides at the end.
func TestJumpPill(t *testing.T) {
	f := scrollChat()
	if got, _ := f.tr.pillText(f.s); got != "" {
		t.Fatalf("at the end the pill says %q", got)
	}
	f.press(key.NameHome)
	f.frame()
	if got, warn := f.tr.pillText(f.s); got != "Jump to bottom" || warn {
		t.Fatalf("scrolled up, the pill says %q (warn %v), want Jump to bottom", got, warn)
	}
	f.s.PendingApprovals = []session.Approval{bashApproval("r1", "ls")}
	f.frame()
	if got, warn := f.tr.pillText(f.s); got != "Approval needed" || !warn {
		t.Fatalf("with an approval waiting the pill says %q (warn %v)", got, warn)
	}
	f.s.PendingApprovals = nil
	f.s.PendingUserInputs = []session.InputRequest{{ID: "q1"}}
	f.frame()
	if got, warn := f.tr.pillText(f.s); got != "Answer needed" || !warn {
		t.Fatalf("with a question waiting the pill says %q (warn %v)", got, warn)
	}
	f.s.PendingUserInputs = nil
	f.s.Content[len(f.s.Content)-1].Text += " more"
	f.frame()
	if got, _ := f.tr.pillText(f.s); got != "New output" {
		t.Fatalf("after the chat added text the pill says %q, want New output", got)
	}
	f.tr.ToEnd()
	f.frame()
	if got, _ := f.tr.pillText(f.s); got != "" {
		t.Fatalf("back at the end the pill says %q", got)
	}
}

// drag presses at from, drags to to and lets go.
func (f *approvalFrames) drag(from, to f32.Point) {
	f.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: from})
	f.frame()
	f.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: to})
	f.frame()
	f.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: to})
	f.frame()
	f.frame()
}

// TestTranscriptScrollbar: the bar at the right edge drags the view to
// the top and back to the end, which follows the chat again; a press
// on it starts no text selection.
func TestTranscriptScrollbar(t *testing.T) {
	f := scrollChat()
	x := float32(1000 - 4)
	f.drag(f32.Pt(x, 790), f32.Pt(x, 0))
	if p := f.tr.list.Position; p.First > 1 || !p.BeforeEnd {
		t.Fatalf("dragged the bar to the top: view at %+v", p)
	}
	if f.tr.span.drag {
		t.Fatal("the bar's press started a selection")
	}
	f.drag(f32.Pt(x, 10), f32.Pt(x, 400))
	mid := f.tr.list.Position.First
	if mid < len(f.tr.rows)/4 || mid > len(f.tr.rows)*3/4 {
		t.Fatalf("dragged the bar to the middle: row %d of %d", mid, len(f.tr.rows))
	}
	f.drag(f32.Pt(x, 400), f32.Pt(x, 800))
	if f.tr.list.Position.BeforeEnd {
		t.Fatalf("dragged the bar to the bottom: view at %+v, above the end", f.tr.list.Position)
	}
}

// TestMinimapScrub: a drag down the minimap's rail scrolls to the mark
// under the pointer as it goes.
func TestMinimapScrub(t *testing.T) {
	f := scrollChat()
	f.tr.Width = 600
	f.frame()
	marks := minimapMarks(f.tr.rows, f.s)
	n := len(marks)
	h := min((n-1)*int(mmSpacing), 800-2*int(theme.Space2XL)-int(theme.SpaceXL))
	top := float32((800 - h) / 2)
	x := float32(1000 - int(mmInset) - 4)
	f.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(x, top)})
	f.frame()
	f.frame()
	if first := f.tr.list.Position.First; first > marks[0].row+2 {
		t.Fatalf("pressed the top mark: row %d, want about %d", first, marks[0].row+1)
	}
	mid := n / 2
	f.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(x, top+float32(mid*h/(n-1)))})
	f.frame()
	f.frame()
	if first := f.tr.list.Position.First; first < marks[mid].row || first > marks[mid].row+1 { // jumpTo leaves room above the row
		t.Fatalf("dragged to mark %d: row %d, want %d", mid, first, marks[mid].row+1)
	}
	f.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(x, top)})
	f.frame()
}

// TestMinimapAnsweredMarks: an answered question keeps its mark, and a
// plan the agent proposed gets one.
func TestMinimapAnsweredMarks(t *testing.T) {
	s := visibilityChat()
	for i := range s.Content {
		if s.Content[i].ID == "q1" {
			s.Content[i].Tool.Output = "User answered: 8080"
		}
	}
	turn := "t1"
	plan := session.Item{ID: "x1", Kind: session.KindToolCall, TurnID: &turn, Tool: &session.ToolCall{ToolName: "ExitPlanMode", Status: "completed"}}
	plan.Tool.Input, _ = json.Marshal(map[string]string{"plan": "# Ship the fix\n\nsteps"})
	s.Content = append(s.Content, plan)
	tr := &Transcript{}
	visRows(t, tr, s)
	var got []string
	for _, m := range minimapMarks(tr.rows, s) {
		got = append(got, markLabel(m))
	}
	for _, w := range []string{"Jump to question: Which port?", "Jump to plan: Ship the fix"} {
		if !slices.Contains(got, w) {
			t.Errorf("marks %q, want %q among them", got, w)
		}
	}
}

// TestTurnEndKeepsPlace: a reader scrolled up to a running turn's reply
// keeps it in view when the turn ends and its work rolls up above it.
func TestTurnEndKeepsPlace(t *testing.T) {
	turn := "t1"
	s := &session.Snapshot{SessionID: "s", SessionState: session.StateRunning, Running: true}
	s.Content = append(s.Content, session.Item{ID: "p", Kind: session.KindUserPrompt, Text: "go", TurnID: &turn})
	for i := range 40 {
		s.Content = append(s.Content,
			session.Item{ID: fmt.Sprint("a", i), Kind: session.KindAssistantText, Text: fmt.Sprintf("Step %d done.\n\nNext I check the tests, line two\n\nand three.", i), TurnID: &turn},
			session.Item{ID: fmt.Sprint("c", i), Kind: session.KindToolCall, TurnID: &turn, Tool: &session.ToolCall{ToolName: "Bash", Command: fmt.Sprint("make ", i), Status: "completed", Output: "ok"}})
	}
	s.Content = append(s.Content, session.Item{ID: "r", Kind: session.KindAssistantText, Text: strings.Repeat("The reply goes on.\n\n", 60), TurnID: &turn})
	f := &approvalFrames{s: s}
	f.tr.ToolCalls = ToolsAll
	f.frame()
	f.frame()
	at := slices.IndexFunc(f.tr.rows, func(r trow) bool { return r.seg == segReply })
	if at < 20 {
		t.Fatalf("the reply is row %d; want the work above it in rows", at)
	}
	f.tr.list.Position.First, f.tr.list.Position.Offset, f.tr.list.Position.BeforeEnd = at+1, 40, true
	f.frame()
	f.frame()
	s.Running, s.SessionState = false, session.StateReady
	f.frame()
	f.frame()
	p := f.tr.list.Position
	if p.First < 1 || p.First > len(f.tr.rows) || f.tr.rows[p.First-1].seg != segReply || p.Offset != 40 {
		t.Fatalf("after the turn ended the view is at row %d (offset %d) of %d; want the reply, offset 40", p.First-1, p.Offset, len(f.tr.rows))
	}
}

// TestScrollbarWheel: the wheel scrolls the chat with the pointer over
// the scrollbar's strip as it does over the text, and a press on the
// strip still starts no text selection.
func TestScrollbarWheel(t *testing.T) {
	for _, x := range []float32{500, 1000 - 4} {
		f := scrollChat()
		f.frame() // the list takes the wheel from its third frame
		f.r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(x, 400), Scroll: f32.Pt(0, -300)})
		f.frame()
		f.frame()
		if !f.tr.list.Position.BeforeEnd {
			t.Fatalf("wheel up at x=%v: the view stayed at the end", x)
		}
	}
	f := scrollChat()
	f.drag(f32.Pt(1000-4, 400), f32.Pt(1000-4, 300))
	if f.tr.span.drag {
		t.Fatal("the bar's press started a selection")
	}
}

// TestStreamKeepsPlaceInLog: a reader scrolled up with an open work
// log's first call as the top row keeps it when new output arrives at the
// end, though the Worked line above it starts with the same item.
func TestStreamKeepsPlaceInLog(t *testing.T) {
	s := &session.Snapshot{SessionID: "s", SessionState: session.StateRunning, Running: true}
	for k := range 3 {
		turn := fmt.Sprint("t", k)
		s.Content = append(s.Content, session.Item{ID: fmt.Sprint("p", k), Kind: session.KindUserPrompt, Text: "go", TurnID: &turn})
		for i := range 6 {
			s.Content = append(s.Content,
				session.Item{ID: fmt.Sprint("c", k, i), Kind: session.KindToolCall, TurnID: &turn, Tool: &session.ToolCall{ToolName: "Bash", Command: fmt.Sprint("make ", i), Status: "completed", Output: strings.Repeat("ok\n", 10)}},
				session.Item{ID: fmt.Sprint("a", k, i), Kind: session.KindAssistantText, Text: "Step done.", TurnID: &turn})
		}
		s.Content = append(s.Content, session.Item{ID: fmt.Sprint("r", k), Kind: session.KindAssistantText, Text: strings.Repeat("The reply goes on.\n\n", 20), TurnID: &turn})
	}
	f := &approvalFrames{s: s}
	f.tr.ToolCalls = ToolsAll
	f.frame()
	f.frame()
	at := slices.IndexFunc(f.tr.rows, func(r trow) bool { return r.seg == segItem && r.i == 15 })
	if at < 1 || rowItem(f.tr.rows[at-1]) != 15 {
		t.Fatalf("want the log's first call as row %d under a row of the same item", at)
	}
	f.tr.list.Position.First, f.tr.list.Position.Offset, f.tr.list.Position.BeforeEnd = at+1, 5, true
	f.frame()
	f.frame()
	turn := "t2"
	s.Content = append(s.Content, session.Item{ID: "more", Kind: session.KindAssistantText, Text: "More output.", TurnID: &turn})
	f.frame()
	f.frame()
	if p := f.tr.list.Position; p.First != at+1 || p.Offset != 5 {
		t.Fatalf("new output moved the view to row %d (offset %d); want row %d, offset 5", p.First-1, p.Offset, at)
	}
}
