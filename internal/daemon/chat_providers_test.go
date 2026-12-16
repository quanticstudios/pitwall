package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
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
	got := configuredProviders()
	if len(got) != 5 || got[model.ProviderClaude] != (claude.Provider{}) || got[model.ProviderCodex] != (codex.Provider{}) || got[model.ProviderOpenCode] != (opencode.Provider{}) {
		t.Fatalf("without binaries on PATH, want the 5 real built-in drivers: %#v", got)
	}
	if !reflect.DeepEqual(got[model.ProviderAntigravity], agyACP{acp.Provider{Args: []string{"acp"}}}) {
		t.Fatalf("agy driver: %#v", got[model.ProviderAntigravity])
	}
	if !reflect.DeepEqual(got[model.ProviderGemini], builtinACP{id: model.ProviderGemini, args: []string{"--acp"}}) {
		t.Fatalf("gemini driver: %#v", got[model.ProviderGemini])
	}
	if providerSearchPath(nil).resolveProviderCommand(model.ProviderAntigravity) != "agy" || providerSearchPath(nil).resolveProviderCommand(model.ProviderGemini) != "gemini" {
		t.Fatalf("missing fallbacks: agy=%q gemini=%q", providerSearchPath(nil).resolveProviderCommand(model.ProviderAntigravity), providerSearchPath(nil).resolveProviderCommand(model.ProviderGemini))
	}
	// Antigravity's chats resolve agy acp when found on PATH.
	agy := filepath.Join(bin, "agy")
	if runtime.GOOS == "windows" {
		agy += ".exe" // LookPath finds only a name with an executable extension
	}
	if err := os.WriteFile(agy, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := providerSearchPath(nil).resolveProviderCommand(model.ProviderAntigravity); got != agy {
		t.Fatalf("agy on PATH: %q, want %q", got, agy)
	}
	// A relative override names the same file from any chat folder.
	t.Chdir(bin)
	t.Setenv("PITWALL_AGY_COMMAND", "."+string(filepath.Separator)+filepath.Base(agy))
	if got := providerSearchPath(nil).resolveProviderCommand(model.ProviderAntigravity); !filepath.IsAbs(got) || filepath.Base(got) != filepath.Base(agy) {
		t.Fatalf("relative agy override: %q, want an absolute path", got)
	}
	t.Setenv("PITWALL_AGY_COMMAND", "")
	// Gemini CLI resolves gemini --acp when on PATH.
	gem := filepath.Join(bin, "gemini")
	if runtime.GOOS == "windows" {
		gem += ".exe"
	}
	if err := os.WriteFile(gem, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := providerSearchPath(nil).resolveProviderCommand(model.ProviderGemini); got != gem {
		t.Fatalf("gemini on PATH: %q, want %q", got, gem)
	}
	t.Setenv("PITWALL_FAKE_PROVIDERS", "1")
	got = configuredProviders()
	if got[model.ProviderClaude] == nil || got[model.ProviderClaude] == (claude.Provider{}) || got[model.ProviderCodex] == nil || got[model.ProviderCodex] == (codex.Provider{}) {
		t.Fatalf("with PITWALL_FAKE_PROVIDERS=1: %#v", got)
	}
}

func clearProviderEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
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

// systemPathWithoutProviders links the system tools into a temp dir, minus
// the provider CLIs, so a machine with claude or agy in /usr/bin can't shadow
// the test's fakes.
func systemPathWithoutProviders(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	skip := map[string]bool{"claude": true, "codex": true, "agy": true, "gemini": true, "opencode": true}
	for _, sys := range []string{"/usr/bin", "/bin"} {
		entries, err := os.ReadDir(sys)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if skip[e.Name()] {
				continue
			}
			link := filepath.Join(dir, e.Name())
			if _, err := os.Lstat(link); err == nil {
				continue
			}
			if err := os.Symlink(filepath.Join(sys, e.Name()), link); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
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
--version) echo "1.19.4" ;;
"auth list") printf '┌  Credentials ~/.local/share/opencode/auth.json\n│\n●  Anthropic \033[2moauth\033[0m\n│\n└  1 credentials\n' ;;
*) echo "Unknown argument: $*" >&2; exit 1 ;;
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
			{ID: model.ProviderOpenCode, Name: "opencode", Path: pOpenCode, Version: "1.19.4", SignedIn: "yes"},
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
--version) echo "1.19.4" ;;
"auth list") printf '┌  Credentials ~/.local/share/opencode/auth.json\n│\n└  0 credentials\n' ;;
*) echo "Unknown argument: $*" >&2; exit 1 ;;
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
			{ID: model.ProviderClaude, Name: "claude", Path: pClaude, Version: "2.1.339", SignedIn: "no", Fix: "Run `claude auth login`"},
			{ID: model.ProviderCodex, Name: "codex", Path: pCodex, Version: "0.174.0", SignedIn: "no", Fix: "Run `codex login`"},
			{ID: model.ProviderOpenCode, Name: "opencode", Path: pOpenCode, Version: "1.19.4", SignedIn: "no", Fix: "Run `opencode auth login`"},
		}
		if !reflect.DeepEqual(got.Providers, want) {
			t.Fatalf("got  %+v\nwant %+v", got.Providers, want)
		}
	})

	t.Run("missing at daemon startup", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("PATH", t.TempDir())
		f := &fakes{statsCalls: map[string]int{}}
		sock, stop := runWith(t, f, func(o *Options) { o.Providers = configuredProviders() })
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

	t.Run("opencode v1 text and json auth formats", func(t *testing.T) {
		cases := []struct {
			name   string
			stdout string
			want   string
		}{
			{"v1 credential", "┌  Credentials ~/.local/share/opencode/auth.json\n│\n●  Anthropic \x1b[2moauth\x1b[0m\n│\n└  2 credentials\n", "yes"},
			{"v1 env var only", "┌  Credentials ~/.local/share/opencode/auth.json\n│\n└  0 credentials\n\n┌  Environment\n│\n●  Anthropic ANTHROPIC_API_KEY\n│\n└  1 environment variable\n", "yes"},
			{"v1 none", "┌  Credentials ~/.local/share/opencode/auth.json\n│\n└  0 credentials\n", "no"},
			{"json array non-empty", `[{"provider":"anthropic","token":"secret-opencode-token"}]`, "yes"},
			{"json array empty", `[]`, "no"},
			{"json object non-empty", `{"anthropic":{"type":"oauth"}}`, "yes"},
			{"json object empty", `{}`, "no"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				bin := t.TempDir()
				outFile := filepath.Join(t.TempDir(), "auth.out")
				if err := os.WriteFile(outFile, []byte(tc.stdout), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", bin+":/usr/bin:/bin")
				writeFakeCLI(t, bin, "opencode", `case "$*" in
--version) echo "1.19.4" ;;
"auth list") cat `+outFile+` ;;
*) exit 1 ;;
esac
`)
				f := &fakes{statsCalls: map[string]int{}}
				sock, stop := runWith(t, f, func(o *Options) {
					o.Providers = map[model.Provider]session.Provider{model.ProviderOpenCode: opencode.Provider{}}
				})
				defer stop()
				c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})
				got := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
				if len(got.Providers) != 1 || got.Providers[0].SignedIn != tc.want {
					t.Fatalf("got %+v, want signed_in=%q", got.Providers, tc.want)
				}
				raw, _ := json.Marshal(got)
				if strings.Contains(string(raw), "secret-opencode-token") {
					t.Fatalf("leaked secret: %s", raw)
				}
			})
		}
	})
}

func TestHostCheckFindsNewlyInstalledProvider(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI is a shell script")
	}
	bin := t.TempDir()
	t.Setenv("PITWALL_CLAUDE_COMMAND", filepath.Join(bin, "claude"))
	o := (&fakes{}).options()
	o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: claude.Provider{}}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.provCache.stop)
	if state := d.providerState(t.Context(), model.ProviderClaude); state.Path != "" {
		t.Fatalf("unexpected CLI before install: %+v", state)
	}
	if problems, err := d.checkProviderHost(t.Context(), model.ProviderClaude); err != nil || len(problems) != 1 || problems[0].Warn {
		t.Fatalf("missing CLI: %+v, %v", problems, err)
	}
	writeFakeCLI(t, bin, "claude", "exit 0")
	if problems, err := d.checkProviderHost(t.Context(), model.ProviderClaude); err != nil || len(problems) != 0 {
		t.Fatalf("installed CLI: %+v, %v", problems, err)
	}
}

func TestChatProviderProbeCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI is a shell script")
	}
	clearProviderEnv(t)
	bin := t.TempDir()
	stateDir := t.TempDir()
	countFile := filepath.Join(stateDir, "count")
	gateFile := filepath.Join(stateDir, "gate")
	startedFile := filepath.Join(stateDir, "started")
	verFile := filepath.Join(stateDir, "ver")
	if err := os.WriteFile(verFile, []byte("1.0.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	writeFakeCLI(t, bin, "claude", `echo x >> `+countFile+`
if [ -f `+gateFile+` ]; then
	: > `+startedFile+`
	i=0
	while [ -f `+gateFile+` ] && [ "$i" -lt 100 ]; do
		sleep 0.02
		i=$((i + 1))
	done
fi
ver=$(cat `+verFile+`)
case "$*" in
--version) echo "$ver (Claude Code)" ;;
"auth status --json") echo '{"loggedIn":true}' ;;
esac
`)
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	origNow := providerProbeNow
	providerProbeNow = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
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

	// First call waits for the probe.
	got := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	if len(got.Providers) != 1 || got.Providers[0].Version != "1.0.0" {
		t.Fatalf("first probe: %+v", got.Providers)
	}
	first := lines()
	if first != 2 {
		t.Fatalf("first probe ran %d CLI calls, want 2 (--version and auth status)", first)
	}
	// Fresh cache hit runs no CLI calls.
	_ = chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	if second := lines(); second != first {
		t.Fatalf("cached probe ran %d CLI calls, want %d", second, first)
	}

	// Expire cache and block the refresh behind gateFile.
	if err := os.WriteFile(verFile, []byte("2.0.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gateFile, []byte("hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(gateFile) })
	clockMu.Lock()
	now = now.Add(providerProbeTTL + time.Second)
	clockMu.Unlock()

	// Stale cache answers immediately with the old result and starts one background refresh.
	start := time.Now()
	stale := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("stale cache blocked for %s, want immediate reply", elapsed)
	}
	if len(stale.Providers) != 1 || stale.Providers[0].Version != "1.0.0" {
		t.Fatalf("stale probe = %+v, want cached 1.0.0", stale.Providers)
	}

	// Wait for the background refresh to actually start, then call again while in flight.
	waitUntil(t, "background refresh started", func() bool {
		_, err := os.Stat(startedFile)
		return err == nil
	})
	start = time.Now()
	stale2 := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("in-flight stale cache blocked for %s", elapsed)
	}
	if len(stale2.Providers) != 1 || stale2.Providers[0].Version != "1.0.0" {
		t.Fatalf("in-flight stale probe = %+v, want cached 1.0.0", stale2.Providers)
	}

	// Release gateFile; the background refresh updates the cache once.
	os.Remove(gateFile)
	waitUntil(t, "cache refreshed to 2.0.0", func() bool {
		got := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
		return len(got.Providers) == 1 && got.Providers[0].Version == "2.0.0"
	})
	if total := lines(); total != first*2 {
		t.Fatalf("post-refresh CLI calls = %d, want %d (single background refresh)", total, first*2)
	}

	// Changing PATH invalidates a fresh cache immediately without waiting for TTL.
	bin2 := t.TempDir()
	p2 := writeFakeCLI(t, bin2, "claude", `case "$*" in
--version) echo "3.0.0 (Claude Code)" ;;
"auth status --json") echo '{"loggedIn":true}' ;;
esac
`)
	t.Setenv("PATH", bin2+":/usr/bin:/bin")
	afterPath := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	if len(afterPath.Providers) != 1 || afterPath.Providers[0].Path != p2 || afterPath.Providers[0].Version != "3.0.0" {
		t.Fatalf("after PATH change = %+v, want path=%s version=3.0.0", afterPath.Providers, p2)
	}

	// Changing the command override env var also invalidates a fresh cache immediately.
	overrideDir := t.TempDir()
	overrideBin := writeFakeCLI(t, overrideDir, "custom-claude", `case "$*" in
--version) echo "4.0.0 (Claude Code)" ;;
"auth status --json") echo '{"loggedIn":false}'; exit 1 ;;
esac
`)
	t.Setenv("PITWALL_CLAUDE_COMMAND", overrideBin)
	afterOverride := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	if len(afterOverride.Providers) != 1 || afterOverride.Providers[0].Path != overrideBin || afterOverride.Providers[0].Version != "4.0.0" || afterOverride.Providers[0].SignedIn != "no" {
		t.Fatalf("after command override = %+v, want path=%s version=4.0.0 signed_in=no", afterOverride.Providers, overrideBin)
	}
}

func TestChatProviderProbeCapAndDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI is a shell script")
	}
	t.Run("stdin reaches EOF", func(t *testing.T) {
		in, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		stdin := os.Stdin
		os.Stdin = in
		t.Cleanup(func() {
			os.Stdin = stdin
			in.Close()
			write.Close()
		})
		if _, err := write.WriteString("parent input\n"); err != nil {
			t.Fatal(err)
		}
		cli := writeFakeCLI(t, t.TempDir(), "stdin-check", `if IFS= read -r line; then exit 1; fi
printf 'eof\n'
`)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		out, _, err := runProbeCmd(ctx, nil, cli, "--version")
		if err != nil || string(out) != "eof\n" {
			t.Fatalf("probe stdin yielded %q, %v, want EOF", out, err)
		}
	})

	t.Run("output cap", func(t *testing.T) {
		bin := t.TempDir()
		cli := writeFakeCLI(t, bin, "noisy", `dd if=/dev/zero bs=1024 count=128 2>/dev/null | tr '\0' 'a'
dd if=/dev/zero bs=1024 count=128 2>/dev/null | tr '\0' 'b' >&2
`)
		out, errOut, err := runProbeCmd(context.Background(), nil, cli)
		if err != nil {
			t.Fatalf("runProbeCmd: %v", err)
		}
		if len(out) != maxProbeOutput || len(errOut) != maxProbeOutput {
			t.Fatalf("capped output sizes = (%d, %d), want (%d, %d)", len(out), len(errOut), maxProbeOutput, maxProbeOutput)
		}
	})

	t.Run("subprocess deadline", func(t *testing.T) {
		clearProviderEnv(t)
		origTimeout := providerProbeTimeout
		providerProbeTimeout = 100 * time.Millisecond
		t.Cleanup(func() { providerProbeTimeout = origTimeout })

		bin := t.TempDir()
		t.Setenv("PATH", bin+":/usr/bin:/bin")
		writeFakeCLI(t, bin, "claude", `sleep 5 &
wait
`)
		start := time.Now()
		got := probeProvider(context.Background(), proto.ChatProvider{ID: model.ProviderClaude, Name: "claude"}, knownProviderSpecs[model.ProviderClaude], filepath.Join(bin, "claude"), nil)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("probe took %s past deadline %s: %+v", elapsed, providerProbeTimeout, got)
		}
		if got.Version != "" || got.SignedIn != "unknown" {
			t.Fatalf("timed-out probe = %+v, want empty version and signed_in=unknown", got)
		}
	})
}

func TestAgyAuthAmbiguousSignInMessage(t *testing.T) {
	got := parseAgyAuth(nil, []byte("Unable to reach the quota service. Check the sign in settings and retry."), errors.New("quota request failed"))
	if got != signedInUnknown {
		t.Fatalf("sign-in state = %q, want %q", got, signedInUnknown)
	}
}

func TestStartUsesDiscoveredExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLIs are shell scripts")
	}
	clearProviderEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PITWALL_CLAUDE_COMMAND", filepath.Join(t.TempDir(), "no-claude"))
	t.Setenv("PITWALL_CODEX_COMMAND", filepath.Join(t.TempDir(), "no-codex"))
	t.Setenv("PITWALL_OPENCODE_COMMAND", filepath.Join(t.TempDir(), "no-opencode"))
	bin1, bin2 := t.TempDir(), t.TempDir()
	ranFile := filepath.Join(t.TempDir(), "ran.log")
	script := `case "$*" in
--version) echo "1.0.0"; exit 0 ;;
"usage --json") echo '{"status":"SUCCESS"}'; exit 0 ;;
*) printf '%s %s\n' "$0" "$*" >> ` + ranFile + `; exit 1 ;;
esac
`
	writeFakeCLI(t, bin1, "agy", script)
	writeFakeCLI(t, bin1, "gemini", script)
	t.Setenv("PATH", bin1+":/usr/bin:/bin")

	// Register providers at daemon startup while bin1 holds the executables.
	providers := configuredProviders()
	f := &fakes{statsCalls: map[string]int{}}
	sock, stop := runWith(t, f, func(o *Options) { o.Providers = providers })
	defer stop()
	c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})

	// Remove the startup binaries and install replacements in bin2 on PATH.
	if err := os.Remove(filepath.Join(bin1, "agy")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(bin1, "gemini")); err != nil {
		t.Fatal(err)
	}
	newAgy := writeFakeCLI(t, bin2, "agy", script)
	newGem := writeFakeCLI(t, bin2, "gemini", script)
	t.Setenv("PATH", bin2+":/usr/bin:/bin")

	listed := chatCall[proto.ChatProviderList](c, proto.ChatProviders{})
	paths := map[model.Provider]string{}
	for _, p := range listed.Providers {
		paths[p.ID] = p.Path
	}
	if paths[model.ProviderAntigravity] != newAgy || paths[model.ProviderGemini] != newGem {
		t.Fatalf("discovery paths = %v, want agy=%s gemini=%s", paths, newAgy, newGem)
	}

	dir := t.TempDir()
	_ = chatCall[proto.ChatResult](c, proto.ChatNew{Provider: model.ProviderAntigravity, Dir: dir})
	_ = chatCall[proto.ChatResult](c, proto.ChatNew{Provider: model.ProviderGemini, Dir: dir})

	got, err := os.ReadFile(ranFile)
	if err != nil {
		t.Fatalf("replacement executables did not run on start: %v", err)
	}
	logText := string(got)
	if !strings.Contains(logText, newAgy+" acp") {
		t.Errorf("start did not run discovered antigravity executable %q; log:\n%s", newAgy, logText)
	}
	if !strings.Contains(logText, newGem+" --acp") {
		t.Errorf("start did not run discovered gemini executable %q; log:\n%s", newGem, logText)
	}
}

func fixtureLoginShell(t *testing.T, profile string) {
	t.Helper()
	home := os.Getenv("HOME")
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	shell := writeFakeCLI(t, home, "login-shell", `
[ "$#" -eq 3 ] && [ "$1" = -l ] && [ "$2" = -c ] || exit 1
if [ -t 0 ] || IFS= read -r line; then exit 1; fi
. "$HOME/.profile"
eval "$3"
`)
	t.Setenv("SHELL", shell)
}

func TestProvidersUseLoginAndLocalBin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("login PATH discovery uses Unix shells")
	}
	clearProviderEnv(t)
	home := os.Getenv("HOME")
	loginBin := filepath.Join(home, ".local", "share", "mise", "shims")
	localBin := filepath.Join(home, ".local", "bin")
	for _, dir := range []string{loginBin, localBin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", systemPathWithoutProviders(t))
	fixtureLoginShell(t, `
printf 'read\n' >> "$HOME/profile-runs"
printf 'profile banner\n'
export PATH="$HOME/.local/share/mise/shims:$PATH"
`)
	// Each headless path needs both the resolved CLI and its companion on PATH.
	writeFakeCLI(t, loginBin, "fixture-headless", `printf '%s\n' "$1"`)
	script := `case "$*" in
--version) echo "1.0.0" ;;
"auth status --json") echo '{"loggedIn":true}' ;;
"usage --json") echo '{"status":"SUCCESS"}' ;;
models) fixture-headless "$(printf 'gemini-fixture-flash-low\tFixture')" ;;
exec\ *) fixture-headless "Codex suggestion" ;;
-p\ --resume\ *) fixture-headless "Claude aside" ;;
-p\ --model\ haiku\ *) fixture-headless "Claude suggestion" ;;
--disable-slash-commands\ *"--model gemini-fixture-flash-low"*)
	fixture-headless '{"status":"SUCCESS","response":"Antigravity suggestion"}' ;;
*) printf '%s\n' "$0" >> "$HOME/chat-starts"; exit 1 ;;
esac
`
	writeFakeCLI(t, loginBin, "codex", script)
	paths := map[model.Provider]string{
		model.ProviderClaude:      writeFakeCLI(t, loginBin, "claude", script),
		model.ProviderAntigravity: writeFakeCLI(t, localBin, "agy", script),
	}
	f := &fakes{saved: model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Tabs: []model.Tab{{
			ID: "t", Layout: &layout.Node{Dir: layout.Horizontal, Children: []*layout.Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}}},
		}}, ActiveTab: "t"}},
		Panes: []model.Pane{{ID: "a", WorkspaceID: "w"}, {ID: "b", WorkspaceID: "w"}, {ID: "c", WorkspaceID: "w"}},
	}}
	d, sock, stop := runDaemon(t, f, func(o *Options) {
		o.SuggestNext = func() bool { return true }
		o.Providers = map[model.Provider]session.Provider{
			model.ProviderClaude:      claude.Provider{},
			model.ProviderAntigravity: agyACP{acp.Provider{Args: []string{"acp"}}},
		}
	})
	defer stop()
	conn := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "cli"})
	check := func() {
		t.Helper()
		list := chatCall[proto.ChatProviderList](conn, proto.ChatProviders{})
		if len(list.Providers) != len(paths) {
			t.Fatalf("provider list: %+v", list)
		}
		for _, p := range list.Providers {
			want := paths[p.ID]
			if p.Path != want || p.Version != "1.0.0" || p.SignedIn != "yes" {
				t.Fatalf("provider = %+v, want signed-in CLI at %q", p, want)
			}
			if problems, err := d.checkProviderHost(t.Context(), p.ID); err != nil || len(problems) != 0 {
				t.Fatalf("host check for %s: %+v, %v", p.ID, problems, err)
			}
			chat := &chat{
				cfg:          session.Config{Provider: p.ID, Resume: "fixture"},
				snap:         session.Snapshot{Turns: []session.TurnSummary{{ID: "turn"}}},
				providerPath: d.providerPath,
			}
			if argv, err := terminalCmd(chat); err != nil || len(argv) == 0 || argv[0] != want {
				t.Fatalf("terminal for %s = %v, %v, want %q", p.ID, argv, err, want)
			}
		}
	}
	check()
	for id := range paths {
		_ = chatCall[proto.ChatResult](conn, proto.ChatNew{Provider: id, Dir: t.TempDir(), Prompt: "hello"})
	}
	waitUntil(t, "both discovered CLIs started", func() bool {
		b, _ := os.ReadFile(filepath.Join(home, "chat-starts"))
		return strings.Contains(string(b), paths[model.ProviderClaude]+"\n") &&
			strings.Contains(string(b), paths[model.ProviderAntigravity]+"\n")
	})
	for i, tc := range []struct {
		id   string
		prov model.Provider
		want string
	}{
		{"a", model.ProviderClaude, "Claude suggestion"},
		{"b", model.ProviderCodex, "Codex suggestion"},
		{"c", model.ProviderAntigravity, "Antigravity suggestion"},
	} {
		d.mu.Lock()
		d.st.Panes[i].Provider = tc.prov
		d.mu.Unlock()
		suggestPane(t, d, tc.id, finished("Make the change", "The change is ready."))
		got := d.chatSuggest(t.Context(), proto.ChatSuggest{Chat: tc.id, Turn: "t1"})
		if got.Err != "" || got.Text != tc.want {
			t.Errorf("suggestion from %s = %+v, want %q", tc.prov, got, tc.want)
		}
	}
	aside := d.chatAside(t.Context(), proto.ChatAside{Chat: "a", Question: "Why?"})
	if aside.Err != "" || aside.Answer != "Claude aside" {
		t.Errorf("aside = %+v, want answer from the discovered Claude CLI", aside)
	}
	// A bare override can also live on the captured login PATH.
	override := writeFakeCLI(t, loginBin, "custom-claude", script)
	t.Setenv(claude.CommandEnv, filepath.Base(override))
	paths[model.ProviderClaude] = override
	check()
	if got, err := os.ReadFile(filepath.Join(home, "profile-runs")); err != nil || string(got) != "read\n" {
		t.Fatalf("profile runs = %q, %v, want one read", got, err)
	}
}

func TestProviderLoginProfileTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("login PATH discovery uses Unix shells")
	}
	clearProviderEnv(t)
	t.Setenv("PATH", systemPathWithoutProviders(t))
	home := os.Getenv("HOME")
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	claudePath := writeFakeCLI(t, bin, "claude", "exit 0\n")
	fixtureLoginShell(t, ": > \"$HOME/profile-started\"\nsleep 30 &\nwait\n")
	var logged bytes.Buffer
	prevLog := log.Writer()
	log.SetOutput(&logged)
	start := time.Now()
	o := (&fakes{}).options()
	o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: claude.Provider{}}
	d, err := NewWith(o)
	log.SetOutput(prevLog)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("startup waited %v for the hanging profile", elapsed)
	}
	if _, err := os.Stat(filepath.Join(home, "profile-started")); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logged.String(), "login shell PATH lookup timed out"); n != 1 {
		t.Fatalf("got %d timeout log entries, want one", n)
	}
	if got := d.providerPath.resolveProviderCommand(model.ProviderClaude); got != claudePath {
		t.Fatalf("fallback after timeout = %q, want %q", got, claudePath)
	}
}
