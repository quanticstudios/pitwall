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
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

type automationRunner struct {
	settings config.Settings
	// d.mu protects reservations, including starts still preparing a worktree.
	workers map[string]string
	last    map[string]time.Time
}

var errLimited = errors.New("automation is cooling down or at its concurrency limit")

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
	args := []string{prompt}
	if a.Agent != "" {
		args = []string{a.Agent, prompt}
	}
	r := &d.automations
	cmd, vars, err := control.Launch(r.settings, a.Preset, a.Guarded, args)
	if err != nil {
		return err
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
	if err != nil && r.last[a.Name] == now {
		delete(r.last, a.Name)
	}
	d.mu.Unlock()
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
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		})
	}
	return mux
}

// Callers hold d.mu. Only the last running pane can finish a tab.
func (d *Daemon) automationDone(id string, active map[string]string) {
	w := d.paneTab(id)
	if w == nil {
		return
	}
	for _, p := range d.st.Panes {
		if p.WorkspaceID == w.ID && active[p.ID] != "" {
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

func (d *Daemon) automationEvent(event string, w model.Workspace) {
	if w.Automation != "" || d.served == nil {
		return
	}
	for _, a := range d.automations.settings.Automations {
		if a.Enabled && a.Event == event && a.Repo == cmp.Or(w.WorktreeRoot, w.RepoRoot, w.Path) {
			d.runAutomation(d.served, a, event, w.Branch, w.SessionID)
		}
	}
}

func (d *Daemon) runAutomation(ctx context.Context, a config.Automation, event, branch, session string) {
	d.worktreeJobs.Go(func() {
		if err := d.startAutomation(ctx, a, event, branch, "", session); err != nil && err != errLimited {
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

func (d *Daemon) automationLoop(ctx context.Context) {
	for _, a := range d.automations.settings.Automations {
		if a.Enabled && a.Webhook != "" {
			ln, err := net.Listen("tcp4", "127.0.0.1:7391")
			if err != nil {
				log.Printf("automation hooks: %q", logs.Redact(err.Error()))
				break
			}
			stop := d.serveAutomationHooks(ctx, ln)
			defer stop()
			break
		}
	}
	for {
		timer := time.NewTimer(time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case now := <-timer.C:
			for _, a := range d.automations.settings.Automations {
				if a.Enabled && a.Matches(now) {
					d.runAutomation(ctx, a, "cron", "", "")
				}
			}
		}
	}
}
