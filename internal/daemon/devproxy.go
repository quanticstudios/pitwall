package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func (d *Daemon) worktreeEnv(w model.Workspace) []string {
	env := portEnv(w.Ports)
	if u := w.DevURL(d.st.DevProxyPort); u != "" {
		env = append(env, "PITWALL_URL="+u)
	}
	return env
}

func (d *Daemon) devProxyLoop(ctx context.Context) {
	initial := d.devProxyStop
	watchListener(ctx, func() config.DevProxySettings { return d.o.DevProxy },
		func(s config.DevProxySettings) bool { return s.Enabled },
		func(config.DevProxySettings) func() {
			if initial != nil {
				stop := initial
				initial = nil
				return stop
			}
			return d.serveDevProxy()
		})
}

var devProxyFails = logs.Limiter{Every: time.Minute}

// ServeRemoteDevProxy starts a standalone loopback dev proxy for remote hosts,
// used by pitwall --host when no local daemon is serving one. It returns the
// bound port, a sync function to update remote routes, and a stop function.
func ServeRemoteDevProxy(cfg config.DevProxySettings, hosts []config.Host, dial func(ctx context.Context, host, ssh string, port int) (net.Conn, error)) (port int, syncFn func(proto.SyncRemoteDev), stop func()) {
	d := fromState(Options{
		DevProxy:   cfg,
		Hosts:      func() []config.Host { return hosts },
		DialRemote: dial,
		Save:       func(model.State) error { return nil },
	}, model.State{})
	stop = d.serveDevProxy()
	if stop == nil {
		return 0, nil, nil
	}
	d.mu.Lock()
	port = d.st.DevProxyPort
	d.mu.Unlock()
	return port, func(m proto.SyncRemoteDev) { d.syncRemoteDev(nil, m) }, stop
}

// serveDevProxy starts the loopback listener, retrying bind failures on the loop.
func (d *Daemon) serveDevProxy() func() {
	if !d.o.DevProxy.Enabled {
		return nil
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(d.o.DevProxy.Port)))
	if err != nil {
		if ok, _ := devProxyFails.Allow("listen", time.Now()); ok {
			log.Printf("dev proxy: %q", err)
		}
		return nil
	}
	dialRemote := d.o.DialRemote
	if dialRemote == nil {
		dialRemote = DialRemoteSSH
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if t, ok := ctx.Value(devTargetKey{}).(devTarget); ok && t.host != "" {
			return dialRemote(ctx, t.host, t.ssh, t.port)
		}
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		dialer := net.Dialer{Timeout: 2 * time.Second}
		c, err := dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
		if err != nil {
			return dialer.DialContext(ctx, network, net.JoinHostPort("::1", port))
		}
		return c, nil
	}}
	proxy := &httputil.ReverseProxy{Transport: transport, Rewrite: func(r *httputil.ProxyRequest) {
		t := r.In.Context().Value(devTargetKey{}).(devTarget)
		r.SetURL(&url.URL{Scheme: "http", Host: t.dialKey()})
		r.Out.Host = r.In.Host
		r.SetXForwarded()
	}}
	var mu sync.Mutex
	conns := map[net.Conn]bool{}
	handler := d.devHandler(proxy)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				mu.Lock()
				delete(conns, r.Context().Value(devConnKey{}).(net.Conn))
				mu.Unlock()
			}()
			handler.ServeHTTP(w, r)
		}),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, devConnKey{}, c)
		},
		ConnState: func(c net.Conn, state http.ConnState) {
			if state == http.StateHijacked {
				mu.Lock()
				conns[c] = true
				mu.Unlock()
			}
		}}
	d.mu.Lock()
	d.st.DevProxyPort = ln.Addr().(*net.TCPAddr).Port
	d.changed()
	d.mu.Unlock()
	go srv.Serve(ln)
	return sync.OnceFunc(func() {
		d.mu.Lock()
		d.st.DevProxyPort = 0
		d.changed()
		d.mu.Unlock()
		srv.Close()
		ln.Close() // Serve may not have registered the listener yet.
		mu.Lock()
		defer mu.Unlock()
		for c := range conns {
			c.Close() // Server.Close leaves WebSocket connections open.
		}
		transport.CloseIdleConnections()
	})
}

type devPortKey struct{}
type devTargetKey struct{}
type devConnKey struct{}

// devTarget is where one dev-proxy request forwards: a loopback port on this
// machine (host == "") or on a remote ssh host.
type devTarget struct {
	host string
	ssh  string
	port int
}

// dialKey gives http.Transport a separate connection pool per (host, ssh, port)
// so a local port and a remote host's same port never share pooled connections.
func (t devTarget) dialKey() string {
	if t.host == "" {
		return net.JoinHostPort("localhost", strconv.Itoa(t.port))
	}
	sum := sha256.Sum256([]byte(t.host + "\x00" + t.ssh))
	return net.JoinHostPort("r-"+hex.EncodeToString(sum[:8])+".invalid", strconv.Itoa(t.port))
}

type remoteDevState struct {
	hosts    map[string]*remoteHostDev
	inflight map[string]chan struct{}
}

type remoteHostDev struct {
	ssh         string
	tabs        []proto.RemoteDevTab
	serverPorts map[int]bool
	extraPorts  map[int]bool
	clients     map[*client]bool
	fetchedAt   time.Time
	gen         uint64
}

func (d *Daemon) syncRemoteDev(c *client, m proto.SyncRemoteDev) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.applyRemoteDevLocked(c, m)
}

func (d *Daemon) applyRemoteDevLocked(c *client, m proto.SyncRemoteDev) {
	if d.remoteDev.hosts == nil {
		d.remoteDev.hosts = map[string]*remoteHostDev{}
	}
	now := time.Now()
	for _, rh := range m.Hosts {
		if rh.Host == "" || rh.Host == "local" || strings.HasPrefix(rh.SSH, "-") {
			continue
		}
		entry := d.remoteDev.hosts[rh.Host]
		if entry == nil {
			entry = &remoteHostDev{
				serverPorts: map[int]bool{},
				extraPorts:  map[int]bool{},
				clients:     map[*client]bool{},
			}
			d.remoteDev.hosts[rh.Host] = entry
		}
		if rh.SSH != "" {
			entry.ssh = rh.SSH
		}
		if !m.Merge {
			entry.tabs = cloneRemoteTabs(rh.Tabs)
			entry.serverPorts = validPortSet(rh.Ports)
			if c != nil {
				entry.clients[c] = true
			}
			entry.fetchedAt = now
			entry.gen++
			continue
		}
		for _, tab := range cloneRemoteTabs(rh.Tabs) {
			upsertRemoteTab(&entry.tabs, tab)
		}
		for _, p := range rh.Ports {
			if p >= 1 && p <= 65535 {
				entry.extraPorts[p] = true
			}
		}
		entry.gen++
	}
}

func (d *Daemon) dropRemoteDevClient(c *client) {
	if c == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, entry := range d.remoteDev.hosts {
		delete(entry.clients, c)
	}
}

func cloneRemoteTabs(tabs []proto.RemoteDevTab) []proto.RemoteDevTab {
	if len(tabs) == 0 {
		return nil
	}
	out := make([]proto.RemoteDevTab, 0, len(tabs))
	for _, t := range tabs {
		t.DevHost = strings.ToLower(strings.TrimSpace(t.DevHost))
		t.Listening = slices.Clone(t.Listening)
		out = append(out, t)
	}
	return out
}

func upsertRemoteTab(tabs *[]proto.RemoteDevTab, tab proto.RemoteDevTab) {
	for i := range *tabs {
		if tab.ID != "" && (*tabs)[i].ID == tab.ID || tab.ID == "" && tab.DevHost != "" && (*tabs)[i].ID == "" && (*tabs)[i].DevHost == tab.DevHost {
			(*tabs)[i] = tab
			return
		}
	}
	*tabs = append(*tabs, tab)
}

func validPortSet(ports []int) map[int]bool {
	out := map[int]bool{}
	for _, p := range ports {
		if p >= 1 && p <= 65535 {
			out[p] = true
		}
	}
	return out
}

func (d *Daemon) resolveRemoteSSH(host, explicit string) string {
	if explicit != "" {
		if strings.HasPrefix(explicit, "-") {
			return ""
		}
		return explicit
	}
	var hosts []config.Host
	if d.o.Hosts != nil {
		hosts = d.o.Hosts()
	}
	dest := hostDestination(host, hosts)
	if strings.HasPrefix(dest, "-") {
		return ""
	}
	return dest
}

func parseHostPortLabel(host string) (hostLabel string, port int, ok bool) {
	prefix, cut := strings.CutSuffix(host, ".host.localhost")
	if !cut {
		return "", 0, false
	}
	portLabel, hLabel, cut := strings.Cut(prefix, ".")
	if !cut || hLabel == "" || strings.Contains(hLabel, ".") || !strings.HasPrefix(portLabel, "p") {
		return "", 0, false
	}
	digits := portLabel[1:]
	p, err := strconv.Atoi(digits)
	if err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != digits {
		return "", 0, false
	}
	return hLabel, p, true
}

func (d *Daemon) matchDevTargetLocked(host string) (target devTarget, matches int, names []string) {
	if hLabel, port, ok := parseHostPortLabel(host); ok {
		for _, tab := range d.st.Workspaces {
			if name := tab.DevHost(); name != "" {
				names = append(names, name)
			}
		}
		for _, hostName := range slices.Sorted(maps.Keys(d.remoteDev.hosts)) {
			entry := d.remoteDev.hosts[hostName]
			for _, tab := range entry.tabs {
				if tab.DevHost != "" {
					names = append(names, tab.DevHost)
				}
			}
			if model.HostDevLabel(hostName) != hLabel {
				continue
			}
			allowed := entry.extraPorts[port] || entry.serverPorts[port]
			if !allowed {
				for _, tab := range entry.tabs {
					if tab.Ports.First > 0 && port >= tab.Ports.First && port <= tab.Ports.Last {
						allowed = true
						break
					}
				}
			}
			if allowed {
				matches++
				target = devTarget{host: hostName, ssh: d.resolveRemoteSSH(hostName, entry.ssh), port: port}
			}
		}
		return target, matches, names
	}

	for _, tab := range d.st.Workspaces {
		name := tab.DevHost()
		if name == "" {
			continue
		}
		names = append(names, name)
		if host == name {
			matches++
			port := 0
			if open := d.st.Listening[tab.ID]; len(open) > 0 {
				port = open[0]
			}
			target = devTarget{port: port}
		} else if prefix, ok := strings.CutSuffix(host, "."+name); ok {
			n, err := strconv.Atoi(prefix)
			if err == nil && n >= 0 && n <= tab.Ports.Last-tab.Ports.First && strconv.Itoa(n) == prefix {
				matches++
				target = devTarget{port: tab.Ports.First + n}
			}
		}
	}
	for _, hostName := range slices.Sorted(maps.Keys(d.remoteDev.hosts)) {
		entry := d.remoteDev.hosts[hostName]
		for _, tab := range entry.tabs {
			name := tab.DevHost
			if name == "" {
				continue
			}
			names = append(names, name)
			if host == name {
				matches++
				port := 0
				if len(tab.Listening) > 0 {
					port = tab.Listening[0]
				}
				target = devTarget{host: hostName, ssh: d.resolveRemoteSSH(hostName, entry.ssh), port: port}
			} else if prefix, ok := strings.CutSuffix(host, "."+name); ok {
				n, err := strconv.Atoi(prefix)
				if err == nil && tab.Ports.First > 0 && n >= 0 && n <= tab.Ports.Last-tab.Ports.First && strconv.Itoa(n) == prefix {
					matches++
					target = devTarget{host: hostName, ssh: d.resolveRemoteSSH(hostName, entry.ssh), port: tab.Ports.First + n}
				}
			}
		}
	}
	return target, matches, names
}

func (d *Daemon) staleRemoteHostsLocked(host string, matched devTarget, matches int) []string {
	if d.o.FetchRemoteDev == nil {
		return nil
	}
	now := time.Now()
	need := func(name string) bool {
		if name == "" || name == "local" {
			return false
		}
		entry := d.remoteDev.hosts[name]
		if entry == nil {
			return true
		}
		return len(entry.clients) == 0 && now.Sub(entry.fetchedAt) >= portPoll
	}
	if matches == 1 {
		if matched.host != "" && need(matched.host) {
			return []string{matched.host}
		}
		return nil
	}
	filterLabel := ""
	if hLabel, _, ok := parseHostPortLabel(host); ok {
		filterLabel = hLabel
	}
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		if seen[name] || !need(name) {
			return
		}
		if filterLabel != "" && model.HostDevLabel(name) != filterLabel {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for name := range d.remoteDev.hosts {
		add(name)
	}
	for _, s := range d.st.Sessions {
		for _, r := range s.Remotes {
			add(r.Host)
		}
		for _, w := range s.Workers {
			if w.Lost == "" {
				add(w.Host)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (d *Daemon) refreshRemoteDev(ctx context.Context, hosts []string) {
	if len(hosts) == 0 || d.o.FetchRemoteDev == nil {
		return
	}
	var wg sync.WaitGroup
	for _, name := range hosts {
		wg.Go(func() { d.refreshOneRemoteDev(ctx, name) })
	}
	wg.Wait()
}

func (d *Daemon) refreshOneRemoteDev(ctx context.Context, name string) {
	d.mu.Lock()
	if d.remoteDev.inflight == nil {
		d.remoteDev.inflight = map[string]chan struct{}{}
	}
	if wait := d.remoteDev.inflight[name]; wait != nil {
		d.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
		}
		return
	}
	entry := d.remoteDev.hosts[name]
	if entry != nil && (len(entry.clients) > 0 || time.Since(entry.fetchedAt) < portPoll) {
		d.mu.Unlock()
		return
	}
	explicit := ""
	var startGen uint64
	if entry != nil {
		explicit = entry.ssh
		startGen = entry.gen
	}
	sshDest := d.resolveRemoteSSH(name, explicit)
	if sshDest == "" {
		d.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	d.remoteDev.inflight[name] = ch
	d.mu.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	got, err := d.o.FetchRemoteDev(fetchCtx, name, sshDest)
	cancel()

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.remoteDev.hosts == nil {
		d.remoteDev.hosts = map[string]*remoteHostDev{}
	}
	entry = d.remoteDev.hosts[name]
	if entry == nil {
		entry = &remoteHostDev{
			serverPorts: map[int]bool{},
			extraPorts:  map[int]bool{},
			clients:     map[*client]bool{},
		}
		d.remoteDev.hosts[name] = entry
	}
	// Discard stale fetch results if a window started streaming or a newer
	// update landed while FetchRemoteDev was in flight.
	if len(entry.clients) == 0 && entry.gen == startGen {
		if err == nil {
			if got.Host == "" {
				got.Host = name
			}
			if got.SSH == "" {
				got.SSH = sshDest
			}
			d.applyRemoteDevLocked(nil, proto.SyncRemoteDev{Hosts: []proto.RemoteDevHost{got}})
		} else {
			entry.fetchedAt = time.Now()
		}
	}
	delete(d.remoteDev.inflight, name)
	close(ch)
}

func (d *Daemon) devHandler(proxy http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(r.Host)
		if strings.Contains(host, ":") {
			var err error
			host, _, err = net.SplitHostPort(host)
			if err != nil {
				http.Error(w, "Expected a .localhost Host", http.StatusForbidden)
				return
			}
		}
		labels := strings.Split(host, ".")
		valid := len(labels) >= 2 && labels[len(labels)-1] == "localhost"
		for _, label := range labels {
			valid = valid && len(label) > 0 && len(label) <= 63 && label[0] != '-' && label[len(label)-1] != '-'
			for _, c := range label {
				valid = valid && (c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-')
			}
		}
		if !valid {
			http.Error(w, "Expected a .localhost Host", http.StatusForbidden)
			return
		}
		d.mu.Lock()
		proxyPort := d.st.DevProxyPort
		target, matches, names := d.matchDevTargetLocked(host)
		stale := d.staleRemoteHostsLocked(host, target, matches)
		d.mu.Unlock()
		if len(stale) > 0 {
			d.refreshRemoteDev(r.Context(), stale)
			d.mu.Lock()
			proxyPort = d.st.DevProxyPort
			target, matches, names = d.matchDevTargetLocked(host)
			d.mu.Unlock()
		}
		if matches > 1 {
			http.Error(w, "More than one tab has this name", http.StatusConflict)
			return
		}
		if matches == 0 {
			slices.Sort(names)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintln(w, "Unknown worktree. Known names:")
			for _, name := range slices.Compact(names) {
				fmt.Fprintln(w, name)
			}
			return
		}
		if target.port == 0 {
			http.Error(w, "No dev server is listening in this tab's port block", http.StatusServiceUnavailable)
			return
		}
		if target.host == "" && target.port == proxyPort {
			http.Error(w, "The target is the proxy's own port", http.StatusBadGateway)
			return
		}
		if target.host != "" && target.ssh == "" {
			http.Error(w, "Invalid ssh host destination", http.StatusBadGateway)
			return
		}
		ctx := context.WithValue(r.Context(), devPortKey{}, target.port)
		ctx = context.WithValue(ctx, devTargetKey{}, target)
		proxy.ServeHTTP(w, r.WithContext(ctx))
	})
}
