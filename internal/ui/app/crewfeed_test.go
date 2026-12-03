package app

import (
	"context"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
)

// TestCrewFeedBackground: a hovered orchestrator's feed comes whether or
// not its tab is the active one: a chat's through the backend, without
// touching the panel's chat cache, and a terminal's from the hover cards'
// transcript watcher.
func TestCrewFeedBackground(t *testing.T) {
	old := watchFeed
	t.Cleanup(func() { watchFeed = old })
	watchFeed = func(_ context.Context, _ model.Provider, path string, changed func(flow.Feed)) {
		changed(flow.Feed{Usage: flow.Usage{Model: "claude-opus-5-5"}, Subagents: []flow.Subagent{{}}})
	}
	b := &chatBackend{FakeBackend: NewFakeBackend()}
	u := &ui{b: b, panes: map[string]*paneUI{}}
	defer u.usage.prune(nil)
	st := &model.State{
		Workspaces: []model.Workspace{{ID: "wc", Chat: "c1"}, {ID: "wt"}, {ID: "active"}},
		Panes:      []model.Pane{{ID: "pt", WorkspaceID: "wt", Provider: model.ProviderClaude, Transcript: "/t/o.jsonl"}},
	}
	u.panel.lastWS = "active"
	if f := u.crewFeed(st, "wc", func() {}); f == nil || len(b.asked) == 0 || b.asked[0] != "c1" {
		t.Fatalf("background chat: feed %v, asked %v; want its feed through the backend", f, b.asked)
	}
	if len(u.panel.chatSubs) != 0 {
		t.Fatal("a hover filled the panel's chat cache, which drives auto-open")
	}
	var f *flow.Feed
	for end := time.Now().Add(5 * time.Second); f == nil && time.Now().Before(end); time.Sleep(time.Millisecond) {
		f = u.crewFeed(st, "wt", func() {})
	}
	if f == nil || len(f.Subagents) != 1 || f.Usage.Model != "claude-opus-5-5" {
		t.Fatalf("background terminal: feed %+v, want its transcript's", f)
	}
}

// TestCrewFeedFocusedPane: a terminal orchestrator with two agent panes,
// both read: the card takes the focused pane's feed, and the other's
// subagents when the focused one has none.
func TestCrewFeedFocusedPane(t *testing.T) {
	old := watchFeed
	t.Cleanup(func() { watchFeed = old })
	watchFeed = func(_ context.Context, _ model.Provider, path string, changed func(flow.Feed)) {
		if path == "/t/old.jsonl" {
			changed(flow.Feed{Usage: flow.Usage{Model: "claude-sonnet-5-5"}, Subagents: []flow.Subagent{{}}})
		} else {
			changed(flow.Feed{Usage: flow.Usage{Model: "claude-opus-5-5"}})
		}
	}
	u := &ui{b: NewFakeBackend(), panes: map[string]*paneUI{}}
	defer u.usage.prune(nil)
	st := &model.State{
		Workspaces: []model.Workspace{{ID: "wt", ActiveTab: "t", Tabs: []model.Tab{{ID: "t", Layout: layout.Split(layout.Leaf("p1"), "p1", "p2", layout.Horizontal)}}}},
		Panes: []model.Pane{
			{ID: "p1", WorkspaceID: "wt", Provider: model.ProviderClaude, Transcript: "/t/old.jsonl"},
			{ID: "p2", WorkspaceID: "wt", Provider: model.ProviderClaude, Transcript: "/t/crew.jsonl"},
		},
	}
	u.nav.focus = map[string]string{focusKey("wt", "t"): "p2"}
	var f *flow.Feed
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if f = u.crewFeed(st, "wt", func() {}); f != nil && f.Usage.Model == "claude-opus-5-5" && len(f.Subagents) == 1 {
			break
		}
	}
	if f == nil || f.Usage.Model != "claude-opus-5-5" || len(f.Subagents) != 1 {
		t.Fatalf("feed %+v, want the focused pane's model with the other pane's subagents", f)
	}
}
