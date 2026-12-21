package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	o.HandoffGit = handoffGit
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
	// One more tab in the checkout, and one in a worktree of it, which the
	// move does not name.
	must(t, d.handle(context.Background(), proto.NewSession{Cwd: repo, Name: "other"}))
	side := filepath.Join(repo, ".worktrees", "side")
	gitIn(t, repo, "worktree", "add", "-q", "--detach", side)
	must(t, d.handle(context.Background(), proto.NewSession{Cwd: side, Name: "elsewhere"}))

	r := chatDo(t, d, proto.MoveToWorktree{Chat: src, Name: "iso"})
	if r.Code != "" || r.Chat == "" || r.Chat == src {
		t.Fatalf("move: %+v", r)
	}
	if !strings.Contains(r.Message, "Other tabs still work in "+repo+" (other)") {
		t.Errorf("result %q does not warn of the other tab alone", r.Message)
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
	// A refusal names the source, whose composer shows it.
	if r := chatDo(t, d, proto.ChatHandoff{Chat: src, Provider: model.ProviderPi}); r.Code != "unsupported" || r.Chat != src {
		t.Errorf("handoff to a provider pitwall cannot run: %+v", r)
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

// TestMoveChatRefusedModeKeepsCheckout: a fork the permission mode
// refuses in the new worktree fails before the changes move, so the
// checkout keeps them and no worktree stays.
func TestMoveChatRefusedModeKeepsCheckout(t *testing.T) {
	spy := &spyProvider{}
	d, _ := moveDaemon(t, spy)
	repo := moveRepo(t)
	src := chatDo(t, d, proto.ChatNew{Dir: repo, Prompt: "one", Mode: "bypassPermissions"}).Chat
	waitUntil(t, "turn one", func() bool { c := chatSummary(d, src); return c.Turns == 1 && c.State == session.StateReady })
	must(t, os.MkdirAll(filepath.Join(repo, ".claude"), 0o700))
	must(t, os.WriteFile(filepath.Join(repo, ".claude", "settings.json"), []byte(`{"permissions":{"disableBypassPermissionsMode":"disable"}}`), 0o600))
	gitIn(t, repo, "add", ".claude/settings.json")
	gitIn(t, repo, "commit", "-q", "-m", "no bypass", "--", ".claude/settings.json")
	before := gitIn(t, repo, "status", "--porcelain")

	r := chatDo(t, d, proto.MoveToWorktree{Chat: src, Name: "iso"})
	if r.Code == "" || !strings.Contains(r.Message, "permission mode") {
		t.Fatalf("move: %+v, want the mode refused", r)
	}
	if got := gitIn(t, repo, "status", "--porcelain"); got != before {
		t.Errorf("checkout %q, want %q", got, before)
	}
	if _, err := os.Stat(filepath.Join(repo, ".worktrees", "iso")); !os.IsNotExist(err) {
		t.Errorf("worktree left: %v", err)
	}
}

// movePane is an idle Claude Code pane in repo's main checkout.
func movePane(t *testing.T, d *Daemon, repo string) string {
	t.Helper()
	must(t, d.handle(context.Background(), proto.NewSession{Cwd: repo, Cmd: []string{"claude"}}))
	d.mu.Lock()
	defer d.mu.Unlock()
	p := &d.st.Panes[len(d.st.Panes)-1]
	p.Provider, p.SessionID = model.ProviderClaude, "original"
	return p.ID
}

// TestMovePaneCarryFailure: a carry that fails before the checkout changed
// removes the new worktree; one that fails after keeps it, since it holds
// the changes.
func TestMovePaneCarryFailure(t *testing.T) {
	for _, after := range []bool{false, true} {
		t.Run(fmt.Sprint("after the stash ", after), func(t *testing.T) {
			d, _ := moveDaemon(t, &spyProvider{})
			repo := moveRepo(t)
			pane := movePane(t, d, repo)
			boom := errors.New("injected")
			if after {
				boom = fmt.Errorf("%w: injected", gitstat.ErrMoveIncomplete)
			}
			err := d.forkPaneWith(context.Background(), proto.ForkPane{Pane: pane, Worktree: "iso"}, func(context.Context, string, string) error { return boom })
			if !errors.Is(err, boom) {
				t.Fatalf("fork = %v", err)
			}
			_, serr := os.Stat(filepath.Join(repo, ".worktrees", "iso"))
			if after != (serr == nil) {
				t.Errorf("worktree there = %v, want %v", serr == nil, after)
			}
		})
	}
}

// TestMovePaneCodexElsewhere: a Codex pane whose session folder (--cd) is
// a linked worktree does not move, though its own folder is the main
// checkout; the worktree's changes stay.
func TestMovePaneCodexElsewhere(t *testing.T) {
	d, _ := moveDaemon(t, &spyProvider{})
	repo := moveRepo(t)
	linked := filepath.Join(repo, ".worktrees", "linked")
	gitIn(t, repo, "worktree", "add", "-q", "--detach", linked)
	must(t, os.WriteFile(filepath.Join(linked, "wip.txt"), []byte("wip\n"), 0o600))
	must(t, d.handle(context.Background(), proto.NewSession{Cwd: repo, Cmd: []string{"codex", "--cd", linked}}))
	d.mu.Lock()
	pane := d.st.Panes[0].ID
	d.st.Panes[0].Provider, d.st.Panes[0].SessionID = model.ProviderCodex, "original"
	d.mu.Unlock()

	r := chatDo(t, d, proto.MoveToWorktree{Chat: pane, Name: "iso"})
	if r.Code == "" || !strings.Contains(r.Message, "worktree already") || r.Chat != pane {
		t.Fatalf("move: %+v, want a refusal that names the pane", r)
	}
	if got := gitIn(t, linked, "status", "--porcelain"); got != "?? wip.txt" {
		t.Errorf("linked worktree %q", got)
	}
}

// TestMovePreview: before a move the daemon lists the checkout's
// uncommitted files and the other tabs working in it, each with the
// uncommitted files its transcript edited; from a worktree it says why the
// move would be refused.
func TestMovePreview(t *testing.T) {
	d, _ := moveDaemon(t, &spyProvider{})
	repo := moveRepo(t)
	must(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("readme\n"), 0o600))
	src := chatDo(t, d, proto.ChatNew{Dir: repo, Prompt: "one"}).Chat
	editor := chatDo(t, d, proto.ChatNew{Dir: repo, Prompt: "tools"}).Chat
	for _, id := range []string{src, editor} {
		waitUntil(t, "turn one", func() bool { c := chatSummary(d, id); return c.Turns == 1 && c.State == session.StateReady })
	}
	must(t, d.handle(context.Background(), proto.NewSession{Cwd: repo, Name: "plain"}))
	w := chatTab(t, d, editor)
	name := cmp.Or(w.Label, w.Name, w.ID)

	r := d.worktreeQuery(context.Background(), proto.WorktreeQuery{Move: src})
	if r.Err != "" {
		t.Fatalf("preview: %s", r.Err)
	}
	if got := strings.Join(r.Changed, " "); got != "a.txt b.txt README.md new.txt" {
		t.Errorf("Changed = %q", got)
	}
	// A second plain tab of the same name, as a rename can leave it, keeps
	// a line of its own.
	must(t, d.handle(context.Background(), proto.NewSession{Cwd: repo, Name: "plain2"}))
	d.mu.Lock()
	for i := range d.st.Workspaces {
		if d.st.Workspaces[i].Name == "plain2" {
			d.st.Workspaces[i].Name = "plain"
		}
	}
	d.mu.Unlock()
	r = d.worktreeQuery(context.Background(), proto.WorktreeQuery{Move: src})
	if len(r.Others) != 3 {
		t.Fatalf("Others = %+v, want %s and two plain tabs", r.Others, name)
	}
	for _, o := range r.Others {
		switch {
		case o.ID == w.ID:
			if o.Name != name || !o.Transcript || len(o.Touched) != 1 || o.Touched[0] != "README.md" {
				t.Errorf("editor %+v, want README.md touched", o)
			}
		case o.Name != "plain" || o.Transcript || len(o.Touched) != 0:
			t.Errorf("plain tab %+v, want no transcript", o)
		}
	}
	ids := map[string]bool{}
	for _, o := range r.Others {
		ids[o.ID] = true
	}
	if len(ids) != 3 {
		t.Errorf("tabs share an id: %+v", r.Others)
	}

	side := filepath.Join(repo, ".worktrees", "side")
	gitIn(t, repo, "worktree", "add", "-q", "--detach", side)
	in := chatDo(t, d, proto.ChatNew{Dir: side, Prompt: "one"}).Chat
	if r := d.worktreeQuery(context.Background(), proto.WorktreeQuery{Move: in}); !strings.Contains(r.Err, "worktree already") {
		t.Errorf("preview from a worktree: %+v", r)
	}
}

// TestMovePreviewOffTheLoop: a move preview that waits on a busy chat does
// not hold up what the same connection sends after it.
func TestMovePreviewOffTheLoop(t *testing.T) {
	d, _ := moveDaemon(t, &spyProvider{})
	repo := moveRepo(t)
	src := chatDo(t, d, proto.ChatNew{Dir: repo, Prompt: "one"}).Chat
	waitUntil(t, "turn one", func() bool { c := chatSummary(d, src); return c.Turns == 1 && c.State == session.StateReady })
	c, err := d.chat(src)
	must(t, err)
	held, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	go c.run(func() { close(held); <-release })
	<-held

	server, client := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(10 * time.Second))
	go d.serveConn(context.Background(), server)
	conn := proto.NewConn(client)
	for _, m := range []any{proto.Hello{Kind: "cli", Version: proto.Version, Level: proto.Level}, proto.WorktreeQuery{Move: src}, proto.Text{Pane: "none"}} {
		must(t, conn.Send(m))
	}
	for {
		m, err := conn.Recv()
		if err != nil {
			t.Fatalf("no reply to Text while a move preview waits: %v", err)
		}
		if _, ok := m.(proto.WorktreeInfo); ok {
			t.Fatal("the preview answered while its chat was held")
		}
		if e, ok := m.(proto.Error); ok && strings.Contains(e.Message, "no pane none") {
			return
		}
	}
}

// TestMoveRefusesStalePreview: a move that carries the files its
// confirmation listed is refused, changing nothing, when the checkout's
// uncommitted files changed since; with the list as it is now it moves.
func TestMoveRefusesStalePreview(t *testing.T) {
	for _, pane := range []bool{false, true} {
		t.Run(fmt.Sprint("pane ", pane), func(t *testing.T) {
			d, _ := moveDaemon(t, &spyProvider{})
			repo := moveRepo(t)
			var src string
			if pane {
				src = movePane(t, d, repo)
			} else {
				src = chatDo(t, d, proto.ChatNew{Dir: repo, Prompt: "one"}).Chat
				waitUntil(t, "turn one", func() bool { c := chatSummary(d, src); return c.Turns == 1 && c.State == session.StateReady })
			}
			shown := d.worktreeQuery(context.Background(), proto.WorktreeQuery{Move: src}).Changed
			must(t, os.WriteFile(filepath.Join(repo, "late.txt"), []byte("late\n"), 0o600))
			before := gitIn(t, repo, "status", "--porcelain")

			r := chatDo(t, d, proto.MoveToWorktree{Chat: src, Name: "iso", Changed: shown, Previewed: true})
			if r.Code == "" || r.Message != "Files changed since the preview; check the list again" || r.Source != src {
				t.Fatalf("move: %+v, want the stale preview refused", r)
			}
			if got := gitIn(t, repo, "status", "--porcelain"); got != before {
				t.Errorf("checkout %q, want %q", got, before)
			}
			if _, err := os.Stat(filepath.Join(repo, ".worktrees", "iso")); !os.IsNotExist(err) {
				t.Errorf("worktree left: %v", err)
			}

			shown = d.worktreeQuery(context.Background(), proto.WorktreeQuery{Move: src}).Changed
			if r := chatDo(t, d, proto.MoveToWorktree{Chat: src, Name: "iso", Changed: shown, Previewed: true}); r.Code != "" || r.Source != src {
				t.Fatalf("move with the list as it is: %+v", r)
			}
		})
	}
}

func TestHandoffWarmup(t *testing.T) {
	p := &stubProvider{}
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: p}
	release := make(chan struct{})
	o.HandoffGit = func(ctx context.Context, _ string) string {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return ""
	}
	d := newDaemon(t, o)
	id := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Prompt: "first"}).Chat
	driver := p.driver(t)
	usage := func(n int64) {
		driver.event(session.Event{Type: session.EventUsage, ContextTokens: &n, MaxTokens: new(int64(100))})
	}
	usage(74)
	driver.end(session.TurnCompleted)
	waitUntil(t, "idle", func() bool { return chatSummary(d, id).State == session.StateReady })
	if got := chatSummary(d, id).HandoffRecap; got != "" {
		t.Fatalf("at 74%%: %q", got)
	}
	usage(75)
	waitUntil(t, "preparing", func() bool { return chatSummary(d, id).HandoffRecap == "preparing" })
	data, err := json.Marshal(chatSummary(d, id))
	close(release)
	if err != nil || strings.Contains(string(data), "handoffRecap") {
		t.Fatalf("web chat: %s, %v", data, err)
	}
	waitUntil(t, "ready", func() bool { return chatSummary(d, id).HandoffRecap == "ready" })
	if r := chatDo(t, d, proto.ChatSend{Chat: id, Text: "second"}); r.Code != "" {
		t.Fatal(r)
	}
	if got := chatSummary(d, id).HandoffRecap; got != "" {
		t.Fatalf("new turn: %q", got)
	}
}

func TestHandoffReusesRecap(t *testing.T) {
	p := &stubProvider{}
	spy := &spyProvider{}
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: p, model.ProviderCodex: spy}
	var calls atomic.Int32
	dir := t.TempDir()
	o.HandoffGit = func(_ context.Context, cwd string) string {
		if cwd != dir {
			t.Errorf("git dir %q, want %q", cwd, dir)
		}
		return fmt.Sprintf("HEAD: %d\n", calls.Add(1))
	}
	d := newDaemon(t, o)
	id := chatDo(t, d, proto.ChatNew{Dir: dir, Prompt: "first"}).Chat
	c, err := d.chat(id)
	if err != nil {
		t.Fatal(err)
	}
	c.do(func() { c.cfg.Cwd = "" })
	driver := p.driver(t)
	driver.event(session.Event{Type: session.EventUsage, ContextTokens: new(int64(75)), MaxTokens: new(int64(100))})
	driver.end(session.TurnCompleted)
	waitUntil(t, "ready", func() bool { return chatSummary(d, id).HandoffRecap == "ready" })
	handoff := func(provider model.Provider, want string) {
		t.Helper()
		r := chatDo(t, d, proto.ChatHandoff{Chat: id, Provider: provider})
		if r.Code != "" {
			t.Fatal(r)
		}
		msg := strings.Join(chatItems(t, d, r.Chat), "\n")
		if !strings.Contains(msg, want) {
			t.Fatalf("want %q in %q", want, msg)
		}
	}
	handoff("", "HEAD: 1")
	handoff(model.ProviderCodex, "HEAD: 1")
	if calls.Load() != 1 {
		t.Fatalf("built %d recaps", calls.Load())
	}
	ws := chatSummary(d, id).WorkspaceID
	d.mu.Lock()
	d.workspace(ws).Branch = "new-branch"
	d.mu.Unlock()
	handoff(model.ProviderCodex, "Branch: new-branch\nHEAD: 2")
	if r := chatDo(t, d, proto.ChatSend{Chat: id, Text: "second"}); r.Code != "" {
		t.Fatal(r)
	}
	handoff(model.ProviderCodex, "- second")
	if calls.Load() != 3 {
		t.Fatal("missing on-demand recap")
	}
}

func TestHandoffCancelsGit(t *testing.T) {
	p := &stubProvider{}
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: p}
	started := make(chan context.Context, 2)
	o.HandoffGit = func(ctx context.Context, _ string) string {
		started <- ctx
		<-ctx.Done()
		return "cancelled"
	}
	d := newDaemon(t, o)
	id := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Prompt: "first"}).Chat
	driver := p.driver(t)
	driver.event(session.Event{Type: session.EventUsage, ContextTokens: new(int64(75)), MaxTokens: new(int64(100))})
	for _, m := range []any{proto.ChatSend{Chat: id, Text: "second"}, proto.ChatArchive{Chat: id}} {
		driver.end(session.TurnCompleted)
		select {
		case ctx := <-started:
			if r := chatDo(t, d, m); r.Code != "" {
				t.Fatal(r)
			}
			waitUntil(t, "cancelled Git", func() bool { return ctx.Err() != nil })
		case <-time.After(5 * time.Second):
			t.Fatal("Git never started")
		}
	}
}

func TestHandoffNativeCompact(t *testing.T) {
	p := &fullCapProvider{}
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: p}
	d := newDaemon(t, o)
	id := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Prompt: "first"}).Chat
	p.mu.Lock()
	driver := p.drivers[0]
	p.mu.Unlock()
	driver.event(session.Event{Type: session.EventUsage, ContextTokens: new(int64(75)), MaxTokens: new(int64(100))})
	driver.end(session.TurnCompleted)
	waitUntil(t, "ready", func() bool { return chatSummary(d, id).HandoffRecap == "ready" })
	started, finished := make(chan struct{}), make(chan struct{})
	driver.mu.Lock()
	driver.compactStart, driver.compactDone = started, finished
	driver.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, _, err := (chatHub{d}).Compact(t.Context(), id, "")
		done <- err
	}()
	select {
	case <-started:
		if got := chatSummary(d, id).HandoffRecap; got != "" {
			t.Errorf("during compaction: %q", got)
		}
	case <-time.After(5 * time.Second):
		close(finished)
		t.Fatal("compaction did not start")
	}
	close(finished)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "ready after compact", func() bool { return chatSummary(d, id).HandoffRecap == "ready" })
}

func TestHandoffWarmupAfterRestart(t *testing.T) {
	root := t.TempDir()
	f := &fakes{statsCalls: map[string]int{}}
	p := &stubProvider{}
	opts := func(o *Options) {
		o.Chats = root
		o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: p}
	}
	d, _, stop := runDaemon(t, f, opts)
	id := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Prompt: "first"}).Chat
	driver := p.driver(t)
	driver.event(session.Event{Type: session.EventUsage, ContextTokens: new(int64(75)), MaxTokens: new(int64(100))})
	driver.end(session.TurnCompleted)
	waitUntil(t, "idle", func() bool { return chatSummary(d, id).HandoffRecap != "" })
	stop()
	d, _, stop = runDaemon(t, f, opts)
	defer stop()
	if got := chatSummary(d, id); got.ID != id || got.HandoffRecap != "" {
		t.Fatalf("before read: %+v", got)
	}
	chatItems(t, d, id)
	waitUntil(t, "ready after read", func() bool { return chatSummary(d, id).HandoffRecap == "ready" })
}

func TestHandoffWarmupFollowsGit(t *testing.T) {
	p := &stubProvider{}
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: p}
	var calls atomic.Int32
	o.HandoffGit = func(context.Context, string) string { calls.Add(1); return "" }
	d := newDaemon(t, o)
	dir := filepath.Join(t.TempDir(), "repo") // the fake stats answer for paths ending in repo
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	id := chatDo(t, d, proto.ChatNew{Dir: dir, Prompt: "first"}).Chat
	driver := p.driver(t)
	driver.event(session.Event{Type: session.EventUsage, ContextTokens: new(int64(75)), MaxTokens: new(int64(100))})
	driver.end(session.TurnCompleted)
	waitUntil(t, "ready", func() bool { return chatSummary(d, id).HandoffRecap == "ready" })
	before := calls.Load()
	d.refreshStats(t.Context(), chatSummary(d, id).WorkspaceID) // the fake's stats change on every read
	waitUntil(t, "rebuilt after Git changed", func() bool {
		return calls.Load() > before && chatSummary(d, id).HandoffRecap == "ready"
	})
}
