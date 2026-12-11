package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/acp"
	"github.com/quanticstudios/pitwall/internal/session/claude"
	"github.com/quanticstudios/pitwall/internal/session/codex"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/session/opencode"
)

var (
	providerProbeTTL     = 30 * time.Second
	providerProbeTimeout = 5 * time.Second
	providerProbeNow     = time.Now
)

type providerProbeCache struct {
	mu   sync.Mutex
	key  string
	at   time.Time
	list []proto.ChatProvider
}

type providerSpec struct {
	cmdEnv     string
	defaultCmd string
	installFix string
	loginFix   string
	statusArgs []string
	parseAuth  func(stdout, stderr []byte, err error) string
}

var knownProviderSpecs = map[model.Provider]providerSpec{
	model.ProviderClaude: {
		cmdEnv:     claude.CommandEnv,
		defaultCmd: "claude",
		installFix: "Install Claude Code and add `claude` to PATH",
		loginFix:   "Run `claude login`",
		statusArgs: []string{"auth", "status", "--json"},
		parseAuth:  parseClaudeAuth,
	},
	model.ProviderCodex: {
		cmdEnv:     "PITWALL_CODEX_COMMAND",
		defaultCmd: "codex",
		installFix: "Install Codex and add `codex` to PATH",
		loginFix:   "Run `codex login`",
		statusArgs: []string{"login", "status"},
		parseAuth:  parseCodexAuth,
	},
	model.ProviderAntigravity: {
		cmdEnv:     "PITWALL_AGY_COMMAND",
		defaultCmd: "agy",
		installFix: "Install Antigravity CLI and add `agy` to PATH",
		loginFix:   "Run `agy` to sign in",
		statusArgs: []string{"usage", "--json"},
		parseAuth:  parseAgyAuth,
	},
	model.ProviderGemini: {
		cmdEnv:     "PITWALL_GEMINI_COMMAND",
		defaultCmd: "gemini",
		installFix: "Install Gemini CLI and add `gemini` to PATH",
		loginFix:   "Run `gemini` to sign in",
	},
	model.ProviderOpenCode: {
		cmdEnv:     opencode.CommandEnv,
		defaultCmd: "opencode",
		installFix: "Install OpenCode and add `opencode` to PATH",
		loginFix:   "Run `opencode auth login`",
		statusArgs: []string{"auth", "list", "--format", "json"},
		parseAuth:  parseOpenCodeAuth,
	},
}

// configuredProviders reads once at daemon startup, keeping a provider id's
// executable stable for the lifetime of its chats. No agent is spawned here.
// Codex chats run `codex app-server` when codex (or PITWALL_CODEX_COMMAND)
// is on PATH, Antigravity chats `agy acp` when agy is, Gemini CLI chats
// `gemini --acp` when gemini is, and OpenCode chats `opencode serve` when
// opencode is. PITWALL_FAKE_PROVIDERS=1 adds the scripted Claude and Codex for
// aide's e2e.
func configuredProviders() map[model.Provider]session.Provider {
	s, problems := config.Load()
	for _, p := range problems {
		log.Printf("chat providers: %s", p.Msg)
	}
	real := acpProviders(s.ACPAgents)
	real[model.ProviderClaude] = claude.Provider{} // [chat] claude starts Claude Code on it
	if _, err := exec.LookPath(cmp.Or(os.Getenv("PITWALL_CODEX_COMMAND"), "codex")); err == nil {
		real[model.ProviderCodex] = codex.Provider{}
	}
	if path, err := exec.LookPath(cmp.Or(os.Getenv("PITWALL_AGY_COMMAND"), "agy")); err == nil {
		real[model.ProviderAntigravity] = agyACP{acp.Provider{Command: path, Args: []string{"acp"}}}
	}
	if path, err := exec.LookPath(cmp.Or(os.Getenv("PITWALL_GEMINI_COMMAND"), "gemini")); err == nil {
		real[model.ProviderGemini] = acp.Provider{Command: path, Args: []string{"--acp"}}
	}
	if _, err := exec.LookPath(cmp.Or(os.Getenv(opencode.CommandEnv), "opencode")); err == nil {
		real[model.ProviderOpenCode] = opencode.Provider{}
	}
	return fake.ProvidersFromEnv(real, nil)
}

func acpProviders(agents []config.ACPAgent) map[model.Provider]session.Provider {
	out := map[model.Provider]session.Provider{}
	for _, a := range agents {
		out[model.Provider("acp:"+a.Name)] = acp.Provider{Command: a.Command, Args: slices.Clone(a.Args), Env: slices.Clone(a.Env)}
	}
	return out
}

func (d *Daemon) chatProviders() proto.ChatProviderList {
	ids := make([]model.Provider, 0, len(d.o.Providers))
	for id := range d.o.Providers {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b model.Provider) int { return strings.Compare(string(a), string(b)) })

	key := providerCacheKey(ids)
	d.provCache.mu.Lock()
	defer d.provCache.mu.Unlock()
	if d.provCache.key == key && !d.provCache.at.IsZero() && providerProbeNow().Sub(d.provCache.at) < providerProbeTTL {
		return proto.ChatProviderList{Providers: slices.Clone(d.provCache.list)}
	}

	out := make([]proto.ChatProvider, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		p := proto.ChatProvider{ID: id, Name: strings.TrimPrefix(string(id), "acp:")}
		spec, ok := knownProviderSpecs[id]
		if !ok {
			out[i] = p
			continue
		}
		wg.Go(func() {
			out[i] = probeProvider(p, spec)
		})
	}
	wg.Wait()

	d.provCache.key = key
	d.provCache.at = providerProbeNow()
	d.provCache.list = slices.Clone(out)
	return proto.ChatProviderList{Providers: out}
}

func providerCacheKey(ids []model.Provider) string {
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(string(id))
		b.WriteByte(0)
		if spec, ok := knownProviderSpecs[id]; ok {
			b.WriteString(os.Getenv(spec.cmdEnv))
			b.WriteByte(0)
		}
	}
	b.WriteString(os.Getenv("PATH"))
	return b.String()
}

// probeProvider resolves a known CLI on PATH and runs only its version and
// status commands. It never reads credential files, starts a session or login,
// or returns raw command output.
func probeProvider(p proto.ChatProvider, spec providerSpec) proto.ChatProvider {
	cmdName := cmp.Or(os.Getenv(spec.cmdEnv), spec.defaultCmd)
	path, err := exec.LookPath(cmdName)
	if err != nil {
		p.SignedIn = "unknown"
		p.Fix = spec.installFix
		return p
	}
	p.Path = path

	ctx, cancel := context.WithTimeout(context.Background(), providerProbeTimeout)
	defer cancel()

	verOut, verErrOut, verErr := runProbeCmd(ctx, path, "--version")
	if verErr == nil {
		p.Version = parseCLIVersion(verOut)
		if p.Version == "" {
			p.Version = parseCLIVersion(verErrOut)
		}
	}

	if len(spec.statusArgs) == 0 || spec.parseAuth == nil {
		p.SignedIn = "unknown"
		return p
	}
	stOut, stErrOut, stErr := runProbeCmd(ctx, path, spec.statusArgs...)
	p.SignedIn = spec.parseAuth(stOut, stErrOut, stErr)
	if p.SignedIn == "no" {
		p.Fix = spec.loginFix
	}
	return p
}

const maxProbeOutput = 64 << 10

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func runProbeCmd(ctx context.Context, path string, args ...string) (stdout, stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, path, args...)
	childproc.Bound(cmd)
	cmd.WaitDelay = time.Second
	var outBuf, errBuf limitedBuffer
	outBuf.max, errBuf.max = maxProbeOutput, maxProbeOutput
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return outBuf.buf.Bytes(), errBuf.buf.Bytes(), err
}

var cliVersionRe = regexp.MustCompile(`(?i)\bv?(\d+\.\d+(?:\.\d+)?(?:[-+][0-9a-z.-]+)?)`)

func parseCLIVersion(out []byte) string {
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if m := cliVersionRe.FindStringSubmatch(line); m != nil {
			return m[1]
		}
		return ""
	}
	return ""
}

func parseClaudeAuth(stdout, _ []byte, _ error) string {
	var res struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout), &res); err == nil && res.LoggedIn != nil {
		if *res.LoggedIn {
			return "yes"
		}
		return "no"
	}
	return "unknown"
}

func parseCodexAuth(stdout, stderr []byte, err error) string {
	text := strings.ToLower(string(stdout) + "\n" + string(stderr))
	if strings.Contains(text, "not logged in") || strings.Contains(text, "not authenticated") || strings.Contains(text, "unauthenticated") {
		return "no"
	}
	if err == nil && strings.Contains(text, "logged in") {
		return "yes"
	}
	return "unknown"
}

func parseAgyAuth(stdout, stderr []byte, err error) string {
	if err == nil {
		var res struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(bytes.TrimSpace(stdout), &res) == nil && strings.EqualFold(res.Status, "SUCCESS") {
			return "yes"
		}
	}
	text := strings.ToLower(string(stdout) + "\n" + string(stderr))
	for _, marker := range []string{"not logged in", "not authenticated", "unauthenticated", "login required", "not signed in", "sign in"} {
		if strings.Contains(text, marker) {
			return "no"
		}
	}
	return "unknown"
}

func parseOpenCodeAuth(stdout, stderr []byte, err error) string {
	if err == nil {
		trimmed := bytes.TrimSpace(stdout)
		var arr []json.RawMessage
		if json.Unmarshal(trimmed, &arr) == nil {
			if len(arr) > 0 {
				return "yes"
			}
			return "no"
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(trimmed, &obj) == nil {
			if len(obj) > 0 {
				return "yes"
			}
			return "no"
		}
	}
	text := strings.ToLower(string(stdout) + "\n" + string(stderr))
	for _, marker := range []string{"no authenticated", "not logged in", "not authenticated", "0 credentials"} {
		if strings.Contains(text, marker) {
			return "no"
		}
	}
	return "unknown"
}

// agyACP is the ACP driver for agy acp, which first trusts a worktree of a
// repo agy trusts (agyTrustWorktree), as a pane running agy does.
type agyACP struct{ acp.Provider }

func (p agyACP) Start(ctx context.Context, cfg session.Config, from session.Origin, emit func(session.Event)) (session.Driver, error) {
	if note := agyTrustWorktree(cfg.Cwd, cfg.Env); note != "" {
		log.Printf("chat: %s", note)
	}
	return p.Provider.Start(ctx, cfg, from, emit)
}
