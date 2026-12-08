package sidebar

import (
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

func TestCacheCold(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	st := func(prov model.Provider, exp time.Time, state model.AgentState) *model.State {
		s := &model.State{Panes: []model.Pane{{ID: "p", WorkspaceID: "w", Provider: prov, CacheExpires: exp}}}
		if state != "" {
			s.Activities = []model.Activity{{PaneID: "p", WorkspaceID: "w", State: state}}
		}
		return s
	}
	past, future := now.Add(-time.Minute), now.Add(time.Minute)
	for _, tc := range []struct {
		name string
		s    *model.State
		want bool
	}{
		{"idle and expired", st(model.ProviderClaude, past, model.StateCompleted), true},
		{"no activity yet", st(model.ProviderClaude, past, ""), true},
		{"still cached", st(model.ProviderClaude, future, model.StateCompleted), false},
		{"working", st(model.ProviderClaude, past, model.StateWorking), false},
		{"asks the user", st(model.ProviderClaude, past, model.StatePendingApproval), false},
		{"unknown", st(model.ProviderClaude, time.Time{}, model.StateCompleted), false},
		{"other agent", st(model.ProviderCodex, past, model.StateCompleted), false},
	} {
		if got := CacheCold(tc.s, "w", now); got != tc.want {
			t.Errorf("%s: CacheCold = %v, want %v", tc.name, got, tc.want)
		}
	}
	if p, busy := RecapPane(st(model.ProviderClaude, past, model.StateWorking), "w"); p != "p" || !busy {
		t.Errorf("RecapPane = %q %v, want p true", p, busy)
	}
	if p, _ := RecapPane(st(model.ProviderCodex, past, ""), "w"); p != "" {
		t.Errorf("RecapPane of a Codex tab = %q, want none", p)
	}
}
