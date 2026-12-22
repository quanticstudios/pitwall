package daemon

import (
	"context"
	"fmt"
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
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/web"
)

// removeFixture is a daemon with real git, a trusted repo, and a chat
// started in a worktree the daemon made there, with a git.write client.
type removeFixture struct {
	d     *Daemon
	fk    *fakes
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
	fk := &fakes{statsCalls: map[string]int{}}
	d, sock, stop := runDaemon(t, fk, func(o *Options) {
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
	f := &removeFixture{d: d, fk: fk, cfg: cfgPath}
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
	f.d.sweepTrash(t.Context(), rec.RemovedAt.Add(trashFor-time.Second))
	if !exists(trash) {
		t.Fatal("purged before trashDays")
	}
	f.d.sweepTrash(t.Context(), rec.RemovedAt.Add(trashFor))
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
	f.d.sweepTrash(t.Context(), rec.RemovedAt.Add(trashFor))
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
		if step == stepBranch {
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
		if step == stepMove {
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
				if step == stepAdmin {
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
// removing, before each of steps 3 to 7, and after step 7 before the
// trashed record is saved; a new daemon, from the saved state and the
// records file, reaches trashed, or owned when the rename had not run, and
// a second one changes nothing (Sol wt-s2, wt-s4).
func TestWebRemoveRestartAt(t *testing.T) {
	for _, stop := range []int{stepMove, stepAdmin, stepRecovery, stepBranch, stepTab, stepTrashed} {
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
			f.restart(t)
			f.d.recoverRemovals(t.Context())
			rec := f.record(t, "wt")
			want := treeTrashed
			if stop == stepMove {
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
			f.restart(t)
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
		} else if codeOfErr(err) != "conflict" {
			t.Errorf("a losing confirm answered %v, want conflict", err)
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

// TestWebRemoveLivePaneCwd: after the preview a shell in another tab cds
// into the tree while its cached folder still says elsewhere; the preview
// lists it, the confirm answers conflict and the tree stays (W7).
func TestWebRemoveLivePaneCwd(t *testing.T) {
	f := newRemoveFixture(t, "")
	elsewhere := localTab(t, f.gui, f.d, t.TempDir())
	req := web.WorktreeRequest{SessionID: f.chat}
	req.Confirm = f.preview(t, req)
	f.fk.moveTo(f.tree)
	if st := snapshot(f.d); slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.WorkspaceID == elsewhere.ID && within(f.tree, p.Cwd) }) {
		t.Fatal("the cached folder already moved: the test shows nothing")
	}
	if _, err := f.remove(req); codeOfErr(err) != "conflict" || !strings.Contains(err.Error(), "panes") || !exists(f.tree) {
		t.Fatalf("confirm with a pane inside: %v", err)
	}
	pv, err := f.remove(web.WorktreeRequest{SessionID: f.chat})
	if users, _ := at(pv, "confirm.users").([]string); err != nil || len(users) != 1 {
		t.Fatalf("preview users %v %v", at(pv, "confirm.users"), err)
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
	if rec.PurgeTrash == "" {
		t.Fatal("the purge did not record the name it moved the entry to")
	}
	os.Chmod(filepath.Join(rec.trashDir(), rec.PurgeTrash, "locked"), 0o755)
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
		if step == stepAdmin {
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
	f.d.sweepTrash(t.Context(), rec.RemovedAt.Add(trashFor))
	if exists(trash) {
		t.Fatal("not purged")
	}
	if gitIn(t, f.repo, "rev-parse", rec.RecoveryRef) != late {
		t.Fatal("the late commit has no ref")
	}
}

// restart replaces the fixture's daemon with a new one, from its saved
// state and the same records file, as a daemon killed and started again.
func (f *removeFixture) restart(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	must(t, store.Save(path, snapshot(f.d)))
	o := f.d.o
	o.Load = func() (model.State, error) { return store.Load(path) }
	d, err := NewWith(o)
	must(t, err)
	t.Cleanup(func() {
		d.mu.Lock()
		var panes []Pane
		for _, p := range d.panes {
			panes = append(panes, p)
		}
		d.mu.Unlock()
		closeAll(panes)
	})
	f.d = d
}

// editTab changes the tab in dir.
func (f *removeFixture) editTab(t *testing.T, dir string, edit func(*model.Workspace)) {
	t.Helper()
	f.d.mu.Lock()
	defer f.d.mu.Unlock()
	i := slices.IndexFunc(f.d.st.Workspaces, func(w model.Workspace) bool { return w.Path == dir })
	if i < 0 {
		t.Fatalf("no tab in %s", dir)
	}
	edit(&f.d.st.Workspaces[i])
}

// TestWebRemoveLateSwitchSameCommit: after the last check, before step 4
// detaches HEAD, the moved tree switches to another branch at the same
// commit; removeBranch keeps the previewed branch (W4).
func TestWebRemoveLateSwitchSameCommit(t *testing.T) {
	f := newRemoveFixture(t, "")
	removeAt = func(step int) bool {
		if step == stepAdmin {
			moved, _ := filepath.Glob(filepath.Join(f.repo, ".worktrees", ".trash", "wt-*"))
			gitIn(t, moved[0], "switch", "-c", "other")
		}
		return false
	}
	t.Cleanup(func() { removeAt = nil })
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat, RemoveBranch: true})
	if at(out, "removal.branchKept") == nil || at(out, "removal.headMoved") != nil {
		t.Fatalf("%v", out)
	}
	gitIn(t, f.repo, "rev-parse", "--verify", "refs/heads/wt")
	gitIn(t, f.repo, "rev-parse", "--verify", "refs/heads/other")
}

// TestWebRemoveRecoveryRefFails: step 5 cannot make the recovery ref; the
// branch is not deleted, the answer warns, and the next start, with the
// ref possible again, makes it and then deletes the branch.
func TestWebRemoveRecoveryRefFails(t *testing.T) {
	f := newRemoveFixture(t, "")
	head := gitIn(t, f.tree, "rev-parse", "HEAD")
	gitIn(t, f.repo, "update-ref", "refs/pitwall/removed", head) // a ref where the folder must be
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat, RemoveBranch: true})
	if w, _ := out["warning"].(string); !strings.Contains(w, "step 5") {
		t.Fatalf("warning %q", w)
	}
	if ref := at(out, "removal.recoveryRef"); ref != nil {
		t.Fatalf("the answer names recovery ref %v, which was not made", ref)
	}
	gitIn(t, f.repo, "rev-parse", "--verify", "refs/heads/wt")
	if got := f.record(t, "wt").State; got != treeRemoving {
		t.Fatalf("record %s", got)
	}
	gitIn(t, f.repo, "update-ref", "-d", "refs/pitwall/removed")
	f.d.recoverRemovals(t.Context())
	rec := f.record(t, "wt")
	if rec.State != treeTrashed || gitIn(t, f.repo, "rev-parse", rec.RecoveryRef) != head {
		t.Fatalf("after a start: %+v", rec)
	}
	if exec.Command("git", "-C", f.repo, "rev-parse", "--verify", "--quiet", "refs/heads/wt").Run() == nil {
		t.Fatal("the branch is still there")
	}
}

// TestWebRemoveBaseRefFails: the client tab's base ref cannot be deleted;
// the answer warns with step 7, the record stays removing, and the next
// start deletes it.
func TestWebRemoveBaseRefFails(t *testing.T) {
	f := newRemoveFixture(t, "")
	ws := tabIn(t, f.d, f.tree)
	f.editTab(t, f.tree, func(w *model.Workspace) { w.ClientID = true })
	base := gitstat.BaseRef(ws.ID)
	gitIn(t, f.repo, "update-ref", base, "HEAD")
	lock := filepath.Join(f.repo, ".git", base+".lock")
	os.MkdirAll(filepath.Dir(lock), 0o755)
	os.WriteFile(lock, nil, 0o644)
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	if w, _ := out["warning"].(string); !strings.Contains(w, "step 7") || f.record(t, "wt").State != treeRemoving {
		t.Fatalf("warning %q, record %s", w, f.record(t, "wt").State)
	}
	os.Remove(lock)
	f.d.recoverRemovals(t.Context())
	if f.record(t, "wt").State != treeTrashed || exec.Command("git", "-C", f.repo, "rev-parse", "--verify", "--quiet", base).Run() == nil {
		t.Fatal("the base ref outlived the next start")
	}
}

// TestWebRemoveNoTeardownOnClose: the chat's tab is a task run's, with a
// teardown command; removal never runs it and queues no task cleanup
// (W6, Opus rw-5).
func TestWebRemoveNoTeardownOnClose(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "teardown-ran")
	f := newRemoveFixture(t, "[worktrees]\nteardown = \"touch "+marker+"\"\n")
	ws := tabIn(t, f.d, f.tree)
	f.editTab(t, f.tree, func(w *model.Workspace) { w.TaskRun = &model.TaskRun{} })
	f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	f.d.mu.Lock()
	_, queued := f.d.queue.cleaning[ws.ID]
	f.d.mu.Unlock()
	if queued || exists(marker) || f.d.workspaceExists(ws.ID) {
		t.Fatalf("task cleanup queued %v, teardown ran %v, or the tab is open", queued, exists(marker))
	}
}

func (d *Daemon) workspaceExists(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.workspace(id) != nil
}

// TestWebRemoveTokenUsedByEarlyFailure: a confirm that fails before the
// token is checked (the tab pinned) still uses it (README B6).
func TestWebRemoveTokenUsedByEarlyFailure(t *testing.T) {
	f := newRemoveFixture(t, "")
	req := web.WorktreeRequest{SessionID: f.chat}
	req.Confirm = f.preview(t, req)
	f.editTab(t, f.tree, func(w *model.Workspace) { w.Pinned = true })
	if _, err := f.remove(req); codeOfErr(err) != "conflict" {
		t.Fatalf("pinned: %v", err)
	}
	f.editTab(t, f.tree, func(w *model.Workspace) { w.Pinned = false })
	if _, err := f.remove(req); codeOfErr(err) != "conflict" || !exists(f.tree) {
		t.Fatalf("the token was used: %v", err)
	}
}

// TestTreeRecordSaveFails: the records file cannot be written; the confirm
// fails, the record stays owned in memory too, nothing moves, and once the
// file can be written a new preview and confirm remove the tree (B9).
func TestTreeRecordSaveFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the mode")
	}
	f := newRemoveFixture(t, "")
	dir := filepath.Dir(f.d.o.Trees)
	must(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	req := web.WorktreeRequest{SessionID: f.chat}
	req.Confirm = f.preview(t, req)
	if _, err := f.remove(req); err == nil || !exists(f.tree) {
		t.Fatalf("confirm with an unwritable record: %v", err)
	}
	if got := f.record(t, "wt").State; got != treeOwned {
		t.Fatalf("record %s in memory", got)
	}
	must(t, os.Chmod(dir, 0o700))
	f.removed(t, req)
}

// TestTreeRecordsUnreadable: a records file that does not parse is never
// overwritten: a new worktree gets no record, and its removal is refused.
func TestTreeRecordsUnreadable(t *testing.T) {
	f := newRemoveFixture(t, "")
	must(t, os.WriteFile(f.d.o.Trees, []byte("{not json"), 0o600))
	f.d.trees.mu.Lock()
	f.d.trees.loaded, f.d.trees.list = false, nil // read the file again
	f.d.trees.mu.Unlock()
	chat, _ := f.worktree(t, "wt2")
	if b, _ := os.ReadFile(f.d.o.Trees); string(b) != "{not json" {
		t.Fatalf("records file rewritten: %q", b)
	}
	if _, err := f.remove(web.WorktreeRequest{SessionID: chat}); codeOfErr(err) != "refused" {
		t.Fatalf("removal with unreadable records: %v", err)
	}
}

// TestTrashPurgeInterrupted: the purge moved the entry to its private name
// and stopped; the next sweep deletes it there and drops the record.
func TestTrashPurgeInterrupted(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	rec := f.record(t, "wt")
	rec.State, rec.PurgeTrash = treePurging, ".pitwall-purge-test"
	must(t, f.d.treePut(rec))
	gone := filepath.Join(rec.trashDir(), rec.PurgeTrash)
	must(t, os.Rename(at(out, "removal.trash").(string), gone))
	f.d.sweepTrash(t.Context(), time.Now())
	if exists(gone) || len(f.d.treeRecords()) != 0 {
		t.Fatalf("left %v, records %+v", exists(gone), f.d.treeRecords())
	}
}

// TestTrashPurgeSubstituted: after the purge recorded its private name, an
// agent puts another folder there; the sweep deletes nothing of it and
// keeps the record with the problem (worktrees.md, the trash sweeper).
func TestTrashPurgeSubstituted(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	rec := f.record(t, "wt")
	rec.State, rec.PurgeTrash = treePurging, ".pitwall-purge-test"
	must(t, f.d.treePut(rec))
	gone := filepath.Join(rec.trashDir(), rec.PurgeTrash)
	must(t, os.Rename(at(out, "removal.trash").(string), gone))
	must(t, os.Rename(gone, gone+".away"))
	must(t, os.Mkdir(gone, 0o755))
	must(t, os.WriteFile(filepath.Join(gone, "precious"), []byte("x"), 0o644))
	f.d.sweepTrash(t.Context(), time.Now())
	if !exists(filepath.Join(gone, "precious")) || !exists(filepath.Join(gone+".away", ".git")) {
		t.Fatal("the sweep deleted a folder it did not move")
	}
	if r := f.record(t, "wt"); r.State != treePurging || r.Problem == "" {
		t.Fatalf("record %+v", r)
	}
}

// TestTrashPurgeRetryKeepsLaterCommit: a purge cut short after the record
// turned purging, then a commit in the moved tree; the next sweep keeps
// that commit under a recovery ref before it deletes anything.
func TestTrashPurgeRetryKeepsLaterCommit(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	trash := at(out, "removal.trash").(string)
	rec := f.record(t, "wt")
	rec.State = treePurging
	must(t, f.d.treePut(rec))
	gitIn(t, trash, "commit", "--allow-empty", "-m", "late")
	late := gitIn(t, trash, "rev-parse", "HEAD")
	f.d.sweepTrash(t.Context(), time.Now())
	if exists(trash) {
		t.Fatal("not purged")
	}
	if refs := gitIn(t, f.repo, "for-each-ref", "--points-at", late, "refs/pitwall/removed/"); refs == "" {
		t.Fatal("the late commit has no recovery ref")
	}
}

// TestTrashPurgeRefAtEarlierCommit: the recovery ref already holds the
// commit the removal kept, and the moved tree commits again; the purge
// keeps both commits, each under its own ref.
func TestTrashPurgeRefAtEarlierCommit(t *testing.T) {
	f := newRemoveFixture(t, "")
	gitIn(t, f.tree, "switch", "--detach")
	gitIn(t, f.tree, "commit", "--allow-empty", "-m", "first")
	first := gitIn(t, f.tree, "rev-parse", "HEAD")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	ref := at(out, "removal.recoveryRef").(string)
	trash := at(out, "removal.trash").(string)
	gitIn(t, trash, "commit", "--allow-empty", "-m", "second")
	second := gitIn(t, trash, "rev-parse", "HEAD")
	f.d.sweepTrash(t.Context(), f.record(t, "wt").RemovedAt.Add(trashFor))
	if exists(trash) || len(f.d.treeRecords()) != 0 {
		t.Fatal("not purged")
	}
	if gitIn(t, f.repo, "rev-parse", ref) != first || gitIn(t, f.repo, "for-each-ref", "--points-at", second, "refs/pitwall/removed/") == "" {
		t.Fatal("a commit lost its recovery ref")
	}
}

// TestTrashMeasured: the sweep measures a trashed entry it keeps.
func TestTrashMeasured(t *testing.T) {
	f := newRemoveFixture(t, "")
	os.WriteFile(filepath.Join(f.tree, "big"), make([]byte, 4096), 0o644)
	f.removed(t, web.WorktreeRequest{SessionID: f.chat, Force: true})
	f.d.sweepTrash(t.Context(), time.Now())
	if r := f.record(t, "wt"); r.Size < 4096 || r.Files < 2 || r.MeasuredAt.IsZero() {
		t.Fatalf("measured %+v", r)
	}
}

// TestWebRemoveHandlesReleased: failing, cancelled and stale requests
// leave the daemon's open files as they were (README B8).
func TestWebRemoveHandlesReleased(t *testing.T) {
	f := newRemoveFixture(t, "")
	mainChat := startIn(t, f.g, map[string]any{"dir": f.repo})
	fds := func() int { ents, _ := os.ReadDir("/proc/self/fd"); return len(ents) }
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	run := func() {
		f.remove(web.WorktreeRequest{SessionID: mainChat})                       // refused
		f.d.webRemoveWorktree(cancelled, web.WorktreeRequest{SessionID: f.chat}) // cancelled
		f.remove(web.WorktreeRequest{SessionID: f.chat, Confirm: "stale"})       // conflict
	}
	run() // warm up: lazily opened files
	before := fds()
	for range 50 {
		run()
	}
	if after := fds(); after > before {
		t.Fatalf("open files %d, before %d", after, before)
	}
}

// TestWebRemoveCwdAfterCheck: a pane enters the tree after the live-folder
// check and before the rename; the tree is in the trash and the pane is in
// movedFrom (W8, Opus rw-12).
func TestWebRemoveCwdAfterCheck(t *testing.T) {
	f := newRemoveFixture(t, "")
	localTab(t, f.gui, f.d, t.TempDir())
	removeAt = func(step int) bool {
		if step == stepMove { // a real process's folder follows the rename; the fake's is set where it lands
			rec := f.record(t, "wt")
			f.fk.moveTo(filepath.Join(rec.trashDir(), rec.Trash))
		}
		return false
	}
	t.Cleanup(func() { removeAt = nil })
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	if moved, _ := at(out, "removal.movedFrom").([]string); len(moved) != 1 || exists(f.tree) {
		t.Fatalf("movedFrom %v", at(out, "removal.movedFrom"))
	}
}

// TestWebRemoveTabDuringRemoval: a tab asked for in the tree after the
// rename cannot open there, since the folder is gone; nor in the trash
// (W7, W8).
func TestWebRemoveTabDuringRemoval(t *testing.T) {
	f := newRemoveFixture(t, "")
	removeAt = func(step int) bool {
		if step == stepAdmin {
			f.gui.request(proto.NewSession{Cwd: f.tree})
		}
		return false
	}
	t.Cleanup(func() { removeAt = nil })
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	trash := at(out, "removal.trash").(string)
	for _, w := range snapshot(f.d).Workspaces {
		if within(f.tree, w.Path) || within(trash, w.Path) {
			t.Fatalf("a tab opened in the removed tree: %s", w.Path)
		}
	}
	if exists(f.tree) {
		t.Fatal("something was made at the tree's path")
	}
}

// TestTrashPurgeGitFails: git cannot answer whether a later commit in the
// moved tree is reached (here the sweep's context ends); the purge deletes
// nothing and the record stays for the next sweep.
func TestTrashPurgeGitFails(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	trash := at(out, "removal.trash").(string)
	gitIn(t, trash, "commit", "--allow-empty", "-m", "late")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.d.sweepTrash(ctx, f.record(t, "wt").RemovedAt.Add(trashFor))
	if !exists(trash) || f.record(t, "wt").Problem == "" {
		t.Fatal("the purge went on without knowing the late commit is kept")
	}
}

// TestTrashPurgeRetryMovedAdmin: a purge moved the admin folder to its
// private name and stopped; the retry reads HEAD there, so a commit only
// that HEAD reaches gets a recovery ref before anything is deleted.
func TestTrashPurgeRetryMovedAdmin(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	trash := at(out, "removal.trash").(string)
	gitIn(t, trash, "commit", "--allow-empty", "-m", "late")
	late := gitIn(t, trash, "rev-parse", "HEAD")
	rec := f.record(t, "wt")
	rec.State, rec.PurgeAdmin = treePurging, ".pitwall-purge-test"
	must(t, f.d.treePut(rec))
	must(t, os.Rename(rec.Admin, filepath.Join(filepath.Dir(rec.Admin), rec.PurgeAdmin)))
	f.d.sweepTrash(t.Context(), time.Now())
	if exists(trash) {
		t.Fatal("not purged")
	}
	if refs := gitIn(t, f.repo, "for-each-ref", "--points-at", late, "refs/pitwall/removed/"); refs == "" {
		t.Fatal("the late commit has no recovery ref")
	}
}

// TestWebRemoveReplaySwitchedKeepsBranch: the removal stopped after step
// 4 detached HEAD; before the next start the moved tree switches to
// another branch. The replay keeps the previewed branch (B5).
func TestWebRemoveReplaySwitchedKeepsBranch(t *testing.T) {
	f := newRemoveFixture(t, "")
	removeAt = func(step int) bool { return step == stepRecovery }
	t.Cleanup(func() { removeAt = nil })
	req := web.WorktreeRequest{SessionID: f.chat, RemoveBranch: true}
	req.Confirm = f.preview(t, req)
	f.remove(req)
	removeAt = nil
	rec := f.record(t, "wt")
	gitIn(t, filepath.Join(rec.trashDir(), rec.Trash), "switch", "-c", "other")
	f.restart(t)
	f.d.recoverRemovals(t.Context())
	if rec := f.record(t, "wt"); rec.State != treeTrashed || rec.BranchKept == "" {
		t.Fatalf("after a start: %+v", rec)
	}
	gitIn(t, f.repo, "rev-parse", "--verify", "refs/heads/wt")
}

// TestWebRemoveMovedTabKeepsBaseRef: the client tab moves to another
// folder during the removal; it stays open, and so does its base ref.
func TestWebRemoveMovedTabKeepsBaseRef(t *testing.T) {
	f := newRemoveFixture(t, "")
	ws := tabIn(t, f.d, f.tree)
	f.editTab(t, f.tree, func(w *model.Workspace) { w.ClientID = true })
	base := gitstat.BaseRef(ws.ID)
	gitIn(t, f.repo, "update-ref", base, "HEAD")
	elsewhere := t.TempDir()
	removeAt = func(step int) bool {
		if step == stepTab {
			f.editTab(t, f.tree, func(w *model.Workspace) { w.Path = elsewhere })
		}
		return false
	}
	t.Cleanup(func() { removeAt = nil })
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	if w, _ := out["warning"].(string); w != "" || !f.d.workspaceExists(ws.ID) {
		t.Fatalf("warning %q, tab open %v", w, f.d.workspaceExists(ws.ID))
	}
	gitIn(t, f.repo, "rev-parse", "--verify", base)
}

// TestWebRemoveTabAroundLiveCheck: a tab opened in the tree just before
// the live-folder check makes the confirm answer conflict, and the tree
// stays; one opened after the check and before the rename is in movedFrom
// once the tree is in the trash (W7, W8).
func TestWebRemoveTabAroundLiveCheck(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		f := newRemoveFixture(t, "")
		removeAt = func(step int) bool {
			if step == stepLiveUsers {
				localTab(t, f.gui, f.d, f.tree)
			}
			return false
		}
		t.Cleanup(func() { removeAt = nil })
		req := web.WorktreeRequest{SessionID: f.chat}
		req.Confirm = f.preview(t, req)
		if _, err := f.remove(req); codeOfErr(err) != "conflict" || !strings.Contains(err.Error(), "panes") || !exists(f.tree) {
			t.Fatalf("confirm with a tab opened before the check: %v", err)
		}
	})
	t.Run("after", func(t *testing.T) {
		f := newRemoveFixture(t, "")
		before := livePanes(f.d)
		removeAt = func(step int) bool {
			if step == stepMove {
				localTab(t, f.gui, f.d, f.tree)
				rec := f.record(t, "wt")
				f.fk.moveTo(filepath.Join(rec.trashDir(), rec.Trash)) // a real process's folder follows the rename
			}
			return false
		}
		t.Cleanup(func() { removeAt = nil })
		out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
		added := slices.DeleteFunc(livePanes(f.d), func(id string) bool { return slices.Contains(before, id) })
		if moved, _ := at(out, "removal.movedFrom").([]string); len(added) != 1 || !slices.Equal(moved, added) || exists(f.tree) {
			t.Fatalf("movedFrom %v, panes opened %v", at(out, "removal.movedFrom"), added)
		}
	})
}

func livePanes(d *Daemon) []string {
	var ids []string
	for _, p := range snapshot(d).Panes {
		ids = append(ids, p.ID)
	}
	return ids
}

// TestWebRemoveRecoverInaccessible: a removing record whose trash cannot
// be opened stays removing, and nothing is marked lost; once it can be
// opened, the next start finishes the removal.
func TestWebRemoveRecoverInaccessible(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the mode")
	}
	f := newRemoveFixture(t, "")
	removeAt = func(step int) bool { return step == stepAdmin }
	t.Cleanup(func() { removeAt = nil })
	f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	removeAt = nil
	trash := f.record(t, "wt").trashDir()
	must(t, os.Chmod(trash, 0o000))
	t.Cleanup(func() { os.Chmod(trash, 0o700) })
	f.d.recoverRemovals(t.Context())
	if got := f.record(t, "wt").State; got != treeRemoving {
		t.Fatalf("record %s with the trash unreadable, want removing", got)
	}
	must(t, os.Chmod(trash, 0o700))
	f.d.recoverRemovals(t.Context())
	if got := f.record(t, "wt").State; got != treeTrashed {
		t.Fatalf("record %s once readable, want trashed", got)
	}
}

// TestTrashExcludedFromSearch: a file in a trashed tree is not found by a
// search of the repo, though the same text at the repo's top is (Opus
// rw-6).
func TestTrashExcludedFromSearch(t *testing.T) {
	f := newRemoveFixture(t, "")
	os.WriteFile(filepath.Join(f.tree, "gone.txt"), []byte("needle-in-trash\n"), 0o644)
	os.WriteFile(filepath.Join(f.repo, "here.txt"), []byte("needle-in-trash\n"), 0o644)
	f.removed(t, web.WorktreeRequest{SessionID: f.chat, Force: true})
	mainChat := startIn(t, f.g, map[string]any{"dir": f.repo})
	r := fsCall(f.g, "fsSearchContent", mainChat, "", "query", "needle-in-trash")
	ms, _ := at(r, "data.matches").([]any)
	var paths []string
	for _, m := range ms {
		paths = append(paths, fmt.Sprint(m.(map[string]any)["path"]))
	}
	if r["ok"] != true || !slices.Equal(paths, []string{"here.txt"}) {
		t.Fatalf("search found %v: %v", paths, r)
	}
}

// TestTrashPurgeKeepsCommitBeforeAdminMove: something commits in the moved
// tree after the purge's first check and before it moves the admin folder;
// the check run once the folder moved keeps that commit under a recovery
// ref before anything is deleted.
func TestTrashPurgeKeepsCommitBeforeAdminMove(t *testing.T) {
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	trash := at(out, "removal.trash").(string)
	var late string
	removeAt = func(step int) bool {
		if step == stepPurgeAdmin {
			gitIn(t, trash, "commit", "--allow-empty", "-m", "late")
			late = gitIn(t, trash, "rev-parse", "HEAD")
		}
		return false
	}
	t.Cleanup(func() { removeAt = nil })
	f.d.sweepTrash(t.Context(), f.record(t, "wt").RemovedAt.Add(trashFor))
	if late == "" || exists(trash) {
		t.Fatalf("hook ran %v, trash left %v", late != "", exists(trash))
	}
	if refs := gitIn(t, f.repo, "for-each-ref", "--points-at", late, "refs/pitwall/removed/"); refs == "" {
		t.Fatal("the commit made before the admin folder moved has no recovery ref")
	}
}

// measured is the record of the fixture's tree after a sweep at now.
func (f *removeFixture) measured(t *testing.T, now time.Time) treeRecord {
	t.Helper()
	f.d.sweepTrash(t.Context(), now)
	return f.record(t, "wt")
}

// trashCount is what find, not pitwall, counts below dir: entries, and
// bytes in regular files.
func trashCount(t *testing.T, dir string) (files int, size int64) {
	t.Helper()
	out, err := exec.Command("find", dir, "-mindepth", "1", "-printf", "%y %s\n").Output()
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(out)) {
		var kind string
		var n int64
		fmt.Sscanf(line, "%s %d", &kind, &n)
		files++
		if kind == "f" {
			size += n
		}
	}
	return files, size
}

// TestTrashMeasuredExact: the measure counts the entries below the trashed
// tree, not the tree itself, and the bytes of each, the last before the cap
// included.
func TestTrashMeasuredExact(t *testing.T) {
	f := newRemoveFixture(t, "")
	os.WriteFile(filepath.Join(f.tree, "big"), make([]byte, 4096), 0o644)
	os.WriteFile(filepath.Join(f.tree, "zz-last"), make([]byte, 100), 0o644)
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat, Force: true})
	files, size := trashCount(t, at(out, "removal.trash").(string))
	if r := f.measured(t, time.Now()); r.Files != files || r.Size != size {
		t.Fatalf("measured %d entries, %d bytes; find counts %d, %d", r.Files, r.Size, files, size)
	}
	old := maxMeasured
	maxMeasured = files
	t.Cleanup(func() { maxMeasured = old })
	if r := f.measured(t, time.Now().Add(25*time.Hour)); r.Files != files || r.Size != size {
		t.Fatalf("at a cap of %d: measured %d entries, %d bytes, want %d", files, r.Files, r.Size, size)
	}
}

// TestTrashMeasureKeepsGoodSample: a walk that cannot read part of the
// tree, then an entry that is not the tree pitwall moved, leave the last
// good sample as it was.
func TestTrashMeasureKeepsGoodSample(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the mode")
	}
	f := newRemoveFixture(t, "")
	out := f.removed(t, web.WorktreeRequest{SessionID: f.chat, Force: true})
	trash := at(out, "removal.trash").(string)
	start := time.Now()
	good := f.measured(t, start)
	if good.MeasuredAt.IsZero() {
		t.Fatal("not measured")
	}
	shut := filepath.Join(trash, "shut")
	must(t, os.MkdirAll(filepath.Join(shut, "inner"), 0o755))
	must(t, os.WriteFile(filepath.Join(trash, "more"), make([]byte, 4096), 0o644))
	must(t, os.Chmod(shut, 0o000))
	t.Cleanup(func() { os.Chmod(shut, 0o755) })
	if r := f.measured(t, start.Add(25*time.Hour)); r.Size != good.Size || r.Files != good.Files || !r.MeasuredAt.Equal(good.MeasuredAt) {
		t.Fatalf("a walk error replaced %d entries, %d bytes at %v with %d, %d at %v", good.Files, good.Size, good.MeasuredAt, r.Files, r.Size, r.MeasuredAt)
	}
	must(t, os.Chmod(shut, 0o755))
	must(t, os.Rename(trash, trash+".away"))
	must(t, os.Mkdir(trash, 0o755))
	if r := f.measured(t, start.Add(50*time.Hour)); r.Size != good.Size || !r.MeasuredAt.Equal(good.MeasuredAt) {
		t.Fatalf("an impostor's measure replaced %d bytes at %v with %d at %v", good.Size, good.MeasuredAt, r.Size, r.MeasuredAt)
	}
}

// TestTrashMeasuredAtFuture: a measuredAt in the future (the clock went
// back) does not postpone the next measure.
func TestTrashMeasuredAtFuture(t *testing.T) {
	f := newRemoveFixture(t, "")
	f.removed(t, web.WorktreeRequest{SessionID: f.chat})
	rec := f.record(t, "wt")
	now := time.Now()
	rec.MeasuredAt = now.Add(48 * time.Hour)
	must(t, f.d.treePut(rec))
	if r := f.measured(t, now); !r.MeasuredAt.Equal(now) {
		t.Fatalf("measuredAt %v, want %v", r.MeasuredAt, now)
	}
}
