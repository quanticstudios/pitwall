package panel

import (
	"image"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func bashApproval(id, cmd string) session.Approval {
	return session.Approval{ID: id, RequestType: session.RequestCommand, Request: &session.ToolRequest{ToolName: "Bash", Command: cmd}}
}

// approvalFrames lays out a transcript of s as the window does.
type approvalFrames struct {
	tr  Transcript
	s   *session.Snapshot
	ops op.Ops
	r   input.Router
}

func (f *approvalFrames) frame() {
	f.ops.Reset()
	f.tr.Layout(layout.Context{Ops: &f.ops, Source: f.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1000, 800)), Now: time.Now()}, theme.Dark(), f.s, false)
	f.r.Frame(&f.ops)
}

func (f *approvalFrames) press(n key.Name) {
	f.r.Queue(key.Event{Name: n, State: key.Press}, key.Event{Name: n, State: key.Release})
	f.frame()
}

// TestApprovalKeycapsOnKeyCard: with two approvals waiting, only the card
// the number keys answer shows their keycaps, and after it is answered
// the other one takes them.
func TestApprovalKeycapsOnKeyCard(t *testing.T) {
	f := &approvalFrames{s: &session.Snapshot{SessionID: "chat", SessionState: session.StateWaiting,
		PendingApprovals: []session.Approval{bashApproval("r1", "ls"), bashApproval("r2", "pwd")}}}
	f.frame()
	if got := f.tr.capFor("r1", "1"); got != "" {
		t.Fatalf("the card the keys do not answer shows keycap %q", got)
	}
	if got := f.tr.capFor("r2", "1"); got != "1" {
		t.Fatalf("the card the keys answer shows keycap %q, want 1", got)
	}
	f.tr.Key("1")
	f.frame()
	if got := f.tr.capFor("r1", "1"); got != "1" {
		t.Fatalf("after r2 was answered, r1 shows keycap %q, want 1", got)
	}
}

// TestApprovalLetterKeys: y allows, a allows for the session, n opens the
// reason field, as 1, 2 and 3 do, while nothing holds the keys; a card
// without Allow for session takes no a.
func TestApprovalLetterKeys(t *testing.T) {
	for _, c := range []struct {
		name      string
		k         key.Name
		noSession bool
		want      string // the decision sent, "" for none
		reason    bool   // opened the reason field
	}{
		{"y allows", "Y", false, "allow", false},
		{"a allows for the session", "A", false, "allow-session", false},
		{"n opens the reason field", "N", false, "", true},
		{"a without session does nothing", "A", true, "", false},
		{"n without session opens the reason field", "N", true, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ap := bashApproval("r1", "ls")
			ap.NoSession = c.noSession
			f := &approvalFrames{s: &session.Snapshot{SessionID: "chat", SessionState: session.StateWaiting, PendingApprovals: []session.Approval{ap}}}
			f.frame()
			f.press(c.k)
			got := f.tr.Answers()
			switch {
			case c.want == "" && len(got) != 0:
				t.Fatalf("%s answered %+v", c.k, got)
			case c.want != "" && (len(got) != 1 || got[0].Decision != c.want):
				t.Fatalf("%s answered %+v, want %s", c.k, got, c.want)
			}
			if open := f.tr.reasons["r1"] != nil; open != c.reason {
				t.Fatalf("%s: reason field open %v, want %v", c.k, open, c.reason)
			}
		})
	}
}

// TestApprovalInFlight: an answered request reads as on its way until
// the chat no longer lists it as pending.
func TestApprovalInFlight(t *testing.T) {
	f := &approvalFrames{s: &session.Snapshot{SessionID: "chat", SessionState: session.StateWaiting, PendingApprovals: []session.Approval{bashApproval("r1", "ls")}}}
	f.frame()
	if f.tr.inFlight("r1") {
		t.Fatal("an unanswered request reads as in flight")
	}
	f.tr.Key("1")
	f.frame()
	if !f.tr.inFlight("r1") {
		t.Fatal("an answer the daemon has not confirmed does not read as in flight")
	}
	f.s.PendingApprovals = nil
	f.frame()
	if f.tr.inFlight("r1") {
		t.Fatal("a confirmed answer still reads as in flight")
	}
}
