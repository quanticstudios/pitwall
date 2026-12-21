package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// A pane chat's approval lists every option its prompt shows, and
// answering with one presses that option's number; one the prompt no
// longer shows is refused and presses nothing.
func TestPaneChatApprovalOptions(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	path := filepath.Join(t.TempDir(), "s.jsonl")
	lines := `{"type":"user","uuid":"p1","timestamp":"2026-11-20T10:00:00Z","origin":{"kind":"human"},"message":{"role":"user","content":"run it"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-11-20T10:00:01Z","message":{"id":"m1","model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"python3 -c 1"}}]}}
`
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	f.pane(0).mu.Lock()
	f.pane(0).screen = []string{" Bash command", " python3 -c 1", "", " Do you want to proceed?",
		" ❯ 1. Yes", "   2. Yes, and don't ask again for: python3 *", "   3. Yes, and switch to auto mode", "   4. No", "", " Esc to cancel · Tab to amend"}
	f.pane(0).mu.Unlock()
	d.mu.Lock()
	d.st.Panes[0].Transcript = path
	d.mu.Unlock()

	snap, _ := paneRead(t, d, "a", session.Snapshot{}, 0)
	if len(snap.PendingApprovals) != 1 {
		t.Fatalf("approvals %+v", snap.PendingApprovals)
	}
	ap := snap.PendingApprovals[0]
	want := []session.ApprovalOption{{ID: "1", Label: "Yes", Kind: "allow"}, {ID: "2", Label: "Yes, and don't ask again for: python3 *", Kind: "allow-always"},
		{ID: "3", Label: "Yes, and switch to auto mode", Kind: "allow-session"}, {ID: "4", Label: "No", Kind: "deny"}}
	if len(ap.Options) != len(want) {
		t.Fatalf("options %+v, want %+v", ap.Options, want)
	}
	for i := range want {
		if ap.Options[i] != want[i] {
			t.Errorf("option %d: %+v, want %+v", i, ap.Options[i], want[i])
		}
	}
	before := len(f.pane(0).got())
	if r, _ := d.chatRequest(context.Background(), proto.ChatApprove{Chat: "a", Request: ap.ID, Decision: "deny", Option: "4", Reason: "use echo"}); r.(proto.ChatResult).Code != "invalid" {
		t.Errorf("an option with a reason: %+v, want invalid", r)
	}
	if got := f.pane(0).got(); len(got) != before {
		t.Fatalf("an option with a reason typed %q", got[before:])
	}
	if r, _ := d.chatRequest(context.Background(), proto.ChatApprove{Chat: "a", Request: ap.ID, Option: "9"}); r.(proto.ChatResult).Code == "" {
		t.Errorf("option 9: %+v, want refused", r)
	}
	if r, _ := d.chatRequest(context.Background(), proto.ChatApprove{Chat: "a", Request: ap.ID, Option: "3"}); r.(proto.ChatResult).Code != "" {
		t.Fatalf("option 3: %+v", r)
	}
	if got := gotAfter(t, f.pane(0), before, 1); got != "3" {
		t.Errorf("option 3 typed %q, want 3", got)
	}
}

// With the cursor on Claude's tell-Claude field, a digit would type into
// it: the approval lists no options and an answer by option is refused,
// pressing nothing.
func TestPaneChatApprovalOptionsTextField(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	path := filepath.Join(t.TempDir(), "s.jsonl")
	lines := `{"type":"user","uuid":"p1","timestamp":"2026-11-20T10:00:00Z","origin":{"kind":"human"},"message":{"role":"user","content":"run it"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-11-20T10:00:01Z","message":{"id":"m1","model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"python3 -c 1"}}]}}
`
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	f.pane(0).mu.Lock()
	f.pane(0).screen = []string{" Bash command", " python3 -c 1", "", " Do you want to proceed?",
		"   1. Yes", "   2. Yes, and don't ask again for: python3 *", " ❯ 3. No, and tell Claude what to do differently", "", " Esc to cancel"}
	f.pane(0).mu.Unlock()
	d.mu.Lock()
	d.st.Panes[0].Transcript = path
	d.mu.Unlock()
	snap, _ := paneRead(t, d, "a", session.Snapshot{}, 0)
	if len(snap.PendingApprovals) != 1 || snap.PendingApprovals[0].Options != nil {
		t.Fatalf("approvals %+v: want one without options", snap.PendingApprovals)
	}
	before := len(f.pane(0).got())
	if r, _ := d.chatRequest(context.Background(), proto.ChatApprove{Chat: "a", Request: snap.PendingApprovals[0].ID, Option: "2"}); r.(proto.ChatResult).Code == "" {
		t.Errorf("option 2 with the cursor on a field: %+v, want refused", r)
	}
	if got := f.pane(0).got(); len(got) != before {
		t.Errorf("typed %q into the pane", got[before:])
	}
}
