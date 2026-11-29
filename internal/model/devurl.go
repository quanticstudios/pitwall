package model

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strconv"
	"strings"
)

// DevHost is the worktree's folder.repo.localhost name, or empty without ports.
func (w Workspace) DevHost() string {
	if w.Ports.First == 0 || w.WorktreeRoot == "" || w.Path == "" {
		return ""
	}
	return dnsLabel(filepath.Base(w.Path)) + "." + dnsLabel(filepath.Base(w.WorktreeRoot)) + ".localhost"
}

// DevURL is the worktree's URL on proxyPort, or empty when the proxy is off.
func (w Workspace) DevURL(proxyPort int) string {
	if host := w.DevHost(); proxyPort > 0 && host != "" {
		return "http://" + host + ":" + strconv.Itoa(proxyPort)
	}
	return ""
}

// HostDevLabel is host formatted as a lowercase DNS label for dev-proxy URLs,
// or empty when host is empty. Clean lowercase labels such as "box" stay as
// written; names that lose characters during sanitization (such as "dev.box"
// or "me@box") get a short hash suffix so distinct hosts do not collide.
func HostDevLabel(host string) string {
	if host == "" {
		return ""
	}
	label := dnsLabel(host)
	if label == host {
		return label
	}
	sum := sha256.Sum256([]byte(host))
	suffix := "-" + hex.EncodeToString(sum[:4])
	if len(label) > 63-len(suffix) {
		label = strings.TrimRight(label[:63-len(suffix)], "-")
	}
	if label == "" {
		label = "host"
	}
	return label + suffix
}

// HostPortDevHost is the direct dev-proxy hostname for port on a remote host:
// p<port>.<host>.host.localhost. It is empty when host is empty or port is not
// a valid TCP port.
func HostPortDevHost(host string, port int) string {
	if host == "" || port < 1 || port > 65535 {
		return ""
	}
	return "p" + strconv.Itoa(port) + "." + HostDevLabel(host) + ".host.localhost"
}

// HostPortDevURL is the direct dev-proxy URL for port on a remote host through
// proxyPort, or empty when the proxy is off or host or port is invalid.
func HostPortDevURL(host string, port, proxyPort int) string {
	if name := HostPortDevHost(host, port); proxyPort > 0 && name != "" {
		return "http://" + name + ":" + strconv.Itoa(proxyPort)
	}
	return ""
}

func dnsLabel(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
		if b.Len() == 63 {
			break
		}
	}
	if label := strings.TrimRight(b.String(), "-"); label != "" {
		return label
	}
	return "worktree"
}
