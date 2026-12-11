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
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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
	mu         sync.Mutex
	wg         sync.WaitGroup
	key        string
	at         time.Time
	list       []proto.ChatProvider
	refreshing bool
	refreshKey string
	done       chan struct{}
}

type providerSignIn string

const (
	signedInYes     providerSignIn = "yes"
	signedInNo      providerSignIn = "no"
	signedInUnknown providerSignIn = "unknown"
)

type providerSpec struct {
	cmdEnv     string
	defaultCmd string
	installFix string
	loginFix   string
	statusArgs []string
	parseAuth  func(stdout, stderr []byte, err error) providerSignIn
}

func (s providerSpec) command() string {
	return cmp.Or(os.Getenv(s.cmdEnv), s.defaultCmd)
}

func resolveProviderCommand(id model.Provider) string {
	cmd := knownProviderSpecs[id].command()
	path, err := exec.LookPath(cmd)
	if err != nil {
		return cmd
	}
	// The chat starts in its own folder, where a relative path names another file.
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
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
	},
	model.ProviderOpenCode: {
		cmdEnv:     opencode.CommandEnv,
		defaultCmd: "opencode",
		installFix: "Install OpenCode and add `opencode` to PATH",
		loginFix:   "Run `opencode auth login`",
		statusArgs: []string{"auth", "list"},
		parseAuth:  parseOpenCodeAuth,
	},
}

// configuredProviders reads once at daemon startup, keeping a provider id's
// executable stable for the lifetime of its chats. No agent is spawned here.
// Every built-in CLI provider is registered so discovery reports missing CLIs
// and their install hints too. PITWALL_FAKE_PROVIDERS=1 replaces Claude and
// Codex with the scripted providers for aide's e2e.
func configuredProviders() map[model.Provider]session.Provider {
	s, problems := config.Load()
	for _, p := range problems {
		log.Printf("chat providers: %s", p.Msg)
	}
	real := acpProviders(s.ACPAgents)
	real[model.ProviderClaude] = claude.Provider{} // [chat] claude starts Claude Code on it
	real[model.ProviderCodex] = codex.Provider{}
	real[model.ProviderAntigravity] = agyACP{acp.Provider{Args: []string{"acp"}}}
	real[model.ProviderGemini] = builtinACP{id: model.ProviderGemini, args: []string{"--acp"}}
	real[model.ProviderOpenCode] = opencode.Provider{}
	return fake.ProvidersFromEnv(real, nil)
}

func acpProviders(agents []config.ACPAgent) map[model.Provider]session.Provider {
	out := map[model.Provider]session.Provider{}
	for _, a := range agents {
		out[model.Provider("acp:"+a.Name)] = acp.Provider{Command: a.Command, Args: slices.Clone(a.Args), Env: slices.Clone(a.Env)}
	}
	return out
}

func (d *Daemon) probeCtx() context.Context {
	d.mu.Lock()
	ctx := d.served
	d.mu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (d *Daemon) chatProviders() proto.ChatProviderList {
	ids := make([]model.Provider, 0, len(d.o.Providers))
	for id := range d.o.Providers {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b model.Provider) int { return strings.Compare(string(a), string(b)) })

	key := providerCacheKey(ids)
	for {
		d.provCache.mu.Lock()
		if d.provCache.key == key && !d.provCache.at.IsZero() {
			cached := slices.Clone(d.provCache.list)
			if providerProbeNow().Sub(d.provCache.at) >= providerProbeTTL && (!d.provCache.refreshing || d.provCache.refreshKey != key) {
				d.provCache.refreshing = true
				d.provCache.refreshKey = key
				ch := make(chan struct{})
				d.provCache.done = ch
				d.provCache.wg.Go(func() {
					d.refreshProviders(d.probeCtx(), key, ids, ch)
				})
			}
			d.provCache.mu.Unlock()
			return proto.ChatProviderList{Providers: cached}
		}
		if d.provCache.refreshing && d.provCache.refreshKey == key {
			ch := d.provCache.done
			d.provCache.mu.Unlock()
			<-ch
			if d.probeCtx().Err() != nil {
				return proto.ChatProviderList{}
			}
			continue
		}
		d.provCache.refreshing = true
		d.provCache.refreshKey = key
		ch := make(chan struct{})
		d.provCache.done = ch
		d.provCache.mu.Unlock()

		out := d.refreshProviders(d.probeCtx(), key, ids, ch)
		return proto.ChatProviderList{Providers: out}
	}
}

func (d *Daemon) refreshProviders(ctx context.Context, key string, ids []model.Provider, done chan struct{}) []proto.ChatProvider {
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
			out[i] = probeProvider(ctx, p, spec)
		})
	}
	wg.Wait()

	d.provCache.mu.Lock()
	if ctx.Err() == nil && d.provCache.refreshKey == key {
		d.provCache.key = key
		d.provCache.at = providerProbeNow()
		d.provCache.list = slices.Clone(out)
	}
	if d.provCache.refreshKey == key {
		d.provCache.refreshing = false
	}
	close(done)
	d.provCache.mu.Unlock()
	return out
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
func probeProvider(parent context.Context, p proto.ChatProvider, spec providerSpec) proto.ChatProvider {
	path, err := exec.LookPath(spec.command())
	if err != nil {
		p.SignedIn = string(signedInUnknown)
		p.Fix = spec.installFix
		return p
	}
	p.Path = path

	ctx, cancel := context.WithTimeout(parent, providerProbeTimeout)
	defer cancel()

	verOut, verErrOut, verErr := runProbeCmd(ctx, path, "--version")
	if verErr == nil {
		p.Version = parseCLIVersion(verOut)
		if p.Version == "" {
			p.Version = parseCLIVersion(verErrOut)
		}
	}

	if ctx.Err() != nil || len(spec.statusArgs) == 0 || spec.parseAuth == nil {
		p.SignedIn = string(signedInUnknown)
		return p
	}
	stOut, stErrOut, stErr := runProbeCmd(ctx, path, spec.statusArgs...)
	signedIn := spec.parseAuth(stOut, stErrOut, stErr)
	p.SignedIn = string(signedIn)
	if signedIn == signedInNo {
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

func probeProviderAuth(parent context.Context, path string, extraEnv []string, spec providerSpec) providerSignIn {
	if len(spec.statusArgs) == 0 || spec.parseAuth == nil {
		return signedInUnknown
	}
	ctx, cancel := context.WithTimeout(parent, providerProbeTimeout)
	defer cancel()
	stOut, stErrOut, stErr := runProbeCmdEnv(ctx, path, extraEnv, spec.statusArgs...)
	return spec.parseAuth(stOut, stErrOut, stErr)
}

func runProbeCmd(ctx context.Context, path string, args ...string) (stdout, stderr []byte, err error) {
	return runProbeCmdEnv(ctx, path, nil, args...)
}

func runProbeCmdEnv(ctx context.Context, path string, extraEnv []string, args ...string) (stdout, stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, path, args...)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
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

var (
	ansiEscapeRe     = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	openCodeCredsRe  = regexp.MustCompile(`\b(\d+)\s+credentials?\b`)
	openCodeEnvVarRe = regexp.MustCompile(`\b(\d+)\s+environment\s+variables?\b`)
)

func lowerOutput(stdout, stderr []byte) string {
	return strings.ToLower(ansiEscapeRe.ReplaceAllString(string(stdout)+"\n"+string(stderr), ""))
}

func containsAny(text string, markers ...string) bool {
	for _, m := range markers {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

func parseClaudeAuth(stdout, _ []byte, _ error) providerSignIn {
	var res struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout), &res); err == nil && res.LoggedIn != nil {
		if *res.LoggedIn {
			return signedInYes
		}
		return signedInNo
	}
	return signedInUnknown
}

func parseCodexAuth(stdout, stderr []byte, err error) providerSignIn {
	text := lowerOutput(stdout, stderr)
	if containsAny(text, "not logged in", "not authenticated", "unauthenticated") {
		return signedInNo
	}
	if err == nil && strings.Contains(text, "logged in") {
		return signedInYes
	}
	return signedInUnknown
}

func parseAgyAuth(stdout, stderr []byte, err error) providerSignIn {
	if err == nil {
		var res struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(bytes.TrimSpace(stdout), &res) == nil && strings.EqualFold(res.Status, "SUCCESS") {
			return signedInYes
		}
	}
	text := lowerOutput(stdout, stderr)
	if containsAny(text, "not logged in", "not authenticated", "unauthenticated", "login required", "not signed in", "sign in") {
		return signedInNo
	}
	return signedInUnknown
}

func parseOpenCodeAuth(stdout, stderr []byte, err error) providerSignIn {
	if err == nil {
		trimmed := bytes.TrimSpace(stdout)
		var arr []json.RawMessage
		if json.Unmarshal(trimmed, &arr) == nil {
			if len(arr) > 0 {
				return signedInYes
			}
			return signedInNo
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(trimmed, &obj) == nil {
			if len(obj) > 0 {
				return signedInYes
			}
			return signedInNo
		}
	}
	text := lowerOutput(stdout, stderr)
	if err == nil {
		sawZero := false
		for _, re := range []*regexp.Regexp{openCodeCredsRe, openCodeEnvVarRe} {
			for _, m := range re.FindAllStringSubmatch(text, -1) {
				if n, convErr := strconv.Atoi(m[1]); convErr == nil {
					if n > 0 {
						return signedInYes
					}
					sawZero = true
				}
			}
		}
		if sawZero {
			return signedInNo
		}
	}
	if containsAny(text, "no authenticated", "not logged in", "not authenticated", "0 credentials") {
		return signedInNo
	}
	return signedInUnknown
}

// agyACP is the ACP driver for agy acp, which first trusts a worktree of a
// repo agy trusts (agyTrustWorktree), as a pane running agy does.
type agyACP struct{ acp.Provider }

func (p agyACP) Start(ctx context.Context, cfg session.Config, from session.Origin, emit func(session.Event)) (session.Driver, error) {
	if note := agyTrustWorktree(cfg.Cwd, cfg.Env); note != "" {
		log.Printf("chat: %s", note)
	}
	prov := p.Provider
	if prov.Command == "" {
		prov.Command = resolveProviderCommand(model.ProviderAntigravity)
	}
	return prov.Start(ctx, cfg, from, emit)
}

// builtinACP resolves a built-in ACP provider's executable at Start time so
// start uses the same binary discovery currently reports.
type builtinACP struct {
	id   model.Provider
	args []string
}

func (p builtinACP) Start(ctx context.Context, cfg session.Config, from session.Origin, emit func(session.Event)) (session.Driver, error) {
	return acp.Provider{Command: resolveProviderCommand(p.id), Args: p.args}.Start(ctx, cfg, from, emit)
}
