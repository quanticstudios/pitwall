//go:build !nogui

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/app"
)

// end is a fake daemon's end of a window's connection.
type end struct {
	nc net.Conn
	c  *proto.Conn
}

// fakeDaemon is a dial func whose daemon has st; each dial hands the
// daemon's end of the connection to conns.
func fakeDaemon(st model.State, conns chan<- end) func(string, bool) (*proto.Conn, proto.StateMsg, error) {
	return func(string, bool) (*proto.Conn, proto.StateMsg, error) {
		gui, daemon := net.Pipe()
		conns <- end{daemon, proto.NewConn(daemon)}
		return proto.NewConn(gui), proto.StateMsg{State: st, Level: proto.Level}, nil
	}
}

// localBackend is a connected backend for this machine's daemon, and
// that daemon's end.
func localBackend(t *testing.T, st model.State) (*backend, end) {
	gui, daemon := net.Pipe()
	t.Cleanup(func() { gui.Close(); daemon.Close() })
	b := newBackend(proto.NewConn(gui), st.Sessions[0].ID)
	b.state, b.link.Level = st, proto.Level
	go b.recvLoop()
	go b.sendLoop()
	return b, end{daemon, proto.NewConn(daemon)}
}

// recv is the next message the daemon end c reads, nil after a second. It
// skips the PageWindow every remote host gets first; see TestMultiPages.
func recv(e end) any {
	for {
		if m := recvAny(e); m != any(proto.PageWindow{}) {
			return m
		}
	}
}

func recvAny(e end) any {
	e.nc.SetReadDeadline(time.Now().Add(time.Second))
	m, err := e.c.Recv()
	if err != nil {
		return nil
	}
	return m
}

// TestMultiRoutes checks that a message goes to the daemon owning the id
// it names, never another, and one naming none to the host of the shown
// session.
func TestMultiRoutes(t *testing.T) {
	localState := hostState("ls", "lw", "lp")
	localState.DevProxyPort = 7778
	local, ld := localBackend(t, localState)
	conns := make(chan end, 1)
	box := hostState("rs", "rw", "rp")
	box.DevProxyPort = 8888
	box.Closed = []model.ClosedTab{{ID: "rc", Tab: model.Workspace{ID: "old", SessionID: "gone"}}}
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(box, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box's state", func() bool { st := m.State(); return st.Session("rs") != nil })
	if st := m.State(); len(st.Closed) != 1 || m.SessionHost("rc") != "box" {
		t.Fatalf("closed tabs %+v on %q", st.Closed, m.SessionHost("rc"))
	}
	if got := m.State().DevProxyPort; got != localState.DevProxyPort {
		t.Fatalf("local proxy port %d, want %d", got, localState.DevProxyPort)
	}
	if h := m.Hosts(); len(h) != 2 || !h[1].Up || h[1].Name != "box" || h[1].Sessions[0] != "rs" {
		t.Fatalf("hosts %+v", h)
	}
	if m.SessionHost("rs") != "box" || m.SessionHost("ls") != "" {
		t.Fatalf("session hosts %q %q", m.SessionHost("rs"), m.SessionHost("ls"))
	}

	m.Send(proto.Input{Pane: "rp", Data: []byte("x")})
	if in, ok := recv(rd).(proto.Input); !ok || in.Pane != "rp" {
		t.Fatalf("box got %#v", in)
	}
	m.Send(proto.OpenPopup{WorkspaceID: "rw", Cmd: []string{"less"}, Dir: "/remote/folder", Path: "lw"})
	if p, ok := recv(rd).(proto.OpenPopup); !ok || p.Dir != "/remote/folder" || p.Path != "lw" {
		t.Fatalf("host popup went to the wrong daemon: %#v", p)
	}
	// A fork names its source pane before user-chosen names from another host.
	m.Send(proto.ForkPane{Pane: "rp", Worktree: "lp", Name: "lw"})
	if f, ok := recv(rd).(proto.ForkPane); !ok || f.Pane != "rp" {
		t.Fatalf("box got %#v for fork", f)
	}
	m.Send(proto.CloseTab{WorkspaceID: "lw"})
	if c, ok := recv(ld).(proto.CloseTab); !ok || c.WorkspaceID != "lw" {
		t.Fatalf("local got %#v", c)
	}
	// Text that names another host's pane goes by the field before it.
	m.Send(proto.Send{Pane: "lp", Text: "rp"})
	if s, ok := recv(ld).(proto.Send); !ok || s.Pane != "lp" {
		t.Fatalf("local got %#v", s)
	}

	// A closed tab reopens on the host that recorded it.
	m.Send(proto.ReopenTab{ID: "rc"})
	if r, ok := recv(rd).(proto.ReopenTab); !ok || r.ID != "rc" {
		t.Fatalf("box got %#v", r)
	}

	m.Send(proto.SeePane{Pane: "lp"})
	recv(ld)
	m.Send(proto.SessionShow{SessionID: "rs"})
	recv(rd)
	// Repo command text must not route orphan removal to a different host.
	m.Send(proto.WorktreeQuery{Orphans: true})
	if _, ok := recv(rd).(proto.WorktreeQuery); !ok {
		t.Fatal("cleanup query did not reach the host")
	}
	m.Send(proto.DeleteWorkspace{WorkspaceID: "rw", Teardown: "lp"})
	if got, ok := recv(rd).(proto.DeleteWorkspace); !ok || got.Teardown != "lp" {
		t.Fatalf("remote teardown: %#v", got)
	}
	m.Send(proto.DeleteWorktree{Root: "/repo", Path: "/repo/.worktrees/feature", Teardown: "lp"})
	if got, ok := recv(rd).(proto.DeleteWorktree); !ok || got.Teardown != "lp" {
		t.Fatalf("remote orphan teardown: %#v", got)
	}
	m.Send(proto.SessionNew{Name: "new"}) // no id: the shown session's host
	if n, ok := recv(rd).(proto.SessionNew); !ok || n.Name != "new" {
		t.Fatalf("box got %#v for a new session", n)
	}
	m.Send(proto.SeePane{Pane: "rp"})
	if s, ok := recv(ld).(proto.SeePane); !ok || s.Pane != "" {
		t.Fatalf("local was not told its pane no longer shows: %#v", s)
	}
	if s, ok := recv(rd).(proto.SeePane); !ok || s.Pane != "rp" {
		t.Fatalf("box got %#v", s)
	}
	if got := first(drain(t, m.hosts[0].b, ld)); got != nil {
		t.Fatalf("local got %#v as well", got)
	}
}

// TestMultiHostDown checks that a host whose dial fails, and one whose dial
// never returns, leave this machine's daemon usable at once, show as down,
// and do not cover the window.
func TestMultiHostDown(t *testing.T) {
	local, ld := localBackend(t, hostState("ls", "lw", "lp"))
	stall := make(chan struct{})
	t.Cleanup(func() { close(stall) })
	tries := make(chan struct{}, 100)
	start := time.Now()
	m := newMulti(local, []hostDial{
		{name: "gone", dial: func(string, bool) (*proto.Conn, proto.StateMsg, error) {
			tries <- struct{}{}
			return nil, proto.StateMsg{}, errors.New("cannot reach gone over ssh: no route to host")
		}},
		{name: "stuck", dial: func(string, bool) (*proto.Conn, proto.StateMsg, error) {
			<-stall
			return nil, proto.StateMsg{}, errors.New("stopped")
		}},
	})
	m.Send(proto.Input{Pane: "lp", Data: []byte("x")})
	if in, ok := recv(ld).(proto.Input); !ok || in.Pane != "lp" {
		t.Fatalf("local got %#v", in)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("this machine waited %v for the other hosts", d)
	}
	<-tries
	<-tries // it tries again, with backoff
	waitFor(t, "gone's note", func() bool { return strings.Contains(m.Hosts()[1].Note, "no route to host") })
	h := m.Hosts()
	if h[1].Up || h[2].Up || h[2].Note != "Connecting…" || !h[0].Up {
		t.Fatalf("hosts %+v", h)
	}
	if l := m.Link(); l.State != app.LinkUp {
		t.Fatalf("link %+v covers the window", l)
	}
	if st := m.State(); len(st.Sessions) != 1 || st.Sessions[0].ID != "ls" {
		t.Fatalf("sessions %+v", st.Sessions)
	}
}

// pitwall attach run on a host focuses its tab in the window, but the
// host connecting does not pick the window's session.
func TestMultiForwardsHostFocus(t *testing.T) {
	local, _ := localBackend(t, hostState("ls", "lw", "lp"))
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(hostState("rs", "rw", "rp"), conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box's state", func() bool { st := m.State(); return st.Session("rs") != nil })
	select {
	case f := <-m.Focus():
		if f.SessionID == "rs" {
			t.Fatalf("connecting took the window over: %+v", f)
		}
	case <-time.After(100 * time.Millisecond):
	}
	want := proto.FocusSession{WorkspaceID: "rw", SessionID: "rs"}
	rd.c.Send(want)
	select {
	case f := <-m.Focus():
		if f != want {
			t.Fatalf("focus %+v, want %+v", f, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("box's pitwall attach never reached the window")
	}
}

// A host's clipboard write gives the window that host's text, even while
// another host's earlier write is still in its state.
func TestMultiClipboardFollowsWriter(t *testing.T) {
	lst := hostState("ls", "lw", "lp")
	lst.Clipboard = model.Clipboard{Seq: 5, Text: "local"}
	local, _ := localBackend(t, lst)
	rst := hostState("rs", "rw", "rp")
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(rst, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box's state", func() bool { st := m.State(); return st.Session("rs") != nil })
	before := m.State().Clipboard
	if h, ok := m.ClipboardHost(before.Seq); before.Text != "local" || h != "" || !ok {
		t.Fatalf("clipboard %+v before box writes", before)
	}
	rst.Version, rst.Clipboard = 2, model.Clipboard{Seq: 1, Text: "remote"}
	rd.c.Send(proto.StateMsg{State: rst, Level: proto.Level})
	waitFor(t, "box's write", func() bool { return m.State().Clipboard.Seq != before.Seq })
	c := m.State().Clipboard
	if h, ok := m.ClipboardHost(c.Seq); c.Text != "remote" || h != "box" || !ok {
		t.Fatalf("clipboard %+v from %q after box wrote", c, h)
	}
	if _, ok := m.ClipboardHost(before.Seq); ok {
		t.Fatal("the replaced write still has a host")
	}
}

// Multi-host state keeps every host's open forms and routes FormAnswer back to
// the daemon that owns the form, even when another host's session is shown.
func TestMultiForms(t *testing.T) {
	lst := hostState("ls", "lw", "lp")
	lst.Forms = []model.Form{{ID: "lf", WorkspaceID: "lw", PaneID: "lp", Title: "Local form", Waits: true}}
	local, ld := localBackend(t, lst)
	rst := hostState("rs", "rw", "rp")
	rst.Forms = []model.Form{{ID: "rf", WorkspaceID: "rw", PaneID: "rp", Title: "Remote form", Waits: true}}
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(rst, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "both forms merged", func() bool {
		st := m.State()
		return len(st.Forms) == 2
	})
	st := m.State()
	has := func(id string) bool {
		return slices.ContainsFunc(st.Forms, func(f model.Form) bool { return f.ID == id })
	}
	if !has("lf") || !has("rf") {
		t.Fatalf("merged forms %+v, want lf and rf", st.Forms)
	}

	// Local session is shown, yet answering box's form reaches box.
	m.Send(proto.FormAnswer{ID: "rf", Answers: `{"button":"ok"}`})
	if got, ok := recv(rd).(proto.FormAnswer); !ok || got.ID != "rf" {
		t.Fatalf("box got %#v, want FormAnswer for rf", got)
	}
	// Switching to box's session still routes local form's answer locally.
	m.Send(proto.SessionShow{SessionID: "rs"})
	recv(rd)
	m.Send(proto.FormAnswer{ID: "lf", Cancel: true})
	if got, ok := recv(ld).(proto.FormAnswer); !ok || got.ID != "lf" || !got.Cancel {
		t.Fatalf("local got %#v, want cancel FormAnswer for lf", got)
	}

	// foldIn drops forms belonging to a forgotten tab.
	folded := foldIn(rst, map[string]string{"rs": "ls"}, map[string]bool{"rw": true})
	if len(folded.Forms) != 0 {
		t.Fatalf("foldIn kept forgotten tab's form: %+v", folded.Forms)
	}
}

func TestWindowHosts(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	hosts, closeAll := windowHosts([]config.Host{{Name: "box", Window: true}, {Name: "gpu"}, {Name: "web", SSH: "me@web", Window: true}})
	defer closeAll()
	if len(hosts) != 2 || hosts[0].name != "box" || hosts[1].name != "web" {
		t.Fatalf("hosts %+v", hosts)
	}
}

// next is the next message e reads that is not a latency ping.
// drain returns what b's daemon end e reads, pings left out, before a mark
// b sends now. A send made before drain is queued ahead of the mark, so an
// empty result proves there was none, without waiting out recv's deadline.
func drain(t *testing.T, b *backend, e end) []any {
	t.Helper()
	mark := proto.Input{Pane: "drain-mark"}
	if err := b.Send(mark); err != nil {
		t.Fatal(err)
	}
	var got []any
	for {
		msg := next(e)
		if msg == nil {
			t.Fatal("the drain mark never arrived")
		}
		if in, ok := msg.(proto.Input); ok && in.Pane == mark.Pane {
			return got
		}
		got = append(got, msg)
	}
}

// first is msgs[0], or nil.
func first(msgs []any) any {
	if len(msgs) == 0 {
		return nil
	}
	return msgs[0]
}

func next(e end) any {
	for {
		m := recv(e)
		if _, ping := m.(proto.Sync); !ping {
			return m
		}
	}
}

// originWindow has real send queues but no background merges, so tests
// control exactly when the window learns whether its claim succeeded.
func originWindow(t *testing.T, ls, rs model.State) (*multi, end, end) {
	t.Helper()
	local, ld := localBackend(t, ls)
	remote, rd := localBackend(t, rs)
	m := &multi{hosts: []*hostLink{{b: local}, {name: "box", b: remote}},
		focus: make(chan proto.FocusSession, 1), clipSeq: map[*hostLink]uint64{},
		pending: map[[2]string]string{}, pendingHere: map[string][2]string{},
		asked: map[[2]string]asked{}, told: map[string]told{},
		devSync: map[string]proto.RemoteDevHost{}}
	m.cur = m.hosts[0]
	m.merge()
	return m, ld, rd
}

func TestMultiOriginOperations(t *testing.T) {
	for _, origin := range []model.Origin{{}, {Daemon: "other", Session: "os"}} {
		t.Run(fmt.Sprint(origin), func(t *testing.T) {
			ls, rs := hostState("ls", "lw", "lp"), hostState("rs", "rw", "rp")
			ls.Daemon = "here"
			ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
			ls.Sessions[0].Killing = true // a kill persisted across a lost connection
			rs.Sessions[0].Origin = origin
			m, _, rd := originWindow(t, ls, rs)
			if st := m.State(); st.Workspace("rw").SessionID != "rs" {
				t.Error("unconfirmed or foreign part folded into this session")
			}
			if err := m.Send(proto.SessionRename{SessionID: "ls", Name: "renamed"}); err != nil {
				t.Fatal(err)
			}
			if err := m.Send(proto.SessionKill{SessionID: "ls"}); err != nil {
				t.Fatal(err)
			}
			if err := m.Send(app.NewTaskOn{Host: "box", Task: proto.NewTask{Task: model.Task{SessionID: "ls"}}}); err == nil {
				t.Error("task accepted through an unconfirmed or foreign link")
			}
			for _, msg := range drain(t, m.hosts[1].b, rd) {
				if _, claim := msg.(proto.SetOrigin); !claim {
					t.Fatalf("operation reached an unconfirmed or foreign part: %#v", msg)
				}
			}
		})
	}
}

func TestMultiClaimBeforeTab(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		for _, accepted := range []bool{false, true} {
			t.Run(fmt.Sprintf("reverse=%v/accepted=%v", reverse, accepted), func(t *testing.T) {
				ls, rs := hostState("ls", "lw", "lp"), hostState("rs", "rw", "rp")
				ls.Daemon = "here"
				m, ld, rd := originWindow(t, ls, rs)
				request := app.NewTabOn{Host: "box", Tab: proto.NewSession{SessionID: "ls", Name: "worker"}}
				if reverse {
					request.Host, request.Tab.SessionID = "", "rs"
				}
				if err := m.Send(request); err != nil {
					t.Fatal(err)
				}
				claim, ok := next(rd).(proto.SetOrigin)
				if !ok || claim.SessionID != "rs" || claim.Origin != (model.Origin{Daemon: "here", Session: "ls"}) {
					t.Fatalf("claim %#v", claim)
				}
				if msg := first(drain(t, m.hosts[0].b, ld)); msg != nil {
					t.Fatalf("local operation before claim accepted: %#v", msg)
				}
				if msg := first(drain(t, m.hosts[1].b, rd)); msg != nil {
					t.Fatalf("remote operation before claim accepted: %#v", msg)
				}
				rs.Sessions = slices.Clone(rs.Sessions)
				rs.Sessions[0].Origin = claim.Origin
				if !accepted {
					rs.Sessions[0].Origin.Daemon = "other"
				}
				remote := m.hosts[1].b
				remote.mu.Lock()
				remote.state = rs
				remote.mu.Unlock()
				m.merge()
				if !accepted {
					if msg := first(drain(t, m.hosts[0].b, ld)); msg != nil {
						t.Fatalf("linked or started after losing the claim: %#v", msg)
					}
					if msg := first(drain(t, m.hosts[1].b, rd)); msg != nil {
						t.Fatalf("started after losing the claim: %#v", msg)
					}
					return
				}
				if link, ok := next(ld).(proto.SessionLink); !ok || link.Remote != "rs" || link.SessionID != "ls" {
					t.Fatalf("link after claim %#v", link)
				}
				dest, session := rd, "rs"
				if reverse {
					dest, session = ld, "ls"
				}
				if tab, ok := next(dest).(proto.NewSession); !ok || tab.Name != "worker" || tab.SessionID != session {
					t.Fatalf("tab after claim %#v", tab)
				}
			})
		}
	}
}

func TestMultiClaimReconnect(t *testing.T) {
	ls, rs := hostState("ls", "lw", "lp"), hostState("rs", "rw", "rp")
	ls.Daemon = "here"
	m, _, rd := originWindow(t, ls, rs)
	if err := m.Send(app.NewTabOn{Host: "box", Tab: proto.NewSession{SessionID: "ls"}}); err != nil {
		t.Fatal(err)
	}
	claim := next(rd)
	if _, ok := claim.(proto.SetOrigin); !ok {
		t.Fatalf("claim %#v", claim)
	}
	// The first connection lost its outgoing claim. The new connection
	// still sees an unstamped part and must retry without another click.
	remote := m.hosts[1].b
	remote.mu.Lock()
	remote.link.Epoch++
	remote.mu.Unlock()
	m.merge()
	if got := next(rd); got != claim {
		t.Fatalf("claim after reconnect %#v, want %#v", got, claim)
	}
	m.merge()
	if got := first(drain(t, m.hosts[1].b, rd)); got != nil {
		t.Fatalf("unthrottled retry %#v", got)
	}
}

// A claim the host confirms only after claimWait, here after a reconnect,
// must not start the tab the person asked for long ago.
func TestMultiClaimExpires(t *testing.T) {
	ls, rs := hostState("ls", "lw", "lp"), hostState("rs", "rw", "rp")
	ls.Daemon = "here"
	m, ld, rd := originWindow(t, ls, rs)
	if err := m.Send(app.NewTabOn{Host: "box", Tab: proto.NewSession{SessionID: "ls", Cmd: []string{"agent"}}}); err != nil {
		t.Fatal(err)
	}
	claim, ok := next(rd).(proto.SetOrigin)
	if !ok {
		t.Fatalf("claim %#v", claim)
	}
	m.claimTabs[0].made = time.Now().Add(-claimWait - time.Second)
	rs.Sessions = slices.Clone(rs.Sessions)
	rs.Sessions[0].Origin = claim.Origin
	remote := m.hosts[1].b
	remote.mu.Lock()
	remote.state = rs
	remote.link.Epoch++
	remote.mu.Unlock()
	m.merge()
	if msg := first(drain(t, m.hosts[1].b, rd)); msg != nil {
		t.Fatalf("expired claim started %#v", msg)
	}
	if msg := first(drain(t, m.hosts[0].b, ld)); msg != nil || len(m.claimTabs) != 0 {
		t.Fatalf("after expiry: local %#v, claims %d", msg, len(m.claimTabs))
	}
}

// A local session made for a remote session must claim the remote part
// before linking it, just like opening a tab in an existing local session.
func TestMultiPendingHereOrigin(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		t.Run(fmt.Sprint(accepted), func(t *testing.T) {
			ls, rs := hostState("ls", "lw", "lp"), hostState("rs", "rw", "rp")
			ls.Daemon = "here"
			m, ld, rd := originWindow(t, ls, rs)
			m.pendingHere["main"] = [2]string{"box", "rs"}
			m.merge()
			claim, ok := next(rd).(proto.SetOrigin)
			if !ok || claim.Origin != (model.Origin{Daemon: "here", Session: "ls"}) {
				t.Fatalf("claim %#v", claim)
			}
			if msg := first(drain(t, m.hosts[0].b, ld)); msg != nil {
				t.Fatalf("linked before claim accepted: %#v", msg)
			}
			rs.Sessions = slices.Clone(rs.Sessions)
			rs.Sessions[0].Origin = claim.Origin
			if !accepted {
				rs.Sessions[0].Origin.Daemon = "other"
			}
			remote := m.hosts[1].b
			remote.mu.Lock()
			remote.state = rs
			remote.mu.Unlock()
			m.merge()
			msg := first(drain(t, m.hosts[0].b, ld))
			if !accepted && msg != nil {
				t.Fatalf("linked after rejected claim: %#v", msg)
			}
			if accepted {
				if link, ok := msg.(proto.SessionLink); !ok || link.Remote != "rs" || link.SessionID != "ls" {
					t.Fatalf("link after accepted claim %#v", msg)
				}
			}
		})
	}
}

// TestMultiShared checks a shared session: box's part folds into the
// session here, in the order this machine keeps; new tabs open on the
// host asked for; renames and moves reach every part; a host with no part
// gets one, which joins once it shows up; and a tab closed while its host
// is down is forgotten here, not sent.
func TestMultiShared(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	ls.Sessions[0].Order = []string{"rw", "lw"}
	ls.Sessions = append(ls.Sessions, model.Session{ID: "ls2", Name: "solo"})
	ls.Workspaces = append(ls.Workspaces, model.Workspace{ID: "lw2", SessionID: "ls2"})
	local, ld := localBackend(t, ls)
	box := hostState("rs", "rw", "rp")
	box.Sessions = append(box.Sessions, model.Session{ID: "os", Name: "other"})
	box.Workspaces = append(box.Workspaces, model.Workspace{ID: "ow", SessionID: "os"})
	conns := make(chan end, 1)
	dial, dials := fakeDaemon(box, conns), 0
	m := newMulti(local, []hostDial{{name: "box", ssh: "me@box", dial: func(s string, r bool) (*proto.Conn, proto.StateMsg, error) {
		if dials++; dials > 1 {
			return nil, proto.StateMsg{}, errors.New("cannot reach box over ssh: connection timed out")
		}
		return dial(s, r)
	}}})
	rd := <-conns
	waitFor(t, "box's state", func() bool { return m.HostOf("rw") == "box" })

	st := m.State()
	if st.Session("rs") != nil || st.Session("os") == nil || st.Workspace("rw").SessionID != "ls" {
		t.Fatalf("not folded: sessions %+v", st.Sessions)
	}
	if got := st.TopOrder("ls"); !slices.Equal(got, []string{"rw", "lw"}) {
		t.Fatalf("order %v", got)
	}
	if h := m.Hosts(); !slices.Equal(h[1].Sessions, []string{"os"}) || h[1].SSH != "me@box" {
		t.Fatalf("hosts %+v", h)
	}
	if m.HostOf("rp") != "box" || m.HostOf("lw") != "" {
		t.Fatal("hosts of tabs and panes")
	}
	// Each host numbers its own tabs, as its pitwall ls does.
	if m.TabNumber("rw") != "box:1" || m.TabNumber("lw") != "1" || m.TabNumber("ow") != "box:1" {
		t.Fatalf("numbers %q %q %q", m.TabNumber("rw"), m.TabNumber("lw"), m.TabNumber("ow"))
	}

	m.Send(app.NewTabOn{Host: "box", Tab: proto.NewSession{SessionID: "ls", FromPane: "lp"}})
	if n, ok := next(rd).(proto.NewSession); !ok || n.SessionID != "rs" || n.FromPane != "" {
		t.Fatalf("box got %#v", n)
	}
	m.Send(app.NewTabOn{Tab: proto.NewSession{SessionID: "ls"}})
	if n, ok := next(ld).(proto.NewSession); !ok || n.SessionID != "ls" {
		t.Fatalf("local got %#v", n)
	}
	m.Send(proto.MoveSession{WorkspaceID: "lw", Before: "rw"})
	if o, ok := next(ld).(proto.SessionOrder); !ok || !slices.Equal(o.Order, []string{"lw", "rw"}) {
		t.Fatalf("local got %#v", o)
	}
	if err := m.Send(proto.NewGroup{WorkspaceIDs: []string{"lw", "rw"}}); err == nil {
		t.Fatal("grouped tabs of two machines")
	}
	m.Send(proto.SessionRename{SessionID: "ls", Name: "work"})
	if r, ok := next(rd).(proto.SessionRename); !ok || r.SessionID != "rs" || r.Name != "work" {
		t.Fatalf("box got %#v", r)
	}
	if r, ok := next(ld).(proto.SessionRename); !ok || r.SessionID != "ls" {
		t.Fatalf("local got %#v", r)
	}

	// solo has no part on box: box makes a session named solo, which
	// joins. That first shell cannot take an account profile, so a tab
	// that names one is refused.
	if err := m.Send(app.NewTabOn{Host: "box", Tab: proto.NewSession{SessionID: "ls2", Profile: "work"}}); err == nil {
		t.Fatal("a new part's first tab took a profile it would drop")
	}
	m.Send(app.NewTabOn{Host: "box", Tab: proto.NewSession{SessionID: "ls2"}})
	if n, ok := next(rd).(proto.SessionNew); !ok || n.Name != "solo" {
		t.Fatalf("box got %#v", n)
	}
	box.Sessions = append(box.Sessions, model.Session{ID: "ss", Name: "solo"})
	box.Workspaces = append(box.Workspaces, model.Workspace{ID: "sw", SessionID: "ss"})
	rd.c.Send(proto.StateMsg{State: box, Level: proto.Level})
	if l, ok := next(ld).(proto.SessionLink); !ok || l.SessionID != "ls2" || l.Host != "box" || l.Remote != "ss" {
		t.Fatalf("local got %#v", l)
	}

	// box goes down: its tab stays, and closing it is kept here.
	rd.nc.Close()
	waitFor(t, "box down", func() bool { return !m.Hosts()[1].Up })
	if st := m.State(); st.Workspace("rw") == nil {
		t.Fatal("box's tab left with box")
	}
	m.Send(proto.CloseTab{WorkspaceID: "rw"})
	if l, ok := next(ld).(proto.SessionLink); !ok || l.Remote != "rs" || !slices.Equal(l.Forget, []string{"rw"}) {
		t.Fatalf("local got %#v", l)
	}
}

// A shared session's order gains another host's tabs as they show up, so
// they keep their places whatever order that host lists them in.
func TestMultiSharedOrderSticks(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	ls.Sessions[0].Order = []string{"lw"}
	local, ld := localBackend(t, ls)
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(hostState("rs", "rw", "rp"), conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box's tab", func() bool { return m.HostOf("rw") == "box" })
	if o, ok := next(ld).(proto.SessionOrder); !ok || o.SessionID != "ls" || !slices.Equal(o.Order, []string{"lw", "rw"}) {
		t.Fatalf("local got %#v", o)
	}
}

// A tab closed while its host was down stays forgotten here until the
// host's state shows it gone: the close, after an unpin for a pinned tab,
// goes to the host on reconnect, and Forget drops it only then.
func TestMultiForgetKeptUntilGone(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs", Forget: []string{"rw"}}}
	ls.Sessions[0].Order = []string{"lw"}
	local, ld := localBackend(t, ls)
	box := hostState("rs", "rw", "rp")
	box.Workspaces[0].Pinned, box.Workspaces[0].Color = true, "teal"
	box.Workspaces = append(box.Workspaces, model.Workspace{ID: "rw2", SessionID: "rs"})
	conns := make(chan end, 1)
	newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(box, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	if o, ok := next(rd).(proto.SetTabOptions); !ok || o.WorkspaceID != "rw" || o.Pinned || o.Color != "teal" {
		t.Fatalf("box got %#v, want the unpin", o)
	}
	if c, ok := next(rd).(proto.CloseTab); !ok || c.WorkspaceID != "rw" {
		t.Fatalf("box got %#v, want the close", c)
	}
	// why: a background merge sent box's close, so its link here may still
	// be on the way; a drain mark could pass it.
	for m := recv(ld); m != nil; m = recv(ld) {
		if l, ok := m.(proto.SessionLink); ok {
			t.Fatalf("Forget changed before box closed the tab: %#v", l)
		}
	}
	box.Workspaces = box.Workspaces[1:]
	box.Panes = nil
	rd.c.Send(proto.StateMsg{State: box, Level: proto.Level})
	for {
		m := recv(ld)
		if m == nil {
			t.Fatal("Forget never dropped the closed tab")
		}
		if l, ok := m.(proto.SessionLink); ok {
			if l.Remote != "rs" || len(l.Forget) != 0 || !slices.Equal(l.Unforget, []string{"rw"}) {
				t.Fatalf("local got %#v", l)
			}
			break
		}
	}
}

// sharedDown is a window whose session ls is shared with box, which it
// never reaches, and this machine's daemon end.
func sharedDown(t *testing.T) (*multi, end) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	ls.Sessions[0].Order = []string{"rw", "lw", "lw2"}
	ls.Workspaces = append(ls.Workspaces, model.Workspace{ID: "lw2", SessionID: "ls"})
	local, ld := localBackend(t, ls)
	m := newMulti(local, []hostDial{{name: "box", dial: func(string, bool) (*proto.Conn, proto.StateMsg, error) {
		return nil, proto.StateMsg{}, errors.New("cannot reach box over ssh: connection timed out")
	}}})
	return m, ld
}

// A shared session is not killed while a part's host is down: its tabs
// there would keep running with nothing left to stop them.
func TestMultiKillWaitsForHosts(t *testing.T) {
	m, ld := sharedDown(t)
	err := m.Send(proto.SessionKill{SessionID: "ls"})
	if err == nil || !strings.Contains(err.Error(), "box is offline") {
		t.Fatalf("kill with box down: %v", err)
	}
	if !errors.As(err, new(app.Refusal)) {
		t.Fatalf("kill with box down is no refusal the window shows: %#v", err)
	}
	if got := first(drain(t, m.hosts[0].b, ld)); got != nil {
		t.Fatalf("local got %#v", got)
	}
}

// Reordering while a host has sent no state yet, as after the window
// restarted with box down, keeps box's tabs' saved places.
func TestMultiOrderKeepsUnseenHost(t *testing.T) {
	m, ld := sharedDown(t)
	if err := m.Send(proto.MoveSession{WorkspaceID: "lw2", Before: "lw"}); err != nil {
		t.Fatal(err)
	}
	if o, ok := recv(ld).(proto.SessionOrder); !ok || !slices.Equal(o.Order, []string{"rw", "lw2", "lw"}) {
		t.Fatalf("local got %#v", o)
	}
}

// Showing a shared session tells each part's host the window shows its
// part, so pitwall attach there focuses this window.
func TestMultiShowTellsParts(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	local, ld := localBackend(t, ls)
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(hostState("rs", "rw", "rp"), conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box up", func() bool { return m.Hosts()[1].Up })
	m.Send(proto.SessionShow{SessionID: "ls"})
	if s, ok := next(rd).(proto.SessionShow); !ok || s.SessionID != "rs" {
		t.Fatalf("box got %#v", s)
	}
	for {
		m := next(ld)
		if m == nil {
			t.Fatal("local never heard of the shown session")
		}
		if s, ok := m.(proto.SessionShow); ok {
			if s.SessionID != "ls" {
				t.Fatalf("local got %#v", s)
			}
			break
		}
	}
}

// A daemon here too old to keep a shared session gets no part made on a
// host, which it could not link.
func TestMultiShareNeedsLevel(t *testing.T) {
	local, _ := localBackend(t, hostState("ls", "lw", "lp"))
	local.link.Level = proto.SharedLevel - 1
	box := hostState("rs", "rw", "rp")
	box.Sessions[0].Name = "other" // so box would make a part
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(box, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box up", func() bool { return m.Hosts()[1].Up })
	if err := m.Send(app.NewTabOn{Host: "box", Tab: proto.NewSession{SessionID: "ls"}}); err == nil {
		t.Fatal("a part made for an old daemon here")
	}
	if got := first(drain(t, m.hosts[1].b, rd)); got != nil {
		t.Fatalf("box got %#v", got)
	}
}

// A tab here while the window shows a session of box's, with no session
// here of its name, would make one here whose first shell cannot take an
// account profile, so a tab that names one is refused and nothing is sent.
func TestMultiShareHereProfile(t *testing.T) {
	local, ld := localBackend(t, hostState("ls", "lw", "lp"))
	box := hostState("rs", "rw", "rp")
	box.Sessions[0].Name = "other"
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(box, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box's tab", func() bool { return m.HostOf("rw") == "box" })
	err := m.Send(app.NewTabOn{Host: "", Tab: proto.NewSession{SessionID: "rs", Profile: "work"}})
	if r := (app.Refusal{}); !errors.As(err, &r) {
		t.Fatalf("a new session here took a profile it would drop: %v", err)
	}
	if got := first(drain(t, m.hosts[0].b, ld)); got != nil {
		t.Fatalf("local got %#v", got)
	}
}

// Killing a shared session ends its tabs here only once each part's
// host shows its part gone: a kill lost on a dropping link is sent again,
// and the tabs here stay until then.
func TestMultiKillWaitsForParts(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	local, ld := localBackend(t, ls)
	box := hostState("rs", "rw", "rp")
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(box, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box up", func() bool { return m.Hosts()[1].Up })
	if err := m.Send(proto.SessionKill{SessionID: "ls"}); err != nil {
		t.Fatal(err)
	}
	for got := next(rd); ; got = next(rd) {
		if k, ok := got.(proto.SessionKill); ok && k.SessionID == "rs" {
			break
		} else if got == nil {
			t.Fatal("box never got the kill")
		}
	}
	kept := false
	for _, got := range drain(t, m.hosts[0].b, ld) {
		if _, ok := got.(proto.SessionKill); ok {
			t.Fatal("killed here before box ended its part")
		}
		if l, ok := got.(proto.SessionLink); ok && l.SessionID == "ls" && l.Kill {
			kept = true
		}
	}
	if !kept {
		t.Fatal("the kill was not kept here")
	}
	// box's state shows the part gone: the part leaves, then the session
	// ends here.
	rd.c.Send(proto.StateMsg{State: model.State{Version: 2}, Level: proto.Level})
	for got := next(ld); ; got = next(ld) {
		if l, ok := got.(proto.SessionLink); ok && l.Remote == "" {
			break
		} else if got == nil {
			t.Fatal("the gone part never left")
		}
	}
	ls.Sessions = slices.Clone(ls.Sessions) // the backend holds the old one
	ls.Sessions[0].Remotes, ls.Sessions[0].Killing, ls.Version = nil, true, 2
	ld.c.Send(proto.StateMsg{State: ls, Level: proto.Level})
	for got := next(ld); ; got = next(ld) {
		if k, ok := got.(proto.SessionKill); ok && k.SessionID == "ls" {
			break
		} else if got == nil {
			t.Fatal("never killed here")
		}
	}
}

// A kill a closed window left pending, kept by this machine's daemon, is
// what the next window sends to a part still running.
func TestMultiKillOutlivesWindow(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	ls.Sessions[0].Killing = true
	local, _ := localBackend(t, ls)
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(hostState("rs", "rw", "rp"), conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box up", func() bool { return m.Hosts()[1].Up })
	for got := next(rd); ; got = next(rd) {
		if k, ok := got.(proto.SessionKill); ok && k.SessionID == "rs" {
			break
		} else if got == nil {
			t.Fatal("box never got the kill")
		}
	}
}

// A part that joins the session the window shows, as pitwall new --host
// makes one, hears that the window shows it.
func TestMultiShowTellsNewPart(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	local, ld := localBackend(t, ls)
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(hostState("rs", "rw", "rp"), conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box up", func() bool { return m.Hosts()[1].Up })
	m.Send(proto.SessionShow{SessionID: "ls"})
	ls.Sessions = slices.Clone(ls.Sessions) // the backend holds the old one
	ls.Sessions[0].Remotes, ls.Version = []model.RemoteSession{{Host: "box", Session: "rs"}}, 2
	ld.c.Send(proto.StateMsg{State: ls, Level: proto.Level})
	for got := next(rd); ; got = next(rd) {
		if s, ok := got.(proto.SessionShow); ok && s.SessionID == "rs" {
			break
		} else if got == nil {
			t.Fatal("box never heard the window shows its new part")
		}
	}
}

// A task in a box folder of a shared session starts in box's part, not
// in the session here, even from a tab here.
func TestMultiTaskOnHost(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	local, ld := localBackend(t, ls)
	conns := make(chan end, 1)
	box := hostState("rs", "rw", "rp")
	box.Projects = []model.Project{{ID: "rg", SessionID: "rs"}}
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(box, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box's group", func() bool { return m.HostOf("rg") == "box" })
	task := proto.NewTask{FromPane: "lp", Task: model.Task{SessionID: "ls", GroupID: "rg", Dir: "/src/app", Cmd: []string{"codex", "go"}}}
	if err := m.Send(app.NewTaskOn{Host: "box", Task: task}); err != nil {
		t.Fatal(err)
	}
	if n, ok := next(rd).(proto.NewTask); !ok || n.Task.SessionID != "rs" || n.Task.GroupID != "rg" || n.FromPane != "" {
		t.Fatalf("box got %#v", n)
	}
	if err := m.Send(app.NewTaskOn{Task: task}); err != nil {
		t.Fatal(err)
	}
	for got := next(ld); ; got = next(ld) {
		if n, ok := got.(proto.NewTask); ok {
			if n.Task.SessionID != "ls" || n.Task.GroupID != "" || n.FromPane != "lp" {
				t.Fatalf("local got %#v", n)
			}
			break
		} else if got == nil {
			t.Fatal("local never got the task")
		}
	}
}

// A task with a schedule or an account profile is refused for a box
// whose daemon is too old to keep them, instead of starting without.
func TestMultiTaskOnOldHost(t *testing.T) {
	ls := hostState("ls", "lw", "lp")
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	local, _ := localBackend(t, ls)
	for _, tc := range []struct {
		level int
		task  model.Task
		want  string
	}{
		{proto.ScheduleLevel - 1, model.Task{NextStart: time.Now().Add(time.Hour)}, "task schedules"},
		{proto.ScheduleLevel - 1, model.Task{Repeat: time.Hour}, "task schedules"},
		{proto.ProfileLevel - 1, model.Task{Profile: "work"}, "account profiles"},
		{proto.TaskWorktreeLevel - 1, model.Task{FreshWorktree: true, Worktree: "triage"}, "fresh task worktrees"},
	} {
		conns := make(chan end, 1)
		dial := func(string, bool) (*proto.Conn, proto.StateMsg, error) {
			gui, daemon := net.Pipe()
			conns <- end{daemon, proto.NewConn(daemon)}
			return proto.NewConn(gui), proto.StateMsg{State: hostState("rs", "rw", "rp"), Level: tc.level}, nil
		}
		m := newMulti(local, []hostDial{{name: "box", dial: dial}})
		rd := <-conns
		waitFor(t, "box up", func() bool { return m.Hosts()[1].Up })
		tc.task.SessionID, tc.task.Dir, tc.task.Cmd = "ls", "/src/app", []string{"codex"}
		err := m.Send(app.NewTaskOn{Host: "box", Task: proto.NewTask{Task: tc.task}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("level %d, %+v: %v", tc.level, tc.task, err)
		}
		rd.nc.Close()
	}
}

// A host's MonitorSample answers for that host's tabs alone, and a
// MonitorWatch goes to the daemon of the tab it names.
func TestMultiMonitor(t *testing.T) {
	local, ld := localBackend(t, hostState("ls", "lw", "lp"))
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(hostState("rs", "rw", "rp"), conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box's state", func() bool { st := m.State(); return st.Session("rs") != nil })

	m.Send(proto.MonitorWatch{WorkspaceID: "rw", Interval: time.Second})
	if w, ok := recv(rd).(proto.MonitorWatch); !ok || w.WorkspaceID != "rw" {
		t.Fatalf("box got %#v", w)
	}
	if got := first(drain(t, m.hosts[0].b, ld)); got != nil {
		t.Fatalf("local got %#v", got)
	}
	if err := rd.c.Send(proto.MonitorSample{Tabs: map[string]string{"claude 7": "rp"}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "box's sample", func() bool { _, _, ok := m.Monitor("rw"); return ok })
	if s, _, _ := m.Monitor("rw"); s.Tabs["claude 7"] != "rp" {
		t.Fatalf("box's sample %+v", s)
	}
	if _, _, ok := m.Monitor("lw"); ok {
		t.Fatal("this machine's tab shows box's sample")
	}

	// box closes the watched tab; its stop still goes to box, which may be
	// v0.2.4 and keep a plain tab's watch otherwise.
	gone := hostState("rs", "rw2", "rp2")
	rd.c.Send(proto.StateMsg{State: gone, Level: proto.Level})
	waitFor(t, "rw gone", func() bool { st := m.State(); return st.Workspace("rw") == nil && st.Workspace("rw2") != nil })
	m.Send(proto.MonitorWatch{WorkspaceID: "rw"})
	for {
		got := recv(rd)
		if got == nil {
			t.Fatal("box never got the stop")
		}
		if w, ok := got.(proto.MonitorWatch); ok {
			if w != (proto.MonitorWatch{WorkspaceID: "rw"}) {
				t.Fatalf("box got %#v", w)
			}
			break
		}
	}
	if got := first(drain(t, m.hosts[0].b, ld)); got != nil {
		t.Fatalf("local got %#v", got)
	}
}

// A window that shows both machines points box's worker at its parent's
// new id, marks a recorded worker box never showed lost, folds box's
// closed tabs into the shared session, and sends "close finished workers"
// to each host with a worker of that tab.
func TestMultiRemoteWorkers(t *testing.T) {
	now := time.Now()
	ls, rs := hostState("ls", "lw", "lp"), hostState("rs", "rw", "rp")
	ls.Daemon = "here"
	origin := model.Origin{Daemon: "here", Session: "ls"}
	ls.Sessions[0].Remotes = []model.RemoteSession{{Host: "box", Session: "rs"}}
	ls.Sessions[0].Workers = []model.RemoteWorker{
		{ID: "rw", Host: "box", Parent: "lw", Since: now},
		{ID: "missing", Host: "box", Parent: "lw", Since: now.Add(-3 * time.Minute)},
		{ID: "slow", Host: "box", Parent: "lw", Since: now},
		{ID: "done", Host: "box", Parent: "lw", Since: now.Add(-3 * time.Minute)},
	}
	rs.Sessions[0].Origin = origin
	rs.Workspaces[0].Parent, rs.Workspaces[0].RemoteParent = "old", true
	rs.Closed = []model.ClosedTab{{ID: "c", Origin: origin, Tab: model.Workspace{ID: "done", SessionID: "rs", Parent: "old", RemoteParent: true}}}
	m, ld, rd := originWindow(t, ls, rs)
	want := proto.Reparent{WorkspaceID: "rw", ParentTab: "lw", Origin: origin}
	if got := next(rd); got != any(want) {
		t.Fatalf("box got %#v, want %#v", got, want)
	}
	want.WorkspaceID = "done"
	if got := next(rd); got != any(want) {
		t.Fatalf("box's closed worker got %#v, want %#v", got, want)
	}
	var lost []model.RemoteWorker
	for _, msg := range drain(t, m.hosts[0].b, ld) {
		if r, ok := msg.(proto.RemoteWorkers); ok {
			lost = append(lost, r.Set...)
		}
	}
	if len(lost) != 1 || lost[0].ID != "missing" || lost[0].Lost == "" {
		t.Fatalf("lost records %+v", lost)
	}
	if st := m.State(); len(st.Closed) != 1 || st.Closed[0].Tab.SessionID != "ls" {
		t.Fatalf("closed %+v", st.Closed)
	}

	// box's state now shows the worker under its parent here.
	rs.Workspaces[0].Parent = "lw"
	m.hosts[1].b.mu.Lock()
	m.hosts[1].b.state = rs
	m.hosts[1].b.mu.Unlock()
	m.merge()
	if st := m.State(); st.Root(*st.Workspace("rw")) != "lw" {
		t.Fatal("box's worker does not hang under its parent here")
	}
	if err := m.Send(proto.CloseDoneWorkers{WorkspaceID: "lw"}); err != nil {
		t.Fatal(err)
	}
	for i, e := range []end{ld, rd} {
		got := false
		for _, msg := range drain(t, m.hosts[i].b, e) {
			got = got || msg == any(proto.CloseDoneWorkers{WorkspaceID: "lw"})
		}
		if !got {
			t.Fatal("a host with a worker of the tab did not get CloseDoneWorkers")
		}
	}
}

// TestMultiJoinsInboxes checks that the window's inbox dock gets every
// host's inbox: this machine's items, then the other host's.
func TestMultiJoinsInboxes(t *testing.T) {
	lst := hostState("ls", "lw", "lp")
	lst.Inbox = model.Inbox{Items: []model.InboxItem{{Kind: model.InboxApproval, WorkspaceID: "lw", PaneID: "lp"}}}
	local, _ := localBackend(t, lst)
	rst := hostState("rs", "rw", "rp")
	rst.Inbox = model.Inbox{Items: []model.InboxItem{{Kind: model.InboxQuestion, WorkspaceID: "rw", PaneID: "rp"}}}
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(rst, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box's state", func() bool { st := m.State(); return st.Session("rs") != nil })
	in := m.State().Inbox
	if len(in.Items) != 2 || in.Items[0].WorkspaceID != "lw" || in.Items[1].WorkspaceID != "rw" {
		t.Fatalf("joined inbox %+v", in)
	}
}

// TestMultiMachineLoad checks that each connected host exposes its own load
// (including hover card Detail), an older host that sends none leaves Load or
// Detail nil, and a host that goes down stops exposing stale load.
func TestMultiMachineLoad(t *testing.T) {
	lst := hostState("ls", "lw", "lp")
	lst.Load = &model.MachineLoad{
		CPU: 22, Mem: 45, DiskFree: 60, Seq: 3,
		Detail: &model.MachineLoadDetail{
			PerCore:       []int{20, 24},
			MemUsedBytes:  14 << 30,
			MemTotalBytes: 32 << 30,
		},
	}
	local, _ := localBackend(t, lst)

	boxSt := hostState("rs", "rw", "rp")
	boxSt.Load = &model.MachineLoad{
		CPU: 96, Mem: 93, DiskFree: 4, CPUPegged: true, Seq: 9,
		Detail: &model.MachineLoadDetail{
			PerCore:        []int{98, 94},
			MemUsedBytes:   60 << 30,
			MemTotalBytes:  64 << 30,
			DiskUsedBytes:  960 << 30,
			DiskTotalBytes: 1000 << 30,
			TopUsers:       []model.LoadUser{{Kind: model.LoadUserTab, WorkspaceID: "rw", Name: "train", Agent: "claude", CPUPct: 82}},
		},
	}
	boxConns := make(chan end, 1)
	boxDial, boxDials := fakeDaemon(boxSt, boxConns), 0

	// Level 107 peer: sends Load without Detail.
	oldSt := hostState("os", "ow", "op")
	oldSt.Load = &model.MachineLoad{CPU: 31, Mem: 48, DiskFree: 55}
	oldConns := make(chan end, 1)

	// Pre-107 peer: sends nil Load.
	ancientSt := hostState("as", "aw", "ap")
	ancientConns := make(chan end, 1)

	m := newMulti(local, []hostDial{
		{name: "box", dial: func(s string, r bool) (*proto.Conn, proto.StateMsg, error) {
			if boxDials++; boxDials > 1 {
				return nil, proto.StateMsg{}, errors.New("offline")
			}
			return boxDial(s, r)
		}},
		{name: "old", dial: fakeDaemon(oldSt, oldConns)},
		{name: "ancient", dial: fakeDaemon(ancientSt, ancientConns)},
	})
	bd := <-boxConns
	od := <-oldConns
	ad := <-ancientConns
	t.Cleanup(func() { bd.nc.Close(); od.nc.Close(); ad.nc.Close() })

	waitFor(t, "all hosts up", func() bool {
		hs := m.Hosts()
		return len(hs) == 4 && hs[1].Up && hs[2].Up && hs[3].Up
	})
	hs := m.Hosts()
	if !reflect.DeepEqual(hs[0].Load, lst.Load) {
		t.Fatalf("local load = %+v, want %+v", hs[0].Load, lst.Load)
	}
	if !reflect.DeepEqual(hs[1].Load, boxSt.Load) || !hs[1].Load.HasDetail() {
		t.Fatalf("box load = %+v, want %+v", hs[1].Load, boxSt.Load)
	}
	if !reflect.DeepEqual(hs[2].Load, oldSt.Load) || hs[2].Load.HasDetail() {
		t.Fatalf("old host load = %+v, want Detail == nil", hs[2].Load)
	}
	if hs[3].Load != nil {
		t.Fatalf("ancient host load = %+v, want nil", hs[3].Load)
	}
	if got := m.State().Load; !reflect.DeepEqual(got, lst.Load) {
		t.Fatalf("merged State.Load = %+v, want local %+v", got, lst.Load)
	}

	// Dropping box clears its Load from Hosts so stale readings do not warn.
	bd.nc.Close()
	waitFor(t, "box down", func() bool { return !m.Hosts()[1].Up })
	if got := m.Hosts()[1].Load; got != nil {
		t.Fatalf("down host load = %+v, want nil", got)
	}
}

// Multi-host state keeps Fleet, Headlines and ChatQueues from every host and
// routes messages naming their IDs back to the owning daemon.
func TestMultiFleetHeadlinesChatQueues(t *testing.T) {
	lst := hostState("ls", "lw", "lp")
	lst.Fleet = map[string]model.FleetPlan{
		"lo": {Tasks: []model.FleetTask{{ID: "L-1", Workspace: "lw-old"}}},
	}
	lst.Headlines = map[string][]model.Headline{
		"lc": {{Turn: "t1", Text: "local turn"}},
	}
	lst.ChatQueues = map[string]model.ChatQueue{
		"lq": {N: 1},
	}
	local, ld := localBackend(t, lst)

	rst := hostState("rs", "rw", "rp")
	rst.Fleet = map[string]model.FleetPlan{
		"ro": {Tasks: []model.FleetTask{{ID: "R-1", Workspace: "rw-old"}}},
	}
	rst.Headlines = map[string][]model.Headline{
		"rc": {{Turn: "t2", Text: "remote turn"}},
	}
	rst.ChatQueues = map[string]model.ChatQueue{
		"rq": {N: 2, Held: "paused"},
	}
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(rst, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })

	waitFor(t, "box's state merged", func() bool {
		st := m.State()
		return st.Session("rs") != nil
	})
	st := m.State()
	if _, ok := st.Fleet["lo"]; !ok {
		t.Fatalf("merged Fleet missing local plan: %+v", st.Fleet)
	}
	if _, ok := st.Fleet["ro"]; !ok {
		t.Fatalf("merged Fleet missing remote plan: %+v", st.Fleet)
	}
	if len(st.Headlines["lc"]) != 1 || len(st.Headlines["rc"]) != 1 {
		t.Fatalf("merged Headlines = %+v, want lc and rc", st.Headlines)
	}
	if st.ChatQueues["lq"].N != 1 || st.ChatQueues["rq"].N != 2 || st.ChatQueues["rq"].Held != "paused" {
		t.Fatalf("merged ChatQueues = %+v, want lq and rq", st.ChatQueues)
	}

	// Local session is shown, yet IDs owned only by box's Fleet, Headlines and
	// ChatQueues route to box.
	m.Send(proto.RespawnAs{Workspace: "ro", Preset: "Quick"})
	if got, ok := next(rd).(proto.RespawnAs); !ok || got.Workspace != "ro" {
		t.Fatalf("box got %#v, want RespawnAs for ro", got)
	}
	m.Send(proto.RespawnAs{Workspace: "rw-old", Preset: "Quick"})
	if got, ok := next(rd).(proto.RespawnAs); !ok || got.Workspace != "rw-old" {
		t.Fatalf("box got %#v, want RespawnAs for rw-old", got)
	}
	m.Send(proto.ChatQueue{Chat: "rq", Action: "resume"})
	if got, ok := next(rd).(proto.ChatQueue); !ok || got.Chat != "rq" {
		t.Fatalf("box got %#v, want ChatQueue for rq", got)
	}
	m.Send(proto.ChatSend{Chat: "rc", Text: "hi"})
	if got, ok := next(rd).(proto.ChatSend); !ok || got.Chat != "rc" {
		t.Fatalf("box got %#v, want ChatSend for rc", got)
	}

	// Switching to box's session still routes local Fleet, Headlines and
	// ChatQueues IDs locally.
	m.Send(proto.SessionShow{SessionID: "rs"})
	next(rd)
	m.Send(proto.RespawnAs{Workspace: "lo", Preset: "Quick"})
	if got, ok := next(ld).(proto.RespawnAs); !ok || got.Workspace != "lo" {
		t.Fatalf("local got %#v, want RespawnAs for lo", got)
	}
	m.Send(proto.RespawnAs{Workspace: "lw-old", Preset: "Quick"})
	if got, ok := next(ld).(proto.RespawnAs); !ok || got.Workspace != "lw-old" {
		t.Fatalf("local got %#v, want RespawnAs for lw-old", got)
	}
	m.Send(proto.ChatQueue{Chat: "lq", Action: "resume"})
	if got, ok := next(ld).(proto.ChatQueue); !ok || got.Chat != "lq" {
		t.Fatalf("local got %#v, want ChatQueue for lq", got)
	}
	m.Send(proto.ChatSend{Chat: "lc", Text: "hi"})
	if got, ok := next(ld).(proto.ChatSend); !ok || got.Chat != "lc" {
		t.Fatalf("local got %#v, want ChatSend for lc", got)
	}
}

// TestMultiMergeCoversAllStateFields fails when a new model.State field is
// dropped by multi.merge instead of being merged from every host or explicitly
// listed as local-only.
func TestMultiMergeCoversAllStateFields(t *testing.T) {
	// Fields deliberately not merged from remote hosts, with the reason each
	// stays local or per-host. Clipboard is not listed here because remote
	// writes do merge through clipSeq/clipFrom.
	localOnly := map[string]string{
		"Daemon":       "identifies one daemon for Origin claims; multi reads each host's Daemon directly",
		"DevProxyPort": "local machine's dev proxy port; remote hosts sync ports through syncRemoteDev",
		"Skillshare":   "per-host capability read directly through multi.SkillshareOn",
		"Starts":       "daemon-internal client start history, never sent to GUI clients",
		"Load":         "local machine's CPU, memory and disk reading; per-host load is read via multi.Hosts",
	}

	stType := reflect.TypeFor[model.State]()
	for name := range localOnly {
		if _, ok := stType.FieldByName(name); !ok {
			t.Fatalf("localOnly lists unknown model.State field %q", name)
		}
	}

	local := model.State{Sessions: []model.Session{{ID: "ls"}}}
	var remote model.State
	rv := reflect.ValueOf(&remote).Elem()
	for i := range stType.NumField() {
		f := stType.Field(i)
		if !f.IsExported() {
			continue
		}
		if _, skip := localOnly[f.Name]; skip {
			continue
		}
		rv.Field(i).Set(nonZeroValue(f.Type, "r-"+f.Name, 0))
	}
	remote.Sessions = []model.Session{{ID: "rs"}}

	m, _, _ := originWindow(t, local, remote)
	merged := m.State()

	lv := reflect.ValueOf(local)
	mv := reflect.ValueOf(merged)
	for i := range stType.NumField() {
		f := stType.Field(i)
		if !f.IsExported() {
			continue
		}
		if _, skip := localOnly[f.Name]; skip {
			continue
		}
		if reflect.DeepEqual(mv.Field(i).Interface(), lv.Field(i).Interface()) {
			t.Errorf("model.State.%s from remote host was dropped by multi.merge; merge it or add it to localOnly with a reason", f.Name)
		}
	}
}

// nonZeroValue builds a distinct non-zero reflect.Value of type t for testing
// struct field propagation.
func nonZeroValue(t reflect.Type, tag string, depth int) reflect.Value {
	if t == reflect.TypeFor[time.Time]() {
		return reflect.ValueOf(time.Unix(1700000000, 0).UTC())
	}
	switch t.Kind() {
	case reflect.Bool:
		v := reflect.New(t).Elem()
		v.SetBool(true)
		return v
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v := reflect.New(t).Elem()
		v.SetInt(1)
		return v
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		v := reflect.New(t).Elem()
		v.SetUint(1)
		return v
	case reflect.Float32, reflect.Float64:
		v := reflect.New(t).Elem()
		v.SetFloat(1)
		return v
	case reflect.String:
		v := reflect.New(t).Elem()
		v.SetString(tag)
		return v
	case reflect.Slice:
		s := reflect.MakeSlice(t, 1, 1)
		if depth < 4 {
			s.Index(0).Set(nonZeroValue(t.Elem(), tag, depth+1))
		}
		return s
	case reflect.Map:
		m := reflect.MakeMap(t)
		if depth < 4 {
			m.SetMapIndex(nonZeroValue(t.Key(), tag+"-k", depth+1), nonZeroValue(t.Elem(), tag+"-v", depth+1))
		}
		return m
	case reflect.Pointer:
		p := reflect.New(t.Elem())
		if depth < 4 {
			p.Elem().Set(nonZeroValue(t.Elem(), tag, depth+1))
		}
		return p
	case reflect.Struct:
		s := reflect.New(t).Elem()
		if depth < 4 {
			for i := range t.NumField() {
				if f := t.Field(i); f.IsExported() {
					s.Field(i).Set(nonZeroValue(f.Type, tag+"-"+f.Name, depth+1))
				}
			}
		}
		return s
	default:
		return reflect.Zero(t)
	}
}

func fakeDaemonAt(st model.State, level int, conns chan<- end) func(string, bool) (*proto.Conn, proto.StateMsg, error) {
	return func(string, bool) (*proto.Conn, proto.StateMsg, error) {
		gui, daemon := net.Pipe()
		conns <- end{daemon, proto.NewConn(daemon)}
		return proto.NewConn(gui), proto.StateMsg{State: st, Level: level}, nil
	}
}

// TestMultiAgentAvatarOlderDaemonFallback checks that a host below
// proto.FacesLevel answers immediately as empty instead of stalling
// multi.AgentAvatar fallback or spinning fetches on every frame.
func TestMultiAgentAvatarOlderDaemonFallback(t *testing.T) {
	// Case 1: current host is older (< FacesLevel); peer holds the portrait.
	oldLocal, ld := localBackend(t, hostState("ls", "lw", "lp"))
	oldLocal.mu.Lock()
	oldLocal.link.Level = proto.FacesLevel - 1
	oldLocal.mu.Unlock()

	conns := make(chan end, 1)
	m := newMulti(oldLocal, []hostDial{{name: "box", dial: fakeDaemonAt(hostState("rs", "rw", "rp"), proto.Level, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box up", func() bool { st := m.State(); return st.Session("rs") != nil })

	// Calling AgentAvatar on the older local backend alone answers (empty, true) immediately.
	if r, ok := oldLocal.AgentAvatar("h1"); !ok || len(r.Data) != 0 {
		t.Fatalf("oldLocal.AgentAvatar = (%+v, %v), want (empty, true)", r, ok)
	}
	oldLocal.mu.Lock()
	_, marked := oldLocal.avatars["h1"]
	oldLocal.mu.Unlock()
	if marked {
		t.Fatal("older backend marked hash as asked")
	}

	// Through multi, oldLocal answers empty so multi asks box instead.
	if r, ok := m.AgentAvatar("h1"); ok || len(r.Data) != 0 {
		t.Fatalf("first multi.AgentAvatar = (%+v, %v), want in-flight on box", r, ok)
	}
	got := recv(rd)
	req, ok := got.(proto.AgentAvatar)
	if !ok || req.Hash != "h1" {
		t.Fatalf("box got %#v, want AgentAvatar{h1}", got)
	}
	wantBytes := []byte("portrait-bytes")
	if err := rd.c.Send(proto.AgentAvatarResult{Hash: "h1", Name: "designer.png", Data: wantBytes}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "portrait from box", func() bool {
		r, ok := m.AgentAvatar("h1")
		return ok && string(r.Data) == string(wantBytes)
	})
	_ = ld

	// Case 2: current host is at FacesLevel (answers empty) and peer is older (< FacesLevel).
	newLocal, ld2 := localBackend(t, hostState("ls2", "lw2", "lp2"))
	oldConns := make(chan end, 1)
	m2 := newMulti(newLocal, []hostDial{{name: "oldbox", dial: fakeDaemonAt(hostState("rs2", "rw2", "rp2"), proto.FacesLevel-1, oldConns)}})
	oldPeer := <-oldConns
	t.Cleanup(func() { oldPeer.nc.Close() })
	waitFor(t, "oldbox up", func() bool { st := m2.State(); return st.Session("rs2") != nil })

	if _, ok := m2.AgentAvatar("missing"); ok {
		t.Fatal("first call should wait for newLocal")
	}
	if req, ok := recv(ld2).(proto.AgentAvatar); !ok || req.Hash != "missing" {
		t.Fatalf("newLocal got %#v, want AgentAvatar{missing}", req)
	}
	if err := ld2.c.Send(proto.AgentAvatarResult{Hash: "missing"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "empty settles without stalling on older peer", func() bool {
		r, ok := m2.AgentAvatar("missing")
		return ok && len(r.Data) == 0
	})
}

// TestMultiSnapshotWaitsForMerge checks that multi.Snapshot never marks a
// remote host confirmed before its own snapshot has been merged into m.state,
// even when multi.Hosts already reports Up: true, on both initial connect and
// reconnect, and that a confirmed empty remote daemon is marked confirmed once
// merged.
func TestMultiSnapshotWaitsForMerge(t *testing.T) {
	local, _ := localBackend(t, hostState("ls", "lw", "lp"))
	remote := newBackend(nil, "")
	remote.guest = true
	m := &multi{
		hosts:       []*hostLink{{b: local}, {name: "box", b: remote}},
		changed:     make(chan struct{}, 1),
		focus:       make(chan proto.FocusSession, 1),
		owner:       map[string]*hostLink{},
		clipSeq:     map[*hostLink]uint64{},
		pending:     map[[2]string]string{},
		pendingHere: map[string][2]string{},
		asked:       map[[2]string]asked{},
		told:        map[string]told{},
		watched:     map[string]*hostLink{},
		devSync:     map[string]proto.RemoteDevHost{},
	}
	m.cur = m.hosts[0]
	m.merge()

	// 1. Remote attaches (Hosts() already sees Up: true) before m.merge() runs.
	remote.mu.Lock()
	remote.state = hostState("rs", "rw1", "rp1")
	remote.state.Version = 1
	remote.hasState = true
	remote.link = app.Link{State: app.LinkUp, Epoch: 1, Level: proto.Level}
	remote.mu.Unlock()

	if !m.Hosts()[1].Up {
		t.Fatal("expected Hosts() to report box Up after attach")
	}
	if _, synced := m.Snapshot(); slices.Contains(synced, "box") {
		t.Fatalf("box reported confirmed before merge: synced=%v", synced)
	}

	// Once m.merge() runs, box is confirmed and its workspace is in the snapshot.
	m.merge()
	st, synced := m.Snapshot()
	if !slices.Contains(synced, "box") || st.Workspace("rw1") == nil {
		t.Fatalf("after first merge: synced=%v rw1=%v", synced, st.Workspace("rw1"))
	}

	// 2. Remote reconnects (Epoch: 2) with a new tab rw2 before m.merge() runs.
	remote.mu.Lock()
	remote.state = hostState("rs", "rw2", "rp2")
	remote.state.Version = 1
	remote.link = app.Link{State: app.LinkUp, Epoch: 2, Level: proto.Level}
	remote.mu.Unlock()

	if !m.Hosts()[1].Up {
		t.Fatal("expected Hosts() to report box Up after reconnect")
	}
	if _, synced := m.Snapshot(); slices.Contains(synced, "box") {
		t.Fatalf("box reported confirmed before reconnect merge: synced=%v", synced)
	}
	m.merge()
	st, synced = m.Snapshot()
	if !slices.Contains(synced, "box") || st.Workspace("rw2") == nil {
		t.Fatalf("after reconnect merge: synced=%v rw2=%v", synced, st.Workspace("rw2"))
	}

	// 3. Confirmed empty remote daemon (0 sessions/tabs/projects) is confirmed after merge.
	remote.mu.Lock()
	remote.state = model.State{}
	remote.hasState = true
	remote.link = app.Link{State: app.LinkUp, Epoch: 3, Level: proto.Level}
	remote.mu.Unlock()

	m.merge()
	_, synced = m.Snapshot()
	if !slices.Contains(synced, "box") {
		t.Fatalf("confirmed empty remote not in synced after merge: synced=%v", synced)
	}
}

// TestMultiWorkspaceImageRouting checks that WorkspaceImage routes to the host
// owning the workspace, deduplicates while in flight, consumes the reply once,
// and reports an error immediately when the peer daemon predates WorkspaceImageLevel.
func TestMultiWorkspaceImageRouting(t *testing.T) {
	local, _ := localBackend(t, hostState("ls", "lw", "lp"))
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemonAt(hostState("rs", "rw", "rp"), proto.Level, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box up", func() bool { st := m.State(); return st.Workspace("rw") != nil })

	// First call sends to box and returns in-flight; second call while in-flight does not resend.
	if r, ok := m.WorkspaceImage("rw", "design/card.png", 1280, 0); ok || len(r.Data) != 0 {
		t.Fatalf("first WorkspaceImage = (%+v, %v), want in-flight", r, ok)
	}
	if r, ok := m.WorkspaceImage("rw", "design/card.png", 1280, 0); ok || len(r.Data) != 0 {
		t.Fatalf("second WorkspaceImage = (%+v, %v), want still in-flight", r, ok)
	}
	got := recv(rd)
	req, ok := got.(proto.WorkspaceImage)
	if !ok || req.Workspace != "rw" || req.Path != "design/card.png" || req.MaxWidth != 1280 || req.ModTime != 0 {
		t.Fatalf("box got %#v, want WorkspaceImage{rw, design/card.png, 1280, 0}", got)
	}
	wantBytes := []byte("png-data")
	if err := rd.c.Send(proto.WorkspaceImageResult{Workspace: "rw", Path: "design/card.png", MaxWidth: 1280, Data: wantBytes, ModTime: 777}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "image result from box", func() bool {
		r, ok := m.WorkspaceImage("rw", "design/card.png", 1280, 0)
		return ok && r.Err == "" && r.ModTime == 777 && string(r.Data) == string(wantBytes)
	})

	// Conditional revalidation forwards ModTime and consumes an Unchanged reply.
	if r, ok := m.WorkspaceImage("rw", "design/card.png", 1280, 777); ok {
		t.Fatalf("revalidation WorkspaceImage = (%+v, %v), want in-flight", r, ok)
	}
	got = recv(rd)
	req, ok = got.(proto.WorkspaceImage)
	if !ok || req.ModTime != 777 {
		t.Fatalf("box got %#v, want ModTime 777", got)
	}
	if err := rd.c.Send(proto.WorkspaceImageResult{Workspace: "rw", Path: "design/card.png", MaxWidth: 1280, ModTime: 777, Unchanged: true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "unchanged result from box", func() bool {
		r, ok := m.WorkspaceImage("rw", "design/card.png", 1280, 777)
		return ok && r.Err == "" && r.Unchanged && r.ModTime == 777
	})

	// Older peer daemon answers with an error immediately instead of stalling.
	local2, _ := localBackend(t, hostState("ls2", "lw2", "lp2"))
	oldConns := make(chan end, 1)
	m2 := newMulti(local2, []hostDial{{name: "oldbox", dial: fakeDaemonAt(hostState("rs2", "rw2", "rp2"), proto.WorkspaceImageLevel-1, oldConns)}})
	oldPeer := <-oldConns
	t.Cleanup(func() { oldPeer.nc.Close() })
	waitFor(t, "oldbox up", func() bool { st := m2.State(); return st.Workspace("rw2") != nil })
	r, ok := m2.WorkspaceImage("rw2", "design/card.png", 480, 0)
	if !ok || r.Err == "" {
		t.Fatalf("older daemon WorkspaceImage = (%+v, %v), want immediate error", r, ok)
	}
}

// TestMultiReadFile: a file is read by the daemon that owns the id, its
// error comes back as it said it, and an older daemon or a lost one says
// so at once.
func TestMultiReadFile(t *testing.T) {
	local, _ := localBackend(t, hostState("ls", "lw", "lp"))
	conns := make(chan end, 4)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemonAt(hostState("rs", "rw", "rp"), proto.Level, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })
	waitFor(t, "box up", func() bool { st := m.State(); return st.Workspace("rw") != nil })

	type answer struct {
		b   []byte
		err error
	}
	ask := func(m *multi, id string) chan answer {
		out := make(chan answer, 1)
		go func() {
			b, err := m.ReadFile(context.Background(), id, "/srv/app/main.go")
			out <- answer{b, err}
		}()
		return out
	}
	for _, want := range []proto.ReadFileResult{{Data: []byte("package main\n")}, {Err: "larger than 10 MiB"}} {
		got := ask(m, "rp")
		req, ok := recv(rd).(proto.ReadFile)
		if !ok || req.Path != "/srv/app/main.go" {
			t.Fatalf("box got %+v", req)
		}
		want.ID = req.ID
		if err := rd.c.Send(proto.ReadFileResult{ID: req.ID + 100, Err: "another window's"}); err != nil {
			t.Fatal(err)
		}
		if err := rd.c.Send(want); err != nil {
			t.Fatal(err)
		}
		a := <-got
		if string(a.b) != string(want.Data) || (a.err == nil) != (want.Err == "") || a.err != nil && a.err.Error() != want.Err {
			t.Errorf("got %q, %v, want %+v", a.b, a.err, want)
		}
	}

	got := ask(m, "rp")
	recv(rd)
	rd.nc.Close()
	if a := <-got; a.err == nil || !strings.Contains(a.err.Error(), "connection was lost") {
		t.Errorf("a lost daemon: %v", a.err)
	}

	local2, _ := localBackend(t, hostState("ls2", "lw2", "lp2"))
	oldConns := make(chan end, 1)
	m2 := newMulti(local2, []hostDial{{name: "oldbox", dial: fakeDaemonAt(hostState("rs2", "rw2", "rp2"), proto.ReadFileLevel-1, oldConns)}})
	oldPeer := <-oldConns
	t.Cleanup(func() { oldPeer.nc.Close() })
	waitFor(t, "oldbox up", func() bool { st := m2.State(); return st.Workspace("rw2") != nil })
	if a := <-ask(m2, "rw2"); a.err == nil || !strings.Contains(a.err.Error(), "too old") {
		t.Errorf("an older daemon: %v", a.err)
	}
}

// TestMultiFramesSkipMerge redraws a burst of a host's frames without
// merging the hosts' states again, and merges on the next StateMsg.
func TestMultiFramesSkipMerge(t *testing.T) {
	st := hostState("ls", "lw", "lp")
	local, d := localBackend(t, st)
	local.mu.Lock()
	local.view["lp"] = true // drawn, so its frames wake the window
	local.mu.Unlock()
	m := newMulti(local, nil)
	base := m.merges.Load()
	wakes := 0
	for range 50 {
		if err := d.c.Send(proto.Frame{Pane: "lp"}); err != nil {
			t.Fatal(err)
		}
		select { // wakes coalesce, so one may stand for several frames
		case <-m.changed:
			wakes++
		case <-time.After(200 * time.Millisecond):
		}
	}
	if wakes == 0 {
		t.Fatal("50 frames never woke the window")
	}
	if got := m.merges.Load() - base; got != 0 {
		t.Fatalf("50 frames merged %d times, want 0", got)
	}
	if err := d.c.Send(proto.StateMsg{State: st, Level: proto.Level}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a merge after the StateMsg", func() bool { return m.merges.Load() > base })
}

// A window tells every daemon on another machine, never this one's, that
// it takes pages, and hands them on with the host they came from.
func TestMultiPages(t *testing.T) {
	local, ld := localBackend(t, hostState("ls", "lw", "lp"))
	conns := make(chan end, 2)
	m := newMulti(local, []hostDial{
		{name: "box", dial: fakeDaemon(hostState("rs", "rw", "rp"), conns)},
		{name: "old", dial: fakeDaemonAt(hostState("os", "ow", "op"), proto.OpenPageLevel-1, conns)},
	})
	var box end
	told := 0
	for range 2 {
		c := <-conns
		t.Cleanup(func() { c.nc.Close() })
		for {
			got := recvAny(c)
			if _, ok := got.(proto.PageWindow); ok {
				box, told = c, told+1
				break
			}
			if got == nil {
				break
			}
		}
	}
	if told != 1 {
		t.Fatalf("%d daemons heard of the window, want box's alone", told)
	}
	if got := recvAny(ld); got != nil {
		if _, ok := got.(proto.PageWindow); ok {
			t.Fatal("this machine's daemon was told of a window on another")
		}
	}
	waitFor(t, "box's state", func() bool { st := m.State(); return st.Session("rs") != nil })
	page := proto.OpenPage{Pane: "rp", ID: "1", URL: "https://example.com/device?code=AB-12"}
	box.c.Send(page)
	var got []any
	waitFor(t, "the page", func() bool {
		for _, p := range m.TakePages() {
			if p.Host != "box" {
				t.Errorf("page from %q", p.Host)
			}
			got = append(got, p.Msg)
		}
		return len(got) == 1
	})
	if got[0] != page || len(m.TakePages()) != 0 {
		t.Fatalf("pages %+v", got)
	}
	answer := proto.PageOpened{Pane: "rp", ID: "1", Opened: true}
	if err := m.Send(answer); err != nil {
		t.Fatal(err)
	}
	for {
		got := recv(box)
		if got == nil {
			t.Fatal("the answer never reached box")
		}
		if got, ok := got.(proto.PageOpened); ok && got == answer {
			break
		}
	}
	if b, err := json.Marshal(m.State()); err != nil || strings.Contains(string(b), "AB-12") {
		t.Fatalf("the window's state holds the page: %v", err)
	}
}

func TestMultiPagesDisconnect(t *testing.T) {
	local, _ := localBackend(t, hostState("ls", "lw", "lp"))
	conns := make(chan end, 1)
	m := newMulti(local, []hostDial{{name: "box", dial: fakeDaemon(hostState("rs", "rw", "rp"), conns)}})
	box := <-conns
	defer box.nc.Close()
	page := proto.OpenPage{Pane: "rp", ID: "1", URL: "https://example.com"}
	if err := box.c.Send(page); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "box's page", func() bool {
		return slices.Equal(m.TakePages(), []app.HostPage{{Host: "box", Msg: page}})
	})
	box.nc.Close()
	select {
	case next := <-conns:
		defer next.nc.Close()
		if _, ok := recvAny(next).(proto.PageWindow); !ok {
			t.Fatal("box did not reconnect to the window")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("box did not reconnect")
	}
	if got := m.TakePages(); !slices.Equal(got, []app.HostPage{{Host: "box"}}) {
		t.Fatalf("want box to withdraw its page across reconnect, got %+v", got)
	}
}
