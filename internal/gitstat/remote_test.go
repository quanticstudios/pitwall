package gitstat

import "testing"

func TestCanonicalRemote(t *testing.T) {
	parallel(t)
	for in, want := range map[string]string{
		"git@github.com:Owner/Repo.git":             "https://github.com/Owner/Repo",
		"ssh://git@GitHub.com:22/owner/repo.git":    "https://github.com/owner/repo",
		"https://tok:x@github.com/owner/repo.git/":  "https://github.com/owner/repo",
		"https://gitlab.example:8443/g/sub/r?x#y":   "https://gitlab.example:8443/g/sub/r",
		"https://GitHub.com:443/owner/repo.git":     "https://github.com/owner/repo",
		"http://example.com:80/owner/repo":          "https://example.com/owner/repo",
		"https://[2001:db8::1]:443/owner/repo":      "https://[2001:db8::1]/owner/repo",
		"git://example.com/r":                       "https://example.com/r",
		"/srv/git/repo.git":                         "",
		"file:///srv/git/repo.git":                  "",
		"ext::sh -c x":                              "",
		"https://github.com/":                       "",
		"github.com-work:owner/repo.git":            "https://github.com-work/owner/repo",
		"C:\\repos\\x":                              "",
		"ssh://git@[2001:db8::1]:2222/owner/r.git":  "https://[2001:db8::1]/owner/r",
		"https://[2001:db8::1]:8443/owner/repo.git": "https://[2001:db8::1]:8443/owner/repo",
	} {
		if got := canonicalRemote(in); got != want {
			t.Errorf("canonicalRemote(%q) = %q, want %q", in, got, want)
		}
	}
}
