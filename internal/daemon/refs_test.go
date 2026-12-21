package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// refsPushes counts the refsChanged frames c has for chat. Callers hold c.mu.
func refsPushes(c *wsClient, chat string) int {
	n := 0
	for _, m := range c.pushed {
		if m["type"] == "refsChanged" && m["sessionId"] == chat {
			n++
		}
	}
	return n
}

// TestWebRefsChanged: a client that asks for refsChanged hears of a
// branch made, a checkout in a worktree whose .git is a gitfile, a branch
// deleted and a branch moved, for every chat on the repo; one watch serves
// the repo's main checkout and its worktree, and it stops with the last
// chat. A sidebar client that did not ask hears nothing.
func TestWebRefsChanged(t *testing.T) {
	const every = 20 * time.Millisecond
	repo, wt := refsRepo(t, t.TempDir())
	d := refsDaemon(t, repo, wt)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go d.refsLoop(ctx, every)
	watched := func() []string {
		d.mu.Lock()
		defer d.mu.Unlock()
		return slices.Clone(d.refRepos)
	}

	// The first read pushes; the clients come after it.
	deadline := time.Now().Add(15 * time.Second)
	for len(watched()) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("watched repos %v, want one for the checkout and its worktree", watched())
		}
		time.Sleep(10 * time.Millisecond)
	}

	addr := webOn(t, d)
	legacy, legacyWelcome := dialWebHello(t, addr, "legacy", webToken)
	plain, plainWelcome := dialWebHello(t, addr, "plain", webToken, "sidebarState")
	c, welcome := dialWebHello(t, addr, "refs", webToken, "sidebarState", "refsChanged")
	defer checkSidebarFrames(t, plain, c)
	if slices.Contains(legacyWelcome["capabilities"].([]any), any("refsChanged")) {
		t.Errorf("a client without sidebarState was offered refsChanged: %v", legacyWelcome)
	}
	for _, w := range []map[string]any{plainWelcome, welcome} {
		if !slices.Contains(w["capabilities"].([]any), any("refsChanged")) {
			t.Errorf("welcome lacks refsChanged: %v", w)
		}
	}
	for _, client := range []*wsClient{legacy, plain, c} {
		if got := client.call(map[string]any{"type": "subscribeSessions"}); got["ok"] != true {
			t.Fatalf("subscribeSessions: %v", got)
		}
		client.wait(map[string]any{"type": "sessions"})
	}

	for _, step := range []struct {
		what string
		dir  string
		args []string
	}{
		{"create", repo, []string{"branch", "made"}},
		{"checkout in the worktree", wt, []string{"checkout", "--quiet", "made"}},
		{"delete", repo, []string{"branch", "--quiet", "-D", "topic"}},
		{"move", repo, []string{"commit", "--quiet", "--allow-empty", "-m", "two"}},
	} {
		c.mu.Lock()
		before := [2]int{refsPushes(c, "cm"), refsPushes(c, "cw")}
		c.mu.Unlock()
		gitT(t, step.dir, step.args...)
		m := c.until(step.what, func() map[string]any {
			for _, m := range c.pushed {
				if m["type"] == "refsChanged" && refsPushes(c, "cm") > before[0] && refsPushes(c, "cw") > before[1] {
					return m
				}
			}
			return nil
		})
		if m["workspaceId"] == nil {
			t.Errorf("%s: push has no workspaceId: %v", step.what, m)
		}
		if step.what == "checkout in the worktree" {
			// The new branch comes first, so a client that re-reads on the push has it.
			c.mu.Lock()
			branch, push, n := -1, -1, 0
			for i, m := range c.pushed {
				if branch < 0 && m["type"] == "sessionsChanged" && at(m, "changed.0.id") == "cw" && at(m, "changed.0.branch") == "made" {
					branch = i
				}
				if m["type"] == "refsChanged" && m["sessionId"] == "cw" {
					if n++; n == before[1]+1 {
						push = i
					}
				}
			}
			c.mu.Unlock()
			if branch < 0 || branch > push {
				t.Errorf("the worktree's new branch came at frame %d, its refsChanged at %d: want the branch first", branch, push)
			}
		}
	}
	for _, other := range []*wsClient{legacy, plain} {
		other.mu.Lock()
		for _, m := range other.pushed {
			if m["type"] == "refsChanged" {
				t.Errorf("a client that did not ask got %v", m)
			}
		}
		other.mu.Unlock()
	}

	d.mu.Lock()
	d.st.Chats = d.st.Chats[:1] // the worktree's chat closes: the main checkout keeps the watch
	d.changed()
	d.mu.Unlock()
	time.Sleep(10 * every)
	if got := watched(); len(got) != 1 {
		t.Fatalf("watched %v with one chat left on the repo", got)
	}
	d.mu.Lock()
	d.st.Chats = nil
	d.changed()
	d.mu.Unlock()
	deadline = time.Now().Add(15 * time.Second)
	for len(watched()) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("still watching %v after the last chat closed", watched())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// refsRepo makes a repo under parent with one commit, and a worktree of it
// on the branch topic, whose .git is a gitfile.
func refsRepo(t *testing.T, parent string) (repo, wt string) {
	t.Helper()
	repo, wt = filepath.Join(parent, "repo"), filepath.Join(parent, "wt")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	gitT(t, parent, "init", "--quiet", "--initial-branch=main", repo)
	gitT(t, repo, "commit", "--quiet", "--allow-empty", "-m", "one")
	gitT(t, repo, "worktree", "add", "--quiet", "-b", "topic", wt)
	if fi, err := os.Stat(filepath.Join(wt, ".git")); err != nil || fi.IsDir() {
		t.Fatalf("worktree .git is not a gitfile: %v %v", fi, err)
	}
	return repo, wt
}

// refsDaemon is a daemon with the chat cm in repo and cw in its worktree wt.
func refsDaemon(t *testing.T, repo, wt string) *Daemon {
	t.Helper()
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.Branch = gitBranch
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.savePending = true
	d.st.Sessions = []model.Session{{ID: "s"}}
	d.st.Workspaces = []model.Workspace{
		{ID: "wm", SessionID: "s", Path: repo, Branch: "main"},
		{ID: "ww", SessionID: "s", Path: wt, Branch: "topic"},
	}
	d.st.Chats = []model.Chat{
		{ID: "cm", WorkspaceID: "wm", Provider: model.ProviderClaude, State: "ready"},
		{ID: "cw", WorkspaceID: "ww", Provider: model.ProviderClaude, State: "ready"},
	}
	return d
}

// TestWebRefsChangedEdges: a change made after a client has the chats but
// before the repo's first read pushes; so do a remote branch a fetch makes
// or deletes, and a worktree's checkout in a repo whose path holds glob
// characters.
func TestWebRefsChangedEdges(t *testing.T) {
	name := "a[b]*"
	if runtime.GOOS == "windows" {
		name = "a[b]"
	}
	repo, wt := refsRepo(t, filepath.Join(t.TempDir(), name))
	d := refsDaemon(t, repo, wt)
	c, _ := dialWebHello(t, webOn(t, d), "refs", webToken, "sidebarState", "refsChanged")
	defer checkSidebarFrames(t, c)
	if got := c.call(map[string]any{"type": "subscribeSessions"}); got["ok"] != true {
		t.Fatalf("subscribeSessions: %v", got)
	}
	c.wait(map[string]any{"type": "sessions"})
	pushed := func(what string, step func()) {
		t.Helper()
		c.mu.Lock()
		before := [2]int{refsPushes(c, "cm"), refsPushes(c, "cw")}
		c.mu.Unlock()
		step()
		c.until(what, func() map[string]any {
			if refsPushes(c, "cm") > before[0] && refsPushes(c, "cw") > before[1] {
				return map[string]any{}
			}
			return nil
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	pushed("a branch made before the first read", func() {
		gitT(t, repo, "branch", "early")
		go d.refsLoop(ctx, 20*time.Millisecond)
	})
	pushed("a remote branch fetched", func() { gitT(t, repo, "update-ref", "refs/remotes/origin/fetched", "HEAD") })
	pushed("a remote branch pruned", func() { gitT(t, repo, "update-ref", "-d", "refs/remotes/origin/fetched") })
	pushed("a checkout in a worktree under a glob path", func() { gitT(t, wt, "checkout", "--quiet", "early") })
}
