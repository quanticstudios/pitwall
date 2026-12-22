package gitstat

import (
	"context"
	"net/url"
	"strings"
)

// RemoteURL is the origin of the repo at root as an https URL with no user,
// password or .git suffix, the same for an ssh and an https clone of one
// repo, so a client can group clones across machines; "" without one.
func RemoteURL(ctx context.Context, root string) string {
	out, err := git(ctx, root, "config", "--get", "remote.origin.url")
	if err != nil {
		return ""
	}
	return canonicalRemote(strings.TrimSpace(out))
}

func canonicalRemote(raw string) string {
	if i := strings.Index(raw, "::"); i >= 0 && !strings.ContainsAny(raw[:i], "/[@") {
		return "" // git's <transport>::<address>, such as ext::
	}
	if !strings.Contains(raw, "://") {
		// scp-like: [user@]host:owner/repo
		host, path, ok := strings.Cut(raw[strings.Index(raw, "@")+1:], ":")
		if !ok || len(host) < 2 || strings.ContainsAny(host, `/\`) {
			return ""
		}
		raw = "ssh://" + host + "/" + strings.TrimPrefix(path, "/")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	switch u.Scheme {
	case "https", "http":
		// why: the scheme's own port, written out, names the same server.
		if p := u.Port(); p != "" && p != map[string]string{"https": "443", "http": "80"}[u.Scheme] {
			host += ":" + p
		}
	case "ssh", "git", "git+ssh": // an ssh port is no web port
	default:
		return ""
	}
	path := strings.TrimSuffix(strings.TrimRight(u.EscapedPath(), "/"), ".git")
	if strings.Trim(path, "/") == "" {
		return ""
	}
	return "https://" + host + path
}
