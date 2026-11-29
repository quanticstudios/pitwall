package app

import (
	"cmp"
	"net"
	neturl "net/url"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
)

// DevProxier is optionally implemented by a Backend that forwards remote tabs'
// dev servers through a local dev proxy.
type DevProxier interface {
	// RemoteDevProxyPort is the local dev proxy port serving remote tabs, or 0
	// when remote forwarding is unavailable.
	RemoteDevProxyPort() int
	// AllowRemotePort registers port on host for direct dev-proxy forwarding.
	AllowRemotePort(host string, port int)
}

func (u *ui) remoteDevProxyPort() int {
	if dp, ok := u.b.(DevProxier); ok {
		return dp.RemoteDevProxyPort()
	}
	return 0
}

func (u *ui) openTabLink(st *model.State, wsID, raw string) {
	openLink(u.prepareRemoteURL(st, wsID, "", raw))
}

func (u *ui) openPaneLink(st *model.State, paneID, raw string) {
	wsID := ""
	if p := findPane(st, paneID); p != nil {
		wsID = p.WorkspaceID
	}
	openLink(u.prepareRemoteURL(st, wsID, paneID, raw))
}

func (u *ui) openChatLink(st *model.State, chatID, raw string) {
	wsID := ""
	if c := findChat(st, chatID); c != nil {
		wsID = c.WorkspaceID
	} else if p := findPane(st, chatID); p != nil {
		wsID = p.WorkspaceID
	}
	openLink(u.prepareRemoteURL(st, wsID, chatID, raw))
}

// prepareRemoteURL rewrites an HTTP localhost link from a remote tab so it
// opens through the local dev proxy's ssh forward. Links from local tabs,
// non-HTTP links, and external URLs pass through unchanged.
func (u *ui) prepareRemoteURL(st *model.State, wsID, itemID, raw string) string {
	host := cmp.Or(u.hostOf(wsID), u.hostOf(itemID))
	if host == "" {
		return raw
	}
	proxyPort := u.remoteDevProxyPort()
	if proxyPort == 0 {
		return raw
	}
	parsed, err := neturl.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "http") || parsed.Host == "" {
		return raw
	}
	ws := findWorkspace(st, wsID)
	h := strings.ToLower(parsed.Hostname())

	// A remote worker's own PITWALL_URL (folder.repo.localhost or n.folder.repo.localhost)
	// points at the local dev proxy's port instead of the remote daemon's port.
	// In standalone --host mode (Host != ""), st.Workspaces does not include
	// local tabs, so fall back to the host-pinned route to avoid unseen 409s.
	if ws != nil {
		if devHost := ws.DevHost(); devHost != "" && (h == devHost || strings.HasSuffix(h, "."+devHost)) {
			if Host == "" && uniqueDevHost(st, devHost) {
				parsed.Host = net.JoinHostPort(h, strconv.Itoa(proxyPort))
				return parsed.String()
			}
			if prefix, ok := strings.CutSuffix(h, "."+devHost); ok {
				if n, err := strconv.Atoi(prefix); err == nil && ws.Ports.First > 0 && n >= 0 && n <= ws.Ports.Last-ws.Ports.First && strconv.Itoa(n) == prefix {
					return u.directRemoteURL(host, ws.Ports.First+n, proxyPort, parsed)
				}
			}
			if open := st.Listening[ws.ID]; len(open) > 0 {
				return u.directRemoteURL(host, open[0], proxyPort, parsed)
			}
		}
	}

	if !isLoopbackLinkHost(h) {
		return raw
	}
	port := 80
	if ps := parsed.Port(); ps != "" {
		p, err := strconv.Atoi(ps)
		if err != nil || p < 1 || p > 65535 {
			return raw
		}
		port = p
	}
	// Pin explicit localhost:<port> links to that exact host and port: in
	// multi-host mode a unique worktree port uses <n>.<folder>.<repo>.localhost
	// so it never drifts if Listening[0] changes; in standalone --host mode or
	// on collision / out-of-block ports, use p<port>.<host>.host.localhost.
	if Host == "" && ws != nil && ws.Ports.First > 0 && port >= ws.Ports.First && port <= ws.Ports.Last {
		if devHost := ws.DevHost(); devHost != "" && uniqueDevHost(st, devHost) {
			targetHost := strconv.Itoa(port-ws.Ports.First) + "." + devHost
			parsed.Host = net.JoinHostPort(targetHost, strconv.Itoa(proxyPort))
			return parsed.String()
		}
	}
	return u.directRemoteURL(host, port, proxyPort, parsed)
}

func (u *ui) directRemoteURL(host string, port, proxyPort int, parsed *neturl.URL) string {
	targetHost := model.HostPortDevHost(host, port)
	if targetHost == "" {
		return parsed.String()
	}
	if dp, ok := u.b.(DevProxier); ok {
		dp.AllowRemotePort(host, port)
	}
	parsed.Host = net.JoinHostPort(targetHost, strconv.Itoa(proxyPort))
	return parsed.String()
}

func isLoopbackLinkHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0", "::":
		return true
	}
	return false
}

func uniqueDevHost(st *model.State, devHost string) bool {
	if st == nil || devHost == "" {
		return false
	}
	n := 0
	for _, w := range st.Workspaces {
		if w.DevHost() == devHost {
			n++
			if n > 1 {
				return false
			}
		}
	}
	return n == 1
}
