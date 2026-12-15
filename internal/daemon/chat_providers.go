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
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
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
	mu      sync.Mutex
	wg      sync.WaitGroup
	entries map[model.Provider]*providerProbeEntry
	stopped bool
}

type providerProbeKey struct {
	executable string
	path       string
}

type providerProbeEntry struct {
	key   providerProbeKey
	state proto.ChatProvider
	at    time.Time
	done  chan struct{}
}

func (c *providerProbeCache) stop() {
	c.mu.Lock()
	c.stopped = true
	c.mu.Unlock()
	c.wg.Wait()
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

// providerSearchPath supplements the daemon's PATH with directories captured
// at startup. Keep looking up binaries so installs and upgrades are picked up.
type providerSearchPath []string

func readProviderSearchPath() providerSearchPath {
	var dirs providerSearchPath
	if runtime.GOOS != "windows" {
		dirs = slices.DeleteFunc(filepath.SplitList(readLoginPath()), func(dir string) bool {
			return !filepath.IsAbs(dir)
		})
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	return dirs
}

func readLoginPath() string {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, pane.Shell(), "-l", "-c", `printf '\000PITWALL_PATH=%s\000' "$PATH"`)
	// Nil stdin goes to the null device. Discard profile stderr and bound
	// stdout even if a descendant inherits the pipe.
	childproc.Bound(cmd)
	cmd.WaitDelay = 50 * time.Millisecond
	out := limitedBuffer{max: maxProbeOutput}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			log.Print("chat providers: login shell PATH lookup timed out")
		} else {
			log.Print("chat providers: login shell PATH lookup failed")
		}
		return ""
	}
	_, tail, ok := strings.Cut(out.buf.String(), "\x00PITWALL_PATH=")
	path, _, end := strings.Cut(tail, "\x00")
	if !ok || !end {
		log.Print("chat providers: login shell did not report PATH")
		return ""
	}
	return path
}

func (dirs providerSearchPath) resolveProviderCommand(id model.Provider) string {
	cmd := knownProviderSpecs[id].command()
	path, err := dirs.resolveProviderPath(cmd)
	if err != nil {
		return cmd
	}
	return path
}

func (dirs providerSearchPath) resolveProviderPath(cmd string) (string, error) {
	path, err := exec.LookPath(cmd)
	if err == nil {
		// The chat starts in its own folder, where a relative path names another file.
		return filepath.Abs(path)
	}
	// A path-valued override refers only to the specified executable.
	if filepath.Base(cmd) != cmd || errors.Is(err, exec.ErrDot) {
		return "", err
	}
	for _, dir := range dirs {
		if path, candidateErr := exec.LookPath(filepath.Join(dir, cmd)); candidateErr == nil {
			return path, nil
		}
	}
	return "", err
}

func (dirs providerSearchPath) withEnv(env []string) []string {
	if len(dirs) == 0 {
		return env
	}
	path := os.Getenv("PATH")
	for _, e := range env {
		if key, val, ok := strings.Cut(e, "="); ok && (key == "PATH" || runtime.GOOS == "windows" && strings.EqualFold(key, "PATH")) {
			path = val
		}
	}
	return append(slices.Clone(env), "PATH="+strings.Join(append(filepath.SplitList(path), dirs...), string(os.PathListSeparator)))
}

var knownProviderSpecs = map[model.Provider]providerSpec{
	model.ProviderClaude: {
		cmdEnv:     claude.CommandEnv,
		defaultCmd: "claude",
		installFix: "Install Claude Code and add `claude` to PATH",
		loginFix:   "Run `claude auth login`",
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

// configuredProviders reads provider configuration once at daemon startup.
// No agent is spawned here.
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

func (d *Daemon) chatProviders(ctx context.Context) proto.ChatProviderList {
	ids := make([]model.Provider, 0, len(d.o.Providers))
	for id := range d.o.Providers {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b model.Provider) int { return strings.Compare(string(a), string(b)) })

	out := make([]proto.ChatProvider, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() { out[i] = d.providerState(ctx, id) })
	}
	wg.Wait()
	return proto.ChatProviderList{Providers: out}
}

// providerState shares one probe between discovery and hostCheck. The first
// callers wait for a result. After the TTL they get the last result while
// one refresh runs under the daemon's context.
func (d *Daemon) providerState(ctx context.Context, id model.Provider) proto.ChatProvider {
	p := proto.ChatProvider{ID: id, Name: strings.TrimPrefix(string(id), "acp:")}
	spec, ok := knownProviderSpecs[id]
	if !ok {
		return p
	}
	p.SignedIn = string(signedInUnknown)
	probeCtx := d.probeCtx()
	path, _ := d.providerPath.resolveProviderPath(spec.command())
	env := d.providerPath.withEnv(nil)
	key := providerProbeKey{executable: path, path: os.Getenv("PATH")}
	c := &d.provCache
	c.mu.Lock()
	if c.stopped || probeCtx.Err() != nil {
		c.mu.Unlock()
		return p
	}
	if c.entries == nil {
		c.entries = make(map[model.Provider]*providerProbeEntry)
	}
	e := c.entries[id]
	if e == nil || e.key != key {
		e = &providerProbeEntry{key: key}
		c.entries[id] = e
	}
	if e.done == nil && (e.at.IsZero() || providerProbeNow().Sub(e.at) >= providerProbeTTL) {
		e.done = make(chan struct{})
		c.wg.Go(func() {
			state := probeProvider(probeCtx, p, spec, path, env)
			c.mu.Lock()
			e.state, e.at = state, providerProbeNow()
			close(e.done)
			e.done = nil
			c.mu.Unlock()
		})
	}
	if !e.at.IsZero() {
		state := e.state
		c.mu.Unlock()
		return state
	}
	done := e.done
	c.mu.Unlock()
	select {
	case <-done:
		c.mu.Lock()
		state := e.state
		c.mu.Unlock()
		return state
	case <-ctx.Done():
		return p
	case <-probeCtx.Done():
		return p
	}
}

// probeProvider runs the resolved CLI’s version and status commands and
// returns parsed metadata.
func probeProvider(parent context.Context, p proto.ChatProvider, spec providerSpec, path string, env []string) proto.ChatProvider {
	if path == "" {
		p.SignedIn = string(signedInUnknown)
		p.Fix = spec.installFix
		return p
	}
	p.Path = path

	ctx, cancel := context.WithTimeout(parent, providerProbeTimeout)
	defer cancel()

	verOut, verErrOut, verErr := runProbeCmd(ctx, env, path, "--version")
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
	stOut, stErrOut, stErr := runProbeCmd(ctx, env, path, spec.statusArgs...)
	if ctx.Err() != nil {
		p.SignedIn = string(signedInUnknown)
		return p
	}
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

func runProbeCmd(ctx context.Context, env []string, path string, args ...string) (stdout, stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), env...)
	// Leave Stdin nil so a CLI prompt sees EOF.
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
	if containsAny(text, "not logged in", "not authenticated", "unauthenticated", "login required", "not signed in") {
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
		prov.Command = cfg.Command
		if prov.Command == "" {
			prov.Command = providerSearchPath(nil).resolveProviderCommand(model.ProviderAntigravity)
		}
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
	cmd := cfg.Command
	if cmd == "" {
		cmd = providerSearchPath(nil).resolveProviderCommand(p.id)
	}
	return acp.Provider{Command: cmd, Args: p.args}.Start(ctx, cfg, from, emit)
}
