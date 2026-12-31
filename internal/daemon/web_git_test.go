package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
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
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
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
	if r := g.call(map[string]any{"type": "gitCommit", "sessionId": chat, "expectedBranch": "fix", "message": "Add a", "paths": []string{"a.txt"}}); r["code"] != "invalid" || !strings.Contains(r["message"].(string), "stage new files first") {
		t.Fatalf("gitCommit of an untracked file: %v", r)
	}
	if r := g.call(map[string]any{"type": "gitStage", "sessionId": chat, "paths": []string{"a.txt"}}); r["ok"] != true {
		t.Fatalf("gitStage: %v", r)
	}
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
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: "other", Path: dir, Label: "the reviewer", Name: "the reviewer", NameSet: true})
	d.st.Activities = append(d.st.Activities, model.Activity{PaneID: "p", WorkspaceID: "other", State: model.StateWorking})
	d.changed() // why: retitle renames an unnamed tab to its folder, as a late event did on Windows CI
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

// TestGitPRWrites: createPR, editPR and mergePR run the gh commands they
// should, each naming the tab's own repository, and an edit or merge pins
// the pull request GitHub has for the checkout's branch: two repositories
// with the same number each get their own, a number that differs from the
// one shown, a pull request shown for another repository than the
// checkout's remote now names, a head pushed after the client looked, a
// checkout that moved to another branch and a merge GitHub refuses all
// stop before anything is merged, and so does a merge with no
// expectedHead, even when pitwall's own cache moved to GitHub's head.
// deleteBranch with auto is unsupported, and in a tab not trusted for web
// access refused: nothing merges and no branch is deleted.
func TestGitPRWrites(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := prRepo(t, "a"), prRepo(t, "b")
	var calls []string
	views := map[string]int{"o/a": 9, "o/b": 9}
	failMerge, state, head := false, "OPEN", "abc"
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.GH = func(_ context.Context, at string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch {
		case args[0] == "pr" && args[1] == "view":
			return json.Marshal(map[string]any{"number": views[args[4]], "state": state, "headRefName": "fix", "headRefOid": head, "isCrossRepository": false})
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
	open := model.PR{Number: 9, State: model.PROpen, Head: "abc", URL: "https://github.com/o/a/pull/9", Checks: []model.Check{
		{Name: "ci", State: model.CheckFail, Status: "action-required", URL: "https://ci", Started: time.Unix(1, 0)}}}
	openB := open
	openB.URL = "https://github.com/O/B/pull/9"
	d.st.PRs = map[string]model.PR{"w": open, "w2": openB}
	d.prs.seen = map[string]*prSeen{prKey(a, "fix"): {err: forge.ErrRateLimited}}
	h := chatHub{d}
	ctx := context.Background()
	yes, no := true, false
	view := func(repo string) string {
		return "pr view fix --repo " + repo + " --json number,state,headRefName,headRefOid"
	}
	for _, c := range []struct {
		r   web.GitRequest
		dir string
		ws  string
	}{
		{web.GitRequest{Type: "createPR", Title: "Fix it", Body: "Why", Draft: &yes}, a, "w"},
		{web.GitRequest{Type: "editPR", Draft: &no}, a, "w"},
		{web.GitRequest{Type: "mergePR", Method: "rebase", ExpectedHead: "abc"}, b, "w2"},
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
		view("o/b"), "pr merge 9 --repo o/b --rebase --match-head-commit abc"}
	if !slices.Equal(calls, want) {
		t.Fatalf("gh calls\n%q\nwant\n%q", calls, want)
	}
	calls = nil
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", Auto: true, DeleteBranch: true, ExpectedHead: "abc"}, a, "w", nil); code(err) != "unsupported" || len(calls) != 0 {
		t.Fatalf("deleteBranch with auto: %v, gh %q", err, calls)
	}
	wantCode := map[bool]string{true: "refused", false: "unsupported"}[deletesBranches]
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", DeleteBranch: true, ExpectedHead: "abc"}, a, "w", nil); code(err) != wantCode || strings.Contains(strings.Join(calls, "\n"), "pr merge") {
		t.Fatalf("deleteBranch in an untrusted tab: %v, gh %q, want %s", err, calls, wantCode)
	}

	// The client saw abc; the poller and GitHub both moved on to def.
	calls, head = nil, "def"
	d.st.PRs["w"] = model.PR{Number: 9, State: model.PROpen, Head: "def", URL: open.URL}
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR"}, a, "w", nil); code(err) != "invalid" || strings.Contains(strings.Join(calls, "\n"), "pr merge") {
		t.Fatalf("merge with no expectedHead: %v, gh %q", err, calls)
	}
	calls = nil
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", ExpectedHead: "abc"}, a, "w", nil); code(err) != "conflict" || !slices.Equal(calls, []string{view("o/a")}) {
		t.Fatalf("merge of a head the client did not see: %v, gh %q", err, calls)
	}
	calls = nil
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", ExpectedHead: "def"}, a, "w", nil); err != nil || !strings.Contains(strings.Join(calls, "\n"), "--match-head-commit def") {
		t.Fatalf("merge of the expectedHead: %v, gh %q", err, calls)
	}
	state, head = "OPEN", "abc"
	d.st.PRs["w"] = open

	exec.Command("git", "-C", b, "remote", "set-url", "origin", "https://github.com/o/c.git").Run()
	views["o/c"], calls = 9, nil
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", ExpectedHead: "abc"}, b, "w2", nil); code(err) != "conflict" || len(calls) != 0 {
		t.Fatalf("merge after the checkout's remote changed: %v, gh %q", err, calls)
	}

	merge := web.GitRequest{Type: "mergePR", ExpectedHead: "abc"}
	calls, views["o/a"] = nil, 10
	if _, err := h.prWrite(ctx, merge, a, "w", nil); code(err) != "conflict" || !slices.Equal(calls, []string{view("o/a")}) {
		t.Fatalf("merge of a pull request numbered other than shown: %v, gh %q", err, calls)
	}
	calls, views["o/a"], failMerge = nil, 9, true
	if _, err := h.prWrite(ctx, merge, a, "w", nil); code(err) != "forge" || len(calls) != 2 || !strings.HasPrefix(calls[1], "pr merge 9 --repo o/a") {
		t.Fatalf("merge GitHub refuses: %v, gh %q", err, calls)
	}
	exec.Command("git", "-C", a, "switch", "-q", "-c", "other").Run()
	calls = nil
	if _, err := h.prWrite(ctx, web.GitRequest{Type: "mergePR", Method: "squash", ExpectedHead: "abc"}, a, "w", nil); code(err) != "conflict" || len(calls) != 0 {
		t.Fatalf("merge after the checkout switched branch: %v, gh %q", err, calls)
	}

	out, err := h.prChecks("w")
	data, _ := out["prChecks"].(map[string]any)
	if err != nil || data["workflowApprovalsRequired"] != 1 || data["fetchError"] != "rate-limited" || data["checks"].([]map[string]any)[0]["url"] != "https://ci" {
		t.Fatalf("prChecks %v, %v", data, err)
	}
}

// TestApproveWorkflows: approveWorkflows pins the pull request and its
// head as mergePR does, then approves only the runs on that head that wait
// for approval. A head pushed after the client looked approves nothing,
// and so does a pitwall without gh, or whose gh is missing.
func TestApproveWorkflows(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := prRepo(t, "a")
	var calls []string
	head := "abc"
	var ghErr error
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.GH = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch {
		case ghErr != nil:
			return nil, ghErr
		case args[0] == "pr" && args[1] == "view":
			return json.Marshal(map[string]any{"number": 9, "state": "OPEN", "headRefName": "fix", "headRefOid": head})
		case args[0] == "api" && args[1] != "-X":
			// GitHub's list, with a run on an older head that must not be approved.
			return []byte(`{"total_count": 3, "workflow_runs": [
				{"id": 11, "head_sha": "abc", "status": "action_required", "conclusion": null},
				{"id": 12, "head_sha": "abc", "status": "completed", "conclusion": "action_required"},
				{"id": 13, "head_sha": "old", "status": "action_required", "conclusion": null}]}`), nil
		}
		return nil, nil
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.st.Workspaces = []model.Workspace{{ID: "w", Path: a, Branch: "fix"}}
	d.st.PRs = map[string]model.PR{"w": {Number: 9, State: model.PROpen, Head: "abc", URL: "https://github.com/o/a/pull/9"}}
	h := chatHub{d}
	ctx := context.Background()
	approve := web.GitRequest{Type: "approveWorkflows", ExpectedHead: "abc"}

	data, err := h.prWrite(ctx, approve, a, "w", nil)
	want := []string{"pr view fix --repo o/a --json number,state,headRefName,headRefOid",
		"api repos/o/a/actions/runs?status=action_required&per_page=100&head_sha=abc",
		"api -X POST repos/o/a/actions/runs/11/approve", "api -X POST repos/o/a/actions/runs/12/approve"}
	if err != nil || data["approved"] != 2 || !slices.Equal(calls, want) {
		t.Fatalf("approve: %v, %v, gh\n%q\nwant\n%q", data, err, calls, want)
	}

	calls, head = nil, "def"
	if _, err := h.prWrite(ctx, approve, a, "w", nil); code(err) != "conflict" || len(calls) != 1 {
		t.Fatalf("approve after the head moved: %v, gh %q", err, calls)
	}

	calls, head, ghErr = nil, "abc", forge.ErrNoGH
	if _, err := h.prWrite(ctx, approve, a, "w", nil); code(err) != "unsupported" || len(calls) != 1 {
		t.Fatalf("approve with gh missing: %v, gh %q", err, calls)
	}
	d.o.GH = nil
	if _, err := h.prWrite(ctx, approve, a, "w", nil); code(err) != "unsupported" {
		t.Fatalf("approve on a pitwall without gh: %v", err)
	}

	// A guarded tab's deny list meets the approval as it will run.
	d.o.GH, ghErr, calls = o.GH, nil, nil
	if _, err := h.prWrite(ctx, approve, a, "w", denyCheck([]string{"gh api -X POST *"})); code(err) != "refused" || slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, "POST") }) {
		t.Fatalf("approve under a deny rule: %v, gh %q", err, calls)
	}
}

// TestRefreshPRBatchPoller: with a poller that reads only in batches, the
// poll loop runs, and refreshPR has it read the tab's pull request again
// at once, as with one per branch.
func TestRefreshPRBatchPoller(t *testing.T) {
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.PR = nil
	o.PRTick = time.Hour
	polled := make(chan []string, 4)
	o.PRs = func(_ context.Context, dirs []string) map[string]forge.Result {
		polled <- dirs
		return map[string]forge.Result{"/repo": {PR: &model.PR{Number: 1, State: model.PROpen}}}
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.st.Workspaces = []model.Workspace{{ID: "w", Path: "/repo", Branch: "fix"}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go d.prLoop(ctx)
	for i := range 2 {
		select {
		case dirs := <-polled:
			if !slices.Equal(dirs, []string{"/repo"}) {
				t.Fatalf("poll %d read %v", i, dirs)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("poll %d did not run", i)
		}
		if i == 0 {
			// why: a poke before the first poll publishes is overwritten by it (a follow-up).
			for start := time.Now(); ; time.Sleep(time.Millisecond) {
				d.mu.Lock()
				_, done := d.st.PRs["w"]
				if done {
					d.pokePR("w")
				}
				d.mu.Unlock()
				if done || time.Since(start) > 5*time.Second {
					break
				}
			}
		}
	}
}

// TestGitTurnLease: a git write and a turn's admission share the
// checkout's lease. A turn sent while a write holds it waits in the queue
// and starts when the write ends; a write while a turn is being admitted
// answers busy; and a write sees a running turn from the chat's own
// snapshot before the list has caught up. A chat with no live driver, as
// after a restart, starts its queued turn too.
func TestGitTurnLease(t *testing.T) {
	dir, _ := originRepo(t)
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, chatProvider(fake.Options{}))
	t.Cleanup(stop)
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil }, Chats: chatHub{d}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	addr := strings.TrimPrefix(hs.URL, "http://")
	g, _ := dialWebToken(t, addr, gitWriteToken)
	r := g.call(map[string]any{"type": "start", "dir": dir, "provider": "claude", "prompt": "hello"})
	chat, _ := at(r, "data.sessionId").(string)
	if chat == "" {
		t.Fatalf("start: %v", r)
	}
	h := chatHub{d}
	waitTurns(t, h, chat, 1)
	checkout := checkoutOf(context.Background(), dir)

	// A write first: the turn waits for it.
	release, ok := leases.write(checkout)
	if !ok {
		t.Fatal("the checkout's lease is held")
	}
	if r := g.call(map[string]any{"type": "send", "sessionId": chat, "text": "again"}); r["ok"] != true {
		t.Fatalf("send: %v", r)
	}
	time.Sleep(200 * time.Millisecond)
	if c := h.List(); c[slices.IndexFunc(c, func(c model.Chat) bool { return c.ID == chat })].Turns != 1 {
		t.Fatal("a turn started while a git write held the checkout")
	}
	release()
	waitTurns(t, h, chat, 2)

	// The same with no live driver, as after a restart: the turn still
	// starts once the write ends.
	d.mu.Lock()
	c := d.chats[chat]
	d.mu.Unlock()
	c.run(func() { c.stop("test") })
	if release, ok = leases.write(checkout); !ok {
		t.Fatal("the checkout's lease is held")
	}
	if r := g.call(map[string]any{"type": "send", "sessionId": chat, "text": "third"}); r["ok"] != true {
		t.Fatalf("send to a stopped chat: %v", r)
	}
	release()
	waitTurns(t, h, chat, 3)

	// A turn's admission first: the write answers busy.
	release, ok = leases.turn(checkout, nil)
	if !ok {
		t.Fatal("a turn was not admitted")
	}
	if r := g.call(map[string]any{"type": "createBranch", "sessionId": chat, "branch": "fix"}); r["code"] != "busy" {
		t.Fatalf("createBranch while a turn is admitted: %v", r)
	}
	release()

	// A running turn the list does not show yet still blocks the write.
	c.run(func() { c.snap.SessionState = session.StateRunning })
	if r := g.call(map[string]any{"type": "createBranch", "sessionId": chat, "branch": "fix"}); r["code"] != "busy" {
		t.Fatalf("createBranch while the chat's turn runs: %v", r)
	}
	c.run(func() { c.snap.SessionState = session.StateReady })
	if r := g.call(map[string]any{"type": "createBranch", "sessionId": chat, "branch": "fix"}); r["ok"] != true {
		t.Fatalf("createBranch once idle: %v", r)
	}
}

// TestPaneSendGitLease: a prompt for an agent's pane waits in its queue
// while a git write holds its checkout, is typed once the write ends, and
// then keeps writes out until the agent's hook says it works, or past
// paneAdmit when it never does.
func TestPaneSendGitLease(t *testing.T) {
	d, p := agyPaneDaemon(t, model.StateCompleted, agyScreenFixture(t, "antigravity-idle.txt"))
	cwd := t.TempDir()
	d.mu.Lock()
	d.st.Panes[0].Cwd = cwd
	d.mu.Unlock()
	checkout := checkoutOf(context.Background(), cwd)
	release, ok := leases.write(checkout)
	if !ok {
		t.Fatal("the checkout's lease is held")
	}
	r, _ := d.chatRequest(context.Background(), proto.ChatSend{Chat: "a", Text: "add a test"})
	if res := r.(proto.ChatResult); res.Code != "" {
		t.Fatalf("send while a git write runs: %+v", res)
	}
	time.Sleep(200 * time.Millisecond)
	if got := p.got(); got != "" {
		t.Fatalf("typed %q while a git write ran", got)
	}
	release()
	if got := gotAfter(t, p, 0, len("add a test")); !strings.Contains(got, "add a test") {
		t.Fatalf("typed %q after the write ended", got)
	}
	time.Sleep(200 * time.Millisecond)
	if _, ok := leases.write(checkout); ok {
		t.Fatal("a git write started before the agent said it works")
	}
	// The fakes' Derive reads a payload as the state it names.
	must(t, d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderAntigravity, Payload: []byte(model.StateWorking)}))
	release, ok = leases.write(checkout)
	if !ok {
		t.Fatal("the agent said it works and git writes still wait")
	}
	release()

	// An agent that never says it works holds writes off paneAdmit only.
	d.mu.Lock() // holdCheckout reads paneAdmit under it
	old := paneAdmit
	paneAdmit = 300 * time.Millisecond
	t.Cleanup(func() { d.mu.Lock(); paneAdmit = old; d.mu.Unlock() })
	a := &d.st.Activities[d.activityIndex("a")]
	a.State, a.UpdatedAt = model.StateCompleted, time.Now()
	d.mu.Unlock()
	n := len(p.got())
	r, _ = d.chatRequest(context.Background(), proto.ChatSend{Chat: "a", Text: "and another"})
	if res := r.(proto.ChatResult); res.Code != "" {
		t.Fatalf("second send: %+v", res)
	}
	gotAfter(t, p, n, len("and another"))
	if _, ok := leases.write(checkout); ok {
		t.Fatal("a git write started right after the second prompt")
	}
	waitUntil(t, "paneAdmit to pass", func() bool {
		release, ok := leases.write(checkout)
		if ok {
			release()
		}
		return ok
	})
}

// TestStartFetchBaseAndPR: start's fetchBase makes the worktree from
// origin's base as origin has it now, ahead of the local branch; pr makes
// it from that pull request; and both refuse what they cannot mean.
func TestStartFetchBaseAndPR(t *testing.T) {
	dir, origin := originRepo(t)
	other := filepath.Join(t.TempDir(), "other")
	for _, args := range [][]string{{"clone", "-q", origin, other}, {"-C", other, "commit", "-q", "--allow-empty", "-m", "newer"}, {"-C", other, "push", "-q", "origin", "main"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	newer, _ := exec.Command("git", "-C", other, "rev-parse", "HEAD").Output()
	var froms []model.WorktreeFrom
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.RepoRoot = gitstat.RepoRoot
		o.AddWorktree = func(ctx context.Context, root, name string, from model.WorktreeFrom) (string, string, error) {
			froms = append(froms, from)
			if from.Kind == model.FromPR { // no GitHub here: stand in a new branch for the pull request's
				from = model.WorktreeFrom{}
			}
			return gitstat.AddWorktree(ctx, root, name, from)
		}
	})
	t.Cleanup(stop)
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, Chats: chatHub{d}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	c := dialWeb(t, strings.TrimPrefix(hs.URL, "http://"), "arke")

	r := c.call(map[string]any{"type": "start", "dir": dir, "provider": "claude", "worktree": "fresh", "fetchBase": true})
	if r["ok"] != true {
		t.Fatalf("start with fetchBase: %v", r)
	}
	wt := filepath.Join(dir, ".worktrees", "fresh")
	if head, _ := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output(); string(head) != string(newer) {
		t.Fatalf("worktree at %s, want origin's %s", head, newer)
	}
	r = c.call(map[string]any{"type": "start", "dir": dir, "provider": "claude", "pr": 7})
	if r["ok"] != true || len(froms) != 2 || froms[1] != (model.WorktreeFrom{Kind: model.FromPR, PR: 7}) {
		t.Fatalf("start with pr: %v, worktrees from %+v", r, froms)
	}
	for _, bad := range []map[string]any{
		{"fetchBase": true}, // no worktree
		{"worktree": "x", "fetchBase": true, "branch": "main"},
		{"pr": 7, "base": "main"},
		{"pr": -1},
	} {
		f := map[string]any{"type": "start", "dir": dir, "provider": "claude"}
		maps.Copy(f, bad)
		if r := c.call(f); r["code"] != "invalid" {
			t.Errorf("start %v: %v", bad, r)
		}
	}
}
