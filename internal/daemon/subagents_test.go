package daemon

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// treeDaemon is an orchestrator tab o, its worker m in the worktree wt, and
// m's sub-agents g1 and g2 in the same folder. Each tab has one Claude pane,
// <tab>p, that has finished its turn with "result\nDONE".
func treeDaemon(t *testing.T) *Daemon {
	t.Helper()
	f := &fakes{statsCalls: map[string]int{}}
	repo := t.TempDir()
	wt := filepath.Join(repo, ".worktrees", "m")
	tab := func(id, parent, path string) model.Workspace {
		return model.Workspace{ID: id, SessionID: "s", Name: id, Parent: parent, Path: path,
			Tabs: []model.Tab{{ID: id + "t", Layout: &layout.Node{Pane: id + "p"}}}, ActiveTab: id + "t"}
	}
	m := tab("m", "o", wt)
	m.WorktreeRoot = repo
	f.saved = model.State{
		Sessions:   []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{tab("o", "", repo), m, tab("g1", "m", wt), tab("g2", "m", wt)},
	}
	for _, w := range f.saved.Workspaces {
		f.saved.Panes = append(f.saved.Panes, model.Pane{ID: w.ID + "p", WorkspaceID: w.ID})
	}
	o := f.options()
	o.Derive = agent.Derive
	o.RemoveWorktree = func(context.Context, string, string, bool, bool) error { return nil }
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range f.saved.Workspaces {
		claudeHook(t, d, w.ID+"p", `{"hook_event_name":"UserPromptSubmit","prompt":"work"}`)
		claudeHook(t, d, w.ID+"p", `{"hook_event_name":"Stop","last_assistant_message":"result\nDONE"}`)
	}
	return d
}

// open is which of ids are still open tabs.
func open(d *Daemon, ids ...string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.DeleteFunc(ids, func(id string) bool { return d.workspace(id) == nil })
}

// Closing a worker closes its finished sub-agents with it and keeps their
// replies; a working, pinned or focused sub-agent stays, under the
// orchestrator.
func TestCloseWorkerClosesFinishedSubagents(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *Daemon)
		stay   []string
	}{
		{"finished", func(*testing.T, *Daemon) {}, nil},
		{"working", func(t *testing.T, d *Daemon) {
			claudeHook(t, d, "g1p", `{"hook_event_name":"UserPromptSubmit","prompt":"more"}`)
		}, []string{"g1"}},
		{"pinned", func(t *testing.T, d *Daemon) { d.mu.Lock(); d.workspace("g2").Pinned = true; d.mu.Unlock() }, []string{"g2"}},
		{"focused", func(t *testing.T, d *Daemon) {
			d.mu.Lock()
			d.clients[&client{focus: "g1p"}] = struct{}{}
			d.mu.Unlock()
		}, []string{"g1"}},
		{"open PR", func(t *testing.T, d *Daemon) {
			d.mu.Lock()
			d.st.PRs = map[string]model.PR{"g2": {State: model.PROpen}}
			d.mu.Unlock()
		}, []string{"g2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := treeDaemon(t)
			tc.change(t, d)
			must(t, d.handle(t.Context(), proto.KillSession{WorkspaceID: "m"}))
			if got, want := open(d, "o", "m", "g1", "g2"), append([]string{"o"}, tc.stay...); !slices.Equal(got, want) {
				t.Fatalf("open tabs %v, want %v", got, want)
			}
			d.mu.Lock()
			for _, id := range tc.stay {
				if r := d.st.Root(*d.workspace(id)); r != "o" {
					t.Errorf("%s hangs under %q, want o", id, r)
				}
			}
			d.mu.Unlock()
			for _, id := range []string{"g1", "g2"} {
				if slices.Contains(tc.stay, id) {
					continue
				}
				if r := d.read(proto.Read{Pane: id + "p"}); r.Err != "" || r.Text != "result\nDONE" {
					t.Fatalf("%s closed reply: %+v", id, r)
				}
			}
		})
	}
}

// The orchestrator's Close finished workers takes the finished sub-agents
// of a worker that still works, and of one that already closed.
func TestCloseDoneWorkersGrandchildren(t *testing.T) {
	d := treeDaemon(t)
	claudeHook(t, d, "mp", `{"hook_event_name":"UserPromptSubmit","prompt":"more"}`)
	claudeHook(t, d, "g2p", `{"hook_event_name":"UserPromptSubmit","prompt":"more"}`)
	must(t, d.closeDoneWorkers("o"))
	if got := open(d, "o", "m", "g1", "g2"); !slices.Equal(got, []string{"o", "m", "g2"}) {
		t.Fatalf("open tabs %v, want o m g2", got)
	}
	// m closes by hand while g2 works; g2 finishes later.
	must(t, d.handle(t.Context(), proto.KillSession{WorkspaceID: "m"}))
	claudeHook(t, d, "g2p", `{"hook_event_name":"Stop","last_assistant_message":"result\nDONE"}`)
	must(t, d.closeDoneWorkers("o"))
	if got := open(d, "o", "g2"); !slices.Equal(got, []string{"o"}) {
		t.Fatalf("open tabs %v, want o", got)
	}
}

// The close-done timer closes a finished worker with its finished
// sub-agents once, one closed record each.
func TestCheckDoneWorkersSubagents(t *testing.T) {
	d := treeDaemon(t)
	start := time.Now()
	d.checkDoneWorkers(start)
	d.checkDoneWorkers(start.Add(10 * time.Minute))
	if got := open(d, "o", "m", "g1", "g2"); !slices.Equal(got, []string{"o"}) {
		t.Fatalf("open tabs %v, want o", got)
	}
	d.mu.Lock()
	n := len(d.st.Closed)
	d.mu.Unlock()
	if n != 3 {
		t.Fatalf("%d closed records, want 3", n)
	}
}

// Removing a worker's worktree closes its finished sub-agents first, so they
// neither block the removal nor stay open without their folder; a working
// one still blocks it.
func TestDeleteWorkspaceSubagents(t *testing.T) {
	d := treeDaemon(t)
	claudeHook(t, d, "g1p", `{"hook_event_name":"UserPromptSubmit","prompt":"more"}`)
	if err := d.handle(t.Context(), proto.DeleteWorkspace{WorkspaceID: "m"}); err == nil {
		t.Fatal("removed the worktree a working sub-agent is in")
	}
	claudeHook(t, d, "g1p", `{"hook_event_name":"Stop","last_assistant_message":"result\nDONE"}`)
	must(t, d.handle(t.Context(), proto.DeleteWorkspace{WorkspaceID: "m"}))
	if got := open(d, "o", "m", "g1", "g2"); !slices.Equal(got, []string{"o"}) {
		t.Fatalf("open tabs %v, want o", got)
	}
	if r := d.read(proto.Read{Pane: "g1p"}); r.Err != "" || r.Text != "result\nDONE" {
		t.Fatalf("g1 closed reply: %+v", r)
	}
}
