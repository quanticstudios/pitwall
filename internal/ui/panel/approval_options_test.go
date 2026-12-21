package panel

import (
	"testing"

	"github.com/quanticstudios/pitwall/internal/session"
)

// urlApproval is agy's URL access prompt with its six options.
func urlApproval(id string) session.Approval {
	return session.Approval{ID: id, RequestType: session.RequestDynamicTool, Detail: ptrTo("apple.com"), Options: []session.ApprovalOption{
		{ID: "1", Label: "Yes, allow access", Kind: "allow"},
		{ID: "2", Label: "Yes, and always allow access to 'apple.com' in this conversation", Kind: "allow-session"},
		{ID: "3", Label: "Yes, and always allow access to 'apple.com' (Persist to settings.json)", Kind: "allow-always"},
		{ID: "4", Label: "No, deny access", Kind: "deny"},
		{ID: "5", Label: "No, and always deny access to 'apple.com' in this conversation", Kind: "deny-session"},
		{ID: "6", Label: "No, and always deny access to 'apple.com' (Persist to settings.json)", Kind: "deny-always"},
	}}
}

func ptrTo(s string) *string { return &s }

// A card that lists its prompt's options answers with the one a number
// key or a click picks, and says that option on its answered line; the
// plain deny opens the reason field as Deny does, and a number past the
// options does nothing.
func TestApprovalOptionsAnswer(t *testing.T) {
	f := &approvalFrames{s: &session.Snapshot{SessionID: "chat", SessionState: session.StateWaiting, PendingApprovals: []session.Approval{urlApproval("r1")}}}
	f.frame()
	if inlineOptions(f.s.PendingApprovals[0].Options) {
		t.Error("six long options drawn as a row of buttons")
	}
	if got := f.tr.capFor("r1", keyFor(true, 5)); got != "6" {
		t.Errorf("sixth option's keycap %q, want 6", got)
	}
	if f.tr.Key("7") {
		t.Error("key 7 answered a prompt with six options")
	}
	if !f.tr.Key("4") || f.tr.reasons["r1"] == nil || len(f.tr.Answers()) != 0 {
		t.Fatal("the plain deny did not open the reason field")
	}
	delete(f.tr.reasons, "r1")
	f.tr.Key("5")
	got := f.tr.Answers()
	if len(got) != 1 || got[0] != (Answer{Request: "r1", Decision: "deny", Option: "5"}) {
		t.Fatalf("key 5 answered %+v", got)
	}
	if n := len(f.tr.done); n != 1 || f.tr.done[0].line != "No, and always deny access to 'apple.com' in this conversation" {
		t.Errorf("answered line %+v", f.tr.done)
	}

	f.s.PendingApprovals = []session.Approval{urlApproval("r2")}
	f.frame()
	f.tr.optBtns["r2"][2].Click()
	f.frame()
	if got := f.tr.Answers(); len(got) != 1 || got[0] != (Answer{Request: "r2", Decision: "allow-always", Option: "3"}) {
		t.Fatalf("clicking the third option answered %+v", got)
	}
}

// Two or three short options fit a row of buttons; more, or a long one,
// take a row each.
func TestInlineOptions(t *testing.T) {
	short := []session.ApprovalOption{{ID: "1", Label: "Yes"}, {ID: "2", Label: "Yes, for this session"}, {ID: "3", Label: "No"}}
	if !inlineOptions(short) {
		t.Error("three short options not inline")
	}
	if inlineOptions(append(short, session.ApprovalOption{ID: "4", Label: "No"})) {
		t.Error("four options inline")
	}
	if inlineOptions([]session.ApprovalOption{{ID: "1", Label: "Yes"}, {ID: "2", Label: "Yes, and don't ask again for: python3 *"}}) {
		t.Error("a long label inline")
	}
}
