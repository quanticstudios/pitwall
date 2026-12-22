//go:build linux

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/web"
)

// delRepo is a trusted tab on branch fix of github.com/o/a, whose pull
// request #9 is open at head. Its ssh, from the person's global config,
// reaches a local bare repository, which has fix at head.
type delRepo struct {
	t                *testing.T
	dir, bare, head  string
	other            string // a second bare repository, github.com:o/other
	h                chatHub
	calls            []string
	merged           bool
	confirm, list    func() ([]byte, error) // gh pr view <n> and gh pr list --base; nil for GitHub's usual answer
	headList         func() ([]byte, error) // gh pr list --head; nil for GitHub's usual answer
	afterMergeHook   func()
	hang, sshTouched string
	mergeCtxErr      error // the merge's context's error after afterMergeHook ran
}

func newDelRepo(t *testing.T) *delRepo {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir, bare := originRepo(t)
	gitIn(t, dir, "remote", "set-url", "origin", "git@github.com:o/a.git")
	gitIn(t, dir, "switch", "-q", "-c", "fix")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "fix")
	gitIn(t, dir, "push", "-q", bare, "fix")
	x := &delRepo{t: t, dir: dir, bare: bare, head: revOf(t, dir, "HEAD"), other: filepath.Join(t.TempDir(), "other.git")}
	gitIn(t, dir, "init", "-q", "--bare", x.other)
	gitIn(t, dir, "push", "-q", x.other, "fix")
	tmp := t.TempDir()
	x.hang, x.sshTouched = filepath.Join(tmp, "hang"), filepath.Join(tmp, "ssh-ran")
	ssh := filepath.Join(tmp, "ssh")
	script := fmt.Sprintf("#!/bin/sh\ntouch '%s'\n[ -e '%s' ] && sleep 20\nfor a; do last=$a; done\nrepo='%s'\ncase $last in *o/other*) repo='%s' ;; esac\ncase $last in\ngit-receive-pack*) exec git receive-pack \"$repo\" ;;\ngit-upload-pack*) exec git upload-pack \"$repo\" ;;\nesac\nexit 1\n", x.sshTouched, x.hang, bare, x.other)
	if err := os.WriteFile(ssh, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(tmp, "gitconfig")
	if err := os.WriteFile(global, []byte("[core]\n\tsshCommand = "+ssh+"\n[ssh]\n\tvariant = simple\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.GH = func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		x.calls = append(x.calls, strings.Join(args, " "))
		state := map[bool]string{false: "OPEN", true: "MERGED"}[x.merged]
		switch {
		case args[0] == "pr" && args[1] == "view" && args[2] == "fix":
			return json.Marshal(map[string]any{"number": 9, "state": state, "headRefName": "fix", "headRefOid": x.head})
		case args[0] == "pr" && args[1] == "merge":
			x.merged = true
			if x.afterMergeHook != nil {
				x.afterMergeHook()
			}
			x.mergeCtxErr = ctx.Err()
			return nil, nil
		case args[0] == "pr" && args[1] == "view" && x.confirm != nil:
			return x.confirm()
		case args[0] == "pr" && args[1] == "view":
			return json.Marshal(map[string]any{"state": state, "headRefName": "fix", "headRefOid": x.head, "isCrossRepository": false})
		case args[0] == "pr" && args[1] == "list" && slices.Contains(args, "--head") && x.headList != nil:
			return x.headList()
		case args[0] == "pr" && args[1] == "list" && slices.Contains(args, "--head"):
			return []byte("[]"), nil
		case args[0] == "pr" && args[1] == "list" && x.list != nil:
			return x.list()
		case args[0] == "pr" && args[1] == "list":
			return []byte("[]"), nil
		}
		return nil, errors.New("unexpected gh " + strings.Join(args, " "))
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	top := repoTop(dir, dir)
	if top == nil {
		t.Fatal("the repo is not trusted")
	}
	d.st.Workspaces = []model.Workspace{{ID: "w", Path: dir, Branch: "fix", Trust: top}}
	d.st.PRs = map[string]model.PR{"w": {Number: 9, State: model.PROpen, Head: x.head, URL: "https://github.com/o/a/pull/9"}}
	x.h = chatHub{d}
	return x
}

func revOf(t *testing.T, dir, ref string) string {
	out, _ := exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", ref).Output()
	return strings.TrimSpace(string(out))
}

// merge sends mergePR with deleteBranch at x.head, through check when set.
func (x *delRepo) merge(ctx context.Context, check func([]string) error) (map[string]any, error) {
	if check != nil {
		ctx = gitstat.WithCheck(ctx, check)
	}
	x.calls = nil
	return x.h.prWrite(ctx, web.GitRequest{Type: "mergePR", DeleteBranch: true, ExpectedHead: x.head}, x.dir, "w", check)
}

// remoteFix is the bare repository's fix, "" when it has none.
func (x *delRepo) remoteFix() string { return revOf(x.t, x.bare, "refs/heads/fix") }

func (x *delRepo) wantKept(data map[string]any, err error, why string) {
	x.t.Helper()
	if err != nil || data["merged"] == false || !strings.Contains(fmt.Sprint(data["branchKept"]), why) || data["branchDeleted"] != nil || data["branchUnknown"] != nil {
		x.t.Fatalf("got %v, %v; want merged with branchKept %q", data, err, why)
	}
	if x.remoteFix() != x.head {
		x.t.Fatalf("the remote's fix is %q, want it kept at %s", x.remoteFix(), x.head)
	}
}

// TestDeleteBranchDeletes: a merged pull request's branch is deleted from
// the base repository by a leased push, after the merge is confirmed and
// no open pull request is based on it, with exactly these gh commands.
func TestDeleteBranchDeletes(t *testing.T) {
	x := newDelRepo(t)
	data, err := x.merge(context.Background(), nil)
	if err != nil || data["merged"] != true || data["branchDeleted"] != true || data["alreadyMerged"] != nil {
		t.Fatalf("got %v, %v; want merged and deleted", data, err)
	}
	if x.remoteFix() != "" {
		t.Fatal("the remote's fix is still there")
	}
	if revOf(t, x.dir, "refs/heads/fix") != x.head {
		t.Fatal("the local branch went with it")
	}
	want := []string{"pr view fix --repo o/a --json number,state,headRefName,headRefOid", "pr merge 9 --repo o/a --squash --match-head-commit " + x.head,
		"pr view 9 --repo o/a --json state,headRefName,headRefOid,isCrossRepository", "pr list --repo o/a --base fix --state open --json number",
		"pr list --repo o/a --head fix --state open --json number"}
	if !slices.Equal(x.calls, want) {
		t.Fatalf("gh calls\n%q\nwant\n%q", x.calls, want)
	}
}

// TestDeleteBranchLeaseMoved: a push to the branch after the merge check
// makes the leased push fail; the branch is intact and kept as moved (R1).
func TestDeleteBranchLeaseMoved(t *testing.T) {
	x := newDelRepo(t)
	var late string
	x.list = func() ([]byte, error) { // why: from elsewhere, so the tab's own branch stays at the merged head
		late = strings.TrimSpace(gitIn(t, x.dir, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "late"))
		gitIn(t, x.dir, "push", "-q", x.bare, late+":refs/heads/fix")
		return []byte("[]"), nil
	}
	data, err := x.merge(context.Background(), nil)
	if err != nil || data["branchKept"] != "moved" || x.remoteFix() != late {
		t.Fatalf("got %v, %v, remote at %s; want kept: moved", data, err, x.remoteFix())
	}
}

// TestDeleteBranchQueued: gh pr merge succeeded and the pull request is
// still open, queued: nothing is pushed (R2).
func TestDeleteBranchQueued(t *testing.T) {
	x := newDelRepo(t)
	x.afterMergeHook = func() { x.merged = false }
	data, err := x.merge(context.Background(), nil)
	if err != nil || data["merged"] != false || data["branchKept"] != "queued" || x.remoteFix() != x.head {
		t.Fatalf("got %v, %v; want queued", data, err)
	}
	if _, err := os.Stat(x.sshTouched); err == nil {
		t.Fatal("git reached the remote for a queued merge")
	}
}

// TestDeleteBranchAuto: auto with deleteBranch answers unsupported and
// runs no gh (R7).
func TestDeleteBranchAuto(t *testing.T) {
	x := newDelRepo(t)
	x.calls = nil
	_, err := x.h.prWrite(context.Background(), web.GitRequest{Type: "mergePR", DeleteBranch: true, Auto: true, ExpectedHead: x.head}, x.dir, "w", nil)
	if code(err) != "unsupported" || len(x.calls) != 0 {
		t.Fatalf("auto with deleteBranch: %v, gh %q", err, x.calls)
	}
}

// TestDeleteBranchForkRefused: a cross-repository pull request's branch is
// never deleted (R8).
func TestDeleteBranchForkRefused(t *testing.T) {
	x := newDelRepo(t)
	x.confirm = func() ([]byte, error) {
		return json.Marshal(map[string]any{"state": "MERGED", "headRefName": "fix", "headRefOid": x.head, "isCrossRepository": true})
	}
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "fork")
}

// TestDeleteBranchStackedBase: another open pull request based on the
// branch keeps it, and the answer names that pull request (R9).
func TestDeleteBranchStackedBase(t *testing.T) {
	x := newDelRepo(t)
	x.list = func() ([]byte, error) { return []byte(`[{"number": 12}, {"number": 14}]`), nil }
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "base of open pull requests: #12, #14")
}

// TestDeleteBranchSharedHead: another open pull request from the same
// branch, to another base, keeps it, since deleting the branch would close
// that pull request; the one being merged is not counted.
func TestDeleteBranchSharedHead(t *testing.T) {
	x := newDelRepo(t)
	x.headList = func() ([]byte, error) { return []byte(`[{"number": 9}, {"number": 15}]`), nil }
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "head of open pull requests: #15")

	x = newDelRepo(t)
	x.headList = func() ([]byte, error) { return []byte(`[{"number": 9}]`), nil }
	if data, err := x.merge(context.Background(), nil); err != nil || data["branchDeleted"] != true {
		t.Fatalf("only the merged pull request on the branch: %v, %v; want deleted", data, err)
	}
}

// TestDeleteBranchOtherTab: another tab on the branch, in the same folder
// or in another clone of the repository, keeps it, since that tab's next
// push would recreate it with no pull request; a tab on another branch
// does not.
func TestDeleteBranchOtherTab(t *testing.T) {
	x := newDelRepo(t)
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Name: "review", NameSet: true, Path: x.dir, Branch: "fix"})
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: review")

	// why: the PR cache drops entries and starts empty after a restart, so a clone is known by its remotes.
	x = newDelRepo(t)
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "clone", Path: cloneOf(t, "https://github.com/O/A.git"), Branch: "fix"})
	data, err = x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: clone")

	x = newDelRepo(t)
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "unrelated", Path: cloneOf(t, "git@github.com:o/b.git"), Branch: "fix"})
	if data, err := x.merge(context.Background(), nil); err != nil || data["branchDeleted"] != true {
		t.Fatalf("a tab on fix of another repository: %v, %v; want deleted", data, err)
	}

	x = newDelRepo(t)
	main := cloneOf(t, "git@github.com:o/a.git")
	gitIn(t, main, "symbolic-ref", "HEAD", "refs/heads/main")
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Path: main, Branch: "main"})
	if data, err := x.merge(context.Background(), nil); err != nil || data["branchDeleted"] != true {
		t.Fatalf("a tab on another branch: %v, %v; want deleted", data, err)
	}
}

// TestDeleteBranchStaleCache: the cached branch, repository and folder
// are only hints; git in each tab's folder decides (ENG-4016). A tab the
// cache puts on the branch that has since left it, or whose pane is now
// in an unrelated repository, does not keep it; one in this folder whose
// cache names another branch does.
func TestDeleteBranchStaleCache(t *testing.T) {
	x := newDelRepo(t)
	left := cloneOf(t, "git@github.com:o/a.git")
	gitIn(t, left, "symbolic-ref", "HEAD", "refs/heads/main")
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "left", Path: left, Branch: "fix"})
	x.h.d.st.PRs["v"] = model.PR{Number: 9, State: model.PROpen, URL: "https://github.com/o/a/pull/9"}
	if data, err := x.merge(context.Background(), nil); err != nil || data["branchDeleted"] != true {
		t.Fatalf("a tab cached on fix whose checkout left it: %v, %v; want deleted", data, err)
	}

	x = newDelRepo(t)
	x.h.d.st.Panes = append(x.h.d.st.Panes, model.Pane{ID: "p", Cwd: cloneOf(t, "git@github.com:o/b.git")})
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "elsewhere", Path: x.dir, Branch: "fix",
		ActiveTab: "t", Tabs: []model.Tab{{ID: "t", Layout: layout.Leaf("p")}}})
	if data, err := x.merge(context.Background(), nil); err != nil || data["branchDeleted"] != true {
		t.Fatalf("a tab cached in this folder whose pane is in another repository: %v, %v; want deleted", data, err)
	}

	x = newDelRepo(t)
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "here", Path: x.dir, Branch: "main"})
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: here")
}

// TestDeleteBranchPresenceUnknown: when git cannot say whether the remote
// has the branch, the answer is branchUnknown, not branchKept, which says
// the branch is there (ENG-4016).
func TestDeleteBranchPresenceUnknown(t *testing.T) {
	x := newDelRepo(t)
	x.afterMergeHook = func() {
		if err := os.Rename(x.bare, x.bare+".away"); err != nil {
			t.Fatal(err)
		}
	}
	data, err := x.merge(context.Background(), nil)
	if err != nil || data["merged"] != true || !strings.Contains(fmt.Sprint(data["branchUnknown"]), "cannot tell whether") || data["branchKept"] != nil || data["branchDeleted"] != nil {
		t.Fatalf("got %v, %v; want merged with branchUnknown", data, err)
	}
}

// TestDeleteBranchEndedLookup: a request that ends while the first
// ls-remote runs answers branchUnknown, not branchKept: nobody has said
// the branch is there (ENG-4021).
func TestDeleteBranchEndedLookup(t *testing.T) {
	x := newDelRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	x.afterMergeHook = func() {
		must(t, os.WriteFile(x.hang, nil, 0o600)) // the ls-remote is the first to reach ssh, and hangs there
		go func() {
			for ctx.Err() == nil {
				if _, err := os.Stat(x.sshTouched); err == nil {
					cancel()
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}
	data, err := x.merge(ctx, nil)
	if err != nil || data["merged"] != true || !strings.Contains(fmt.Sprint(data["branchUnknown"]), "cannot tell whether") || data["branchKept"] != nil || data["branchDeleted"] != nil {
		t.Fatalf("got %v, %v; want merged with branchUnknown", data, err)
	}
}

// TestDeleteBranchPaneMoved: a tab that changed folder and started a long
// command keeps its old cached folder until the prompt returns, so the
// pane is asked for its folder now, in both checks. The cached folder
// counts too: a command such as make -C has a folder of its own while its
// shell stays on the branch (ENG-4021).
func TestDeleteBranchPaneMoved(t *testing.T) {
	const onBranch, unrelated = "git@github.com:o/a.git", "git@github.com:o/b.git"
	tab := func(x *delRepo, cached, live string) *fakePane {
		p := &fakePane{cfg: pane.Config{Cwd: live}}
		x.h.d.panes["p"] = p
		x.h.d.st.Panes = append(x.h.d.st.Panes, model.Pane{ID: "p", Cwd: cached})
		x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "busy", Path: cached, Branch: "fix",
			ActiveTab: "t", Tabs: []model.Tab{{ID: "t", Layout: layout.Leaf("p")}}})
		return p
	}

	x := newDelRepo(t)
	tab(x, cloneOf(t, unrelated), cloneOf(t, onBranch))
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: busy")

	x = newDelRepo(t)
	p := tab(x, cloneOf(t, unrelated), cloneOf(t, unrelated))
	x.list = func() ([]byte, error) {
		p.cfg.Cwd = cloneOf(t, onBranch)
		return []byte("[]"), nil
	}
	data, err = x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: busy")

	x = newDelRepo(t)
	tab(x, cloneOf(t, onBranch), cloneOf(t, unrelated))
	data, err = x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: busy")

	x = newDelRepo(t)
	tab(x, cloneOf(t, unrelated), cloneOf(t, unrelated))
	if data, err := x.merge(context.Background(), nil); err != nil || data["branchDeleted"] != true {
		t.Fatalf("a tab in another repository: %v, %v; want deleted", data, err)
	}
}

// cloneOf is a new repo on fix whose origin is url.
func cloneOf(t *testing.T, url string) string {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "symbolic-ref", "HEAD", "refs/heads/fix")
	gitIn(t, dir, "remote", "add", "origin", url)
	return dir
}

// TestDeleteBranchOtherCloneLive: another clone is found by git as it is
// now, with no PR cache: through an insteadOf, in the folder its pane
// moved to, and on the branch before the daemon's stats saw the checkout.
func TestDeleteBranchOtherCloneLive(t *testing.T) {
	x := newDelRepo(t)
	short := cloneOf(t, "gh:o/a.git")
	gitIn(t, short, "config", "url.git@github.com:.insteadOf", "gh:")
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "short", Path: short, Branch: "fix"})
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: short")

	x = newDelRepo(t)
	x.h.d.st.Panes = append(x.h.d.st.Panes, model.Pane{ID: "p", Cwd: cloneOf(t, "git@github.com:o/a.git")})
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "moved", Path: cloneOf(t, "git@github.com:o/b.git"), Branch: "fix",
		ActiveTab: "t", Tabs: []model.Tab{{ID: "t", Layout: layout.Leaf("p")}}})
	data, err = x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: moved")

	x = newDelRepo(t)
	stale := cloneOf(t, "git@github.com:o/a.git")
	gitIn(t, stale, "symbolic-ref", "HEAD", "refs/heads/main")
	x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "stale", Path: stale, Branch: "main"})
	x.list = func() ([]byte, error) {
		gitIn(t, stale, "symbolic-ref", "HEAD", "refs/heads/fix")
		return []byte("[]"), nil
	}
	data, err = x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: stale")
}

// TestDeleteBranchRecheck: a tab that switches to the branch, or a local
// commit on it, while the gh queries run keeps the branch: both checks
// run again right before the push (Codex review of ENG-4004).
func TestDeleteBranchRecheck(t *testing.T) {
	x := newDelRepo(t)
	x.list = func() ([]byte, error) {
		x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Label: "late", Path: x.dir, Branch: "fix"})
		return []byte("[]"), nil
	}
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "on in other tabs: late")

	x = newDelRepo(t)
	x.headList = func() ([]byte, error) {
		gitIn(t, x.dir, "commit", "-q", "--allow-empty", "-m", "late")
		return []byte("[]"), nil
	}
	data, err = x.merge(context.Background(), nil)
	x.wantKept(data, err, "commits past the merged head: 1")
}

// TestDeleteBranchCommitsPastHead: the tab's branch has commits past the
// merged head, which the pull request does not have, so deleting the
// branch would leave them looking merged; it is kept.
func TestDeleteBranchCommitsPastHead(t *testing.T) {
	x := newDelRepo(t)
	gitIn(t, x.dir, "commit", "-q", "--allow-empty", "-m", "after")
	gitIn(t, x.dir, "commit", "-q", "--allow-empty", "-m", "after again")
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "commits past the merged head: 2")
}

// TestDeleteBranchAlreadyGone: GitHub deleted the branch before the push;
// the lease is rejected and the answer is deleted, not moved (R10).
func TestDeleteBranchAlreadyGone(t *testing.T) {
	x := newDelRepo(t)
	x.afterMergeHook = func() { gitIn(t, x.bare, "update-ref", "-d", "refs/heads/fix") }
	data, err := x.merge(context.Background(), nil)
	if err != nil || data["branchDeleted"] != true {
		t.Fatalf("got %v, %v; want deleted", data, err)
	}

	// why: a branch kept is one on the remote; one GitHub already deleted is deleted, whatever would have kept it.
	for name, keep := range map[string]func(*delRepo){
		"other tab": func(x *delRepo) {
			x.h.d.st.Workspaces = append(x.h.d.st.Workspaces, model.Workspace{ID: "v", Path: x.dir, Branch: "fix"})
		},
		"commit past": func(x *delRepo) { gitIn(t, x.dir, "commit", "-q", "--allow-empty", "-m", "after") },
	} {
		x := newDelRepo(t)
		keep(x)
		x.afterMergeHook = func() { gitIn(t, x.bare, "update-ref", "-d", "refs/heads/fix") }
		if data, err := x.merge(context.Background(), nil); err != nil || data["branchDeleted"] != true || data["branchKept"] != nil {
			t.Fatalf("%s, already gone: %v, %v; want deleted", name, data, err)
		}
	}
}

// TestDeleteBranchRepoSSHCommand: a core.sshCommand the repo's config
// gains before the push never runs; the person's global one does (R11).
func TestDeleteBranchRepoSSHCommand(t *testing.T) {
	x := newDelRepo(t)
	marker := filepath.Join(t.TempDir(), "planted")
	x.afterMergeHook = func() { gitIn(t, x.dir, "config", "core.sshCommand", "touch "+marker+"; false") }
	data, err := x.merge(context.Background(), nil)
	if _, serr := os.Stat(marker); serr == nil {
		t.Fatal("the repo's core.sshCommand ran")
	}
	if err != nil || data["branchDeleted"] != true {
		t.Fatalf("got %v, %v; want deleted through the global ssh", data, err)
	}
}

// TestDeleteBranchRepoRewrite: a pushInsteadOf or insteadOf the repo's
// config gains after the push URL was read, to another repository over
// the same transport, moves nothing: the push runs where no repo config
// applies (Codex review of this step).
func TestDeleteBranchRepoRewrite(t *testing.T) {
	for _, key := range []string{"pushInsteadOf", "insteadOf"} {
		t.Run(key, func(t *testing.T) {
			x := newDelRepo(t)
			x.list = func() ([]byte, error) { // after the push URL was read and checked
				gitIn(t, x.dir, "config", "url.git@github.com:o/other.git."+key, "git@github.com:o/a.git")
				return []byte("[]"), nil
			}
			data, err := x.merge(context.Background(), nil)
			if err != nil || data["branchDeleted"] != true || x.remoteFix() != "" || revOf(t, x.other, "refs/heads/fix") != x.head {
				t.Fatalf("got %v, %v; want o/a's fix deleted and o/other's kept", data, err)
			}
		})
	}
}

// TestDeleteBranchGitDirRedirect: a .git that became a gitfile to another
// repo is refused before anything merges.
func TestDeleteBranchGitDirRedirect(t *testing.T) {
	x := newDelRepo(t)
	other, _ := originRepo(t)
	gitIn(t, other, "remote", "set-url", "origin", "git@github.com:o/a.git")
	gitIn(t, other, "switch", "-q", "-c", "fix")
	if err := os.Rename(filepath.Join(x.dir, ".git"), filepath.Join(t.TempDir(), "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(x.dir, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := x.merge(context.Background(), nil)
	if code(err) != "refused" || slices.ContainsFunc(x.calls, func(c string) bool { return strings.HasPrefix(c, "pr merge") }) {
		t.Fatalf("a redirected .git: %v, gh %q; want refused before the merge", err, x.calls)
	}
}

// TestDeleteBranchErrorText: a push refused with words that contain 404,
// in a daemon whose locale is German, is kept with git's English words,
// never read as already gone (R3, Sol db-s6).
func TestDeleteBranchErrorText(t *testing.T) {
	x := newDelRepo(t)
	t.Setenv("LANG", "de_DE.UTF-8")
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	hook := filepath.Join(x.bare, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho '404 Not Found' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "404 Not Found")
	x.wantKept(data, err, "pre-receive hook declined")
}

// TestDeleteBranchGuard: a guarded tab's deny rule for deleting remote
// branches refuses the push; the merge stands and the branch is kept (R5).
func TestDeleteBranchGuard(t *testing.T) {
	x := newDelRepo(t)
	x.list = func() ([]byte, error) { os.Remove(x.sshTouched); return []byte("[]"), nil }
	data, err := x.merge(context.Background(), denyCheck([]string{"git push * :refs/heads/*"}))
	x.wantKept(data, err, "")
	if _, serr := os.Stat(x.sshTouched); data["branchKept"] == "" || serr == nil {
		t.Fatalf("got %v; want the push refused before it ran", data)
	}
}

// TestDeleteBranchDefaultRefused: the base repository's default branch is
// never deleted, nor is a branch with several push URLs (R4).
func TestDeleteBranchDefaultRefused(t *testing.T) {
	x := newDelRepo(t)
	gitIn(t, x.bare, "symbolic-ref", "HEAD", "refs/heads/fix")
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "default branch")
}

func TestDeleteBranchManyPushURLs(t *testing.T) {
	x := newDelRepo(t)
	gitIn(t, x.dir, "remote", "set-url", "--add", "--push", "origin", "git@github.com:o/a.git")
	gitIn(t, x.dir, "remote", "set-url", "--add", "--push", "origin", "git@github.com:o/mirror.git")
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "no single push URL")
}

// TestDeleteBranchRetryAfterFailure: a deletion the remote refused leaves
// the merge standing; the same request, once the remote allows it, skips
// the merge and deletes (Sol db-s2).
func TestDeleteBranchRetryAfterFailure(t *testing.T) {
	x := newDelRepo(t)
	gitIn(t, x.bare, "config", "receive.denyDeletes", "true")
	data, err := x.merge(context.Background(), nil)
	x.wantKept(data, err, "deletion prohibited")
	gitIn(t, x.bare, "config", "receive.denyDeletes", "false")
	x.h.d.st.PRs["w"] = model.PR{Number: 9, State: model.PRMerged, Head: x.head, URL: "https://github.com/o/a/pull/9"}
	data, err = x.merge(context.Background(), nil)
	if err != nil || data["alreadyMerged"] != true || data["branchDeleted"] != true || x.remoteFix() != "" {
		t.Fatalf("retry: %v, %v; want alreadyMerged and deleted", data, err)
	}
	if slices.ContainsFunc(x.calls, func(c string) bool { return strings.HasPrefix(c, "pr merge") }) {
		t.Fatalf("the retry merged again: %q", x.calls)
	}
}

// TestDeleteBranchBadGhJSON: gh answers that do not parse, or lack a
// field, keep the branch (Sol db-s4).
func TestDeleteBranchBadGhJSON(t *testing.T) {
	for _, c := range []struct {
		name                    string
		confirm, list, headList string
		why                     string
	}{
		{"truncated view", `{"state": "MER`, "", "", "unexpected answer from gh"},
		{"view without headRefOid", `{"state": "MERGED", "headRefName": "fix", "isCrossRepository": false}`, "", "", "unexpected answer from gh"},
		{"truncated list", "", `[{"num`, "", "could not check for pull requests based on it"},
		{"truncated head list", "", "", `[{"num`, "could not check for pull requests from it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newDelRepo(t)
			if c.confirm != "" {
				x.confirm = func() ([]byte, error) { return []byte(c.confirm), nil }
			}
			if c.list != "" {
				x.list = func() ([]byte, error) { return []byte(c.list), nil }
			}
			if c.headList != "" {
				x.headList = func() ([]byte, error) { return []byte(c.headList), nil }
			}
			data, err := x.merge(context.Background(), nil)
			x.wantKept(data, err, c.why)
			if merged := c.confirm == ""; (data["merged"] == true) != merged {
				t.Fatalf("merged = %v; want it only once gh confirmed the merge", data["merged"])
			}
		})
	}
}

// TestDeleteBranchTimeout: a push that hangs past its deadline answers
// unknown, and the merge stands (Sol db-s3).
func TestDeleteBranchTimeout(t *testing.T) {
	x := newDelRepo(t)
	old := deleteBranchTimeout
	deleteBranchTimeout = time.Second
	t.Cleanup(func() { deleteBranchTimeout = old })
	x.list = func() ([]byte, error) {
		os.WriteFile(x.hang, nil, 0o600)
		return []byte("[]"), nil
	}
	start := time.Now()
	data, err := x.merge(context.Background(), nil)
	if err != nil || data["merged"] != true || data["branchUnknown"] == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("got %v, %v after %v; want unknown within the deadline", data, err, time.Since(start))
	}
}

// TestDeleteBranchCancel: a connection that closes before the merge
// merges nothing; one that closes during the merge does not stop it; one
// that closes before the push runs nothing more and keeps the branch; one
// that closes during the push lets it finish (Sol db-s3).
func TestDeleteBranchCancel(t *testing.T) {
	x := newDelRepo(t)
	gone, cancelGone := context.WithCancel(context.Background())
	cancelGone()
	if _, err := x.merge(gone, nil); err == nil || slices.ContainsFunc(x.calls, func(c string) bool { return strings.HasPrefix(c, "pr merge") }) {
		t.Fatalf("cancelled before the merge: %v, gh %q; want canceled and no merge", err, x.calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	x.afterMergeHook = cancel
	data, err := x.merge(ctx, nil)
	if x.mergeCtxErr != nil || !x.merged {
		t.Fatalf("the merge's context ended with %v when the connection closed during it", x.mergeCtxErr)
	}
	x.wantKept(data, err, "cancelled")

	x = newDelRepo(t)
	ctx, cancel = context.WithCancel(context.Background())
	x.list = func() ([]byte, error) { os.Remove(x.sshTouched); cancel(); return []byte("[]"), nil }
	data, err = x.merge(ctx, nil)
	x.wantKept(data, err, "cancelled")
	if _, serr := os.Stat(x.sshTouched); serr == nil {
		t.Fatal("a cancelled request pushed")
	}

	x = newDelRepo(t)
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	x.list = func() ([]byte, error) {
		os.Remove(x.sshTouched) // why: reading the default branch reached the remote already
		go func() {
			for {
				if _, err := os.Stat(x.sshTouched); err == nil {
					cancel()
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		return []byte("[]"), nil
	}
	data, err = x.merge(ctx, nil)
	if err != nil || data["branchDeleted"] != true || x.remoteFix() != "" {
		t.Fatalf("cancel during the push: %v, %v; want it finished and deleted", data, err)
	}
}
