package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/acp"
	"github.com/quanticstudios/pitwall/internal/session/claude"
	"github.com/quanticstudios/pitwall/internal/session/codex"
	"github.com/quanticstudios/pitwall/internal/session/opencode"
)

func TestConfiguredACPProviders(t *testing.T) {
	// Load through the real TOML resolver, register once, then discover over
	// the same socket every client uses. Discovery must not start the command.
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(`[[agents.acp]]
name = "grok"
command = "missing-acp-command"
args = ["--acp"]
env = ["TOKEN=synthetic-secret"]
[[agents.acp]]
name = "antigravity"
command = "missing-agent"
`), 0600); err != nil {
		t.Fatal(err)
	}
	settings, problems := config.LoadFile(path)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	providers := acpProviders(settings.ACPAgents)
	p := providers["acp:grok"].(acp.Provider)
	if p.Command != "missing-acp-command" || !reflect.DeepEqual(p.Args, []string{"--acp"}) || !reflect.DeepEqual(p.Env, []string{"TOKEN=synthetic-secret"}) {
		t.Fatalf("provider: %+v", p)
	}
	settings.ACPAgents[0].Env[0] = "CHANGED=1"
	if p.Env[0] != "TOKEN=synthetic-secret" {
		t.Fatal("registry borrowed config slices")
	}
	f := &fakes{statsCalls: map[string]int{}}
	sock, stop := runWith(t, f, func(o *Options) { o.Providers = providers })
	defer stop()
	c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})
	got := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	want := []proto.ChatProvider{{ID: "acp:antigravity", Name: "antigravity"}, {ID: "acp:grok", Name: "grok"}}
	if !reflect.DeepEqual(got.Providers, want) {
		t.Fatalf("providers: %+v", got)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "synthetic-secret") || strings.Contains(string(b), "missing-acp-command") {
		t.Fatal("provider discovery leaked launch configuration")
	}
	// The id in discovery selects that registered driver rather than a CLI
	// fallback. Missing executable gives a provider error, not unsupported.
	r := chatCall[proto.ChatResult](c, proto.ChatNew{Provider: model.Provider("acp:grok"), Dir: t.TempDir()})
	if r.Code != "provider" {
		t.Fatalf("configured provider not selected: %+v", r)
	}
}

func TestConfiguredFakeProviders(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	clearProviderEnv(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if got := configuredProviders(); len(got) != 1 || got[model.ProviderClaude] != (claude.Provider{}) {
		t.Fatalf("without the opt-in, want the real Claude driver alone: %v", got)
	}
	// Antigravity's chats run agy acp, found on PATH.
	agy := filepath.Join(bin, "agy")
	if runtime.GOOS == "windows" {
		agy += ".exe" // LookPath finds only a name with an executable extension
	}
	if err := os.WriteFile(agy, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := configuredProviders()[model.ProviderAntigravity]; !reflect.DeepEqual(got, agyACP{acp.Provider{Command: agy, Args: []string{"acp"}}}) {
		t.Fatalf("agy on PATH: %#v", got)
	}
	// Codex's chats run codex app-server, found on PATH or named by
	// PITWALL_CODEX_COMMAND.
	if got := configuredProviders()[model.ProviderCodex]; got != nil {
		t.Fatalf("no codex on PATH: %#v", got)
	}
	t.Setenv("PITWALL_CODEX_COMMAND", agy)
	if got := configuredProviders()[model.ProviderCodex]; got != (codex.Provider{}) {
		t.Fatalf("PITWALL_CODEX_COMMAND: %#v", got)
	}
	// Gemini CLI runs gemini --acp when on PATH.
	gem := filepath.Join(bin, "gemini")
	if runtime.GOOS == "windows" {
		gem += ".exe"
	}
	if err := os.WriteFile(gem, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := configuredProviders()[model.ProviderGemini]; !reflect.DeepEqual(got, acp.Provider{Command: gem, Args: []string{"--acp"}}) {
		t.Fatalf("gemini on PATH: %#v", got)
	}
	// OpenCode runs opencode.Provider when opencode is on PATH.
	oc := filepath.Join(bin, "opencode")
	if runtime.GOOS == "windows" {
		oc += ".exe"
	}
	if err := os.WriteFile(oc, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := configuredProviders()[model.ProviderOpenCode]; got != (opencode.Provider{}) {
		t.Fatalf("opencode on PATH: %#v", got)
	}
	t.Setenv("PITWALL_FAKE_PROVIDERS", "1")
	got := configuredProviders()
	if got[model.ProviderClaude] == nil || got[model.ProviderCodex] == nil {
		t.Fatalf("with PITWALL_FAKE_PROVIDERS=1: %v", got)
	}
}

func clearProviderEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"PITWALL_CLAUDE_COMMAND",
		"PITWALL_CODEX_COMMAND",
		"PITWALL_AGY_COMMAND",
		"PITWALL_GEMINI_COMMAND",
		"PITWALL_OPENCODE_COMMAND",
		"PITWALL_FAKE_PROVIDERS",
	} {
		t.Setenv(k, "")
	}
}

func writeFakeCLI(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestChatProviderDetection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLIs are shell scripts")
	}
	clearProviderEnv(t)
	allProviders := map[model.Provider]session.Provider{
		model.ProviderClaude:      claude.Provider{},
		model.ProviderCodex:       codex.Provider{},
		model.ProviderAntigravity: agyACP{},
		model.ProviderGemini:      acp.Provider{},
		model.ProviderOpenCode:    opencode.Provider{},
	}

	t.Run("found and signed in", func(t *testing.T) {
		bin := t.TempDir()
		logFile := filepath.Join(t.TempDir(), "calls.log")
		t.Setenv("PATH", bin+":/usr/bin:/bin")
		logLine := `printf '%s\n' "$0 $*" >> ` + logFile + "\n"
		pClaude := writeFakeCLI(t, bin, "claude", logLine+`case "$*" in
--version) echo "2.1.339 (Claude Code)" ;;
"auth status --json") echo '{"loggedIn":true,"token":"secret-claude-token"}' ;;
*) exit 2 ;;
esac
`)
		pCodex := writeFakeCLI(t, bin, "codex", logLine+`case "$*" in
--version) echo "codex-cli 0.174.0" ;;
"login status") echo "Logged in using ChatGPT (secret-codex-token)" ;;
*) exit 2 ;;
esac
`)
		pAgy := writeFakeCLI(t, bin, "agy", logLine+`case "$*" in
--version) echo "1.5.26" ;;
"usage --json") echo '{"status":"SUCCESS","token":"secret-agy-token"}' ;;
*) exit 2 ;;
esac
`)
		pGemini := writeFakeCLI(t, bin, "gemini", logLine+`case "$*" in
--version) echo "0.72.1" ;;
*) exit 2 ;;
esac
`)
		pOpenCode := writeFakeCLI(t, bin, "opencode", logLine+`case "$*" in
--version) echo "opencode v2.4.6" ;;
"auth list --format json") echo '[{"provider":"anthropic","token":"secret-opencode-token"}]' ;;
*) exit 2 ;;
esac
`)

		f := &fakes{statsCalls: map[string]int{}}
		sock, stop := runWith(t, f, func(o *Options) { o.Providers = allProviders })
		defer stop()
		c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})
		got := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
		want := []proto.ChatProvider{
			{ID: model.ProviderAntigravity, Name: "antigravity", Path: pAgy, Version: "1.5.26", SignedIn: "yes"},
			{ID: model.ProviderClaude, Name: "claude", Path: pClaude, Version: "2.1.339", SignedIn: "yes"},
			{ID: model.ProviderCodex, Name: "codex", Path: pCodex, Version: "0.174.0", SignedIn: "yes"},
			{ID: model.ProviderGemini, Name: "gemini", Path: pGemini, Version: "0.72.1", SignedIn: "unknown"},
			{ID: model.ProviderOpenCode, Name: "opencode", Path: pOpenCode, Version: "2.4.6", SignedIn: "yes"},
		}
		if !reflect.DeepEqual(got.Providers, want) {
			t.Fatalf("got  %+v\nwant %+v", got.Providers, want)
		}
		raw, _ := json.Marshal(got)
		for _, secret := range []string{"secret-claude-token", "secret-codex-token", "secret-agy-token", "secret-opencode-token"} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("provider list leaked %q: %s", secret, raw)
			}
		}
		calls, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
			if strings.Contains(line, " -p") || strings.Contains(line, " acp") || strings.Contains(line, " serve") || strings.Contains(line, "auth login") {
				t.Errorf("probe invoked unexpected session/login command: %q", line)
			}
		}
	})

	t.Run("not signed in", func(t *testing.T) {
		bin := t.TempDir()
		t.Setenv("PATH", bin+":/usr/bin:/bin")
		pClaude := writeFakeCLI(t, bin, "claude", `case "$*" in
--version) echo "2.1.339 (Claude Code)" ;;
"auth status --json") echo '{"loggedIn":false}'; exit 1 ;;
*) exit 2 ;;
esac
`)
		pCodex := writeFakeCLI(t, bin, "codex", `case "$*" in
--version) echo "codex-cli 0.174.0" ;;
"login status") echo "Not logged in"; exit 1 ;;
*) exit 2 ;;
esac
`)
		pAgy := writeFakeCLI(t, bin, "agy", `case "$*" in
--version) echo "1.5.26" ;;
"usage --json") echo "Error: not authenticated" >&2; exit 1 ;;
*) exit 2 ;;
esac
`)
		pOpenCode := writeFakeCLI(t, bin, "opencode", `case "$*" in
--version) echo "opencode v2.4.6" ;;
"auth list --format json") echo '[]' ;;
*) exit 2 ;;
esac
`)
		provs := map[model.Provider]session.Provider{
			model.ProviderClaude:      claude.Provider{},
			model.ProviderCodex:       codex.Provider{},
			model.ProviderAntigravity: agyACP{},
			model.ProviderOpenCode:    opencode.Provider{},
		}
		f := &fakes{statsCalls: map[string]int{}}
		sock, stop := runWith(t, f, func(o *Options) { o.Providers = provs })
		defer stop()
		c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})
		got := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
		want := []proto.ChatProvider{
			{ID: model.ProviderAntigravity, Name: "antigravity", Path: pAgy, Version: "1.5.26", SignedIn: "no", Fix: "Run `agy` to sign in"},
			{ID: model.ProviderClaude, Name: "claude", Path: pClaude, Version: "2.1.339", SignedIn: "no", Fix: "Run `claude login`"},
			{ID: model.ProviderCodex, Name: "codex", Path: pCodex, Version: "0.174.0", SignedIn: "no", Fix: "Run `codex login`"},
			{ID: model.ProviderOpenCode, Name: "opencode", Path: pOpenCode, Version: "2.4.6", SignedIn: "no", Fix: "Run `opencode auth login`"},
		}
		if !reflect.DeepEqual(got.Providers, want) {
			t.Fatalf("got  %+v\nwant %+v", got.Providers, want)
		}
	})

	t.Run("missing", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		f := &fakes{statsCalls: map[string]int{}}
		sock, stop := runWith(t, f, func(o *Options) { o.Providers = allProviders })
		defer stop()
		c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})
		got := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
		if len(got.Providers) != len(allProviders) {
			t.Fatalf("got %d providers, want %d: %+v", len(got.Providers), len(allProviders), got.Providers)
		}
		for _, p := range got.Providers {
			if p.Path != "" || p.Version != "" || p.SignedIn != "unknown" || p.Fix == "" {
				t.Errorf("missing provider %s = %+v, want empty path/version, signed_in=unknown and non-empty fix", p.ID, p)
			}
		}
	})
}

func TestChatProviderProbeCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI is a shell script")
	}
	clearProviderEnv(t)
	bin := t.TempDir()
	countFile := filepath.Join(t.TempDir(), "count")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	writeFakeCLI(t, bin, "claude", `echo x >> `+countFile+`
case "$*" in
--version) echo "2.1.339 (Claude Code)" ;;
"auth status --json") echo '{"loggedIn":true}' ;;
esac
`)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	origNow := providerProbeNow
	providerProbeNow = func() time.Time { return now }
	t.Cleanup(func() { providerProbeNow = origNow })

	f := &fakes{statsCalls: map[string]int{}}
	sock, stop := runWith(t, f, func(o *Options) {
		o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: claude.Provider{}}
	})
	defer stop()
	c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})

	lines := func() int {
		b, _ := os.ReadFile(countFile)
		if len(bytes.TrimSpace(b)) == 0 {
			return 0
		}
		return len(strings.Split(strings.TrimSpace(string(b)), "\n"))
	}

	_ = chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	first := lines()
	if first != 2 {
		t.Fatalf("first probe ran %d CLI calls, want 2 (--version and auth status)", first)
	}
	_ = chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	if second := lines(); second != first {
		t.Fatalf("cached probe ran %d CLI calls, want %d", second, first)
	}
	now = now.Add(providerProbeTTL + time.Second)
	_ = chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	if third := lines(); third != first*2 {
		t.Fatalf("post-TTL probe ran %d CLI calls, want %d", third, first*2)
	}
}
