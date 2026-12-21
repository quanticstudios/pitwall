package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	_ "time/tzdata" // Windows CI has no zoneinfo

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func automationDaemon(t *testing.T, trigger string) *Daemon {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	mkdir(t, repo)
	path := filepath.Join(dir, "config.toml")
	must(t, os.WriteFile(path, []byte(fmt.Sprintf("[[automations]]\nname='review'\nrepo='%s'\nagent='codex'\nguarded=false\nprompt='{{event}} {{branch}} {{payload}}'\n%s", repo, trigger)), 0600))
	s, p := config.LoadFile(path)
	if len(p) != 0 {
		t.Fatal(p)
	}
	f := &fakes{statsCalls: map[string]int{}}
	d := newDaemon(t, f.options())
	d.automations.settings = s
	d.served = t.Context()
	return d
}

func TestAutomationWebhook(t *testing.T) {
	d := automationDaemon(t, "webhook='build'\nsecret_env='TEST_BUILD_KEY'")
	t.Setenv("TEST_BUILD_KEY", "token")
	for _, tc := range []struct {
		method, key, body string
		want              int
	}{
		{"GET", "Bearer token", "", 405},
		{"POST", "", "", 401},
		{"POST", "Bearer nope", "", 401},
		{"POST", "Bearer token", strings.Repeat("x", 65537), 413},
		{"POST", "Bearer token", "\x00", 400},
		{"POST", "Bearer token", "\xff", 400},
		{"POST", "Bearer token", "$(id) {{repo}}", 202},
		{"POST", "Bearer token", "again", 429},
	} {
		r := httptest.NewRequest(tc.method, "/api/hooks/build", strings.NewReader(tc.body))
		r.Header.Set("Authorization", tc.key)
		w := httptest.NewRecorder()
		d.automationHooks(t.Context()).ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d want %d", w.Code, tc.want)
		}
	}
	t.Setenv("TEST_BUILD_KEY", "")
	req := httptest.NewRequest("POST", "/api/hooks/build", nil)
	req.Header.Set("Authorization", "Bearer ")
	w := httptest.NewRecorder()
	d.automationHooks(t.Context()).ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	st := d.state()
	if len(st.Panes) != 1 || !slices.Contains(st.Panes[0].Env, "TEST_BUILD_KEY=") || st.Panes[0].Cmd[1] != "webhook  $(id) {{repo}}" {
		t.Fatal(st.Panes)
	}
}

func TestAutomationTabDone(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'\ncooldown='1h'")
	ctx := t.Context()
	repo := d.automations.settings.Automations[0].Repo
	must(t, d.handle(ctx, proto.NewSession{Cwd: repo, Cmd: []string{"claude", "work"}}))
	done := func(i int) {
		must(t, d.handle(ctx, proto.AgentEvent{Pane: d.state().Panes[i].ID, Provider: model.ProviderClaude, Payload: []byte(model.StateCompleted)}))
	}
	first := d.state().Panes[0]
	must(t, d.handle(ctx, proto.OpenPane{WorkspaceID: first.WorkspaceID, Target: first.ID, Cmd: []string{"claude", "work"}}))
	must(t, d.handle(ctx, proto.AgentEvent{Pane: d.state().Panes[1].ID, Provider: model.ProviderClaude, Payload: []byte(model.StateWorking)}))
	done(0)
	d.worktreeJobs.Wait()
	if len(d.state().Panes) != 2 {
		t.Fatal("started before last pane finished")
	}
	done(1)
	d.worktreeJobs.Wait()
	if len(d.state().Panes) != 3 {
		t.Fatal("missing worker")
	}
	if !strings.HasPrefix(d.state().Panes[2].Cmd[1], "tab_done ") {
		t.Fatal(d.state().Panes)
	}
	done(2)
	if err := d.handle(ctx, proto.TriggerAutomation{Name: "review"}); err != errLimited {
		t.Fatalf("cooldown: %v", err)
	}
}

func TestAutomationPRFailed(t *testing.T) {
	d := automationDaemon(t, "event='pr_failed'")
	red := func(context.Context, string) (*model.PR, error) {
		return &model.PR{State: model.PROpen, Checks: []model.Check{{State: model.CheckFail}}}, nil
	}
	repo := d.automations.settings.Automations[0].Repo
	must(t, d.handle(t.Context(), proto.NewSession{Cwd: repo, Cmd: []string{"claude", "work"}}))
	d.o.PR = func(context.Context, string) (*model.PR, error) {
		return &model.PR{State: model.PROpen, Checks: []model.Check{{State: model.CheckPending}}}, nil
	}
	d.pollPRs(t.Context(), time.Now())
	d.o.PR = red
	d.pollPRs(t.Context(), time.Now().Add(time.Hour))
	waitUntil(t, "PR worker", func() bool { return len(d.state().Panes) == 2 })
	if d.state().Panes[1].Cmd[1] != "pr_failed repo " {
		t.Fatal(d.state().Panes)
	}
}

func TestAutomationManualLimit(t *testing.T) {
	d := automationDaemon(t, "cron='* * * * *'\nmax_concurrent=2")
	ctx := t.Context()
	fire := proto.TriggerAutomation{Name: "review"}
	results := make(chan error, 8)
	for range cap(results) {
		go func() { results <- d.handle(ctx, fire) }()
	}
	starts := 0
	for range cap(results) {
		switch err := <-results; err {
		case nil:
			starts++
		case errLimited:
		default:
			t.Error(err)
		}
	}
	st := d.state()
	if starts != 2 || len(st.Panes) != 2 {
		t.Fatalf("%d starts, %d panes", starts, len(st.Panes))
	}
	must(t, d.handle(ctx, proto.AgentEvent{Pane: st.Panes[0].ID, Provider: model.ProviderCodex, Payload: []byte(model.StateCompleted)}))
	must(t, d.handle(ctx, fire))
	if len(d.state().Panes) != 3 {
		t.Fatal("completed worker held a slot")
	}
}

func TestAutomationGuard(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	d.automations.settings.Automations[0].Guarded = true
	t.Setenv("CODEX_HOME", t.TempDir())
	fire := proto.TriggerAutomation{Name: "review"}
	if err := d.handle(t.Context(), fire); err == nil || len(d.state().Panes) != 0 {
		t.Fatal("started without guard hooks")
	}
	t.Setenv("CODEX_HOME", hookedDir(t))
	must(t, d.handle(t.Context(), fire))
	if len(d.state().Panes) != 1 {
		t.Fatal("guarded retry did not start")
	}
}

func TestAutomationFailure(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	d.o.AddWorktree = func(ctx context.Context, root, name string, from model.WorktreeFrom) (string, string, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Minute {
			t.Error("missing worktree timeout")
		}
		return "", "", errors.New("failed\nhttps://user:pa55word@example.com/repo")
	}
	repo := d.automations.settings.Automations[0].Repo
	must(t, d.handle(t.Context(), proto.NewSession{Cwd: repo, Cmd: []string{"claude", "work"}}))
	must(t, d.handle(t.Context(), proto.AgentEvent{Pane: d.state().Panes[0].ID, Provider: model.ProviderClaude, Payload: []byte(model.StateWorking)}))
	buf.Reset()
	must(t, d.handle(t.Context(), proto.AgentEvent{Pane: d.state().Panes[0].ID, Provider: model.ProviderClaude, Payload: []byte(model.StateCompleted)}))
	d.worktreeJobs.Wait()
	if got := buf.String(); !strings.Contains(got, "automation review") || strings.Contains(got, "pa55word") || strings.Count(got, "\n") != 1 {
		t.Errorf("automation log %q", got)
	}
}

func TestAutomationHookShutdown(t *testing.T) {
	d := automationDaemon(t, "webhook='build'\nsecret_env='TEST_BUILD_KEY'")
	t.Setenv("TEST_BUILD_KEY", "token")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer ln.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, finished := make(chan struct{}), make(chan struct{})
	d.o.AddWorktree = func(run context.Context, root, name string, from model.WorktreeFrom) (string, string, error) {
		close(started)
		<-run.Done()
		close(finished)
		return "", "", run.Err()
	}
	stop := d.serveAutomationHooks(ctx, ln)
	stop = sync.OnceFunc(stop)
	t.Cleanup(stop)
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+ln.Addr().String()+"/api/hooks/build", nil)
	must(t, err)
	req.Header.Set("Authorization", "Bearer token")
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("hook did not start")
	}
	cancel()
	stop()
	select {
	case <-finished:
	default:
		t.Fatal("shutdown returned during worktree creation")
	}
	<-clientDone
	again, err := net.Listen("tcp4", ln.Addr().String())
	must(t, err)
	again.Close()
}

func TestAutomationPromptFlag(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	d.automations.settings.Automations[0].Prompt = "--help"
	if err := d.handle(t.Context(), proto.TriggerAutomation{Name: "review"}); err == nil || len(d.state().Panes) > 0 {
		t.Fatal("accepted a flag as a prompt")
	}
}

func TestAutomationCron(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := automationDaemon(t, "cron='* * * * *'")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go d.automationLoop(ctx)
		time.Sleep(time.Minute)
		synctest.Wait()
		if panes := d.state().Panes; len(panes) != 1 || panes[0].Cmd[1] != "cron  " {
			t.Fatal(panes)
		}
	})
}

// A daemon restart forgets PRs, so a PR already red at the first poll is old news.
func TestAutomationPRFailedAfterRestart(t *testing.T) {
	d := automationDaemon(t, "event='pr_failed'")
	d.o.PR = func(context.Context, string) (*model.PR, error) {
		return &model.PR{State: model.PROpen, Checks: []model.Check{{State: model.CheckFail}}}, nil
	}
	must(t, d.handle(t.Context(), proto.NewSession{Cwd: d.automations.settings.Automations[0].Repo, Cmd: []string{"claude", "work"}}))
	d.pollPRs(t.Context(), time.Now())
	d.worktreeJobs.Wait()
	if n := len(d.state().Panes); n != 1 {
		t.Fatalf("%d panes: a PR red before the restart started a worker", n)
	}
}

// After a restart every agent counts as running until it reports, so a
// resumed agent reporting done without a new turn finished nothing.
func TestAutomationTabDoneNeedsTurn(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	must(t, d.handle(t.Context(), proto.NewSession{Cwd: d.automations.settings.Automations[0].Repo, Cmd: []string{"claude", "work"}}))
	must(t, d.handle(t.Context(), proto.AgentEvent{Pane: d.state().Panes[0].ID, Provider: model.ProviderClaude, Payload: []byte(model.StateCompleted)}))
	d.worktreeJobs.Wait()
	if n := len(d.state().Panes); n != 1 {
		t.Fatalf("%d panes: a turn the daemon never saw started a worker", n)
	}
}

func TestCronDue(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	must(t, err)
	at := func(y int, mo time.Month, d, h, m int, zone string) time.Time {
		t.Helper()
		for _, off := range []time.Duration{0, -time.Hour, time.Hour} { // pick the reading in zone when the hour repeats
			if v := time.Date(y, mo, d, h, m, 0, 0, berlin).Add(off); v.Hour() == h {
				if name, _ := v.Zone(); name == zone {
					return v
				}
			}
		}
		t.Fatalf("no %d:%02d %s", h, m, zone)
		return time.Time{}
	}
	every := func(spec string) config.Automation {
		dir := t.TempDir()
		path := filepath.Join(dir, "c.toml")
		must(t, os.WriteFile(path, []byte("[automations]\nname='a'\nrepo='"+filepath.ToSlash(dir)+"'\nagent='codex'\nprompt='p'\ncron='"+spec+"'"), 0600))
		s, p := config.LoadFile(path)
		if len(p) != 0 {
			t.Fatal(p)
		}
		return s.Automations[0]
	}
	nightly := every("30 2 * * *")
	runs := func(ticks ...time.Time) (n int) {
		var c cronClock
		for _, tick := range ticks {
			if slices.ContainsFunc(c.due(tick), nightly.Matches) {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		name  string
		ticks []time.Time
		want  int
	}{
		{"plain day", []time.Time{at(2026, 6, 1, 2, 29, "CEST"), at(2026, 6, 1, 2, 30, "CEST")}, 1},
		{"clocks go forward past it", []time.Time{at(2026, 3, 29, 1, 59, "CET"), at(2026, 3, 29, 3, 0, "CEST")}, 1},
		{"clocks go back over it", []time.Time{at(2026, 10, 25, 2, 30, "CEST"), at(2026, 10, 25, 2, 59, "CEST"), at(2026, 10, 25, 2, 0, "CET"), at(2026, 10, 25, 2, 30, "CET"), at(2026, 10, 25, 3, 0, "CET")}, 1},
		{"asleep through it", []time.Time{at(2026, 6, 1, 1, 0, "CEST"), at(2026, 6, 1, 4, 0, "CEST")}, 0},
		{"asleep through the change", []time.Time{at(2026, 3, 28, 23, 0, "CET"), at(2026, 3, 29, 9, 0, "CEST")}, 0},
		{"same minute twice", []time.Time{at(2026, 6, 1, 2, 30, "CEST"), at(2026, 6, 1, 2, 30, "CEST").Add(30 * time.Second)}, 1},
	} {
		if got := runs(tc.ticks...); got != tc.want {
			t.Errorf("%s: %d runs, want %d", tc.name, got, tc.want)
		}
	}
}

// A PR opened since the last poll may already be red: that is news.
func TestAutomationPRFailedNewPR(t *testing.T) {
	d := automationDaemon(t, "event='pr_failed'")
	d.o.PR = func(context.Context, string) (*model.PR, error) { return nil, nil }
	must(t, d.handle(t.Context(), proto.NewSession{Cwd: d.automations.settings.Automations[0].Repo, Cmd: []string{"claude", "work"}}))
	d.pollPRs(t.Context(), time.Now())
	d.o.PR = func(context.Context, string) (*model.PR, error) {
		return &model.PR{Number: 7, State: model.PROpen, Checks: []model.Check{{State: model.CheckFail}}}, nil
	}
	d.pollPRs(t.Context(), time.Now().Add(time.Hour))
	waitUntil(t, "PR worker", func() bool { return len(d.state().Panes) == 2 })
}

// A dev server beside the agent is not an agent: the agent's turn finishes the tab.
func TestAutomationTabDoneBesideServer(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	ctx := t.Context()
	must(t, d.handle(ctx, proto.NewSession{Cwd: d.automations.settings.Automations[0].Repo, Cmd: []string{"npm", "run", "dev"}}))
	server := d.state().Panes[0]
	must(t, d.handle(ctx, proto.OpenPane{WorkspaceID: server.WorkspaceID, Target: server.ID, Cmd: []string{"claude", "work"}}))
	agent := d.state().Panes[1].ID
	must(t, d.handle(ctx, proto.AgentEvent{Pane: agent, Provider: model.ProviderClaude, Payload: []byte(model.StateWorking)}))
	must(t, d.handle(ctx, proto.AgentEvent{Pane: agent, Provider: model.ProviderClaude, Payload: []byte(model.StateCompleted)}))
	d.worktreeJobs.Wait()
	if n := len(d.state().Panes); n != 3 {
		t.Fatalf("%d panes: the server held the tab open", n)
	}
}

// A parked worker finished its turn; it holds no slot.
func TestAutomationParkedFreesSlot(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	fire := proto.TriggerAutomation{Name: "review"}
	must(t, d.handle(t.Context(), fire))
	d.mu.Lock()
	d.st.Activities = append(d.st.Activities, model.Activity{PaneID: d.st.Panes[0].ID, State: model.StateParked})
	d.mu.Unlock()
	if err := d.handle(t.Context(), fire); err != nil {
		t.Fatalf("parked worker held its slot: %v", err)
	}
}

// Worktree setup the tab cannot type is a warning: the worker started, so
// the cooldown stands.
func TestAutomationSetupWarning(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'\ncooldown='1h'\nmax_concurrent=2")
	d.o.Worktrees = func(string) (config.WorktreeSettings, []config.Problem) {
		return config.WorktreeSettings{Setup: "make"}, nil
	}
	fire := proto.TriggerAutomation{Name: "review"}
	if err := d.handle(t.Context(), fire); err != nil {
		t.Fatalf("started worker reported %v", err)
	}
	if err := d.handle(t.Context(), fire); err != errLimited || len(d.state().Panes) != 1 {
		t.Fatalf("cooldown: %v, %d panes", err, len(d.state().Panes))
	}
}

// During a live update the old daemon holds the port for a moment.
func TestAutomationHookPortRetry(t *testing.T) {
	d := automationDaemon(t, "webhook='build'\nsecret_env='TEST_BUILD_KEY'")
	t.Setenv("TEST_BUILD_KEY", "token")
	old, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	prev := hookAddr
	hookAddr = old.Addr().String()
	t.Cleanup(func() { hookAddr = prev })
	ctx, cancel := context.WithCancel(t.Context())
	loop := make(chan struct{})
	go func() { d.automationLoop(ctx); close(loop) }()
	t.Cleanup(func() { cancel(); <-loop })
	time.Sleep(100 * time.Millisecond)
	old.Close()
	waitUntil(t, "hook listener", func() bool {
		req, _ := http.NewRequest("POST", "http://"+hookAddr+"/api/hooks/build", nil)
		req.Header.Set("Authorization", "Bearer token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusAccepted
	})
}

// A worker that never reports again holds the slot; cron and event starts
// say so once an hour instead of never.
func TestAutomationLimitedLogged(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	must(t, d.handle(t.Context(), proto.TriggerAutomation{Name: "review"}))
	a := d.automations.settings.Automations[0]
	for range 3 {
		d.runAutomation(t.Context(), a, "tab_done", "", "")
		d.worktreeJobs.Wait()
	}
	if n := strings.Count(buf.String(), errLimited.Error()); n != 1 {
		t.Fatalf("logged %d times: %s", n, buf.String())
	}
	d.mu.Lock()
	d.automations.limitLogged[a.Name] = time.Now().Add(-time.Hour)
	d.mu.Unlock()
	d.runAutomation(t.Context(), a, "tab_done", "", "")
	d.worktreeJobs.Wait()
	if n := strings.Count(buf.String(), errLimited.Error()); n != 2 {
		t.Fatalf("after an hour logged %d times", n)
	}
}

// Windows refuses a command line past 32,767 UTF-16 units; the webhook
// says so before it makes a worktree.
func TestAutomationLongPayload(t *testing.T) {
	d := automationDaemon(t, "webhook='build'\nsecret_env='TEST_BUILD_KEY'")
	t.Setenv("TEST_BUILD_KEY", "token")
	prev := argvLimit
	argvLimit = 200
	t.Cleanup(func() { argvLimit = prev })
	post := func(body string) int {
		r := httptest.NewRequest("POST", "/api/hooks/build", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		d.automationHooks(t.Context()).ServeHTTP(w, r)
		return w.Code
	}
	if code := post(strings.Repeat(`"`, 100)); code != 413 || len(d.state().Panes) != 0 {
		t.Fatalf("got %d, %d panes", code, len(d.state().Panes))
	}
	if code := post("short"); code != 202 {
		t.Fatalf("short payload: %d", code)
	}
}

// Git resolves symlinks in a tab's root; the config's repo may name a link.
func TestAutomationSymlinkRepo(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	real := d.automations.settings.Automations[0].Repo
	for _, configLink := range []bool{true, false} {
		t.Run(fmt.Sprint("config link ", configLink), func(t *testing.T) {
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(real, link); err != nil {
				t.Skip("no symlinks:", err)
			}
			path := filepath.Join(t.TempDir(), "config.toml")
			must(t, os.WriteFile(path, []byte(fmt.Sprintf("[[automations]]\nname='review'\nrepo='%s'\nagent='codex'\nguarded=false\nprompt='x'\nevent='tab_done'\n", map[bool]string{true: link, false: real}[configLink])), 0600))
			s, p := config.LoadFile(path)
			if len(p) != 0 {
				t.Fatal(p)
			}
			d := automationDaemon(t, "event='tab_done'")
			d.automations.settings = s
			cwd := map[bool]string{true: real, false: link}[configLink]
			must(t, d.handle(t.Context(), proto.NewSession{Cwd: cwd, Cmd: []string{"claude", "work"}}))
			id := d.state().Panes[0].ID
			for _, st := range []model.AgentState{model.StateWorking, model.StateCompleted} {
				must(t, d.handle(t.Context(), proto.AgentEvent{Pane: id, Provider: model.ProviderClaude, Payload: []byte(st)}))
			}
			d.worktreeJobs.Wait()
			if len(d.state().Panes) != 2 {
				t.Fatal("no worker for a symlinked repo")
			}
		})
	}
}

// A tab event no enabled automation listens for touches no filesystem: it
// runs under d.mu, so a stalled mount would block the whole daemon.
func TestAutomationEventNoMatchNoResolve(t *testing.T) {
	d := automationDaemon(t, "event='pr_failed'")
	calls := 0
	evalSymlinks = func(p string) (string, error) { calls++; return p, nil }
	t.Cleanup(func() { evalSymlinks = filepath.EvalSymlinks })
	d.mu.Lock()
	d.automationEvent("tab_done", model.Workspace{Path: t.TempDir()})
	d.mu.Unlock()
	if calls != 0 {
		t.Fatalf("resolved %d times with no matching automation", calls)
	}
	d.mu.Lock()
	d.automationEvent("pr_failed", model.Workspace{Path: t.TempDir()})
	d.mu.Unlock()
	d.worktreeJobs.Wait()
	if calls != 1 {
		t.Fatalf("resolved %d times for a matching event, want 1", calls)
	}
}

// A restart keeps a resumed worker's finished turn, so a finished Claude or
// Codex worker frees its slot; one restarted mid-turn still holds it.
func TestAutomationResumedWorkerSlot(t *testing.T) {
	for _, tc := range []struct {
		provider model.Provider
		state    model.AgentState
		want     error
	}{
		{model.ProviderClaude, model.StateCompleted, nil},
		{model.ProviderCodex, model.StateCompleted, nil},
		{model.ProviderCodex, model.StateError, nil},
		{model.ProviderClaude, model.StateWorking, errLimited},
	} {
		t.Run(string(tc.provider)+" "+string(tc.state), func(t *testing.T) {
			settings := automationDaemon(t, "event='tab_done'").automations.settings
			dir := t.TempDir()
			f := &fakes{statsCalls: map[string]int{}, saved: model.State{
				Sessions:   []model.Session{{ID: "s"}},
				Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Path: dir, Automation: "review", Tabs: []model.Tab{{ID: "w", Layout: layout.Leaf("p")}}, ActiveTab: "w"}},
				Panes:      []model.Pane{{ID: "p", WorkspaceID: "w", Cwd: dir, Provider: tc.provider, SessionID: "agent-session"}},
				Activities: []model.Activity{{PaneID: "p", State: tc.state}},
			}}
			d := newDaemon(t, f.options())
			d.automations.settings = settings
			d.served = t.Context()
			if err := d.handle(t.Context(), proto.TriggerAutomation{Name: "review"}); err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

// A webhook body only ever reaches the worker as a later argv element,
// passed to exec without a shell; the program always comes from config.
func TestAutomationPayloadNeverProgram(t *testing.T) {
	d := automationDaemon(t, "webhook='build'\nsecret_env='TEST_BUILD_KEY'")
	t.Setenv("TEST_BUILD_KEY", "token")
	post := func(body string) int {
		r := httptest.NewRequest("POST", "/api/hooks/build", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		d.automationHooks(t.Context()).ServeHTTP(w, r)
		return w.Code
	}
	if code := post("; rm -rf ~"); code != 202 {
		t.Fatalf("got %d", code)
	}
	cmd := d.state().Panes[0].Cmd
	if len(cmd) != 2 || cmd[0] != "codex" || cmd[1] != "webhook  ; rm -rf ~" {
		t.Fatalf("argv %q", cmd)
	}
	// An automation that skipped config validation has no program to run;
	// the prompt must not become one.
	a := &d.automations.settings.Automations[0]
	a.Name, a.Agent, a.Cooldown = "bare", "", 0
	if err := d.startAutomation(t.Context(), *a, "webhook", "", "evil", ""); err == nil {
		t.Fatal("started with the prompt as the program")
	}
	if n := len(d.state().Panes); n != 1 {
		t.Fatalf("%d panes", n)
	}
}
