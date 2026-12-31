package daemon

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/web"
)

// TestCloneFilesDaemon: a client lists a repo's ignored files, reads the
// picked one and brings it along with a clone; a refused file stops the
// clone and leaves nothing.
func TestCloneFilesDaemon(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("gitClone is served on Linux only")
	}
	url := cloneSource(t)
	d, gui, _, _, _ := cloneDaemon(t)
	path := filepath.Join(t.TempDir(), "web.json")
	f, err := web.GrantScope(path, web.FilesScope, true)
	must(t, err)
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil },
		Scopes: func() (map[string]string, error) { return f.Scopes, nil }, Chats: webHub{chatHub{d}, model.OriginWeb}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	c, _ := dialWebToken(t, strings.TrimPrefix(hs.URL, "http://"), gitWriteToken, f.Scopes[web.FilesScope])

	repo := realRepo(t)
	must(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(repo, ".env"), []byte("PORT=3000\n"), 0o600))
	localTab(t, gui, d, repo)
	chat := startIn(t, c, map[string]any{"dir": repo})

	l := c.call(map[string]any{"type": "listIgnoredFiles", "sessionId": chat})
	if got, _ := at(l, "data.ignoredFiles").([]any); len(got) != 1 || at(got[0], "path") != ".env" || at(got[0], "size") != 10.0 {
		t.Fatalf("listIgnoredFiles: %v", l)
	}
	text := at(c.call(map[string]any{"type": "fsReadFile", "sessionId": chat, "path": ".env"}), "data.text")
	clone := func(to, file string) map[string]any {
		return c.call(map[string]any{"type": "gitClone", "sessionId": chat, "url": url, "path": to, "files": []any{map[string]any{"path": file, "text": text}}})
	}
	if r := clone("deps", ".env"); r["ok"] != true {
		t.Fatalf("gitClone with files: %v", r)
	}
	if b, err := os.ReadFile(filepath.Join(repo, "deps", ".env")); err != nil || string(b) != "PORT=3000\n" {
		t.Errorf("the clone's .env: %q, %v", b, err)
	}
	if r := clone("again", ".mcp.json"); r["code"] != "refused" {
		t.Errorf("agent config: %v, want refused", r)
	}
	if _, err := os.Lstat(filepath.Join(repo, "again")); err == nil {
		t.Error("the refused clone is there")
	}
}
