package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// removeFixture is a daemon with real git, a trusted repo, and a chat
// started in a worktree the daemon made there, with a git.write client.
type removeFixture struct {
	d     *Daemon
	gui   *testClient
	g     *wsClient // git.write
	plain *wsClient
	caps  []any
	repo  string
	chat  string
	tree  string
	cfg   string // config.toml
}

func newRemoveFixture(t *testing.T, cfg string) *removeFixture {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("web worktree removal is served on Linux only")
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	d, sock, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.Chats = t.TempDir()
		o.Trees = filepath.Join(t.TempDir(), "worktree-records.json")
		o.RepoRoot, o.Branch = gitstat.RepoRoot, gitBranch
		o.AddWorktree, o.RemoveWorktree = gitstat.AddWorktree, gitstat.RemoveWorktree
		o.Worktrees = func(root string) (config.WorktreeSettings, []config.Problem) {
			return config.LoadWorktrees(cfgPath, root)
		}
	})
	t.Cleanup(stop)
	f := &removeFixture{d: d, cfg: cfgPath}
	f.gui = dial(t, sock, "gui")
	f.gui.waitState("first session", func(s model.State) bool { return len(s.Workspaces) == 1 })
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil }, Chats: webHub{chatHub{d}, model.OriginWeb}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	addr := strings.TrimPrefix(hs.URL, "http://")
	var welcome map[string]any
	f.g, welcome = dialWebToken(t, addr, gitWriteToken)
	f.caps, _ = welcome["capabilities"].([]any)
	f.plain = dialWeb(t, addr, "arke")
	f.repo = realRepo(t)
	localTab(t, f.gui, d, f.repo)
	f.chat, f.tree = f.worktree(t, "wt")
	return f
}

// worktree starts a chat in a new worktree name of the fixture's repo.
func (f *removeFixture) worktree(t *testing.T, name string) (chat, tree string) {
	t.Helper()
	chat = startIn(t, f.g, map[string]any{"dir": f.repo, "worktree": name})
	return chat, filepath.Join(f.repo, ".worktrees", name)
}

func (f *removeFixture) remove(req web.WorktreeRequest) (map[string]any, error) {
	return f.d.webRemoveWorktree(context.Background(), req)
}

// preview asks for a removal of chat and returns its token.
func (f *removeFixture) preview(t *testing.T, req web.WorktreeRequest) string {
	t.Helper()
	req.Confirm = ""
	out, err := f.remove(req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	token, _ := at(out, "confirm.token").(string)
	if token == "" {
		t.Fatalf("preview: %v", out)
	}
	return token
}

// removed previews and confirms req, expecting success.
func (f *removeFixture) removed(t *testing.T, req web.WorktreeRequest) map[string]any {
	t.Helper()
	req.Confirm = f.preview(t, req)
	out, err := f.remove(req)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	return out
}

// record is the record of the tree named name.
func (f *removeFixture) record(t *testing.T, name string) treeRecord {
	t.Helper()
	for _, r := range f.d.treeRecords() {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no record for %s: %+v", name, f.d.treeRecords())
	return treeRecord{}
}

func codeOfErr(err error) string {
	if ce, ok := err.(chatError); ok {
		return ce.code
	}
	if err != nil {
		return "error: " + err.Error()
	}
	return ""
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// TestWebRemoveCapability: removeWorktree is offered to a git.write
// connection only; one without the scope is refused.
func TestWebRemoveCapability(t *testing.T) {
	f := newRemoveFixture(t, "")
	if !slices.Contains(f.caps, any("removeWorktree")) {
		t.Fatalf("git.write capabilities %v lack removeWorktree", f.caps)
	}
	plainCaps, _ := f.plain.wait(map[string]any{"type": "welcome"})["capabilities"].([]any)
	if slices.Contains(plainCaps, any("removeWorktree")) {
		t.Fatal("a connection without git.write is offered removeWorktree")
	}
	if r := f.plain.call(map[string]any{"type": "removeWorktree", "sessionId": f.chat}); r["code"] != "refused" {
		t.Fatalf("without git.write: %v", r)
	}
	if !exists(f.tree) {
		t.Fatal("the tree went")
	}
}

// TestWebRemoveToTrash: over the wire, a preview, then the confirm moves
// the tree into the trash, locked so git worktree prune keeps it, with no
// teardown run, the tab closed and its chat archived (W6, step 4).
func TestWebRemoveToTrash(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "teardown-ran")
	f := newRemoveFixture(t, "[worktrees]\nteardown = \"touch "+marker+"\"\n")
	os.WriteFile(filepath.Join(f.tree, "kept.txt"), []byte("work\n"), 0o644)
	gitIn(t, f.tree, "add", "kept.txt")
	gitIn(t, f.tree, "commit", "-m", "work")
	head := gitIn(t, f.tree, "rev-parse", "HEAD")
	p := f.g.call(map[string]any{"type": "removeWorktree", "sessionId": f.chat})
	pv := okData(t, p)
	token, _ := at(pv, "confirm.token").(string)
	if token == "" || at(pv, "confirm.path") != f.tree || at(pv, "confirm.head") != head {
		t.Fatalf("preview: %v", pv)
	}
	if u, _ := at(pv, "confirm.unreached").([]any); len(u) != 0 {
		t.Fatalf("unreached %v: the branch reaches the commit", u)
	}
	r := f.g.call(map[string]any{"type": "removeWorktree", "sessionId": f.chat, "confirm": token})
	out := okData(t, r)
	if r["warning"] != nil {
		t.Fatalf("warning: %v", r["warning"])
	}
	trash, _ := at(out, "removal.trash").(string)
	if exists(f.tree) || !strings.HasPrefix(trash, filepath.Join(f.repo, ".worktrees", ".trash")+"/") {
		t.Fatalf("tree still there or trash %q", trash)
	}
	if b, err := os.ReadFile(filepath.Join(trash, "kept.txt")); err != nil || string(b) != "work\n" {
		t.Fatalf("trash content: %q %v", b, err)
	}
	if exists(marker) {
		t.Fatal("teardown ran for a web removal")
	}
	gitIn(t, f.repo, "worktree", "prune")
	list := gitIn(t, f.repo, "worktree", "list", "--porcelain")
	if !strings.Contains(list, "worktree "+trash+"\n") || !strings.Contains(list, "locked pitwall: removed by a web client") {
		t.Fatalf("worktree list after prune:\n%s", list)
	}
	if got := f.record(t, "wt").State; got != treeTrashed {
		t.Fatalf("record %s", got)
	}
	if slices.ContainsFunc(snapshot(f.d).Workspaces, func(w model.Workspace) bool { return w.Path == f.tree }) {
		t.Fatal("the tab is still open")
	}
	if !slices.ContainsFunc(snapshot(f.d).Workspaces, func(w model.Workspace) bool { return w.Path == f.repo }) {
		t.Fatal("the main checkout's tab closed")
	}
	if r := f.g.call(map[string]any{"type": "removeWorktree", "sessionId": f.chat, "confirm": token}); r["ok"] != false {
		t.Fatalf("second confirm: %v", r)
	}
}

// TestWebRemoveOwnedOnly: a worktree made by hand, even with the ownership
// mark written in its admin folder, and the main checkout are refused
// (W1, Opus rw-1).
func TestWebRemoveOwnedOnly(t *testing.T) {
	f := newRemoveFixture(t, "")
	hand := filepath.Join(f.repo, ".worktrees", "hand")
	gitIn(t, f.repo, "worktree", "add", "-b", "hand", hand)
	if err := gitstat.MarkOwned(t.Context(), f.repo, hand); err != nil {
		t.Fatal(err)
	}
	handChat := startIn(t, f.g, map[string]any{"dir": hand})
	localTab(t, f.gui, f.d, hand) // a local tab: trusted, but not made by pitwall
	mainChat := startIn(t, f.g, map[string]any{"dir": f.repo})
	for _, id := range []string{handChat, mainChat} {
		if _, err := f.remove(web.WorktreeRequest{SessionID: id}); codeOfErr(err) != "refused" {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if !exists(hand) || exists(filepath.Join(f.repo, ".worktrees", ".trash")) {
		t.Fatal("something moved")
	}
}

// TestWebRemoveForceKeepsContent: a dirty tree answers conflict without
// force and stays; with force its files are in the trash, kept one second
// short of trashDays and purged at it (W2, retention boundary).
func TestWebRemoveForceKeepsContent(t *testing.T) {
	f := newRemoveFixture(t, "")
	os.WriteFile(filepath.Join(f.tree, "dirty.txt"), []byte("unsaved\n"), 0o644)
	req := web.WorktreeRequest{SessionID: f.chat}
	req.Confirm = f.preview(t, req)
	if _, err := f.remove(req); codeOfErr(err) != "conflict" || !strings.Contains(err.Error(), "has changes") || !exists(f.tree) {
		t.Fatalf("dirty without force: %v", err)
	}
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat, Force: true})
	trash := at(out, "removal.trash").(string)
	if b, _ := os.ReadFile(filepath.Join(trash, "dirty.txt")); string(b) != "unsaved\n" {
		t.Fatalf("dirty file not in the trash: %q", b)
	}
	rec := f.record(t, "wt")
	f.d.sweepTrash(t.Context(), rec.RemovedAt.Add(trashDays*24*time.Hour-time.Second))
	if !exists(trash) {
		t.Fatal("purged before trashDays")
	}
	f.d.sweepTrash(t.Context(), rec.RemovedAt.Add(trashDays*24*time.Hour))
	if exists(trash) || exists(rec.Admin) {
		t.Fatalf("not purged at trashDays: trash %v admin %v", exists(trash), exists(rec.Admin))
	}
	if len(f.d.treeRecords()) != 0 {
		t.Fatalf("records left: %+v", f.d.treeRecords())
	}
}

// TestWebRemoveDetachedKeepsCommit: a detached HEAD's commit no ref
// reaches gets a recovery ref, which outlives the purge (W2).
func TestWebRemoveDetachedKeepsCommit(t *testing.T) {
	f := newRemoveFixture(t, "")
	gitIn(t, f.tree, "switch", "--detach")
	gitIn(t, f.tree, "commit", "--allow-empty", "-m", "only here")
	head := gitIn(t, f.tree, "rev-parse", "HEAD")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	ref, _ := at(out, "removal.recoveryRef").(string)
	if !strings.HasPrefix(ref, "refs/pitwall/removed/") || gitIn(t, f.repo, "rev-parse", ref) != head {
		t.Fatalf("recovery ref %q", ref)
	}
	rec := f.record(t, "wt")
	f.d.sweepTrash(t.Context(), rec.RemovedAt.Add(trashDays*24*time.Hour))
	if gitIn(t, f.repo, "rev-parse", ref) != head {
		t.Fatal("the recovery ref went with the purge")
	}
}

// TestWebRemoveBranch: removeBranch deletes the branch at the commit the
// preview saw, with a recovery ref; a branch moved after the token check
// is kept (B5, W4).
func TestWebRemoveBranch(t *testing.T) {
	f := newRemoveFixture(t, "")
	branch := gitIn(t, f.tree, "symbolic-ref", "HEAD")
	head := gitIn(t, f.tree, "rev-parse", "HEAD")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat, RemoveBranch: true})
	if out["removal"].(map[string]any)["branchKept"] != nil {
		t.Fatalf("%v", out)
	}
	if exec.Command("git", "-C", f.repo, "rev-parse", "--verify", "--quiet", branch).Run() == nil {
		t.Fatal("the branch is still there")
	}
	if ref := at(out, "removal.recoveryRef").(string); gitIn(t, f.repo, "rev-parse", ref) != head {
		t.Fatal("no recovery ref for the deleted branch")
	}

	chat2, tree2 := f.worktree(t, "wt2")
	branch2 := gitIn(t, tree2, "symbolic-ref", "HEAD")
	removeAt = func(step int) bool {
		if step == 6 {
			gitIn(t, f.repo, "update-ref", branch2, gitIn(t, f.repo, "commit-tree", "-m", "moved", "HEAD^{tree}"))
		}
		return false
	}
	t.Cleanup(func() { removeAt = nil })
	out = f.removed(t, web.WorktreeRequest{SessionID: chat2, RemoveBranch: true})
	if out["removal"].(map[string]any)["branchKept"] == nil {
		t.Fatalf("a moved branch was not kept: %v", out)
	}
	gitIn(t, f.repo, "rev-parse", "--verify", branch2)
}

// TestWebRemoveBranchSwitchedSameCommit: the tree switches to another
// branch at the same commit after the preview; the confirm answers
// conflict and both branches stay (W4).
func TestWebRemoveBranchSwitchedSameCommit(t *testing.T) {
	f := newRemoveFixture(t, "")
	req := web.WorktreeRequest{SessionID: f.chat, RemoveBranch: true}
	req.Confirm = f.preview(t, req)
	gitIn(t, f.tree, "switch", "-c", "other")
	if _, err := f.remove(req); codeOfErr(err) != "conflict" {
		t.Fatalf("confirm after a switch: %v", err)
	}
	gitIn(t, f.repo, "rev-parse", "--verify", "refs/heads/other")
	gitIn(t, f.repo, "rev-parse", "--verify", "refs/heads/wt")
	if !exists(f.tree) {
		t.Fatal("the tree moved")
	}
}

// TestWebRemoveByIdentity: just before the rename the tree is moved away
// and another folder made at its path; the moved folder's ID is not the
// tree's, so it goes back, the answer is conflict and both are intact
// (W3, Opus rw-3).
func TestWebRemoveByIdentity(t *testing.T) {
	f := newRemoveFixture(t, "")
	aside := f.tree + ".aside"
	removeAt = func(step int) bool {
		if step == 3 {
			os.Rename(f.tree, aside)
			os.Mkdir(f.tree, 0o755)
			os.WriteFile(filepath.Join(f.tree, "impostor"), nil, 0o644)
		}
		return false
	}
	t.Cleanup(func() { removeAt = nil })
	req := web.WorktreeRequest{SessionID: f.chat}
	req.Confirm = f.preview(t, req)
	if _, err := f.remove(req); codeOfErr(err) != "conflict" {
		t.Fatalf("confirm: %v", err)
	}
	if !exists(filepath.Join(f.tree, "impostor")) || !exists(filepath.Join(aside, ".git")) {
		t.Fatal("a folder was lost")
	}
	if got := f.record(t, "wt").State; got != treeOwned {
		t.Fatalf("record %s, want owned", got)
	}
}

// TestWebRemoveGitfileRedirect: before step 4 the moved tree's .git is a
// gitfile to another repo's worktree, then a symlink; step 4 stops, the
// answer is ok with a warning, the tree stays in the trash, and the other
// repo's files are byte for byte the same (W10, Opus rw-4).
func TestWebRemoveGitfileRedirect(t *testing.T) {
	for _, kind := range []string{"gitfile", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			f := newRemoveFixture(t, "")
			other := realRepo(t)
			otherTree := filepath.Join(t.TempDir(), "other-wt")
			gitIn(t, other, "worktree", "add", "-b", "o", otherTree)
			otherAdmin := gitIn(t, otherTree, "rev-parse", "--absolute-git-dir")
			before := map[string][]byte{}
			for _, n := range []string{"gitdir", "HEAD"} {
				before[n], _ = os.ReadFile(filepath.Join(otherAdmin, n))
			}
			removeAt = func(step int) bool {
				if step == 4 {
					trash := filepath.Join(f.repo, ".worktrees", ".trash")
					ents, _ := os.ReadDir(trash)
					g := filepath.Join(trash, ents[0].Name(), ".git")
					os.Remove(g)
					if kind == "gitfile" {
						os.WriteFile(g, []byte("gitdir: "+otherAdmin+"\n"), 0o644)
					} else {
						os.Symlink(filepath.Join(otherTree, ".git"), g)
					}
				}
				return false
			}
			t.Cleanup(func() { removeAt = nil })
			out, err := f.remove(web.WorktreeRequest{SessionID: f.chat, Confirm: f.preview(t, web.WorktreeRequest{SessionID: f.chat})})
			if err != nil || out["warning"] == nil {
				t.Fatalf("confirm: %v %v", out, err)
			}
			for n, b := range before {
				if now, _ := os.ReadFile(filepath.Join(otherAdmin, n)); string(now) != string(b) {
					t.Fatalf("the other repo's %s changed: %q", n, now)
				}
			}
			if got := f.record(t, "wt").State; got != treeRemoving {
				t.Fatalf("record %s, want removing", got)
			}
		})
	}
}

// TestWebRemoveRestartAt: the removal stops after the record turns
// removing, and after steps 3 to 6; the next start reaches trashed, or
// owned when the rename had not run, and a second start changes nothing
// (Sol wt-s2, wt-s4).
func TestWebRemoveRestartAt(t *testing.T) {
	for _, stop := range []int{3, 4, 5, 6, 7} {
		t.Run(strings.Repeat("s", stop), func(t *testing.T) {
			f := newRemoveFixture(t, "")
			gitIn(t, f.tree, "switch", "--detach")
			gitIn(t, f.tree, "commit", "--allow-empty", "-m", "only here")
			removeAt = func(step int) bool { return step == stop }
			t.Cleanup(func() { removeAt = nil })
			req := web.WorktreeRequest{SessionID: f.chat, RemoveBranch: true}
			req.Confirm = f.preview(t, req)
			f.remove(req)
			removeAt = nil
			if got := f.record(t, "wt").State; got != treeRemoving {
				t.Fatalf("stopped at %d: record %s", stop, got)
			}
			f.d.recoverRemovals(t.Context())
			rec := f.record(t, "wt")
			want := treeTrashed
			if stop == 3 {
				want = treeOwned
			}
			if rec.State != want {
				t.Fatalf("after a start: %s, want %s", rec.State, want)
			}
			if want == treeTrashed {
				if gitIn(t, f.repo, "rev-parse", rec.RecoveryRef) == "" || slices.ContainsFunc(snapshot(f.d).Workspaces, func(w model.Workspace) bool { return w.Path == f.tree }) {
					t.Fatal("recovery ref missing or tab open")
				}
			} else if !exists(f.tree) {
				t.Fatal("the tree moved")
			}
			f.d.recoverRemovals(t.Context())
			if again := f.record(t, "wt"); again.State != rec.State || again.RecoveryRef != rec.RecoveryRef {
				t.Fatalf("a second start changed %+v to %+v", rec, again)
			}
		})
	}
}

// TestWebRemoveLostRecord: a removing record whose tree is at neither
// name turns lost, and nothing is deleted (Sol wt-s2).
func TestWebRemoveLostRecord(t *testing.T) {
	f := newRemoveFixture(t, "")
	rec := f.record(t, "wt")
	rec.State, rec.Trash = treeRemoving, "wt-gone"
	f.d.treePut(rec)
	elsewhere := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(f.tree, elsewhere); err != nil {
		t.Fatal(err)
	}
	f.d.recoverRemovals(t.Context())
	if got := f.record(t, "wt").State; got != treeLost || !exists(filepath.Join(elsewhere, ".git")) {
		t.Fatalf("record %s", got)
	}
}

// TestWebRemoveTokenReuse: a used token, then an expired one, answer
// conflict, and nothing moves (Sol wt-s4).
func TestWebRemoveTokenReuse(t *testing.T) {
	f := newRemoveFixture(t, "")
	req := web.WorktreeRequest{SessionID: f.chat}
	req.Confirm = f.preview(t, req)
	os.WriteFile(filepath.Join(f.tree, "dirty.txt"), nil, 0o644)
	if _, err := f.remove(req); codeOfErr(err) != "conflict" { // dirty without force: the token is used anyway
		t.Fatalf("first confirm: %v", err)
	}
	os.Remove(filepath.Join(f.tree, "dirty.txt"))
	if _, err := f.remove(req); codeOfErr(err) != "conflict" {
		t.Fatalf("used token: %v", err)
	}
	req.Confirm = f.preview(t, req)
	f.d.wt.confirms.now = func() time.Time { return time.Now().Add(confirmFor) }
	t.Cleanup(func() { f.d.wt.confirms.now = nil })
	if _, err := f.remove(req); codeOfErr(err) != "conflict" || !exists(f.tree) {
		t.Fatalf("expired token: %v", err)
	}
}

// TestWebRemoveSameTreeTwice: two confirms of one tree, with one token
// and with two, race; one moves the tree, the other fails (Sol wt-s5).
func TestWebRemoveSameTreeTwice(t *testing.T) {
	f := newRemoveFixture(t, "")
	req := web.WorktreeRequest{SessionID: f.chat}
	tokens := []string{f.preview(t, req), f.preview(t, req)}
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i, tok := range []string{tokens[0], tokens[0], tokens[1]} {
		wg.Go(func() {
			r := req
			r.Confirm = tok
			_, errs[i] = f.remove(r)
		})
	}
	wg.Wait()
	okN := 0
	for _, err := range errs {
		if err == nil {
			okN++
		}
	}
	trash, _ := os.ReadDir(filepath.Join(f.repo, ".worktrees", ".trash"))
	if okN != 1 || len(trash) != 1 {
		t.Fatalf("%d succeeded (%v), %d in the trash", okN, errs, len(trash))
	}
}

// TestWebRemoveTwoTrees: two trees of one repo, with no trash folder yet,
// are removed in parallel; both land in the trash (Sol wt-s5).
func TestWebRemoveTwoTrees(t *testing.T) {
	f := newRemoveFixture(t, "")
	chat2, _ := f.worktree(t, "wt2")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, id := range []string{f.chat, chat2} {
		req := web.WorktreeRequest{SessionID: id}
		req.Confirm = f.preview(t, req)
		wg.Go(func() { _, errs[i] = f.remove(req) })
	}
	wg.Wait()
	trash, _ := os.ReadDir(filepath.Join(f.repo, ".worktrees", ".trash"))
	if errs[0] != nil || errs[1] != nil || len(trash) != 2 {
		t.Fatalf("%v, %d in the trash", errs, len(trash))
	}
}

// TestWebRemoveLivePaneCwd: a live pane in the tree answers conflict and
// the tree stays (W7).
func TestWebRemoveLivePaneCwd(t *testing.T) {
	f := newRemoveFixture(t, "")
	localTab(t, f.gui, f.d, f.tree)
	req := web.WorktreeRequest{SessionID: f.chat}
	req.Confirm = f.preview(t, req)
	if _, err := f.remove(req); codeOfErr(err) != "conflict" || !strings.Contains(err.Error(), "panes") || !exists(f.tree) {
		t.Fatalf("confirm with a pane inside: %v", err)
	}
}

// TestWebRemoveReftableUnsupported: a reftable repo answers unsupported
// before anything moves.
func TestWebRemoveReftableUnsupported(t *testing.T) {
	f := newRemoveFixture(t, "")
	repo := filepath.Join(t.TempDir(), "reft")
	if out, err := exec.Command("git", "init", "--ref-format=reftable", "--initial-branch=main", repo).CombinedOutput(); err != nil {
		t.Skipf("git has no reftable: %s", out)
	}
	gitIn(t, repo, "commit", "--allow-empty", "-m", "init")
	localTab(t, f.gui, f.d, repo)
	chat := startIn(t, f.g, map[string]any{"dir": repo, "worktree": "rt"})
	if _, err := f.remove(web.WorktreeRequest{SessionID: chat}); codeOfErr(err) != "unsupported" {
		t.Fatalf("reftable: %v", err)
	}
}

// TestTrashSweepSkipsUnrecorded: an entry an agent made in the trash
// survives the sweep (Opus rw-1).
func TestTrashSweepSkipsUnrecorded(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	planted := filepath.Join(f.repo, ".worktrees", ".trash", "planted")
	os.Mkdir(planted, 0o755)
	f.d.sweepTrash(t.Context(), time.Now().Add(365*24*time.Hour))
	if !exists(planted) || exists(at(out, "removal.trash").(string)) {
		t.Fatal("the sweep removed an unrecorded entry, or kept the recorded one")
	}
}

// TestTrashSweepByHandle: .trash swapped for a symlink to a folder outside
// before the sweep; nothing outside is removed.
func TestTrashSweepByHandle(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	trash := filepath.Join(f.repo, ".worktrees", ".trash")
	name := filepath.Base(at(out, "removal.trash").(string))
	outside := t.TempDir()
	os.Mkdir(filepath.Join(outside, name), 0o755)
	os.WriteFile(filepath.Join(outside, name, "precious"), []byte("x"), 0o644)
	os.Rename(trash, trash+".real")
	os.Symlink(outside, trash)
	f.d.sweepTrash(t.Context(), time.Now().Add(365*24*time.Hour))
	if !exists(filepath.Join(outside, name, "precious")) {
		t.Fatal("the sweep followed the symlink")
	}
	if got := f.record(t, "wt").State; got != treePurging {
		t.Fatalf("record %s, want purging", got)
	}
}

// TestTrashClockBack: a removedAt in the future is reset to now and the
// entry kept (Sol wt-s4).
func TestTrashClockBack(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	rec := f.record(t, "wt")
	now := rec.RemovedAt.Add(-48 * time.Hour)
	f.d.sweepTrash(t.Context(), now)
	if got := f.record(t, "wt"); !got.RemovedAt.Equal(now) || !exists(at(out, "removal.trash").(string)) {
		t.Fatalf("removedAt %v, want %v", got.RemovedAt, now)
	}
}

// TestTrashPurgeRetry: RemoveAll fails on a mode 000 folder; the record
// stays purging with the error, and after a chmod the next sweep removes
// it (Sol wt-s4).
func TestTrashPurgeRetry(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the mode")
	}
	f := newRemoveFixture(t, "")
	locked := filepath.Join(f.tree, "locked")
	os.MkdirAll(filepath.Join(locked, "inner"), 0o755)
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat, Force: true})
	trash := at(out, "removal.trash").(string)
	os.Chmod(filepath.Join(trash, "locked"), 0o000)
	t.Cleanup(func() {
		ents, _ := filepath.Glob(filepath.Join(filepath.Dir(trash), "*", "locked"))
		for _, e := range ents {
			os.Chmod(e, 0o755)
		}
	})
	later := time.Now().Add(365 * 24 * time.Hour)
	f.d.sweepTrash(t.Context(), later)
	if rec := f.record(t, "wt"); rec.State != treePurging || rec.Problem == "" {
		t.Fatalf("after a failed purge: %+v", rec)
	}
	rec := f.record(t, "wt")
	os.Chmod(filepath.Join(rec.trashDir(), rec.Trash, "locked"), 0o755)
	f.d.sweepTrash(t.Context(), later)
	if exists(trash) || len(f.d.treeRecords()) != 0 {
		t.Fatal("the retry did not purge")
	}
}

// TestWebRemoveSameSizeEdit: a same-size edit with its time restored after
// the preview is not lost: the edited bytes are in the trash (W4).
func TestWebRemoveSameSizeEdit(t *testing.T) {
	f := newRemoveFixture(t, "")
	file := filepath.Join(f.tree, "notes.txt")
	os.WriteFile(file, []byte("before\n"), 0o644)
	fi, _ := os.Stat(file)
	req := web.WorktreeRequest{SessionID: f.chat, Force: true}
	req.Confirm = f.preview(t, req)
	os.WriteFile(file, []byte("after!\n"), 0o644)
	os.Chtimes(file, fi.ModTime(), fi.ModTime())
	out, err := f.remove(req)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(at(out, "removal.trash").(string), "notes.txt")); string(b) != "after!\n" {
		t.Fatalf("trash holds %q", b)
	}
}

// TestWebRemoveHeadSwitchedKeepsBranch: HEAD switches to another branch
// at a new commit after the last check and before the admin files; the
// recovery ref holds the new HEAD and the previewed branch is kept, so
// neither commit loses its ref.
func TestWebRemoveHeadSwitchedKeepsBranch(t *testing.T) {
	f := newRemoveFixture(t, "")
	removeAt = func(step int) bool {
		if step == 4 {
			moved, _ := filepath.Glob(filepath.Join(f.repo, ".worktrees", ".trash", "wt-*"))
			gitIn(t, moved[0], "switch", "-c", "other")
			gitIn(t, moved[0], "commit", "--allow-empty", "-m", "B")
		}
		return false
	}
	t.Cleanup(func() { removeAt = nil })
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat, RemoveBranch: true})
	if at(out, "removal.branchKept") == nil || at(out, "removal.headMoved") != true {
		t.Fatalf("%v", out)
	}
	gitIn(t, f.repo, "rev-parse", "--verify", "refs/heads/wt")
	if gitIn(t, f.repo, "rev-parse", at(out, "removal.recoveryRef").(string)) != gitIn(t, f.repo, "rev-parse", "refs/heads/other") {
		t.Fatal("the recovery ref is not at the new HEAD")
	}
}

// TestTrashPurgeKeepsLaterCommit: something commits in the moved tree
// during its retention; the purge keeps that commit under a recovery ref.
func TestTrashPurgeKeepsLaterCommit(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	trash := at(out, "removal.trash").(string)
	gitIn(t, trash, "commit", "--allow-empty", "-m", "late")
	late := gitIn(t, trash, "rev-parse", "HEAD")
	rec := f.record(t, "wt")
	f.d.sweepTrash(t.Context(), rec.RemovedAt.Add(trashDays*24*time.Hour))
	if exists(trash) {
		t.Fatal("not purged")
	}
	if gitIn(t, f.repo, "rev-parse", rec.RecoveryRef) != late {
		t.Fatal("the late commit has no ref")
	}
}
