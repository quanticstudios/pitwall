package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

const gitWriteToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// originRepo is a repository on main with one commit, and its bare origin.
func originRepo(t *testing.T) (dir, origin string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "T", "GIT_AUTHOR_EMAIL": "t@example.invalid", "GIT_COMMITTER_NAME": "T", "GIT_COMMITTER_EMAIL": "t@example.invalid"} {
		t.Setenv(k, v)
	}
	dir, _ = filepath.EvalSymlinks(t.TempDir())
	origin = filepath.Join(t.TempDir(), "origin.git")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "x"},
		{"init", "-q", "--bare", "-b", "main", origin}, {"remote", "add", "origin", origin}, {"push", "-q", "origin", "main"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir, origin
}

// TestWebGit: over the web protocol, the plain token reads a chat's git
// status and is refused a commit; the git.write token branches, commits
// one path and pushes it to origin, and is refused while another agent's
// turn runs in the checkout.
func TestWebGit(t *testing.T) {
	dir, origin := originRepo(t)
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, chatProvider(fake.Options{}))
	t.Cleanup(stop)
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil }, Chats: chatHub{d}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	addr := strings.TrimPrefix(hs.URL, "http://")

	plain := dialWeb(t, addr, "phone")
	r := plain.call(map[string]any{"type": "start", "dir": dir, "provider": "claude", "prompt": "hello"})
	chat, _ := at(r, "data.sessionId").(string)
	if chat == "" {
		t.Fatalf("start: %v", r)
	}
	waitTurns(t, chatHub{d}, chat, 1)
	if r := plain.call(map[string]any{"type": "gitStatus", "sessionId": chat}); at(r, "data.gitStatus.branch") != "main" {
		t.Fatalf("gitStatus: %v", r)
	}
	if r := plain.call(map[string]any{"type": "gitCommit", "sessionId": chat, "expectedBranch": "main", "message": "m"}); r["code"] != "refused" {
		t.Fatalf("gitCommit with the plain token: %v", r)
	}

	g, welcome := dialWebToken(t, addr, gitWriteToken)
	if caps, _ := welcome["capabilities"].([]any); !slices.Contains(caps, any(web.GitScope)) {
		t.Fatalf("welcome %v", welcome)
	}
	if r := g.call(map[string]any{"type": "createBranch", "sessionId": chat, "branch": "fix"}); r["ok"] != true {
		t.Fatalf("createBranch: %v", r)
	}
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o600)
	r = g.call(map[string]any{"type": "gitCommit", "sessionId": chat, "expectedBranch": "fix", "message": "Add a", "paths": []string{"a.txt"}})
	head, _ := at(r, "data.head").(string)
	if head == "" {
		t.Fatalf("gitCommit: %v", r)
	}
	if r := g.call(map[string]any{"type": "gitPush", "sessionId": chat, "expectedBranch": "fix", "expectedHead": head}); r["ok"] != true {
		t.Fatalf("gitPush: %v", r)
	}
	if out, err := exec.Command("git", "-C", origin, "rev-parse", "refs/heads/fix").Output(); err != nil || strings.TrimSpace(string(out)) != head {
		t.Fatalf("origin's fix is %q, %v; want %s", out, err, head)
	}

	d.mu.Lock()
	w := d.st.Chats[slices.IndexFunc(d.st.Chats, func(c model.Chat) bool { return c.ID == chat })].WorkspaceID
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: "other", Path: dir, Label: "the reviewer"})
	d.st.Activities = append(d.st.Activities, model.Activity{PaneID: "p", WorkspaceID: "other", State: model.StateWorking})
	d.mu.Unlock()
	r = g.call(map[string]any{"type": "switchBranch", "sessionId": chat, "branch": "main"})
	if r["code"] != "busy" || !strings.Contains(r["message"].(string), "the reviewer") {
		t.Fatalf("switchBranch while a turn runs: %v", r)
	}
	if w == "" {
		t.Fatal("the chat has no tab")
	}
}

// TestGitGuardAndBusy: a guarded tab's git push and merges meet the
// guard's deny list; busyIn names only agents in the same checkout, by
// their own pane's folder when it has one.
func TestGitGuardAndBusy(t *testing.T) {
	dir, _ := originRepo(t)
	other, _ := filepath.EvalSymlinks(t.TempDir())
	d, err := NewWith((&fakes{statsCalls: map[string]int{}}).options())
	if err != nil {
		t.Fatal(err)
	}
	d.st.Workspaces = []model.Workspace{{ID: "w", Path: dir, Label: "fix"}, {ID: "sub", Path: filepath.Join(dir, "pkg"), Label: "sub"}, {ID: "x", Path: other, Label: "elsewhere"}}
	d.st.Panes = []model.Pane{{ID: "g", WorkspaceID: "w", Env: []string{"PITWALL_GUARD=1"}}, {ID: "c", WorkspaceID: "x", Cwd: dir}}
	d.st.Activities = []model.Activity{{PaneID: "a", WorkspaceID: "sub", State: model.StateWorking}, {PaneID: "b", WorkspaceID: "x", State: model.StateWorking},
		{PaneID: "c", WorkspaceID: "x", State: model.StateWorking}}
	os.MkdirAll(filepath.Join(dir, "pkg"), 0o700)
	h := chatHub{d}
	for typ, refused := range map[string]bool{"gitPush": true, "mergePR": true, "createPR": true, "gitCommit": false, "switchBranch": false} {
		if err := h.guarded(web.GitRequest{Type: typ, SessionID: "none", ExpectedBranch: "fix", Branch: "x"}, "w"); (code(err) == "refused") != refused {
			t.Errorf("%s in a guarded tab: %v", typ, err)
		}
	}
	if err := h.guarded(web.GitRequest{Type: "gitPush", SessionID: "none"}, "x"); err != nil {
		t.Errorf("gitPush in an unguarded tab: %v", err)
	}
	if names := d.busyIn(context.Background(), checkoutOf(context.Background(), dir)); !slices.Equal(names, []string{"sub", "elsewhere"}) {
		t.Errorf("busyIn = %v", names)
	}
}

// TestGitPRWrites: createPR, editPR, mergePR's options and prChecks run
// the gh commands they should, in the tab's folder, and report the poll's
// failure.
func TestGitPRWrites(t *testing.T) {
	dir, _ := originRepo(t)
	exec.Command("git", "-C", dir, "switch", "-q", "-c", "fix").Run()
	var calls []string
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.GH = func(_ context.Context, at string, args ...string) ([]byte, error) {
		if at != dir {
			t.Errorf("gh ran in %q", at)
		}
		calls = append(calls, strings.Join(args, " "))
		return []byte("https://github.com/o/r/pull/9\n"), nil
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.st.Workspaces = []model.Workspace{{ID: "w", Path: dir, Branch: "fix"}}
	d.st.PRs = map[string]model.PR{"w": {Number: 9, State: model.PROpen, Head: "abc", Checks: []model.Check{
		{Name: "ci", State: model.CheckFail, Status: "action-required", URL: "https://ci", Started: time.Unix(1, 0)}}}}
	d.prs.seen = map[string]*prSeen{prKey(dir, "fix"): {err: forge.ErrRateLimited}}
	h := chatHub{d}
	ctx := context.Background()
	yes, no := true, false
	for _, r := range []web.GitRequest{
		{Type: "createPR", Title: "Fix it", Body: "Why", Draft: &yes},
		{Type: "editPR", Draft: &no},
		{Type: "mergePR", Method: "rebase", DeleteBranch: true},
	} {
		data, err := h.prWrite(ctx, r, dir, "w")
		if err != nil {
			t.Fatalf("%s: %v", r.Type, err)
		}
		if r.Type == "createPR" && data["url"] != "https://github.com/o/r/pull/9" {
			t.Fatalf("createPR data %v", data)
		}
	}
	want := []string{"pr create --head fix --title Fix it --body Why --draft", "pr ready 9", "pr merge 9 --rebase", "api --method DELETE repos/{owner}/{repo}/git/refs/heads/fix"}
	if !slices.Equal(calls, want) {
		t.Fatalf("gh calls\n%q\nwant\n%q", calls, want)
	}
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", Auto: true, DeleteBranch: true}, dir, "w"); code(err) != "unsupported" {
		t.Errorf("auto merge with deleteBranch: %v", err)
	}
	out, err := h.prChecks("w")
	data, _ := out["prChecks"].(map[string]any)
	if err != nil || data["workflowApprovalsRequired"] != 1 || data["fetchError"] != "rate-limited" || data["checks"].([]map[string]any)[0]["url"] != "https://ci" {
		t.Fatalf("prChecks %v, %v", data, err)
	}
}
