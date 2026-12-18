package panel

import (
	"testing"

	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/session"
)

// TestAskOtherHoldsKeys: picking a question's Other row puts the keys in
// its field, and Typing says so, so the window's composer does not take
// them back while the answer is typed; picking a listed option or sending
// gives them back.
func TestAskOtherHoldsKeys(t *testing.T) {
	f := &askFrames{s: &session.Snapshot{SessionID: "chat", SessionState: session.StateWaiting, PendingUserInputs: []session.InputRequest{oneQuestion("q1")}}}
	f.frame()
	if f.tr.Typing() {
		t.Fatal("a question card with nothing typed holds the keys")
	}
	if !f.tr.Key("3") { // Red, Blue, then Other
		t.Fatal("3 did not pick Other")
	}
	f.frame()
	f.frame()
	a := f.tr.asks["q1"]
	if !f.r.Source().Focused(&a.other[0]) {
		t.Fatal("Other's field does not have the keys")
	}
	if !f.tr.Typing() {
		t.Fatal("Typing is false while Other's field is open: the composer would take its keys")
	}
	a.other[0].SetText("green")
	f.tr.advanceStep("q1")
	f.frame()
	if f.tr.Typing() {
		t.Fatal("a sent card still holds the keys")
	}
}

// TestAnswerButton: a one-question single-select card answers on a pick,
// so it shows no footer button until Other is picked and needs one.
func TestAnswerButton(t *testing.T) {
	qs := oneQuestion("q1").Questions
	a := &ask{pick: []int{-1}, opts: make([][]widget.Clickable, 1), other: make([]widget.Editor, 1)}
	a.opts[0] = make([]widget.Clickable, len(qs[0].Options)+1)
	if answerButton(a, qs, false) {
		t.Fatal("a single-select card shows Answer before Other is picked")
	}
	a.pick[0] = len(qs[0].Options)
	if !answerButton(a, qs, false) {
		t.Fatal("a card with Other picked hides Answer")
	}
	multi := []session.Question{{ID: "q", Multi: true, Options: qs[0].Options}}
	a.pick[0] = -1
	if !answerButton(a, multi, false) {
		t.Fatal("a multi-select card hides Submit")
	}
	if !answerButton(a, qs, true) {
		t.Fatal("a multi-step card hides its footer button")
	}
}

// TestAskOtherKeysAfterBack: Other's field gets the keys back when Back
// returns to the question it answers, and lets them go on the next one.
func TestAskOtherKeysAfterBack(t *testing.T) {
	f := &askFrames{s: &session.Snapshot{SessionID: "chat", SessionState: session.StateWaiting, PendingUserInputs: []session.InputRequest{{ID: "q2", Questions: threeQuestions()}}}}
	f.frame()
	if !f.tr.Key("4") { // three colors, then Other
		t.Fatal("4 did not pick Other")
	}
	f.frame()
	a := f.tr.asks["q2"]
	a.other[0].SetText("teal")
	f.tr.advanceStep("q2")
	f.frame()
	if f.tr.Typing() {
		t.Fatal("the next question holds the keys for the Other field before it")
	}
	f.tr.goStep("q2", 0)
	f.frame()
	f.frame()
	if !f.tr.Typing() {
		t.Fatal("Typing is false back on the question whose Other is open: the composer takes its keys")
	}
	if !f.r.Source().Focused(&a.other[0]) {
		t.Fatal("Other's field does not have the keys after Back")
	}
}
