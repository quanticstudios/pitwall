package model

import "testing"

// A worker on another machine hangs under its parent here though its group
// is its own machine's; a tab here with a parent in another group does not.
func TestRootRemoteParent(t *testing.T) {
	s := State{Workspaces: []Workspace{
		{ID: "p", SessionID: "s", ProjectID: "here"},
		{ID: "w", SessionID: "s", ProjectID: "there", Parent: "p", RemoteParent: true},
		{ID: "l", SessionID: "s", ProjectID: "other", Parent: "p"},
	}}
	if got := s.Root(s.Workspaces[1]); got != "p" {
		t.Errorf("remote worker's root %q, want p", got)
	}
	if got := s.Root(s.Workspaces[2]); got != "" {
		t.Errorf("a tab of another group hangs under %q", got)
	}
}

// A worker whose parent closed still hangs under the closed tab's live
// ancestor in the same session and group, so a sub-agent of a closed
// worker never shows as a top-level tab.
func TestRootThroughClosed(t *testing.T) {
	s := State{
		Workspaces: []Workspace{
			{ID: "o", SessionID: "s"},
			{ID: "g", SessionID: "s", Parent: "m"},
			{ID: "x", SessionID: "s", Parent: "gone"},
			{ID: "y", SessionID: "t", Parent: "m"},
		},
		Closed: []ClosedTab{
			{ID: "c1", Tab: Workspace{ID: "m", SessionID: "s", Parent: "o"}},
			{ID: "c2", Tab: Workspace{ID: "gone", SessionID: "s"}},
		},
	}
	for _, tc := range []struct{ id, want string }{
		{"g", "o"}, // its worker closed, its orchestrator is open
		{"x", ""},  // no open tab above it
		{"y", ""},  // the closed tab is of another session
	} {
		if got := s.Root(*s.Workspace(tc.id)); got != tc.want {
			t.Errorf("Root(%s) = %q, want %q", tc.id, got, tc.want)
		}
	}
	// Reopened, the worker is the parent again and the root stays.
	s.Workspaces = append(s.Workspaces, Workspace{ID: "m", SessionID: "s", Parent: "o"})
	if got := s.Root(*s.Workspace("g")); got != "o" {
		t.Errorf("after reopen Root(g) = %q, want o", got)
	}
}
