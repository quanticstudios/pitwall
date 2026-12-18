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
