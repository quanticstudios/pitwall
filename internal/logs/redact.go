package logs

import (
	"regexp"
	"slices"
	"strings"
)

// Redacted replaces every secret Redact finds.
const Redacted = "[redacted]"

// These literal alternatives also drive the fast check before each regexp.
// A name can contain a word anywhere, so "secret" covers CLIENT_SECRET too.
const (
	secretNames   = "secret|token|password|passwd|passphrase|apikey|api_key|accesskey|access_key|privatekey|private_key|credential|auth|cookie|sessionid|session_id|dsn"
	secretFlags   = "password|passwd|token|secret|api-key|apikey|access-key|auth"
	secretHeaders = "authorization|cookie|set-cookie|x-api-key|api-key"
	authSchemes   = "bearer|basic"
)

// pattern is one shape of secret: its match, or the group named "v" in it,
// becomes Redacted.
type pattern struct {
	re *regexp.Regexp
	v  int // the "v" group, -1 for the whole match
	// words are lower-case words one of which every match holds; text holding
	// none skips the regexp, the slow part.
	words []string
	// kind names a token shape FindTokens looks for, such as "GitHub
	// token"; "" for one only Redact uses. ok, when set, refuses a match
	// that reads as an ordinary name.
	kind string
	ok   func(match string) bool
}

func pat(words []string, expr string) pattern {
	re := regexp.MustCompile(expr)
	return pattern{re: re, v: re.SubexpIndex("v"), words: words}
}

func token(kind string, ok func(string) bool, words []string, expr string) pattern {
	p := pat(words, expr)
	p.kind, p.ok = kind, ok
	return p
}

// patterns are applied in order.
var patterns = []pattern{
	// PEM private keys, closed or cut off.
	token("Private key", keyBody, []string{"-----begin"}, `-----BEGIN[A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----(?s:.*?)(-----END[A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----|$)`),
	// Authorization and cookie headers: the rest of the line.
	pat(strings.Split(secretHeaders, "|"), `(?i)\b(?:proxy-)?(?:`+secretHeaders+`)\s*:\s*(?P<v>[^\r\n]+)`),
	// Bearer and Basic tokens anywhere.
	pat(strings.Split(authSchemes, "|"), `(?i)\b(?:`+authSchemes+`)\s+(?P<v>[A-Za-z0-9._~+/=-]{8,})`),
	// KEY=value and "key": "value" with a secret-looking name. A quoted
	// value may span lines and may be cut off.
	pat(strings.Split(secretNames, "|"), `(?i)(?:^|[^A-Za-z0-9_])["']?[A-Za-z0-9_.-]*(?:`+secretNames+`)[A-Za-z0-9_.-]*["']?\s*(?:=|:=|:)\s*(?P<v>"(?:[^"\\]|\\[\s\S])*(?:"|\z)|'[^']*(?:'|\z)|[^\s"',;}]+)`),
	// Command-line flags such as --password=x or --token x.
	pat(strings.Split(secretFlags, "|"), `(?i)--?(?:`+secretFlags+`)(?:=|\s+)(?P<v>"(?:[^"\\]|\\[\s\S])*(?:"|\z)|'[^']*(?:'|\z)|[^\s"']+)`),
	// Credentials in URLs.
	pat([]string{"://"}, `(?i)\b[a-z][a-z0-9+.-]*://[^\s/:@]*:(?P<v>[^\s/@]+)@`),
	// Well-known token shapes.
	token("API key", longRun, []string{"sk-", "pk-", "rk-"}, `\b(?:sk|pk|rk)-(?:ant-|proj-|live-|test-)?[A-Za-z0-9_-]{16,}`),
	token("Stripe key", hasDigit, []string{"sk_", "rk_", "pk_"}, `\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{16,}`),
	token("GitHub token", hasDigit, []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_"}, `\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}|\bgithub_pat_[A-Za-z0-9_]{20,}`),
	token("GitLab token", hasDigit, []string{"glpat-"}, `\bglpat-[A-Za-z0-9_-]{20,}`),
	token("Slack token", hasDigit, []string{"xox"}, `\bxox[abposr]-[A-Za-z0-9-]{10,}`),
	token("AWS access key", nil, []string{"akia", "asia"}, `\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	token("Google API key", hasDigit, []string{"aiza"}, `\bAIza[0-9A-Za-z_-]{35}\b`),
	token("npm token", hasDigit, []string{"npm_"}, `\bnpm_[A-Za-z0-9]{36}\b`),
	token("JSON web token", nil, []string{"eyj", "eyk"}, `\bey[JK][A-Za-z0-9_-]{10,}\.ey[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	token("API key", notHash, []string{"ts-", "ts_"}, `\bts[-_](?:live|test|key)?[-_]?[A-Za-z0-9]{24,}`),
	token("Tailscale key", hasDigit, []string{"tskey-"}, `\btskey-[A-Za-z0-9_-]{16,}`),
	token("Linear key", hasDigit, []string{"lin_api_", "lin_oauth_"}, `\blin_(?:api|oauth)_[A-Za-z0-9]{32,}`),
}

// Redact replaces secrets in s: private keys, Authorization headers,
// bearer tokens, secret-named KEY=value pairs and flags, URL passwords,
// common API token shapes.
// ponytail: patterns, not proof; a secret in no known shape and under an
// innocent name passes. An entropy check would catch more and redact more
// that is not secret.
func Redact(s string) string {
	// why: (?i) folds ſ to s and the Kelvin sign to k; ToLower turns the Kelvin sign into k itself.
	low := strings.ReplaceAll(strings.ToLower(s), "ſ", "s")
	for _, p := range patterns {
		// A Redacted put in by an earlier pattern holds none of the words.
		if !slices.ContainsFunc(p.words, func(w string) bool { return strings.Contains(low, w) }) {
			continue
		}
		if p.v < 0 {
			s = p.re.ReplaceAllString(s, Redacted)
			continue
		}
		locs := p.re.FindAllStringSubmatchIndex(s, -1)
		if locs == nil {
			continue
		}
		var b strings.Builder
		last := 0
		for _, loc := range locs {
			if loc[2*p.v] >= 0 {
				b.WriteString(s[last:loc[2*p.v]])
				b.WriteString(Redacted)
				last = loc[2*p.v+1]
			}
		}
		b.WriteString(s[last:])
		s = b.String()
	}
	return s
}
