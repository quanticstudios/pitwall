package config

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// TestEffectiveRedactsSecrets: every secret a config.toml can hold is
// gone from Effective, and the rest is the file's values over the defaults.
func TestEffectiveRedactsSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(`
[agents]
max_running = 3

[[agents.preset]]
name = "fast"
agent = "claude"
args = ["--api-key", "sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"]
env = ["ANTHROPIC_API_KEY=sk-preset-secret-value", "PLAIN=preset-plain-secret"]

[[agents.acp]]
name = "gem"
command = "gemini"
env = ["GEMINI_API_KEY=acp-secret-value", "NOEQUALS-acp-secret"]

[remote.tailscale]
auth_key = "tskey-auth-kSECRETSECRET-CNTRL"

[[popups]]
name = "gh"
key = "Ctrl+Alt+G"
command = ["sh", "-c", "GH_TOKEN=ghp_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA gh pr list"]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, probs, _ := Effective(path)
	if len(probs) != 1 || !strings.Contains(probs[0].Msg, "ACP env takes NAME=value") {
		t.Fatalf("problems: %v", probs)
	}
	b, err := json.Marshal(map[string]any{"config": cfg, "problems": probs})
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, secret := range []string{"sk-preset-secret-value", "preset-plain-secret", "acp-secret-value", "NOEQUALS-acp-secret",
		"tskey-auth-kSECRETSECRET-CNTRL", "kSECRETSECRET", "sk-ant-api03-AAAA", "ghp_AAAA"} {
		if strings.Contains(out, secret) {
			t.Errorf("Effective leaks %q:\n%s", secret, out)
		}
	}
	for _, kept := range []string{`"ANTHROPIC_API_KEY=[redacted]"`, `"PLAIN=[redacted]"`, `"auth_key":"[redacted]"`, `"name":"fast"`, `"max_running":3`, `"key":"Ctrl+Alt+G"`} {
		if !strings.Contains(out, kept) {
			t.Errorf("Effective lacks %s:\n%s", kept, out)
		}
	}
	// Defaults fill what the file leaves out.
	if got := cfg["terminal"].(map[string]any)["scrollback"]; got != float64(DefaultScrollback) {
		t.Errorf("terminal.scrollback = %v, want the default %d", got, DefaultScrollback)
	}
	if got := cfg["keys"].(map[string]any)["preset"]; got != DefaultPreset {
		t.Errorf("keys.preset = %v, want %q", got, DefaultPreset)
	}
}

// TestSecretKeysAreKnown fails when Config gains a key whose name reads
// like a secret and redactValue has no rule for it.
func TestSecretKeysAreKnown(t *testing.T) {
	looksSecret := regexp.MustCompile(`(?i)env|key|token|secret|pass|cred|auth|cookie|header`)
	notSecret := map[string]bool{
		"keys": true, "popups.key": true, "chat.send_key": true,
		"agents.guard_secrets":      true,
		"git.merge_bypass_approval": true,
	}
	var walk func(t reflect.Type, path string)
	walk = func(typ reflect.Type, path string) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct {
			return
		}
		for _, f := range fields(typ) {
			p := path + f.name
			if looksSecret.MatchString(f.name) && !notSecret[p] && !secretKeys[f.name] && f.typ != bindingType {
				t.Errorf("%s looks like a secret: add it to secretKeys, or to notSecret here if it is not one", p)
			}
			walk(f.typ, p+".")
		}
		if rf, ok := remainField(typ); ok {
			walk(rf.typ, path)
		}
	}
	walk(reflect.TypeFor[Config](), "")
}

// TestCheckReadsNoFile: Check judges the text it is given, not the file.
func TestCheckReadsNoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[keys\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if probs, _ := Check(path, []byte("[agents]\nmax_running = 2\n")); len(probs) != 0 {
		t.Errorf("good text: %v", probs)
	}
	probs, _ := Check(path, []byte("[agents]\nmax_runing = 2\n\n[font\n"))
	if len(probs) != 1 || probs[0].Line == 0 {
		t.Errorf("syntax error: %v", probs)
	}
	probs, _ = Check(path, []byte("[agents]\nmax_runing = 2\n"))
	if len(probs) != 1 || probs[0].Line != 2 || !strings.Contains(probs[0].Msg, "max_running") {
		t.Errorf("unknown key: %v", probs)
	}
	if data, _ := os.ReadFile(path); string(data) != "[keys\n" {
		t.Errorf("Check changed the file: %q", data)
	}
}

// TestEffectiveIsWhatLoads: a value Load rejects reads as what the daemon
// runs with in its place, and the answer always encodes, NaN or not.
func TestEffectiveIsWhatLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(`
host_clipboard = { box = "maybe", lab = "allow" }
host_pages = { box = "maybe", lab = "deny" }

[font]
ui_size = nan

[layout]
pane_gap = inf

[terminal]
scrollback = 50
hint_patterns = ["ENG-\\d+", "(("]

[chat]
claude = "bogus"

[stats]
exclude = ["bot/*", "["]

[fleet.small]
timebox = nan

[[agents.preset]]
name = "fast"
agent = "claude"

[[agents.preset]]
name = "noagent"

[[hosts]]
name = "local"

[[hosts]]
name = "box"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := LoadFile(path)
	if s.Font.UISize != DefaultUISize || s.PaneGap != DefaultPaneGap {
		t.Errorf("Load runs with ui_size %v and pane_gap %v, want the defaults", s.Font.UISize, s.PaneGap)
	}
	cfg, probs, _ := Effective(path)
	if len(probs) < 8 {
		t.Errorf("problems: %v", probs)
	}
	if _, err := json.Marshal(cfg); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if err := toml.NewEncoder(&strings.Builder{}).Encode(cfg); err != nil {
		t.Fatalf("TOML: %v", err)
	}
	at := func(keys ...string) any {
		var v any = cfg
		for _, k := range keys {
			v = v.(map[string]any)[k]
		}
		return v
	}
	names := func(v any) (out []string) {
		for _, e := range v.([]any) {
			out = append(out, e.(map[string]any)["name"].(string))
		}
		return out
	}
	for _, c := range []struct {
		got, want any
		keys      string
	}{
		{at("font", "ui_size"), float64(DefaultUISize), "font.ui_size"},
		{at("layout", "pane_gap"), float64(DefaultPaneGap), "layout.pane_gap"},
		{at("terminal", "scrollback"), float64(DefaultScrollback), "terminal.scrollback"},
		{at("terminal", "hint_patterns"), []any{`ENG-\d+`}, "terminal.hint_patterns"},
		{at("chat", "claude"), at("chat", "codex"), "chat.claude"},
		{at("stats", "exclude"), []any{"bot/*"}, "stats.exclude"},
		{at("host_clipboard"), map[string]any{"lab": "allow"}, "host_clipboard"},
		{at("host_pages"), map[string]any{"lab": "deny"}, "host_pages"},
		{names(at("agents", "preset")), []string{"fast"}, "agents.preset"},
		{names(at("hosts")), []string{"box"}, "hosts"},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %#v, want %#v", c.keys, c.got, c.want)
		}
	}
	if tb, ok := at("fleet", "small").(map[string]any)["timebox"].(float64); ok && math.IsNaN(tb) {
		t.Errorf("fleet.small.timebox is NaN")
	}
}
