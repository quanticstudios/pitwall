package daemon

import (
	"encoding/base64"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// handoffDaemon is trustDaemon with a web client holding the git.write
// token and one holding the plain token, both on the web origin.
func handoffDaemon(t *testing.T) (d *Daemon, gui *testClient, write, read *wsClient, writeCaps []any) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("exportHandoff is served on Linux only")
	}
	d, sock, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.Chats = t.TempDir()
		o.RepoRoot, o.Branch = gitstat.RepoRoot, gitBranch
	})
	t.Cleanup(stop)
	gui = dial(t, sock, "gui")
	gui.waitState("first session", func(s model.State) bool { return len(s.Workspaces) == 1 })
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil }, Chats: webHub{chatHub{d}, model.OriginWeb}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	addr := strings.TrimPrefix(hs.URL, "http://")
	write, welcome := dialWebToken(t, addr, gitWriteToken)
	writeCaps, _ = welcome["capabilities"].([]any)
	return d, gui, write, dialWeb(t, addr, "arke"), writeCaps
}

// TestWebExportHandoff: a live chat in a trusted repo exports with the
// git.write token: the chat, a format 1 handoff whose patch carries the
// uncommitted change. The plain token is refused and is not offered the
// command.
func TestWebExportHandoff(t *testing.T) {
	d, gui, write, read, caps := handoffDaemon(t)
	if !slices.Contains(caps, any("exportHandoff")) {
		t.Fatalf("the git.write welcome lacks exportHandoff: %v", caps)
	}
	repo := realRepo(t)
	localTab(t, gui, d, repo)
	id := startIn(t, write, map[string]any{"dir": repo})
	os.WriteFile(filepath.Join(repo, "new.txt"), []byte("carried over\n"), 0o644)
	if r := read.call(map[string]any{"type": "exportHandoff", "sessionId": id}); r["code"] != "refused" || !strings.Contains(r["message"].(string), "git.write") {
		t.Fatalf("plain token: %v, want refused", r)
	}
	h := okData(t, write.call(map[string]any{"type": "exportHandoff", "sessionId": id}))
	if at(h, "handoff.chat.sessionId") != id || at(h, "handoff.chat.dir") != repo {
		t.Fatalf("chat: %v", at(h, "handoff.chat"))
	}
	if at(h, "handoff.git.format") != float64(1) || at(h, "handoff.git.objectFormat") != "sha1" || at(h, "handoff.git.capture") != "per-file" {
		t.Fatalf("git: %v", at(h, "handoff.git"))
	}
	patch, _ := base64.StdEncoding.DecodeString(at(h, "handoff.git.patch").(string))
	if !strings.Contains(string(patch), "+carried over") {
		t.Fatalf("patch:\n%s", patch)
	}
}

// TestExportTrustedTabOnly: a web tab in a repo no local tab trusts, a
// live chat whose folder came from an import, and an archived chat are
// refused, and nothing is exported.
func TestExportTrustedTabOnly(t *testing.T) {
	d, _, write, _, _ := handoffDaemon(t)
	untrusted := realRepo(t)
	id := startIn(t, write, map[string]any{"dir": untrusted})
	if r := write.call(map[string]any{"type": "exportHandoff", "sessionId": id}); r["code"] != "refused" || !strings.Contains(r["message"].(string), "not trusted") {
		t.Fatalf("untrusted tab: %v, want refused", r)
	}

	repo := realRepo(t)
	sid := "7a1b2c3d-0000-4000-8000-0000000000b7"
	okData(t, write.call(map[string]any{"type": "import", "sessionId": sid, "dir": repo, "provider": "claude",
		"snapshot": map[string]any{"sessionId": sid, "provider": "claude"}}))
	if r := write.call(map[string]any{"type": "exportHandoff", "sessionId": sid}); r["code"] != "refused" || !strings.Contains(r["message"].(string), "archived") {
		t.Fatalf("archived chat: %v, want refused", r)
	}
	if r := d.chatUnarchive(withOrigin(t.Context(), model.OriginLocal), proto.ChatUnarchive{Chat: sid}); r.Code != "" {
		t.Fatal(r.Message)
	}
	if r := write.call(map[string]any{"type": "exportHandoff", "sessionId": sid}); r["code"] != "refused" {
		t.Fatalf("imported chat: %v, want refused", r)
	}
}
