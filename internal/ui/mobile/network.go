package mobile

import (
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/phone"
)

type networkState struct{ known, connected, vpn bool }

const tailscaleOff = "Tailscale is off on this phone"

func (a *App) networkChanged(connected, vpn bool) {
	old := a.network
	a.network = networkState{true, connected, vpn}
	for _, l := range a.links {
		if !old.known && (l.online || connected && l.offline == "") {
			continue
		}
		if l.online && connected && old.vpn == vpn {
			if l.conn != nil {
				l.conn.CheckNetwork()
			}
			continue
		}
		l.disconnected(a.network, nil, time.Time{})
		if l.conn != nil {
			l.conn.Retry()
		}
	}
}

func (l *link) disconnected(n networkState, err error, retry time.Time) {
	if l.online || l.since.IsZero() {
		l.since = time.Now()
		l.quietUntil = l.since.Add(resumeGrace)
	}
	l.online, l.retryAt = false, retry
	if reason := connectionReason(n, l.m.Server, err); reason != l.offline {
		l.offline = reason
		l.record("Offline. " + reason)
	}
}

// Only fixed descriptions go into the clipboard log. An HTTP error can
// contain arbitrary text from the computer.
func connectionReason(n networkState, server string, err error) string {
	u, _ := url.Parse(server)
	var host string
	if u != nil {
		host = strings.ToLower(u.Hostname())
	}
	addr, _ := netip.ParseAddr(host)
	tail := strings.HasSuffix(host, ".ts.net") || netip.MustParsePrefix("100.64.0.0/10").Contains(addr) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(addr)
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var trust *phone.UntrustedError
	switch {
	case n.known && !n.connected:
		return "this phone has no network"
	case n.known && !n.vpn && tail:
		return tailscaleOff
	case err == nil:
		return "network changed"
	case errors.Is(err, phone.ErrPinChanged):
		return phone.ErrPinChanged.Error()
	case errors.As(err, &cert) || errors.As(err, &trust):
		return "check the computer's TLS certificate"
	case errors.Is(err, syscall.ECONNREFUSED):
		return phone.ErrNoResponse.Error()
	case errors.As(err, &op) && op.Op == "dial":
		return "this phone cannot reach the computer"
	default:
		return phone.ErrNoResponse.Error()
	}
}

func (l *link) record(line string) {
	if len(l.history) == 32 {
		l.history = l.history[1:]
	}
	l.history = append(l.history, time.Now().Format("15:04:05")+" "+line)
}

func (l *link) retryLabel() string {
	if l.offline == tailscaleOff {
		return "Open Tailscale"
	}
	return "Retry"
}

func (a *App) retry(l *link) {
	if l.offline == tailscaleOff {
		if openURL("tailscale:") != nil {
			a.showToast(time.Now(), "Could not open Tailscale.")
		}
		return
	}
	l.conn.Retry()
}
