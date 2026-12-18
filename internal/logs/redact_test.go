package logs

import (
	"strings"
	"testing"
)

// TestRedact removes each secret shape from text an agent or a program wrote.
func TestRedact(t *testing.T) {
	// Check tokens alone so a nearby header or assignment cannot hide a missed match.
	for _, token := range []string{
		"sk-" + strings.Repeat("a", 16), "pk-live-" + strings.Repeat("a", 16), "rk-test-" + strings.Repeat("a", 16),
		"sk_live_" + strings.Repeat("a", 16), "pk_test_" + strings.Repeat("a", 16), "rk_live_" + strings.Repeat("a", 16),
		"ghp_" + strings.Repeat("a", 20), "gho_" + strings.Repeat("a", 20), "ghu_" + strings.Repeat("a", 20),
		"ghs_" + strings.Repeat("a", 20), "ghr_" + strings.Repeat("a", 20), "github_pat_" + strings.Repeat("a", 20),
		"glpat-" + strings.Repeat("a", 20), "xoxr-" + strings.Repeat("a", 10),
		"AKIAABCDEFGHIJKLMNOP", "ASIAABCDEFGHIJKLMNOP", "AIza" + strings.Repeat("a", 35),
		"npm_" + strings.Repeat("a", 36), "eyKabcdefghij.eyabcdefghij.abcdefghij",
		"ts-" + strings.Repeat("a", 24), "tskey-" + strings.Repeat("a", 16),
		"lin_api_" + strings.Repeat("a", 40), "lin_oauth_" + strings.Repeat("a", 40),
	} {
		if got := Redact(token); got != Redacted {
			t.Errorf("Redact(%q) = %q", token, got)
		}
	}
	secrets := []string{
		"sk-ant-api03-AbCdEfGhIjKlMnOpQrStUvWx",
		"ghp_abcdefghijklmnopqrstuvwxyz0123",
		"AKIAABCDEFGHIJKLMNOP",
		"supersecretvalue1",
		"pa55word-in-url",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"MIIEvQIBADANBgkqhkiG9w0BAQEFAASC",
		"tok3n-in-header-value",
		"xoxb-123456789012-abcdefghij",
		"flagpassword99",
		"ts_live_abcdefghijklmnopqrstuvwxyz012345",
		"tskey-" + "auth-" + strings.Repeat("x", 40),
	}
	text := strings.Join([]string{
		"export ANTHROPIC_API_KEY=" + secrets[0] + " && git push https://user:" + secrets[4] + "@example.com/r.git",
		"GITHUB_TOKEN=" + secrets[1],
		"AWS_ACCESS_KEY_ID=" + secrets[2],
		"DB_PASSWORD=\"" + secrets[3] + "\"\nPORT=8080",
		"token " + secrets[5],
		"-----BEGIN RSA PRIVATE KEY-----\n" + secrets[6] + "\n-----END RSA PRIVATE KEY-----",
		"curl -H 'Authorization: Bearer " + secrets[7] + "' https://api.example.com",
		secrets[8],
		"mysql --password=" + secrets[9],
		secrets[10],
		secrets[11],
	}, "\n")
	got := Redact(text)
	for _, s := range secrets {
		if strings.Contains(got, s) {
			t.Errorf("Redact left %q in %q", s, got)
		}
	}
	if !strings.Contains(got, "PORT=8080") {
		t.Errorf("Redact took more than the secrets: %q", got)
	}
}

// TestRedactEscapesAndOpenQuotes takes a quoted value whole, past an escaped
// quote or a line break, and when the closing quote is cut off.
func TestRedactEscapesAndOpenQuotes(t *testing.T) {
	for _, in := range []string{
		`API_KEY="first\"remainingsecret"`,
		`{"api_key": "first\"remainingsecret"}`,
		"mysql --password 'first\nremainingsecret",
		`curl --token "first\"remainingsecret"`,
		"API_KEY=\"first\\\nremainingsecret\"",
		"curl --token \"first\\\nremainingsecret\" https://x",
	} {
		if out := Redact(in); strings.Contains(out, "remainingsecret") {
			t.Errorf("Redact(%q) = %q", in, out)
		}
	}
}

// redactSample is a log line or two of each kind Redact meets, secrets and
// plain text mixed.
var redactSample = strings.Repeat("2026/12/01 10:00:00 pane p1 (claude): screen showed a form (screen-form) for 10s while state was working\n", 20) +
	"export ANTHROPIC_API_KEY=sk-ant-api03-AbCdEfGhIjKlMnOpQrStUvWx && git push https://user:pa55word@example.com/r.git\n" +
	"curl -H 'Authorization: Bearer tok3n-in-header-value' --token \"a\\\"b\" https://api.example.com\n" +
	`{"api_key": "x", "client_secret": 'y', "name": "pitwall"} DB_PASSWORD=z PORT=8080` + "\n" +
	"-----BEGIN RSA PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END RSA PRIVATE KEY-----\n"

// Redact keeps everything around each secret, and only the named part of
// a header or KEY=value goes.
func TestRedactKeepsTheRest(t *testing.T) {
	want := strings.Repeat("2026/12/01 10:00:00 pane p1 (claude): screen showed a form (screen-form) for 10s while state was working\n", 20) +
		"export ANTHROPIC_API_KEY=[redacted] && git push https://user:[redacted]@example.com/r.git\n" +
		"curl -H 'Authorization: [redacted]\n" +
		`{"api_key": [redacted], "client_secret": [redacted], "name": "pitwall"} DB_PASSWORD=[redacted] PORT=8080` + "\n" +
		"[redacted]\n"
	if got := Redact(redactSample); got != want {
		t.Errorf("Redact =\n%s\nwant\n%s", got, want)
	}
}

// A case-blind name matches in any case Go folds to it: the long s and the
// Kelvin sign too.
func TestRedactFoldedNames(t *testing.T) {
	for _, in := range []string{"MY_\u017fECRET=hunter2hunter2", "MY_TO\u212aEN=hunter2hunter2", "AUTHORIZATION: hunter2hunter2", "BEARER hunter2hunter2"} {
		if out := Redact(in); strings.Contains(out, "hunter2") {
			t.Errorf("Redact(%q) = %q", in, out)
		}
	}
}

// BenchmarkRedact is text with a secret of most shapes, and plain log text
// with none, the common case.
func BenchmarkRedact(b *testing.B) {
	plain := strings.Repeat("2026/12/01 10:00:00 pane p1 (claude): screen showed a form (screen-form) for 10s while state was working\n", 25)
	for name, s := range map[string]string{"secrets": redactSample, "plain": plain} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(s)))
			for b.Loop() {
				Redact(s)
			}
		})
	}
}
