package daemon

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestGroupPRIgnoresUnrelatedTabLookup(t *testing.T) {
	for _, tt := range []struct {
		name, dir, ref string
		number         int
	}{
		{name: "other repository", dir: "/repo/other", ref: "19", number: 19},
		{name: "other branch", dir: "/repo", ref: "stack"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakes{statsCalls: map[string]int{}}
			o := f.options()
			o.PRs = func(_ context.Context, dirs []string) map[string]forge.Result {
				if !slices.Equal(dirs, []string{tt.dir}) {
					t.Fatalf("ordinary PR lookup in %v, want %q", dirs, tt.dir)
				}
				return map[string]forge.Result{tt.dir: {Ref: "other", PR: &model.PR{Number: 19, State: model.PRMerged}}}
			}
			o.GroupPR = func(_ context.Context, dir, ref string) (*model.PR, error) {
				if dir != "/repo" || ref != tt.ref {
					t.Fatalf("group PR lookup in %q for %q, want /repo %q", dir, ref, tt.ref)
				}
				return &model.PR{Number: 19, State: model.PROpen}, nil
			}
			d, err := NewWith(o)
			must(t, err)
			d.st.Sessions = []model.Session{{ID: "s"}}
			d.st.Workspaces = []model.Workspace{
				{ID: "owner", SessionID: "s", Path: "/repo", RepoRoot: "/repo"},
				{ID: "worker", SessionID: "s", Path: "/repo", RepoRoot: "/repo", Branch: "stack", ActiveTab: "tab",
					Tabs: []model.Tab{{ID: "tab", Layout: &layout.Node{Pane: "p"}}}},
			}
			d.st.Panes = []model.Pane{{ID: "p", WorkspaceID: "worker", Cwd: tt.dir}}
			must(t, d.setFleetPlan("owner", model.FleetPlan{Stacks: []model.FleetStack{{Name: "stack", Branch: "stack", PR: tt.number}}}))
			now := time.Now()
			d.pollPRs(t.Context(), now)
			if pr := d.st.PRs["worker"]; pr.Number != 19 || pr.State != model.PRMerged {
				t.Fatalf("ordinary poll did not store the unrelated PR: %+v", pr)
			}
			d.pollGroupPRs(t.Context(), now)
			if pr := d.st.Fleet["owner"].Stacks[0].Pull; pr == nil || pr.Number != 19 || pr.State != model.PROpen {
				t.Fatalf("group poll got %+v, want open PR #19 from the plan's repo and branch", pr)
			}
		})
	}
}

func TestGroupPRRecoversCommonDir(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	var worktreeCalls, groupCalls int
	o.CommonDir = func(ctx context.Context, dir string) string {
		if dir == "/worktree" {
			worktreeCalls++
			if worktreeCalls == 1 {
				expired, cancel := context.WithTimeout(ctx, 0)
				defer cancel()
				<-expired.Done()
				return ""
			}
		}
		return "/repo/.git"
	}
	o.PRs = func(context.Context, []string) map[string]forge.Result {
		return map[string]forge.Result{"/worktree": {Ref: "stack", PR: &model.PR{Number: 19, State: model.PRMerged}}}
	}
	o.GroupPR = func(context.Context, string, string) (*model.PR, error) {
		groupCalls++
		return &model.PR{Number: 19, State: model.PROpen}, nil
	}
	d, err := NewWith(o)
	must(t, err)
	d.st.Sessions = []model.Session{{ID: "s"}}
	d.st.Workspaces = []model.Workspace{
		{ID: "owner", SessionID: "s", Path: "/repo", RepoRoot: "/repo"},
		{ID: "worker", SessionID: "s", Path: "/worktree", RepoRoot: "/worktree", Branch: "stack"},
	}
	must(t, d.setFleetPlan("owner", model.FleetPlan{Stacks: []model.FleetStack{{Name: "stack", Branch: "stack"}}}))
	now := time.Now()
	d.pollPRs(t.Context(), now)
	d.pollGroupPRs(t.Context(), now)
	d.pollGroupPRs(t.Context(), now.Add(time.Second))
	if worktreeCalls != 1 || groupCalls != 1 {
		t.Fatalf("during backoff: %d common-dir calls, %d group PR calls, want 1 each", worktreeCalls, groupCalls)
	}
	d.pollGroupPRs(t.Context(), now.Add(time.Minute))
	pr := d.st.Fleet["owner"].Stacks[0].Pull
	if worktreeCalls != 2 || groupCalls != 1 || pr == nil || pr.State != model.PRMerged {
		t.Fatalf("after backoff: %d common-dir calls, %d group PR calls, stack PR %+v", worktreeCalls, groupCalls, pr)
	}
}
