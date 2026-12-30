package main

import (
	"cmp"
	"encoding/json"
	"net"
	"os"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// claimPane points PITWALL_PANE at the pane whose Codex runs cmd. Codex
// TUIs share one app-server, and its tool shells carry the PITWALL_PANE of
// the TUI that started it, so a worker or a council would go to that tab.
// Codex names the thread, and the session its subagents share, in each
// shell's environment. A session no pane holds, as `codex exec`'s, keeps
// PITWALL_PANE.
func claimPane(cmd string) {
	switch cmd {
	case "hook", "guard", "statusline", "daemon", "remote-start":
		return // why: the daemon places hooks itself, by PITWALL_PANE as the agent got it
	}
	thread, session := os.Getenv("CODEX_THREAD_ID"), os.Getenv("CODEX_SESSION_ID")
	pane := os.Getenv("PITWALL_PANE")
	if pane == "" || thread == "" {
		return // why: a session without its thread was left over from whatever started the daemon
	}
	path, err := socketPath()
	if err != nil {
		return
	}
	st, ok := stateWithin(path, 5*time.Second)
	if !ok {
		return // the command reports the daemon it cannot reach
	}
	if p := cmp.Or(sessionPane(st, thread, pane), sessionPane(st, session, pane)); p != "" {
		os.Setenv("PITWALL_PANE", p)
	}
}

// sessionPane is the running pane that holds the agent session sid, pane
// itself when several do and it is one of them, "" when none does. A chat
// stays itself: it runs an app-server of its own.
func sessionPane(st model.State, sid, pane string) string {
	if slices.ContainsFunc(st.Chats, func(c model.Chat) bool { return c.ID == pane }) {
		return pane
	}
	found := ""
	for _, p := range st.Panes {
		if sid == "" || p.SessionID != sid || p.Exited || slices.ContainsFunc(st.Activities, func(a model.Activity) bool {
			return a.PaneID == p.ID && a.State == model.StateParked // why: another tab may have resumed a parked one's session
		}) {
			continue
		}
		if p.ID == pane {
			return pane
		}
		found = cmp.Or(found, p.ID)
	}
	return found
}

// hookSession is the session_id a hook's payload names.
func hookSession(payload []byte) string {
	var p struct {
		SessionID string `json:"session_id"`
	}
	json.Unmarshal(payload, &p)
	return p.SessionID
}

// stateWithin is the state of the daemon on path, asked for at most wait.
func stateWithin(path string, wait time.Duration) (model.State, bool) {
	nc, err := net.DialTimeout("unix", path, wait)
	if err != nil {
		return model.State{}, false
	}
	defer nc.Close()
	nc.SetDeadline(time.Now().Add(wait))
	conn := proto.NewConn(nc)
	if conn.Send(proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"}) != nil || conn.Send(proto.Sync{}) != nil {
		return model.State{}, false
	}
	for {
		msg, err := conn.Recv()
		if err != nil {
			return model.State{}, false
		}
		if m, ok := msg.(proto.StateMsg); ok {
			return m.State, true
		}
	}
}
