package main

import (
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// codexTabs serves the state of two Codex tabs on one app-server: "first"
// started it, "second" came later and resumed the session that "parked" and
// the exited "gone" still name. "split" shares second's tab. "chat" is a
// Codex chat. It passes on each council a client starts.
func codexTabs(t *testing.T) (string, chan proto.CouncilStart) {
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
			{ID: "wa", SessionID: "s", Name: "one", Tabs: []model.Tab{{ID: "ta", Layout: &layout.Node{Pane: "first"}}}},
			{ID: "wb", SessionID: "s", Name: "two", Tabs: []model.Tab{{ID: "t", Layout: &layout.Node{Children: []*layout.Node{{Pane: "second"}, {Pane: "split"}, {Pane: "bare"}}, Ratios: []float64{0.4, 0.3, 0.3}}}}},
		},
		Panes: []model.Pane{
			{ID: "first", WorkspaceID: "wa", Provider: model.ProviderCodex, SessionID: "sid-1"},
			{ID: "parked", WorkspaceID: "wa", Provider: model.ProviderCodex, SessionID: "sid-2"},
			{ID: "bare", WorkspaceID: "wb", Cmd: []string{"codex"}},
			{ID: "gone", WorkspaceID: "wa", Provider: model.ProviderCodex, SessionID: "sid-2", Exited: true},
			{ID: "second", WorkspaceID: "wb", Provider: model.ProviderCodex, SessionID: "sid-2"},
			{ID: "split", WorkspaceID: "wb", Provider: model.ProviderCodex, SessionID: "sid-3"},
		},
		Activities: []model.Activity{{PaneID: "parked", State: model.StateParked}},
		Chats:      []model.Chat{{ID: "chat", Provider: model.ProviderCodex}},
	}
	started := make(chan proto.CouncilStart, 1)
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
					switch m := m.(type) {
					case proto.CouncilStart:
						started <- m
					case proto.Sync:
						c.Send(proto.StateMsg{State: st, Level: proto.Level})
					}
				}
			}()
		}
	}()
	t.Setenv("PITWALL_SOCKET", sock)
	return sock, started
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
		{"a chat, with a server of its own", "new", "chat", "sid-2", "sid-2", "chat"},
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
	sock, _ := codexTabs(t)
	for _, tc := range []struct {
		provider  model.Provider
		pane, sid string
		want      string
	}{
		{model.ProviderCodex, "first", "sid-2", `pane @second (tab #2 \"two\", session \"main\")`},
		{model.ProviderCodex, "first", "new", ""},
		{model.ProviderCodex, "chat", "new", "pane @chat."},
		{model.ProviderClaude, "first", "new", `pane @first (tab #1 \"one\", session \"main\")`},
	} {
		var out strings.Builder
		writeSessionStartContext(sock, tc.pane, tc.provider, []byte(`{"session_id":"`+tc.sid+`"}`), &out)
		if got := out.String(); !strings.Contains(got, tc.want) || tc.want == "" && got != "" {
			t.Errorf("%s %s: %q, want %q", tc.provider, tc.sid, got, tc.want)
		}
	}
}

// TestCouncilCaller: in a split tab the verdict goes to the agent that asked
// for the council, and to the tab's first agent for a named tab or a caller
// no hook has reported yet, which the daemon would refuse.
func TestCouncilCaller(t *testing.T) {
	_, started := codexTabs(t)
	for _, tc := range []struct {
		caller string
		args   []string
		want   string
	}{
		{"split", []string{"why?"}, "split"},
		{"bare", []string{"why?"}, "second"},
		{"split", []string{"@first", "why?"}, "first"},
	} {
		t.Setenv("PITWALL_PANE", tc.caller)
		councilCommand(tc.args, io.Discard) // fails after the start: this daemon convenes nothing
		select {
		case m := <-started:
			if m.Pane != tc.want {
				t.Errorf("%q: verdict goes to %q, want %q", tc.args, m.Pane, tc.want)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("%q started no council", tc.args)
		}
	}
}

// TestParliamentFlags: --parliament carries its flags to the daemon, and a
// flag of the other mode, or a role nobody has, starts nothing.
func TestParliamentFlags(t *testing.T) {
	_, started := codexTabs(t)
	t.Setenv("PITWALL_PANE", "split")
	councilCommand([]string{"--parliament", "--depth", "deep", "--pin", "speaker=Opus", "--role", "researcher", "--follow-up", "--diff", "why?"}, io.Discard)
	select {
	case m := <-started:
		if m.Mode != model.ModeParliament || m.Depth != "deep" || m.Pins["speaker"] != "Opus" || len(m.Roles) != 1 || m.Roles[0] != "researcher" || !m.FollowUp || !m.Context.Diff || m.Question != "why?" {
			t.Errorf("sent %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no parliament started")
	}
	for _, args := range [][]string{{"--depth", "deep", "why?"}, {"--parliament", "--rounds", "1", "why?"}, {"--parliament", "--stop"}, {"--parliament", "--pin", "king=Opus", "why?"}, {"--parliament", "--pin", "speaker", "why?"}} {
		if err := councilCommand(args, io.Discard); err == nil {
			t.Errorf("%q was taken", args)
		}
		select {
		case m := <-started:
			t.Errorf("%q started %+v", args, m)
		default:
		}
	}
}
