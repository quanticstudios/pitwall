package panel

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestApprovalShot draws a pending edit with its diff, a destructive
// command, a plain one, and prompts with their own options, six and three, in both chat layouts, into
// $PITWALL_RENDER_DIR; it skips without it.
func TestApprovalShot(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	s := &session.Snapshot{SessionID: "c", SessionState: session.StateWaiting, Content: []session.Item{{ID: "p", Kind: session.KindUserPrompt, Text: "Tidy up"}},
		PendingApprovals: []session.Approval{
			{ID: "e1", RequestType: session.RequestFileChange, Request: &session.ToolRequest{ToolName: "apply_patch", FilePath: "/repo/main.go",
				Diff: "@@ -3,4 +3,4 @@\n import \"fmt\"\n \n-func main() { fmt.Println(\"hi\") }\n+func main() { fmt.Println(\"hello\") }"}},
			bashApproval("b1", "git reset --hard origin/main"),
			bashApproval("b2", "go test ./..."),
			urlApproval("u1"),
			{ID: "c1", RequestType: session.RequestCommand, Request: &session.ToolRequest{ToolName: "Bash", Command: "go vet ./..."}, Options: []session.ApprovalOption{
				{ID: "1", Label: "Yes, proceed", Kind: "allow"}, {ID: "2", Label: "Yes, for this command", Kind: "allow-always"}, {ID: "3", Label: "No", Kind: "deny"}}},
		}}
	opus := "claude-opus-5-5"
	s.Provider, s.Model, s.PermissionMode = "claude", &opus, "bypassPermissions" // the bar: Bypass by name, no effort placeholder
	for _, l := range []string{LayoutLedger, ""} {
		img, _ := ledgerFrame(t, theme.Dark(), s, l, 1100, 900)
		name := "approvals-" + map[string]string{LayoutLedger: "ledger", "": "classic"}[l] + ".png"
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}
