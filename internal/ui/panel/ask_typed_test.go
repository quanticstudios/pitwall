package panel

import (
	"image"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/session"
)

// trustQuestion is a card like the folder trust prompt's: the agent's own
// options and no typed answer.
func trustQuestion(id string) session.InputRequest {
	no := false
	return session.InputRequest{ID: id, Questions: []session.Question{{ID: "trust", Header: "Trust folder", Prompt: "Trust this folder?",
		Options: []session.PromptOption{{Label: "Yes, I trust this folder"}, {Label: "No, exit"}}, AllowCustomAnswer: &no}}}
}

// cardHeight is the height of the first card the last frame drew.
func cardHeight(t *testing.T, tr *Transcript) int {
	t.Helper()
	for _, r := range tr.rows {
		if r.tail != nil {
			var ops op.Ops
			return r.tail(layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(760, 4000)}}).Size.Y
		}
	}
	t.Fatal("no card drawn")
	return 0
}

// TestAskNoTypedAnswer: a question that takes no typed answer draws no
// Other row, its number key and the composer's text answer nothing, and
// the keys over its own options still answer; a question that takes one
// keeps its Other row and key.
func TestAskNoTypedAnswer(t *testing.T) {
	open := trustQuestion("i1")
	open.Questions[0].AllowCustomAnswer = nil
	typed := &askFrames{s: &session.Snapshot{SessionID: "c", SessionState: session.StateWaiting, PendingUserInputs: []session.InputRequest{open}}}
	typed.frame()
	f := &askFrames{s: &session.Snapshot{SessionID: "c", SessionState: session.StateWaiting, PendingUserInputs: []session.InputRequest{trustQuestion("i1")}}}
	f.frame()
	if with, without := cardHeight(t, &typed.tr), cardHeight(t, &f.tr); without >= with {
		t.Fatalf("the trust card is %d tall, the card with an Other row %d: its Other row is drawn", without, with)
	}

	if f.tr.Key("3") {
		t.Fatal("3 picked an Other row the card does not have")
	}
	if f.tr.Answer("maybe") {
		t.Fatal("the composer's text answered a question that takes no typed answer")
	}
	if f.tr.Typing() || len(f.tr.Inputs()) != 0 {
		t.Fatal("the refused keys left the card typing or sent it")
	}
	f.tr.Key("1")
	f.tr.Key("2")
	f.frame()
	if got := f.tr.Inputs(); len(got) != 1 || got[0].Answers["trust"][0] != "Yes, I trust this folder" {
		t.Fatalf("keys over the options sent %+v", got)
	}

	if !typed.tr.Key("3") || !typed.tr.Answer("green") {
		t.Fatal("a question that takes a typed answer lost its Other row")
	}
	if got := typed.tr.Inputs(); len(got) != 1 || got[0].Answers["trust"][0] != "green" {
		t.Fatalf("the typed answer sent %+v", got)
	}
}
