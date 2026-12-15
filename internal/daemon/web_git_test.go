package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/gitstat"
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

// TestGitGuardAndBusy: a guarded tab's git writes meet the guard's deny
// list and [agents] guard_deny as the exact commands they run, so a rule
// for one stage, unstage or commit refuses that one alone and leaves
// nothing staged; busyIn names only agents in the same checkout, by their
// own pane's folder when it has one.
func TestGitGuardAndBusy(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	os.MkdirAll(filepath.Join(cfg, "pitwall"), 0o700)
	os.WriteFile(filepath.Join(cfg, "pitwall", "config.toml"), []byte(`[agents]
guard_deny = ["git add -A -- secret*", "git restore --staged -- keep*", "git commit --file=- --only -- *.env"]
`), 0o600)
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
	if h.guardCheck("none", "x") != nil {
		t.Error("an unguarded tab's writes meet the guard")
	}
	check := h.guardCheck("none", "w")
	for cmd, refused := range map[string]bool{
		"git push --set-upstream -- origin HEAD:refs/heads/fix": true, "gh pr merge 9 --repo o/r --squash --match-head-commit abc": true,
		"gh pr create --repo o/r --head fix --title t --body b": true, "git switch --no-guess --end-of-options x": false, "git commit --file=-": false,
	} {
		if err := check(strings.Fields(cmd)); (code(err) == "refused") != refused {
			t.Errorf("%s in a guarded tab: %v", cmd, err)
		}
	}
	for _, f := range []string{"secret.txt", "ok.txt", "keep.txt", "x.env"} {
		os.WriteFile(filepath.Join(dir, f), []byte(f), 0o600)
	}
	ctx := gitstat.WithCheck(context.Background(), check)
	for _, c := range []struct {
		paths   []string
		unstage bool
		refused bool
	}{{[]string{"secret.txt"}, false, true}, {[]string{"ok.txt", "keep.txt"}, false, false}, {[]string{"keep.txt"}, true, true}, {[]string{"ok.txt"}, true, false}} {
		if err := gitstat.StageFiles(ctx, dir, c.paths, c.unstage); (code(gitError(err)) == "refused") != c.refused {
			t.Errorf("stage %v unstage %v: %v", c.paths, c.unstage, err)
		}
	}
	if _, err := gitstat.CommitPaths(ctx, dir, "main", "m", []string{"x.env"}); code(gitError(err)) != "refused" {
		t.Errorf("commit of x.env: %v", err)
	}
	if out, _ := exec.Command("git", "-C", dir, "status", "--porcelain", "--", "x.env").Output(); strings.TrimSpace(string(out)) != "?? x.env" {
		t.Errorf("x.env after the refused commit: %q", out)
	}
	if names := d.busyIn(context.Background(), checkoutOf(context.Background(), dir)); !slices.Equal(names, []string{"sub", "elsewhere"}) {
		t.Errorf("busyIn = %v", names)
	}
}

// prRepo is a checkout of github.com/o/<name> on branch fix.
func prRepo(t *testing.T, name string) string {
	dir, _ := originRepo(t)
	for _, args := range [][]string{{"remote", "set-url", "origin", "https://github.com/o/" + name + ".git"}, {"switch", "-q", "-c", "fix"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

// TestGitPRWrites: createPR, editPR and mergePR's options run the gh
// commands they should, each naming the tab's own repository, and an edit
// or merge pins the pull request GitHub has for the checkout's branch:
// two repositories with the same number each get their own, a number that
// differs from the one shown, a checkout that moved to another branch and
// a merge GitHub refuses all stop before anything is merged or deleted.
func TestGitPRWrites(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := prRepo(t, "a"), prRepo(t, "b")
	var calls []string
	views := map[string]int{"o/a": 9, "o/b": 9}
	failMerge := false
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.GH = func(_ context.Context, at string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch {
		case args[0] == "pr" && args[1] == "view":
			return json.Marshal(map[string]any{"number": views[args[4]], "state": "OPEN", "headRefName": args[2], "headRefOid": "abc", "isCrossRepository": false})
		case args[0] == "pr" && args[1] == "merge" && failMerge:
			return nil, errors.New(`GraphQL: Required status check "ci" is failing`)
		}
		return []byte("https://github.com/o/a/pull/9\n"), nil
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.st.Workspaces = []model.Workspace{{ID: "w", Path: a, Branch: "fix"}, {ID: "w2", Path: b, Branch: "fix"}}
	open := model.PR{Number: 9, State: model.PROpen, Head: "abc", Checks: []model.Check{
		{Name: "ci", State: model.CheckFail, Status: "action-required", URL: "https://ci", Started: time.Unix(1, 0)}}}
	d.st.PRs = map[string]model.PR{"w": open, "w2": open}
	d.prs.seen = map[string]*prSeen{prKey(a, "fix"): {err: forge.ErrRateLimited}}
	h := chatHub{d}
	ctx := context.Background()
	yes, no := true, false
	view := func(repo string) string {
		return "pr view fix --repo " + repo + " --json number,state,headRefName,headRefOid,isCrossRepository"
	}
	for _, c := range []struct {
		r   web.GitRequest
		dir string
		ws  string
	}{
		{web.GitRequest{Type: "createPR", Title: "Fix it", Body: "Why", Draft: &yes}, a, "w"},
		{web.GitRequest{Type: "editPR", Draft: &no}, a, "w"},
		{web.GitRequest{Type: "mergePR", Method: "rebase", DeleteBranch: true}, b, "w2"},
	} {
		data, err := h.prWrite(ctx, c.r, c.dir, c.ws, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.r.Type, err)
		}
		if c.r.Type == "createPR" && data["url"] != "https://github.com/o/a/pull/9" {
			t.Fatalf("createPR data %v", data)
		}
	}
	want := []string{"pr create --repo o/a --head fix --title Fix it --body Why --draft", view("o/a"), "pr ready 9 --repo o/a",
		view("o/b"), "pr merge 9 --repo o/b --rebase --match-head-commit abc", "api --method DELETE repos/o/b/git/refs/heads/fix"}
	if !slices.Equal(calls, want) {
		t.Fatalf("gh calls\n%q\nwant\n%q", calls, want)
	}

	merge := web.GitRequest{Type: "mergePR", DeleteBranch: true}
	calls, views["o/a"] = nil, 10
	if _, err := h.prWrite(ctx, merge, a, "w", nil); code(err) != "conflict" || !slices.Equal(calls, []string{view("o/a")}) {
		t.Fatalf("merge of a pull request numbered other than shown: %v, gh %q", err, calls)
	}
	calls, views["o/a"], failMerge = nil, 9, true
	if _, err := h.prWrite(ctx, merge, a, "w", nil); code(err) != "forge" || len(calls) != 2 || !strings.HasPrefix(calls[1], "pr merge 9 --repo o/a") {
		t.Fatalf("merge GitHub refuses: %v, gh %q", err, calls)
	}
	calls = nil
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", Auto: true, DeleteBranch: true}, a, "w", nil); code(err) != "unsupported" {
		t.Errorf("auto merge with deleteBranch: %v", err)
	}
	exec.Command("git", "-C", a, "switch", "-q", "-c", "other").Run()
	calls = nil
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", Method: "squash"}, a, "w", nil); code(err) != "conflict" || len(calls) != 0 {
		t.Fatalf("merge after the checkout switched branch: %v, gh %q", err, calls)
	}

	out, err := h.prChecks("w")
	data, _ := out["prChecks"].(map[string]any)
	if err != nil || data["workflowApprovalsRequired"] != 1 || data["fetchError"] != "rate-limited" || data["checks"].([]map[string]any)[0]["url"] != "https://ci" {
		t.Fatalf("prChecks %v, %v", data, err)
	}
}

// TestRefreshPRBatchPoller: refreshPR makes the tab's pull request due now
// with a poller that reads only in batches, as with one per branch.
func TestRefreshPRBatchPoller(t *testing.T) {
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.PR = nil
	o.PRs = func(context.Context, []string) map[string]forge.Result { return nil }
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.st.Workspaces = []model.Workspace{{ID: "w", Path: "/repo", Branch: "fix"}}
	seen := &prSeen{at: time.Now()}
	d.prs.seen[prKey("/repo", "fix")] = seen
	d.mu.Lock()
	d.pokePR("w")
	d.mu.Unlock()
	select {
	case <-d.prs.wake:
	default:
		t.Fatal("refreshPR did not wake the poller")
	}
	if !seen.at.IsZero() {
		t.Fatal("refreshPR left the pull request not due")
	}
}
