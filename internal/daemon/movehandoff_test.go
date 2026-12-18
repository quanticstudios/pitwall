package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// moveRepo is a repository with one commit, its main checkout dirty with
// a staged edit, an unstaged edit and an untracked file.
func moveRepo(t *testing.T) string {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	gitIn(t, repo, "init", "--initial-branch=main")
	gitIn(t, repo, "config", "core.autocrlf", "false")
	must(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(repo, "b.txt"), []byte("b\n"), 0o600))
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "init")
	must(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a staged\n"), 0o600))
	gitIn(t, repo, "add", "a.txt")
	must(t, os.WriteFile(filepath.Join(repo, "b.txt"), []byte("b unstaged\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(repo, "new.txt"), []byte("untracked\n"), 0o600))
	return repo
}

// moveDaemon is forkDaemon with real git worktrees.
func moveDaemon(t *testing.T, spy *spyProvider) (*Daemon, *fakes) {
	t.Helper()
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: spy, model.ProviderCodex: spy}
	o.RepoRoot, o.AddWorktree, o.RemoveWorktree, o.Branch = gitstat.RepoRoot, gitstat.AddWorktree, gitstat.RemoveWorktree, gitBranch
	return newDaemon(t, o), f
}

// checkMoved: the changes are in tree as they were in repo, and repo is
// clean, its copy in the stash entry the result names.
func checkMoved(t *testing.T, repo, tree, note string) {
	t.Helper()
	if got := gitIn(t, tree, "status", "--porcelain"); got != "M  a.txt\n M b.txt\n?? new.txt" {
		t.Errorf("worktree status %q", got)
	}
	if got := gitIn(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("main checkout not clean: %q", got)
	}
	stash := gitIn(t, repo, "rev-parse", "refs/stash")
	if !strings.Contains(note, stash[:12]) {
		t.Errorf("result %q does not name the stash %s", note, stash)
	}
}

// TestMoveChatToWorktree: an idle chat in a main checkout forks into a new
// worktree that has the checkout's changes, and the checkout is clean.
func TestMoveChatToWorktree(t *testing.T) {
	spy := &spyProvider{}
	d, _ := moveDaemon(t, spy)
	repo := moveRepo(t)
	src := chatDo(t, d, proto.ChatNew{Dir: repo, Prompt: "one"}).Chat
	waitUntil(t, "turn one", func() bool { c := chatSummary(d, src); return c.Turns == 1 && c.State == session.StateReady })

	r := chatDo(t, d, proto.MoveToWorktree{Chat: src, Name: "iso"})
	if r.Code != "" || r.Chat == "" || r.Chat == src {
		t.Fatalf("move: %+v", r)
	}
	tree := filepath.Join(repo, ".worktrees", "iso")
	w := chatTab(t, d, r.Chat)
	if w.Path != tree || w.WorktreeRoot != repo {
		t.Fatalf("new tab %+v, want it in %s", w, tree)
	}
	checkMoved(t, repo, tree, r.Message)
	if got := chatItems(t, d, r.Chat); len(got) < 2 || got[0] != "user-prompt: one" {
		t.Errorf("moved chat lost its transcript: %q", got)
	}
	if got := chatItems(t, d, src); !strings.HasPrefix(got[len(got)-1], "system: Moved to "+tree) {
		t.Errorf("source chat's last line %q", got[len(got)-1])
	}

	// From a worktree there is nothing to move out of.
	if r := chatDo(t, d, proto.MoveToWorktree{Chat: r.Chat, Name: "again"}); r.Code == "" || !strings.Contains(r.Message, "main checkout") {
		t.Errorf("move from a worktree: %+v", r)
	}
}

// TestMoveChatRefusesConflict: a conflict refuses the move and leaves the
// checkout as it was, with no worktree or branch made.
func TestMoveChatRefusesConflict(t *testing.T) {
	spy := &spyProvider{}
	d, _ := moveDaemon(t, spy)
	repo := moveRepo(t)
	gitIn(t, repo, "stash", "-u")
	gitIn(t, repo, "checkout", "-q", "-b", "side")
	must(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("side\n"), 0o600))
	gitIn(t, repo, "commit", "-qam", "side")
	gitIn(t, repo, "checkout", "-q", "main")
	must(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("main\n"), 0o600))
	gitIn(t, repo, "commit", "-qam", "main")
	gitIn(t, repo, "stash", "drop", "-q")
	if out, err := exec.Command("git", "-C", repo, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "merge", "side").CombinedOutput(); err == nil || !strings.Contains(string(out), "CONFLICT") {
		t.Fatalf("merge did not conflict: %v: %s", err, out)
	}
	before := gitIn(t, repo, "status", "--porcelain")
	src := chatDo(t, d, proto.ChatNew{Dir: repo, Prompt: "one"}).Chat
	waitUntil(t, "turn one", func() bool { c := chatSummary(d, src); return c.Turns == 1 && c.State == session.StateReady })

	r := chatDo(t, d, proto.MoveToWorktree{Chat: src, Name: "iso"})
	if r.Code == "" || !strings.Contains(r.Message, "merge conflict") {
		t.Fatalf("move: %+v, want a conflict refusal", r)
	}
	if got := gitIn(t, repo, "status", "--porcelain"); got != before {
		t.Errorf("checkout changed: %q, was %q", got, before)
	}
	if _, err := os.Stat(filepath.Join(repo, ".worktrees", "iso")); !os.IsNotExist(err) {
		t.Errorf("a refused move left a worktree: %v", err)
	}
	if out := gitIn(t, repo, "branch", "--list", "iso"); out != "" {
		t.Errorf("a refused move left branch %q", out)
	}
	if n := len(d.state().Workspaces); n != 1 {
		t.Errorf("%d tabs, want the source's alone", n)
	}
}

// TestMovePaneToWorktree: an idle Claude Code pane in a main checkout
// forks into a new worktree tab that has the checkout's changes.
func TestMovePaneToWorktree(t *testing.T) {
	d, f := moveDaemon(t, &spyProvider{})
	repo := moveRepo(t)
	must(t, d.handle(context.Background(), proto.NewSession{Cwd: repo, Cmd: []string{"claude"}}))
	d.mu.Lock()
	pane := d.st.Panes[0].ID
	d.st.Panes[0].Provider, d.st.Panes[0].SessionID = model.ProviderClaude, "original"
	d.mu.Unlock()

	r := chatDo(t, d, proto.MoveToWorktree{Chat: pane, Name: "iso"})
	if r.Code != "" {
		t.Fatalf("move: %+v", r)
	}
	tree := filepath.Join(repo, ".worktrees", "iso")
	w := d.state().Workspaces[1]
	if w.Path != tree || w.WorktreeRoot != repo {
		t.Fatalf("new tab %+v", w)
	}
	if got := f.pane(1).cfg; got.Cwd != tree || !strings.Contains(strings.Join(got.Cmd, " "), "--resume original") {
		t.Fatalf("fork config %+v", got)
	}
	checkMoved(t, repo, tree, r.Message)
}

// TestChatHandoff: a handoff opens a new chat in the same folder on the
// provider asked for, its first message a recap of the source chat with
// the branch and the uncommitted files; the source does not change.
func TestChatHandoff(t *testing.T) {
	spy := &spyProvider{}
	d, _ := moveDaemon(t, spy)
	repo := moveRepo(t)
	src := chatDo(t, d, proto.ChatNew{Dir: repo, Prompt: "Plan the login fix", Model: "opus"}).Chat
	waitUntil(t, "turn one", func() bool { c := chatSummary(d, src); return c.Turns == 1 && c.State == session.StateReady })
	before := chatItems(t, d, src)

	r := chatDo(t, d, proto.ChatHandoff{Chat: src, Provider: model.ProviderCodex, Model: "gpt"})
	if r.Code != "" || r.Chat == "" || r.Chat == src {
		t.Fatalf("handoff: %+v", r)
	}
	cfg := chatConfig(t, d, r.Chat)
	if cfg.Provider != model.ProviderCodex || cfg.Model != "gpt" || cfg.Cwd != repo {
		t.Errorf("new chat config %+v", cfg)
	}
	waitUntil(t, "the recap sent", func() bool { return len(spy.sent()) == 2 })
	sent := spy.sent()[1]
	for _, want := range []string{"Handoff", "Branch: main", "- Plan the login fix", "Handled: Plan the login fix", "a.txt", "new.txt", "HEAD: " + gitIn(t, repo, "rev-parse", "--short=12", "HEAD")} {
		if !strings.Contains(sent, want) {
			t.Errorf("first message lacks %q:\n%s", want, sent)
		}
	}
	if got := chatItems(t, d, src); strings.Join(got, "\n") != strings.Join(before, "\n") {
		t.Errorf("the source changed: %q", got)
	}

	// No provider: a fresh thread on the source's provider and model.
	r = chatDo(t, d, proto.ChatHandoff{Chat: src})
	if r.Code != "" {
		t.Fatalf("fresh thread: %+v", r)
	}
	if cfg := chatConfig(t, d, r.Chat); cfg.Provider != model.ProviderClaude || cfg.Model != "opus" {
		t.Errorf("fresh thread config %+v", cfg)
	}
	if r := chatDo(t, d, proto.ChatHandoff{Chat: "missing"}); r.Code != "not-found" {
		t.Errorf("handoff of a missing chat: %+v", r)
	}
}

// TestPaneHandoff: a handoff from a Claude Code pane recaps the pane's
// transcript into a new chat in the pane's folder.
func TestPaneHandoff(t *testing.T) {
	spy := &spyProvider{}
	d, _ := moveDaemon(t, spy)
	dir := t.TempDir()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	must(t, os.WriteFile(path, []byte(`{"type":"user","uuid":"p1","timestamp":"2026-11-18T10:00:00Z","message":{"role":"user","content":"list files"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-11-18T10:00:01Z","message":{"id":"m1","model":"claude-opus-5-5","content":[{"type":"text","text":"Three files."}]}}
`), 0o600))
	must(t, d.handle(context.Background(), proto.NewSession{Cwd: dir, Cmd: []string{"claude"}}))
	d.mu.Lock()
	pane := d.st.Panes[0].ID
	d.st.Panes[0].Provider, d.st.Panes[0].SessionID, d.st.Panes[0].Transcript = model.ProviderClaude, "s", path
	d.mu.Unlock()

	r := chatDo(t, d, proto.ChatHandoff{Chat: pane, Provider: model.ProviderCodex})
	if r.Code != "" || r.Chat == "" {
		t.Fatalf("handoff: %+v", r)
	}
	if cfg := chatConfig(t, d, r.Chat); cfg.Provider != model.ProviderCodex || cfg.Cwd != dir {
		t.Errorf("new chat config %+v", cfg)
	}
	waitUntil(t, "the recap sent", func() bool { return len(spy.sent()) == 1 })
	if sent := spy.sent()[0]; !strings.Contains(sent, "- list files") || !strings.Contains(sent, "Three files.") {
		t.Errorf("first message:\n%s", sent)
	}
}
