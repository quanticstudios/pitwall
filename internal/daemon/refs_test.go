package daemon

import (
	"context"
	"os"
	"path/filepath"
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
	repo := filepath.Join(t.TempDir(), "repo")
	gitT(t, filepath.Dir(repo), "init", "--quiet", "--initial-branch=main", repo)
	gitT(t, repo, "commit", "--quiet", "--allow-empty", "-m", "one")
	wt := filepath.Join(t.TempDir(), "wt")
	gitT(t, repo, "worktree", "add", "--quiet", "-b", "topic", wt)
	if fi, err := os.Stat(filepath.Join(wt, ".git")); err != nil || fi.IsDir() {
		t.Fatalf("worktree .git is not a gitfile: %v %v", fi, err)
	}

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
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go d.refsLoop(ctx, every)
	watched := func() []string {
		d.mu.Lock()
		defer d.mu.Unlock()
		return slices.Clone(d.refRepos)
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
	deadline := time.Now().Add(15 * time.Second)
	for len(watched()) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("watched repos %v, want one for the checkout and its worktree", watched())
		}
		time.Sleep(10 * time.Millisecond)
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
			c.until("the worktree's new branch", func() map[string]any {
				for _, m := range c.pushed {
					if m["type"] == "sessionsChanged" && at(m, "changed.0.id") == "cw" && at(m, "changed.0.branch") == "made" {
						return m
					}
				}
				return nil
			})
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
