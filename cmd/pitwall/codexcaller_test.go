package main

import (
	"net"
	"os"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// codexTabs serves the state of two Codex tabs on one app-server: "first"
// started it, "second" came later. "gone" exited and left its session.
func codexTabs(t *testing.T) string {
	t.Helper()
	sock := sockPath(t, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	st := model.State{
		Sessions: []model.Session{{ID: "s", Name: "main"}},
		Workspaces: []model.Workspace{
			{ID: "wa", SessionID: "s", Name: "one"},
			{ID: "wb", SessionID: "s", Name: "two"},
		},
		Panes: []model.Pane{
			{ID: "first", WorkspaceID: "wa", Provider: model.ProviderCodex, SessionID: "sid-1"},
			{ID: "gone", WorkspaceID: "wa", Provider: model.ProviderCodex, SessionID: "sid-2", Exited: true},
			{ID: "second", WorkspaceID: "wb", Provider: model.ProviderCodex, SessionID: "sid-2"},
		},
	}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				c := proto.NewConn(nc)
				defer c.Close()
				for {
					m, err := c.Recv()
					if err != nil {
						return
					}
					if _, ok := m.(proto.Sync); ok {
						c.Send(proto.StateMsg{State: st, Level: proto.Level})
					}
				}
			}()
		}
	}()
	t.Setenv("PITWALL_SOCKET", sock)
	return sock
}

// TestClaimPane: a command from a tool shell of a shared Codex app-server
// acts for the tab whose session runs it, not the tab that started the
// server.
func TestClaimPane(t *testing.T) {
	codexTabs(t)
	for _, tc := range []struct{ name, cmd, pane, thread, session, want string }{
		{"the second tab's thread", "worktree", "first", "sid-2", "sid-2", "second"},
		{"its subagent", "council", "first", "sub", "sid-2", "second"},
		{"a Codex that sets no session", "new", "first", "sid-2", "", "second"},
		{"the tab that started the server", "new", "first", "sid-1", "sid-1", "first"},
		{"codex exec, in no pane", "new", "first", "other", "other", "first"},
		{"no Codex", "new", "first", "", "", "first"},
		{"a session left over in the daemon's environment", "new", "first", "", "sid-2", "first"},
		{"outside a pane", "new", "", "sid-2", "sid-2", ""},
		{"a hook, which the daemon places", "hook", "first", "sid-2", "sid-2", "first"},
	} {
		t.Setenv("PITWALL_PANE", tc.pane)
		t.Setenv("CODEX_THREAD_ID", tc.thread)
		t.Setenv("CODEX_SESSION_ID", tc.session)
		claimPane(tc.cmd)
		if got := os.Getenv("PITWALL_PANE"); got != tc.want {
			t.Errorf("%s: pane %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestSessionStartContextPane: the line that tells an agent where it runs
// names the Codex session's own tab, and none when no tab holds it.
func TestSessionStartContextPane(t *testing.T) {
	sock := codexTabs(t)
	for _, tc := range []struct {
		provider model.Provider
		sid      string
		want     string
	}{
		{model.ProviderCodex, "sid-2", `pane @second (tab #2 \"two\", session \"main\")`},
		{model.ProviderCodex, "new", ""},
		{model.ProviderClaude, "new", `pane @first (tab #1 \"one\", session \"main\")`},
	} {
		var out strings.Builder
		writeSessionStartContext(sock, "first", tc.provider, []byte(`{"session_id":"`+tc.sid+`"}`), &out)
		if got := out.String(); !strings.Contains(got, tc.want) || tc.want == "" && got != "" {
			t.Errorf("%s %s: %q, want %q", tc.provider, tc.sid, got, tc.want)
		}
	}
}
