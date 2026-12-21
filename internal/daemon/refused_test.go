package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// TestRefusedCommandsAbsent: every command the ENG-3894 designs bring
// back later, and the ones they keep refused, is still absent from
// welcome.capabilities and answers unsupported, even to the git.write
// token; a selective gitCommit of a new file answers "stage new files
// first". exportHandoff is served on Linux since step 7
// (TestWebExportHandoff), and stays refused on the other OSes. mergePR's
// deleteBranch (step 3) is offered only where it is served. It runs in
// every OS's gating job.
func TestRefusedCommandsAbsent(t *testing.T) {
	dir, _ := originRepo(t)
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.GH = func(_ context.Context, _ string, args ...string) ([]byte, error) {
			t.Errorf("gh %v ran for a refused command", args)
			return nil, errors.New("no gh here")
		}
	})
	t.Cleanup(stop)
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil }, Chats: webHub{chatHub{d}, "web"}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	g, welcome := dialWebToken(t, strings.TrimPrefix(hs.URL, "http://"), gitWriteToken)
	caps, _ := welcome["capabilities"].([]any)
	r := g.call(map[string]any{"type": "start", "dir": dir, "provider": "claude", "prompt": "hello"})
	chat, _ := at(r, "data.sessionId").(string)
	if chat == "" {
		t.Fatalf("start: %v", r)
	}
	refused := []map[string]any{
		{"type": "worktreeSetup", "sessionId": chat},
		{"type": "cancelWorktreeSetup", "sessionId": chat},
		{"type": "exportHandoff", "sessionId": chat},
		{"type": "applyHandoff", "root": dir, "handoff": "x"},
	}
	if runtime.GOOS != "linux" { // removeWorktree (web_remove_test.go), the fs commands (fs.md) and gitClone (web_clone_test.go) are served on Linux only
		refused = append(refused,
			map[string]any{"type": "removeWorktree", "sessionId": chat},
			map[string]any{"type": "gitClone", "sessionId": chat, "url": "https://example.invalid/r.git", "path": "r"},
			map[string]any{"type": "fsListDir", "sessionId": chat, "path": "."},
			map[string]any{"type": "fsReadFile", "sessionId": chat, "path": "a.txt"},
			map[string]any{"type": "fsSearchContent", "sessionId": chat, "query": "x"},
			map[string]any{"type": "fsWriteFile", "sessionId": chat, "path": "a.txt", "text": "x"})
	}
	for _, frame := range refused {
		typ := frame["type"].(string)
		if typ == "exportHandoff" && runtime.GOOS == "linux" {
			continue
		}
		if slices.Contains(caps, any(typ)) {
			t.Errorf("welcome.capabilities offers %s", typ)
		}
		if r := g.call(frame); r["ok"] != false || r["code"] != "unsupported" {
			t.Errorf("%s: %v, want unsupported", typ, r)
		}
	}
	if out, err := exec.Command("git", "-C", dir, "remote", "set-url", "origin", "git@github.com:owner/repo.git").CombinedOutput(); err != nil {
		t.Fatalf("set-url: %v %s", err, out)
	}
	head, _ := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	// why: step 3 serves deleteBranch where its tests gate the merge; it stays refused elsewhere.
	if slices.Contains(caps, any("deleteBranch")) != deletesBranches {
		t.Errorf("welcome.capabilities offers deleteBranch: %v, want %v", !deletesBranches, deletesBranches)
	}
	if r := g.call(map[string]any{"type": "mergePR", "sessionId": chat, "number": 1, "expectedHead": strings.TrimSpace(string(head)), "deleteBranch": true}); !deletesBranches && (r["code"] != "unsupported" || !strings.Contains(fmt.Sprint(r["message"]), "deleteBranch")) {
		t.Errorf("mergePR with deleteBranch: %v, want unsupported", r)
	}
	os.WriteFile(filepath.Join(dir, "new.txt"), []byte("n\n"), 0o600)
	if r := g.call(map[string]any{"type": "gitCommit", "sessionId": chat, "expectedBranch": "main", "message": "Add", "paths": []string{"new.txt"}}); r["code"] != "invalid" || !strings.Contains(r["message"].(string), "stage new files first") {
		t.Errorf("gitCommit of a new file: %v, want stage new files first", r)
	}
}
