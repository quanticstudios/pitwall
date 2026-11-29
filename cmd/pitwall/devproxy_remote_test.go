//go:build unix && !nogui

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// TestMultiSyncsRemoteDevProxy checks that multi pushes remote worktree tabs
// and scanned server ports to this machine's daemon, exposes RemoteDevProxyPort,
// forwards AllowRemotePort clicks, and clears routes when a remote tab closes.
func TestMultiSyncsRemoteDevProxy(t *testing.T) {
	localState := hostState("ls", "lw", "lp")
	localState.DevProxyPort = 7778
	local, ld := localBackend(t, localState)

	conns := make(chan end, 1)
	box := hostState("rs", "rw", "rp")
	box.Workspaces[0].Path = "/home/me/web-app/.worktrees/fix-login"
	box.Workspaces[0].WorktreeRoot = "/home/me/web-app"
	box.Workspaces[0].Ports = model.PortBlock{First: 3010, Last: 3019}
	box.Listening = map[string][]int{"rw": {3012}}
	box.Servers = map[string][]model.Server{"rw": {{PID: 42, Name: "vite", Ports: []int{5173}}}}

	m := newMulti(local, []hostDial{{name: "box", ssh: "me@box", dial: fakeDaemon(box, conns)}})
	rd := <-conns
	t.Cleanup(func() { rd.nc.Close() })

	msg, ok := recv(ld).(proto.SyncRemoteDev)
	if !ok || msg.Merge || len(msg.Hosts) != 1 {
		t.Fatalf("initial sync: %#v", msg)
	}
	rh := msg.Hosts[0]
	if rh.Host != "box" || rh.SSH != "me@box" || len(rh.Tabs) != 1 || rh.Tabs[0].DevHost != "fix-login.web-app.localhost" || len(rh.Ports) != 1 || rh.Ports[0] != 5173 {
		t.Fatalf("synced host: %+v", rh)
	}
	if got := m.RemoteDevProxyPort(); got != 7778 {
		t.Fatalf("RemoteDevProxyPort = %d, want 7778", got)
	}

	allowDone := make(chan struct{})
	go func() {
		m.AllowRemotePort("box", 8080)
		close(allowDone)
	}()
	allow, ok := recv(ld).(proto.SyncRemoteDev)
	if !ok || !allow.Merge || len(allow.Hosts) != 1 || allow.Hosts[0].Host != "box" || allow.Hosts[0].SSH != "me@box" || len(allow.Hosts[0].Ports) != 1 || allow.Hosts[0].Ports[0] != 8080 {
		t.Fatalf("AllowRemotePort sent: %#v", allow)
	}
	if _, ok := recv(ld).(proto.Sync); !ok {
		t.Fatal("AllowRemotePort did not follow SyncRemoteDev with proto.Sync barrier")
	}
	select {
	case <-allowDone:
		t.Fatal("AllowRemotePort returned before daemon acknowledged Sync")
	case <-time.After(15 * time.Millisecond):
	}
	if err := ld.c.Send(proto.StateMsg{State: localState, Level: proto.Level}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-allowDone:
	case <-time.After(time.Second):
		t.Fatal("AllowRemotePort did not return after StateMsg acknowledgement")
	}

	// Closing the remote tab clears box's tabs on the local daemon.
	box.Version++
	box.Workspaces = nil
	box.Listening = nil
	box.Servers = nil
	if err := rd.c.Send(proto.StateMsg{State: box, Level: proto.Level}); err != nil {
		t.Fatal(err)
	}
	clearMsg, ok := recv(ld).(proto.SyncRemoteDev)
	if !ok || clearMsg.Merge || len(clearMsg.Hosts) != 1 || len(clearMsg.Hosts[0].Tabs) != 0 || len(clearMsg.Hosts[0].Ports) != 0 {
		t.Fatalf("clear sync: %#v", clearMsg)
	}
}

// TestRemoteWorkerDevProxyEndToEnd verifies the full local-daemon + remote-daemon
// dev-proxy flow (both lazy fetch without a GUI window and standalone --host):
// requests to <folder>.<repo>.localhost:<port> reach the remote worker's server
// through DialRemote without opening any listener on the remote host's network.
func TestRemoteWorkerDevProxyEndToEnd(t *testing.T) {
	remoteApp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "from-box:%s:%s", r.Host, r.URL.Path)
	}))
	defer remoteApp.Close()
	remoteAddr := strings.TrimPrefix(remoteApp.URL, "http://")

	boxState := model.State{
		Version: 1,
		Sessions: []model.Session{{
			ID:     "rs1",
			Name:   "work",
			Origin: model.Origin{Daemon: "here-d", Session: "ls1"},
		}},
		Workspaces: []model.Workspace{{
			ID:           "rw1",
			SessionID:    "rs1",
			Path:         "/home/me/web-app/.worktrees/fix-login",
			WorktreeRoot: "/home/me/web-app",
			Ports:        model.PortBlock{First: 3010, Last: 3019},
		}},
		Listening: map[string][]int{"rw1": {3012}},
		Servers:   map[string][]model.Server{"rw1": {{PID: 7, Name: "node", Ports: []int{5173}}}},
	}

	var dialed []string
	o := daemon.Options{
		DevProxy: config.DevProxySettings{Enabled: true, Port: 0},
		Hosts:    func() []config.Host { return []config.Host{{Name: "box", SSH: "me@box"}} },
		Load: func() (model.State, error) {
			return model.State{
				Daemon: "here-d",
				Sessions: []model.Session{{
					ID:      "ls1",
					Name:    "work",
					Remotes: []model.RemoteSession{{Host: "box", Session: "rs1"}},
					Workers: []model.RemoteWorker{{ID: "rw1", Host: "box", Parent: "lw1"}},
				}},
			}, nil
		},
		Save: func(model.State) error { return nil },
		DialRemote: func(ctx context.Context, host, ssh string, port int) (net.Conn, error) {
			dialed = append(dialed, fmt.Sprintf("%s|%s|%d", host, ssh, port))
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", remoteAddr)
		},
		FetchRemoteDev: func(ctx context.Context, host, ssh string) (proto.RemoteDevHost, error) {
			return remoteDevHostFromState(host, ssh, boxState), nil
		},
	}
	d, err := daemon.NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	sock := sockPath(t, "here-devproxy.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	// Discover the bound local dev proxy port through the daemon socket.
	nc, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := hello(nc, "cli")
	if err != nil {
		t.Fatal(err)
	}
	st, err := syncCLI(conn)
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	proxyPort := st.DevProxyPort
	if proxyPort == 0 {
		t.Fatal("local daemon did not bind dev proxy")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	get := func(hostHeader, path string) string {
		t.Helper()
		req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", proxyPort, path), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = hostHeader
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("%s: status %d %q", hostHeader, res.StatusCode, body)
		}
		return string(body)
	}

	// Headless CLI mode (no GUI window): lazy FetchRemoteDev finds rw1 on box.
	h := fmt.Sprintf("fix-login.web-app.localhost:%d", proxyPort)
	if got := get(h, "/hello"); got != "from-box:"+h+":/hello" {
		t.Fatalf("got %q", got)
	}
	// Offset port in block and direct scanned server port both reach box too.
	h0 := fmt.Sprintf("0.fix-login.web-app.localhost:%d", proxyPort)
	if got := get(h0, "/base"); got != "from-box:"+h0+":/base" {
		t.Fatalf("got %q", got)
	}
	hp := fmt.Sprintf("p5173.box.host.localhost:%d", proxyPort)
	if got := get(hp, "/vite"); got != "from-box:"+hp+":/vite" {
		t.Fatalf("got %q", got)
	}
	wantDials := []string{"box|me@box|3012", "box|me@box|3010", "box|me@box|5173"}
	if strings.Join(dialed, ",") != strings.Join(wantDials, ",") {
		t.Fatalf("dialed %v, want %v", dialed, wantDials)
	}

	// Standalone --host wrapper attaches to the running local daemon and registers
	// AllowRemotePort clicks cleanly.
	t.Setenv("PITWALL_SOCKET", sock)
	gui, remoteEnd := net.Pipe()
	t.Cleanup(func() { gui.Close(); remoteEnd.Close() })
	rb := newBackend(proto.NewConn(gui), "rs1")
	rb.state = boxState
	hb, stopHB := newHostDevBackend(rb, "box", config.Settings{
		DevProxy: config.DevProxySettings{Enabled: true, Port: proxyPort},
		Hosts:    []config.Host{{Name: "box", SSH: "me@box"}},
	})
	if hb == nil {
		t.Fatal("newHostDevBackend returned nil")
	}
	t.Cleanup(stopHB)
	if hb.RemoteDevProxyPort() != proxyPort {
		t.Fatalf("hostDevBackend port %d, want %d", hb.RemoteDevProxyPort(), proxyPort)
	}
	// AllowRemotePort confirms registration synchronously before returning,
	// so the very first HTTP request succeeds immediately without polling.
	hb.AllowRemotePort("box", 8080)
	h8080 := fmt.Sprintf("p8080.box.host.localhost:%d", proxyPort)
	if got := get(h8080, "/clicked"); got != "from-box:"+h8080+":/clicked" {
		t.Fatalf("clicked port 8080 got %q", got)
	}
	if last := dialed[len(dialed)-1]; last != "box|me@box|"+strconv.Itoa(8080) {
		t.Fatalf("last dial %q, want box|me@box|8080", last)
	}
}

// TestHostDevBackendReconnectsAndSecondWindow verifies:
//  1. When the local daemon restarts while a standalone --host window is open,
//     hostDevBackend reattaches to the new daemon, updates RemoteDevProxyPort,
//     and resends its remote tabs and allowed ports.
//  2. When no local daemon runs, a second standalone --host window falls back
//     to an ephemeral loopback port instead of disabling forwarding.
func TestHostDevBackendReconnectsAndSecondWindow(t *testing.T) {
	remoteApp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "ok:%s", r.Host)
	}))
	defer remoteApp.Close()
	remoteAddr := strings.TrimPrefix(remoteApp.URL, "http://")

	startLocal := func(sock string) (port int, stop func()) {
		t.Helper()
		d, err := daemon.NewWith(daemon.Options{
			DevProxy: config.DevProxySettings{Enabled: true, Port: 0},
			Hosts:    func() []config.Host { return []config.Host{{Name: "box", SSH: "me@box"}} },
			Load:     func() (model.State, error) { return model.State{}, nil },
			Save:     func(model.State) error { return nil },
			DialRemote: func(ctx context.Context, host, ssh string, port int) (net.Conn, error) {
				return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", remoteAddr)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- d.Serve(ctx, ln) }()
		nc, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		c, err := hello(nc, "cli")
		if err != nil {
			t.Fatal(err)
		}
		st, err := syncCLI(c)
		c.Close()
		if err != nil {
			t.Fatal(err)
		}
		return st.DevProxyPort, func() {
			cancel()
			<-done
			ln.Close()
		}
	}

	sock := sockPath(t, "reattach.sock")
	t.Setenv("PITWALL_SOCKET", sock)
	port1, stop1 := startLocal(sock)

	boxState := model.State{
		Version: 1,
		Workspaces: []model.Workspace{{
			ID:           "rw1",
			Path:         "/home/me/app/.worktrees/fix",
			WorktreeRoot: "/home/me/app",
			Ports:        model.PortBlock{First: 3010, Last: 3019},
		}},
		Listening: map[string][]int{"rw1": {3010}},
	}
	gui, remoteEnd := net.Pipe()
	t.Cleanup(func() { gui.Close(); remoteEnd.Close() })
	rb := newBackend(proto.NewConn(gui), "rs1")
	rb.state = boxState

	hb, stopHB := newHostDevBackend(rb, "box", config.Settings{
		DevProxy: config.DevProxySettings{Enabled: true, Port: 0},
		Hosts:    []config.Host{{Name: "box", SSH: "me@box"}},
	})
	if hb == nil || hb.RemoteDevProxyPort() != port1 {
		t.Fatalf("initial attach port = %d, want %d", hb.RemoteDevProxyPort(), port1)
	}
	t.Cleanup(stopHB)
	hb.AllowRemotePort("box", 8080)

	// Restart local daemon on the same socket with a new dev-proxy port.
	stop1()
	port2, stop2 := startLocal(sock)
	t.Cleanup(stop2)

	// Next state change on box detects the dead local daemon socket, reattaches,
	// updates RemoteDevProxyPort, and resends tabs and clicked ports.
	rb.mu.Lock()
	rb.state.Version = 2
	rb.state.Listening = map[string][]int{"rw1": {3012}}
	rb.mu.Unlock()
	hb.State()
	if got := hb.RemoteDevProxyPort(); got != port2 {
		t.Fatalf("reattached port = %d, want %d", got, port2)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	for _, hostHeader := range []string{
		fmt.Sprintf("fix.app.localhost:%d", port2),
		fmt.Sprintf("p8080.box.host.localhost:%d", port2),
	} {
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port2), nil)
		req.Host = hostHeader
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", hostHeader, err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || string(body) != "ok:"+hostHeader {
			t.Fatalf("%s after restart: %d %q", hostHeader, res.StatusCode, body)
		}
	}

	// Second standalone --host window when no local daemon runs falls back to a free port.
	t.Setenv("PITWALL_SOCKET", sockPath(t, "missing.sock"))
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fixedPort := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	cfg := config.Settings{DevProxy: config.DevProxySettings{Enabled: true, Port: fixedPort}}
	hb1, stopHB1 := newHostDevBackend(rb, "box", cfg)
	if hb1 == nil || hb1.RemoteDevProxyPort() != fixedPort {
		t.Fatalf("first standalone window port = %d, want %d", hb1.RemoteDevProxyPort(), fixedPort)
	}
	t.Cleanup(stopHB1)
	hb2, stopHB2 := newHostDevBackend(rb, "gpu", cfg)
	if hb2 == nil || hb2.RemoteDevProxyPort() == 0 || hb2.RemoteDevProxyPort() == fixedPort {
		t.Fatalf("second standalone window fallback port = %d (first=%d)", hb2.RemoteDevProxyPort(), fixedPort)
	}
	t.Cleanup(stopHB2)
}
