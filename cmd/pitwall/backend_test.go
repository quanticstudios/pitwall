//go:build !nogui

package main

import (
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/testenv"
	"github.com/quanticstudios/pitwall/internal/ui/app"
)

// TestSendDoesNotBlock checks Send returns at once while the daemon is not
// reading, and that once it reads it gets every message in the order sent,
// except that a newer Resize for a pane replaces the queued one in place.
func TestSendDoesNotBlock(t *testing.T) {
	gui, daemon := net.Pipe() // unbuffered: a write blocks until the daemon reads
	defer gui.Close()
	defer daemon.Close()
	b := newBackend(proto.NewConn(gui), "")
	go b.sendLoop()

	var want []any
	send := func(m any) {
		if err := b.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	for i := range 1000 {
		in := proto.Input{Pane: "p1", Data: []byte{byte('a' + i%26)}}
		send(in)
		want = append(want, in)
		if i == 0 {
			send(proto.Resize{Pane: "p1", Cols: 80, Rows: 24})
			send(proto.Resize{Pane: "p2", Cols: 10, Rows: 5})
			want = append(want, proto.Resize{Pane: "p1", Cols: 120, Rows: 40}, proto.Resize{Pane: "p2", Cols: 10, Rows: 5})
		}
		send(proto.Scroll{Pane: "p1", Lines: i})
		want = append(want, proto.Scroll{Pane: "p1", Lines: i})
	}
	send(proto.Resize{Pane: "p1", Cols: 120, Rows: 40}) // replaces the first one, in its place
	send(proto.NewTab{WorkspaceID: "last"})
	want = append(want, proto.NewTab{WorkspaceID: "last"})
	if d := time.Since(start); d > time.Second {
		t.Fatalf("sends to a daemon that does not read took %v", d)
	}

	c := proto.NewConn(daemon)
	daemon.SetReadDeadline(time.Now().Add(10 * time.Second))
	for i, w := range want {
		m, err := c.Recv()
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if !reflect.DeepEqual(m, w) {
			t.Fatalf("message %d is %#v, want %#v", i, m, w)
		}
	}
}

type closingConn struct {
	net.Conn
	onClose func()
}

func (c closingConn) Close() error {
	c.onClose()
	return c.Conn.Close()
}

func TestBackendWithdrawsPagesBeforeClose(t *testing.T) {
	gui, daemon := net.Pipe()
	defer gui.Close()
	defer daemon.Close()
	atClose := make(chan []app.HostPage, 1)
	var b *backend
	b = newBackend(proto.NewConn(closingConn{gui, func() { atClose <- b.TakePages() }}), "")
	go b.recvLoop()
	page := proto.OpenPage{Pane: "p", ID: "1", URL: "https://example.com"}
	if err := proto.NewConn(daemon).Send(page); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pending page", func() bool {
		return reflect.DeepEqual(b.TakePages(), []app.HostPage{{Msg: page}})
	})
	daemon.Close()
	select {
	case got := <-atClose:
		if !reflect.DeepEqual(got, []app.HostPage{{}}) {
			t.Fatalf("want withdrawal during Close, got %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("connection did not close")
	}
}

// TestBackendEndsWithConnection checks an idle writer exits when the daemon
// closes the connection, and that Send then returns the error.
func TestBackendEndsWithConnection(t *testing.T) {
	gui, daemon := net.Pipe()
	defer gui.Close()
	b := newBackend(proto.NewConn(gui), "")
	exited := make(chan struct{})
	go func() { b.sendLoop(); close(exited) }()
	go b.recvLoop()
	daemon.Close()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the writer did not exit after the daemon closed")
	}
	if err := b.Send(proto.Input{Pane: "p1", Data: []byte("x")}); err == nil {
		t.Fatal("Send on a closed connection returned nil")
	}
}

// TestBackendWriteFailure checks a failed write closes the connection, so
// recvLoop ends and the link is down, and later Sends return the error.
func TestBackendWriteFailure(t *testing.T) {
	gui, daemon := net.Pipe()
	defer daemon.Close()
	b := newBackend(proto.NewConn(gui), "")
	exited, read := make(chan struct{}), make(chan struct{})
	go func() { b.sendLoop(); close(exited) }()
	go func() { b.recvLoop(); close(read) }()
	gui.SetWriteDeadline(time.Now()) // the next write fails at once
	b.Send(proto.Input{Pane: "p1", Data: []byte("x")})
	b.Send(proto.Scroll{Pane: "p1", Lines: 1})
	for _, c := range []chan struct{}{exited, read} {
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatal("a loop did not exit after a write failed")
		}
	}
	if l := b.Link(); l.State != app.LinkDown {
		t.Fatalf("link %+v after a write failed", l)
	}
	if err := b.Send(proto.Input{Pane: "p1", Data: []byte("y")}); err == nil {
		t.Fatal("Send after a write failure returned nil")
	}
}

// TestSendsByDaemonLevel checks a message type newer than the daemon's
// proto.Level, which a daemon of v0.1.0-alpha.22 (Level 0) would drop the
// connection on, is refused and never sent, and goes out once a daemon of
// that Level answers.
func TestSendsByDaemonLevel(t *testing.T) {
	gui, daemon := net.Pipe()
	defer gui.Close()
	defer daemon.Close()
	b := newBackend(proto.NewConn(gui), "")
	go b.recvLoop()
	go b.sendLoop()
	c := proto.NewConn(daemon)
	daemon.SetDeadline(time.Now().Add(5 * time.Second))
	newer := proto.Search{Pane: "p", Query: "q"}
	for _, level := range []int{0, proto.Since(newer)} {
		if err := c.Send(proto.StateMsg{State: model.State{Version: uint64(1 + level)}, Level: level}); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(5 * time.Second); b.State().Version != uint64(1+level); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("level %d: no state", level)
			}
		}
		err := b.Send(newer)
		if (err == nil) != (level >= proto.Since(newer)) {
			t.Fatalf("level %d: Send(%T) = %v", level, newer, err)
		}
		b.Send(proto.Sync{})
		want := []any{proto.Sync{}}
		if err == nil {
			want = []any{newer, proto.Sync{}}
		}
		for _, w := range want {
			if m, err := c.Recv(); err != nil || m != w {
				t.Fatalf("level %d: got %#v, %v, want %#v", level, m, err, w)
			}
		}
	}
}

func TestSendsInboxPatchByDaemonLevel(t *testing.T) {
	now := time.Now()
	ws := model.Workspace{ID: "w", Settled: now, SnoozedUntil: now.Add(time.Hour)}
	for _, tt := range []struct {
		patch, legacy proto.SetTabInbox
	}{
		{proto.SetTabInbox{WorkspaceID: ws.ID, Only: proto.InboxSettled},
			proto.SetTabInbox{WorkspaceID: ws.ID, SnoozedUntil: ws.SnoozedUntil}},
		{proto.SetTabInbox{WorkspaceID: ws.ID, Only: proto.InboxSnoozedUntil},
			proto.SetTabInbox{WorkspaceID: ws.ID, Settled: true}},
	} {
		for _, level := range []int{proto.InboxPatchLevel - 1, proto.InboxPatchLevel} {
			b := &backend{link: app.Link{Level: level}, state: model.State{Workspaces: []model.Workspace{ws}}}
			if err := b.Send(tt.patch); err != nil {
				t.Fatal(err)
			}
			want := tt.patch
			if level < proto.InboxPatchLevel {
				want = tt.legacy
			}
			if len(b.out) != 1 || b.out[0] != want {
				t.Errorf("level %d queued %v, want %+v", level, b.out, want)
			}
		}
	}
}

// TestFocusNeverBlocksState: FocusSession requests nobody has taken yet,
// as when the window is busy raising itself, must not stop the state after
// them from reaching the window; the newest request wins.
func TestFocusNeverBlocksState(t *testing.T) {
	gui, daemon := net.Pipe()
	defer gui.Close()
	defer daemon.Close()
	b := newBackend(proto.NewConn(gui), "first")
	go b.recvLoop()
	c := proto.NewConn(daemon)
	daemon.SetWriteDeadline(time.Now().Add(5 * time.Second))
	for _, id := range []string{"a", "b", "c"} {
		if err := c.Send(proto.FocusSession{SessionID: id}); err != nil {
			t.Fatalf("send focus %s: %v", id, err)
		}
	}
	if err := c.Send(proto.StateMsg{State: model.State{Version: 7}}); err != nil {
		t.Fatalf("send state: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); b.State().Version != 7; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the state behind unread focus requests never arrived")
		}
	}
	if f := <-b.Focus(); f.SessionID != "c" {
		t.Fatalf("focus %+v, want the newest, c", f)
	}
}

// TestBackendReconnects drops the daemon connection and checks the backend
// comes back through dialOrStart: it keeps the last state meanwhile, waits
// after a failed try until Reconnect, and says Hello for the session the
// window shows. It skips a message type from a newer daemon of its
// Version. A daemon of another Version ends the retries: an older one asks
// to restart it, a newer one reopens the window.
func TestBackendReconnects(t *testing.T) {
	path := sockPath(t, "d.sock")
	t.Setenv("PITWALL_SOCKET", path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	prev := retryMin
	retryMin = time.Hour // only Reconnect ends the wait
	t.Cleanup(func() { retryMin = prev })
	accept := func() *proto.Conn {
		t.Helper()
		ln.(*net.UnixListener).SetDeadline(time.Now().Add(5 * time.Second))
		nc, err := ln.Accept()
		if err != nil {
			t.Fatalf("no dial: %v", err)
		}
		t.Cleanup(func() { nc.Close() })
		nc.SetDeadline(time.Now().Add(5 * time.Second))
		c := proto.NewConn(testenv.FromFuture(nc))
		if m, err := c.Recv(); err != nil {
			t.Fatal(err)
		} else if h, ok := m.(proto.Hello); !ok || h.Session != "work" || h.Level != proto.Level {
			t.Fatalf("hello: %#v", m)
		}
		return c
	}
	var b *backend
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: link %+v, state version %d", what, b.Link(), b.State().Version)
			}
		}
	}
	st := model.State{Version: 1, Sessions: []model.Session{{ID: "s1", Name: "work"}}}

	type dialed struct {
		c   *proto.Conn
		st  proto.StateMsg
		err error
	}
	first := make(chan dialed, 1)
	go func() { c, st, err := dialOrStart("work", false); first <- dialed{c, st, err} }()
	d := accept()
	d.Send(proto.StateMsg{State: st})
	got := <-first
	if got.err != nil {
		t.Fatal(got.err)
	}
	b = newBackend(got.c, "s1")
	b.state, b.name, b.redial = got.st.State, "work", dialOrStart
	go b.recvLoop()
	go b.sendLoop()
	b.Send(proto.SessionShow{SessionID: "s1"})
	if m, err := d.Recv(); err != nil || m != (proto.SessionShow{SessionID: "s1"}) {
		t.Fatalf("%#v, %v", m, err)
	}

	d.Close() // the daemon goes away
	accept().Close()
	waitFor("a failed try", func() bool { return strings.Contains(b.Link().Note, "Trying again") })
	if b.Link().State != app.LinkDown || b.State().Version != 1 {
		t.Fatalf("while down: %+v, state version %d", b.Link(), b.State().Version)
	}
	b.Reconnect()
	d = accept()
	st.Version = 2
	d.Send(proto.StateMsg{State: st, Level: proto.Level})
	d.Send(testenv.Future{}) // a newer daemon's message, which the backend skips
	st.Version = 3
	d.Send(proto.StateMsg{State: st, Level: proto.Level})
	waitFor("reconnect", func() bool { return b.Link() == app.Link{Epoch: 2, Level: proto.Level} && b.State().Version == 3 })
	b.Send(proto.Input{Pane: "p", Data: []byte("x")})
	if m, err := d.Recv(); err != nil {
		t.Fatal(err)
	} else if in, ok := m.(proto.Input); !ok || in.Pane != "p" {
		t.Fatalf("%#v after reconnecting", m)
	}

	for _, c := range []struct {
		version int
		want    app.LinkState
	}{{proto.Version - 1, app.LinkRestart}, {proto.Version + 1, app.LinkStale}} {
		if b.Link().State == app.LinkUp {
			d.Close()
		} else {
			b.startDialing(false)
		}
		d = accept()
		d.Send(proto.Error{Message: fmt.Sprintf("daemon speaks protocol version %d; send Hello{Version: %d} first", c.version, c.version)})
		waitFor(fmt.Sprint("refused by ", c.version), func() bool { return b.Link().State == c.want })
	}
}

// TestBackendWorkspaceImageReopenDuringRevalidation checks that an unconditional
// fetch (modTime == 0, as after closing and reopening Fleet) never consumes an
// Unchanged reply from an earlier conditional revalidation—whether the earlier
// request is still in flight or already replied—and that leftover replies from
// superseded requests are dropped instead of poisoning later revalidations.
func TestBackendWorkspaceImageReopenDuringRevalidation(t *testing.T) {
	gui, daemon := net.Pipe()
	defer gui.Close()
	defer daemon.Close()
	b := newBackend(proto.NewConn(gui), "")
	b.link.Level = proto.Level
	go b.recvLoop()
	go b.sendLoop()
	c := proto.NewConn(daemon)
	daemon.SetDeadline(time.Now().Add(5 * time.Second))

	recvReq := func() proto.WorkspaceImage {
		t.Helper()
		m, err := c.Recv()
		if err != nil {
			t.Fatalf("daemon recv: %v", err)
		}
		req, ok := m.(proto.WorkspaceImage)
		if !ok {
			t.Fatalf("daemon got %#v, want WorkspaceImage", m)
		}
		return req
	}
	waitUntil := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}

	// Case 1: conditional revalidation is in flight; caller closes & reopens
	// and requests full image (modTime == 0). The Unchanged reply to the first
	// request must be ignored and the full reply delivered.
	if _, ok := b.WorkspaceImage("rw", "design/card.png", 480, 777); ok {
		t.Fatal("initial conditional request unexpectedly ready")
	}
	if req := recvReq(); req.ModTime != 777 {
		t.Fatalf("first req = %+v, want ModTime 777", req)
	}
	if _, ok := b.WorkspaceImage("rw", "design/card.png", 480, 0); ok {
		t.Fatal("reopened unconditional request unexpectedly ready")
	}
	if req := recvReq(); req.ModTime != 0 {
		t.Fatalf("reopened req = %+v, want ModTime 0", req)
	}
	// Daemon answers req 1 with Unchanged, then req 2 with full bytes.
	if err := c.Send(proto.WorkspaceImageResult{Workspace: "rw", Path: "design/card.png", MaxWidth: 480, ModTime: 777, Unchanged: true}); err != nil {
		t.Fatal(err)
	}
	// Give recvLoop a chance to process the Unchanged reply, then confirm
	// WorkspaceImage(..., 0) does NOT return Unchanged.
	time.Sleep(20 * time.Millisecond)
	if r, ok := b.WorkspaceImage("rw", "design/card.png", 480, 0); ok {
		t.Fatalf("unconditional caller got %+v from earlier conditional request", r)
	}
	if err := c.Send(proto.WorkspaceImageResult{Workspace: "rw", Path: "design/card.png", MaxWidth: 480, Data: []byte("full-png"), ModTime: 777}); err != nil {
		t.Fatal(err)
	}
	waitUntil("full image reply", func() bool {
		r, ok := b.WorkspaceImage("rw", "design/card.png", 480, 0)
		return ok && !r.Unchanged && string(r.Data) == "full-png" && r.ModTime == 777
	})

	// Case 2: Unchanged reply already arrived while Fleet was closed; reopening
	// with modTime == 0 must discard it and send a fresh unconditional request.
	if _, ok := b.WorkspaceImage("rw", "design/card.png", 480, 777); ok {
		t.Fatal("second conditional request unexpectedly ready")
	}
	if req := recvReq(); req.ModTime != 777 {
		t.Fatalf("second conditional req = %+v, want ModTime 777", req)
	}
	if err := c.Send(proto.WorkspaceImageResult{Workspace: "rw", Path: "design/card.png", MaxWidth: 480, ModTime: 777, Unchanged: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.Changed():
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not notify on Unchanged reply")
	}
	if r, ok := b.WorkspaceImage("rw", "design/card.png", 480, 0); ok {
		t.Fatalf("unconditional caller consumed buffered Unchanged reply: %+v", r)
	}
	if req := recvReq(); req.ModTime != 0 {
		t.Fatalf("fresh unconditional req = %+v, want ModTime 0", req)
	}
	if err := c.Send(proto.WorkspaceImageResult{Workspace: "rw", Path: "design/card.png", MaxWidth: 480, Data: []byte("fresh-png"), ModTime: 777}); err != nil {
		t.Fatal(err)
	}
	waitUntil("fresh full image reply", func() bool {
		r, ok := b.WorkspaceImage("rw", "design/card.png", 480, 0)
		return ok && !r.Unchanged && string(r.Data) == "fresh-png"
	})

	// Case 3: req 1 returns full modified Data before req 2 replies; leftover
	// reply 2 must be dropped instead of answering a later revalidation.
	if _, ok := b.WorkspaceImage("rw", "design/card.png", 480, 777); ok {
		t.Fatal("third conditional request unexpectedly ready")
	}
	_ = recvReq()
	if _, ok := b.WorkspaceImage("rw", "design/card.png", 480, 0); ok {
		t.Fatal("unconditional upgrade unexpectedly ready")
	}
	_ = recvReq()
	if err := c.Send(proto.WorkspaceImageResult{Workspace: "rw", Path: "design/card.png", MaxWidth: 480, Data: []byte("v2-png"), ModTime: 888}); err != nil {
		t.Fatal(err)
	}
	waitUntil("v2 image reply", func() bool {
		r, ok := b.WorkspaceImage("rw", "design/card.png", 480, 0)
		return ok && string(r.Data) == "v2-png" && r.ModTime == 888
	})
	// Now reply 2 arrives with nobody waiting.
	if err := c.Send(proto.WorkspaceImageResult{Workspace: "rw", Path: "design/card.png", MaxWidth: 480, Data: []byte("v2-png"), ModTime: 888}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	// A later revalidation must go out to the daemon, not consume the leftover reply 2.
	if r, ok := b.WorkspaceImage("rw", "design/card.png", 480, 888); ok {
		t.Fatalf("later revalidation consumed leftover reply: %+v", r)
	}
	if req := recvReq(); req.ModTime != 888 {
		t.Fatalf("later revalidation req = %+v, want ModTime 888", req)
	}
}

func TestBackendLoadMsg(t *testing.T) {
	gui, daemon := net.Pipe()
	defer gui.Close()
	defer daemon.Close()
	daemon.SetDeadline(time.Now().Add(5 * time.Second))
	b := newBackend(proto.NewConn(gui), "")
	go b.recvLoop()
	c := proto.NewConn(daemon)
	send := func(m any) {
		t.Helper()
		if err := c.Send(m); err != nil {
			t.Fatal(err)
		}
		select {
		case <-b.Changed():
		case <-time.After(2 * time.Second):
			t.Fatalf("no change notification for %T", m)
		}
	}
	send(proto.StateMsg{State: model.State{Version: 7, Panes: []model.Pane{{ID: "p"}}}, Level: proto.Level})
	for _, load := range []*model.MachineLoad{{CPU: 42, Seq: 9}, nil} {
		send(proto.LoadMsg{Load: load})
		s := b.State()
		if s.Version != 7 || len(s.Panes) != 1 || s.Panes[0].ID != "p" {
			t.Fatalf("load update changed version or panes: %d, %+v", s.Version, s.Panes)
		}
		if !reflect.DeepEqual(s.Load, load) {
			t.Fatalf("load = %+v, want %+v", s.Load, load)
		}
	}
}

// TestSendConnLost: Send on a connection that is gone says so with
// app.ConnLost, which the window leaves to the disconnected dialog.
func TestSendConnLost(t *testing.T) {
	b := newBackend(nil, "")
	err := b.Send(proto.RenameWorkspace{WorkspaceID: "w1", Name: "x"})
	if !errors.As(err, new(app.ConnLost)) {
		t.Fatalf("Send while disconnected: %v (%T), want app.ConnLost", err, err)
	}
}
