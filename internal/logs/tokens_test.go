package logs

import (
	"strings"
	"testing"
)

// FindTokens finds each known key in pasted text, names its kind and
// leaves the text around it.
func TestFindTokens(t *testing.T) {
	body := strings.Repeat("aB3dE6gH", 6) // 48 characters
	pem := "-----BEGIN PRIVATE" + " KEY-----\n" + strings.Repeat("MIIEvQIBADANBgkq", 4) + "\n-----END PRIVATE" + " KEY-----"
	for _, c := range []struct{ token, kind string }{
		{"sk-" + body, "API key"}, {"sk-ant-api03-" + body + "-x_" + body, "API key"}, {"sk-proj-" + body, "API key"},
		{"sk_live_" + body, "Stripe key"}, {"ghp_" + body[:36], "GitHub token"}, {"github_pat_" + body, "GitHub token"},
		{"glpat-" + body[:20], "GitLab token"}, {"xoxb-123456789012-" + body, "Slack token"}, {"AKIA" + "ABCDEFGHIJKLMNOP", "AWS access key"},
		{"AIza" + body[:35], "Google API key"}, {"npm_" + body[:36], "npm token"}, {"eyJ" + body + ".ey" + body + "." + body, "JSON web token"},
		{"ts_live_" + body, "API key"}, {"tskey-" + "auth-" + body, "Tailscale key"}, {"lin_api_" + body, "Linear key"}, {pem, "Private key"},
	} {
		for _, wrap := range [][2]string{{"", ""}, {"use ", " here"}, {"TOKEN=\"", "\"\nnext"}} {
			s := wrap[0] + c.token + wrap[1]
			got := FindTokens(s)
			if len(got) != 1 || got[0].Kind != c.kind || s[got[0].Start:got[0].End] != c.token {
				t.Errorf("FindTokens(%q) = %+v, want one %s", s, got, c.kind)
			}
		}
	}
	two := "a ghp_" + body[:36] + "\nb sk-" + body + "\nc"
	if got := FindTokens(two); len(got) != 2 || got[0].Kind != "GitHub token" || got[1].Kind != "API key" || got[0].End > got[1].Start {
		t.Errorf("two keys: %+v", got)
	}
}

// Ordinary pasted text holds no key: hashes, UUIDs, paths, package names
// and placeholders.
func TestFindTokensLeavesText(t *testing.T) {
	hash := strings.Repeat("0a1b2c3d", 5)
	for _, s := range []string{
		"", "plain words", hash, "commit " + hash, "task-" + hash, "ts-" + hash, "8c1f3a90-d2e4-47a1-9c55-0123456789ab",
		"sk-learn-examples", "sk-learn-examples-for-everyone-2024", "pip install sk-learn-contrib-examples", "risk-assessment-of-2024-projects",
		"/srv/app/sk-" + hash + "/main.go", "internal/ts-" + strings.Repeat("aB3", 9) + "/x", "ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", "sk_live_" + strings.Repeat("x", 24),
		`strings.HasPrefix(s, "-----BEGIN PRIVATE` + ` KEY-----") // then the rest of the file`, "eyJhbGciOi", "npm_config_registry", "PASSWORD=hunter2",
	} {
		if got := FindTokens(s); len(got) != 0 {
			t.Errorf("FindTokens(%q) = %+v, want none", s, got)
		}
	}
}
