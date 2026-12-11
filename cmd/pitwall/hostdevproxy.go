//go:build !nogui

package main

import (
	"errors"
	"net"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/app"
)

// hostDevBackend wraps a standalone pitwall --host backend so the window's
// remote dev tabs and clicked localhost links forward through a local dev
// proxy: either an already-running local daemon or an in-process proxy.
type hostDevBackend struct {
	*backend
	host string
	ssh  string
	cfg  config.Settings

	mu        sync.Mutex
	port      int
	attachGen uint64
	send      func(proto.SyncRemoteDev) error
	stop      func()
	closed    bool
	lastVer   uint64
	last      proto.RemoteDevHost
	synced    bool
	allowed   map[int]bool
}

var (
	_ app.DevProxier  = (*hostDevBackend)(nil)
	_ app.Snapshotter = (*hostDevBackend)(nil)
)

func newHostDevBackend(b *backend, host string, s config.Settings) (*hostDevBackend, func()) {
	if !s.DevProxy.Enabled {
		return nil, nil
	}
	hb := &hostDevBackend{
		backend: b,
		host:    host,
		ssh:     sshDestForHost(host, s.Hosts),
		cfg:     s,
		allowed: map[int]bool{},
	}
	if !hb.attachLocked() {
		return nil, nil
	}
	hb.syncState(b.State())
	return hb, hb.close
}

func (h *hostDevBackend) close() {
	h.mu.Lock()
	h.closed = true
	stop := h.stop
	h.stop, h.send, h.port = nil, nil, 0
	h.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// attachLocked connects to an already-running local daemon's dev proxy, else
// binds an in-process dev proxy on the configured port, falling back to an
// ephemeral loopback port when another standalone --host window holds it.
// Callers hold h.mu.
func (h *hostDevBackend) attachLocked() bool {
	if h.closed {
		return false
	}
	if port, send, stop := attachLocalDevProxy(); port > 0 {
		h.port, h.send, h.stop = port, send, stop
		h.attachGen++
		return true
	}
	if port, syncFn, stop := daemon.ServeRemoteDevProxy(h.cfg.DevProxy, h.cfg.Hosts, daemon.DialRemoteSSH); port > 0 {
		h.port, h.stop = port, stop
		h.send = func(m proto.SyncRemoteDev) error { syncFn(m); return nil }
		h.attachGen++
		return true
	}
	if h.cfg.DevProxy.Port != 0 {
		fallback := h.cfg.DevProxy
		fallback.Port = 0
		if port, syncFn, stop := daemon.ServeRemoteDevProxy(fallback, h.cfg.Hosts, daemon.DialRemoteSSH); port > 0 {
			h.port, h.stop = port, stop
			h.send = func(m proto.SyncRemoteDev) error { syncFn(m); return nil }
			h.attachGen++
			return true
		}
	}
	h.port, h.send, h.stop = 0, nil, nil
	return false
}

func attachLocalDevProxy() (port int, send func(proto.SyncRemoteDev) error, stop func()) {
	path, err := socketPath()
	if err != nil {
		return 0, nil, nil
	}
	nc, err := net.DialTimeout("unix", path, 500*time.Millisecond)
	if err != nil {
		return 0, nil, nil
	}
	conn, err := hello(nc, "cli")
	if err != nil {
		return 0, nil, nil
	}
	m, err := syncMsg(conn)
	if err != nil || m.Level < proto.RemoteDevProxyLevel || m.State.DevProxyPort == 0 {
		conn.Close()
		return 0, nil, nil
	}
	_ = conn.socket.SetDeadline(time.Time{})
	var mu sync.Mutex
	closed := false
	send = func(msg proto.SyncRemoteDev) error {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return errors.New("local dev proxy attachment closed")
		}
		_, err := syncMsg(conn, msg)
		return err
	}
	stop = func() {
		mu.Lock()
		closed = true
		mu.Unlock()
		conn.Close()
	}
	return m.State.DevProxyPort, send, stop
}

func (h *hostDevBackend) State() model.State {
	st := h.backend.State()
	h.syncState(st)
	return st
}

func (h *hostDevBackend) Snapshot() (model.State, []string) {
	st, hosts := h.backend.Snapshot()
	h.syncState(st)
	return st, hosts
}

func (h *hostDevBackend) syncState(st model.State) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	if h.send == nil {
		if !h.attachLocked() {
			h.mu.Unlock()
			return
		}
		h.synced = false
	}
	if h.synced && st.Version == h.lastVer {
		h.mu.Unlock()
		return
	}
	rh := remoteDevHostFromState(h.host, h.ssh, st)
	changed := !h.synced || !reflect.DeepEqual(rh, h.last)
	h.lastVer = st.Version
	if !changed {
		h.mu.Unlock()
		return
	}
	h.last, h.synced = rh, true
	send, gen := h.send, h.attachGen
	h.mu.Unlock()

	if err := send(proto.SyncRemoteDev{Hosts: []proto.RemoteDevHost{rh}}); err != nil {
		h.reattachAndResend(gen)
	}
}

func (h *hostDevBackend) reattachAndResend(failedGen uint64) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	var oldStop func()
	if h.attachGen == failedGen {
		oldStop = h.stop
		h.stop, h.send, h.port = nil, nil, 0
		h.attachGen++
	}
	h.mu.Unlock()
	if oldStop != nil {
		oldStop()
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	if h.send == nil && !h.attachLocked() {
		h.synced = false
		h.mu.Unlock()
		return
	}
	send := h.send
	snap := h.last
	var extra []int
	for p := range h.allowed {
		extra = append(extra, p)
	}
	slices.Sort(extra)
	host, ssh := h.host, h.ssh
	h.mu.Unlock()

	if send == nil {
		return
	}
	if snap.Host != "" {
		_ = send(proto.SyncRemoteDev{Hosts: []proto.RemoteDevHost{snap}})
	}
	if len(extra) > 0 {
		_ = send(proto.SyncRemoteDev{
			Merge: true,
			Hosts: []proto.RemoteDevHost{{Host: host, SSH: ssh, Ports: extra}},
		})
	}
}

func (h *hostDevBackend) RemoteDevProxyPort() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.port
}

func (h *hostDevBackend) AllowRemotePort(host string, port int) {
	if host == "" || port < 1 || port > 65535 {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	if host == h.host {
		h.allowed[port] = true
	}
	if h.send == nil {
		h.attachLocked()
	}
	send, gen := h.send, h.attachGen
	ssh := h.ssh
	if host != h.host {
		ssh = ""
	}
	h.mu.Unlock()
	if send == nil {
		return
	}
	msg := proto.SyncRemoteDev{
		Merge: true,
		Hosts: []proto.RemoteDevHost{{Host: host, SSH: ssh, Ports: []int{port}}},
	}
	if err := send(msg); err != nil {
		h.reattachAndResend(gen)
	}
}
