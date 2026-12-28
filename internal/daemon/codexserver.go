package daemon

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// codexRoute places a Codex hook that the hook process pid got from a
// Codex app-server. Codex 0.171 and later run every turn in one app-server
// per CODEX_HOME: the first Codex TUI starts it in a session of its own,
// later TUIs connect to it, and it outlives the TUI that started it. Its
// hooks, and those of any agent run from its tool shells, carry that first
// TUI's environment, so their PITWALL_PANE names the pane that started the
// server, not the pane whose turn it is. server reports the server's own
// hook; pane is the pane it belongs to, by its session_id and else its cwd
// (codexPane), or "" when no single pane can be told. nested reports a hook
// from an agent the server runs, such as `codex exec` from a tool shell.
func (d *Daemon) codexRoute(m proto.AgentEvent, pid int) (pane string, server, nested bool) {
	if pid <= 0 || m.Provider != model.ProviderCodex {
		return "", false, false
	}
	d.mu.Lock()
	if d.isChat(m.Pane) {
		d.mu.Unlock()
		return "", false, false // a chat runs an app-server of its own
	}
	live := make(map[string]Pane, len(d.panes))
	for id, p := range d.panes {
		live[id] = p
	}
	d.mu.Unlock()
	fgs := map[int]string{}
	for id, p := range live {
		if f, ok := p.(foregrounder); ok && f.Foreground() > 0 {
			fgs[f.Foreground()] = id
		}
	}
	switch codexServer(pid, fgs) {
	case serverHook:
		return d.codexPane(m.Payload, fgs, live), true, false
	case underServer:
		return "", false, true
	}
	return "", false, false
}

const (
	notServer   = iota
	serverHook  // the app-server ran the hook
	underServer // an agent the app-server runs ran it
)

// codexServer places the hook process pid against the Codex app-servers,
// given the panes' foreground groups: serverHook when only shells sit
// between the hook and an app-server, underServer when one is further up.
func codexServer(pid int, fgs map[int]string) int {
	c, _ := parentOf(pid)
	for range 64 { // a bound against a pid reused into a loop
		if c <= 1 || !isShell(commOf(c)) {
			break
		}
		c, _ = parentOf(c)
	}
	if isServer(c, fgs) {
		return serverHook
	}
	for range 64 {
		if c <= 1 {
			return notServer
		}
		if isServer(c, fgs) {
			return underServer
		}
		c, _ = parentOf(c)
	}
	return notServer
}

// isServer reports whether process c is a Codex app-server: a `codex` in no
// pane's foreground group (a pane's own Codex TUI is) that a Codex TUI
// leading a pane's foreground group started, or, once that TUI exited,
// that has no Codex and no pane's job above it. Codex 0.173 also starts a
// daemon-updater in a session of its own, and the updater restarts the
// app-server as its child, so a chain of such detached `codex` parents
// counts as the app-server's starter. A Codex its tool shell runs has a
// shell between, and stays under the server.
func isServer(c int, fgs map[int]string) bool {
	if c <= 1 || commOf(c) != "codex" {
		return false
	}
	up, pg := parentOf(c)
	if pg <= 0 || fgs[pg] != "" {
		return false
	}
	for range 64 {
		next, upg := parentOf(up)
		if up <= 1 || commOf(up) != "codex" || upg != up || fgs[upg] != "" {
			break
		}
		up = next
	}
	if _, upg := parentOf(up); up > 1 && fgs[upg] != "" {
		return commOf(up) == "codex"
	}
	for range 64 {
		if up <= 1 {
			return true
		}
		next, pg := parentOf(up)
		if pg <= 0 || fgs[pg] != "" || commOf(up) == "codex" {
			return false
		}
		up = next
	}
	return false
}

func isShell(c string) bool { return c != "" && (c == shellComm || slices.Contains(shells, c)) }

// codexPane is the pane an app-server's Codex hook belongs to: the pane
// whose session it continues, else, for a session no pane holds yet, the
// one pane whose foreground Codex TUI runs in the hook's cwd. A hook
// without a transcript, as a /side fork's or an app-server's own short
// thread, only ever continues a session. Of several Codex panes in one
// folder, it is the one that started the session (startedSession).
func (d *Daemon) codexPane(payload []byte, fgs map[int]string, live map[string]Pane) string {
	var p struct {
		SessionID string `json:"session_id"`
		Cwd       string `json:"cwd"`
		Event     string `json:"hook_event_name"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return ""
	}
	if p.SessionID != "" {
		d.mu.Lock()
		i := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.SessionID == p.SessionID })
		id := ""
		if i >= 0 {
			id = d.st.Panes[i].ID
		}
		d.mu.Unlock()
		if id != "" {
			return id
		}
	}
	if agent.Transcript(payload) == "" || !filepath.IsAbs(p.Cwd) {
		return ""
	}
	in := map[int]string{}
	for g, id := range fgs {
		if commOf(g) == "codex" && filepath.Clean(live[id].Cwd()) == filepath.Clean(p.Cwd) {
			in[g] = id
		}
	}
	if len(in) == 1 {
		for _, id := range in {
			return id
		}
	}
	return d.startedSession(p.SessionID, p.Event == "UserPromptSubmit", in)
}

const (
	// sessionStart bounds how long after its start a Codex TUI opens its
	// first session.
	sessionStart = 10 * time.Second
	// promptHook bounds how long after Enter a prompt's hook arrives.
	promptHook = 3 * time.Second
)

// startedSession is the one pane of in, Codex panes by foreground group,
// that a new session sid belongs to: its TUI started just before the
// session was made, or, for a prompt's hook, it just got an Enter, as after
// /new. "" when no pane fits, or more than one does.
func (d *Daemon) startedSession(sid string, prompt bool, in map[int]string) string {
	made, now := uuidTime(sid), time.Now()
	found := ""
	for g, id := range in {
		fits := false
		if at := startOf(g); !at.IsZero() && !made.IsZero() {
			// why: a second of slack, for the clocks' rounding
			fits = made.After(at.Add(-time.Second)) && made.Before(at.Add(sessionStart))
		}
		if prompt && !fits {
			d.mu.Lock()
			fits = now.Sub(d.live.enterAt[id]) < promptHook
			d.mu.Unlock()
		}
		if !fits {
			continue
		}
		if found != "" {
			return ""
		}
		found = id
	}
	return found
}

// uuidTime is when a version 7 UUID, as Codex's session ids are, was made;
// zero for any other id.
func uuidTime(id string) time.Time {
	if len(id) != 36 || id[8] != '-' || id[14] != '7' {
		return time.Time{}
	}
	ms, err := strconv.ParseInt(id[:8]+id[9:13], 16, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
