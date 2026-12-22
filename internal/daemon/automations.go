package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

type automationRunner struct {
	settings config.Settings
	// d.mu protects reservations, including starts still preparing a worktree.
	workers map[string]string
	last    map[string]time.Time
	// turns holds the panes seen working since the daemon started. A
	// restart forgets activities, so only these can finish a tab.
	turns map[string]bool
	// polled holds the tabs GitHub answered for since the daemon started.
	polled map[string]bool
	// limitLogged holds when a cron or event start last logged errLimited.
	limitLogged map[string]time.Time
}

func (r *automationRunner) sawTurns(acts []model.Activity) {
	for _, a := range acts {
		if a.State == model.StateWorking {
			if r.turns == nil {
				r.turns = map[string]bool{}
			}
			r.turns[a.PaneID] = true
		}
	}
}

func (r *automationRunner) dropTurns(active map[string]string) {
	for id := range r.turns {
		if active[id] == "" {
			delete(r.turns, id)
		}
	}
}

var errLimited = errors.New("automation is cooling down or at its concurrency limit")

var errLongArgv = errors.New("automation prompt is too long for a Windows command line")

// argvLimit bounds the command line: Windows CreateProcess takes 32,767
// UTF-16 units. Tests set it on every platform.
var argvLimit = map[bool]int{true: 32000}[runtime.GOOS == "windows"]

// windowsArgv is an upper bound on cmd's length as one Windows command
// line: quotes around each argument, a backslash before each quote or backslash.
func windowsArgv(cmd []string) int {
	n := 0
	for _, s := range cmd {
		n += len(utf16.Encode([]rune(s))) + strings.Count(s, `"`) + strings.Count(s, `\`) + 3
	}
	return n
}

func (d *Daemon) startAutomation(ctx context.Context, a config.Automation, event, branch, payload, session string) error {
	ctx, cancel := context.WithTimeout(ctx, queuedTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	prompt := strings.NewReplacer("{{repo}}", a.Repo, "{{event}}", event, "{{branch}}", branch, "{{payload}}", payload).Replace(a.Prompt)
	if a.Role != "" {
		prompt = a.Role + "\n" + prompt
	}
	if strings.TrimSpace(prompt) == "" || strings.HasPrefix(prompt, "-") {
		return errors.New("automation needs a prompt that does not start with a flag")
	}
	// The prompt can carry a webhook body. It only ever goes in as the last
	// argv element, which exec passes on without a shell. The program is
	// always config's agent or the preset's agent, never the prompt.
	if (a.Agent == "") == (a.Preset == "") {
		return errors.New("automation needs one agent or preset")
	}
	args := []string{prompt}
	if a.Agent != "" {
		args = []string{a.Agent, prompt}
	}
	r := &d.automations
	cmd, vars, err := control.Launch(r.settings, a.Preset, a.Guarded, args)
	if err != nil {
		return err
	}
	if len(cmd) < 2 || cmd[0] == "" {
		return errors.New("automation preset has no agent to run")
	}
	if argvLimit > 0 && windowsArgv(cmd) > argvLimit {
		return errLongArgv
	}
	if r.settings.GuardSecrets {
		vars = guard.WithSecrets(vars)
	}
	for _, hook := range r.settings.Automations {
		if hook.SecretEnv != "" {
			vars = append(vars, hook.SecretEnv+"=")
		}
	}
	d.mu.Lock()
	session, err = d.targetSession(session, "")
	if err != nil {
		d.mu.Unlock()
		return err
	}
	if r.workers == nil {
		r.workers = map[string]string{}
		r.last = map[string]time.Time{}
	}
	count := 0
	for _, name := range r.workers {
		if name == a.Name {
			count++
		}
	}
	active := runningPanes(&d.st)
	counted := map[string]bool{}
	for _, p := range d.st.Panes {
		if i := d.activityIndex(p.ID); i >= 0 && d.st.Activities[i].State == model.StateParked {
			continue // parked after its turn
		}
		if active[p.ID] != "" && !counted[p.WorkspaceID] {
			counted[p.WorkspaceID] = true
			if w := d.workspace(p.WorkspaceID); w != nil && w.Automation == a.Name && r.workers[w.ID] == "" {
				count++
			}
		}
	}
	now := time.Now()
	if count >= a.MaxConcurrent || now.Sub(r.last[a.Name]) < a.Cooldown {
		d.mu.Unlock()
		return errLimited
	}
	id := newID()
	r.workers[id] = a.Name
	r.last[a.Name] = now
	d.mu.Unlock()
	err = d.newWorkspace(ctx, proto.NewWorkspace{ID: id, Name: taskWorktreeName(a.BranchPrefix, now, id), Root: a.Repo, SessionID: session, Cmd: cmd, Env: vars})
	d.mu.Lock()
	delete(r.workers, id)
	started := d.workspace(id) != nil
	if !started && r.last[a.Name] == now {
		delete(r.last, a.Name)
	}
	d.mu.Unlock()
	if started && err != nil {
		// A warning, such as setup the tab cannot type: the worker runs.
		log.Printf("automation %s: %q", a.Name, logs.Redact(err.Error()))
		return nil
	}
	return err
}

func (d *Daemon) automationHooks(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	for _, a := range d.automations.settings.Automations {
		if !a.Enabled || a.Webhook == "" {
			continue
		}
		mux.HandleFunc("POST /api/hooks/"+a.Webhook, func(w http.ResponseWriter, r *http.Request) {
			secret := os.Getenv(a.SecretEnv)
			got, want := sha256.Sum256([]byte(r.Header.Get("Authorization"))), sha256.Sum256([]byte("Bearer "+secret))
			if secret == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
			var size *http.MaxBytesError
			if errors.As(err, &size) {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			if err != nil || !utf8.Valid(body) || strings.IndexByte(string(body), 0) >= 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch d.startAutomation(ctx, a, "webhook", "", string(body), "") {
			case nil:
				w.WriteHeader(http.StatusAccepted)
			case errLimited:
				w.WriteHeader(http.StatusTooManyRequests)
			case errLongArgv:
				http.Error(w, errLongArgv.Error(), http.StatusRequestEntityTooLarge)
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		})
	}
	return mux
}

// Callers hold d.mu. Only the last running agent, after a turn this daemon
// saw, can finish a tab; a server or shell beside it does not count.
func (d *Daemon) automationDone(id string, active map[string]string) {
	w := d.paneTab(id)
	if w == nil || !d.automations.turns[id] {
		return
	}
	for _, p := range d.st.Panes {
		if p.WorkspaceID == w.ID && active[p.ID] != "" && p.Provider != "" && p.Provider != model.ProviderTerminal {
			return
		}
	}
	for _, a := range d.st.Activities {
		if a.PaneID == id && a.State == model.StateCompleted {
			d.automationEvent("tab_done", *w)
			return
		}
	}
}

var evalSymlinks = filepath.EvalSymlinks // swapped by tests

func (d *Daemon) automationEvent(event string, w model.Workspace) {
	if w.Automation != "" || d.served == nil {
		return
	}
	root := ""
	for _, a := range d.automations.settings.Automations {
		if !a.Enabled || a.Event != event {
			continue
		}
		if root == "" {
			// Resolve only on a match: this runs under d.mu, and a stalled mount would block it.
			root = cmp.Or(w.WorktreeRoot, w.RepoRoot, w.Path)
			if real, err := evalSymlinks(root); err == nil {
				root = real // config repos are resolved too
			}
		}
		if a.Repo == root {
			d.runAutomation(d.served, a, event, w.Branch, w.SessionID)
		}
	}
}

func (d *Daemon) runAutomation(ctx context.Context, a config.Automation, event, branch, session string) {
	d.worktreeJobs.Go(func() {
		err := d.startAutomation(ctx, a, event, branch, "", session)
		if err == errLimited {
			// A worker that never reports again holds its slot: say so, hourly.
			d.mu.Lock()
			r := &d.automations
			quiet := time.Since(r.limitLogged[a.Name]) < time.Hour
			if !quiet {
				if r.limitLogged == nil {
					r.limitLogged = map[string]time.Time{}
				}
				r.limitLogged[a.Name] = time.Now()
			}
			d.mu.Unlock()
			if quiet {
				return
			}
		}
		if err != nil {
			log.Printf("automation %s: %q", a.Name, logs.Redact(err.Error()))
		}
	})
}

func (d *Daemon) serveAutomationHooks(ctx context.Context, ln net.Listener) func() {
	srv := &http.Server{Handler: d.automationHooks(ctx), ReadTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16384}
	var serving sync.WaitGroup
	serving.Go(func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("automation hooks: %q", logs.Redact(err.Error()))
		}
	})
	return func() {
		defer ln.Close()
		// Each worktree start shares ctx. Wait for handlers to release their reservations.
		srv.Shutdown(context.Background())
		serving.Wait()
	}
}

var hookAddr = "127.0.0.1:7391" // tests move it

func (d *Daemon) automationLoop(ctx context.Context) {
	logged := false
	hooks := slices.ContainsFunc(d.automations.settings.Automations, func(a config.Automation) bool { return a.Enabled && a.Webhook != "" })
	var clock cronClock
	clock.due(time.Now()) // the start minute is past
	for {
		if hooks {
			// A daemon update hands over live: the old daemon may hold the port for a moment.
			if ln, err := net.Listen("tcp4", hookAddr); err == nil {
				hooks = false
				defer d.serveAutomationHooks(ctx, ln)()
			} else if !logged {
				logged = true
				log.Printf("automation hooks: %q; retrying", logs.Redact(err.Error()))
			}
		}
		next := time.Until(time.Now().Truncate(time.Minute).Add(time.Minute))
		if hooks {
			next = min(next, time.Second)
		}
		timer := time.NewTimer(next)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			// The timer's own time can read a minute early after a clock correction.
			due := clock.due(time.Now())
			for _, a := range d.automations.settings.Automations {
				if a.Enabled && slices.ContainsFunc(due, a.Matches) {
					d.runAutomation(ctx, a, "cron", "", "")
				}
			}
		}
	}
}

// cronClock turns timer ticks into the local clock minutes cron checks.
// Each local minute is checked once: when clocks go back, the repeated
// hour checks nothing; when they go forward, the skipped minutes are
// checked late, once. Minutes lost to sleep stay skipped.
type cronClock struct {
	last time.Time // latest local minute checked, as UTC
	off  int       // zone offset at the last tick
}

func (c *cronClock) due(now time.Time) []time.Time {
	y, mo, d := now.Date()
	wall := time.Date(y, mo, d, now.Hour(), now.Minute(), 0, 0, time.UTC)
	_, off := now.Zone()
	from := wall
	if gap := time.Duration(off-c.off) * time.Second; !c.last.IsZero() && gap > 0 && wall.Sub(c.last) <= gap+time.Minute {
		from = c.last.Add(time.Minute)
	}
	c.off = off
	var out []time.Time
	for m := from; !m.After(wall); m = m.Add(time.Minute) {
		if m.After(c.last) {
			out = append(out, m)
		}
	}
	if len(out) > 0 {
		c.last = wall
	}
	return out
}
