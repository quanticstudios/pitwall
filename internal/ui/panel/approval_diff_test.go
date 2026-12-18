package panel

import (
	"encoding/json"
	"testing"

	"github.com/quanticstudios/pitwall/internal/session"
)

// TestRequestDiff: a pending file change's lines come from the request's
// diff, else from its tool input, before anyone answers it; other
// requests have none.
func TestRequestDiff(t *testing.T) {
	unified := session.Approval{ID: "r1", RequestType: session.RequestFileChange, Request: &session.ToolRequest{
		ToolName: "apply_patch", FilePath: "/w/main.go", Diff: "@@ -1,2 +1,2 @@\n package main\n-var x = 1\n+var x = 2"}}
	got := requestDiff(unified)
	var add, del int
	for _, l := range got {
		switch l.kind {
		case '+':
			add++
		case '-':
			del++
		}
	}
	if add != 1 || del != 1 {
		t.Fatalf("unified diff gave %+v: want one line added and one removed", got)
	}

	in, _ := json.Marshal(map[string]string{"file_path": "/w/a.txt", "old_string": "hello", "new_string": "hello world"})
	edit := session.Approval{ID: "r2", RequestType: session.RequestFileChange, Request: &session.ToolRequest{ToolName: "Edit", FilePath: "/w/a.txt", Input: in}}
	got = requestDiff(edit)
	if len(got) == 0 || got[len(got)-1].kind != '+' || got[len(got)-1].text != "hello world" {
		t.Fatalf("an Edit's input gave %+v: want its new line added", got)
	}

	if l := requestDiff(bashApproval("r3", "ls")); l != nil {
		t.Fatalf("a command gave diff lines %+v", l)
	}
}

// TestPendingEditShowsDiff: an edit's card draws its diff, highlighted
// for its file's language, while it waits, in either layout.
func TestPendingEditShowsDiff(t *testing.T) {
	for _, ledger := range []bool{false, true} {
		a := session.Approval{ID: "r1", RequestType: session.RequestFileChange, Request: &session.ToolRequest{
			ToolName: "apply_patch", FilePath: "/w/main.go", Diff: "@@ -1,2 +1,2 @@\n package main\n-var x = 1\n+var x = 2"}}
		f := &approvalFrames{s: &session.Snapshot{SessionID: "chat", SessionState: session.StateWaiting, PendingApprovals: []session.Approval{a}}}
		if ledger {
			f.tr.ChatLayout = LayoutLedger
		}
		f.frame()
		if _, ok := f.tr.tool.syn[reqDiffID("r1")]; !ok {
			t.Fatalf("ledger %v: the pending edit's card drew no highlighted diff", ledger)
		}
	}
}
