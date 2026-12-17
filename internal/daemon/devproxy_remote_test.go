package daemon

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func TestDevRemoteRouting(t *testing.T) {
	d := &Daemon{
		o: Options{
			Hosts: func() []config.Host {
				return []config.Host{
					{Name: "box", SSH: "me@box.example"},
					{Name: "bad", SSH: "-oProxyCommand=evil"},
				}
			},
		},
		st: model.State{
			Workspaces:   []model.Workspace{devTab()},
			Listening:    map[string][]int{"w": {3012}},
			DevProxyPort: 7778,
		},
	}
	// Remote worktree tab on box, scanned server on 5173, clicked port on 8080.
	d.syncRemoteDev(nil, proto.SyncRemoteDev{
		Hosts: []proto.RemoteDevHost{{
			Host: "box",
			Tabs: []proto.RemoteDevTab{{
				ID:        "rw",
				DevHost:   "remote-fix.web-app.localhost",
				Ports:     model.PortBlock{First: 3010, Last: 3019},
				Listening: []int{3014, 3018},
			}},
			Ports: []int{5173},
		}},
	})
	d.syncRemoteDev(nil, proto.SyncRemoteDev{
		Merge: true,
		Hosts: []proto.RemoteDevHost{{
			Host:  "box",
			Ports: []int{8080},
		}},
	})
	// A subsequent full sync replaces scanned ports but preserves merged/clicked ports.
	d.syncRemoteDev(nil, proto.SyncRemoteDev{
		Hosts: []proto.RemoteDevHost{{
			Host: "box",
			Tabs: []proto.RemoteDevTab{{
				ID:        "rw",
				DevHost:   "remote-fix.web-app.localhost",
				Ports:     model.PortBlock{First: 3010, Last: 3019},
				Listening: []int{3014, 3018},
			}},
			Ports: []int{5174},
		}},
	})

	h := d.devHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tgt := r.Context().Value(devTargetKey{}).(devTarget)
		fmt.Fprintf(w, "%s|%s|%d", tgt.host, tgt.ssh, tgt.port)
	}))
	for _, tc := range []struct {
		host   string
		status int
		body   string
	}{
		{"fix-login.web-app.localhost:7778", 200, "||3012"},
		{"remote-fix.web-app.localhost:7778", 200, "box|me@box.example|3014"},
		{"REMOTE-FIX.WEB-APP.LOCALHOST:7778", 200, "box|me@box.example|3014"},
		{"0.remote-fix.web-app.localhost:7778", 200, "box|me@box.example|3010"},
		{"9.remote-fix.web-app.localhost", 200, "box|me@box.example|3019"},
		{"10.remote-fix.web-app.localhost", 404, "remote-fix.web-app.localhost"},
		{"p3015.box.host.localhost:7778", 200, "box|me@box.example|3015"},
		{"p5174.box.host.localhost:7778", 200, "box|me@box.example|5174"},
		{"p5173.box.host.localhost:7778", 404, "Known names"},             // replaced by second full sync
		{"p8080.box.host.localhost:7778", 200, "box|me@box.example|8080"}, // clicked port kept
		{"p22.box.host.localhost:7778", 404, "Known names"},               // unallowed port refused
		{"p0.box.host.localhost:7778", 404, "Known names"},                // invalid port
		{"p08080.box.host.localhost:7778", 404, "Known names"},
		{"missing.repo.localhost", 404, "remote-fix.web-app.localhost"},
	} {
		r := httptest.NewRequest("GET", "http://proxy/", nil)
		r.Host = tc.host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%s: got %d %q, want %d containing %q", tc.host, w.Code, w.Body.String(), tc.status, tc.body)
		}
	}

	// Remote port equal to local DevProxyPort is allowed (not a local self-loop).
	d.syncRemoteDev(nil, proto.SyncRemoteDev{
		Merge: true,
		Hosts: []proto.RemoteDevHost{{Host: "box", Ports: []int{7778}}},
	})
	r := httptest.NewRequest("GET", "http://p7778.box.host.localhost:7778/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "box|me@box.example|7778" {
		t.Fatalf("remote port == proxyPort: %d %q", w.Code, w.Body.String())
	}

	// Cross-machine name collision returns 409 Conflict.
	d.syncRemoteDev(nil, proto.SyncRemoteDev{
		Merge: true,
		Hosts: []proto.RemoteDevHost{{
			Host: "box",
			Tabs: []proto.RemoteDevTab{{
				ID:        "dup",
				DevHost:   "fix-login.web-app.localhost",
				Ports:     model.PortBlock{First: 3020, Last: 3029},
				Listening: []int{3020},
			}},
		}},
	})
	r = httptest.NewRequest("GET", "http://fix-login.web-app.localhost:7778/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("local+remote collision: got %d, want 409", w.Code)
	}

	// Remote tab with no open ports returns 503.
	d.syncRemoteDev(nil, proto.SyncRemoteDev{
		Hosts: []proto.RemoteDevHost{{
			Host: "box",
			Tabs: []proto.RemoteDevTab{{
				ID:      "quiet",
				DevHost: "quiet.web-app.localhost",
				Ports:   model.PortBlock{First: 3030, Last: 3039},
			}},
		}},
	})
	r = httptest.NewRequest("GET", "http://quiet.web-app.localhost:7778/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no open remote port: got %d, want 503", w.Code)
	}

	// Invalid ssh destination starting with '-' is rejected with 502.
	d.syncRemoteDev(nil, proto.SyncRemoteDev{
		Hosts: []proto.RemoteDevHost{{
			Host:  "bad",
			Ports: []int{4000},
		}},
	})
	r = httptest.NewRequest("GET", "http://p4000.bad.host.localhost:7778/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("invalid ssh dest: got %d, want 502", w.Code)
	}
}

func TestDevProxyRemoteForwardAndPoolIsolation(t *testing.T) {
	t.Parallel()
	// Local server on port P, remote server on a separate listener dialed only
	// through DialRemote even though the remote tab claims the exact same port P.
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "local:%s:%s", r.Host, r.URL.RequestURI())
	}))
	defer localSrv.Close()
	_, lpStr, _ := net.SplitHostPort(strings.TrimPrefix(localSrv.URL, "http://"))
	samePort, _ := strconv.Atoi(lpStr)

	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "websocket" {
			c, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(5 * time.Second))
			fmt.Fprint(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n")
			rw.Flush()
			frame := make([]byte, 8)
			if _, err := io.ReadFull(rw, frame); err != nil {
				return
			}
			rw.Write([]byte{0x81, 2, 'r', 'm'})
			rw.Flush()
			io.Copy(io.Discard, rw)
			return
		}
		fmt.Fprintf(w, "remote:%s:%s", r.Host, r.URL.RequestURI())
	}))
	defer remoteSrv.Close()
	remoteAddr := strings.TrimPrefix(remoteSrv.URL, "http://")

	var mu sync.Mutex
	var dialed []string
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.DevProxy = config.DevProxySettings{Enabled: true, Port: 0}
	o.DialRemote = func(ctx context.Context, host, ssh string, port int) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, fmt.Sprintf("%s|%s|%d", host, ssh, port))
		mu.Unlock()
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", remoteAddr)
	}
	d := newDaemon(t, o)
	proxyPort := d.state().DevProxyPort
	if proxyPort == 0 {
		t.Fatal("proxy did not bind")
	}
	t.Cleanup(d.devProxyStop)

	localTab := devTab()
	localTab.Path = "/srv/web-app/.worktrees/local-tab"
	localTab.Ports = model.PortBlock{First: samePort, Last: samePort}
	d.mu.Lock()
	d.st.Workspaces = []model.Workspace{localTab}
	d.st.Listening = map[string][]int{localTab.ID: {samePort}}
	d.mu.Unlock()
	d.syncRemoteDev(nil, proto.SyncRemoteDev{
		Hosts: []proto.RemoteDevHost{{
			Host: "box",
			SSH:  "me@box",
			Tabs: []proto.RemoteDevTab{{
				ID:        "rw",
				DevHost:   "remote-tab.web-app.localhost",
				Ports:     model.PortBlock{First: samePort, Last: samePort},
				Listening: []int{samePort},
			}},
		}},
	})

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
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			t.Fatalf("%s: status %d %q", hostHeader, res.StatusCode, body)
		}
		return string(body)
	}

	// Hit local, then remote, then local again on the exact same port number.
	if got := get("local-tab.web-app.localhost:"+strconv.Itoa(proxyPort), "/a"); got != "local:local-tab.web-app.localhost:"+strconv.Itoa(proxyPort)+":/a" {
		t.Fatalf("local got %q", got)
	}
	if got := get("remote-tab.web-app.localhost:"+strconv.Itoa(proxyPort), "/b?x=1"); got != "remote:remote-tab.web-app.localhost:"+strconv.Itoa(proxyPort)+":/b?x=1" {
		t.Fatalf("remote got %q", got)
	}
	if got := get("local-tab.web-app.localhost:"+strconv.Itoa(proxyPort), "/c"); got != "local:local-tab.web-app.localhost:"+strconv.Itoa(proxyPort)+":/c" {
		t.Fatalf("local second hit got %q", got)
	}

	mu.Lock()
	wantDial := fmt.Sprintf("box|me@box|%d", samePort)
	if len(dialed) == 0 || dialed[0] != wantDial {
		t.Fatalf("dialed %v, want %q", dialed, wantDial)
	}
	mu.Unlock()

	// WebSocket upgrade also flows over DialRemote and closes on proxy stop.
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(proxyPort)), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(c, "GET /hmr HTTP/1.1\r\nHost: remote-tab.web-app.localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil || res.StatusCode != 101 {
		t.Fatalf("ws upgrade: %v %v", res, err)
	}
	c.Write([]byte{0x81, 0x82, 1, 2, 3, 4, 'o' ^ 1, 'k' ^ 2})
	frame := make([]byte, 4)
	if _, err := io.ReadFull(br, frame); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(frame, []byte{0x81, 2, 'r', 'm'}) {
		t.Fatalf("ws reply %x", frame)
	}
	d.devProxyStop()
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("remote ws survived shutdown: %v", err)
	}
}

func TestDevProxyLazyFetchRemote(t *testing.T) {
	prevPoll := portPoll
	portPoll = 50 * time.Millisecond
	t.Cleanup(func() { portPoll = prevPoll })

	var calls atomic.Int32
	var mu sync.Mutex
	remotePort := 3012
	remoteOpen := true
	block := make(chan struct{})
	d := &Daemon{
		o: Options{
			Hosts: func() []config.Host { return []config.Host{{Name: "box", SSH: "me@box"}} },
			FetchRemoteDev: func(ctx context.Context, host, ssh string) (proto.RemoteDevHost, error) {
				calls.Add(1)
				<-block
				mu.Lock()
				open, port := remoteOpen, remotePort
				mu.Unlock()
				if !open {
					return proto.RemoteDevHost{Host: host, SSH: ssh}, nil
				}
				return proto.RemoteDevHost{
					Host: host,
					SSH:  ssh,
					Tabs: []proto.RemoteDevTab{{
						ID:        "rw",
						DevHost:   "fix-login.web-app.localhost",
						Ports:     model.PortBlock{First: 3010, Last: 3019},
						Listening: []int{port},
					}},
				}, nil
			},
		},
		st: model.State{
			Sessions: []model.Session{{
				ID:      "s1",
				Remotes: []model.RemoteSession{{Host: "box", Session: "rs1"}},
			}},
		},
	}
	h := d.devHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tgt := r.Context().Value(devTargetKey{}).(devTarget)
		fmt.Fprintf(w, "%s:%d", tgt.host, tgt.port)
	}))

	// Concurrent misses coalesce into a single FetchRemoteDev call.
	var wg sync.WaitGroup
	results := make([]string, 3)
	for i := range results {
		wg.Go(func() {
			r := httptest.NewRequest("GET", "http://fix-login.web-app.localhost:7778/", nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			results[i] = fmt.Sprintf("%d:%s", w.Code, w.Body.String())
		})
	}
	time.Sleep(15 * time.Millisecond)
	close(block)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("FetchRemoteDev called %d times, want 1", got)
	}
	for i, res := range results {
		if res != "200:box:3012" {
			t.Fatalf("req %d: %q", i, res)
		}
	}

	// After portPoll elapses with no streaming window, a cached hit refreshes so
	// port changes and closed worktrees do not stay stale.
	mu.Lock()
	remotePort = 3015
	mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	r := httptest.NewRequest("GET", "http://fix-login.web-app.localhost:7778/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "box:3015" || calls.Load() != 2 {
		t.Fatalf("refreshed hit after port change: code %d body %q calls %d", w.Code, w.Body.String(), calls.Load())
	}

	mu.Lock()
	remoteOpen = false
	mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	r = httptest.NewRequest("GET", "http://fix-login.web-app.localhost:7778/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 404 || calls.Load() != 3 {
		t.Fatalf("refreshed hit after worktree close: code %d calls %d", w.Code, calls.Load())
	}

	mu.Lock()
	remoteOpen = true
	remotePort = 3012
	mu.Unlock()

	// While a live GUI client streams box, misses do not call FetchRemoteDev.
	fakeClient := &client{}
	d.syncRemoteDev(fakeClient, proto.SyncRemoteDev{
		Hosts: []proto.RemoteDevHost{{Host: "box", SSH: "me@box"}},
	})
	time.Sleep(60 * time.Millisecond)
	r = httptest.NewRequest("GET", "http://fix-login.web-app.localhost:7778/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 404 || calls.Load() != 3 {
		t.Fatalf("with live client: code %d, calls %d", w.Code, calls.Load())
	}

	// Once the client disconnects and portPoll passes, lazy fetch runs again.
	d.dropRemoteDevClient(fakeClient)
	time.Sleep(60 * time.Millisecond)
	r = httptest.NewRequest("GET", "http://fix-login.web-app.localhost:7778/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "box:3012" || calls.Load() != 4 {
		t.Fatalf("after client disconnect: code %d body %q calls %d", w.Code, w.Body.String(), calls.Load())
	}
}

func TestDevProxyLazyFetchDoesNotOverwriteWindow(t *testing.T) {
	prevPoll := portPoll
	portPoll = 10 * time.Millisecond
	t.Cleanup(func() { portPoll = prevPoll })

	started := make(chan struct{})
	release := make(chan struct{})
	d := &Daemon{
		o: Options{
			Hosts: func() []config.Host { return []config.Host{{Name: "box", SSH: "me@box"}} },
			FetchRemoteDev: func(ctx context.Context, host, ssh string) (proto.RemoteDevHost, error) {
				close(started)
				<-release
				return proto.RemoteDevHost{
					Host: host,
					SSH:  ssh,
					Tabs: []proto.RemoteDevTab{{
						ID:        "rw",
						DevHost:   "fix-login.web-app.localhost",
						Ports:     model.PortBlock{First: 3010, Last: 3019},
						Listening: []int{3010}, // stale snapshot
					}},
				}, nil
			},
		},
		st: model.State{
			Sessions: []model.Session{{
				ID:      "s1",
				Remotes: []model.RemoteSession{{Host: "box", Session: "rs1"}},
			}},
		},
	}
	h := d.devHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tgt := r.Context().Value(devTargetKey{}).(devTarget)
		fmt.Fprintf(w, "%s:%d", tgt.host, tgt.port)
	}))

	done := make(chan struct{})
	go func() {
		defer close(done)
		r := httptest.NewRequest("GET", "http://fix-login.web-app.localhost:7778/", nil)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	<-started

	// A live window connects and publishes a newer snapshot while fetch is in flight.
	liveClient := &client{}
	d.syncRemoteDev(liveClient, proto.SyncRemoteDev{
		Hosts: []proto.RemoteDevHost{{
			Host: "box",
			SSH:  "me@box",
			Tabs: []proto.RemoteDevTab{{
				ID:        "rw",
				DevHost:   "fix-login.web-app.localhost",
				Ports:     model.PortBlock{First: 3010, Last: 3019},
				Listening: []int{3017},
			}},
		}},
	})
	close(release)
	<-done

	r := httptest.NewRequest("GET", "http://fix-login.web-app.localhost:7778/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "box:3017" {
		t.Fatalf("stale fetch overwrote newer window snapshot: %d %q", w.Code, w.Body.String())
	}
}

// TestHelperSSHStdio acts as a fake `ssh -W localhost:<port>` binary when
// invoked by TestDialRemoteSSHArgsAndStdio. It relays stdin/stdout to the test
// HTTP server address in PITWALL_TEST_SSH_TARGET.
func TestHelperSSHStdio(t *testing.T) {
	target := os.Getenv("PITWALL_TEST_SSH_TARGET")
	if target == "" {
		return
	}
	c, err := net.DialTimeout("tcp", target, 2*time.Second)
	if err != nil {
		os.Exit(255)
	}
	defer c.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(c, os.Stdin)
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(os.Stdout, c)
		done <- struct{}{}
	}()
	<-done
	<-done
	os.Exit(0)
}

func TestDialRemoteSSHArgsAndStdio(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake ssh is unix-only")
	}
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "via-ssh:%s:%s", r.Host, r.URL.RequestURI())
	}))
	defer remoteSrv.Close()
	remoteAddr := strings.TrimPrefix(remoteSrv.URL, "http://")

	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	run := filepath.Join(dir, "run")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(dir, "ssh.log")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" >'%s'\nPITWALL_TEST_SSH_TARGET='%s' GORACE='atexit_sleep_ms=0' exec '%s' -test.run='^TestHelperSSHStdio$'\n",
		logFile, remoteAddr, os.Args[0])
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("XDG_RUNTIME_DIR", run)

	port, syncFn, stop := ServeRemoteDevProxy(
		config.DevProxySettings{Enabled: true, Port: 0},
		[]config.Host{{Name: "box", SSH: "me@box.example"}},
		DialRemoteSSH,
	)
	if port == 0 {
		t.Fatal("ServeRemoteDevProxy did not bind")
	}
	defer stop()
	syncFn(proto.SyncRemoteDev{
		Hosts: []proto.RemoteDevHost{{
			Host: "box",
			Tabs: []proto.RemoteDevTab{{
				ID:        "rw",
				DevHost:   "fix-login.web-app.localhost",
				Ports:     model.PortBlock{First: 3010, Last: 3019},
				Listening: []int{3012},
			}},
		}},
	})

	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/check?ok=1", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = fmt.Sprintf("fix-login.web-app.localhost:%d", port)
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != fmt.Sprintf("via-ssh:fix-login.web-app.localhost:%d:/check?ok=1", port) {
		t.Fatalf("HTTP %d %q", res.StatusCode, body)
	}

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := []string{
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=" + filepath.Join(run, "pitwall", "ssh-%C"),
		"-o", "ControlPersist=10m",
		"-o", "StreamLocalBindUnlink=yes",
		"-o", "ServerAliveInterval=15",
		"-o", "ConnectTimeout=10",
		"-o", "BatchMode=yes",
		"-W", "localhost:3012",
		"--", "me@box.example",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("ssh args:\n got %q\nwant %q", args, want)
	}
	if slices.Contains(args, "-L") || slices.Contains(args, "-R") {
		t.Fatalf("ssh opened a listener flag: %q", args)
	}
}
