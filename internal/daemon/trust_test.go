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
	"testing"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/web"
)

// trustDaemon is a daemon with real git, its local socket, and a web
// client on a server whose chats carry the web origin, as the /ws
// listener's do.
func trustDaemon(t *testing.T) (*Daemon, *testClient, *wsClient) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the daemon's socket tests run on Unix")
	}
	d, sock, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.Chats = t.TempDir()
		o.RepoRoot, o.Branch = gitstat.RepoRoot, gitBranch
		o.AddWorktree, o.RemoveWorktree = gitstat.AddWorktree, gitstat.RemoveWorktree
	})
	t.Cleanup(stop)
	gui := dial(t, sock, "gui")
	gui.waitState("first session", func(s model.State) bool { return len(s.Workspaces) == 1 })
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, Chats: webHub{chatHub{d}, model.OriginWeb}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	return d, gui, dialWeb(t, strings.TrimPrefix(hs.URL, "http://"), "arke")
}

// tabIn is the tab whose folder is dir.
func tabIn(t *testing.T, d *Daemon, dir string) model.Workspace {
	t.Helper()
	st := snapshot(d)
	i := slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.Path == dir })
	if i < 0 {
		t.Fatalf("no tab in %s: %+v", dir, st.Workspaces)
	}
	return st.Workspaces[i]
}

// localTab opens a tab in dir over the local socket, as the CLI does.
func localTab(t *testing.T, gui *testClient, d *Daemon, dir string) model.Workspace {
	t.Helper()
	if err := gui.request(proto.NewSession{Cwd: dir}); err != "" {
		t.Fatal(err)
	}
	gui.waitState("the tab in "+dir, func(s model.State) bool {
		return slices.ContainsFunc(s.Workspaces, func(w model.Workspace) bool { return w.Path == dir })
	})
	return tabIn(t, d, dir)
}

func webTrusted(t *testing.T, d *Daemon, ws string) error {
	t.Helper()
	root, _, err := d.webTrust(ws)
	if err == nil {
		root.Close()
	}
	return err
}

func refusedWith(err error, text string) bool {
	ce, ok := err.(chatError)
	return ok && ce.code == "refused" && strings.Contains(ce.msg, text)
}

// TestLocalTabTrusted: a tab the local socket opens in a repo top is
// trusted; one in a folder below it is not.
func TestLocalTabTrusted(t *testing.T) {
	d, gui, _ := trustDaemon(t)
	repo := realRepo(t)
	w := localTab(t, gui, d, repo)
	if w.Origin != model.OriginLocal || w.Trust == nil || w.Trust.Path != repo {
		t.Fatalf("local tab: origin %q, trust %+v", w.Origin, w.Trust)
	}
	if err := webTrusted(t, d, w.ID); err != nil {
		t.Fatalf("webTrust of a trusted tab = %v", err)
	}
	sub := filepath.Join(repo, "sub")
	os.Mkdir(sub, 0o755)
	if w := localTab(t, gui, d, sub); w.Trust != nil {
		t.Fatalf("a tab below the repo top got %+v", w.Trust)
	}
	// A folder git does not call a repo top, though it holds an empty .git.
	fake := filepath.Join(t.TempDir(), "fake")
	os.MkdirAll(filepath.Join(fake, ".git"), 0o755)
	fake, _ = filepath.EvalSymlinks(fake)
	if w := localTab(t, gui, d, fake); w.Trust != nil {
		t.Fatalf("a folder whose repo lookup failed got %+v", w.Trust)
	}
}

// TestLocalWorktreeInUntrustedRepo: a worktree the daemon makes for the
// local user is trusted only when a trusted tab's git folder is its
// repo's common dir, as one a web client starts.
func TestLocalWorktreeInUntrustedRepo(t *testing.T) {
	d, gui, _ := trustDaemon(t)
	repo := realRepo(t)
	if err := gui.request(proto.AddProject{Path: repo}); err != "" {
		t.Fatal(err)
	}
	st := snapshot(d)
	p := st.Projects[slices.IndexFunc(st.Projects, func(p model.Project) bool { return p.Root == repo })]
	tree := func(name string) model.Workspace {
		if err := gui.request(proto.NewWorkspace{ProjectID: p.ID, Name: name}); err != "" {
			t.Fatal(err)
		}
		gui.waitState("the worktree tab "+name, func(s model.State) bool {
			return slices.ContainsFunc(s.Workspaces, func(w model.Workspace) bool { return w.Name == name })
		})
		st := snapshot(d)
		return st.Workspaces[slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.Name == name })]
	}
	if w := tree("wt1"); w.Origin != model.OriginLocal || w.Trust != nil {
		t.Fatalf("a local worktree in an untrusted repo: origin %q, trust %+v", w.Origin, w.Trust)
	}
	localTab(t, gui, d, repo)
	if w := tree("wt2"); w.Trust == nil {
		t.Fatal("a local worktree in a trusted repo got no trust")
	}
}

// TestImportedChatNeverTrusted: an imported chat's tab records no Trust,
// whether the local user unarchives it or picks Allow web access, so the
// record holds what webTrust enforces.
func TestImportedChatNeverTrusted(t *testing.T) {
	d, _, c := trustDaemon(t)
	repo := realRepo(t)
	sid := "7a1b2c3d-0000-4000-8000-0000000000a1"
	okData(t, c.call(map[string]any{"type": "import", "sessionId": sid, "dir": repo, "provider": "claude",
		"snapshot": map[string]any{"sessionId": sid, "provider": "claude"}}))
	local := withOrigin(context.Background(), model.OriginLocal)
	if r := d.chatUnarchive(local, proto.ChatUnarchive{Chat: sid}); r.Code != "" {
		t.Fatal(r.Message)
	}
	st := snapshot(d)
	i := slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.Chat == sid })
	if i < 0 || st.Workspaces[i].Trust != nil {
		t.Fatalf("the imported chat's tab: %+v", st.Workspaces)
	}
	if err := d.allowWebAccess(local, proto.AllowWebAccess{WorkspaceID: st.Workspaces[i].ID}); !refusedWith(err, "imported") {
		t.Fatalf("Allow web access for an imported chat = %v, want refused", err)
	}
	if w := tabIn(t, d, repo); w.Trust != nil {
		t.Fatalf("after Allow web access: %+v", w)
	}
}

// TestChatTabLends: a chat the local user starts in a repo top is trusted
// like any local tab, and a web tab in that folder is served as its repo.
func TestChatTabLends(t *testing.T) {
	d, _, c := trustDaemon(t)
	repo := realRepo(t)
	r := d.chatNew(withOrigin(context.Background(), model.OriginLocal), proto.ChatNew{Dir: repo, Provider: model.ProviderClaude})
	if r.Code != "" {
		t.Fatal(r.Message)
	}
	st := snapshot(d)
	i := slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.Chat != "" && w.Path == repo })
	if i < 0 || st.Workspaces[i].Trust == nil {
		t.Fatalf("a local chat in a repo top: %+v", st.Workspaces)
	}
	startIn(t, c, map[string]any{"dir": repo})
	st = snapshot(d)
	j := slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.Origin == model.OriginWeb && w.Path == repo })
	if j < 0 {
		t.Fatalf("no web tab: %+v", st.Workspaces)
	}
	if err := webTrusted(t, d, st.Workspaces[j].ID); err != nil {
		t.Fatalf("a web tab beside a trusted chat = %v", err)
	}
}

// TestWebTabBorrowsByID: a web tab whose folder is a trusted tab's,
// spelled through a symlink, is served as that repo: the match is by the
// folder's ID, not its path's spelling.
func TestWebTabBorrowsByID(t *testing.T) {
	d, gui, c := trustDaemon(t)
	repo := realRepo(t)
	local := localTab(t, gui, d, repo)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Skip("no symlinks:", err)
	}
	startIn(t, c, map[string]any{"dir": link})
	st := snapshot(d)
	i := slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.Origin == model.OriginWeb })
	if i < 0 || st.Workspaces[i].Path == repo || st.Workspaces[i].ID == local.ID {
		t.Skipf("the web start resolved the link: %+v", st.Workspaces)
	}
	if err := webTrusted(t, d, st.Workspaces[i].ID); err != nil {
		t.Fatalf("a web tab in a trusted repo through a link = %v", err)
	}
}

// TestWebStartGivesNoTrust: a tab a web client starts gives no trust of
// its own, even in a repo top.
func TestWebStartGivesNoTrust(t *testing.T) {
	d, _, c := trustDaemon(t)
	repo := realRepo(t)
	startIn(t, c, map[string]any{"dir": repo})
	w := tabIn(t, d, repo)
	if w.Origin != model.OriginWeb || w.Trust != nil {
		t.Fatalf("web tab: origin %q, trust %+v", w.Origin, w.Trust)
	}
	if err := webTrusted(t, d, w.ID); !refusedWith(err, "not trusted") {
		t.Fatalf("webTrust of a web tab = %v, want refused", err)
	}
}

// TestPhoneNewGivesNoTrust: nor does a tab the phone's New opens.
func TestPhoneNewGivesNoTrust(t *testing.T) {
	d, _, _ := trustDaemon(t)
	repo := realRepo(t)
	tab, _, err := d.phoneStart(remote.NewTab{Session: snapshot(d).Sessions[0].ID, Dir: repo, Cmd: []string{"sh"}})
	if err != nil {
		t.Fatal(err)
	}
	w := tabIn(t, d, repo)
	if w.ID != tab || w.Origin != model.OriginPhone || w.Trust != nil {
		t.Fatalf("phone tab %s: %+v", tab, w)
	}
}

// TestWebTabInTrustedFolder: a web tab whose folder is exactly a trusted
// tab's is served as that repo, which adds nothing.
func TestWebTabInTrustedFolder(t *testing.T) {
	d, gui, c := trustDaemon(t)
	repo := realRepo(t)
	local := localTab(t, gui, d, repo)
	startIn(t, c, map[string]any{"dir": repo})
	st := snapshot(d)
	i := slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.Path == repo && w.ID != local.ID })
	if i < 0 || st.Workspaces[i].Trust != nil {
		t.Fatalf("web tab: %+v", st.Workspaces)
	}
	if err := webTrusted(t, d, st.Workspaces[i].ID); err != nil {
		t.Fatalf("webTrust of a web tab in a trusted folder = %v", err)
	}
}

// TestWebWorktreeInTrustedRepo: a worktree a web client starts in a repo
// a local tab trusts is trusted.
func TestWebWorktreeInTrustedRepo(t *testing.T) {
	d, gui, c := trustDaemon(t)
	repo := realRepo(t)
	localTab(t, gui, d, repo)
	startIn(t, c, map[string]any{"dir": repo, "worktree": "wt"})
	w := tabIn(t, d, filepath.Join(repo, ".worktrees", "wt"))
	if w.Trust == nil || w.Trust.CommonDir != filepath.Join(repo, ".git") {
		t.Fatalf("worktree tab in a trusted repo: %+v", w.Trust)
	}
	if err := webTrusted(t, d, w.ID); err != nil {
		t.Fatalf("webTrust = %v", err)
	}
}

// TestWebWorktreeInUntrustedRepo: in a repo no local tab trusts, it is not.
func TestWebWorktreeInUntrustedRepo(t *testing.T) {
	d, _, c := trustDaemon(t)
	repo := realRepo(t)
	startIn(t, c, map[string]any{"dir": repo, "worktree": "wt"})
	if w := tabIn(t, d, filepath.Join(repo, ".worktrees", "wt")); w.Trust != nil {
		t.Fatalf("worktree tab in an untrusted repo: %+v", w.Trust)
	}
}

// TestProjectsAreNotRoots: a git project the local user added does not
// make a web tab in its folder trusted.
func TestProjectsAreNotRoots(t *testing.T) {
	d, gui, c := trustDaemon(t)
	repo := realRepo(t)
	if err := gui.request(proto.AddProject{Path: repo}); err != "" {
		t.Fatal(err)
	}
	startIn(t, c, map[string]any{"dir": repo})
	if err := webTrusted(t, d, tabIn(t, d, repo).ID); !refusedWith(err, "not trusted") {
		t.Fatalf("webTrust in a project's folder = %v, want refused", err)
	}
}

// restartTrust saves d's state and starts a daemon from it, as a restart
// or an upgrade does; edit changes the state between.
func restartTrust(t *testing.T, d *Daemon, edit func(*model.State)) *Daemon {
	t.Helper()
	st := snapshot(d)
	if edit != nil {
		edit(&st)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	must(t, store.Save(path, st))
	o := d.o
	o.Load = func() (model.State, error) { return store.Load(path) }
	o.StartPane = (&fakes{statsCalls: map[string]int{}}).options().StartPane
	restored, err := NewWith(o)
	must(t, err)
	return restored
}

// TestRepoIDRestart: a repo replaced at its path while the daemon was
// down loses its trust at the next start, and says since when; Allow web
// access, from the local socket only, restores it.
func TestRepoIDRestart(t *testing.T) {
	d, gui, _ := trustDaemon(t)
	repo := realRepo(t)
	w := localTab(t, gui, d, repo)
	os.RemoveAll(repo)
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	restored := restartTrust(t, d, nil)
	got := tabIn(t, restored, repo)
	if got.Trust != nil || got.TrustLost == "" {
		t.Fatalf("after the restart: trust %+v, lost %q", got.Trust, got.TrustLost)
	}
	if err := webTrusted(t, restored, w.ID); !refusedWith(err, "since") {
		t.Fatalf("webTrust = %v, want refused since", err)
	}
	if err := restored.allowWebAccess(withOrigin(context.Background(), model.OriginWeb), proto.AllowWebAccess{WorkspaceID: w.ID}); err == nil {
		t.Fatal("Allow web access was taken from a web client")
	}
}

// TestAllowWebAccessRestores: the tab menu's item, sent over the local
// socket, trusts the tab's current folder again.
func TestAllowWebAccessRestores(t *testing.T) {
	d, gui, _ := trustDaemon(t)
	repo := realRepo(t)
	w := localTab(t, gui, d, repo)
	d.mu.Lock()
	d.workspace(w.ID).Trust, d.workspace(w.ID).TrustLost = nil, "the folder was replaced"
	d.mu.Unlock()
	if err := webTrusted(t, d, w.ID); err == nil {
		t.Fatal("webTrust of a tab that lost its trust")
	}
	if err := gui.request(proto.AllowWebAccess{WorkspaceID: w.ID}); err != "" {
		t.Fatal(err)
	}
	gui.waitState("trust back", func(s model.State) bool { return s.Workspace(w.ID) != nil && s.Workspace(w.ID).Trust != nil })
	if got := tabIn(t, d, repo); got.Trust == nil || got.TrustLost != "" {
		t.Fatalf("after Allow web access: %+v, %q", got.Trust, got.TrustLost)
	}
	if err := webTrusted(t, d, w.ID); err != nil {
		t.Fatalf("webTrust = %v", err)
	}
}

// TestUpgradeNoBackfill: a tab saved before Trust existed is not trusted
// at the first start that knows it.
func TestUpgradeNoBackfill(t *testing.T) {
	d, gui, _ := trustDaemon(t)
	repo := realRepo(t)
	w := localTab(t, gui, d, repo)
	restored := restartTrust(t, d, func(st *model.State) {
		for i := range st.Workspaces {
			st.Workspaces[i].Trust, st.Workspaces[i].Origin = nil, ""
		}
	})
	if got := tabIn(t, restored, repo); got.Trust != nil || got.TrustLost != "" {
		t.Fatalf("an old tab after the upgrade: %+v, %q", got.Trust, got.TrustLost)
	}
	if err := webTrusted(t, restored, w.ID); !refusedWith(err, "not trusted") {
		t.Fatalf("webTrust = %v, want refused", err)
	}
}

// TestTrustSurvivesRestart: an unchanged repo keeps its trust.
func TestTrustSurvivesRestart(t *testing.T) {
	d, gui, _ := trustDaemon(t)
	repo := realRepo(t)
	localTab(t, gui, d, repo)
	if got := tabIn(t, restartTrust(t, d, nil), repo); got.Trust == nil {
		t.Fatalf("an unchanged repo lost its trust: %q", got.TrustLost)
	}
}

// TestTrustFollowsFolder: a trusted tab whose folder is now another one
// keeps no trust there.
func TestTrustFollowsFolder(t *testing.T) {
	d, gui, _ := trustDaemon(t)
	repo := realRepo(t)
	w := localTab(t, gui, d, repo)
	other := t.TempDir()
	d.mu.Lock()
	d.workspace(w.ID).Path = other
	d.mu.Unlock()
	if err := webTrusted(t, d, w.ID); !refusedWith(err, "not trusted") {
		t.Fatalf("webTrust of a moved tab = %v, want refused", err)
	}
}
